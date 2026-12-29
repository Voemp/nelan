package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/vpn"
)

type Secrets interface {
	// Get returns mygo.ErrSecretNotFound or an empty value for an absent key.
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

type Session interface {
	Resources() []routing.Resource
	DialContext(context.Context, string, string) (net.Conn, error)
	Close() error
}

type Connector func(context.Context, vpn.Settings, func(context.Context, vpn.Challenge) (vpn.Answer, error)) (Session, error)

type Status string

const (
	Offline    Status = "未连接"
	Connecting Status = "正在登录"
	Online     Status = "已连接"
)

type ProfileState struct {
	store.Profile
	Status           Status
	Problem          string
	Resources        []routing.Resource // gateway-provided application resources
	SSHResources     []routing.Resource // synthetic resources for configured SSH jump targets
	AwaitingApproval bool
	Pending          *Prompt
}

type Prompt struct {
	ID        uint64
	Challenge vpn.Challenge
}

type State struct {
	Profiles []ProfileState
	Conflict *routing.Conflict
	Stats    TrafficStats
	Choices  []store.Choice
}

type NotifyEvent struct {
	ProfileID   string
	ProfileName string
	Title       string
	Body        string
	NeedsAuth   bool
}

type GatewayDetector func(context.Context, string) (vpn.GatewayAuth, error)

type PasswordChanger func(context.Context, vpn.Settings, vpn.PasswordChangeRequest, func(context.Context, vpn.Challenge) (vpn.Answer, error)) error

type connection struct {
	cancel           context.CancelFunc
	session          Session
	resources        []routing.Resource
	status           Status
	problem          string
	awaitingApproval bool
	prompt           *Prompt
	answer           chan vpn.Answer
	resume           []byte
	passphrase       string
	startup          bool
	expiring         bool
	rotated          bool      // A refreshed SID may still need fresh tunnel setup if a node rejects it.
	scope            *dnsScope // retained while the session is renewed
}

type Service struct {
	mu              sync.Mutex
	path            string
	config          store.Config
	secrets         Secrets
	connect         Connector
	detectWithSPA   func(context.Context, string, string) (vpn.GatewayAuth, error)
	changePassword  PasswordChanger
	notifier        func(NotifyEvent)
	logs            *LogStore
	changed         chan struct{}
	subscribers     map[chan struct{}]struct{}
	settingsWake    chan struct{}
	connections     map[string]*connection
	sshPool         *sshJumpPool
	routes          *routing.Snapshot
	internal        *internalNames
	generation      uint64
	conflict        *routing.Conflict
	conflictAnswers []resolvedProfile
	flows           map[*flow]struct{}
	activeFlows     atomic.Int64
	totalConns      atomic.Int64
	rxBytes         atomic.Int64
	txBytes         atomic.Int64
	nextPrompt      uint64
	workers         sync.WaitGroup
	closed          bool
}

func Open(path string, secrets Secrets, connect Connector) (*Service, error) {
	config, err := store.Load(path)
	if err != nil {
		return nil, err
	}
	if connect == nil {
		connect = func(ctx context.Context, settings vpn.Settings, ask func(context.Context, vpn.Challenge) (vpn.Answer, error)) (Session, error) {
			session, err := vpn.Connect(ctx, settings, ask)
			if session == nil {
				return nil, err
			}
			return session, err
		}
	}
	s := &Service{
		path:           path,
		config:         config,
		secrets:        secrets,
		connect:        connect,
		detectWithSPA:  vpn.DetectGatewayWithSPA,
		changePassword: vpn.ChangePassword,
		logs:           NewLogStore(defaultLogCapacity),
		changed:        make(chan struct{}, 1),
		subscribers:    make(map[chan struct{}]struct{}),
		settingsWake:   make(chan struct{}),
		connections:    make(map[string]*connection),
		sshPool:        newSSHJumpPool(),
		flows:          make(map[*flow]struct{}),
	}
	s.rebuildLocked()
	return s, nil
}

func (s *Service) Logs() *LogStore { return s.logs }

func (s *Service) Log(level LogLevel, message string) {
	s.logs.Add(level, message)
}

func (s *Service) Logf(level LogLevel, format string, args ...any) {
	s.logs.Addf(level, format, args...)
}

func (s *Service) SetDetector(fn GatewayDetector) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		s.detectWithSPA = vpn.DetectGatewayWithSPA
		return
	}
	s.detectWithSPA = func(ctx context.Context, gateway, _ string) (vpn.GatewayAuth, error) {
		return fn(ctx, gateway)
	}
}

