package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/assets"
	"nelan/internal/desktop/updater"
	"nelan/internal/network/routing"
	"nelan/internal/network/tun"
	"nelan/internal/platform"
	"nelan/internal/store"
	"nelan/internal/ui/kit"
)

// PageID identifies a top-level page inside the main floating card.
type PageID string

const (
	PageHome     PageID = "home"
	PageApps     PageID = "apps"
	PageOverride PageID = "override"
	PageLogs     PageID = "logs"
	PageSettings PageID = "settings"

	overrideScopeAllLabel = "全部接入点"
)

type profileModalState struct {
	Profile store.Profile
	IsNew   bool
}

func mustDecodeBitmap(data []byte) *ui.Bitmap {
	b, err := ui.DecodeBitmap(data)
	if err != nil {
		panic("workspace: invalid embedded bitmap: " + err.Error())
	}
	return b
}

var (
	logoBitmap  = mustDecodeBitmap(assets.LogoPNG)
	wordmarkSVG = ui.MustParseSVG([]byte(assets.WordmarkSVG))

	filterPillBaseStyle = style.Of(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Height(28),
		style.Padding(0, 12),
		style.Radius(999),
		style.BorderWidth(1),
		style.BorderColor(kit.Tokens.Border),
		style.Background(kit.Tokens.ControlBg),
		style.TextColor(kit.Tokens.TextSecondary),
		style.FontSize(12),
		style.FontWeight(style.Medium),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.Hover(
			style.Background(kit.Tokens.ControlHover),
			style.BorderColor(kit.Tokens.BorderStrong),
			style.TextColor(kit.Tokens.TextPrimary),
		),
		style.Checked(
			style.Background(kit.Tokens.AccentSoft),
			style.BorderColor(kit.Tokens.AccentBorder),
			style.TextColor(kit.Tokens.AccentFg),
			style.FontWeight(style.Semibold),
		),
		kit.HoverTransition,
	)

	profileProtocols = []struct{ label, id string }{
		{"aTrust", store.ProtocolATrust},
		{"EasyConnect", store.ProtocolEasyConnect},
	}

	profileProtocolLabels = func() []string {
		out := make([]string, len(profileProtocols))
		for i, p := range profileProtocols {
			out[i] = p.label
		}
		return out
	}()

	loginMethods = []struct{ label, id string }{
		{"账号密码", "auth/psw"},
		{"短信验证码", "auth/smsCheckCode"},
		{"浏览器登录（CAS）", "auth/cas"},
		{"浏览器登录（OAuth2）", "auth/httpsOauth2"},
	}

	loginMethodLabels = func() []string {
		out := make([]string, len(loginMethods))
		for i, m := range loginMethods {
			out[i] = m.label
		}
		return out
	}()

	updateBadgeTransition = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: kit.DurFast, Ease: kit.EaseOut},
		Opacity:   true,
		Pose:      true,
		Colors:    true,
	})

	updateBadgeBaseStyle = style.Of(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Gap(5),
		style.Height(22),
		style.Padding(0, 10),
		style.Radius(999),
		style.BorderWidth(1),
		style.FontSize(11.5),
		style.FontWeight(style.Medium),
		style.NoShrink(true),
		style.Overflow(style.Clip),
		style.Cursor(style.CursorPointer),
		style.Disabled(style.Cursor(style.CursorDefault)),
		style.Enter(style.Opacity(0), style.Scale(0.95)),
		style.Exit(style.Opacity(0), style.Scale(0.95)),
		updateBadgeTransition,
	)

	updateBadgeAccentStyle = style.Of(
		style.Background(kit.Tokens.AccentSoft),
		style.BorderColor(kit.Tokens.AccentBorder),
		style.TextColor(kit.Tokens.AccentFg),
		style.Hover(style.Background(kit.Tokens.AccentSoftHover)),
		style.Pressed(style.Scale(0.97)),
	)

	updateBadgeReadyStyle = style.Of(
		style.Background(kit.Tokens.SuccessSoft),
		style.BorderColor(kit.Tokens.Success.Alpha(0.32)),
		style.TextColor(kit.Tokens.Success),
		style.Hover(style.Background(kit.Tokens.SuccessSoft)),
		style.Pressed(style.Scale(0.97)),
	)
)

// Controller exposes thread-safe UI actions so the desktop app (tray, window close,
// OS notifications) can trigger workspace modals cleanly.
type Controller struct {
	mu                  sync.Mutex
	onQuit              func()
	onFocusChallenge    func(string)
	onSyncNetwork       func()
	onShowSettings      func()
	onClientCommand     func(clientCommand)
	pendingQuit         bool
	pendingFocusProfile string
	pendingShowSettings bool
}

