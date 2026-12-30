//go:build linux && !android && notification_e2e

package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/godbus/dbus/v5"

	"nelan/internal/ui/devices"
)

const (
	notificationChild = "--nelan-test-notification-dbus"
	notificationDone  = "nelan notification D-Bus checks passed"
	notificationBus   = "org.freedesktop.Notifications"
	notificationPath  = dbus.ObjectPath("/org/freedesktop/Notifications")
)

// Run as an ordinary user with GTK 4, dbus-run-session and Weston 14+:
// go test -count=1 -tags notification_e2e -run '^TestLinuxDeviceNotifications$' ./internal/desktop
func TestLinuxDeviceNotifications(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("run the notification test as an unprivileged user")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	weston, err := exec.LookPath("weston")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, sub := range []string{"run", "home", "config", "data", "cache", "state", "nelan", "tmp"} {
		if err := os.Mkdir(filepath.Join(root, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// No service directories or activation rules. Even an absent test
	// service must never cause a real desktop daemon to be started.
	conf := filepath.Join(root, "bus.conf")
	config := `<busconfig><type>session</type><listen>` + notificationAddress(root) + `</listen>
		<auth>EXTERNAL</auth><policy context="default">
		<allow own="org.freedesktop.Notifications"/>
		<allow send_destination="*"/><allow receive_sender="*"/>
		</policy></busconfig>`
	if err := os.WriteFile(conf, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// Weston can exit successfully even when its program failed. Print
	// the marker only after a clean exit, including the race detector's
	// final checks. Pass all paths as arguments, never as shell code.
	cmd := exec.CommandContext(ctx, "dbus-run-session", "--config-file="+conf, "--",
		weston, "--backend=headless", "--renderer=pixman", "--shell=kiosk",
		"--no-config", "--socket=nelan-notify", "--", "/bin/sh", "-ec",
		`"$1" "$2" && printf '%s\n' "$3"`, "notify", exe, notificationChild, notificationDone)
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=" + root + "/home", "TMPDIR=" + root + "/tmp",
		"XDG_RUNTIME_DIR=" + root + "/run", "XDG_CONFIG_HOME=" + root + "/config", "XDG_CONFIG_DIRS=" + root + "/config",
		"XDG_DATA_HOME=" + root + "/data", "XDG_CACHE_HOME=" + root + "/cache", "XDG_STATE_HOME=" + root + "/state",
		"NELAN_CONFIG_DIR=" + root + "/nelan", "DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + root + "/no-system-bus",
		"GDK_BACKEND=wayland", "GSK_RENDERER=cairo", "GSETTINGS_BACKEND=memory", "GIO_USE_VFS=local",
		"GTK_A11Y=none", "NO_AT_BRIDGE=1", "LIBGL_ALWAYS_SOFTWARE=1", "XDG_SESSION_TYPE=wayland",
	}
	// Support an unpacked GTK/Weston installation without inheriting a
	// display, bus address, user configuration or activation environment.
	for _, k := range []string{"LD_LIBRARY_PATH", "WESTON_MODULE_MAP", "WESTON_DATA_DIR", "XDG_DATA_DIRS"} {
		if value := os.Getenv(k); value != "" {
			cmd.Env = append(cmd.Env, k+"="+value)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	// An echo of Weston's command line also contains the marker.
	completed := false
	for line := range strings.Lines(string(output)) {
		line = strings.TrimSpace(line)
		if line == notificationDone {
			completed = true
		}
		if strings.HasPrefix(line, "D-Bus ") {
			t.Log(line)
		}
	}
	if err == nil && !completed {
		err = errors.New("Weston stopped without a successful child exit")
	}
	if err != nil {
		t.Fatalf("native notification child: %v\n%s", err, output)
	}
}

func notificationAddress(root string) string {
	return "unix:path=" + dbus.EscapeBusAddressValue(filepath.Join(root, "run", "bus"))
}

// The normal TestMain installs apptest's fake backend. Only the isolated
// child takes this branch, on the main goroutine before TestMain runs.
func init() {
	if len(os.Args) != 2 || os.Args[1] != notificationChild {
		return
	}
	if err := runNotificationChild(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runNotificationChild() error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	endpoint, _, _ := strings.Cut(addr, ",")
	if os.Geteuid() == 0 || endpoint != notificationAddress(root) || strings.Contains(addr, ";") ||
		os.Getenv("XDG_RUNTIME_DIR") != root+"/run" || os.Getenv("WAYLAND_DISPLAY") != "nelan-notify" ||
		os.Getenv("HOME") != root+"/home" || os.Getenv("NELAN_CONFIG_DIR") != root+"/nelan" {
		return errors.New("refusing to use a desktop outside the private test session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := dbus.Connect(addr, dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer conn.Close()
	svc := &notificationServer{closed: make(chan uint32, 16)}
	if err := conn.Export(svc, notificationPath, notificationBus); err != nil {
		return err
	}
	owner, err := conn.RequestName(notificationBus, dbus.NameFlagDoNotQueue)
	if err != nil || owner != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("private notification name unavailable: %v (%v)", owner, err)
	}
	mygo.App.SetPath(mygo.PathUserData, root+"/nelan")
	done := make(chan error, 1)
	mygo.App.WhenReady(func() {
		go func() {
			done <- svc.exercise(ctx, conn)
			mygo.App.Quit()
		}()
	})
	if err := mygo.App.Run(); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	default:
		return errors.New("desktop stopped before notification checks completed")
	}
}

// These exported methods implement the freedesktop wire signatures. MyGo
// uses GIO on its own connection and waits synchronously for each reply.
type notificationServer struct {
	issued atomic.Uint32
	closed chan uint32
}

func (s *notificationServer) Notify(_ string, replaces uint32, _, title, body string, actions []string, _ map[string]dbus.Variant, _ int32) (uint32, *dbus.Error) {
	want := []string{"default", "Open", "mygo-action:check", "检查 A 状态", "mygo-action:direct", "切换到本地直连"}
	if replaces != 0 || title != "家中主机 A 暂时不可用" || body != "已暂停经 A 转发的流量。恢复连接后将自动继续。" || !slices.Equal(actions, want) {
		return 0, dbus.MakeFailedError(fmt.Errorf("unexpected Notify(%d, %q, %q, %q)", replaces, title, body, actions))
	}
	id := s.issued.Add(1)
	if id == 1 {
		fmt.Printf("D-Bus Notify %q %q %q\n", title, body, actions)
	}
	return id, nil
}

func (s *notificationServer) CloseNotification(id uint32) *dbus.Error {
	s.closed <- id
	return nil
}

func (s *notificationServer) exercise(ctx context.Context, conn *dbus.Conn) error {
	if !mygo.NotificationsSupported() {
		return errors.New("MyGo did not find the private D-Bus session")
	}
	type delivery struct {
		windows int
		request devices.NotificationRequest
	}
	var windows int // main thread only
	got := make(chan delivery, 16)
	notices := deviceNotifications{
		showWindow: func() { windows++ },
		open: func(req devices.NotificationRequest) bool {
			got <- delivery{windows, req}
			return true
		},
	}
	closed := func(want uint32) error {
		select {
		case id := <-s.closed:
			if id != want {
				return fmt.Errorf("closed %d, want %d", id, want)
			}
			return nil
		case <-ctx.Done():
			return fmt.Errorf("waiting for CloseNotification(%d): %w", want, ctx.Err())
		}
	}
	// The daemon can send an action after the desktop lifetime has ended.
	// MyGo still closes the notification, but no window may be opened.
	lifetime, cancel := context.WithCancel(ctx)
	err := notices.show(lifetime, outage(1))
	cancel()
	if err != nil {
		return err
	}
	if err := conn.Emit(notificationPath, notificationBus+".ActionInvoked", uint32(1), "mygo-action:direct"); err != nil {
		return err
	}
	if err := closed(1); err != nil {
		return err
	}
	if err := notices.show(ctx, outage(3)); err != nil {
		return err
	}
	for i, step := range []struct {
		key  string
		want devices.NotificationAction
	}{
		{"default", devices.OpenPanel},
		{"mygo-action:check", devices.CheckStatus},
		{"mygo-action:direct", devices.PromptDirect},
		{"mygo-action:unknown", devices.OpenPanel},
	} {
		id := uint32(i + 3)
		ev := outage(uint64(2*id - 1))
		if err := notices.show(ctx, ev); err != nil {
			return err
		}
		if i == 0 {
			if err := closed(2); err != nil {
				return err
			}
		}
		if err := notices.show(ctx, ev); err != nil {
			return err
		}
		if err := notices.show(ctx, outage(1)); err != nil {
			return err
		}
		if n := s.issued.Load(); n != id {
			return fmt.Errorf("received %d notifications, want %d", n, id)
		}
		// Send a late action for the replaced or consumed banner first.
		// Both signals travel in order on one connection. The next valid
		// dispatch proves that the stale one was ignored, without sleeping.
		if err := conn.Emit(notificationPath, notificationBus+".ActionInvoked", id-1, "mygo-action:direct"); err != nil {
			return err
		}
		if err := conn.Emit(notificationPath, notificationBus+".ActivationToken", id, "nelan-test"); err != nil {
			return err
		}
		if err := conn.Emit(notificationPath, notificationBus+".ActionInvoked", id, step.key); err != nil {
			return err
		}
		if err := closed(id); err != nil {
			return err
		}
		want := delivery{i + 1, devices.NotificationRequest{Exit: ev.ExitSelection, Action: step.want}}
		select {
		case d := <-got:
			if d != want {
				return fmt.Errorf("action %q: got %+v, want %+v", step.key, d, want)
			}
			fmt.Printf("D-Bus ActionInvoked(%d, %q) -> %+v\n", id, step.key, d.request)
		case <-ctx.Done():
			return fmt.Errorf("waiting for action %q: %w", step.key, ctx.Err())
		}
	}
	return nil
}