func (s *Service) SetPasswordChanger(fn PasswordChanger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		s.changePassword = vpn.ChangePassword
		return
	}
	s.changePassword = fn
}

func (s *Service) SetNotifier(fn func(NotifyEvent)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notifier = fn
}

func (s *Service) notify(event NotifyEvent) {
	s.mu.Lock()
	fn := s.notifier
	closed := s.closed
	notifyEnabled := s.config.Settings.IsNotifyOnDisconnect()
	s.mu.Unlock()
	if fn == nil || closed || !notifyEnabled {
		return
	}
	s.workers.Go(func() {
		fn(event)
	})
}

func (s *Service) DetectGateway(ctx context.Context, gateway string) (vpn.GatewayAuth, error) {
	return s.DetectGatewayWithSPA(ctx, gateway, "")
}

func (s *Service) DetectGatewayWithSPA(ctx context.Context, gateway, spaCode string) (vpn.GatewayAuth, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return vpn.GatewayAuth{}, net.ErrClosed
	}
	detect := s.detectWithSPA
	s.mu.Unlock()
	if detect == nil {
		detect = vpn.DetectGatewayWithSPA
	}
	// Discovery can run as soon as a pasted address loses focus, before it
	// has been validated. Never log URL credentials, paths or query strings.
	raw := strings.TrimSpace(gateway)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	host := "<无效地址>"
	if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
		host = u.Host
	}
	spaCode = strings.TrimSpace(spaCode)
	if spaCode != "" {
		s.logs.Addf(LogInfo, "正在探测网关认证方式：%s（已启用 SPA 安全码）", host)
	} else {
		s.logs.Addf(LogInfo, "正在探测网关认证方式：%s", host)
	}
	config, err := detect(ctx, gateway, spaCode)
	if ctx.Err() == context.Canceled {
		return vpn.GatewayAuth{}, context.Canceled
	}
	if err != nil {
		s.logs.Addf(LogWarn, "网关认证方式探测失败（%s）：%s", host, vpn.ErrorDetail(err))
		return vpn.GatewayAuth{}, err
	}
	s.logs.Addf(LogInfo, "网关认证方式探测完成（%s），共发现 %d 项", host, len(config.Options))
	return config, nil
}

func (s *Service) SilentStartup() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config.SilentStartup
}

func (s *Service) SetSilentStartup(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	next := s.config
	next.SilentStartup = enabled
	if err := store.Save(s.path, next); err != nil {
		return fmt.Errorf("保存静默启动设置失败：%w", err)
	}
	s.config = next
	return nil
}

func (s *Service) MonochromeTray() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config.MonochromeTray
}

// SetMonochromeTray saves the desktop preference without rebuilding routes
// or waking the health checks for a network settings change.
func (s *Service) SetMonochromeTray(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	next := s.config
	next.MonochromeTray = enabled
	if err := store.Save(s.path, next); err != nil {
		return fmt.Errorf("保存托盘图标设置失败：%w", err)
	}
	s.config = next
	return nil
}

func (s *Service) Settings() store.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return store.NormalizeSettings(s.config.Settings)
}