// RequestQuit opens the quit confirmation modal. Safe from any goroutine.
func (ctrl *Controller) RequestQuit() {
	if ctrl == nil {
		return
	}
	ctrl.mu.Lock()
	fn := ctrl.onQuit
	if fn == nil {
		ctrl.pendingQuit = true
	}
	ctrl.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// FocusProfileChallenge brings the user to the active challenge modal for profileID
// (or Home if no challenge is currently pending). Safe from any goroutine.
func (ctrl *Controller) FocusProfileChallenge(profileID string) {
	if ctrl == nil {
		return
	}
	ctrl.mu.Lock()
	fn := ctrl.onFocusChallenge
	if fn == nil {
		ctrl.pendingFocusProfile = profileID
	}
	ctrl.mu.Unlock()
	if fn != nil {
		fn(profileID)
	}
}

// SyncNetworkState refreshes UI switches (System Proxy / TUN) from live state.
// Safe from any goroutine.
func (ctrl *Controller) SyncNetworkState() {
	if ctrl == nil {
		return
	}
	ctrl.mu.Lock()
	fn := ctrl.onSyncNetwork
	ctrl.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// ShowSettings brings the main window to the Settings page, where update
// actions such as snooze and skip are available. Safe from any goroutine.
func (ctrl *Controller) ShowSettings() {
	if ctrl == nil {
		return
	}
	ctrl.mu.Lock()
	fn := ctrl.onShowSettings
	if fn == nil {
		ctrl.pendingShowSettings = true
	}
	ctrl.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (ctrl *Controller) bind(onQuit func(), onFocusChallenge func(string), onSyncNetwork func(), onShowSettings func()) {
	ctrl.mu.Lock()
	ctrl.onQuit = onQuit
	ctrl.onFocusChallenge = onFocusChallenge
	ctrl.onSyncNetwork = onSyncNetwork
	ctrl.onShowSettings = onShowSettings
	quit := ctrl.pendingQuit
	focus := ctrl.pendingFocusProfile
	showSettings := ctrl.pendingShowSettings
	ctrl.pendingQuit = false
	ctrl.pendingFocusProfile = ""
	ctrl.pendingShowSettings = false
	ctrl.mu.Unlock()
	if showSettings && onShowSettings != nil {
		onShowSettings()
	}
	if focus != "" && onFocusChallenge != nil {
		onFocusChallenge(focus)
	}
	if quit && onQuit != nil {
		onQuit()
	}
}

func (ctrl *Controller) unbind() {
	ctrl.mu.Lock()
	ctrl.onQuit = nil
	ctrl.onFocusChallenge = nil
	ctrl.onSyncNetwork = nil
	ctrl.onShowSettings = nil
	ctrl.onClientCommand = nil
	ctrl.mu.Unlock()
}

// TUNAccess is offered by the macOS route manager. Installing a reusable
// grant and starting a tunnel are separate user actions.
type TUNAccess interface {
	TUNAccessInstalled() bool
	SetTUNAccess(ctx context.Context, enable bool, prefixes []netip.Prefix) error
}

// NetworkOptions configures platform/network dependencies and lifecycle callbacks.
type NetworkOptions struct {
	Client          *ClientOptions
	OpenAtLogin     func() bool
	SetOpenAtLogin  func(bool) error
	SetTrayIcon     func(monochrome bool) error
	Proxy           *app.ProxyMode
	TUN             *app.TunMode
	TUNAccess       TUNAccess
	SOCKS           *app.SOCKSManager
	Updater         *updater.Manager
	StartupError    string
	Controller      *Controller
	OnConfirmQuit   func()
	RelaunchAsAdmin func() error
	// TriggerUpdateCheck nudges the updater scheduler to check now if due.
	TriggerUpdateCheck func()
}

type workspace struct {
	client  *clientView
	service *app.Service
	options NetworkOptions
	ctx     context.Context

	activePage       *ui.Signal[PageID]
	sidebarCollapsed *ui.Signal[bool]
	titleBar         ui.Reader[ui.TitleBar]

	state       *ui.Signal[app.State]
	stats       *ui.Signal[app.TrafficStats]
	logs        *ui.Signal[[]app.LogEntry]
	updateState *ui.Signal[updater.State]

	busy            *ui.Signal[bool]
	proxyBusy       *ui.Signal[bool]
	tunBusy         *ui.Signal[bool]
	proxyOn         *ui.Signal[bool]
	tunOn           *ui.Signal[bool]
	tunConflict     *ui.Signal[*platform.RouteConflictError]
	tunNeedElevate  *ui.Signal[bool]
	tunElevating    *ui.Signal[bool]
	accessInstalled *ui.Signal[bool]
	accessAction    *ui.Signal[string]
	rememberMode    *ui.Signal[bool]
	startupMode     store.NetworkMode

	socksAddr    *ui.Signal[string]
	socksEnabled *ui.Signal[bool]
	socksErr     *ui.Signal[string]
	profileSOCKS *ui.Signal[map[string]app.ProfileSOCKSStatus]

	appsTabID            *ui.Signal[string]
	appsSearch           *ui.Signal[string]
	appsFilter           *ui.Signal[string]
	appsSearchEl         ui.Element
	form                 *ui.Signal[*profileModalState]
	deleteTarget         *ui.Signal[*store.Profile]
	loginPasswordTarget  *ui.Signal[string]
	changePasswordTarget *ui.Signal[string]

	challengeOpen      *ui.Signal[bool]
	challengeProfileID *ui.Signal[string]
	quitOpen           *ui.Signal[bool]

	autoScrollLogs *ui.Signal[bool]
	logsLevel      *ui.Signal[string]
	logsSearch     *ui.Signal[string]
	logsSearchEl   ui.Element

	overrideFormat      *ui.Signal[string]
	overrideScopeID     *ui.Signal[string]
	overrideProxyName   *ui.Signal[string]
	overrideNoResolve   *ui.Signal[bool]
	overrideComments    *ui.Signal[bool]
	overrideOnlyEnabled *ui.Signal[bool]
	overrideOnlyOnline  *ui.Signal[bool]
	overrideWholeZones  *ui.Signal[bool]
	overrideTestInput   *ui.Signal[string]
	overrideTestResult  *ui.Signal[*app.RouteTestResult]
	overrideSearchEl    ui.Element

	// Optional test hook to intercept per-app toggle calls in unit tests.
	setAppEnabled func(profileID, appID string, enable bool) error
}

// View returns the root MyGo UI view function for nelan.
func View(service *app.Service, socks string, options NetworkOptions) func() {
	return func() {
		c := ui.Current()
		c.SetThemes(kit.LightTheme(), kit.DarkTheme())

		// Subscribe before taking initial snapshots so no startup state/log updates
		// (e.g. from StartAutoLogin) are missed between reading and watching.
		stateCh, unsubState := service.Subscribe()
		logCh, unsubLogs := service.Logs().Subscribe()
		ui.OnCleanup(unsubState)
		ui.OnCleanup(unsubLogs)

		var updateCh <-chan struct{}
		var unsubUpdate func()
		initialUpdate := updater.State{CurrentVersion: updater.DefaultVersion, Status: updater.StatusIdle}
		if options.Updater != nil {
			updateCh, unsubUpdate = options.Updater.Subscribe()
			ui.OnCleanup(unsubUpdate)
			initialUpdate = options.Updater.State()
		}

		state := service.State()
		logEntries := service.Logs().Entries()
		initialTab := pickDefaultAppsTab(state, "")
		initialChallengeID := ""
		for _, p := range state.Profiles {
			if p.Pending != nil {
				initialChallengeID = p.ID
				break
			}
		}

		socksAddr := socks
		socksEnabled := socks != ""
		socksErr := ""
		if options.SOCKS != nil {
			if addr := options.SOCKS.Address(); addr != "" {
				socksAddr = addr
			}
			socksEnabled = options.SOCKS.Enabled()
			socksErr = options.SOCKS.Error()
		}
		initialProfileSOCKS := map[string]app.ProfileSOCKSStatus{}
		if options.SOCKS != nil {
			initialProfileSOCKS = options.SOCKS.Profiles()
		} else {
			initialProfileSOCKS = fallbackProfileSOCKS(service)
		}

		lastMode := service.LastNetworkMode()
		w := &workspace{
			service: service,
			options: options,

			activePage:       ui.NewSignal(PageHome),
			sidebarCollapsed: ui.NewSignal(options.Client != nil && service.Appearance().Collapsed),

			state:       ui.NewSignalFunc(state, nil),
			stats:       ui.NewSignal(state.Stats),
			logs:        ui.NewSignalFunc(logEntries, nil),
			updateState: ui.NewSignal(initialUpdate),

			busy:            ui.NewSignal(false),
			proxyBusy:       ui.NewSignal(false),
			tunBusy:         ui.NewSignal(false),
			proxyOn:         ui.NewSignal(options.Proxy != nil && options.Proxy.Active()),
			tunOn:           ui.NewSignal(options.TUN != nil && options.TUN.Active()),
			tunConflict:     ui.NewSignal[*platform.RouteConflictError](nil),
			tunNeedElevate:  ui.NewSignal(false),
			tunElevating:    ui.NewSignal(false),
			accessInstalled: ui.NewSignal(options.TUNAccess != nil && options.TUNAccess.TUNAccessInstalled()),
			accessAction:    ui.NewSignal(""),
			rememberMode:    ui.NewSignal(lastMode != store.ModeForget),
			startupMode:     lastMode,

			socksAddr:    ui.NewSignal(socksAddr),
			socksEnabled: ui.NewSignal(socksEnabled),
			socksErr:     ui.NewSignal(socksErr),
			profileSOCKS: ui.NewSignalFunc(initialProfileSOCKS, maps.Equal),

			appsTabID:            ui.NewSignal(initialTab),
			appsSearch:           ui.NewSignal(""),
			appsFilter:           ui.NewSignal("all"),
			form:                 ui.NewSignal[*profileModalState](nil),
			deleteTarget:         ui.NewSignal[*store.Profile](nil),
			loginPasswordTarget:  ui.NewSignal(""),
			changePasswordTarget: ui.NewSignal(""),

			challengeOpen:      ui.NewSignal(initialChallengeID != ""),
			challengeProfileID: ui.NewSignal(initialChallengeID),
			quitOpen:           ui.NewSignal(false),

			autoScrollLogs: ui.NewSignal(true),
			logsLevel:      ui.NewSignal(""),
			logsSearch:     ui.NewSignal(""),

			overrideFormat:      ui.NewSignal(string(routing.OverrideJS)),
			overrideScopeID:     ui.NewSignal(""),
			overrideProxyName:   ui.NewSignal("nelan"),
			overrideNoResolve:   ui.NewSignal(true),
			overrideComments:    ui.NewSignal(true),
			overrideOnlyEnabled: ui.NewSignal(true),
			overrideOnlyOnline:  ui.NewSignal(true),
			overrideWholeZones:  ui.NewSignal(false),
			overrideTestInput:   ui.NewSignal(""),
			overrideTestResult:  ui.NewSignalFunc[*app.RouteTestResult](nil, nil),
		}

		ctx, cancel := context.WithCancel(context.Background())
		w.ctx = ctx
		ui.OnCleanup(cancel)
		if options.Client != nil && options.Client.Manager != nil {
			w.client = newClientView(w)
			w.client.viewport = c.Size()
		}

		if options.Controller != nil {
			options.Controller.bind(
				func() {
					c.Post(func() {
						if ctx.Err() == nil {
							w.quitOpen.Set(true)
						}
					})
				},
				func(profileID string) {
					c.Post(func() {
						if ctx.Err() != nil {
							return
						}
						if profileID != "" {
							p := lookup(w.service.State(), profileID)
							if p.Pending != nil {
								w.challengeProfileID.Set(profileID)
								w.challengeOpen.Set(true)
								return
							}
						}
						if w.client != nil {
							w.client.navigate(PageAccess)
						} else {
							w.activePage.Set(PageHome)
						}
					})
				},
				func() {
					if ctx.Err() == nil {
						w.postNetworkState(c)
					}
				},
				func() {
					c.Post(func() {
						if ctx.Err() == nil {
							w.activePage.Set(PageSettings)
						}
					})
				},
			)
			ui.OnCleanup(options.Controller.unbind)
		}

		go w.watchBackend(c, ctx, state.Stats, stateCh, unsubState, logCh, unsubLogs, updateCh, unsubUpdate)

		w.render()
		c.Post(func() { w.restoreNetworkMode(w.state.Peek()) })
	}
}

func (w *workspace) watchBackend(
	c *ui.Context,
	ctx context.Context,
	lastStats app.TrafficStats,
	stateCh <-chan struct{},
	unsubState func(),
	logCh <-chan struct{},
	unsubLogs func(),
	updateCh <-chan struct{},
	unsubUpdate func(),
) {
	defer unsubState()
	defer unsubLogs()
	if unsubUpdate != nil {
		defer unsubUpdate()
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var tunStopped <-chan struct{}
	if w.options.TUN != nil {
		tunStopped = w.options.TUN.UnexpectedStops()
	}

	for {
		select {
		case <-tunStopped:
			w.postNetworkState(c)
			c.Post(func() {
				if ctx.Err() == nil {
					kit.ToastWarning(c, "TUN 设备意外停止，请检查网络状态和日志")
				}
			})
		case <-stateCh:
			next := w.service.State()
			lastStats = next.Stats
			c.Post(func() {
				if ctx.Err() != nil {
					return
				}
				prev := w.state.Peek()
				w.state.Set(next)
				w.stats.Set(next.Stats)
				w.handleStateTransition(prev, next, c)
				w.restoreNetworkMode(next)
			})
		case <-logCh:
			entries := w.service.Logs().Entries()
			c.Post(func() {
				if ctx.Err() == nil {
					w.logs.Set(entries)
				}
			})
		case <-updateCh:
			next := w.options.Updater.State()
			c.Post(func() {
				if ctx.Err() != nil {
					return
				}
				prev := w.updateState.Peek()
				w.updateState.Set(next)
				w.handleUpdateTransition(prev, next, c)
			})
		case <-ticker.C:
			cur := w.service.Stats()
			if cur != lastStats {
				lastStats = cur
				c.Post(func() {
					if ctx.Err() == nil {
						w.stats.Set(cur)
					}
				})
			}
		case <-ctx.Done():
			return
		}
	}
}

// A snoozed release and a download prompt for that release must not be
// visible together. Keep other notifications, including network errors.
const updateToastID = "app-update"

func updateToast(c *ui.Context, kind, title string) {
	c.AddToast(ui.Toast{ID: updateToastID, Type: kind, Title: title})
}

func (w *workspace) handleUpdateTransition(prev, next updater.State, c *ui.Context) {
	switch {
	case next.Status == updater.StatusAvailable && (prev.Status != updater.StatusAvailable || prev.LatestVersion != next.LatestVersion):
		updateToast(c, "info", "发现新版本 v"+next.LatestVersion+"，点击左上角更新提示或在设置中下载")
	case next.Status == updater.StatusReady && prev.Status != updater.StatusReady:
		updateToast(c, "success", "新版本 v"+next.LatestVersion+" 已下载完成，点击即可安装并重启")
	case !next.LastCheckSilent && next.Status == updater.StatusUpToDate && prev.Status != updater.StatusUpToDate:
		updateToast(c, "success", "当前已是最新版本")
	case !next.LastCheckSilent && next.Status == updater.StatusError && next.Error != "" && (prev.Status != updater.StatusError || prev.Error != next.Error):
		updateToast(c, "error", next.Error)
	case prev.Status != next.Status && (next.Status == updater.StatusChecking || next.Status == updater.StatusDownloading || next.Status == updater.StatusInstalling):
		c.CloseToast(updateToastID)
	}
}

func (w *workspace) handleStateTransition(prev, next app.State, c *ui.Context) {
	prevByID := make(map[string]app.ProfileState, len(prev.Profiles))
	for _, p := range prev.Profiles {
		prevByID[p.ID] = p
	}

	activeChallengeID := w.challengeProfileID.Peek()
	if activeChallengeID != "" {
		activeProfile := lookup(next, activeChallengeID)
		if activeProfile.ID == "" || activeProfile.Status == app.Online || activeProfile.Status == app.Offline {
			w.challengeProfileID.Set("")
			w.challengeOpen.Set(false)
			activeChallengeID = ""
		}
	}

	for _, p := range next.Profiles {
		old, hadOld := prevByID[p.ID]

		if hadOld && old.Status != app.Online && p.Status == app.Online {
			if p.Problem != "" {
				kit.ToastWarning(c, "接入点「"+p.Name+"」已连接，"+p.Problem)
			} else {
				kit.ToastSuccess(c, "接入点「"+p.Name+"」已连接")
			}
		} else if hadOld && p.Status == app.Offline && p.Problem != "" && (old.Status == app.Connecting || p.Problem != old.Problem) {
			if p.AwaitingApproval {
				kit.ToastInfo(c, "接入点「"+p.Name+"」"+p.Problem)
			} else {
				kit.ToastError(c, "接入点「"+p.Name+"」连接失败："+p.Problem)
			}
		}

		if p.Pending != nil {
			hadPrompt := hadOld && old.Pending != nil
			isNewPrompt := !hadPrompt || old.Pending.ID != p.Pending.ID
			noModalOpen := !w.challengeOpen.Peek() || activeChallengeID == ""
			if (isNewPrompt && noModalOpen) || p.ID == activeChallengeID {
				activeChallengeID = p.ID
				w.challengeProfileID.Set(p.ID)
				w.challengeOpen.Set(true)
			}
		}
	}

	// If no challenge modal is open but a profile has a pending prompt (for
	// example, queued while another profile's modal was open), surface it now.
	if !w.challengeOpen.Peek() || activeChallengeID == "" {
		for _, p := range next.Profiles {
			if p.Pending != nil {
				w.challengeProfileID.Set(p.ID)
				w.challengeOpen.Set(true)
				break
			}
		}
	}

	// Keep Apps tab selection valid across additions/removals.
	curTab := w.appsTabID.Peek()
	tabValid := false
	for _, p := range next.Profiles {
		if p.ID == curTab {
			tabValid = true
			break
		}
	}
	if !tabValid {
		w.appsTabID.Set(pickDefaultAppsTab(next, ""))
	}

	if id := w.overrideScopeID.Peek(); id != "" && lookup(next, id).ID == "" {
		w.overrideScopeID.Set("")
	}
}

func pickDefaultAppsTab(state app.State, preferred string) string {
	if preferred != "" {
		for _, p := range state.Profiles {
			if p.ID == preferred {
				return preferred
			}
		}
	}
	for _, p := range state.Profiles {
		if p.Status == app.Online {
			return p.ID
		}
	}
	if len(state.Profiles) > 0 {
		return state.Profiles[0].ID
	}
	return ""
}

func (w *workspace) openNewProfileModal() {
	w.form.Set(&profileModalState{
		Profile: store.Profile{
			ID:       rand.Text(),
			Method:   "auth/psw",
			Remember: true,
		},
		IsNew: true,
	})
}

func (w *workspace) focusActiveSearch() {
	switch w.activePage.Peek() {
	case PageApps:
		if w.appsSearchEl.Valid() {
			w.appsSearchEl.Focus()
		}
	case PageOverride:
		if w.overrideSearchEl.Valid() {
			w.overrideSearchEl.Focus()
		}
	case PageLogs:
		if w.logsSearchEl.Valid() {
			w.logsSearchEl.Focus()
		}
	}
}

func (w *workspace) render() {
	c := ui.Current()
	w.titleBar = c.TitleBar()

	if w.client != nil {
		w.client.shortcuts()
	} else {
		ui.Shortcut(ui.Cmd, ui.Key1, func() { w.activePage.Set(PageHome) })
		ui.Shortcut(ui.Cmd, ui.Key2, func() { w.activePage.Set(PageApps) })
		ui.Shortcut(ui.Cmd, ui.Key3, func() { w.activePage.Set(PageOverride) })
		ui.Shortcut(ui.Cmd, ui.Key4, func() { w.activePage.Set(PageLogs) })
		ui.Shortcut(ui.Cmd, ui.Key5, func() { w.activePage.Set(PageSettings) })
		ui.Shortcut(ui.Cmd, ui.KeyB, func() { w.sidebarCollapsed.Set(!w.sidebarCollapsed.Peek()) })
		ui.Shortcut(ui.Cmd, ui.KeyN, func() {
			if w.form.Peek() == nil {
				w.openNewProfileModal()
			}
		})
		ui.Shortcut(ui.Cmd, ui.KeyF, w.focusActiveSearch)
	}

	hasTitlebarUpdate := func() bool {
		return shouldShowUpdateBadge(w.updateState.Get())
	}

	ui.Column().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(kit.Tokens.WindowBg),
	).Children(func() {
		ui.Row().Key("window-titlebar").DragWindow().Style(
			style.Width(style.Fill),
			style.Align(style.Center),
			style.NoShrink(true),
			style.Dynamic(func() style.Attr {
				b := w.titleBar.Get()
				h := b.Height
				if hasTitlebarUpdate() {
					h = max(h, 32)
				} else if h <= 0 {
					h = 12
				}
				return style.Of(
					style.Height(h),
					style.PaddingLeft(max(b.Left+8, 12)),
					style.PaddingRight(max(b.Right+8, 12)),
				)
			}),
		).Children(func() {
			ui.Show(hasTitlebarUpdate, func() {
				w.renderTitlebarUpdateBadge(c)
			})
		})

		ui.Row().Style(
			style.Width(style.Fill),
			style.Grow(1),
			style.MinHeight(0),
		).Children(func() {
			if w.client != nil {
				w.client.sidebar()
			} else {
				w.renderSidebar()
			}
			ui.Box().Style(
				style.Grow(1),
				style.MinWidth(0),
				style.Height(style.Fill),
				style.PaddingTop(0),
				style.PaddingRight(12),
				style.PaddingBottom(12),
				style.PaddingLeft(2),
				style.Background(kit.Tokens.WindowBg),
				style.ZIndex(1),
			).Children(func() {
				kit.FloatingMainCard(func() {
					ui.DynamicOn(w.activePage.Get, func(page PageID) {
						ui.Column().Style(
							style.Width(style.Fill),
							style.Height(style.Fill),
							kit.PageTransition,
							style.Enter(style.Opacity(0)),
						).Children(func() {
							if w.client != nil {
								w.client.page(page)
								return
							}
							switch page {
							case PageApps:
								w.renderAppsPage()
							case PageOverride:
								w.renderOverridePage()
							case PageLogs:
								w.renderLogsPage()
							case PageSettings:
								w.renderSettingsPage()
							default:
								w.renderHomePage()
							}
						})
					})
				},
					style.Width(style.Fill),
					style.Height(style.Fill),
					style.Padding(0),
					style.Gap(0),
					style.Overflow(style.Clip),
				).Key("main-card").Label("main-card")
			})
		})

		if w.client == nil {
			kit.MountToastViewport()
		} else {
			// A toast stays open while hovered. Reserve the bottom action row
			// on editing pages, but keep confirmations clear in short windows.
			kit.MountToastViewport(style.When(func() bool {
				if w.client.question.Get() != nil || w.client.search.Get() {
					return false
				}
				switch w.activePage.Get() {
				case PageSubscriptions, PageReview, PageEditor, PageSync:
					return true
				}
				return false
			}, style.Bottom(88)))
		}
	})

	w.renderProfileModal()
	w.renderDeleteProfileModal()
	w.renderLoginPasswordModal()
	w.renderChangePasswordModal()
	w.renderChallengeModal()
	w.renderQuitModal()
	if w.client != nil {
		w.client.dialogs()
	}
}

type filterOption struct {
	id    string
	label string
	key   string
}

func renderFilterPills(selected *ui.Signal[string], options []filterOption) {
	ui.RadioGroup(func() {
		for _, opt := range options {
			o := opt
			ui.RadioBase(selected, o.id).
				Label(o.label).
				Key(o.key).
				BaseStyle(filterPillBaseStyle).
				Children(func() {
					ui.Text(o.label).Style(style.SingleLine(true), style.NoWrap(true))
				})
		}
	}).Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.NoShrink(true))
}

func renderCopyButton(key, initialLabel string, disabled func() bool, getText func() (string, string)) ui.Element {
	c := ui.Current()
	copied := ui.NewSignal(false)
	var resetTimer func()
	ui.OnCleanup(func() {
		if resetTimer != nil {
			resetTimer()
		}
	})

	return kit.Button(func() string {
		if copied.Get() {
			return "已复制"
		}
		return initialLabel
	},
		kit.WithVariant(kit.ButtonSecondary),
		kit.WithSize(kit.SizeSM),
		kit.WithDynamicIcon(func() *ui.SVG {
			if copied.Get() {
				return kit.IconCheck
			}
			return kit.IconCopy
		}),
		kit.WithKey(key),
		kit.WithDisabled(disabled),
		kit.WithOnClick(func() {
			text, toastMsg := getText()
			if text == "" {
				return
			}
			c.Clipboard().SetText(text)
			if resetTimer != nil {
				resetTimer()
			}
			copied.Set(true)
			resetTimer = c.After(1500*time.Millisecond, func() {
				copied.Set(false)
			})
			if toastMsg != "" {
				kit.ToastSuccess(c, toastMsg)
			}
		}),
	)
}

func (w *workspace) run(action func() error, done func()) {
	if w.busy.Peek() {
		return
	}
	w.busy.Set(true)
	c := ui.Current()
	go func() {
		err := action()
		c.Post(func() {
			if w.ctx.Err() != nil {
				return
			}
			w.busy.Set(false)
			if err != nil {
				kit.ToastError(c, err.Error())
				return
			}
			if done != nil {
				done()
			}
		})
	}()
}

func (w *workspace) promptForLoginPassword(p app.ProfileState) bool {
	if p.Method != "" && p.Method != "auth/psw" {
		return false
	}
	available, err := w.service.PasswordAvailable(p.ID)
	if err != nil {
		kit.ToastWarning(ui.Current(), err.Error())
	}
	if !available {
		w.loginPasswordTarget.Set(p.ID)
	}
	return !available
}

func (w *workspace) startConnect(id string) {
	p := lookup(w.state.Peek(), id)
	if p.ID == "" {
		return
	}
	if w.promptForLoginPassword(p) {
		return
	}
	w.run(func() error { return w.service.Connect(id, "") }, nil)
}

func (w *workspace) cancelLogin(id string, c *ui.Context) {
	if id == "" {
		return
	}
	go func() {
		err := w.service.Disconnect(id, false)
		if err != nil {
			c.Post(func() {
				if w.ctx.Err() == nil {
					kit.ToastError(c, err.Error())
				}
			})
		}
	}()
}

// Wait for connected profiles and, for TUN, a usable route plan. A rejected
// prompt or route conflict must not retry on each backend notification.
func (w *workspace) restoreNetworkMode(state app.State) {
	if v := w.client; v != nil && !v.startupChecked {
		// Allow the local core to finish checking its route journal first.
		return
	}
	if v := w.client; v != nil && (v.doc.Peek() != nil || v.state.Peek().Terminal || v.state.Peek().NetworkRecovery != 0 || !v.enabled.Peek()) {
		w.startupMode = store.ModeForget
		return
	}
	mode := w.startupMode
	if w.ctx.Err() != nil || (mode != store.ModeProxy && mode != store.ModeTUN) {
		return
	}
	if w.tunOn.Peek() || w.proxyOn.Peek() || w.tunBusy.Peek() || w.proxyBusy.Peek() || w.service.LastNetworkMode() != mode {
		w.startupMode = store.ModeForget
		return
	}
	online := false
	for _, p := range state.Profiles {
		if mode == store.ModeTUN && p.Status == app.Connecting && p.AutoLogin {
			return
		}
		online = online || p.Status == app.Online
	}
	if !online || mode == store.ModeTUN && len(w.service.IPv4Routes()) == 0 {
		return
	}
	w.startupMode = store.ModeForget
	if mode == store.ModeTUN {
		w.setTUN(true, nil)
	} else {
		w.toggleSystemProxy()
	}
}

func (w *workspace) toggleSystemProxy() {
	if v := w.client; v != nil {
		if v.state.Peek().NetworkRecovery != 0 {
			v.navigate(PageHome)
			return
		}
		if v.state.Peek().Terminal {
			v.navigate(PageDevices)
			return
		}
		if v.state.Peek().Running {
			v.toggle("系统代理")
			return
		}
		if ui.Untrack(v.busy) || !v.enabled.Peek() {
			return
		}
	}
	if w.options.Proxy == nil || w.proxyBusy.Peek() || w.tunBusy.Peek() {
		return
	}
	enabled := !w.proxyOn.Peek()
	w.startupMode = store.ModeForget
	w.proxyBusy.Set(true)
	c := ui.Current()
	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, 20*time.Second)
		defer cancel()
		wasTUNActive := enabled && w.options.TUN != nil && w.options.TUN.Active()
		var err error
		if wasTUNActive {
			if tunErr := w.options.TUN.Set(ctx, false); tunErr != nil {
				err = fmt.Errorf("关闭 TUN 失败，未启用系统代理：%w", tunErr)
			}
		}
		if err == nil {
			err = w.options.Proxy.Set(ctx, enabled)
			if err != nil && wasTUNActive && !w.options.Proxy.Active() {
				restore, stop := context.WithTimeout(w.ctx, app.TunStartTimeout())
				defer stop()
				err = errors.Join(err, w.options.TUN.Restore(restore))
			}
		}
		if err == nil {
			w.service.RecordNetworkMode(w.options.Proxy, w.options.TUN)
		}
		proxyActive := w.options.Proxy != nil && w.options.Proxy.Active()
		tunActive := w.options.TUN != nil && w.options.TUN.Active()
		c.Post(func() {
			if w.ctx.Err() != nil {
				return
			}
			w.proxyOn.Set(proxyActive)
			w.tunOn.Set(tunActive)
			if !tunActive {
				w.tunConflict.Set(nil)
			}
			w.proxyBusy.Set(false)
			if err != nil {
				kit.ToastError(c, err.Error())
				return
			}
			if enabled {
				kit.ToastSuccess(c, "系统代理已启用")
			} else {
				kit.ToastInfo(c, "系统代理已关闭")
			}
		})
	}()
}

