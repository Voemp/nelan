package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/vpn"
)

type sessionSnapshotter interface {
	ClientData() ([]byte, error)
}

func formatLoginProblem(err error, renewing, autoReconnect, asked bool) string {
	if renewing {
		return "会话续期失败，请重新登录"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		switch {
		case autoReconnect && asked:
			return "自动重连等待验证超时，请手动重新登录"
		case asked:
			return "等待验证超时，请重新登录"
		case autoReconnect:
			return "自动重连超时，请检查网络后重新登录"
		default:
			return "登录超时，请检查网络后重试"
		}
	}
	if errors.Is(err, context.Canceled) {
		return "登录已取消"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "连接网关超时，请检查网络后重试"
	}
	return vpn.ErrorDetail(err)
}

func stripSessionBytes(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	stripped := vpn.StripSessionSID(string(raw))
	if stripped == "" {
		return nil
	}
	return []byte(stripped)
}

func (s *Service) Connect(id, passphrase string) error {
	_, err := s.connectWithStatus(id, passphrase, false)
	return err
}

func (s *Service) connectWithStatus(id, passphrase string, startup bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.profileIndex(id)
	if s.closed || index < 0 {
		return false, errors.New("接入点已删除或客户端已关闭")
	}
	if !s.config.AccessEnabled() {
		return false, errors.New("请先在设置中启用安全接入")
	}
	previous := s.connections[id]
	if previous != nil && previous.status != Offline {
		return false, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	current := &connection{cancel: cancel, status: Connecting, passphrase: passphrase, startup: startup}
	if previous != nil {
		current.resources = previous.resources
		current.resume = slices.Clone(previous.resume)
		if passphrase == "" {
			current.passphrase = previous.passphrase
		}
	}
	s.connections[id] = current
	s.rebuildLocked()
	profile := s.config.Profiles[index]
	loginLabel := profile.Method
	if profile.NormalizedProtocol() == store.ProtocolEasyConnect {
		loginLabel = "EasyConnect"
	}
	s.logs.Addf(LogInfo, "接入点「%s」开始登录（%s）", profile.Name, loginLabel)
	s.workers.Go(func() { s.login(ctx, profile, current, passphrase != "", false) })
	return true, nil
}

func (s *Service) ConnectAll() int {
	s.mu.Lock()
	if s.closed || !s.config.AccessEnabled() {
		s.mu.Unlock()
		return 0
	}
	var targets []store.Profile
	for _, profile := range s.config.Profiles {
		if current := s.connections[profile.ID]; current != nil && current.status != Offline {
			continue
		}
		targets = append(targets, profile)
	}
	s.mu.Unlock()

	started := 0
	for _, profile := range targets {
		method := profile.Method
		if method == "" {
			method = "auth/psw"
		}
		if method == "auth/psw" {
			available, err := s.PasswordAvailable(profile.ID)
			if err != nil {
				s.logs.Addf(LogWarn, "接入点「%s」批量登录暂停：%s", profile.Name, err)
			}
			if !available {
				continue
			}
		}
		ok, err := s.connectWithStatus(profile.ID, "", false)
		if err != nil {
			s.logs.Addf(LogWarn, "接入点「%s」批量连接失败：%v", profile.Name, err)
			continue
		}
		if ok {
			started++
		}
	}
	return started
}

func (s *Service) login(ctx context.Context, profile store.Profile, current *connection, fresh, renewing bool) {
	_, _ = s.attemptLogin(ctx, profile, current, fresh, renewing, false)
}

func (s *Service) attemptLogin(ctx context.Context, profile store.Profile, current *connection, fresh, renewing, autoReconnect bool) (bool, bool) {
	// A profile's immutable login settings are captured before starting this worker.
	s.mu.Lock()
	if s.connections[profile.ID] != current {
		s.mu.Unlock()
		return false, false
	}
	passphrase, resume := current.passphrase, slices.Clone(current.resume)
	var spa []byte
	var readErr error
	isATrust := profile.NormalizedProtocol() == store.ProtocolATrust
	passwordLogin := profile.Method == "auth/psw" || profile.Method == ""
	if isATrust {
		spa, readErr = s.loginSecretLocked(profile.ID+".spa", "安全码")
	}
	if readErr == nil && profile.Remember && !renewing {
		if passwordLogin && passphrase == "" {
			var value []byte
			value, readErr = s.loginSecretLocked(profile.ID+".password", "密码")
			passphrase = string(value)
		}
		if readErr == nil && len(resume) == 0 {
			resume, readErr = s.loginSecretLocked(profile.ID+".session", "会话")
			if readErr != nil && fresh && !autoReconnect && !current.startup && passwordLogin && passphrase != "" {
				// An explicit password can authenticate even when the previously
				// stored session is damaged. Never do this on unattended logins.
				s.logs.Addf(LogWarn, "接入点「%s」无法读取已保存的会话，将使用本次输入的密码登录，可能需要重新验证设备", profile.Name)
				readErr = nil
			}
		}
	}
	needsPassword := current.startup && passwordLogin && passphrase == ""
	const missingPassword = "未找到已保存的密码，请手动登录并选择保存密码"
	if readErr == nil && needsPassword && !vpn.HasSessionSID(resume) {
		readErr = errors.New(missingPassword)
	}
	if readErr != nil {
		current.status, current.problem = Offline, readErr.Error()
		current.passphrase = ""
		if !(renewing && autoReconnect) {
			current.cancel()
		}
		s.logs.Addf(LogWarn, "接入点「%s」登录暂停：%s", profile.Name, current.problem)
		s.rebuildLocked()
		s.mu.Unlock()
		return false, false
	}
	if fresh && len(resume) > 0 {
		// Compare against the original snapshot before discarding its SID.
		// A failed manual login must not restore the old session on restart.
		resume = s.preserveSessionWithoutSIDLocked(profile, resume)
		current.resume = slices.Clone(resume)
	}
	s.mu.Unlock()
	var credentialWarning string
	var passwordChanged bool
	settings := vpn.Settings{
		Protocol:           profile.NormalizedProtocol(),
		AutoCaptureBrowser: !renewing && !autoReconnect && !current.startup && strings.TrimSpace(string(spa)) == "",
		Gateway:            profile.Gateway,
		Method:             profile.Method,
		Username:           profile.Username,
		Password:           passphrase,
		Domain:             profile.Domain,
		Phone:              profile.Phone,
		HID:                profile.HID,
		HIDMAC:             profile.HIDMAC,
		HIDHostname:        profile.HIDHostname,
		HIDRegister:        profile.HIDRegister,
		SPA:                string(spa),
		Resume:             resume,
		OnPasswordChanged: func(newPassword string) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.connections[profile.ID] == current && current.status == Connecting && ctx.Err() == nil {
				passwordChanged = true
				if err := s.recordPasswordChangeLocked(profile, current, newPassword); err != nil {
					credentialWarning = err.Error()
				}
			}
		},
		OnAccountRenamed: func(username, newPassword string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			index := s.profileIndex(profile.ID)
			if index < 0 || s.connections[profile.ID] != current || current.status != Connecting || ctx.Err() != nil {
				return context.Canceled
			}
			next := s.config
			next.Profiles = slices.Clone(next.Profiles)
			next.Profiles[index].Username = username
			if err := s.commitLocked(next); err != nil {
				return errors.New("网关已修改账号和密码，本地保存失败，请手动更新接入点")
			}
			passwordChanged = true
			return s.recordPasswordChangeLocked(next.Profiles[index], current, newPassword)
		},
	}
	if renewing || needsPassword {
		settings.Password = ""
		settings.ResumeOnly = true
	}
	settings.Save = func(value []byte) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.connections[profile.ID] == current && ctx.Err() == nil {
			current.resume = slices.Clone(value)
			if profile.Remember && s.secrets != nil {
				if saveErr := s.secrets.Set(profile.ID+".session", value); saveErr != nil {
					s.logs.Addf(LogWarn, "接入点「%s」保存会话失败，请检查系统凭据库", profile.Name)
					credentialWarning = "系统凭据库不可用，会话仅保留在本次运行中"
					current.problem = credentialWarning
					s.signalLocked()
				}
			}
		}
		return nil
	}
	var asked atomic.Bool
	session, err := s.connect(ctx, settings, func(ctx context.Context, challenge vpn.Challenge) (vpn.Answer, error) {
		if renewing {
			return vpn.Answer{}, errors.New("需要重新登录")
		}
		asked.Store(true)
		s.logs.Addf(LogWarn, "接入点「%s」需要完成验证（%s）", profile.Name, challengeLabel(challenge))
		if autoReconnect {
			s.notify(NotifyEvent{
				ProfileID:   profile.ID,
				ProfileName: profile.Name,
				Title:       "nelan 需要重新验证",
				Body:        "接入点「" + profile.Name + "」重新连接需要完成验证，请点击处理。",
				NeedsAuth:   true,
			})
		}
		return s.ask(ctx, profile.ID, current, challenge)
	})
	if err != nil && session != nil {
		_ = session.Close()
		session = nil
	}
	s.mu.Lock()
	if s.connections[profile.ID] != current || ctx.Err() != nil {
		s.mu.Unlock()
		if session != nil {
			_ = session.Close()
		}
		return false, asked.Load()
	}
	defer s.mu.Unlock()
	current.prompt, current.answer = nil, nil
	if err != nil {
		problem := formatLoginProblem(err, renewing, autoReconnect, asked.Load())
		if needsPassword && errors.Is(err, vpn.ErrSessionExpired) {
			problem = "登录会话已过期，" + missingPassword
		}
		current.status, current.problem = Offline, problem
		current.passphrase = ""
		// A device-binding attempt may have saved a new SID-free identity
		// before the administrator's approval arrives.
		if len(current.resume) > 0 && !vpn.HasSessionSID(current.resume) {
			resume = current.resume
		}
		if errors.Is(err, context.Canceled) {
			current.resume = slices.Clone(resume)
		} else if profile.NormalizedProtocol() == store.ProtocolEasyConnect && !errors.Is(err, vpn.ErrSessionExpired) {
			// Keep a saved EasyConnect TwfID across transient setup/network
			// failures so the next retry can still resume it; only discard it
			// once the gateway explicitly invalidates the session.
			current.resume = slices.Clone(resume)
		} else {
			current.resume = s.preserveSessionWithoutSIDLocked(profile, resume)
		}
		if !(renewing && autoReconnect) {
			current.cancel()
		}
		current.awaitingApproval = errors.Is(err, vpn.ErrDeviceApprovalPending) || errors.Is(err, vpn.ErrHIDApprovalPending)
		if current.awaitingApproval && credentialWarning != "" {
			current.problem += "。" + credentialWarning
		}
		s.rebuildLocked()
		if current.awaitingApproval {
			s.logs.Addf(LogInfo, "接入点「%s」%s", profile.Name, problem)
		} else if !renewing {
			s.logs.Addf(LogError, "接入点「%s」登录失败：%s", profile.Name, problem)
		}
		return false, asked.Load()
	}
	current.session = session
	current.resources = slices.Clone(session.Resources())
	current.status = Online
	s.sshPool.closeProfile(profile.ID)
	current.problem = credentialWarning
	if profile.Remember {
		// A forced password change during this attempt supersedes the
		// password we started with.
		if current.passphrase != "" {
			passphrase = current.passphrase
		}
		current.passphrase = passphrase
		if fresh && !autoReconnect && !passwordChanged && passphrase != "" && s.secrets != nil {
			if err := s.saveVerifiedPasswordLocked(profile, passphrase); err != nil {
				current.problem = err.Error()
			}
		}
	} else {
		current.passphrase = ""
	}
	if health, ok := session.(sessionHealth); ok {
		s.workers.Go(func() { s.monitorSession(ctx, profile, current, health) })
	}
	s.rebuildLocked()
	s.logs.Addf(LogInfo, "接入点「%s」已连接（%d 条资源规则）", profile.Name, len(current.resources))
	return true, asked.Load()
}

