package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/client/atrust"
	"github.com/mythologyli/zju-connect/client/atrust/auth"
	"github.com/mythologyli/zju-connect/client/authchallenge"
	"github.com/mythologyli/zju-connect/resolve"
	"golang.org/x/net/idna"

	"nelan/internal/network/routing"
)

type Settings struct {
	TCPCompat                                          bool
	Protocol                                           string
	ResumeOnly                                         bool
	AutoCaptureBrowser                                 bool
	Gateway, Method, Username, Password, Domain, Phone string
	HID, HIDMAC, HIDHostname                           string
	HIDRegister                                        bool
	SPA                                                string
	Resume                                             []byte
	Save                                               func([]byte) error
	OnPasswordChanged                                  func(newPassword string)
	OnAccountRenamed                                   func(username, newPassword string) error
}

func (s Settings) shouldAutoCaptureBrowser() bool {
	return s.AutoCaptureBrowser && strings.TrimSpace(s.SPA) == ""
}

// PasswordChangeRequest carries credentials for a voluntary in-app password change.
type PasswordChangeRequest struct {
	OldPassword string
	NewPassword string
}

type Challenge struct {
	Kind, CodeKind, Message, URL string
	Image                        []byte
	CanSkipSecondaryAuth         bool
	Username                     string
	PolicyHint                   string
	CanSkipPasswordChange        bool
	ShowNewUsername              bool
	RequireOldPassword           bool
}

type Answer struct {
	Text               string
	Points             [][2]int
	Width, Height      int
	SkipSecondaryAuth  bool
	Confirm            bool
	OldPassword        string
	NewPassword        string
	NewUsername        string
	SkipPasswordChange bool
}

type resource struct {
	routing.Resource
	selector client.DomainResource
}

type Session struct {
	client       *atrust.Client
	ec           *easyConnectClient
	underlay     *gatewayTransport
	dialUnderlay func(context.Context, string, string) (net.Conn, error)
	zeroRTT      bool
	tcpCompat    bool
	resources    []resource
	hosts        map[string][]net.IP
	resolver     *net.Resolver
	health       sessionHealth

	// SetupContext also fills SignKey when the gateway supplied no challenge.
	negotiatedSignKey bool
}

type atrustUnderlayDialer struct {
	base *gatewayTransport
	dial client.DialContextFunc
}

func (d *atrustUnderlayDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dial(ctx, network, address)
}

func (d *atrustUnderlayDialer) ExcludeIP(ip net.IP) {
	d.base.ExcludeIP(ip)
}

type contextMessageError struct {
	msg string
	err error
}

func (e contextMessageError) Error() string { return e.msg }
func (e contextMessageError) Unwrap() error { return e.err }

func localizeContextError(err error, timeoutMsg, canceledMsg string) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return contextMessageError{msg: timeoutMsg, err: err}
	}
	if errors.Is(err, context.Canceled) {
		return contextMessageError{msg: canceledMsg, err: err}
	}
	return err
}

func ChangePassword(ctx context.Context, settings Settings, req PasswordChangeRequest, ask func(context.Context, Challenge) (Answer, error)) error {
	if req.NewPassword == "" {
		return errors.New("请输入新密码")
	}
	if req.OldPassword == "" {
		return errors.New("请输入当前密码")
	}
	if strings.EqualFold(strings.TrimSpace(settings.Protocol), "easyconnect") {
		return changePasswordEasyConnect(ctx, settings, req, ask)
	}
	return changePasswordATrust(ctx, settings, req, ask)
}

