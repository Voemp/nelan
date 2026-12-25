package app_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"nelan/internal/app"
	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/vpn"
)

type sshJumpTestGateway struct {
	resources []routing.Resource
	mu        sync.Mutex
	dialed    []string
}

func (g *sshJumpTestGateway) Resources() []routing.Resource { return g.resources }
func (g *sshJumpTestGateway) Close() error                  { return nil }
func (g *sshJumpTestGateway) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	g.mu.Lock()
	g.dialed = append(g.dialed, address)
	g.mu.Unlock()
	return (&net.Dialer{}).DialContext(ctx, network, address)
}
func (g *sshJumpTestGateway) dialedAddresses() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.dialed...)
}

type testSSHServer struct {
	listener net.Listener
	mu       sync.Mutex
	targets  []string
	wait     sync.WaitGroup
}

type directTCPIPPayload struct {
	Host       string
	Port       uint32
	OriginHost string
	OriginPort uint32
}

func startTestSSHServer(t *testing.T, username, password string) *testSSHServer {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if meta.User() == username && string(pass) == password {
				return nil, nil
			}
			return nil, errors.New("unauthorized")
		},
	}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &testSSHServer{listener: listener}
	t.Cleanup(func() {
		_ = listener.Close()
		done := make(chan struct{})
		go func() {
			server.wait.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			server.wait.Add(1)
			go func() {
				defer server.wait.Done()
				server.handle(conn, config)
			}()
		}
	}()
	return server
}

func (s *testSSHServer) handle(conn net.Conn, config *ssh.ServerConfig) {
	defer conn.Close()
	serverConn, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer serverConn.Close()
	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		if newChannel.ChannelType() != "direct-tcpip" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		var payload directTCPIPPayload
		if err := ssh.Unmarshal(newChannel.ExtraData(), &payload); err != nil {
			_ = newChannel.Reject(ssh.Prohibited, "invalid payload")
			continue
		}
		target := net.JoinHostPort(payload.Host, strconv.Itoa(int(payload.Port)))
		s.mu.Lock()
		s.targets = append(s.targets, target)
		s.mu.Unlock()
		upstream, err := net.DialTimeout("tcp", target, 2*time.Second)
		if err != nil {
			_ = newChannel.Reject(ssh.ConnectionFailed, err.Error())
			continue
		}
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			_ = upstream.Close()
			continue
		}
		go ssh.DiscardRequests(channelRequests)
		go func() {
			defer channel.Close()
			defer upstream.Close()
			done := make(chan struct{})
			go func() {
				_, _ = io.Copy(channel, upstream)
				close(done)
			}()
			_, _ = io.Copy(upstream, channel)
			<-done
		}()
	}
}

func (s *testSSHServer) dialedTargets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.targets...)
}

func startEchoServer(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return listener
}

