package updater

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const (
	// DefaultVersion is the fallback version when the executable has no embedded version.
	DefaultVersion = "0.3.3"

	// DefaultCheckInterval is the fallback automatic update check interval.
	DefaultCheckInterval = 24 * time.Hour
	// DefaultSnoozeDuration is how long "稍后提醒" postpones update prompts.
	DefaultSnoozeDuration = 24 * time.Hour

	errUpdatesDisabledMessage = "当前构建不支持自动更新（仅正式安装包且目录可写时可用）"
)

// Status represents the lifecycle state of the in-app updater.
type Status string

const (
	StatusIdle        Status = "idle"
	StatusChecking    Status = "checking"
	StatusUpToDate    Status = "up_to_date"
	StatusAvailable   Status = "available"
	StatusDownloading Status = "downloading"
	StatusReady       Status = "ready"
	StatusInstalling  Status = "installing"
	StatusError       Status = "error"
)

// Release describes a newer version returned by Backend.Check.
type Release struct {
	Version string
	Notes   string
	Date    time.Time
	Install func(ctx context.Context, progress func(downloaded, total int64)) error
}

// Backend abstracts official mygo.Updater and mygo.App.Relaunch for deterministic testing.
type Backend interface {
	Enabled() bool
	Check(ctx context.Context) (*Release, error)
	Relaunch()
}

type mygoBackend struct {
	onRelaunch func()
}

func (b mygoBackend) Enabled() bool {
	return mygo.Updater.Enabled()
}

func (b mygoBackend) Check(ctx context.Context) (*Release, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil {
		return nil, err
	}
	if up == nil {
		return nil, nil
	}
	return &Release{
		Version: up.Version,
		Notes:   up.Notes,
		Date:    up.Date,
		Install: up.Install,
	}, nil
}

func (b mygoBackend) Relaunch() {
	if b.onRelaunch != nil {
		b.onRelaunch()
		return
	}
	mygo.App.Relaunch()
}

// State is a snapshot of the updater's current version, release info, download progress, and error state.
type State struct {
	CurrentVersion  string
	Status          Status
	LatestVersion   string
	ReleaseNotes    string
	ReleaseDate     time.Time
	DownloadedBytes int64
	TotalBytes      int64
	Progress        float32
	Installed       bool
	Error           string
	LastCheckSilent bool
	LastCheckedAt   time.Time
}

// Options configures a Manager instance.
type Options struct {
	CurrentVersion string
	Backend        Backend
	OnRelaunch     func()
	Logger         func(level string, msg string)
	// StatePath persists check timing, failure backoff, skipped versions, and snoozed reminders.
	StatePath string
	// Now overrides the clock for deterministic tests.
	Now func() time.Time
}

// Manager coordinates checking, downloading/staging, and relaunching updates
// on top of official mygo.Updater with multi-subscriber UI notifications.
type Manager struct {
	mu          sync.Mutex
	opts        Options
	state       State
	pending     *Release
	persisted   persistedState
	now         func() time.Time
	subscribers map[chan struct{}]struct{}
}

// NewManager creates an updater Manager with sensible defaults for missing options.
func NewManager(opts Options) *Manager {
	ver := normalizeVersion(opts.CurrentVersion)
	if ver == "" {
		ver = DefaultVersion
	}
	if opts.Backend == nil {
		opts.Backend = mygoBackend{onRelaunch: opts.OnRelaunch}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}

	m := &Manager{
		opts: opts,
		state: State{
			CurrentVersion: ver,
			Status:         StatusIdle,
		},
		now:         now,
		subscribers: make(map[chan struct{}]struct{}),
	}
	persisted, err := loadPersistedState(opts.StatePath)
	if err != nil {
		m.logf("WARN", "读取更新状态文件失败，将使用默认状态：%v", err)
	} else {
		m.persisted = persisted
	}
	return m
}

// Enabled reports whether the update backend supports in-app updates.
func (m *Manager) Enabled() bool {
	if m == nil || m.opts.Backend == nil {
		return false
	}
	return m.opts.Backend.Enabled()
}