func (s *Service) UpdateSettings(next store.Settings) error {
	validated, err := validateAndNormalizeSettings(next)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	if err := validateUnifiedSOCKSPort(s.config.Profiles, validated.SOCKSPort); err != nil {
		return err
	}
	cfg := s.config
	cfg.Settings = validated
	if err := s.commitLocked(cfg); err != nil {
		return err
	}
	close(s.settingsWake)
	s.settingsWake = make(chan struct{})
	s.logs.Addf(LogInfo, "已更新设置：SOCKS5=%t (%s:%d)，健康检查=%ds，自动重连=%t，断开通知=%t，更新检查=%ds，更新通知=%t，托盘角标=%t，自动下载更新=%t",
		validated.IsSOCKSEnabled(), validated.ListenAddress, validated.SOCKSPort,
		validated.HealthCheckIntervalSeconds, validated.IsAutoReconnect(),
		validated.IsNotifyOnDisconnect(), validated.UpdateCheckIntervalSeconds,
		validated.IsNotifyOnUpdate(), validated.IsTrayUpdateBadge(),
		validated.IsAutoDownloadUpdates())
	return nil
}

func validateAndNormalizeSettings(next store.Settings) (store.Settings, error) {
	listenAddr := strings.TrimSpace(next.ListenAddress)
	if listenAddr == "" {
		listenAddr = store.DefaultListenAddress
	}
	if strings.EqualFold(listenAddr, "localhost") {
		listenAddr = "localhost"
	} else {
		ip := net.ParseIP(listenAddr)
		if ip == nil || !ip.IsLoopback() {
			return store.Settings{}, errors.New("SOCKS5 监听地址必须是回环地址（如 127.0.0.1、::1 或 localhost）")
		}
	}
	if next.SOCKSPort < 1 || next.SOCKSPort > 65535 {
		return store.Settings{}, errors.New("SOCKS5 端口必须在 1 到 65535 之间")
	}
	if next.HealthCheckIntervalSeconds < store.MinHealthCheckIntervalSeconds || next.HealthCheckIntervalSeconds > store.MaxHealthCheckIntervalSeconds {
		return store.Settings{}, fmt.Errorf("健康检查间隔必须在 %d 到 %d 秒之间", store.MinHealthCheckIntervalSeconds, store.MaxHealthCheckIntervalSeconds)
	}
	updateInterval := next.UpdateCheckIntervalSeconds
	if updateInterval == 0 {
		updateInterval = store.DefaultUpdateCheckIntervalSeconds
	}
	if updateInterval < store.MinUpdateCheckIntervalSeconds || updateInterval > store.MaxUpdateCheckIntervalSeconds {
		return store.Settings{}, fmt.Errorf("更新检查间隔必须在 %d 到 %d 秒之间", store.MinUpdateCheckIntervalSeconds, store.MaxUpdateCheckIntervalSeconds)
	}
	return store.Settings{
		ListenAddress:              listenAddr,
		SOCKSPort:                  next.SOCKSPort,
		SOCKSEnabled:               store.BoolPtr(next.IsSOCKSEnabled()),
		HealthCheckIntervalSeconds: next.HealthCheckIntervalSeconds,
		AutoReconnect:              store.BoolPtr(next.IsAutoReconnect()),
		NotifyOnDisconnect:         store.BoolPtr(next.IsNotifyOnDisconnect()),
		UpdateCheckIntervalSeconds: updateInterval,
		NotifyOnUpdate:             store.BoolPtr(next.IsNotifyOnUpdate()),
		TrayUpdateBadge:            store.BoolPtr(next.IsTrayUpdateBadge()),
		AutoDownloadUpdates:        store.BoolPtr(next.IsAutoDownloadUpdates()),
	}, nil
}

func (s *Service) settingsWakeChan() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settingsWake
}

func (s *Service) healthCheckInterval() time.Duration {
	seconds := s.Settings().HealthCheckIntervalSeconds
	if seconds < store.MinHealthCheckIntervalSeconds || seconds > store.MaxHealthCheckIntervalSeconds {
		seconds = store.DefaultHealthCheckIntervalSeconds
	}
	return time.Duration(seconds) * time.Second
}

func (s *Service) Changes() <-chan struct{} { return s.changed }