// After the gateway accepts a replacement, the old password must never be
// submitted automatically again, even if the vault refuses the update.
func (s *Service) saveVerifiedPasswordLocked(profile store.Profile, password string) error {
	key := profile.ID + ".password"
	if err := s.secrets.Set(key, []byte(password)); err == nil {
		return nil
	}
	problem := "密码仅保留在本次运行中，请允许访问系统凭据库后重新保存"
	if err := s.secrets.Delete(key); err != nil && profile.AutoLogin {
		next := s.config
		next.Profiles = slices.Clone(next.Profiles)
		next.Profiles[s.profileIndex(profile.ID)].AutoLogin = false
		if err := s.commitLocked(next); err != nil {
			problem += "。无法清除旧密码，请手动关闭自动登录"
		} else {
			problem += "。已关闭自动登录以免使用旧密码"
		}
	}
	s.logs.Addf(LogWarn, "接入点「%s」%s", profile.Name, problem)
	return errors.New(problem)
}

func (s *Service) recordPasswordChangeLocked(profile store.Profile, current *connection, newPassword string) error {
	current.resume = s.preserveSessionWithoutSIDLocked(profile, current.resume)
	current.passphrase = ""
	if profile.Remember {
		current.passphrase = newPassword
	}
	s.logs.Addf(LogInfo, "接入点「%s」密码已修改", profile.Name)
	if profile.Remember && s.secrets != nil {
		if err := s.saveVerifiedPasswordLocked(profile, newPassword); err != nil {
			current.problem = "网关密码已修改，" + err.Error()
			return errors.New(current.problem)
		}
	}
	return nil
}