func Connect(ctx context.Context, settings Settings, ask func(context.Context, Challenge) (Answer, error)) (*Session, error) {
	if strings.EqualFold(strings.TrimSpace(settings.Protocol), "easyconnect") {
		return connectEasyConnect(ctx, settings, ask)
	}
	gateway, port, err := ParseGateway(settings.Gateway)
	if err != nil {
		return nil, err
	}
	if !isSupportedMethod(settings.Method) {
		return nil, errors.New("此接入点配置的认证方式不受支持")
	}
	if settings.ResumeOnly && len(settings.Resume) == 0 {
		return nil, ErrSessionExpired
	}
	spaSeed := normalizeSPACode(settings.SPA)
	var spaDeviceID string
	authSettings := settings
	if spaSeed != "" {
		if err := ValidateSPACode(spaSeed); err != nil {
			return nil, err
		}
		spaDeviceID = aTrustDeviceIDFromClientData(settings.Resume)
		if spaDeviceID == "" {
			spaDeviceID = spaRandomDeviceID()
			authSettings.Resume = ensureATrustClientDataDeviceID(settings.Resume, spaDeviceID)
		}
	}
	transport, err := newGatewayTransport(gateway.Hostname())
	if err != nil {
		return nil, err
	}
	dial := client.DialContextFunc(transport.DialContext)
	if spaSeed != "" {
		spa, spaErr := newSPADialer(spaSeed, spaDeviceID, transport.DialContext)
		if spaErr != nil {
			_ = transport.Close()
			return nil, spaErr
		}
		spa.controllerAddr = net.JoinHostPort(gateway.Hostname(), strconv.Itoa(port))
		dial = spa.DialContext
	}
	s := &Session{underlay: transport, dialUnderlay: dial, tcpCompat: settings.TCPCompat}
	loginCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	authHost := atrustAuthHost(gateway, port)
	loginResult, authErr := authenticateATrust(loginCtx, gateway, authHost, authSettings, dial, ask)
	if authErr != nil {
		_ = s.Close()
		if errors.Is(authErr, ErrSessionExpired) || errors.Is(authErr, ErrDeviceApprovalPending) {
			return nil, authErr
		}
		if loginCtx.Err() != nil {
			return nil, localizeContextError(loginCtx.Err(), "登录或验证超时，请重新登录", "登录已取消")
		}
		return nil, localizeATrustError(authErr)
	}
	data, marshalErr := json.Marshal(loginResult.ClientData)
	if marshalErr != nil {
		_ = s.Close()
		return nil, errors.New("无法序列化登录会话")
	}
	c := atrust.NewClient(atrust.ClientOptions{
		Session:        loginResult.sessionOptions(),
		UnderlayDialer: &atrustUnderlayDialer{base: transport, dial: dial},
	})
	s.client = c
	s.negotiatedSignKey = loginResult.SignKey != ""
	if spaSeed != "" {
		// SetupContext owns its TLS handshakes and cannot send the SPA extension.
		err = s.setupSPATunnel(loginCtx, gateway.Hostname(), loginResult.ResourceData)
	} else {
		data, err = c.SetupContext(loginCtx, atrust.SetupOptions{
			ServerAddress: gateway.Hostname(), ServerPort: port,
			ClientData: data, ResourceData: loginResult.ResourceData,
			ChallengeHandler: newChallengeHandler(loginCtx, gateway, settings.shouldAutoCaptureBrowser(), ask),
		})
		if err == nil {
			s.resources = readResources(c)
			s.hosts, _ = c.DNSResource()
			if servers, _ := c.DNSServers(); len(servers) > 0 {
				s.resolver = s.dnsResolver(servers)
			}
		}
	}
	if err != nil {
		_ = s.Close()
		if loginCtx.Err() != nil {
			return nil, localizeContextError(loginCtx.Err(), "登录或验证超时，请重新登录", "登录已取消")
		}
		if errors.Is(err, ErrSessionExpired) {
			return nil, err
		}
		return nil, localizeATrustError(err)
	}
	if !c.CanUseTCPTunnel() {
		_ = s.Close()
		return nil, errors.New("该网关未提供 TCP 隧道")
	}
	s.health.gateway = authHost
	s.health.sid = c.SID
	s.health.spa = spaSeed != ""
	s.health.dial = dial
	s.health.save = settings.Save
	if err := json.Unmarshal(data, &s.health.data); err != nil {
		_ = s.Close()
		return nil, errors.New("无法读取网关会话数据")
	}
	if info, parseErr := auth.ParseServerVersionInfo(s.health.data.ServerVersionInfo); parseErr == nil {
		s.zeroRTT = info.TCPTunnelZeroRTT()
	}
	// A second resource fetch could rotate the SID after the login snapshot.
	applyAppNames(s.resources, parseAppNames(loginResult.ResourceData))
	if settings.Save != nil {
		if err := settings.Save(data); err != nil {
			_ = s.Close()
			return nil, errors.New("保存登录会话失败")
		}
	}
	return s, nil
}