// ShouldShowUpdateBadge reports whether st represents an update the UI should surface.
func ShouldShowUpdateBadge(st State) bool {
	switch st.Status {
	case StatusAvailable, StatusDownloading, StatusReady, StatusInstalling:
		return st.LatestVersion != ""
	case StatusError:
		return st.Installed || st.LatestVersion != ""
	default:
		return false
	}
}

// State returns the latest updater state snapshot.
func (m *Manager) State() State {
	if m == nil {
		return State{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Subscribe registers an independent buffered notification channel and an
// idempotent unsubscribe function.
func (m *Manager) Subscribe() (<-chan struct{}, func()) {
	if m == nil {
		return nil, func() {}
	}
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	if m.subscribers == nil {
		m.subscribers = make(map[chan struct{}]struct{})
	}
	m.subscribers[ch] = struct{}{}
	m.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			m.mu.Lock()
			delete(m.subscribers, ch)
			m.mu.Unlock()
		})
	}
}

func (m *Manager) notifyLocked() {
	for ch := range m.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) logf(level, format string, args ...any) {
	if m.opts.Logger != nil {
		m.opts.Logger(level, fmt.Sprintf(format, args...))
	}
}

// Check queries the configured update backend and reports availability.
func (m *Manager) Check(ctx context.Context) error {
	return m.check(ctx, false)
}

// CheckSilent performs a background startup update check without triggering
// non-actionable UI errors or up-to-date toasts.
func (m *Manager) CheckSilent(ctx context.Context) error {
	return m.check(ctx, true)
}

func (m *Manager) check(ctx context.Context, silent bool) error {
	if m == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	// Once Install has replaced the app, a new check against the running
	// version cannot describe what will run on restart.
	switch m.state.Status {
	case StatusChecking, StatusDownloading, StatusReady, StatusInstalling:
		m.mu.Unlock()
		return nil
	}
	backend := m.opts.Backend
	currentVer := m.state.CurrentVersion
	m.state.Status = StatusChecking
	m.state.Error = ""
	m.state.LastCheckSilent = silent
	m.notifyLocked()
	m.mu.Unlock()

	if !backend.Enabled() {
		return m.handleUpdatesDisabled(silent)
	}
	rel, err := backend.Check(ctx)
	now := m.now()
	if err != nil {
		if errors.Is(err, mygo.ErrUpdatesDisabled) {
			return m.handleUpdatesDisabled(silent)
		}
		m.setCheckError(fmt.Errorf("检查更新失败：%w", err), silent, now)
		return err
	}

	if rel == nil {
		m.mu.Lock()
		m.persisted.SnoozedVersion = ""
		m.persisted.SnoozedUntilUnixNano = 0
		m.recordAttemptLocked(now, false)
		m.pending = nil
		m.state.Status = StatusUpToDate
		m.state.LatestVersion = currentVer
		m.state.ReleaseNotes = ""
		m.state.ReleaseDate = time.Time{}
		m.state.DownloadedBytes = 0
		m.state.TotalBytes = 0
		m.state.Progress = 0
		m.state.Installed = false
		m.state.Error = ""
		m.state.LastCheckSilent = silent
		m.state.LastCheckedAt = now
		m.notifyLocked()
		m.mu.Unlock()
		m.logf("INFO", "当前已是最新版本 v%s", currentVer)
		return nil
	}

	latestVer := normalizeVersion(rel.Version)
	if latestVer == "" {
		err := errors.New("检查更新失败：远程版本标签为空")
		m.setCheckError(err, silent, now)
		return err
	}

	m.mu.Lock()
	suppressedReason := ""
	if silent {
		if m.persisted.SkippedVersion != "" && latestVer == m.persisted.SkippedVersion {
			suppressedReason = "skipped"
		} else if m.persisted.SnoozedVersion != "" && latestVer == m.persisted.SnoozedVersion &&
			now.Before(m.persisted.snoozedUntil()) {
			suppressedReason = "snoozed"
		}
	}
	if suppressedReason != "" {
		m.recordAttemptLocked(now, false)
		m.pending = nil
		m.state.Status = StatusUpToDate
		m.state.LatestVersion = currentVer
		m.state.ReleaseNotes = ""
		m.state.ReleaseDate = time.Time{}
		m.state.DownloadedBytes = 0
		m.state.TotalBytes = 0
		m.state.Progress = 0
		m.state.Installed = false
		m.state.Error = ""
		m.state.LastCheckSilent = silent
		m.state.LastCheckedAt = now
		m.notifyLocked()
		m.mu.Unlock()
		if suppressedReason == "skipped" {
			m.logf("INFO", "已跳过新版本 v%s", latestVer)
		} else {
			m.logf("INFO", "新版本 v%s 已设置稍后提醒，暂不提示", latestVer)
		}
		return nil
	}

	// A release we are about to surface overrides any earlier skip/snooze choice.
	m.persisted.SkippedVersion = ""
	m.persisted.SnoozedVersion = ""
	m.persisted.SnoozedUntilUnixNano = 0
	m.recordAttemptLocked(now, false)
	m.pending = rel
	m.state = State{
		CurrentVersion:  currentVer,
		Status:          StatusAvailable,
		LatestVersion:   latestVer,
		ReleaseNotes:    rel.Notes,
		ReleaseDate:     rel.Date,
		LastCheckSilent: silent,
		LastCheckedAt:   now,
	}
	m.notifyLocked()
	m.mu.Unlock()

	m.logf("INFO", "发现新版本 v%s", latestVer)
	return nil
}