// Subscribe registers an independent buffered change channel and returns an
// idempotent unsubscribe function so multiple consumers never steal updates
// from each other.
func (s *Service) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	if s.subscribers == nil {
		s.subscribers = make(map[chan struct{}]struct{})
	}
	if !s.closed {
		s.subscribers[ch] = struct{}{}
	}
	s.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.subscribers, ch)
			s.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

func (s *Service) signalLocked() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
	for ch := range s.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := State{Profiles: make([]ProfileState, 0, len(s.config.Profiles))}
	for _, profile := range s.config.Profiles {
		profile.Disabled = maps.Clone(profile.Disabled)
		profile.SSHJump.Targets = slices.Clone(profile.SSHJump.Targets)
		view := ProfileState{Profile: profile, Status: Offline, SSHResources: sshJumpResources(profile)}
		if current := s.connections[profile.ID]; current != nil {
			view.Status, view.Problem = current.status, current.problem
			view.AwaitingApproval = current.awaitingApproval
			view.Resources = slices.Clone(current.resources)
			if current.prompt != nil {
				prompt := *current.prompt
				prompt.Challenge.Image = slices.Clone(prompt.Challenge.Image)
				view.Pending = &prompt
			}
		}
		state.Profiles = append(state.Profiles, view)
	}
	if s.conflict != nil {
		copy := *s.conflict
		copy.Candidates = slices.Clone(copy.Candidates)
		state.Conflict = &copy
	}
	state.Stats = s.Stats()
	state.Choices = slices.Clone(s.config.Choices)
	return state
}

// IPv4Routes returns a copy of the currently active IPv4 TCP route set.
// Callers can use the immutable snapshot while starting a data-plane entry
// point without holding the service lock.
func (s *Service) IPv4Routes() []netip.Prefix {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.routes == nil {
		return nil
	}
	return s.routes.IPv4Routes()
}

func (s *Service) profileIndex(id string) int {
	return slices.IndexFunc(s.config.Profiles, func(profile store.Profile) bool { return profile.ID == id })
}

func (s *Service) SaveProfile(profile store.Profile) error {
	return s.SaveProfileWithPassword(profile, "")
}

func (s *Service) SaveProfileWithPassword(profile store.Profile, password string) error {
	// This convenience API explicitly requests saving the password. Forms
	// with a separate remember checkbox use SaveProfileWithCredentials.
	if password != "" && (profile.Method == "" || profile.Method == "auth/psw" || profile.NormalizedProtocol() == store.ProtocolEasyConnect) {
		profile.Remember = true
	}
	return s.SaveProfileWithCredentials(profile, password, "", false)
}

// ProfileCredentialUpdate carries optional secrets updated with a profile.
// Empty values preserve existing stored secrets unless the matching clear flag
// is set.
type ProfileCredentialUpdate struct {
	Password             string
	SPACode              string
	ClearSPA             bool
	SSHJumpPassword      string
	ClearSSHJumpPassword bool
}

// SaveProfileWithCredentials saves a profile together with optional password
// and aTrust SPA security code. An empty spaCode keeps the existing saved code
// unless clearSPA is set. With Remember off, a supplied password is available
// in memory for the next login only.
func (s *Service) SaveProfileWithCredentials(profile store.Profile, password, spaCode string, clearSPA bool) error {
	return s.SaveProfileWithOptions(profile, ProfileCredentialUpdate{
		Password: password,
		SPACode:  spaCode,
		ClearSPA: clearSPA,
	})
}

