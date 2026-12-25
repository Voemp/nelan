package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/client/authchallenge"
	"github.com/mythologyli/zju-connect/client/easyconnect"

	"nelan/internal/network/routing"
)

type easyConnectSessionData struct {
	Protocol string `json:"protocol"`
	Gateway  string `json:"gateway"`
	TWFID    string `json:"twf_id"`
}

func encodeEasyConnectSession(gateway, twfID string) ([]byte, error) {
	if strings.TrimSpace(twfID) == "" {
		return nil, nil
	}
	return json.Marshal(easyConnectSessionData{
		Protocol: "easyconnect",
		Gateway:  strings.TrimSpace(gateway),
		TWFID:    strings.TrimSpace(twfID),
	})
}

func parseEasyConnectSession(raw []byte, expectedGateway string) string {
	if len(raw) == 0 {
		return ""
	}
	var data easyConnectSessionData
	if json.Unmarshal(raw, &data) != nil {
		return ""
	}
	if !strings.EqualFold(strings.TrimSpace(data.Protocol), "easyconnect") || strings.TrimSpace(data.TWFID) == "" {
		return ""
	}
	if expectedGateway != "" && !SameGatewayAddress(data.Gateway, expectedGateway) {
		return ""
	}
	return strings.TrimSpace(data.TWFID)
}

type easyConnectClient struct {
	gateway    string
	twfID      string
	client     *easyconnect.Client
	tcpOnly    bool
	l3         *easyConnectL3Stack
	hosts      map[string][]net.IP
	resolver   *net.Resolver
	expired    atomic.Bool
	unregister func()
}

func (ec *easyConnectClient) clientData() ([]byte, error) {
	if ec == nil || ec.isExpired() || ec.twfID == "" {
		return nil, nil
	}
	return encodeEasyConnectSession(ec.gateway, ec.twfID)
}

func (ec *easyConnectClient) isExpired() bool {
	if ec == nil {
		return true
	}
	return ec.expired.Load() || ec.l3.isExpired()
}

func (ec *easyConnectClient) Close() {
	if ec == nil {
		return
	}
	if ec.l3 != nil {
		_ = ec.l3.Close()
	}
	if ec.client != nil {
		ec.client.Close()
	}
	if ec.unregister != nil {
		ec.unregister()
	}
}

func (ec *easyConnectClient) dialTCP(ctx context.Context, addr *net.TCPAddr) (net.Conn, error) {
	if ec.isExpired() {
		return nil, ErrSessionExpired
	}
	if ec.tcpOnly {
		return ec.client.DialTCP(ctx, addr)
	}
	return ec.l3.dialTCP(ctx, addr)
}

func (ec *easyConnectClient) dialDNS(ctx context.Context, network, address string) (net.Conn, error) {
	if ec.isExpired() {
		return nil, ErrSessionExpired
	}
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("DNS 端口无效")
	}
	ip4 := net.ParseIP(host).To4()
	if ip4 == nil {
		return nil, errors.New("DNS 地址无效")
	}
	if ec.tcpOnly {
		return ec.client.DialTCP(ctx, &net.TCPAddr{IP: ip4, Port: port})
	}
	if strings.HasPrefix(network, "udp") {
		return ec.l3.dialUDP(ctx, &net.UDPAddr{IP: ip4, Port: port})
	}
	return ec.l3.dialTCP(ctx, &net.TCPAddr{IP: ip4, Port: port})
}

