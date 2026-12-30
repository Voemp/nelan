package app_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nelan/internal/app"
	"nelan/internal/network/tun"
)

type fakeSystemProxy struct {
	address string
	restore error
}

func (f *fakeSystemProxy) Enable(_ context.Context, address string) error {
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		return err
	}
	_ = conn.Close()
	f.address = address
	return nil
}

func (f *fakeSystemProxy) Disable(_ context.Context) error {
	if f.restore != nil {
		return f.restore
	}
	f.address = ""
	return nil
}

func TestProxyModeIsExclusiveWithTun(t *testing.T) {
	ctx := context.Background()
	settings := &fakeSystemProxy{}
	mode := app.NewProxyMode(settings, func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("test destination")
	})
	peer := app.NewTunMode(func() []netip.Prefix {
		return []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	}, nil, func(context.Context, []netip.Prefix, tun.Dial) (app.TunDevice, error) {
		return &fakeTunnel{}, nil
	})
	app.LinkModes(mode, peer)
	t.Cleanup(func() { _ = peer.Close(ctx); _ = mode.Close(ctx) })
	if err := peer.Set(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := mode.Set(ctx, true); err == nil || !strings.Contains(err.Error(), "TUN") {
		t.Fatalf("TUN 开启时应拒绝启用系统代理，实际 %v", err)
	}
	if mode.Active() {
		t.Fatal("拒绝后系统代理不应启用")
	}
	if err := peer.Set(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := mode.Set(ctx, true); err != nil {
		t.Fatal(err)
	}
	if !mode.Active() {
		t.Fatal("TUN 关闭后系统代理应能启用")
	}
}

func TestSystemProxyKeepsListenerUntilRestore(t *testing.T) {
	ctx := context.Background()
	settings := &fakeSystemProxy{}
	mode := app.NewProxyMode(settings, func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("test destination")
	})
	t.Cleanup(func() { settings.restore = nil; _ = mode.Close(ctx) })
	if err := mode.Set(ctx, true); err != nil {
		t.Fatal(err)
	}
	address := settings.address
	settings.restore = errors.New("test restore error")
	if err := mode.Set(ctx, false); !errors.Is(err, settings.restore) {
		t.Fatalf("应返回恢复失败，实际 %v", err)
	}
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatalf("系统代理仍指向 %s，监听器应继续工作：%v", address, err)
	}
	_ = conn.Close()
	settings.restore = nil
	if err := mode.Set(ctx, false); err != nil || settings.address != "" || mode.Active() {
		t.Fatalf("重试后未恢复系统代理：%v", err)
	}
	if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
		conn.Close()
		t.Fatal("系统设置已恢复，本地监听仍在运行")
	}
}

func TestMixedPortOwnershipAndRestore(t *testing.T) {
	ctx := t.Context()
	settings := &fakeSystemProxy{}
	mode := app.NewProxyMode(settings, nil)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()
	for _, invalid := range []string{"", "192.0.2.1:80", "127.0.0.1:0", "localhost:8080", "[::1%en0]:80"} {
		if mode.PointAt(ctx, invalid) == nil || mode.Active() || settings.address != "" {
			t.Fatalf("invalid endpoint accepted: %q", invalid)
		}
	}
	if err := mode.PointAt(ctx, addr); err != nil || mode.Target() != addr || settings.address != addr {
		t.Fatalf("did not use external listener: %v", err)
	}
	if mode.Set(ctx, true) == nil || mode.PointAt(ctx, "127.0.0.1:1") == nil {
		t.Fatal("replaced active endpoint without restore")
	}
	settings.restore = errors.New("in use")
	if !errors.Is(mode.Set(ctx, false), settings.restore) || mode.Target() != addr {
		t.Fatal("lost ownership after restore failure")
	}
	settings.restore = nil
	if err := mode.Close(ctx); err != nil || mode.Active() || settings.address != "" {
		t.Fatalf("restore: %v", err)
	}
	if err := settings.Enable(ctx, addr); err != nil {
		t.Fatalf("proxy closed someone else's listener: %v", err)
	}
}

func TestProxyReleaseTargetChecksOwnership(t *testing.T) {
	ctx := t.Context()
	settings := &fakeSystemProxy{}
	mode := app.NewProxyMode(settings, func(context.Context, string, string) (net.Conn, error) {
		return nil, net.ErrClosed
	})
	t.Cleanup(func() { settings.restore = nil; _ = mode.Close(context.Background()) })
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()
	if err := mode.PointAt(ctx, addr); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []string{"", "127.0.0.1:1"} {
		if err := mode.ReleaseTarget(ctx, stale); !errors.Is(err, app.ErrProxyTargetChanged) || settings.address != addr {
			t.Fatal("stale release changed the external target", err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := mode.ReleaseTarget(canceled, addr); !errors.Is(err, context.Canceled) || settings.address != addr {
		t.Fatal("released after cancellation", err)
	}
	settings.restore = errors.New("restore failed")
	if err := mode.ReleaseTarget(ctx, addr); !errors.Is(err, settings.restore) || mode.Target() != addr {
		t.Fatal("lost a pending restore", err)
	}
	settings.restore = nil
	for range 2 {
		if err := mode.ReleaseTarget(ctx, addr); err != nil || mode.Active() || settings.address != "" {
			t.Fatal("retry failed", err)
		}
	}
	if err := mode.Set(ctx, true); err != nil {
		t.Fatal(err)
	}
	builtIn := settings.address
	for _, stale := range []string{addr, "", builtIn} {
		if err := mode.ReleaseTarget(ctx, stale); !errors.Is(err, app.ErrProxyTargetChanged) || settings.address != builtIn || !mode.Active() {
			t.Fatal("released the security access listener", err)
		}
	}
}