// SaveProfileWithOptions saves a profile and all optional credentials atomically.
func (s *Service) SaveProfileWithOptions(profile store.Profile, creds ProfileCredentialUpdate) error {
	password := creds.Password
	spaCode := strings.TrimSpace(creds.SPACode)
	clearSPA := creds.ClearSPA
	sshJumpPassword := creds.SSHJumpPassword
	clearSSHJumpPassword := creds.ClearSSHJumpPassword
	profile.Name = strings.TrimSpace(profile.Name)
	profile.Protocol = profile.NormalizedProtocol()
	sshJump, err := normalizeSSHJump(profile.SSHJump)
	if err != nil {
		return err
	}
	profile.SSHJump = sshJump
	if sshJumpPassword != "" && s.secrets == nil {
		return errors.New("系统凭据库不可用，无法保存 SSH 跳板密码")
	}
	spaCode = strings.TrimSpace(spaCode)
	if profile.Protocol != store.ProtocolATrust {
		spaCode = ""
	}
	if spaCode != "" {
		if err := vpn.ValidateSPACode(spaCode); err != nil {
			return err
		}
	}
	if profile.Protocol == store.ProtocolEasyConnect {
		profile.Method = "auth/psw"
		profile.Phone = ""
		profile.Domain = ""
		profile.HID = strings.TrimSpace(profile.HID)
		if profile.HID != "" {
			normalized, hidErr := vpn.NormalizeHID(profile.HID)
			if hidErr != nil {
				return hidErr
			}
			profile.HID = normalized
		}
		profile.HIDMAC = strings.TrimSpace(profile.HIDMAC)
		profile.HIDHostname = strings.TrimSpace(profile.HIDHostname)
		if profile.HIDMAC != "" {
			mac, macErr := net.ParseMAC(profile.HIDMAC)
			if macErr != nil || len(mac) != 6 {
				return errors.New("硬件认证 MAC 地址无效，请输入 6 字节 MAC（如 AA-BB-CC-DD-EE-FF）")
			}
			profile.HIDMAC = strings.ReplaceAll(mac.String(), ":", "-")
		}
	} else {
		if profile.Method == "" {
			profile.Method = "auth/psw"
		}
		profile.HID = ""
		profile.HIDMAC = ""
		profile.HIDHostname = ""
		profile.HIDRegister = false
	}
	if err := store.ValidateProfileID(profile.ID); err != nil {
		return err
	}
	if profile.Name == "" {
		return errors.New("请填写接入点名称")
	}
	gateway, _, err := vpn.ParseGateway(profile.Gateway)
	if err != nil {
		return err
	}
	profile.Gateway = gateway.String()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	unifiedPort := store.NormalizeSettings(s.config.Settings).SOCKSPort
	index := s.profileIndex(profile.ID)
	isNew := index < 0
	if profile.SSHJump.Enabled && profile.SSHJump.KeyPath == "" {
		hasNew := sshJumpPassword != ""
		hasSaved := false
		if !isNew && !clearSSHJumpPassword {
			value, readErr := s.loginSecretLocked(profile.ID+sshJumpKeySuffix, "SSH 跳板密码")
			if readErr != nil {
				return readErr
			}
			hasSaved = len(value) > 0
		}
		if !hasNew && !hasSaved {
			return errors.New("请填写 SSH 跳板密码或私钥文件")
		}
	}
	if profile.SOCKSPort == 0 {
		if index >= 0 {
			resolved := ResolveProfileSOCKSPorts(s.config.Profiles, unifiedPort)
			if index < len(resolved) {
				profile.SOCKSPort = resolved[index].Port
			}
		} else {
			profile.SOCKSPort = SuggestProfileSOCKSPort(s.config.Profiles, unifiedPort)
		}
	}
	if err := validateProfileSOCKSPort(s.config.Profiles, profile.ID, unifiedPort, profile.SOCKSPort); err != nil {
		return err
	}
	next := s.config
	next.Profiles = slices.Clone(next.Profiles)
	gatewayChanged := false
	resetLogin := false
	if isNew {
		profile.Disabled = nil
		next.Profiles = append(next.Profiles, profile)
	} else {
		previous := next.Profiles[index]
		if current := s.connections[profile.ID]; current != nil && current.status != Offline {
			return errors.New("断开接入点后再编辑")
		}
		gatewayChanged = previous.NormalizedProtocol() != profile.Protocol || !vpn.SameGatewayAddress(previous.Gateway, profile.Gateway)
		profile.Disabled = previous.Disabled
		resetLogin = gatewayChanged || previous.Method != profile.Method || previous.Username != profile.Username ||
			previous.Domain != profile.Domain || previous.Phone != profile.Phone || (previous.Remember && !profile.Remember)
		next.Profiles[index] = profile
	}
	var spaUpdate *string
	if clearSPA || gatewayChanged || spaCode != "" {
		if clearSPA {
			spaCode = ""
		}
		spaUpdate = &spaCode
	}
	var savedPassword string
	if profile.Method == "auth/psw" && profile.Remember {
		savedPassword = password
		if resetLogin && profile.AutoLogin && password == "" {
			return errors.New("登录身份已变更，请重新输入密码或关闭自动登录")
		}
		// The form allows a blank password when it still has a one-time
		// password. Persist it on explicit opt-in only for the same identity.
		if !isNew && !resetLogin && !s.config.Profiles[index].Remember && password == "" {
			if current := s.connections[profile.ID]; current != nil {
				savedPassword = current.passphrase
			}
		}
	}
	var sshUpdate *string
	if sshJumpPassword != "" {
		sshUpdate = &sshJumpPassword
	} else if clearSSHJumpPassword {
		empty := ""
		sshUpdate = &empty
	}
	if err := s.commitProfileLocked(next, profile.ID, resetLogin, spaUpdate, savedPassword, sshUpdate); err != nil {
		return err
	}
	s.sshPool.closeProfile(profile.ID)
	if profile.Method == "auth/psw" && password != "" {
		current := s.connections[profile.ID]
		if current == nil {
			current = &connection{status: Offline}
			s.connections[profile.ID] = current
		}
		current.passphrase = password
	}
	if isNew {
		s.logs.Addf(LogInfo, "已添加接入点「%s」（%s）", profile.Name, profile.Gateway)
	} else {
		s.logs.Addf(LogInfo, "已更新接入点「%s」（%s）", profile.Name, profile.Gateway)
	}
	return nil
}