// ChangePassword performs an in-app password change for an offline password-auth
// profile (both aTrust and EasyConnect). If oldPassword is empty, it falls back
// to the saved password when available.
func (s *Service) ChangePassword(ctx context.Context, id, oldPassword, newPassword string) error {
	if newPassword == "" {
		return errors.New("请输入新密码")
	}
	s.mu.Lock()
	index := s.profileIndex(id)
	if s.closed || index < 0 {
		s.mu.Unlock()
		return errors.New("接入点已删除或客户端已关闭")
	}
	profile := s.config.Profiles[index]
	if previous := s.connections[id]; previous != nil && previous.status != Offline {
		s.mu.Unlock()
		return errors.New("断开接入点后再修改密码")
	}
	if oldPassword == "" {
		if previous := s.connections[id]; previous != nil && previous.passphrase != "" {
			oldPassword = previous.passphrase
		} else if profile.Remember && s.secrets != nil {
			raw, err := s.loginSecretLocked(id+".password", "密码")
			if err != nil {
				s.mu.Unlock()
				return err
			}
			oldPassword = string(raw)
		}
	}
	if oldPassword == "" {
		s.mu.Unlock()
		return errors.New("请输入当前密码")
	}

	reqCtx, cancel := context.WithCancel(ctx)
	current := &connection{cancel: cancel, status: Connecting}
	if previous := s.connections[id]; previous != nil {
		current.resources = previous.resources
		current.resume = slices.Clone(previous.resume)
		current.passphrase = previous.passphrase
	}
	var spaCode string
	if profile.NormalizedProtocol() == store.ProtocolATrust && s.secrets != nil {
		value, err := s.loginSecretLocked(profile.ID+".spa", "安全码")
		if err == nil && len(current.resume) == 0 && profile.Remember {
			current.resume, err = s.loginSecretLocked(id+".session", "会话")
		}
		if err != nil {
			cancel()
			s.mu.Unlock()
			return err
		}
		spaCode = string(value)
	}
	s.connections[id] = current
	changer := s.changePassword
	if changer == nil {
		changer = vpn.ChangePassword
	}
	s.rebuildLocked()
	s.mu.Unlock()

	s.logs.Addf(LogInfo, "接入点「%s」开始修改密码", profile.Name)
	settings := vpn.Settings{
		Protocol:    profile.NormalizedProtocol(),
		Gateway:     profile.Gateway,
		Method:      profile.Method,
		Username:    profile.Username,
		Password:    oldPassword,
		Domain:      profile.Domain,
		Phone:       profile.Phone,
		HID:         profile.HID,
		HIDMAC:      profile.HIDMAC,
		HIDHostname: profile.HIDHostname,
		HIDRegister: profile.HIDRegister,
		SPA:         spaCode,
		Resume:      slices.Clone(current.resume),
	}
	err := changer(reqCtx, settings, vpn.PasswordChangeRequest{
		OldPassword: oldPassword,
		NewPassword: newPassword,
	}, func(askCtx context.Context, ch vpn.Challenge) (vpn.Answer, error) {
		s.logs.Addf(LogWarn, "接入点「%s」修改密码需要完成验证（%s）", profile.Name, challengeLabel(ch))
		return s.ask(askCtx, profile.ID, current, ch)
	})
	cancel()

	s.mu.Lock()
	if s.connections[id] != current {
		s.mu.Unlock()
		return err
	}
	next := &connection{status: Offline, resources: current.resources, resume: current.resume, passphrase: current.passphrase}
	var saveErr error
	if err == nil {
		saveErr = s.recordPasswordChangeLocked(profile, next, newPassword)
	}
	s.connections[id] = next
	s.rebuildLocked()
	s.mu.Unlock()
	if err != nil {
		msg := formatLoginProblem(err, false, false, false)
		s.logs.Addf(LogError, "接入点「%s」修改密码失败：%s", profile.Name, msg)
		return errors.New(msg)
	}
	return saveErr
}