func (w *workspace) toggleTUN() {
	if v := w.client; v != nil {
		if v.state.Peek().Terminal || v.state.Peek().Running {
			kit.ToastWarning(v.c, "请先停止本机内核或解除远程出口，再启用安全接入专用 TUN")
			return
		}
		if ui.Untrack(v.busy) || !v.enabled.Peek() {
			return
		}
	}
	w.setTUN(!w.tunOn.Peek(), nil)
}

func (w *workspace) setTUN(enabled bool, retry *platform.RouteConflictError) {
	if v := w.client; v != nil && enabled && (v.state.Peek().NetworkRecovery != 0 || !v.startupChecked) {
		v.navigate(PageHome)
		return
	}
	if w.options.TUN == nil || w.tunBusy.Peek() || w.proxyBusy.Peek() {
		return
	}
	if retry != nil && (w.tunConflict.Peek() != retry || w.tunOn.Peek()) {
		return
	}
	w.startupMode = store.ModeForget
	w.tunBusy.Set(true)
	w.tunNeedElevate.Set(false)
	c := ui.Current()
	go func() {
		timeout := 30 * time.Second
		if enabled {
			timeout = app.TunStartTimeout()
		}
		ctx, cancel := context.WithTimeout(w.ctx, timeout)
		defer cancel()
		wasProxyActive := enabled && w.options.Proxy != nil && w.options.Proxy.Active()
		var err error
		if wasProxyActive {
			if proxyErr := w.options.Proxy.Set(ctx, false); proxyErr != nil {
				err = fmt.Errorf("关闭系统代理失败，未启用 TUN：%w", proxyErr)
			}
		}
		if err == nil {
			if retry != nil {
				err = w.options.TUN.EnableOnly(ctx, retry.Remaining)
			} else {
				err = w.options.TUN.Set(ctx, enabled)
			}
			if err != nil && wasProxyActive && !w.options.TUN.Active() {
				restore, stop := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
				defer stop()
				err = errors.Join(err, w.options.Proxy.Set(restore, true))
			}
		}
		if err == nil {
			w.service.RecordNetworkMode(w.options.Proxy, w.options.TUN)
		}
		proxyActive := w.options.Proxy != nil && w.options.Proxy.Active()
		tunActive := w.options.TUN != nil && w.options.TUN.Active()
		c.Post(func() {
			if w.ctx.Err() != nil {
				return
			}
			w.proxyOn.Set(proxyActive)
			w.tunOn.Set(tunActive)
			w.tunBusy.Set(false)
			if retry == nil || tunActive {
				w.tunConflict.Set(nil)
			}
			if err != nil {
				var conflict *platform.RouteConflictError
				if enabled && !tunActive && errors.As(err, &conflict) && len(conflict.Existing) > 0 {
					if retry != nil {
						conflict = &platform.RouteConflictError{
							Existing:  append(slices.Clone(retry.Existing), conflict.Existing...),
							Remaining: conflict.Remaining,
						}
					}
					w.tunConflict.Set(conflict)
					if !wasProxyActive || proxyActive {
						return
					}
				}
				if errors.Is(err, platform.ErrElevationCanceled) && (!wasProxyActive || proxyActive) {
					kit.ToastInfo(c, "已取消 TUN 管理员授权")
					return
				}
				if enabled && (w.options.RelaunchAsAdmin != nil || runtime.GOOS != "darwin") && (errors.Is(err, tun.ErrPermission) || errors.Is(err, os.ErrPermission)) {
					w.tunNeedElevate.Set(true)
				}
				kit.ToastError(c, err.Error())
				return
			}
			if enabled {
				w.tunConflict.Set(retry)
				kit.ToastSuccess(c, "TUN 模式已启用")
			} else {
				kit.ToastInfo(c, "TUN 模式已关闭")
			}
		})
	}()
}