func connectEasyConnect(ctx context.Context, settings Settings, ask func(context.Context, Challenge) (Answer, error)) (*Session, error) {
	gateway, port, err := ParseGateway(settings.Gateway)
	if err != nil {
		return nil, err
	}
	server := net.JoinHostPort(gateway.Hostname(), strconv.Itoa(port))
	savedTWFID := parseEasyConnectSession(settings.Resume, server)
	if settings.ResumeOnly && savedTWFID == "" {
		return nil, ErrSessionExpired
	}
	if !settings.ResumeOnly && savedTWFID == "" && (strings.TrimSpace(settings.Username) == "" || settings.Password == "") {
		return nil, errors.New("请输入 EasyConnect 账号和密码")
	}

	transport, err := newGatewayTransport(gateway.Hostname())
	if err != nil {
		return nil, err
	}

	loginCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	unregister := easyConnectGateways.register(server)
	defer func() {
		if unregister != nil {
			unregister()
		}
	}()

	setupSession := func(twfID string, requireResources bool) (*Session, error) {
		unexpectedChallenge := func() error {
			return errors.New("EasyConnect 隧道初始化阶段收到了意外的二次验证请求")
		}
		ec := easyconnect.NewClient(easyconnect.Options{
			Server:    server,
			SessionID: twfID,
			Resources: easyconnect.ResourceOptions{
				Fetch:          true,
				IncludeDomains: true,
			},
			UnderlayDialer: transport,
			ChallengeHandler: authchallenge.HandlerFuncs{
				TextCaptcha: func(authchallenge.TextCaptchaChallenge) (authchallenge.TextCaptchaResponse, error) {
					return authchallenge.TextCaptchaResponse{}, unexpectedChallenge()
				},
				Code: func(authchallenge.CodeChallenge) (authchallenge.CodeResponse, error) {
					return authchallenge.CodeResponse{}, unexpectedChallenge()
				},
			},
		})
		if setupErr := runEasyConnectSetup(loginCtx, ec); setupErr != nil {
			ec.Close()
			if loginCtx.Err() != nil {
				return nil, localizeContextError(loginCtx.Err(), "登录或验证超时，请重新登录", "登录已取消")
			}
			if isEasyConnectSessionExpiredError(setupErr) {
				return nil, ErrSessionExpired
			}
			return nil, localizeEasyConnectError(setupErr)
		}
		ipRes, _ := ec.IPResources()
		domainRes, _ := ec.DomainResources()
		if requireResources && len(ipRes) == 0 && len(domainRes) == 0 {
			ec.Close()
			return nil, ErrSessionExpired
		}
		tcpOnly := ec.CanUseTCPTunnel()
		var l3 *easyConnectL3Stack
		if !tcpOnly {
			clientIP, ipErr := ec.IP()
			if ipErr != nil || clientIP.To4() == nil {
				ec.Close()
				return nil, errors.New("EasyConnect 网关未分配虚拟 IP，且未启用 TCP 隧道")
			}
			l3Conn, connErr := ec.NewL3Conn()
			if connErr != nil {
				ec.Close()
				return nil, localizeEasyConnectError(connErr)
			}
			l3, err = newEasyConnectL3Stack(l3Conn, clientIP)
			if err != nil {
				_ = l3Conn.Close()
				ec.Close()
				return nil, fmt.Errorf("无法初始化 EasyConnect 隧道协议栈：%w", err)
			}
		}
		resources := buildEasyConnectResources(ipRes, domainRes)
		rawHosts, _ := ec.DNSResource()
		hosts := normalizeEasyConnectHosts(rawHosts)
		wrapper := &easyConnectClient{
			gateway:    server,
			twfID:      twfID,
			unregister: unregister,
			client:     ec,
			tcpOnly:    tcpOnly,
			l3:         l3,
			hosts:      hosts,
		}
		if servers, _ := ec.DNSServers(); len(servers) > 0 {
			validServers := filterIPv4Strings(servers)
			if len(validServers) > 0 {
				wrapper.resolver = newGatewayResolver(validServers, func(ctx context.Context, network, server string) (net.Conn, error) {
					return wrapper.dialDNS(ctx, network, net.JoinHostPort(server, "53"))
				})
			}
		}
		if settings.Save != nil {
			if data, encErr := encodeEasyConnectSession(server, twfID); encErr == nil && len(data) > 0 {
				_ = settings.Save(data)
			}
		}
		unregister = nil // the session owns the registration now
		return &Session{
			ec:           wrapper,
			underlay:     transport,
			dialUnderlay: transport.DialContext,
			resources:    resources,
			hosts:        hosts,
			resolver:     wrapper.resolver,
		}, nil
	}

	if savedTWFID != "" {
		if sess, resumeErr := setupSession(savedTWFID, true); resumeErr == nil {
			return sess, nil
		} else {
			if loginCtx.Err() != nil {
				_ = transport.Close()
				return nil, resumeErr
			}
			expired := errors.Is(resumeErr, ErrSessionExpired)
			if settings.ResumeOnly {
				_ = transport.Close()
				if expired {
					return nil, ErrSessionExpired
				}
				return nil, resumeErr
			}
			if strings.TrimSpace(settings.Username) == "" || settings.Password == "" {
				_ = transport.Close()
				if expired {
					return nil, errors.New("已保存的 EasyConnect 会话已过期，请输入账号和密码重新登录")
				}
				return nil, resumeErr
			}
		}
	}

	twfID, authErr := authenticateEasyConnect(loginCtx, server, settings, transport.DialContext, ask)
	if authErr != nil {
		_ = transport.Close()
		if loginCtx.Err() != nil {
			return nil, localizeContextError(loginCtx.Err(), "登录或验证超时，请重新登录", "登录已取消")
		}
		return nil, authErr
	}
	sess, setupErr := setupSession(twfID, false)
	if setupErr != nil {
		_ = transport.Close()
		return nil, setupErr
	}
	return sess, nil
}

func runEasyConnectSetup(ctx context.Context, ec *easyconnect.Client) error {
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() {
		ec.Close()
	})
	defer stop()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("easyconnect setup panic: %v", r)
			}
		}()
		done <- ec.Setup()
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		ec.Close()
		return ctx.Err()
	}
}