func isHTTPS(address *url.URL) bool {
	return address != nil && address.Scheme == "https" && address.Host != "" && address.Hostname() != "" && address.User == nil && address.Opaque == ""
}

var gatewayDNSName = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.VerifyDNSLength(true))

// ParseGateway validates the same HTTPS authority for profile edits, discovery,
// login and password changes. A bare host uses HTTPS and defaults to port 443.
func ParseGateway(raw string) (*url.URL, int, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	gateway, err := url.Parse(raw)
	if err != nil || !isHTTPS(gateway) || gateway.Hostname() == "" ||
		(gateway.Path != "" && gateway.Path != "/") || gateway.RawQuery != "" || gateway.Fragment != "" {
		return nil, 0, errors.New("请输入 HTTPS 网关地址，地址只包含主机和可选端口")
	}
	port, err := parseGatewayPort(gateway)
	if err != nil {
		return nil, 0, err
	}
	host, err := gatewayDNSName.ToASCII(gateway.Hostname())
	if err != nil || host == "" {
		return nil, 0, errors.New("网关域名无效")
	}
	if strings.Trim(host, ".0123456789") == "" {
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is4() {
			return nil, 0, errors.New("网关 IPv4 地址无效")
		}
	}
	if port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	return &url.URL{Scheme: "https", Host: host}, port, nil
}

// SameGatewayAddress compares validated HTTPS authorities, including legacy
// profiles saved with an explicit default port or mixed-case hostname.
func SameGatewayAddress(a, b string) bool {
	left, _, err := ParseGateway(a)
	if err != nil {
		return false
	}
	right, _, err := ParseGateway(b)
	return err == nil && left.Host == right.Host
}

func atrustAuthHost(gateway *url.URL, port int) string {
	if port == 443 {
		return gateway.Hostname()
	}
	return net.JoinHostPort(gateway.Hostname(), strconv.Itoa(port))
}

func parseGatewayPort(gateway *url.URL) (int, error) {
	if strings.HasSuffix(gateway.Host, ":") {
		return 0, errors.New("网关端口无效")
	}
	port := 443
	if value := gateway.Port(); value != "" {
		var err error
		port, err = strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return 0, errors.New("网关端口无效")
		}
	}
	// SetupContext builds the gateway authority from a host and port.
	if strings.ContainsAny(gateway.Hostname(), ":[]") || strings.HasPrefix(gateway.Host, "[") {
		return 0, errors.New("此版本请使用网关域名或 IPv4 地址")
	}
	return port, nil
}

func codeChallengeMessage(c authchallenge.CodeChallenge) string {
	switch c.Kind {
	case authchallenge.CodeSMS:
		return "请输入网关发送的短信验证码。"
	case authchallenge.CodeTOTP:
		return "请输入网关要求的动态口令（TOTP 验证码）。"
	case authchallenge.CodeRadius:
		return "请输入网关要求的动态令牌验证码（RADIUS）。"
	case authchallenge.CodeDevice:
		if msg := strings.TrimSpace(c.Message); msg != "" {
			return "受信任设备数量已达上限，请输入要解绑的设备序号（多个用英文逗号分隔）：\n" + msg
		}
		return "受信任设备数量已达上限，请输入要解绑的设备序号。"
	default:
		if msg := strings.TrimSpace(c.Message); msg != "" {
			return msg
		}
		return "输入网关要求的动态验证码。"
	}
}

func challengeHandler(ctx context.Context, gateway *url.URL, ask func(context.Context, Challenge) (Answer, error)) authchallenge.Handler {
	return newChallengeHandler(ctx, gateway, false, ask)
}