func (w *workspace) relaunchAsAdmin() {
	if w.options.RelaunchAsAdmin == nil || w.tunElevating.Peek() {
		return
	}
	w.tunElevating.Set(true)
	c := ui.Current()
	relaunch := w.options.RelaunchAsAdmin
	go func() {
		err := relaunch()
		c.Post(func() {
			if w.ctx.Err() != nil {
				return
			}
			w.tunElevating.Set(false)
			if err != nil {
				if errors.Is(err, platform.ErrElevationCanceled) {
					kit.ToastInfo(c, err.Error())
					return
				}
				kit.ToastError(c, err.Error())
			}
		})
	}()
}

func (w *workspace) postNetworkState(c *ui.Context) {
	proxyActive := w.options.Proxy != nil && w.options.Proxy.Active()
	tunActive := w.options.TUN != nil && w.options.TUN.Active()
	c.Post(func() {
		if w.ctx.Err() == nil {
			wasActive := w.tunOn.Peek()
			w.proxyOn.Set(proxyActive)
			w.tunOn.Set(tunActive)
			if wasActive && !tunActive {
				w.tunConflict.Set(nil)
			}
		}
	})
}

func (w *workspace) applySOCKSSettings(next store.Settings) error {
	if w.options.SOCKS != nil {
		err := w.options.SOCKS.Apply(next)
		w.socksAddr.Set(w.options.SOCKS.Address())
		w.socksEnabled.Set(w.options.SOCKS.Enabled())
		w.socksErr.Set(w.options.SOCKS.Error())
		w.profileSOCKS.Set(w.options.SOCKS.Profiles())
		return err
	}
	if next.IsSOCKSEnabled() {
		w.socksAddr.Set(net.JoinHostPort(next.ListenAddress, strconv.Itoa(next.SOCKSPort)))
		w.socksEnabled.Set(true)
		w.socksErr.Set("")
	} else {
		w.socksAddr.Set("")
		w.socksEnabled.Set(false)
		w.socksErr.Set("")
	}
	w.profileSOCKS.Set(fallbackProfileSOCKS(w.service))
	return nil
}

