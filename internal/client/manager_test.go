package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nelan/internal/access"
	"nelan/internal/app"
	"nelan/internal/mihomo"
	"nelan/internal/profile"
	"nelan/tests/testutil"
)

type fakeCore struct {
	Engine
	status mihomo.Status
	raw    []byte
	events *[]string
	name   string
	reject string
}

func (f *fakeCore) Status() mihomo.Status { return f.status }
func (f *fakeCore) Check(ctx context.Context, raw []byte) error {
	if bytes.Contains(raw, []byte("invalid-core")) {
		return mihomo.ErrInvalidConfig
	}
	return ctx.Err()
}
func (f *fakeCore) Apply(ctx context.Context, raw []byte) error {
	d, err := profile.Parse(raw)
	if err != nil {
		return err
	}
	*f.events = append(*f.events, fmt.Sprint("apply:", d.Tun))
	if f.reject != "" && bytes.Contains(raw, []byte(f.reject)) {
		return mihomo.ErrListener
	}
	if !f.status.Running {
		f.status = mihomo.Status{Running: true, StartedAt: time.Now(), PID: 7}
	}
	f.raw = bytes.Clone(raw)
	f.name = "DIRECT"
	return nil
}
func (f *fakeCore) Reload(ctx context.Context, raw []byte) error {
	if !f.status.Running {
		return mihomo.ErrNotRunning
	}
	return f.Apply(ctx, raw)
}
func (f *fakeCore) Stop(context.Context) error {
	f.raw = nil
	f.status = mihomo.Status{}
	*f.events = append(*f.events, "stop")
	return nil
}
func (f *fakeCore) Snapshot(context.Context) (mihomo.Snapshot, error) {
	return mihomo.Snapshot{Status: f.status, At: time.Now(), Proxies: map[string]mihomo.Proxy{"Test": {Name: "Test", Type: "Selector", Now: f.name, All: []string{"DIRECT", "REJECT"}}}}, nil
}
func (f *fakeCore) Select(_ context.Context, group, node string) error { f.name = node; return nil }

type system struct {
	events     *[]string
	address    string
	fail, hold bool
}

func (s *system) Enable(ctx context.Context, address string) error {
	*s.events = append(*s.events, "proxy-on")
	if s.fail {
		return errors.New("PAC conflict")
	}
	s.address = address
	return nil
}
func (s *system) Disable(context.Context) error {
	*s.events = append(*s.events, "proxy-off")
	if s.hold {
		return errors.New("restore failed")
	}
	s.address = ""
	return nil
}

type guardTest struct {
	events       *[]string
	fail, refuse bool
}

func (g *guardTest) Prepare(context.Context, *profile.Document, *profile.Document) error {
	*g.events = append(*g.events, "journal")
	if g.refuse {
		return errors.New("route conflict")
	}
	return nil
}
func (g *guardTest) Verify(context.Context) error {
	*g.events = append(*g.events, "verify")
	if g.fail {
		return errors.New("not owned")
	}
	return nil
}
func (g *guardTest) Recover(context.Context) error {
	*g.events = append(*g.events, "recover")
	return nil
}
func setup(t *testing.T) (*Manager, *fakeCore, *system, *guardTest, []byte) {
	t.Helper()
	events := []string{}
	core := &fakeCore{events: &events}
	settings := &system{events: &events}
	guard := &guardTest{events: &events}
	mode := app.NewProxyMode(settings, nil)
	m, err := Open(Options{Dir: t.TempDir(), Core: core, Proxy: mode, Guard: guard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close(context.Background()) })
	return m, core, settings, guard, config(t)
}
func config(t *testing.T) []byte {
	t.Helper()
	return []byte(strings.Replace(local, "7890", fmt.Sprint(testutil.MixedLoopback(t).Port), 1))
}
func apply(t *testing.T, m *Manager, raw []byte) error {
	t.Helper()
	r, err := m.Preview(t.Context(), "测试", Version(m.State().Document), raw)
	if err != nil {
		return err
	}
	return m.Apply(t.Context(), r)
}

func TestNetworkSwitchUndoConflictAndRollback(t *testing.T) {
	m, core, settings, guard, raw := setup(t)
	ctx := t.Context()
	if err := apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	version := m.State().Document.Version
	draft := append(slices.Clone(raw), []byte("# 本地备注\n")...)
	merged, err := m.Switch(ctx, System, true, version, draft)
	if err != nil || settings.address != Loopback(m.State().Document.MixedPort) || !bytes.Equal(draft, merged) || !bytes.Equal(core.raw, raw) {
		t.Fatal("system", err)
	}
	for _, bad := range [][]byte{[]byte("rules: ["), append(slices.Clone(raw), []byte("tun: {enable: true}")...)} {
		if _, err = m.Switch(ctx, Tunnel, true, version, bad); !errors.Is(err, profile.ErrDraftConflict) || !m.State().Proxy || !bytes.Equal(core.raw, raw) {
			t.Fatalf("draft conflict %v", err)
		}
	}
	*core.events = nil
	merged, err = m.Switch(ctx, Tunnel, true, version, draft)
	if err != nil || !m.State().Tun || m.State().Proxy || !bytes.Contains(merged, []byte("本地备注")) || bytes.Contains(core.raw, []byte("本地备注")) {
		t.Fatal("tun", err)
	}
	if !slices.Equal(*core.events, []string{"proxy-off", "journal", "apply:true", "verify"}) {
		t.Fatal(*core.events)
	}
	settings.fail = true
	active := m.State().Document
	if _, err = m.Switch(ctx, System, true, active.Version, merged); err == nil || !m.State().Tun || m.State().Proxy || !bytes.Equal(core.raw, active.Raw) {
		t.Fatal("failed switching back", err, *core.events)
	}
	settings.fail = false
	if _, err = m.Undo(ctx, m.State().Change.Revision, merged); err != nil || !m.State().Proxy || m.State().Tun || !bytes.Equal(core.raw, raw) {
		t.Fatal("undo", err, *core.events)
	}
	saved, err := os.ReadFile(m.files.Path())
	if err != nil || !bytes.Equal(saved, raw) {
		t.Fatal("disk mismatch")
	}
	guard.fail = true
	if _, err = m.Switch(ctx, Tunnel, true, version, nil); err == nil || m.State().Tun || !m.State().Proxy || !bytes.Equal(core.raw, raw) {
		t.Fatal("guard", err, *core.events)
	}
	settings.hold = true
	if err = m.Stop(ctx); err == nil || !m.State().Running {
		t.Fatal("disabled before proxy restore")
	}
	settings.hold = false
	if err = m.Stop(ctx); err != nil || m.State().Running || m.State().Proxy {
		t.Fatal(err)
	}
}

