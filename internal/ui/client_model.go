package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/access"
	"nelan/internal/assist"
	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/internal/diagnosis"
	"nelan/internal/mihomo"
	"nelan/internal/policy"
	"nelan/internal/profile"
	"nelan/internal/store"
	"nelan/internal/traffic"
	"nelan/internal/ui/connections"
	"nelan/internal/ui/devices"
	"nelan/internal/ui/editor"
	"nelan/internal/ui/kit"
	"nelan/internal/ui/proxies"
	"nelan/internal/ui/rulesview"
	"nelan/internal/ui/syncview"
	"nelan/internal/ui/topology"
)

const (
	PageProxies       PageID = "proxies"
	PageConnections   PageID = "connections"
	PageRules         PageID = "rules"
	PageSubscriptions PageID = "subscriptions"
	PageDevices       PageID = "devices"
	PageDiagnostics   PageID = "diagnostics"
	PageAccess        PageID = "access"
	PageEditor        PageID = "editor"
	PageReview        PageID = "review"
	PageHistory       PageID = "history"
	PageTopology      PageID = "topology"
	PageSync          PageID = "sync"
	PageAssist        PageID = "assist"
)

type question struct {
	title, detail, action string
	run                   func()
}

type verification struct {
	id, version string
	result      diagnosis.Verification
}

// clientView owns the persistent selection, draft and filter models. Pages
// mount and unmount freely without creating another polling loop or buffer.
type clientView struct {
	*ClientOptions
	w                               *workspace
	c                               *ui.Context
	state                           *ui.Signal[*client.State]
	doc                             *ui.Signal[*profile.Document]
	mesh                            *ui.Signal[device.Snapshot]
	deviceReveal                    *ui.Signal[string]
	deviceNotification              *ui.Signal[*devices.NotificationRequest]
	access                          *ui.Signal[access.Status]
	enabled                         *ui.Signal[bool]
	working                         *ui.Signal[string]
	startupChecked                  bool
	applied                         *ui.Signal[bool]
	clearApplied                    func()
	width                           *ui.Signal[float32]
	theme                           *ui.Signal[string]
	question                        *ui.Signal[*question]
	search                          *ui.Signal[bool]
	query                           *ui.Signal[string]
	chosen, diagram                 *ui.Signal[string]
	editor                          *editor.Model
	list                            *connections.Model
	review                          *ui.Signal[*client.Review]
	returnPage, editBack, graphBack PageID
	revisions                       []profile.Revision
	reviewDraft                     *profile.Document
	disableAfter                    string
	appMode                         bool
	history                         map[string]*client.Index
	favorites                       *ui.Signal[[]policy.Favorite]
	policy                          *ui.Signal[*policy.Policy]
	choices                         *ui.Signal[map[string]string]
	rules                           rulesview.Options
	incoming                        *syncview.Incoming
	syncModule                      string
	assist                          assist.Controller
	verification                    *ui.Signal[verification]
	field                           *ui.Signal[int]
	proxies                         *proxies.Model
	prefs                           chan store.Appearance
	viewport                        ui.Reader[ui.Size]
}

