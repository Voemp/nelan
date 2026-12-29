package device

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"

	"nelan/internal/store"
)

func TestTailnetIdentityFromLocalAPI(t *testing.T) {
	peer := netip.MustParseAddrPort("100.90.0.24:38533")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/whois" || r.URL.Query().Get("addr") != peer.String() {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(apitype.WhoIsResponse{
			Node: &tailcfg.Node{
				StableID:  "n-verified",
				Addresses: []netip.Prefix{netip.PrefixFrom(peer.Addr(), 32)},
			},
		})
	}))
	defer server.Close()
	tn := &tailnet{client: &local.Client{
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
		},
	}}
	id, err := tn.identify(t.Context(), net.TCPAddrFromAddrPort(peer))
	if err != nil || id != "n-verified" {
		t.Fatalf("identity = %q, %v", id, err)
	}
	for _, addr := range []string{"100.90.0.24:1", "127.0.0.1:38533", "192.168.1.17:123"} {
		_, err := tn.identify(t.Context(), net.TCPAddrFromAddrPort(netip.MustParseAddrPort(addr)))
		if !errors.Is(err, ErrIdentity) {
			t.Errorf("accepted %s without an identity", addr)
		}
	}
}

func TestVerifiedIDRejectsRoutedOrExpiredNodes(t *testing.T) {
	ip := netip.MustParseAddr("100.90.0.24")
	address := []netip.Prefix{netip.PrefixFrom(ip, 32)}
	for _, n := range []*tailcfg.Node{
		nil,
		{Addresses: address},
		{StableID: "n", AllowedIPs: address},
		{StableID: "n", Addresses: []netip.Prefix{netip.MustParsePrefix("100.90.0.0/24")}},
		{StableID: "n", Addresses: []netip.Prefix{netip.MustParsePrefix("100.90.0.23/32")}},
		{StableID: "n", Addresses: address, Expired: true},
		{StableID: "n", Addresses: address, KeyExpiry: time.Now().Add(-time.Hour)},
	} {
		if _, err := verifiedID(n, ip); !errors.Is(err, ErrIdentity) {
			t.Errorf("accepted unverified peer %+v", n)
		}
	}
}

func TestReadStatusFiltersStaleAndUntrustedAddresses(t *testing.T) {
	makePeer := func(id string, ip string) *ipnstate.PeerStatus {
		return &ipnstate.PeerStatus{ID: tailcfg.StableNodeID(id), DNSName: id + ".test.ts.net.", Online: true,
			InNetworkMap: true, TailscaleIPs: []netip.Addr{netip.MustParseAddr(ip)}}
	}
	st := &ipnstate.Status{
		BackendState: "Running", Self: makePeer("local", "100.90.0.1"),
		Peer: make(map[key.NodePublic]*ipnstate.PeerStatus),
	}
	stale := makePeer("stale", "100.90.0.2")
	stale.InNetworkMap = false
	expired := makePeer("expired", "100.90.0.3")
	expired.Expired = true
	for _, p := range []*ipnstate.PeerStatus{
		nil, st.Self, stale, expired, makePeer("remote", "fd7a:115c:a1e0::2"),
		makePeer("bad", "192.168.1.2"), makePeer("", "100.90.0.4"),
	} {
		st.Peer[key.NewNode().Public()] = p
	}
	got := readStatus(st)
	if !got.self.Online || len(got.peers) != 2 || got.peers[0].Online || got.peers[1].Name != "remote" {
		t.Fatalf("unexpected status %+v", got)
	}
	st.BackendState = "NeedsLogin"
	for _, u := range []string{"http://login.tailscale.com/", "https://login.tailscale.com@test.invalid", "file:///tmp/script"} {
		st.AuthURL = u
		if got := readStatus(st); got.loginURL != "" || len(got.peers) > 0 || got.self.Online {
			t.Fatalf("leaked stale state or accepted untrusted URL %+v", got)
		}
	}
	st.AuthURL = "https://login.tailscale.com/a/mock"
	if readStatus(st).loginURL != st.AuthURL {
		t.Fatal("missing interactive login link")
	}
}

type fakeSecrets map[string][]byte

func (f fakeSecrets) Get(k string) ([]byte, error) {
	if v, ok := f[k]; ok {
		return bytes.Clone(v), nil
	}
	return nil, mygo.ErrSecretNotFound
}

func (f fakeSecrets) Set(k string, v []byte) error {
	f[k] = bytes.Clone(v)
	return nil
}

func (f fakeSecrets) Delete(k string) error {
	delete(f, k)
	return nil
}

func TestSecretStateIsolatedAndEncryptedOverflow(t *testing.T) {
	root := t.TempDir()
	base := fakeSecrets{}
	dir := filepath.Join(root, "secrets")
	vault := store.NewSecretStore(base, dir)
	first := secretState{vault, root}
	other := secretState{vault, filepath.Join(root, "another-profile")}
	const k = ipn.MachineKeyStateKey
	for _, v := range [][]byte{[]byte("private-example"), bytes.Repeat([]byte("private-example"), 500)} {
		if err := first.WriteState(k, v); err != nil {
			t.Fatal(err)
		}
		if got, err := first.ReadState(k); err != nil || !bytes.Equal(v, got) {
			t.Fatalf("state read failed %v", err)
		}
		if _, err := other.ReadState(k); !errors.Is(err, ipn.ErrStateNotExist) {
			t.Fatal("directory reused identity", err)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("encrypted overflow %v %v", files, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
	if err != nil || bytes.Contains(data, []byte("private-example")) {
		t.Fatal("plaintext in overflow file or unreadable", err)
	}
	if err := first.WriteState(k, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := first.ReadState(k); !errors.Is(err, ipn.ErrStateNotExist) {
		t.Fatalf("expected deletion, got %v", err)
	}
}

func TestOpenTailnetRejectsAmbientLoginBeforeStarting(t *testing.T) {
	t.Setenv("TS_AUTHKEY", "do-not-use")
	dir := t.TempDir()
	_, err := openTailnet(dir, "", fakeSecrets{})
	if err == nil || strings.Contains(err.Error(), "do-not-use") {
		t.Fatal("did not safely reject ambient credentials")
	}
	if _, err := os.Stat(filepath.Join(dir, "tsnet")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("started tsnet")
	}
}
