package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeBackend is an in-memory proxyBackend, so tests exercise the journal,
// rollback and recovery logic without touching the machine's network.
type fakeBackend struct {
	settings *ProxySettings
	// failWriteByName maps a service name to the error its writes return.
	failWriteByName map[string]error
	// failFirst counts WriteService calls that fail before succeeding,
	// exercising the retry path.
	failFirst int
	// onWrite runs inside WriteService so a test can observe state at
	// write time, such as whether the journal already exists.
	onWrite func(svc ServiceProxy)

	writes []ServiceProxy
	notify int
}

func (f *fakeBackend) Read(ctx context.Context) (*ProxySettings, error) {
	return copySettings(f.settings), nil
}

func (f *fakeBackend) WriteService(ctx context.Context, svc ServiceProxy) error {
	f.writes = append(f.writes, svc)
	if f.onWrite != nil {
		f.onWrite(svc)
	}
	if f.failFirst > 0 {
		f.failFirst--
		return errors.New("临时写入失败")
	}
	if err, ok := f.failWriteByName[svc.Name]; ok {
		return err
	}
	for i := range f.settings.Services {
		if f.settings.Services[i].Name == svc.Name {
			f.settings.Services[i] = svc
			return nil
		}
	}
	f.settings.Services = append(f.settings.Services, svc)
	return nil
}

func (f *fakeBackend) Notify() { f.notify++ }

func copySettings(s *ProxySettings) *ProxySettings {
	out := &ProxySettings{Services: make([]ServiceProxy, len(s.Services))}
	copy(out.Services, s.Services)
	return out
}

func sameSettings(got, want *ProxySettings) bool {
	if len(got.Services) != len(want.Services) {
		return false
	}
	for i := range got.Services {
		if got.Services[i] != want.Services[i] {
			return false
		}
	}
	return true
}

// testSettings is the starting state: two network services, no proxy, one
// with a stored but disabled server.
func testSettings() *ProxySettings {
	return &ProxySettings{Services: []ServiceProxy{
		{Name: "Wi-Fi"},
		{Name: "USB LAN", Web: Endpoint{Server: "10.0.0.1", Port: 8080}},
	}}
}

func newFakeProxy(t *testing.T, settings *ProxySettings) (*Proxy, *fakeBackend, string) {
	t.Helper()
	journalPath := filepath.Join(t.TempDir(), "proxy-journal.json")
	backend := &fakeBackend{settings: settings}
	p, err := openProxy(journalPath, backend)
	if err != nil {
		t.Fatalf("openProxy: %v", err)
	}
	return p, backend, journalPath
}

func journalGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("恢复日志 %s 应已删除，stat 错误：%v", path, err)
	}
}

func TestEnableRecordsJournalBeforeWriting(t *testing.T) {
	p, backend, journalPath := newFakeProxy(t, testSettings())
	var seen []journal
	backend.onWrite = func(svc ServiceProxy) {
		j, found, err := readJournal(journalPath)
		if err != nil || !found {
			t.Errorf("写入 %s 时恢复日志缺失：%v", svc.Name, err)
			return
		}
		seen = append(seen, j)
	}
	if err := p.Enable(context.Background(), "127.0.0.1:1080"); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("两次写入时日志都应存在，实际 %d 次", len(seen))
	}
	if !sameSettings(seen[0].Saved, testSettings()) {
		t.Errorf("日志应记录旧设置 %+v，实际 %+v", testSettings(), seen[0].Saved)
	}
	want := &ProxySettings{Services: []ServiceProxy{
		{Name: "Wi-Fi", Web: Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}, Secure: Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}},
		{Name: "USB LAN", Web: Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}, Secure: Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}},
	}}
	if !sameSettings(seen[0].Written, want) {
		t.Errorf("日志应记录计划写入值 %+v，实际 %+v", want, seen[0].Written)
	}
	if !sameSettings(backend.settings, want) {
		t.Errorf("启用后系统设置应为 %+v，实际 %+v", want, backend.settings)
	}
	// The journal stays while nelan holds the settings, for crash recovery.
	if _, err := os.Stat(journalPath); err != nil {
		t.Errorf("启用后日志应保留：%v", err)
	}
	if backend.notify == 0 {
		t.Error("启用后应通知系统设置已变化")
	}
}