func TestPreviewExternalDiskAndUnverifiedVersions(t *testing.T) {
	m, core, _, _, raw := setup(t)
	ctx := t.Context()
	preview, err := m.Preview(ctx, "导入", "", raw)
	if err != nil || len(*core.events) != 0 {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.files.Path()); !os.IsNotExist(err) {
		t.Fatal("preview wrote to disk")
	}
	if err := m.Apply(ctx, preview); err != nil {
		t.Fatal(err)
	}
	v := m.State().Document.Version
	proposed := append(slices.Clone(raw), []byte("log-level: info\n")...)
	review, err := m.Preview(ctx, "手写", v, proposed)
	if err != nil {
		t.Fatal(err)
	}
	external := []byte("mixed-port: 0\n# unreviewed\n")
	if err := os.WriteFile(m.files.Path(), external, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(ctx, review); !errors.Is(err, profile.ErrStale) {
		t.Fatalf("stale %v", err)
	}
	core.reject = "log-level"
	r, err := m.ReviewDisk("重新预览", proposed)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Apply(ctx, r); !errors.Is(err, profile.ErrApply) || !bytes.Equal(core.raw, raw) {
		t.Fatal("external config executed on rollback", err, string(core.raw))
	}
	if current, _ := os.ReadFile(m.files.Path()); !bytes.Equal(current, external) {
		t.Fatal("overwrote external change")
	}
	if err = m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	other, err := Open(Options{Dir: m.Dir(), Core: core})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(ctx)
	if err := other.Start(ctx, true); err != nil || other.State().Running || !other.State().DiskChanged {
		t.Fatal("unreviewed file auto-started", err)
	}
	current, err := other.ReviewDisk("外部变更", nil)
	if err != nil || len(current.Diff.Hunks) == 0 {
		t.Fatal("missing disk diff", err)
	}
	if err := other.Apply(ctx, current); err != nil || !bytes.Equal(core.raw, external) {
		t.Fatal("accept external", err)
	}
}

func TestReviewChecksAndManualChoice(t *testing.T) {
	m, core, _, _, raw := setup(t)
	ctx := t.Context()
	for _, bad := range []string{"external-controller: 127.0.0.1:9200\n", "listeners: [{name: test, type: tun}]\n", "iptables: {enable: true}\n", "invalid-core: true\n"} {
		if err := apply(t, m, append(slices.Clone(raw), bad...)); err == nil || core.status.Running {
			t.Fatalf("accepted %q", bad)
		}
	}
	clean, err := RemoveControllers(append(slices.Clone(raw), "external-controller: 127.0.0.1:9200\n"...))
	if err != nil || !bytes.Equal(raw, clean) {
		t.Fatal("clean", err)
	}
	if err = apply(t, m, raw); err != nil {
		t.Fatal(err)
	}
	v := m.State().Document.Version
	if err = m.Select(ctx, v, "Test", "REJECT"); err != nil || core.name != "REJECT" || !bytes.Equal(raw, core.raw) {
		t.Fatal("select", err)
	}
	if _, err = m.Undo(ctx, m.State().Change.Revision, nil); err != nil || core.name != "DIRECT" {
		t.Fatal("undo", err)
	}
	if err = m.Select(ctx, v, "Test", "missing"); err == nil {
		t.Fatal("missing")
	}
	if err = apply(t, m, append(slices.Clone(raw), "# update\n"...)); err != nil {
		t.Fatal(err)
	}
	r, err := m.Rollback(v)
	if err != nil || m.Apply(ctx, r) != nil || !bytes.Equal(core.raw, raw) {
		t.Fatal("rollback", err)
	}
	if err := m.Export(filepath.Join(t.TempDir(), "copy.yaml"), raw); err != nil {
		t.Fatal(err)
	}
	if err := m.Export(m.files.Path(), raw); err == nil {
		t.Fatal("bypassed review")
	}
}

func TestBridgeAndCoreUnexpectedExit(t *testing.T) {
	events := []string{}
	core := &fakeCore{events: &events}
	settings := &system{events: &events}
	service, err := app.Open(filepath.Join(t.TempDir(), "config.json"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	m, err := Open(Options{Dir: t.TempDir(), Core: core, Service: service, Access: access.New(service), Proxy: app.NewProxyMode(settings, nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(t.Context())
	if err = apply(t, m, config(t)); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Switch(t.Context(), System, true, m.State().Document.Version, nil); err != nil {
		t.Fatal(err)
	}
	core.status.Running = false
	if err = m.Poll(t.Context()); !errors.Is(err, mihomo.ErrExited) || m.State().Proxy || m.State().Problem == "" {
		t.Fatal("exit", err)
	}
	if err = m.Start(t.Context(), false); err != nil || !m.State().Running {
		t.Fatal("resume", err)
	}
}