func (m *Manager) recordAttemptLocked(now time.Time, failed bool) {
	if now.IsZero() {
		now = m.now()
	}
	m.state.LastCheckedAt = now
	if now.IsZero() {
		return
	}
	m.persisted.LastAttemptAtUnixNano = now.UnixNano()
	if failed {
		m.persisted.FailureCount++
	} else {
		m.persisted.FailureCount = 0
	}
	if err := savePersistedState(m.opts.StatePath, m.persisted); err != nil {
		m.logf("WARN", "保存更新状态文件失败：%v", err)
	}
}

func (m *Manager) handleUpdatesDisabled(silent bool) error {
	now := m.now()
	m.mu.Lock()
	m.pending = nil
	m.state = State{CurrentVersion: m.state.CurrentVersion, Status: StatusIdle, LastCheckSilent: silent}
	if !silent {
		m.state.Status = StatusError
		m.state.Error = errUpdatesDisabledMessage
	}
	m.recordAttemptLocked(now, false)
	m.notifyLocked()
	m.mu.Unlock()
	if silent {
		return nil
	}
	m.logf("WARN", "%s", errUpdatesDisabledMessage)
	return mygo.ErrUpdatesDisabled
}

func (m *Manager) setCheckError(err error, silent bool, now time.Time) {
	m.mu.Lock()
	m.recordAttemptLocked(now, true)
	m.state.Status = StatusError
	if m.pending == nil && !m.state.Installed {
		m.state.LatestVersion = ""
	}
	m.state.Error = err.Error()
	m.state.LastCheckSilent = silent
	m.state.LastCheckedAt = now
	m.notifyLocked()
	m.mu.Unlock()
	if !silent {
		m.logf("WARN", "%v", err)
	}
}

// Snooze postpones prompting for the currently available update by d. Silent
// checks suppress the same version until the snooze expires; a manual check
// overrides the snooze and surfaces the update again.
func (m *Manager) Snooze(d time.Duration) error {
	if m == nil {
		return nil
	}
	if d <= 0 {
		d = DefaultSnoozeDuration
	}
	now := m.now()
	m.mu.Lock()
	ver, ok := m.deferrableVersionLocked()
	if !ok {
		m.mu.Unlock()
		return errors.New("当前没有可稍后提醒的更新")
	}
	m.persisted.SnoozedVersion = ver
	m.persisted.SnoozedUntilUnixNano = now.Add(d).UnixNano()
	m.persisted.SkippedVersion = ""
	m.clearPendingUpdateLocked()
	if err := savePersistedState(m.opts.StatePath, m.persisted); err != nil {
		m.logf("WARN", "保存更新状态文件失败：%v", err)
	}
	m.notifyLocked()
	m.mu.Unlock()
	m.logf("INFO", "已推迟新版本 v%s 的提醒至 %s", ver, now.Add(d).Format("2006-01-02 15:04"))
	return nil
}