func challengeLabel(c vpn.Challenge) string {
	switch c.Kind {
	case "click-captcha":
		return "点击验证码"
	case "text-captcha":
		return "图形验证码"
	case "external":
		return "浏览器认证"
	case "device-reason":
		return "受信任设备绑定申请"
	case "confirm":
		if c.CodeKind == "hid-register" {
			return "设备绑定确认"
		}
		return "操作确认"
	case "password-change":
		return "修改密码"
	case "code":
		if c.CodeKind != "" {
			return "动态验证/" + c.CodeKind
		}
		return "动态验证码"
	default:
		return "用户验证"
	}
}

func (s *Service) ask(ctx context.Context, id string, current *connection, challenge vpn.Challenge) (vpn.Answer, error) {
	s.mu.Lock()
	if s.connections[id] != current || ctx.Err() != nil {
		s.mu.Unlock()
		return vpn.Answer{}, context.Canceled
	}
	s.nextPrompt++
	prompt := &Prompt{ID: s.nextPrompt, Challenge: challenge}
	answer := make(chan vpn.Answer, 1)
	current.prompt, current.answer = prompt, answer
	s.signalLocked()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if current.prompt == prompt {
			current.prompt, current.answer = nil, nil
			s.signalLocked()
		}
	}()
	select {
	case response := <-answer:
		return response, nil
	case <-ctx.Done():
		return vpn.Answer{}, ctx.Err()
	}
}

