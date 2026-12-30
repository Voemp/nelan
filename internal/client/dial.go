package client

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"

	"nelan/internal/access"
	"nelan/internal/diagnosis"
	"nelan/internal/mihomo"
	"nelan/internal/traffic"
)

// Public forwarding and a local verification both enter the user's current
// configuration via its loopback mixed listener. Never fall back to a direct
// connection or resolve the target before the core sees it.
func (m *Manager) endpoint() (string, error) {
	if m.closed || m.live == nil || !m.core.Status().Running {
		return "", mihomo.ErrNotRunning
	}
	if m.live.Version != Version(m.doc) {
		return "", errStopRequired
	}
	if m.terminal != "" {
		return "", ErrTerminal
	}
	addr := Loopback(m.live.MixedPort)
	for _, l := range m.live.Listeners {
		if l.Path == "mixed-port" && l.Network == "tcp" && l.Address == addr && addr != "" {
			return addr, nil
		}
	}
	return "", ErrMixed
}

func (m *Manager) Ready(ctx context.Context) bool {
	// A simultaneous sample is not an outage. In particular, reporting a
	// false failure here would tear down other devices' healthy streams.
	m.mu.Lock()
	address, err := m.endpoint()
	m.mu.Unlock()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	c, err := new(net.Dialer).DialContext(ctx, "tcp4", address)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func (m *Manager) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" {
		return nil, access.ErrTCPOnly
	}
	host, port, err := net.SplitHostPort(address)
	n, e := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || n == 0 || host == "" || strings.ContainsAny(host, "/\\%?#@\x00 \r\n\t") {
		return nil, mihomo.ErrArgument
	}
	if m.access != nil && m.access.Protected(network, address) {
		return nil, access.ErrDeviceDenied
	}
	m.mu.Lock()
	gateway, err := m.endpoint()
	started := m.core.Status().StartedAt
	if err == nil {
		if ip := net.ParseIP(host); ip != nil && (ip.IsUnspecified() || ip.IsMulticast()) {
			err = mihomo.ErrArgument
		}
		for _, l := range m.live.Listeners {
			if l.Network == "tcp" && int(n) >= l.Port && int(n) <= l.EndPort && (net.ParseIP(host).IsLoopback() || strings.EqualFold(strings.TrimSuffix(host, "."), "localhost")) {
				err = errors.New("目标与本机代理入口相同，已阻止回送")
				break
			}
		}
	}
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	dialer, err := proxy.SOCKS5("tcp4", gateway, nil, &net.Dialer{Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	conn, err := dialer.(proxy.ContextDialer).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	current, err := m.endpoint()
	same := m.core.Status().StartedAt.Equal(started) && current == gateway
	m.mu.Unlock()
	if err != nil || !same || ctx.Err() != nil || m.access != nil && m.access.Protected(network, address) {
		_ = conn.Close()
		return nil, errors.Join(errors.New("本机入口或目标范围已变化，连接已取消"), err, ctx.Err())
	}
	return conn, nil
}

// Check is invoked only by an explicit single-target confirmation. It does
// not replay a request. For TLS we verify the server certificate. Other
// protocols can only provide an unsolicited greeting or transport evidence.
func (m *Manager) Check(ctx context.Context, original traffic.Record) (diagnosis.CheckResult, error) {
	var result diagnosis.CheckResult
	old, ok := m.State().Traffic.Find(original.ID)
	if !ok || old.Device != "本机" || old.Target() != original.Target() || !strings.EqualFold(old.Network, "tcp") {
		return result, errors.New("此记录无法在本机复测")
	}
	switch strings.ToLower(old.Reason) {
	case "loop", "loopback", "代理回送", "疑似回送", "安全接入会话失效", "access session expired":
		return result, errors.New("请先核对回送或安全接入状态")
	}
	ctx, cancel := context.WithTimeout(ctx, 13*time.Second)
	defer cancel()
	conn, err := m.DialContext(ctx, "tcp", old.Target())
	if err != nil {
		return result, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	// A SOCKS success alone is not proof that the target connection exists.
	// Take the snapshot before a short-lived TLS peer has a chance to close.
	for i := 0; i < 5; i++ {
		if i != 0 {
			select {
			case <-ctx.Done():
				return result, ctx.Err()
			case <-time.After(45 * time.Millisecond):
			}
		}
		snap, err := m.core.Snapshot(ctx)
		if err != nil {
			break
		}
		if x, ok := mihomo.MatchSOCKS(snap, conn, old.Target()); ok {
			m.mu.Lock()
			if m.live != nil && m.core.Status().StartedAt.Equal(snap.StartedAt) {
				m.history.Observe(Frame(snap))
				m.publish()
				for _, r := range m.State().Traffic.Records {
					if r.CoreID == x.ID && r.State == traffic.Active && r.Started.Equal(x.Start) && r.ID != old.ID {
						result.Record = r
						result.Connected = true
						break
					}
				}
			}
			m.mu.Unlock()
			break
		}
	}
	if old.Port == "443" {
		host, _, _ := net.SplitHostPort(old.Target())
		c := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		result.Responded = c.HandshakeContext(ctx) == nil
	} else {
		if err := conn.SetReadDeadline(time.Now().Add(1500 * time.Millisecond)); err != nil {
			return result, err
		}
		var scratch [1]byte
		count, _ := conn.Read(scratch[:])
		result.Responded = count > 0
	}
	return result, ctx.Err()
}