func fallbackProfileSOCKS(service *app.Service) map[string]app.ProfileSOCKSStatus {
	settings := service.Settings()
	configs := service.ProfileSOCKSConfigs(settings.SOCKSPort)
	out := make(map[string]app.ProfileSOCKSStatus)
	for _, cfg := range configs {
		if !cfg.Enabled || cfg.Port < 1 {
			continue
		}
		out[cfg.ProfileID] = app.ProfileSOCKSStatus{
			Address: net.JoinHostPort(settings.ListenAddress, strconv.Itoa(cfg.Port)),
		}
	}
	return out
}

func lookup(state app.State, id string) app.ProfileState {
	for _, profile := range state.Profiles {
		if profile.ID == id {
			return profile
		}
	}
	return app.ProfileState{}
}

func countOnline(state app.State) int {
	n := 0
	for _, p := range state.Profiles {
		if p.Status == app.Online {
			n++
		}
	}
	return n
}

func protocolLabelFor(id string) string {
	if strings.EqualFold(strings.TrimSpace(id), store.ProtocolEasyConnect) {
		return profileProtocols[1].label
	}
	return profileProtocols[0].label
}

func protocolIDFor(label string) string {
	for _, p := range profileProtocols {
		if p.label == label {
			return p.id
		}
	}
	return profileProtocols[0].id
}