func newClientView(w *workspace) *clientView {
	o := w.options.Client
	c := ui.Current()
	s := o.Manager.State()
	initial := w.service.Appearance()
	enabled := w.service.AccessEnabled()
	var mesh device.Snapshot
	if o.Mesh != nil {
		mesh = o.Mesh.Snapshot()
	}
	var status access.Status
	if bridge := o.Manager.Access(); bridge != nil {
		status = bridge.Status()
	}
	v := &clientView{
		ClientOptions: o, w: w, c: c, state: ui.NewSignal(s), doc: ui.NewSignal(s.Document),
		mesh: ui.NewSignalFunc(mesh, nil), enabled: ui.NewSignal(enabled), access: ui.NewSignal(status),
		deviceReveal:       ui.NewSignal(""),
		deviceNotification: ui.NewSignal[*devices.NotificationRequest](nil),
		working:            ui.NewSignal("正在检查启动状态"), width: ui.NewSignal(float32(cmp.Or(initial.Sidebar, 248))), theme: ui.NewSignal(initial.Theme),
		applied: ui.NewSignal(false), question: ui.NewSignal[*question](nil), search: ui.NewSignal(false), query: ui.NewSignal(""),
		chosen: ui.NewSignal(""), diagram: ui.NewSignal(topology.ViewSimple), review: ui.NewSignal[*client.Review](nil),
		history: make(map[string]*client.Index), favorites: ui.NewSignalFunc[[]policy.Favorite](nil, nil),
		policy: ui.NewSignal[*policy.Policy](nil), choices: ui.NewSignalFunc[map[string]string](nil, maps.Equal),
		verification: ui.NewSignal(verification{}), field: ui.NewSignal(0), prefs: make(chan store.Appearance, 1),
	}
	v.editor = editor.New(editor.Options{
		Current:     func() string { return string(v.raw()) },
		CoreVersion: func() string { return v.state.Get().Process.Version },
		Preview:     func(raw string) { v.preview("手动编辑", []byte(raw)) },
		Export:      func(raw string) { v.export("config.yaml", []byte(raw)) },
		Expand:      v.expandEditor, Related: v.relatedCount, Reverse: v.reverse,
	})
	v.list = connections.New(connections.Options{
		Records: v.records, Selected: v.chosen, Topology: v.topologyFor, Diagnose: v.diagnose, Locate: v.locateRecord,
		AppProblem: v.appProblem,
		Disconnect: func(r traffic.Record) {
			v.do("正在断开连接", func(ctx context.Context) error { return v.Manager.Disconnect(ctx, r) }, nil)
		},
		Export: func(records []traffic.Record) {
			b, err := traffic.Export(records)
			if err != nil {
				kit.ToastError(c, "无法导出连接记录")
				return
			}
			v.export("connections.json", b)
		},
		Clear: func() {
			v.ask("清除连接历史", "从本机移除已结束的连接、失败记录和切换记录。活跃连接不受影响，已授权的诊断共享也将撤销。", "清除", func() {
				v.assist.Revoke()
				v.verification.Set(verification{})
				v.do("清除历史", func(context.Context) error { v.Manager.ClearHistory(); return nil }, func() {
					v.history = make(map[string]*client.Index)
				})
			})
		},
	})
	v.proxies = proxies.New(proxies.Options{
		Document: v.doc.Get, Records: v.records, Busy: v.busy,
		Live:    func() map[string]mihomo.Proxy { return v.state.Get().Proxies },
		Running: func() bool { return v.state.Get().Running && !v.state.Get().Terminal && !v.networkPending() },
		UndoRevision: func(group, from, to string) uint64 {
			change := v.state.Get().Change
			if change.Title == group && change.Before == from && change.After == to && strings.HasPrefix(change.Path, "proxy-groups[") {
				return change.Revision
			}
			return 0
		},
		Select: v.chooseProxy, Delay: v.Manager.Delay, Preview: v.preview, Import: v.pick,
		Locate:      func(loc profile.Location) { v.locate(loc, true) },
		Connections: func(name string) { v.connections(traffic.Filter{Route: name}, "") },
	})
	ui.OnCleanup(v.assist.Revoke)
	ui.OnCleanup(func() {
		if v.clearApplied != nil {
			v.clearApplied()
		}
	})
	ui.OnCleanup(func() { close(v.prefs) })
	go func() {
		for pref := range v.prefs {
			if err := w.service.SetAppearance(pref); err != nil {
				v.post(func() { kit.ToastWarning(c, "无法保存外观偏好") })
			}
		}
	}()
	if ctrl := w.options.Controller; ctrl != nil {
		// A queued action belongs to this visit, including when a previous
		// operation is still busy and the page cannot consume it yet.
		ui.Watch(func() bool {
			return v.deviceNotification.Get() != nil && w.activePage.Get() != PageDevices
		}, func(left, _ bool) {
			if left {
				v.deviceNotification.Set(nil)
			}
		})
		ctrl.mu.Lock()
		ctrl.onClientCommand = func(cmd clientCommand) {
			c.Post(func() {
				if w.ctx.Err() != nil {
					return
				}
				switch cmd.kind {
				case commandDevices:
					v.search.Set(false)
					v.navigate(PageDevices)
					if cmd.notification != nil && v.Mesh != nil {
						v.deviceReveal.Set("")
						v.deviceNotification.Set(cmd.notification)
					}
				case commandProxy:
					if v.state.Peek().NetworkRecovery != 0 {
						v.navigate(PageHome)
						return
					}
					if v.state.Peek().Terminal {
						v.navigate(PageDevices)
						return
					}
					if v.state.Peek().Running {
						v.toggle(client.System)
						return
					}
					if v.state.Peek().Document != nil {
						kit.ToastInfo(c, "请先在首页启动内核")
						return
					}
					if v.enabled.Peek() {
						w.toggleSystemProxy()
					} else {
						kit.ToastInfo(c, client.ErrNoConfig.Error())
					}
				}
			})
		}
		ctrl.mu.Unlock()
	}
	if s.Document != nil || s.DiskChanged {
		w.startupMode = store.ModeForget
	}
	v.rebuildPolicy(s.Document)
	v.loadFavorites()
	go v.observe(w.ctx)
	return v
}

