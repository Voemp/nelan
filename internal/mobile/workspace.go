package mobile

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/mobile/inspector"
	"nelan/internal/mobile/peers"
	"nelan/internal/profile"
	"nelan/internal/store"
	"nelan/internal/subscription"
	"nelan/internal/traffic"
	"nelan/internal/ui/editor"
	"nelan/internal/ui/kit"
)

type peerController interface {
	Remote() bool
	Background()
	Foreground()
	Selection() device.ExitSelection
	Subscribe() (<-chan struct{}, func())
	PageWithRecovery(func(string, []byte), *ui.Signal[*peers.RecoveryRequest])
	Close() error
}

// The application can outlive its current screen. Suspension only stops
// sampling and peer forwarding. The native service owns the system tunnel.
type phoneApp struct {
	m          *session
	dir        string
	files      documents
	appearance string
	setBars    func(mygo.BarStyle)
	mesh       peerController
	lifecycle  sync.Mutex
	generation uint64
	suspended  bool
	resume     chan struct{}
	alerts     outageInbox
}

func newApp(m *session, dir string, files documents) *phoneApp {
	prefs, _ := store.Load(filepath.Join(dir, "appearance.json"))
	theme := prefs.Appearance.Theme
	if theme != "dark" && theme != "light" {
		theme = "system"
	}
	return &phoneApp{m: m, dir: dir, files: files, appearance: theme, resume: make(chan struct{}, 1),
		alerts: outageInbox{wake: make(chan struct{}, 1)}}
}

func (a *phoneApp) background() {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	a.generation++
	a.suspended = true
	if a.mesh != nil {
		a.mesh.Background()
	}
}
func (a *phoneApp) foreground() {
	a.lifecycle.Lock()
	a.generation++
	a.suspended = false
	a.lifecycle.Unlock()
	select {
	case a.resume <- struct{}{}:
	default:
	}
}

// Never wait for an outstanding authorization on the sampling path, and
// never treat a skipped poll or a reply from before suspension as a current
// observation. Lifecycle hooks do not take the native command lock.
func (a *phoneApp) observe(ctx context.Context) bool {
	if !a.m.mu.TryLock() {
		return false
	}
	defer a.m.mu.Unlock()
	a.lifecycle.Lock()
	generation, suspended := a.generation, a.suspended
	a.lifecycle.Unlock()
	if suspended || ctx.Err() != nil {
		return false
	}
	err := a.m.refreshLocked(ctx)
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	if a.generation != generation || a.suspended {
		return false
	}
	if a.mesh != nil {
		if err != nil || a.mesh.Remote() && a.m.localBusy() {
			a.mesh.Background()
		} else {
			a.mesh.Foreground()
		}
	}
	return true
}

type message struct {
	Text    string
	Warning bool
}
type reviewPlan struct {
	item            *candidate
	draft, recovery string
}

type phoneView struct {
	*phoneApp
	c            *ui.Context
	ctx          context.Context
	router       *ui.Router
	st           *ui.Signal[*state]
	doc          *ui.Signal[*profile.Document]
	busy         *ui.Signal[string]
	cancel       context.CancelFunc
	feedback     *ui.Signal[message]
	clearMessage func()
	notice       *ui.Signal[device.Notification]
	recovery     *ui.Signal[*peers.RecoveryRequest]
	remote       *ui.Signal[bool]
	edit         *editor.Model
	ins          *inspector.Model
	plan         *ui.Signal[*reviewPlan]
	fileError    *ui.Signal[*fileProblem]
	exportText   string
	proxies      proxyPage
	theme        *ui.Signal[string]
}

type fileProblem struct {
	raw    []byte
	detail string
}

func (a *phoneApp) mount() *phoneView {
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	c := ui.Current()
	c.SetThemes(kit.LightTheme(), kit.DarkTheme())
	current := a.m.snapshot()
	v := &phoneView{phoneApp: a, c: c, ctx: ctx, router: ui.NewRouter("/home"),
		st: ui.NewSignal(current), doc: ui.NewSignal(current.Document),
		busy: ui.NewSignal(""), feedback: ui.NewSignal(message{}),
		notice: ui.NewSignal(device.Notification{}), remote: ui.NewSignal(a.mesh != nil && a.mesh.Remote()),
		recovery: ui.NewSignal[*peers.RecoveryRequest](nil),
		plan:     ui.NewSignal[*reviewPlan](nil), fileError: ui.NewSignal[*fileProblem](nil),
		proxies: newProxyPage(), theme: ui.NewSignal(a.appearance)}
	v.applyTheme(a.appearance)
	v.router.MaxKeepAlive = -1
	v.router.Transition = ui.PageNone
	v.router.BeforeNavigate = v.beforeNavigation
	v.edit = editor.New(editor.Options{Phone: true,
		Current:     func() string { return string(v.current()) },
		CoreVersion: func() string { return v.st.Get().Live.Version },
		Preview:     func(raw string) { v.propose("手动编辑", []byte(raw)) },
		Export:      v.export})
	v.ins = inspector.New(inspector.Options{Dir: a.dir, Current: v.doc.Get, Records: func() []traffic.Record { return v.st.Get().Records },
		Choices: func() map[string]string { return v.st.Get().Choices }, Hits: func() map[int]uint64 { return v.st.Get().Hits },
		Scope: v.scopeText, Preview: v.propose, Locate: v.locate, Navigate: v.push})
	ui.OnCleanup(func() {
		if v.clearMessage != nil {
			v.clearMessage()
		}
	})
	v.layout()
	if a.mesh != nil {
		go v.watchOutages()
	}
	go v.sample()
	return v
}