func (s *Service) HasSavedPassword(id string) bool {
	available, _ := s.PasswordAvailable(id)
	return available
}

// PasswordAvailable distinguishes a missing password from a vault read failure.
func (s *Service) PasswordAvailable(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.profileIndex(id)
	if index < 0 {
		return false, nil
	}
	if current := s.connections[id]; current != nil && current.passphrase != "" {
		return true, nil
	}
	profile := s.config.Profiles[index]
	if profile.Remember {
		value, err := s.loginSecretLocked(id+".password", "密码")
		return len(value) > 0, err
	}
	return false, nil
}

// SSHJumpPasswordAvailable reports whether an SSH jump password is stored.
func (s *Service) SSHJumpPasswordAvailable(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profileIndex(id) < 0 || s.secrets == nil {
		return false, nil
	}
	value, err := s.loginSecretLocked(id+sshJumpKeySuffix, "SSH 跳板密码")
	return len(value) > 0, err
}

func (s *Service) HasSavedSSHJumpPassword(id string) bool {
	available, _ := s.SSHJumpPasswordAvailable(id)
	return available
}

func (s *Service) HasSavedSPA(id string) bool {
	return s.SavedSPA(id) != ""
}

func (s *Service) SavedSPA(id string) string {
	value, _ := s.ReadSavedSPA(id)
	return value
}

// ReadSavedSPA lets discovery report denied access instead of probing without SPA.
func (s *Service) ReadSavedSPA(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.profileIndex(id)
	if s.secrets == nil || index < 0 || s.config.Profiles[index].NormalizedProtocol() != store.ProtocolATrust {
		return "", nil
	}
	value, err := s.loginSecretLocked(id+".spa", "安全码")
	return string(value), err
}

