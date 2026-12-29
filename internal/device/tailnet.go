// Package device connects nelan hosts and terminals over a private Tailscale
// node. It never changes the machine's Tailscale, DNS, routes or proxy settings.
package device

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"

	"nelan/internal/store"
)

// Port is only listened on inside the userspace tailnet.
const Port = 42761

var ErrIdentity = errors.New("无法验证组网设备身份")

// Node.ID is Tailscale's stable node ID. Names and IPs are display and
// transport metadata, never authorization keys.
type Node struct {
	ID, Name, OS string
	IP           netip.Addr
	Online       bool
}

type meshState struct {
	self     Node
	peers    []Node
	loginURL string
	state    string
}

// The private seam lets tests exercise the actual wire protocol over
// loopback. Production callers cannot provide a self-asserted identity.
type mesh interface {
	status(context.Context) (meshState, error)
	listen() (net.Listener, error)
	dial(context.Context, Node) (net.Conn, error)
	identify(context.Context, net.Addr) (string, error)
	Close() error
}

type tailnet struct {
	*tsnet.Server
	client *local.Client
}

func openTailnet(dir, hostname string, secrets store.Secrets) (mesh, error) {
	if dir == "" || secrets == nil {
		return nil, errors.New("组网需要独立配置目录和系统凭据存储")
	}
	// tsnet otherwise silently picks up credentials for unrelated services.
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CLIENT_SECRET", "TS_CLIENT_ID", "TS_ID_TOKEN", "TS_AUDIENCE", "TS_CONTROL_URL", "TSNET_FORCE_LOGIN"} {
		if os.Getenv(name) != "" {
			return nil, fmt.Errorf("请移除环境变量 %s 后再使用独立组网身份", name)
		}
	}
	if hostname == "" {
		hostname = "nelan"
	}
	root, err := filepath.Abs(filepath.Join(dir, "tsnet"))
	if err != nil {
		return nil, err
	}
	srv := &tsnet.Server{
		Dir:      root,
		Hostname: hostname,
		Store:    &secretState{secrets, root},
		// The interactive login URL is surfaced on demand, never logged by nelan.
		UserLogf: func(string, ...any) {},
	}
	client, err := srv.LocalClient() // starts only this node, without awaiting login
	if err != nil {
		_ = srv.Close()
		return nil, errors.New("无法启动独立 Tailscale 节点，请检查凭据存储与网络")
	}
	return &tailnet{srv, client}, nil
}

func (t *tailnet) listen() (net.Listener, error) {
	return t.Listen("tcp", fmt.Sprintf(":%d", Port))
}

func (t *tailnet) status(ctx context.Context) (meshState, error) {
	status, err := t.client.Status(ctx)
	if err != nil {
		return meshState{}, err
	}
	return readStatus(status), nil
}

func readStatus(st *ipnstate.Status) meshState {
	out := meshState{state: st.BackendState}
	if st.BackendState == ipn.NeedsLogin.String() {
		u, err := url.Parse(st.AuthURL)
		if err == nil && u.Scheme == "https" && u.Host == "login.tailscale.com" && u.User == nil {
			out.loginURL = st.AuthURL
		}
	}
	if st.BackendState != ipn.Running.String() || st.Self == nil {
		return out
	}
	out.self = node(st.Self)
	if !out.self.Online {
		return out
	}
	for _, p := range st.Peer {
		if p == nil || !p.InNetworkMap || p.ID.IsZero() || p.ID == st.Self.ID {
			continue
		}
		if n := node(p); n.IP.IsValid() {
			out.peers = append(out.peers, n)
		}
	}
	slices.SortFunc(out.peers, func(a, b Node) int {
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func node(p *ipnstate.PeerStatus) Node {
	name, _, _ := strings.Cut(p.DNSName, ".")
	if name == "" {
		name = p.HostName
	}
	n := Node{ID: string(p.ID), Name: name, OS: p.OS}
	for _, ip := range p.TailscaleIPs {
		if tsaddr.IsTailscaleIP(ip) {
			n.IP = ip.Unmap()
			if n.IP.Is4() {
				break
			}
		}
	}
	n.Online = n.ID != "" && n.IP.IsValid() && p.Online && !p.Expired &&
		(p.KeyExpiry == nil || p.KeyExpiry.IsZero() || p.KeyExpiry.After(time.Now()))
	return n
}

func (t *tailnet) identify(ctx context.Context, remote net.Addr) (string, error) {
	addr, err := netip.ParseAddrPort(remote.String())
	if err != nil || !tsaddr.IsTailscaleIP(addr.Addr()) {
		return "", ErrIdentity
	}
	who, err := t.client.WhoIs(ctx, addr.String())
	if err != nil || who == nil {
		return "", ErrIdentity
	}
	return verifiedID(who.Node, addr.Addr().Unmap())
}

func verifiedID(n *tailcfg.Node, ip netip.Addr) (string, error) {
	if n == nil || n.StableID.IsZero() || n.Expired || (!n.KeyExpiry.IsZero() && !n.KeyExpiry.After(time.Now())) {
		return "", ErrIdentity
	}
	// An AllowedIPs route through a subnet router is not a device identity.
	for _, addr := range n.Addresses {
		if addr.IsSingleIP() && addr.Addr() == ip && tsaddr.IsTailscaleIP(ip) {
			return string(n.StableID), nil
		}
	}
	return "", ErrIdentity
}

func (t *tailnet) dial(ctx context.Context, peer Node) (net.Conn, error) {
	if !peer.Online || peer.ID == "" || !tsaddr.IsTailscaleIP(peer.IP) {
		return nil, ErrIdentity
	}
	// Server.Dial may fall back to a host-network dial when a peer vanishes.
	// Use only tsnet's userspace TCP dialer, then verify the connected endpoint
	// again before putting even a target hostname on the stream.
	d, ok := t.Sys().Dialer.GetOK()
	if !ok || d.NetstackDialTCP == nil {
		return nil, ErrIdentity
	}
	conn, err := d.NetstackDialTCP(ctx, netip.AddrPortFrom(peer.IP, Port))
	if err != nil {
		return nil, err
	}
	id, err := t.identify(ctx, conn.RemoteAddr())
	if err != nil || id != peer.ID {
		_ = conn.Close()
		return nil, ErrIdentity
	}
	return conn, nil
}

// secretState stores tsnet's machine and profile material via nelan's
// SecretStore, including its encrypted overflow for large values. Bind keys
// to the app directory so separate profiles never reuse a machine identity.
type secretState struct {
	secrets store.Secrets
	root    string
}

func (s *secretState) key(id ipn.StateKey) string {
	return fmt.Sprintf("nelan.tsnet.%x", sha256.Sum256([]byte(s.root+"\x00"+string(id))))
}

func (s *secretState) ReadState(id ipn.StateKey) ([]byte, error) {
	v, err := s.secrets.Get(s.key(id))
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, ipn.ErrStateNotExist
	}
	return v, err
}

func (s *secretState) WriteState(id ipn.StateKey, v []byte) error {
	if v == nil {
		err := s.secrets.Delete(s.key(id))
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return nil
		}
		return err
	}
	return s.secrets.Set(s.key(id), v)
}