func (v *clientView) raw() []byte               { return client.Raw(v.doc.Get()) }
func (v *clientView) records() []traffic.Record { return v.state.Get().Traffic.Records }
func (v *clientView) busy() bool {
	return v.working.Get() != "" || v.w.proxyBusy.Get() || v.w.tunBusy.Get()
}
func (v *clientView) ask(title, details, action string, run func()) {
	v.question.Set(&question{title, details, action, run})
}
func (v *clientView) post(fn func()) {
	v.c.Post(func() {
		if v.w.ctx.Err() == nil {
			fn()
		}
	})
}

func (v *clientView) observe(ctx context.Context) {
	var changes <-chan struct{}
	if v.Mesh != nil {
		ch, stop := v.Mesh.Subscribe()
		changes = ch
		defer stop()
	}
	start, cancel := context.WithTimeout(ctx, 60*time.Second)
	err := v.Manager.Start(start, true)
	cancel()
	v.post(func() {
		v.update()
		v.working.Set("")
		v.startupChecked = true
		v.w.restoreNetworkMode(v.w.state.Peek())
		if err != nil {
			kit.ToastError(v.c, err.Error())
		}
	})
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	rev := v.w.service.AccessRevision()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			poll, cancel := context.WithTimeout(ctx, 4*time.Second)
			_ = v.Manager.Poll(poll)
			cancel()
			if next := v.w.service.AccessRevision(); rev != next {
				rev = next
				if v.Mesh != nil {
					v.Mesh.InvalidateAccess()
				}
			}
		case <-changes:
			if b := v.Manager.Access(); b != nil {
				b.Refresh()
			}
		}
		v.post(v.update)
	}
}

// Only the UI thread publishes snapshots to MyGo. Fetch the newest pointer at
// delivery time so a delayed poll can never overwrite a completed operation.
func (v *clientView) update() {
	next := v.Manager.State()
	old := v.state.Peek()
	if old != next {
		if old.Document != next.Document {
			v.applied.Set(false)
			if old.Document != nil {
				v.history[old.Document.Version] = old.Index
				if len(v.history) > 16 {
					for key := range v.history {
						if key != old.Document.Version {
							delete(v.history, key)
							break
						}
					}
				}
			}
			v.doc.Set(next.Document)
			v.rebuildPolicy(next.Document)
		}
		v.state.Set(next)
		v.w.proxyOn.Set(next.Proxy)
		choices := make(map[string]string)
		for name, p := range next.Proxies {
			if p.Now != "" {
				choices[name] = p.Now
			}
		}
		v.choices.Set(choices)
	}
	if v.Mesh != nil {
		v.mesh.Set(v.Mesh.Snapshot())
	}
	v.enabled.Set(v.w.service.AccessEnabled())
	if b := v.Manager.Access(); b != nil {
		v.access.Set(b.Status())
	}
}

func (v *clientView) rebuildPolicy(d *profile.Document) {
	if v.policy.Peek() != nil {
		v.policy.Set(nil)
	}
	if d == nil {
		return
	}
	go func() {
		p, _ := policy.Parse(d.Raw)
		v.post(func() {
			if v.doc.Peek() == d {
				v.policy.Set(p)
			}
		})
	}()
}
func (v *clientView) loadFavorites() {
	go func() {
		f, err := policy.LoadFavorites(v.Dir)
		if err == nil {
			v.post(func() { v.favorites.Set(f) })
		}
	}()
}

// Serialize user-initiated mutations but leave the page responsive. Callers
// capture draft text and revisions before scheduling work on the worker.
func (v *clientView) do(label string, work func(context.Context) error, done func()) {
	if v.w.ctx.Err() != nil {
		return
	}
	if ui.Untrack(v.busy) {
		kit.ToastInfo(v.c, "上一项操作还在进行")
		return
	}
	v.working.Set(label)
	go func() {
		ctx, cancel := context.WithTimeout(v.w.ctx, 2*time.Minute)
		defer cancel()
		err := work(ctx)
		v.post(func() {
			v.update()
			v.working.Set("")
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				if errors.Is(err, profile.ErrStale) {
					kit.ToastWarning(v.c, "版本已变化，请重新查看磁盘文件与当前草稿")
					return
				}
				kit.ToastError(v.c, err.Error())
				return
			}
			if done != nil {
				done()
			}
		})
	}()
}

func (v *clientView) draft() []byte {
	if !ui.Untrack(v.editor.Dirty) {
		return nil
	}
	return []byte(v.editor.Text())
}