func methodLabelFor(id string) string {
	for _, m := range loginMethods {
		if m.id == id {
			return m.label
		}
	}
	if id == "" {
		return loginMethods[0].label
	}
	return id
}

func methodIDFor(label string) string {
	for _, m := range loginMethods {
		if m.label == label {
			return m.id
		}
	}
	return loginMethods[0].id
}

func formatConflictCandidates(state app.State, conflict *routing.Conflict) []string {
	if conflict == nil {
		return nil
	}
	out := make([]string, 0, len(conflict.Candidates))
	for _, id := range conflict.Candidates {
		if p := lookup(state, id); p.ID != "" {
			out = append(out, id)
		}
	}
	return out
}

func shouldShowUpdateBadge(st updater.State) bool {
	return updater.ShouldShowUpdateBadge(st)
}

func canDeferUpdate(st updater.State) bool {
	if st.Installed || st.LatestVersion == "" {
		return false
	}
	return st.Status == updater.StatusAvailable || st.Status == updater.StatusError
}

func clampPercent(p float32) int {
	pct := int(p * 100)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func (w *workspace) startCheckUpdate(_ *ui.Context) {
	if w.options.Updater == nil {
		return
	}
	go func() {
		_ = w.options.Updater.Check(w.ctx)
	}()
}

func (w *workspace) startDownloadUpdate(_ *ui.Context) {
	if w.options.Updater == nil {
		return
	}
	go func() {
		_ = w.options.Updater.Download(w.ctx)
	}()
}

func (w *workspace) startInstallUpdate(_ *ui.Context) {
	if w.options.Updater == nil {
		return
	}
	go func() {
		_ = w.options.Updater.InstallAndRestart(w.ctx)
	}()
}

func (w *workspace) startSnoozeUpdate(c *ui.Context) {
	w.deferUpdate(c, func(m *updater.Manager) error {
		return m.Snooze(updater.DefaultSnoozeDuration)
	}, "已设置稍后提醒：24 小时后再次提示")
}

func (w *workspace) startSkipUpdate(c *ui.Context) {
	w.deferUpdate(c, (*updater.Manager).SkipCurrent, "已跳过此版本，不再自动提示")
}

func (w *workspace) deferUpdate(c *ui.Context, apply func(*updater.Manager) error, message string) {
	if w.options.Updater == nil {
		return
	}
	checked := w.updateState.Peek().LastCheckedAt
	go func() {
		err := apply(w.options.Updater)
		c.Post(func() {
			// A new check can finish before the old action's callback.
			if w.ctx.Err() != nil || w.updateState.Peek().LastCheckedAt != checked {
				return
			}
			if err != nil {
				updateToast(c, "error", err.Error())
				return
			}
			updateToast(c, "info", message)
		})
	}()
}

func (w *workspace) handleUpdateAction(c *ui.Context) {
	st := w.updateState.Peek()
	switch st.Status {
	case updater.StatusReady:
		w.startInstallUpdate(c)
	case updater.StatusAvailable:
		w.startDownloadUpdate(c)
	case updater.StatusError:
		if st.Installed {
			w.startInstallUpdate(c)
		} else if st.LatestVersion != "" {
			w.startDownloadUpdate(c)
		} else {
			w.startCheckUpdate(c)
		}
	}
}

func (w *workspace) renderTitlebarUpdateBadge(c *ui.Context) {
	badgeLabel := func() string {
		st := w.updateState.Get()
		switch st.Status {
		case updater.StatusDownloading:
			return fmt.Sprintf("正在下载更新 %d%%", clampPercent(st.Progress))
		case updater.StatusReady:
			return "更新已就绪 · 点击安装重启"
		case updater.StatusInstalling:
			return "正在重启更新…"
		case updater.StatusError:
			if st.Installed {
				return "更新已就绪 · 点击安装重启"
			}
			return "发现新版本 v" + st.LatestVersion + " · 点击下载"
		default:
			return "发现新版本 v" + st.LatestVersion + " · 点击下载"
		}
	}

	isReadyLook := func() bool {
		st := w.updateState.Get()
		return st.Status == updater.StatusReady || st.Status == updater.StatusInstalling || (st.Status == updater.StatusError && st.Installed)
	}

	badge := ui.ButtonBase().
		Key("titlebar-update-badge").
		Label(badgeLabel).
		Disabled(func() bool {
			st := w.updateState.Get().Status
			return st == updater.StatusDownloading || st == updater.StatusInstalling
		}).
		BaseStyle(updateBadgeBaseStyle).
		Style(style.Dynamic(func() style.Attr {
			if isReadyLook() {
				return updateBadgeReadyStyle
			}
			return updateBadgeAccentStyle
		})).
		OnClick(func() {
			w.handleUpdateAction(c)
		})

	ui.Watch(func() updater.State { return w.updateState.Get() }, func(_, _ updater.State) {
		badge.Repaint()
	})
	badge.Draw(func(p *ui.Painter, r ui.Rect) {
		st := w.updateState.Peek()
		if st.Status != updater.StatusDownloading {
			return
		}
		prog := st.Progress
		if prog <= 0 {
			return
		}
		if prog > 1 {
			prog = 1
		}
		fillW := r.W * prog
		if fillW <= 0 {
			return
		}
		p.Clip(r, r.H/2, func() {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, kit.Tokens.AccentBorder, 0)
		})
	})

	isSpinning := func() bool {
		st := w.updateState.Get().Status
		return st == updater.StatusDownloading || st == updater.StatusInstalling
	}

	badge.Children(func() {
		ui.Show(isSpinning, func() {
			ui.DynamicOn(isReadyLook, func(ready bool) {
				if ready {
					kit.Spinner(12, kit.Tokens.Success)
					return
				}
				kit.Spinner(12, kit.Tokens.AccentFg)
			})
		}, func() {
			ui.Icon(func() *ui.SVG {
				if isReadyLook() {
					return kit.IconRefresh
				}
				return kit.IconDownload
			}).Style(style.Size(12), style.NoShrink(true))
		})
		ui.Text(badgeLabel).Style(
			style.FontFeatures("tnum"),
			style.SingleLine(true),
			style.NoWrap(true),
		)
	})
}

func formatMethodSummary(p store.Profile) string {
	if p.NormalizedProtocol() == store.ProtocolEasyConnect {
		if strings.TrimSpace(p.Username) != "" {
			return "EasyConnect · " + p.Username
		}
		return "EasyConnect"
	}
	label := methodLabelFor(p.Method)
	switch p.Method {
	case "auth/smsCheckCode":
		if strings.TrimSpace(p.Phone) != "" {
			return label + " · " + p.Phone
		}
	default:
		if strings.TrimSpace(p.Username) != "" {
			return label + " · " + p.Username
		}
	}
	if strings.TrimSpace(p.Domain) != "" {
		return label + " · " + p.Domain
	}
	return label
}