func newChallengeHandler(ctx context.Context, gateway *url.URL, autoCapture bool, ask func(context.Context, Challenge) (Answer, error)) authchallenge.Handler {
	prompt := func(challenge Challenge) (Answer, error) {
		if ask == nil {
			return Answer{}, errors.New("登录需要用户验证")
		}
		return ask(ctx, challenge)
	}
	return authchallenge.HandlerFuncs{
		Code: func(c authchallenge.CodeChallenge) (authchallenge.CodeResponse, error) {
			answer, err := prompt(Challenge{
				Kind:                 "code",
				CodeKind:             string(c.Kind),
				Message:              codeChallengeMessage(c),
				CanSkipSecondaryAuth: c.CanSkipSecondaryAuth,
			})
			return authchallenge.CodeResponse{
				Code:              answer.Text,
				SkipSecondaryAuth: answer.SkipSecondaryAuth,
			}, err
		},
		TextCaptcha: func(c authchallenge.TextCaptchaChallenge) (authchallenge.TextCaptchaResponse, error) {
			answer, err := prompt(Challenge{
				Kind:    "text-captcha",
				Message: "请输入图片中的验证码。",
				Image:   c.Image,
			})
			return authchallenge.TextCaptchaResponse{Code: answer.Text}, err
		},
		ClickCaptcha: func(c authchallenge.ClickCaptchaChallenge) (authchallenge.ClickCaptchaResponse, error) {
			answer, err := prompt(Challenge{Kind: "click-captcha", Message: "按网关要求依次点击图片。", Image: c.Image})
			points := make([]authchallenge.Point, 0, len(answer.Points))
			for _, point := range answer.Points {
				points = append(points, authchallenge.Point{X: point[0], Y: point[1]})
			}
			return authchallenge.ClickCaptchaResponse{Points: points, Width: answer.Width, Height: answer.Height}, err
		},
		ExternalLogin: func(c authchallenge.ExternalLoginChallenge) (authchallenge.ExternalLoginResponse, error) {
			if ask == nil {
				return authchallenge.ExternalLoginResponse{}, errors.New("登录需要用户验证")
			}
			if _, _, ok := externalLoginSpec(c.Kind); !ok {
				return authchallenge.ExternalLoginResponse{}, errors.New("网关的浏览器认证类型不受支持")
			}
			login, err := resolveExternalLoginURL(c.LoginURL, gateway)
			if err != nil {
				return authchallenge.ExternalLoginResponse{}, err
			}
			message := "在浏览器完成认证后，粘贴网关的回调地址。"
			if autoCapture && captureExternalLoginFn != nil && isHTTPS(gateway) {
				if callbackURL, captureErr := captureExternalLoginFn(ctx, login, gateway, c.Kind); captureErr == nil {
					if matched, valid := matchExternalCallback(callbackURL, gateway, c.Kind); valid {
						return authchallenge.ExternalLoginResponse{CallbackURL: matched}, nil
					}
				} else if ctx.Err() != nil {
					return authchallenge.ExternalLoginResponse{}, ctx.Err()
				}
				message = "未能自动捕获回调，请在浏览器完成认证后粘贴网关的回调地址。"
			}
			for {
				answer, err := prompt(Challenge{Kind: "external", Message: message, URL: login.String()})
				if err != nil {
					return authchallenge.ExternalLoginResponse{}, err
				}
				if matched, valid := matchExternalCallback(answer.Text, gateway, c.Kind); valid {
					return authchallenge.ExternalLoginResponse{CallbackURL: matched}, nil
				}
				message = externalLoginCallbackHint(c.Kind)
			}
		},
	}
}