func (s *Service) Answer(id string, promptID uint64, answer vpn.Answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current := s.connections[id]; current != nil && current.prompt != nil && current.prompt.ID == promptID {
		select {
		case current.answer <- answer:
		default:
		}
	}
}

func (s *Service) Disconnect(id string, forget bool) error {
	s.mu.Lock()
	current := s.connections[id]
	var err error
	if forget {
		err = s.forgetLocked(id)
	}
	if current == nil {
		s.mu.Unlock()
		return err
	}
	index := s.profileIndex(id)
	name := id
	remember := false
	if index >= 0 {
		name = s.config.Profiles[index].Name
		remember = s.config.Profiles[index].Remember
	}
	if !forget && remember {
		if snap, ok := current.session.(sessionSnapshotter); ok {
			if data, snapErr := snap.ClientData(); snapErr == nil && len(data) > 0 {
				current.resume = slices.Clone(data)
			}
		}
	}
	if current.cancel != nil {
		current.cancel()
	}
	s.sshPool.closeProfile(id)
	previous := &connection{status: Offline, resources: current.resources}
	if !forget && remember {
		previous.resume, previous.passphrase = current.resume, current.passphrase
		// Finish persistence before an edit or logout can invalidate the snapshot.
		if len(previous.resume) > 0 && s.secrets != nil {
			if saveErr := s.secrets.Set(id+".session", previous.resume); saveErr != nil {
				s.logs.Addf(LogWarn, "接入点「%s」保存会话失败，请检查系统凭据库", name)
			}
		}
	}
	s.connections[id] = previous
	s.rebuildLocked()
	s.mu.Unlock()
	if forget {
		s.logs.Addf(LogInfo, "接入点「%s」已断开并清除保存的凭据", name)
	} else {
		s.logs.Addf(LogInfo, "接入点「%s」已断开连接", name)
	}
	if current.session != nil {
		return errors.Join(err, current.session.Close())
	}
	return err
}