// SkipCurrent skips prompting for the currently available update version.
// Automatic checks ignore this version until a newer one is published; a
// manual check surfaces it again.
func (m *Manager) SkipCurrent() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	ver, ok := m.deferrableVersionLocked()
	if !ok {
		m.mu.Unlock()
		return errors.New("当前没有可跳过的更新")
	}
	m.persisted.SkippedVersion = ver
	m.persisted.SnoozedVersion = ""
	m.persisted.SnoozedUntilUnixNano = 0
	m.clearPendingUpdateLocked()
	if err := savePersistedState(m.opts.StatePath, m.persisted); err != nil {
		m.logf("WARN", "保存更新状态文件失败：%v", err)
	}
	m.notifyLocked()
	m.mu.Unlock()
	m.logf("INFO", "已跳过新版本 v%s", ver)
	return nil
}

func (m *Manager) deferrableVersionLocked() (string, bool) {
	if m.state.Installed || m.state.Status == StatusChecking || m.state.Status == StatusDownloading ||
		m.state.Status == StatusInstalling || m.state.Status == StatusReady {
		return "", false
	}
	if m.state.Status != StatusAvailable && m.state.Status != StatusError {
		return "", false
	}
	ver := normalizeVersion(m.state.LatestVersion)
	if m.pending != nil {
		ver = normalizeVersion(m.pending.Version)
	}
	if ver == "" {
		return "", false
	}
	return ver, true
}

func (m *Manager) clearPendingUpdateLocked() {
	m.pending = nil
	m.state.Status = StatusUpToDate
	m.state.LatestVersion = m.state.CurrentVersion
	m.state.ReleaseNotes = ""
	m.state.ReleaseDate = time.Time{}
	m.state.DownloadedBytes = 0
	m.state.TotalBytes = 0
	m.state.Progress = 0
	m.state.Installed = false
	m.state.Error = ""
	m.state.LastCheckSilent = true
}