func TestEnableRefusesForeignProxy(t *testing.T) {
	settings := &ProxySettings{Services: []ServiceProxy{{
		Name:   "Wi-Fi",
		Web:    Endpoint{Enabled: true, Server: "10.0.0.9", Port: 8888},
		Secure: Endpoint{Enabled: true, Server: "10.0.0.9", Port: 8888},
	}}}
	p, backend, journalPath := newFakeProxy(t, settings)
	err := p.Enable(context.Background(), "127.0.0.1:1080")
	if err == nil || !strings.Contains(err.Error(), "无法接续") {
		t.Fatalf("应返回中文无法接续错误，实际：%v", err)
	}
	if len(backend.writes) != 0 {
		t.Errorf("拒绝后不应写入，实际写入 %d 次", len(backend.writes))
	}
	journalGone(t, journalPath)
	if !sameSettings(backend.settings, settings) {
		t.Errorf("原设置应保留，实际 %+v", backend.settings)
	}
}

func TestEnableRefusesPAC(t *testing.T) {
	settings := &ProxySettings{Services: []ServiceProxy{{
		Name:       "Wi-Fi",
		PACEnabled: true,
		PACURL:     "http://10.0.0.9/proxy.pac",
	}}}
	p, backend, journalPath := newFakeProxy(t, settings)
	err := p.Enable(context.Background(), "127.0.0.1:1080")
	if err == nil || !strings.Contains(err.Error(), "PAC") {
		t.Fatalf("应返回中文 PAC 错误，实际：%v", err)
	}
	if len(backend.writes) != 0 {
		t.Errorf("拒绝后不应写入，实际写入 %d 次", len(backend.writes))
	}
	journalGone(t, journalPath)
}

func TestDisableRestoresOnlyHeldFields(t *testing.T) {
	p, backend, journalPath := newFakeProxy(t, testSettings())
	ctx := context.Background()
	if err := p.Enable(ctx, "127.0.0.1:1080"); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	// The user replaces nelan's proxy on Wi-Fi mid-run.
	backend.settings.Services[0].Web = Endpoint{Enabled: true, Server: "10.7.7.7", Port: 3128}
	backend.settings.Services[0].Secure = Endpoint{Enabled: true, Server: "10.7.7.7", Port: 3128}
	if err := p.Disable(ctx); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if got := backend.settings.Services[0]; got.Web.Server != "10.7.7.7" || got.Web.Port != 3128 {
		t.Errorf("Wi-Fi 应保留用户设置，实际 %+v", got)
	}
	want := testSettings().Services[1]
	if got := backend.settings.Services[1]; got != want {
		t.Errorf("USB LAN 应恢复为 %+v，实际 %+v", want, got)
	}
	journalGone(t, journalPath)
}

func TestRecoveryAfterPartialServiceWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy.json")
	saved := testSettings()
	entry := Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}
	written := &ProxySettings{Services: []ServiceProxy{{Name: "Wi-Fi", Web: entry, Secure: entry}}}
	if err := writeJournal(path, journal{Version: journalVersion, Saved: saved, Written: written}); err != nil {
		t.Fatal(err)
	}
	current := copySettings(saved)
	current.Services[0].Web = entry
	current.Services[0].Web.Enabled = false
	otherApp := Endpoint{Enabled: true, Server: "10.1.1.5", Port: 3128}
	current.Services[0].Secure = otherApp
	backend := &fakeBackend{settings: current}
	if _, err := openProxy(path, backend); err != nil {
		t.Fatal(err)
	}
	if got := backend.settings.Services[0]; got.Web != saved.Services[0].Web || got.Secure != otherApp {
		t.Fatalf("部分写入后恢复结果错误：%+v", got)
	}
	journalGone(t, path)
}

func TestOpenProxyRecoversAbandonedSettings(t *testing.T) {
	journalPath := filepath.Join(t.TempDir(), "proxy-journal.json")
	backend := &fakeBackend{settings: testSettings()}
	p, err := openProxy(journalPath, backend)
	if err != nil {
		t.Fatalf("openProxy: %v", err)
	}
	if err := p.Enable(context.Background(), "127.0.0.1:1080"); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	// The process died holding the settings; a new start recovers.
	if _, err := openProxy(journalPath, backend); err != nil {
		t.Fatalf("恢复： %v", err)
	}
	if !sameSettings(backend.settings, testSettings()) {
		t.Errorf("应恢复原始设置，实际 %+v", backend.settings)
	}
	journalGone(t, journalPath)
}