func (v *clientView) toggle(mode client.Mode) {
	s := v.state.Peek()
	if s.NetworkRecovery != 0 {
		v.navigate(PageHome)
		return
	}
	enabled := !s.Proxy
	if mode == client.Tunnel {
		enabled = !s.Tun
	}
	base := client.Version(s.Document)
	v.changeMode("正在切换"+string(mode), func(ctx context.Context, draft []byte) ([]byte, error) {
		return v.Manager.Switch(ctx, mode, enabled, base, draft)
	})
}

func (v *clientView) undo() {
	r := v.state.Peek().Change.Revision
	v.changeMode("正在撤销", func(ctx context.Context, draft []byte) ([]byte, error) {
		return v.Manager.Undo(ctx, r, draft)
	})
}

const switchToastID = "client-switch"

func (v *clientView) switchToast(kind, title string) {
	// There is only one undoable choice. A later choice supersedes its
	// predecessor without displacing unrelated errors or notifications.
	v.c.AddToast(ui.Toast{ID: switchToastID, Type: kind, Title: title})
}

func (v *clientView) changeMode(label string, work func(context.Context, []byte) ([]byte, error)) {
	initial := v.editor.Text()
	draft := v.draft()
	var next []byte
	var before = v.state.Peek().Change
	v.do(label, func(ctx context.Context) error {
		var err error
		next, err = work(ctx, draft)
		return err
	}, func() {
		current := v.state.Peek()
		changed := current.Change
		// Do not discard typing that arrived while the OS handled the switch.
		same := v.editor.Text() == initial
		v.editor.Sync()
		if same && next != nil {
			v.editor.SetText(string(next))
		}
		if !same && ui.Untrack(v.editor.Dirty) {
			kit.ToastWarning(v.c, "切换期间又有编辑，已保留草稿，请核对差异")
		}
		if changed.Revision == 0 {
			v.locatePath(before.Path, false)
			v.switchToast("info", "已撤销上一次切换")
			return
		}
		v.locatePath(changed.Path, false)
		v.switchToast("success", changed.Before+" → "+changed.After)
	})
}

func (v *clientView) appearance() {
	pref := store.Appearance{Theme: v.theme.Peek(), Sidebar: int(v.width.Peek()), Collapsed: v.w.sidebarCollapsed.Peek()}
	select {
	case <-v.prefs:
	default:
	}
	v.prefs <- pref
}

func (v *clientView) chooseProxy(choice proxies.Choice) {
	label := "正在切换代理"
	if choice.UndoRevision != 0 {
		label = "正在撤销"
	}
	v.do(label, func(ctx context.Context) error {
		var err error
		if choice.UndoRevision != 0 {
			_, err = v.Manager.Undo(ctx, choice.UndoRevision, nil)
		} else {
			err = v.Manager.SelectFrom(ctx, client.SelectionRequest{
				Version: choice.Version, Group: choice.Group, Previous: choice.From,
				Next: choice.To, Members: choice.Members, Reason: choice.Reason,
			})
		}
		if err != nil {
			v.post(choice.Rejected)
		}
		return err
	}, func() {
		if choice.UndoRevision != 0 {
			v.switchToast("info", "已撤销上一次切换")
			return
		}
		change := v.state.Peek().Change
		if change.Title == choice.Group && change.After == choice.To {
			v.locatePath(change.Path, false)
			v.switchToast("success", choice.Group+" · "+change.Before+" → "+choice.To)
		}
	})
}

func (v *clientView) version() string {
	value := client.Version(v.doc.Get())
	if value == "" {
		return "无配置"
	}
	return value[:min(8, len(value))]
}
func (v *clientView) scope() string {
	s := v.state.Get()
	switch {
	case s.TerminalRecovery != 0:
		return "系统代理待恢复 · 发往本机代理入口的请求已阻断"
	case s.NetworkRecovery != 0:
		return "尚未确认系统代理或 TUN 的接管状态"
	case s.Terminal:
		if v.mesh.Get().Blocked {
			return "远程出口暂停 · 已接管的流量保持阻断"
		}
		return "设备出口 · 仅遵循系统代理的应用"
	case s.Tun:
		return "TUN 已启用 · 以系统路由为准"
	case s.Proxy:
		if s.ProxyTarget == "" {
			return "安全接入 · 系统代理"
		}
		return "系统代理 · 仅遵循代理设置的应用"
	case s.Running:
		if s.Document.MixedPort > 0 {
			return fmt.Sprintf("未接管系统 · 混合端口 %d", s.Document.MixedPort)
		}
		return "内核运行中 · 未接管系统"
	case s.Document != nil:
		return "内核已停止"
	default:
		return "未导入配置"
	}
}