func TestSSHJumpRoutesOnlyConfiguredTargetsThroughJumpHost(t *testing.T) {
	sshServer := startTestSSHServer(t, "jump", "jump-secret")
	_, sshPortText, _ := net.SplitHostPort(sshServer.listener.Addr().String())
	sshPort, _ := strconv.Atoi(sshPortText)

	echo := startEchoServer(t)
	_, echoPortText, _ := net.SplitHostPort(echo.Addr().String())
	echoPort, _ := strconv.Atoi(echoPortText)
	target := echo.Addr().String()

	jumpIP := netipMustParse("127.0.0.1")
	gatewaySession := &sshJumpTestGateway{resources: []routing.Resource{{
		AppID: "ssh", AppName: "跳板机 SSH",
		First: jumpIP, Last: jumpIP, FirstPort: uint16(sshPort), LastPort: uint16(sshPort), Protocol: "tcp",
	}}}
	secrets := newMemorySecrets()
	configPath := filepath.Join(t.TempDir(), "config.json")
	service, err := app.Open(configPath, secrets, func(context.Context, vpn.Settings, func(context.Context, vpn.Challenge) (vpn.Answer, error)) (app.Session, error) {
		return gatewaySession, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	profile := store.Profile{
		ID: "p1", Name: "Corp", Gateway: "vpn.example.org", Username: "alice",
		SSHJump: store.SSHJump{
			Enabled:  true,
			Host:     "127.0.0.1",
			Port:     sshPort,
			Username: "jump",
			Targets:  []string{target},
		},
	}
	if err := service.SaveProfileWithOptions(profile, app.ProfileCredentialUpdate{SSHJumpPassword: "jump-secret"}); err != nil {
		t.Fatal(err)
	}
	configBytes, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(configBytes), "jump-secret") {
		t.Fatal("SSH jump password leaked into config.json")
	}
	if value, err := secrets.Get("p1.ssh"); err != nil || string(value) != "jump-secret" {
		t.Fatalf("stored SSH password = %q, %v", value, err)
	}
	saved := service.State().Profiles[0]
	if len(saved.SSHResources) != 1 || saved.SSHResources[0].AppID != "__nelan_ssh_jump__" ||
		saved.SSHResources[0].FirstPort != uint16(echoPort) || saved.SSHResources[0].LastPort != uint16(echoPort) {
		t.Fatalf("unexpected SSH resources: %+v", saved.SSHResources)
	}

	if err := service.Connect("p1", ""); err != nil {
		t.Fatal(err)
	}
	waitForOnline(t, service)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := service.DialContext(ctx, "tcp", target)
	if err != nil {
		t.Fatalf("dial through SSH jump: %v", err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo through SSH jump = %q, %v", buf, err)
	}

	if targets := sshServer.dialedTargets(); len(targets) != 1 || targets[0] != target {
		t.Fatalf("SSH jump targets = %v, want [%s]", targets, target)
	}
	dialed := gatewaySession.dialedAddresses()
	if len(dialed) != 1 || !strings.HasSuffix(dialed[0], ":"+sshPortText) {
		t.Fatalf("VPN tunnel dialed %v, want only the jump host port %s", dialed, sshPortText)
	}

	diag := service.TestRoute(target)
	if diag.Verdict != app.RouteMatched || diag.AppID != "__nelan_ssh_jump__" || !strings.Contains(diag.Message, "SSH 跳板") {
		t.Fatalf("unexpected online route diagnostics: %+v", diag)
	}

	// A second connection should reuse the cached SSH client and still work.
	conn2, err := service.DialContext(ctx, "tcp", target)
	if err != nil {
		t.Fatalf("second dial through SSH jump: %v", err)
	}
	conn2.Close()
	if got := len(gatewaySession.dialedAddresses()); got != 1 {
		t.Fatalf("expected cached SSH client reuse, VPN dials = %d", got)
	}
}

func TestSSHJumpRejectsInvalidTargetsAndMissingCredentials(t *testing.T) {
	secrets := newMemorySecrets()
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	base := store.Profile{
		ID: "p1", Name: "Corp", Gateway: "vpn.example.org",
		SSHJump: store.SSHJump{Enabled: true, Host: "127.0.0.1", Username: "jump", Targets: []string{"not a target"}},
	}
	if err := service.SaveProfileWithOptions(base, app.ProfileCredentialUpdate{SSHJumpPassword: "pw"}); err == nil || !strings.Contains(err.Error(), "目标") {
		t.Fatalf("invalid target accepted: %v", err)
	}
	base.SSHJump.Targets = []string{"127.0.0.1:6379"}
	if err := service.SaveProfileWithOptions(base, app.ProfileCredentialUpdate{}); err == nil || !strings.Contains(err.Error(), "密码或私钥") {
		t.Fatalf("missing SSH credentials accepted: %v", err)
	}
	if err := service.SaveProfileWithOptions(base, app.ProfileCredentialUpdate{SSHJumpPassword: "secret"}); err != nil {
		t.Fatal(err)
	}
	// Editing without a new password preserves the stored secret.
	base.SSHJump.Targets = []string{"127.0.0.1:6379, 10.0.0.0/24"}
	if err := service.SaveProfileWithOptions(base, app.ProfileCredentialUpdate{}); err != nil {
		t.Fatal(err)
	}
	if !service.HasSavedSSHJumpPassword("p1") {
		t.Fatal("saved SSH password was not preserved")
	}
	saved := service.State().Profiles[0]
	if len(saved.SSHJump.Targets) != 2 || saved.SSHJump.Targets[1] != "10.0.0.0/24" {
		t.Fatalf("normalized targets = %v", saved.SSHJump.Targets)
	}
	if err := service.SaveProfileWithOptions(base, app.ProfileCredentialUpdate{ClearSSHJumpPassword: true}); err == nil {
		t.Fatal("clearing the only SSH credential should fail validation")
	}
}

func netipMustParse(text string) netip.Addr {
	addr, err := netip.ParseAddr(text)
	if err != nil {
		panic(err)
	}
	return addr
}