func TestRecoveryKeepsJournalOnFailure(t *testing.T) {
	orig := testSettings()
	written := &ProxySettings{Services: []ServiceProxy{
		{Name: "Wi-Fi", Web: Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}, Secure: Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}},
		{Name: "USB LAN", Web: Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}, Secure: Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}},
	}}
	journalPath := filepath.Join(t.TempDir(), "proxy-journal.json")
	if err := writeJournal(journalPath, journal{Version: journalVersion, Address: "127.0.0.1:1080", Saved: orig, Written: written}); err != nil {
		t.Fatalf("writeJournal: %v", err)
	}
	backend := &fakeBackend{settings: copySettings(written), failWriteByName: map[string]error{"Wi-Fi": errors.New("写入失败")}}
	_, err := openProxy(journalPath, backend)
	if err == nil || !strings.Contains(err.Error(), "日志已保留") {
		t.Fatalf("恢复失败应保留日志，实际：%v", err)
	}
	if _, err := os.Stat(journalPath); err != nil {
		t.Errorf("日志应保留：%v", err)
	}
	if got := backend.settings.Services[1]; got != orig.Services[1] {
		t.Errorf("USB LAN 应已恢复为 %+v，实际 %+v", orig.Services[1], got)
	}
}

func TestEnableRetriesTransientFailures(t *testing.T) {
	p, backend, _ := newFakeProxy(t, testSettings())
	backend.failFirst = 2 // Wi-Fi fails twice, then succeeds on the retry.
	if err := p.Enable(context.Background(), "127.0.0.1:1080"); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	for _, svc := range backend.settings.Services {
		if !svc.Web.Enabled || svc.Web.Server != "127.0.0.1" || svc.Web.Port != 1080 {
			t.Errorf("服务 %q 应启用为 127.0.0.1:1080，实际 %+v", svc.Name, svc.Web)
		}
	}
}

func TestEnableRollsBackPartialFailure(t *testing.T) {
	p, backend, journalPath := newFakeProxy(t, testSettings())
	backend.failWriteByName = map[string]error{"USB LAN": errors.New("networksetup 失败")}
	err := p.Enable(context.Background(), "127.0.0.1:1080")
	if err == nil || !strings.Contains(err.Error(), "USB LAN") || !strings.Contains(err.Error(), "回滚") {
		t.Fatalf("应返回含回滚说明的中文错误，实际：%v", err)
	}
	if !sameSettings(backend.settings, testSettings()) {
		t.Errorf("失败后应完全回到原设置，实际 %+v", backend.settings)
	}
	journalGone(t, journalPath)
}

func TestEnableTwiceKeepsOriginalSaved(t *testing.T) {
	p, backend, journalPath := newFakeProxy(t, testSettings())
	ctx := context.Background()
	if err := p.Enable(ctx, "127.0.0.1:1080"); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if err := p.Enable(ctx, "127.0.0.1:10881"); err != nil {
		t.Fatalf("重复 Enable: %v", err)
	}
	j, found, err := readJournal(journalPath)
	if err != nil || !found {
		t.Fatalf("读取日志：%v", err)
	}
	if !sameSettings(j.Saved, testSettings()) {
		t.Errorf("重复 Enable 应保留最初旧设置，实际 %+v", j.Saved)
	}
	if err := p.Disable(ctx); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if !sameSettings(backend.settings, testSettings()) {
		t.Errorf("Disable 应恢复最初设置，实际 %+v", backend.settings)
	}
	journalGone(t, journalPath)
}