func (s *Service) DisconnectAll(forget bool) error {
	s.mu.Lock()
	var ids []string
	for _, profile := range s.config.Profiles {
		if current := s.connections[profile.ID]; current != nil && current.status != Offline {
			ids = append(ids, profile.ID)
		}
	}
	for id, current := range s.connections {
		if current != nil && current.status != Offline && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()

	var errs []error
	for _, id := range ids {
		if err := s.Disconnect(id, forget); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) forgetLocked(id string) error {
	if current := s.connections[id]; current != nil {
		current.resume, current.passphrase = nil, ""
	}
	index := s.profileIndex(id)
	if s.secrets == nil || index < 0 || !s.config.Profiles[index].Remember {
		return nil
	}
	if err := errors.Join(s.secrets.Delete(id+".password"), s.secrets.Delete(id+".session")); err != nil {
		return errors.New("系统凭据库未能清除已保存的登录信息")
	}
	return nil
}

func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.internal.stop()
	type sessionSnapshot struct {
		id   string
		name string
		data []byte
	}
	var snapshots []sessionSnapshot
	var sessions []Session
	for id, current := range s.connections {
		if current.cancel != nil {
			current.cancel()
		}
		if current.session != nil {
			if index := s.profileIndex(id); index >= 0 && s.config.Profiles[index].Remember && s.secrets != nil {
				var data []byte
				if snap, ok := current.session.(sessionSnapshotter); ok {
					if raw, snapErr := snap.ClientData(); snapErr == nil && len(raw) > 0 {
						data = raw
					}
				}
				if len(data) == 0 && len(current.resume) > 0 {
					data = slices.Clone(current.resume)
				}
				if len(data) > 0 {
					snapshots = append(snapshots, sessionSnapshot{
						id:   id,
						name: s.config.Profiles[index].Name,
						data: data,
					})
				}
			}
			sessions = append(sessions, current.session)
		}
	}
	for conn := range s.flows {
		_ = conn.Conn.Close()
	}
	clear(s.flows)
	s.activeFlows.Store(0)
	clear(s.connections)
	clear(s.subscribers)
	s.mu.Unlock()
	s.sshPool.closeAll()
	for _, snap := range snapshots {
		if saveErr := s.secrets.Set(snap.id+".session", snap.data); saveErr != nil {
			s.logs.Addf(LogWarn, "接入点「%s」关闭时保存会话失败，请检查系统凭据库", snap.name)
		}
	}
	for _, session := range sessions {
		_ = session.Close()
	}
	done := make(chan struct{})
	go func() {
		s.workers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func (s *Service) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return s.dialTunnelOnly(ctx, "代理", "", network, address)
}

func formatRouteDest(displayTarget, actualTarget string) string {
	if displayTarget != "" && displayTarget != actualTarget {
		return displayTarget + " -> " + actualTarget
	}
	return actualTarget
}

func formatTunnelScope(profileName, appName string) string {
	if appName != "" {
		return fmt.Sprintf("（%s / %s）", profileName, appName)
	}
	return fmt.Sprintf("（%s）", profileName)
}

var errRouteChanged = errors.New("拨号期间目标路由已变更")

// dialTunnel returns errDirectAllowed exclusively on an unclaimed route.
// Session errors, including routing.ErrUnmatched, never authorize a retry
// outside the tunnel.
func (s *Service) dialTunnel(ctx context.Context, source, displayTarget string, request routeRequest) (net.Conn, error) {
	s.mu.Lock()
	id, actual, err := s.selectRouteLocked(request)
	if key, ok := s.lookupKeyLocked(request, err); ok {
		names := s.internal
		s.mu.Unlock()
		answers, lookupErr := s.lookupInternal(ctx, names, key)
		if lookupErr != nil && !isUnknownName(lookupErr) {
			return nil, lookupErr
		}
		s.mu.Lock()
		if s.closed || s.internal != names {
			s.mu.Unlock()
			return nil, errRouteChanged
		}
		if len(answers) > 0 {
			request.resolved = answers
			if request.dedicated == "" {
				request.owner = key.profileID
			}
			displayTarget = request.target.Address()
			id, actual, err = s.selectRouteLocked(request)
		}
	}
	dest := formatRouteDest(displayTarget, actual.Address())
	if err != nil {
		var conflict *routing.Conflict
		switch {
		case errors.As(err, &conflict):
			shouldLog := s.conflict == nil || s.conflict.Target != conflict.Target
			s.conflict = conflict
			s.conflictAnswers = request.resolved
			s.signalLocked()
			if shouldLog {
				s.logs.Addf(LogWarn, "检测到路由归属冲突：%s（%d 个候选接入点）", request.target.Address(), len(conflict.Candidates))
			}
		case errors.Is(err, routing.ErrDisabled):
			s.logs.Addf(LogWarn, "[分流] %s -> 已拦截（应用已停用） %s", source, dest)
		case errors.Is(err, routing.ErrOffline):
			s.logs.Addf(LogWarn, "[分流] %s -> 已拦截（接入点未连接） %s", source, dest)
		case errors.Is(err, routing.ErrUnmatched):
			if addresses := request.addresses(); len(addresses) > 0 {
				s.logs.Addf(LogInfo, "[分流] %s -> %s 内网地址 %s 不在对应接入点的资源范围内", source, dest, formatAddresses(addresses))
			}
			err = errDirectAllowed
		}
		s.mu.Unlock()
		return nil, err
	}
	current := s.connections[id]
	index := s.profileIndex(id)
	if current == nil || current.status != Online || current.session == nil || index < 0 {
		s.mu.Unlock()
		return nil, routing.ErrOffline
	}
	profile := s.config.Profiles[index]
	disabled := maps.Clone(profile.Disabled)
	resources := profileResourcesWithSSH(profile, current.resources)
	res, _, _ := findMatchingResource(resources, disabled, actual)
	sshJump := isSSHJumpResource(res)
	if sshRes, ok := sshJumpResource(profile, actual); ok {
		res = sshRes
		sshJump = true
	}
	scope := formatTunnelScope(profileDisplayName(profile), strings.TrimSpace(res.AppName))
	session := current.session
	s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var conn net.Conn
	if sshJump {
		conn, err = s.dialSSHJump(ctx, profile, current, actual)
	} else {
		conn, err = session.DialContext(vpn.WithDisabledApps(ctx, disabled), actual.Network, actual.Address())
	}
	if err != nil {
		kind := "隧道失败"
		if sshJump {
			kind = "SSH 跳板失败"
		}
		s.logs.Addf(LogWarn, "[分流] %s -> %s%s %s：%s", source, kind, scope, dest, vpn.ErrorDetail(err))
		if errors.Is(err, vpn.ErrSessionExpired) {
			s.handleSessionExpired(id, current)
		}
		return nil, err
	}

	s.mu.Lock()
	newID, newTarget, err := s.selectRouteLocked(request)
	index = s.profileIndex(id)
	if err != nil || newID != id || newTarget != actual || s.connections[id] != current || index < 0 || !maps.Equal(disabled, s.config.Profiles[index].Disabled) {
		routeErr := errRouteChanged
		if s.closed {
			routeErr = net.ErrClosed
		}
		s.mu.Unlock()
		_ = conn.Close()
		s.logs.Addf(LogWarn, "[分流] %s -> 隧道失败%s %s：%v", source, scope, dest, routeErr)
		return nil, routeErr
	}
	tracked := &flow{Conn: conn, service: s, request: request, actual: actual, profileID: id}
	s.flows[tracked] = struct{}{}
	s.activeFlows.Store(int64(len(s.flows)))
	s.totalConns.Add(1)
	s.signalLocked()
	s.mu.Unlock()

	s.logs.Addf(LogInfo, "[分流] %s -> 隧道%s %s", source, scope, dest)
	return tracked, nil
}

type flow struct {
	net.Conn
	service   *Service
	request   routeRequest
	actual    routing.Target
	profileID string
}

func (f *flow) Read(p []byte) (int, error) {
	n, err := f.Conn.Read(p)
	if n > 0 {
		f.service.rxBytes.Add(int64(n))
	}
	return n, err
}

func (f *flow) Write(p []byte) (int, error) {
	n, err := f.Conn.Write(p)
	if n > 0 {
		f.service.txBytes.Add(int64(n))
	}
	return n, err
}

func (f *flow) Close() error {
	f.service.mu.Lock()
	if _, tracked := f.service.flows[f]; tracked {
		delete(f.service.flows, f)
		f.service.activeFlows.Store(int64(len(f.service.flows)))
		f.service.signalLocked()
	}
	f.service.mu.Unlock()
	return f.Conn.Close()
}

func (f *flow) CloseWrite() error {
	if conn, ok := f.Conn.(interface{ CloseWrite() error }); ok {
		return conn.CloseWrite()
	}
	return f.Close()
}