// Download invokes the release's official Install hook with live progress reporting,
// verifying the update signature and staging/replacing the app files on disk.
func (m *Manager) Download(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	switch m.state.Status {
	case StatusChecking, StatusDownloading, StatusInstalling:
		m.mu.Unlock()
		return nil
	}
	if m.state.Installed {
		m.mu.Unlock()
		return nil
	}
	if m.pending == nil || m.pending.Install == nil {
		m.mu.Unlock()
		return errors.New("没有可下载的更新")
	}

	rel := m.pending
	ver := normalizeVersion(rel.Version)
	m.state.Status = StatusDownloading
	m.state.DownloadedBytes = 0
	m.state.TotalBytes = 0
	m.state.Progress = 0
	m.state.Installed = false
	m.state.Error = ""
	m.state.LastCheckSilent = false
	m.notifyLocked()
	m.mu.Unlock()

	var (
		finished   bool
		lastProg   float32 = -1
		lastTotal  int64   = -1
		lastNotify time.Time
	)

	progress := func(downloaded, total int64) {
		if downloaded < 0 {
			downloaded = 0
		}
		var prog float32
		if total > 0 {
			prog = float32(downloaded) / float32(total)
			if prog < 0 {
				prog = 0
			}
			if prog > 1 {
				prog = 1
			}
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		if finished {
			return
		}
		now := time.Now()
		// Official mygo.Updater falls back from delta to full archive when delta patching fails,
		// resetting downloaded bytes and changing total; reset progress smoothly on that transition.
		reset := (lastTotal > 0 && total != lastTotal) || prog < lastProg
		completed := total > 0 && downloaded >= total && lastProg < 1
		shouldNotify := reset || completed || prog-lastProg >= 0.01 || lastNotify.IsZero() || now.Sub(lastNotify) >= 80*time.Millisecond
		if !shouldNotify {
			return
		}
		lastProg, lastTotal, lastNotify = prog, total, now
		m.state.DownloadedBytes = downloaded
		m.state.TotalBytes = total
		m.state.Progress = prog
		m.notifyLocked()
	}

	err := rel.Install(ctx, progress)
	m.mu.Lock()
	finished = true
	if err != nil {
		m.state.Status = StatusError
		m.state.Error = fmt.Sprintf("下载更新失败：%v", err)
		m.state.Progress = 0
		m.state.DownloadedBytes = 0
		m.state.TotalBytes = 0
		m.state.Installed = false
		m.state.LastCheckSilent = false
		m.notifyLocked()
		m.mu.Unlock()
		m.logf("WARN", "下载更新 v%s 失败：%v", ver, err)
		return err
	}

	if m.state.TotalBytes <= 0 && m.state.DownloadedBytes > 0 {
		m.state.TotalBytes = m.state.DownloadedBytes
	}
	m.state.Status = StatusReady
	m.state.Progress = 1
	m.state.Installed = true
	m.state.Error = ""
	m.state.LastCheckSilent = false
	m.notifyLocked()
	m.mu.Unlock()

	m.logf("INFO", "更新 v%s 下载并安装就绪，重启后生效", ver)
	return nil
}

// InstallAndRestart relaunches the application into the already-installed update.
func (m *Manager) InstallAndRestart(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if m.state.Status == StatusInstalling {
		m.mu.Unlock()
		return nil
	}
	if !m.state.Installed {
		m.mu.Unlock()
		return errors.New("更新尚未安装就绪")
	}
	ver := m.state.LatestVersion
	m.state.Status = StatusInstalling
	m.state.Error = ""
	m.state.LastCheckSilent = false
	m.notifyLocked()
	onRelaunch := m.opts.OnRelaunch
	backend := m.opts.Backend
	m.mu.Unlock()

	m.logf("INFO", "正在重启以应用更新 v%s", ver)
	if onRelaunch != nil {
		onRelaunch()
	} else {
		backend.Relaunch()
	}
	return nil
}

// RestartCanceled keeps the installed update actionable if quitting was vetoed.
func (m *Manager) RestartCanceled() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Status == StatusInstalling && m.state.Installed {
		m.state.Status = StatusReady
		m.notifyLocked()
	}
}

func (m *Manager) lastAttemptAt() time.Time {
	if m == nil {
		return time.Time{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.persisted.lastAttemptAt()
}

// nextAutoCheckAt computes when the next automatic check should run.
func (m *Manager) nextAutoCheckAt(interval time.Duration, now time.Time) time.Time {
	if interval <= 0 {
		interval = DefaultCheckInterval
	}
	if m == nil {
		return now.Add(interval)
	}
	m.mu.Lock()
	p := m.persisted
	m.mu.Unlock()

	attempt := p.lastAttemptAt()
	var due time.Time
	switch {
	case attempt.IsZero():
		due = now
	case p.FailureCount > 0:
		due = attempt.Add(failureBackoff(p.FailureCount, interval))
	default:
		due = attempt.Add(interval)
	}
	if p.SnoozedVersion != "" && p.SnoozedUntilUnixNano > 0 {
		snoozeAt := p.snoozedUntil()
		if snoozeAt.Before(due) {
			due = snoozeAt
		}
	}
	return due
}

func failureBackoff(failures int, interval time.Duration) time.Duration {
	steps := [...]time.Duration{15 * time.Minute, time.Hour, 4 * time.Hour, 24 * time.Hour}
	idx := failures - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(steps) {
		idx = len(steps) - 1
	}
	delay := steps[idx]
	if interval > 0 && delay > interval {
		delay = interval
	}
	return delay
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}