func (s *Service) StartAutoLogin() {
	s.mu.Lock()
	if s.closed || !s.config.AccessEnabled() {
		s.mu.Unlock()
		return
	}
	var targets []store.Profile
	for _, profile := range s.config.Profiles {
		if !profile.AutoLogin {
			continue
		}
		if current := s.connections[profile.ID]; current != nil && current.status != Offline {
			continue
		}
		targets = append(targets, profile)
	}
	s.mu.Unlock()
	for _, profile := range targets {
		s.logs.Addf(LogInfo, "自动登录接入点「%s」", profile.Name)
		if _, err := s.connectWithStatus(profile.ID, "", true); err != nil {
			s.logs.Addf(LogWarn, "接入点「%s」自动登录失败：%v", profile.Name, err)
		}
	}
}

func (s *Service) DeleteProfile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	index := s.profileIndex(id)
	if index < 0 {
		return nil
	}
	name := s.config.Profiles[index].Name
	if current := s.connections[id]; current != nil && current.status != Offline {
		return errors.New("断开接入点后再删除")
	}
	next := s.config
	next.Profiles = slices.Delete(slices.Clone(next.Profiles), index, index+1)
	next.Choices = slices.DeleteFunc(slices.Clone(next.Choices), func(choice store.Choice) bool { return choice.ProfileID == id })
	clearSPA := ""
	clearSSH := ""
	if err := s.commitProfileLocked(next, id, true, &clearSPA, "", &clearSSH); err != nil {
		return err
	}
	s.sshPool.closeProfile(id)
	s.logs.Addf(LogInfo, "已删除接入点「%s」", name)
	return nil
}

func (s *Service) SetEnabled(id, appID string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.profileIndex(id)
	if index < 0 {
		return errors.New("接入点已删除")
	}
	next := s.config
	next.Profiles = slices.Clone(next.Profiles)
	disabled := maps.Clone(next.Profiles[index].Disabled)
	if enabled {
		delete(disabled, appID)
	} else {
		if disabled == nil {
			disabled = make(map[string]bool)
		}
		disabled[appID] = true
	}
	next.Profiles[index].Disabled = disabled
	if err := s.commitLocked(next); err != nil {
		return err
	}
	stateText := "停用"
	if enabled {
		stateText = "启用"
	}
	s.logs.Addf(LogInfo, "接入点「%s」已%s应用 %s", next.Profiles[index].Name, stateText, appID)
	return nil
}

func (s *Service) SetAllEnabled(profileID string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.profileIndex(profileID)
	if index < 0 {
		return errors.New("接入点已删除")
	}
	next := s.config
	next.Profiles = slices.Clone(next.Profiles)
	disabled := maps.Clone(next.Profiles[index].Disabled)
	var resources []routing.Resource
	if current := s.connections[profileID]; current != nil {
		resources = current.resources
	}
	seen := make(map[string]struct{}, len(resources))
	for _, res := range resources {
		if _, ok := seen[res.AppID]; ok {
			continue
		}
		seen[res.AppID] = struct{}{}
		if enabled {
			delete(disabled, res.AppID)
		} else {
			if disabled == nil {
				disabled = make(map[string]bool, len(resources))
			}
			disabled[res.AppID] = true
		}
	}
	if enabled && len(disabled) == 0 {
		disabled = nil
	}
	next.Profiles[index].Disabled = disabled
	if err := s.commitLocked(next); err != nil {
		return err
	}
	if enabled {
		s.logs.Addf(LogInfo, "接入点「%s」已全部启用 %d 个应用", next.Profiles[index].Name, len(seen))
	} else {
		s.logs.Addf(LogInfo, "接入点「%s」已全部停用 %d 个应用", next.Profiles[index].Name, len(seen))
	}
	return nil
}

func (s *Service) Choose(target routing.Target, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conflict == nil || s.conflict.Target != target || !slices.Contains(s.conflict.Candidates, id) {
		return errors.New("目标的候选接入点已变化，请重试访问")
	}
	next := s.config
	next.Choices = slices.DeleteFunc(slices.Clone(next.Choices), func(choice store.Choice) bool { return choice.Target == target })
	next.Choices = append(next.Choices, store.Choice{Target: target, ProfileID: id})
	return s.commitLocked(next)
}