func resolveGatewayRelative(raw string, target, base *url.URL) *url.URL {
	if target != nil && target.Scheme == "" && target.Host == "" && target.User == nil && target.Opaque == "" &&
		strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.HasPrefix(raw, `/\`) &&
		isHTTPS(base) {
		origin := &url.URL{Scheme: base.Scheme, Host: base.Host}
		return origin.ResolveReference(target)
	}
	return target
}

func resolveExternalLoginURL(raw string, gateway *url.URL) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("浏览器认证地址不是有效的 HTTPS 地址")
	}
	login, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("浏览器认证地址不是有效的 HTTPS 地址")
	}
	login = resolveGatewayRelative(raw, login, gateway)
	if !isHTTPS(login) {
		return nil, errors.New("浏览器认证地址不是有效的 HTTPS 地址")
	}
	return login, nil
}

func sameGateway(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	hostA, hostB := a.Hostname(), b.Hostname()
	if hostA == "" || hostB == "" {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		return "443"
	}
	return strings.EqualFold(hostA, hostB) && port(a) == port(b)
}

func readResources(c *atrust.Client) []resource {
	var resources []resource
	ipResources, _ := c.IPResources()
	for _, r := range ipResources {
		start, firstOK := netip.AddrFromSlice(r.IPMin)
		end, lastOK := netip.AddrFromSlice(r.IPMax)
		if !firstOK || !lastOK || !validRule(r.AppID, r.PortMin, r.PortMax) {
			continue
		}
		resources = append(resources, resource{
			Resource: routing.Resource{AppID: r.AppID, First: start.Unmap(), Last: end.Unmap(), FirstPort: uint16(r.PortMin), LastPort: uint16(r.PortMax), Protocol: r.Protocol},
			selector: client.DomainResource{AppID: r.AppID, NodeGroupID: r.NodeGroupID, EnableTCPPrefL3: r.EnableTCPPrefL3},
		})
	}
	domainResources, _ := c.DomainResources()
	for domain, rules := range domainResources {
		for _, r := range rules {
			if !validRule(r.AppID, r.PortMin, r.PortMax) {
				continue
			}
			resources = append(resources, resource{
				Resource: routing.Resource{AppID: r.AppID, Domain: domain, FirstPort: uint16(r.PortMin), LastPort: uint16(r.PortMax), Protocol: r.Protocol},
				selector: r,
			})
		}
	}
	return resources
}

func validRule(appID string, first, last int) bool {
	return appID != "" && first >= 0 && last >= first && last <= 65535
}

func parseAppNames(raw []byte) map[string]string {
	var payload struct {
		Data struct {
			AppList struct {
				Data struct {
					AppInfo []struct {
						Apps []struct {
							ID          string `json:"id"`
							Name        string `json:"name"`
							AppName     string `json:"appName"`
							Title       string `json:"title"`
							DisplayName string `json:"displayName"`
						} `json:"apps"`
					} `json:"appInfo"`
				} `json:"data"`
			} `json:"appList"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	names := make(map[string]string)
	for _, info := range payload.Data.AppList.Data.AppInfo {
		for _, item := range info.Apps {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				continue
			}
			for _, candidate := range []string{item.Name, item.AppName, item.Title, item.DisplayName} {
				if candidate = strings.TrimSpace(candidate); candidate != "" {
					names[id] = candidate
					break
				}
			}
		}
	}
	return names
}

func applyAppNames(resources []resource, names map[string]string) {
	if len(names) == 0 {
		return
	}
	for i := range resources {
		if name := names[resources[i].AppID]; name != "" {
			resources[i].AppName = name
		}
	}
}

func (s *Session) Resources() []routing.Resource {
	resources := make([]routing.Resource, 0, len(s.resources))
	for _, r := range s.resources {
		resources = append(resources, r.Resource)
	}
	return resources
}

func (s *Session) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	target, err := routing.ParseTarget(network, address)
	if err != nil {
		return nil, err
	}
	if target.Network != "tcp" {
		return nil, errors.New("当前隧道入口仅支持 TCP")
	}
	disabled, _ := ctx.Value(disabledAppsKey{}).(map[string]bool)
	for _, r := range s.resources {
		if !disabled[r.AppID] && r.Matches(target) {
			return s.dial(ctx, target, r)
		}
	}
	return nil, routing.ErrUnmatched
}

type disabledAppsKey struct{}

func WithDisabledApps(ctx context.Context, disabled map[string]bool) context.Context {
	return context.WithValue(ctx, disabledAppsKey{}, disabled)
}

type dnsExpiredKey struct{}

func markDNSExpired(ctx context.Context) {
	if flag, ok := ctx.Value(dnsExpiredKey{}).(*atomic.Bool); ok && flag != nil {
		flag.Store(true)
	}
}