func TestEnableAgainPreservesNewServicesAndRecoversPartialFailure(t *testing.T) {
	for _, fail := range []bool{true, false} {
		p, backend, path := newFakeProxy(t, testSettings())
		if err := p.Enable(t.Context(), "127.0.0.1:1080"); err != nil {
			t.Fatal(err)
		}
		extra := ServiceProxy{Name: "New LAN", Web: Endpoint{Server: "stored.test", Port: 1234}}
		backend.settings.Services = append(backend.settings.Services, extra)
		if fail {
			backend.failWriteByName = map[string]error{"USB LAN": errors.New("temporarily unavailable")}
		}
		if err := p.Enable(t.Context(), "127.0.0.1:1081"); (err != nil) != fail {
			t.Fatalf("second enable = %v, fail = %v", err, fail)
		}
		backend.failWriteByName = nil
		if err := p.Disable(t.Context()); err != nil {
			t.Fatal(err)
		}
		want := testSettings()
		want.Services = append(want.Services, extra)
		if !sameSettings(backend.settings, want) {
			t.Errorf("re-enabling lost original settings (fail=%v): %+v", fail, backend.settings)
		}
		journalGone(t, path)
	}
}

func TestProxyRefusesUnownedEndpointAndInconsistentJournal(t *testing.T) {
	ep := Endpoint{Enabled: true, Server: "127.0.0.1", Port: 1080}
	p, backend, path := newFakeProxy(t, &ProxySettings{Services: []ServiceProxy{{Name: "Wi-Fi", Web: ep, Secure: ep}}})
	if err := p.Enable(t.Context(), "127.0.0.1:1080"); err == nil || len(backend.writes) != 0 {
		t.Fatal("an address match alone does not establish ownership")
	}
	invalid := journal{Version: journalVersion, Address: "127.0.0.1:9999", Saved: testSettings(), Written: copySettings(backend.settings)}
	if err := writeJournal(path, invalid); err != nil {
		t.Fatal(err)
	}
	if err := p.Disable(t.Context()); err == nil || len(backend.writes) != 0 {
		t.Fatal("inconsistent recovery data must not change system settings")
	}
	if err := p.Enable(t.Context(), "127.0.0.1:1081"); err == nil || len(backend.writes) != 0 {
		t.Fatal("inconsistent recovery data must not be replaced on enable")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected recovery journal to be kept: %v", err)
	}
}

func TestDisableWithoutJournalIsNoOp(t *testing.T) {
	p, backend, _ := newFakeProxy(t, testSettings())
	if err := p.Disable(context.Background()); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if len(backend.writes) != 0 {
		t.Errorf("无日志时不应写入，实际 %d 次", len(backend.writes))
	}
}

func TestEnableRejectsInvalidAddress(t *testing.T) {
	for _, address := range []string{"", "不是地址", "127.0.0.1:0", "127.0.0.1:70000", "192.0.2.1:8080"} {
		p, backend, journalPath := newFakeProxy(t, testSettings())
		err := p.Enable(context.Background(), address)
		if err == nil || !strings.Contains(err.Error(), "无效") {
			t.Errorf("地址 %q 应返回中文无效错误，实际：%v", address, err)
		}
		if len(backend.writes) != 0 {
			t.Errorf("地址 %q 不应写入", address)
		}
		journalGone(t, journalPath)
	}
}

func TestEnableFailsOnCorruptJournal(t *testing.T) {
	p, backend, journalPath := newFakeProxy(t, testSettings())
	content := []byte("{损坏的日志")
	if err := os.WriteFile(journalPath, content, 0o600); err != nil {
		t.Fatalf("写入损坏日志: %v", err)
	}
	err := p.Enable(context.Background(), "127.0.0.1:1080")
	if err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("损坏日志应阻止 Enable，实际：%v", err)
	}
	if len(backend.writes) != 0 {
		t.Errorf("不应写入，实际 %d 次", len(backend.writes))
	}
	data, _ := os.ReadFile(journalPath)
	if string(data) != string(content) {
		t.Error("损坏日志不应被覆盖")
	}
}

func TestProxySupported(t *testing.T) {
	switch runtime.GOOS {
	case "windows", "darwin", "linux":
		if !ProxySupported() {
			t.Fatalf("%s 应支持系统代理", runtime.GOOS)
		}
	default:
		if ProxySupported() {
			t.Fatalf("%s 不应支持系统代理", runtime.GOOS)
		}
		if _, err := OpenProxy(filepath.Join(t.TempDir(), "proxy-journal.json")); err == nil {
			t.Fatal("不支持的平台应返回错误")
		}
	}
}