// SetChoice pins target to profileID in persistent choices and rebuilds routes,
// even when no live dial has triggered s.conflict yet.
func (s *Service) SetChoice(target routing.Target, profileID string) error {
	normalized, err := routing.ParseTarget(target.Network, target.Address())
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	index := s.profileIndex(profileID)
	if index < 0 {
		return errors.New("接入点已删除")
	}
	next := s.config
	next.Choices = slices.DeleteFunc(slices.Clone(next.Choices), func(choice store.Choice) bool { return choice.Target == normalized })
	next.Choices = append(next.Choices, store.Choice{Target: normalized, ProfileID: profileID})
	if err := s.commitLocked(next); err != nil {
		return err
	}
	s.logs.Addf(LogInfo, "已保存路由归属：%s -> %s", normalized.Address(), s.config.Profiles[index].Name)
	return nil
}

// DeleteChoice removes a saved conflict choice for target, persists the update, and rebuilds routes.
func (s *Service) DeleteChoice(target routing.Target) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	if !slices.ContainsFunc(s.config.Choices, func(choice store.Choice) bool { return choice.Target == target }) {
		return nil
	}
	next := s.config
	next.Choices = slices.DeleteFunc(slices.Clone(next.Choices), func(choice store.Choice) bool { return choice.Target == target })
	if err := s.commitLocked(next); err != nil {
		return err
	}
	s.logs.Addf(LogInfo, "已移除路由归属：%s", target.Address())
	return nil
}

// ExportConfigJSON returns pretty-printed JSON of the current non-secret configuration
// (profiles, settings, and saved conflict choices).
func (s *Service) ExportConfigJSON() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.config
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	if cfg.Profiles == nil {
		cfg.Profiles = []store.Profile{}
	} else {
		cfg.Profiles = slices.Clone(cfg.Profiles)
		for i := range cfg.Profiles {
			cfg.Profiles[i].Disabled = maps.Clone(cfg.Profiles[i].Disabled)
		}
	}
	cfg.Choices = slices.Clone(cfg.Choices)
	cfg.Settings = store.NormalizeSettings(cfg.Settings)
	return json.MarshalIndent(cfg, "", "  ")
}

func (s *Service) commitLocked(next store.Config) error {
	if s.closed {
		return net.ErrClosed
	}
	if err := store.Save(s.path, next); err != nil {
		return fmt.Errorf("保存配置失败：%w", err)
	}
	s.config = next
	s.rebuildLocked()
	return nil
}

func (s *Service) rebuildLocked() {
	profiles := make([]routing.Profile, 0, len(s.config.Profiles))
	for _, profile := range s.config.Profiles {
		if current := s.connections[profile.ID]; current != nil {
			profiles = append(profiles, routing.Profile{
				ID:        profile.ID,
				Online:    current.status == Online,
				Resources: profileResourcesWithSSH(profile, current.resources),
				Disabled:  profile.Disabled,
			})
		}
	}
	choices := make(map[routing.Target]string, len(s.config.Choices))
	for _, choice := range s.config.Choices {
		choices[choice.Target] = choice.ProfileID
	}
	s.routes = routing.NewSnapshot(profiles, choices)
	s.internal = s.buildInternalNamesLocked()
	s.generation++
	if s.conflict != nil {
		prevTarget := s.conflict.Target
		var conflict *routing.Conflict
		_, _, err := s.selectRouteLocked(routeRequest{target: s.conflict.Target, resolved: s.conflictAnswers})
		if errors.As(err, &conflict) {
			s.conflict = conflict
		} else {
			s.conflict = nil
			s.conflictAnswers = nil
			s.logs.Addf(LogInfo, "路由归属冲突已解决：%s", prevTarget.Address())
		}
	}
	for flow := range s.flows {
		id, actual, err := s.selectRouteLocked(flow.request)
		if err != nil || id != flow.profileID || actual != flow.actual {
			delete(s.flows, flow)
			_ = flow.Conn.Close()
		}
	}
	s.activeFlows.Store(int64(len(s.flows)))
	s.signalLocked()
}