// dnsResolver uses the servers the TCP tunnel reaches, or returns nil.
func (s *Session) dnsResolver(servers []string) *net.Resolver {
	reachable := slices.DeleteFunc(slices.Clone(servers), func(server string) bool {
		ip := net.ParseIP(server)
		if ip == nil {
			return true
		}
		_, ok := s.matchTCPIPResource(&net.TCPAddr{IP: ip, Port: 53}, true)
		return !ok
	})
	if len(reachable) == 0 {
		return nil
	}
	return newGatewayResolver(reachable, func(ctx context.Context, _, server string) (net.Conn, error) {
		addr := &net.TCPAddr{IP: net.ParseIP(server), Port: 53}
		selected, ok := s.matchTCPIPResource(addr, true)
		if !ok {
			return nil, errors.New("接入点的 DNS 服务器无法通过 TCP 隧道访问")
		}
		return s.dialTCPTunnel(resolve.WithIgnoreTCPPrefL3(ctx), selected, "", addr)
	})
}

func (s *Session) dial(ctx context.Context, target routing.Target, r resource) (net.Conn, error) {
	if s.ec != nil {
		return s.ec.dial(ctx, target, r)
	}
	ip := net.ParseIP(target.Host)
	domain := ""
	if r.Domain != "" {
		domain = target.Host
		if addresses := s.hosts[target.Host]; len(addresses) != 0 {
			ip = addresses[0]
		} else if !r.selector.AddrPretend && s.resolver != nil {
			var dnsExpired atomic.Bool
			lookupCtx := context.WithValue(ctx, dnsExpiredKey{}, &dnsExpired)
			addresses, _ := s.resolver.LookupIP(lookupCtx, "ip", target.Host+".")
			if dnsExpired.Load() {
				return nil, ErrSessionExpired
			}
			if len(addresses) != 0 {
				ip = addresses[0]
			}
		}
		if ip == nil && !r.selector.AddrPretend {
			return nil, errors.New("接入点无法解析目标域名")
		}
	}
	// Some gateways also accept TCP for resources marked as preferring L3.
	if s.tcpCompat && r.selector.EnableTCPPrefL3 {
		ctx = resolve.WithIgnoreTCPPrefL3(ctx)
	}
	conn, err := s.dialTCPTunnel(ctx, r.selector, domain, &net.TCPAddr{IP: ip, Port: int(target.Port)})
	if err != nil {
		if errors.Is(err, ErrSessionExpired) {
			return nil, err
		}
		message := fmt.Sprintf("接入点无法连接目标 %s", target.Address())
		if detail := sanitizeDetail(err.Error(), 200); detail != "" {
			message += "：" + detail
		}
		return nil, errors.New(message)
	}
	return conn, nil
}

func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	if s.ec != nil {
		s.ec.Close()
	}
	if s.client != nil {
		s.client.Close()
	}
	if s.underlay != nil {
		return s.underlay.Close()
	}
	return nil
}

// StripSessionBytesForReauth removes any saved sid cookie from raw ClientAuthData
// JSON bytes while preserving trust cookies and device identity.
func StripSessionBytesForReauth(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	stripped := StripSessionSID(string(raw))
	if stripped == "" {
		return nil
	}
	return []byte(stripped)
}

// StripSessionSID parses serialized auth.ClientAuthData JSON, removes any "sid"
// cookie, and returns the updated JSON preserving DeviceID, MACAddresses,
// ServerVersionInfo, and all other trust cookies. It returns "" if raw is empty
// or invalid JSON.
func StripSessionSID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var data auth.ClientAuthData
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return ""
	}
	kept := make([]auth.Cookie, 0, len(data.Cookies))
	for _, cookie := range data.Cookies {
		if cookie.Name == "sid" {
			continue
		}
		kept = append(kept, cookie)
	}
	data.Cookies = kept
	if data.DeviceID == "" && len(data.MACAddresses) == 0 && len(data.Cookies) == 0 && len(data.ServerVersionInfo) == 0 {
		return ""
	}
	out, err := json.Marshal(data)
	if err != nil {
		return ""
	}
	return string(out)
}

// HasSessionSID distinguishes a resumable aTrust or EasyConnect session from device-only data.
func HasSessionSID(raw []byte) bool {
	if parseEasyConnectSession(raw, "") != "" {
		return true
	}
	var data auth.ClientAuthData
	if json.Unmarshal(raw, &data) != nil {
		return false
	}
	for _, cookie := range data.Cookies {
		if cookie.Name == "sid" && cookie.Value != "" && cookie.Host != "" {
			return true
		}
	}
	return false
}