func isEasyConnectSessionExpiredError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrSessionExpired) || errors.Is(err, easyconnect.ErrSangforShutdown) || errors.Is(err, easyconnect.ErrSangforReconnectLater) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "TCP tunnel C02: unexpected response")
}

func normalizeECDomain(raw string) string {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if d == "" {
		return ""
	}
	// upstream easyconnect/parse.go strips "*" from wildcard hosts like "*.example.com",
	// leaving ".example.com"; restore "*." so nelan's routing matcher handles wildcards.
	if strings.HasPrefix(d, ".") {
		d = "*" + d
	}
	return d
}

func formatECIPRange(start, end netip.Addr) string {
	start, end = start.Unmap(), end.Unmap()
	if start == end {
		return start.String()
	}
	return start.String() + " - " + end.String()
}

func buildEasyConnectResources(ipResources []client.IPResource, domainResources client.DomainResources) []resource {
	out := make([]resource, 0, len(ipResources)+len(domainResources))
	for _, r := range ipResources {
		start, ok1 := netip.AddrFromSlice(r.IPMin)
		end, ok2 := netip.AddrFromSlice(r.IPMax)
		if !ok1 || !ok2 {
			continue
		}
		start, end = start.Unmap(), end.Unmap()
		if !start.IsValid() || !end.IsValid() || start.BitLen() != end.BitLen() || start.Compare(end) > 0 {
			continue
		}
		label := formatECIPRange(start, end)
		appID := "ec:ip:" + label
		if !validRule(appID, r.PortMin, r.PortMax) {
			continue
		}
		proto := strings.TrimSpace(r.Protocol)
		if proto == "" {
			continue
		}
		out = append(out, resource{
			Resource: routing.Resource{
				AppID:     appID,
				AppName:   label,
				First:     start,
				Last:      end,
				FirstPort: uint16(r.PortMin),
				LastPort:  uint16(r.PortMax),
				Protocol:  proto,
			},
		})
	}
	for rawDomain, rules := range domainResources {
		domain := normalizeECDomain(rawDomain)
		if domain == "" {
			continue
		}
		appID := "ec:domain:" + domain
		for _, r := range rules {
			if !validRule(appID, r.PortMin, r.PortMax) {
				continue
			}
			proto := strings.TrimSpace(r.Protocol)
			if proto == "" {
				continue
			}
			out = append(out, resource{
				Resource: routing.Resource{
					AppID:     appID,
					AppName:   domain,
					Domain:    domain,
					FirstPort: uint16(r.PortMin),
					LastPort:  uint16(r.PortMax),
					Protocol:  proto,
				},
			})
		}
	}
	return out
}

func normalizeEasyConnectHosts(raw map[string][]net.IP) map[string][]net.IP {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string][]net.IP, len(raw))
	for host, ips := range raw {
		key := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if key == "" {
			continue
		}
		for _, ip := range ips {
			if ip4 := ip.To4(); ip4 != nil {
				out[key] = append(out[key], ip4)
			}
		}
	}
	return out
}

func filterIPv4Strings(servers []string) []string {
	var out []string
	for _, s := range servers {
		s = strings.TrimSpace(s)
		if s == "" || s == "0.0.0.0" {
			continue
		}
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
			out = append(out, s)
		}
	}
	return out
}

func (ec *easyConnectClient) lookupIPv4(ctx context.Context, host string) (net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return ip4, nil
		}
		return nil, errors.New("EasyConnect 暂仅支持 IPv4 目标")
	}
	if ips := ec.hosts[host]; len(ips) > 0 {
		return ips[0], nil
	}
	if ec.resolver != nil {
		var dnsExpired atomic.Bool
		lookupCtx := context.WithValue(ctx, dnsExpiredKey{}, &dnsExpired)
		addresses, _ := ec.resolver.LookupIP(lookupCtx, "ip4", host+".")
		if dnsExpired.Load() {
			ec.expired.Store(true)
			return nil, ErrSessionExpired
		}
		for _, ip := range addresses {
			if ip4 := ip.To4(); ip4 != nil {
				return ip4, nil
			}
		}
	}
	return nil, errors.New("接入点无法解析目标域名")
}

func (ec *easyConnectClient) dial(ctx context.Context, target routing.Target, r resource) (net.Conn, error) {
	if ec.isExpired() {
		return nil, ErrSessionExpired
	}
	ip4, err := ec.lookupIPv4(ctx, target.Host)
	if err != nil {
		return nil, err
	}
	conn, err := ec.dialTCP(ctx, &net.TCPAddr{IP: ip4, Port: int(target.Port)})
	if err != nil {
		if isEasyConnectSessionExpiredError(err) || ec.isExpired() {
			ec.expired.Store(true)
			return nil, ErrSessionExpired
		}
		return nil, fmt.Errorf("接入点无法连接目标 %s", target.Address())
	}
	return conn, nil
}