func (v *phoneView) current() []byte {
	if d := v.doc.Get(); d != nil {
		return d.Raw
	}
	return nil
}
func (v *phoneView) scopeText() string {
	if v.remote.Get() {
		return "设备出口仅服务使用本机 SOCKS5 的应用"
	}
	return v.st.Get().scopeText()
}

func (v *phoneView) sample() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
		observed := v.observe(ctx)
		cancel()
		if v.ctx.Err() != nil {
			return
		}
		if observed {
			v.c.Post(v.sync)
		}
		select {
		case <-v.ctx.Done():
			return
		case <-ticker.C:
		case <-v.resume:
		}
	}
}

// Always load the latest snapshot on delivery. A sampling callback queued
// before a permission sheet returns must never roll back a newer UI version.
func (v *phoneView) sync() {
	if v.ctx.Err() != nil {
		return
	}
	s := v.m.snapshot()
	v.st.Set(s)
	v.doc.Set(s.Document)
	v.edit.Sync()
	v.remote.Set(v.mesh != nil && v.mesh.Remote())
}

func (v *phoneView) working() bool { return v.busy.Get() != "" }
func (v *phoneView) say(text string, warning bool) {
	if v.clearMessage != nil {
		v.clearMessage()
		v.clearMessage = nil
	}
	v.feedback.Set(message{text, warning})
	if !warning && text != "" {
		v.clearMessage = v.c.After(4*time.Second, func() {
			if v.ctx.Err() == nil {
				v.feedback.Set(message{})
			}
		})
	}
}

// Run a single cancellable user command. Native review, file pickers and
// permission prompts never execute inside a reactive binding or a paint.
func (v *phoneView) run(label string, work func(context.Context) error, done func()) {
	if v.busy.Peek() != "" || v.ctx.Err() != nil {
		return
	}
	v.say("", false)
	v.busy.Set(label)
	ctx, cancel := context.WithTimeout(v.ctx, 3*time.Minute)
	v.cancel = cancel
	go func() {
		defer cancel()
		err := work(ctx)
		if v.ctx.Err() != nil {
			return
		}
		v.c.Post(func() {
			if v.ctx.Err() != nil {
				return
			}
			v.cancel = nil
			v.busy.Set("")
			v.sync()
			if err != nil {
				switch {
				case errors.Is(err, context.Canceled):
					v.say("已取消", false)
				case errors.Is(err, context.DeadlineExceeded):
					v.say("操作超时，请核对当前状态", true)
				default:
					v.say(err.Error(), true)
				}
				return
			}
			if done != nil {
				done()
			}
		})
	}()
}

func (v *phoneView) refresh() { v.run("正在核对系统状态", v.m.refresh, nil) }
func (v *phoneView) stop(revoke bool) {
	label := "正在断开"
	if revoke {
		label = "正在撤销授权"
	}
	v.run(label, func(ctx context.Context) error { return v.m.stop(ctx, revoke) }, func() {
		v.proxies.last.Set(change{})
		v.router.Reset("/home")
		if revoke {
			v.say("已撤销本机授权", false)
		} else {
			v.say("已断开，配置仍保留在本机", false)
		}
	})
}

func (v *phoneView) library() subscription.Library {
	return subscription.Library{Dir: v.dir, Secrets: v.m.secrets}
}
func (v *phoneView) dropSource(source string) {
	if strings.HasPrefix(source, "订阅 · ") {
		lib := v.library()
		go func() { _ = lib.Complete(source, nil) }()
	}
}

func reviewing(path string) bool {
	switch path {
	case "/review", "/authorize", "/dns", "/original":
		return true
	}
	return false
}
func (v *phoneView) beforeNavigation(e ui.NavigationEvent) bool {
	if v.busy.Peek() != "" {
		return false
	}
	if reviewing(e.To) && v.plan.Peek() == nil {
		return false
	}
	if reviewing(e.From) && !reviewing(e.To) {
		if p := v.plan.Peek(); p != nil {
			v.dropSource(p.item.Source)
			v.plan.Set(nil)
		}
	}
	if e.From == "/repair" {
		v.fileError.Set(nil)
	}
	if e.From == "/export" {
		v.exportText = ""
	}
	if e.To == "/export" && v.exportText == "" || e.To == "/repair" && v.fileError.Peek() == nil {
		return false
	}
	v.say("", false)
	v.remote.Set(v.mesh != nil && v.mesh.Remote())
	return true
}

func (v *phoneView) back() {
	if ui.Untrack(v.router.CanGoBack) {
		v.router.Back()
	} else {
		v.router.Reset("/home")
	}
}

func (v *phoneView) push(page string) {
	path := "/" + strings.TrimPrefix(page, "/")
	if ui.Untrack(v.router.Path) == path {
		return
	}
	v.router.Push(path)
}
func (v *phoneView) tab(page string) {
	path := "/" + page
	if ui.Untrack(v.router.Path) == path {
		return
	}
	v.router.Reset(path)
}

func (v *phoneView) locate(line int) {
	if ui.Untrack(v.edit.Dirty) {
		v.push("editor")
		v.say("草稿尚未应用，无法按已保存的行号定位。请先核对草稿。", true)
		return
	}
	v.edit.Locate(line)
	v.push("editor")
}
