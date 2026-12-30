// Package devices is the native devices workspace. Page mounts directly into
// the application's bounded content area and does not own the service.
package devices

import (
	"context"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

// Controller is implemented by *device.Service.
type Controller interface {
	Snapshot() device.Snapshot
	Subscribe() (<-chan struct{}, func())
	LoginURL() string
	SetEnabled(bool) error
	SetSharing(bool) error
	SetPermissions(string, device.Permissions) error
	Check(context.Context) error
	CheckExit(context.Context, device.ExitSelection) error
	Probe(context.Context, string) (device.Exit, error)
	UseRemote(context.Context, string, device.Takeover) error
	ConfirmDirectFor(context.Context, device.ExitSelection, device.Takeover) error
	DownloadConfig(context.Context, string) ([]byte, error)
	Diagnostics(context.Context, string) ([]byte, error)
}

var _ Controller = (*device.Service)(nil)

type Options struct {
	Service Controller
	// Reveal carries a one-shot peer ID from global search. A mounted page
	// consumes the request and clears it, including on its initial mount.
	Reveal *ui.Signal[string]
	// Notification is consumed once, on mount or while the page is open.
	Notification *ui.Signal[*NotificationRequest]
	// Takeover runs off the UI thread. It must return an error if system
	// capture could not be applied or released.
	Takeover device.Takeover
	// A failed local installation can leave a deny-only listener even though
	// the mesh kept its previous mode. Read only on the UI thread.
	TerminalRecovery func() bool
	// Local proxy or route cleanup. Unlike a failed remote takeover, this
	// does not imply that any traffic is blocked.
	NetworkRecovery func() bool
	// Called on the UI thread only after an authorized, user-initiated read.
	// OnConfig should open a review, never silently apply the YAML.
	OnConfig      func(device.Node, []byte)
	OnDiagnostics func(device.Node, []byte)
}

const (
	host     = "host"
	terminal = "terminal"
)

type page struct {
	Options
	c      *ui.Context
	ctx    context.Context
	state  *ui.Signal[device.Snapshot]
	tab    *ui.Signal[string]
	busy   *ui.Signal[bool]
	ask    *ui.Signal[*confirmation]
	query  *ui.Signal[string]
	id     *ui.Signal[string]
	jump   *ui.Signal[string]
	probe  *ui.Signal[device.Exit]
	rows   *ui.Memo[[]device.Peer]
	chosen *ui.Memo[device.Peer]
	size   ui.Reader[ui.Size]
	pane   ui.Element
}

var (
	fill     = s.Of(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	row      = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.NoShrink(true))
	oneLine  = s.Of(s.SingleLine(true), s.MinWidth(0), s.Ellipsis("…"))
	hairline = s.Of(s.Width(s.Fill), s.Height(1), s.Background(kit.Tokens.Border), s.NoShrink(true))
)

// Page shows only real settings and authenticated peers. Switching tabs does
// not enable sharing, choose an exit, or change system settings.
func Page(opts Options) {
	root := ui.Column().Key("devices").Style(fill, s.Width(s.Fill), s.Background(kit.Tokens.CardBg))
	if opts.Service == nil {
		root.Children(func() {
			ui.Text("设备").Style(kit.TextHeading, s.Padding(20))
			kit.EmptyState(iconDevices, "设备服务不可用", "请检查设备配置和凭据存储。", nil)
		})
		return
	}
	initial := opts.Service.Snapshot()
	tab := host
	if initial.Mode != device.Independent {
		tab = terminal
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &page{
		Options: opts, c: ui.Current(), ctx: ctx, size: root.Size(),
		state: ui.NewSignalFunc(initial, func(a, b device.Snapshot) bool { return reflect.DeepEqual(a, b) }),
		tab:   ui.NewSignal(tab), busy: ui.NewSignal(false), ask: ui.NewSignal[*confirmation](nil),
		query: ui.NewSignal(""), id: ui.NewSignal(initial.Exit.ID), probe: ui.NewSignal(device.Exit{}),
	}
	p.rows = ui.NewMemoFunc(func() []device.Peer {
		st := p.state.Get()
		all := st.Peers
		// The exit can disappear from the network map while capture is
		// paused. Keep its identity in the terminal picker, never among
		// devices eligible for grants on the host tab.
		if st.Mode == device.Remote && st.Blocked && st.Exit.ID != "" && p.tab.Get() == terminal {
			if _, ok := st.Peer(st.Exit.ID); !ok {
				n := st.Exit.Node
				n.Online = false
				all = append(slices.Clone(all), device.Peer{Node: n})
			}
		}
		q := strings.ToLower(strings.TrimSpace(p.query.Get()))
		if q == "" || !p.wide() {
			return all
		}
		var rows []device.Peer
		for _, peer := range all {
			if strings.Contains(strings.ToLower(peer.Name+" "+peer.IP.String()+" "+peer.OS+" "+peer.ID), q) {
				rows = append(rows, peer)
			}
		}
		return rows
	}, slices.Equal)
	p.chosen = ui.NewMemo(func() device.Peer {
		id, peers := p.id.Get(), p.rows.Get()
		for _, peer := range peers {
			if peer.ID == id {
				return peer
			}
		}
		if len(peers) > 0 {
			return peers[0]
		}
		return device.Peer{}
	})
	if opts.Reveal != nil || opts.Notification != nil {
		p.jump = ui.NewSignal("")
	}
	if opts.Reveal != nil {
		ui.Watch(opts.Reveal.Get, func(id, _ string) {
			if id == "" {
				return
			}
			opts.Reveal.Set("")
			p.sync()
			if _, ok := p.state.Peek().Peer(id); !ok {
				kit.ToastInfo(p.c, "设备已不在当前组网中，未切换选择")
				return
			}
			p.reveal(id)
		})
	}
	if opts.Notification != nil {
		p.watchNotifications()
	}
	events, unsubscribe := p.Service.Subscribe()
	ui.OnCleanup(func() {
		cancel()
		unsubscribe()
	})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-events:
				if !ok {
					return
				}
				// At most one queued UI update even when the host creates
				// hundreds of short-lived streams in a single frame.
				posted := make(chan struct{})
				p.c.Post(func() {
					p.sync()
					close(posted)
				})
				select {
				case <-ctx.Done():
					return
				case <-posted:
				}
			}
		}
	}()
	root.Children(func() {
		p.header()
		ui.Show(func() bool {
			st := p.state.Get()
			return !st.Self.Online && st.Mode == device.Independent
		}, p.welcome, func() {
			ui.Show(p.wide, p.desktop, p.compact)
		})
		p.dialog()
	})
}

func (p *page) wide() bool {
	size := p.size.Get()
	return size.Width >= 680 && size.Height >= 530
}

func (p *page) reveal(id string) {
	p.query.Set("")
	p.id.Set(id)
	p.jump.Set(id)
	p.pane.ScrollTo(0, 0)
}

func (p *page) recovering() bool {
	return p.TerminalRecovery != nil && p.TerminalRecovery()
}

func (p *page) sync() {
	if p.ctx.Err() == nil {
		next := p.Service.Snapshot()
		if q := p.ask.Peek(); q != nil && q.exit.PeerID != "" && q.exit != next.Selection() {
			p.ask.Set(nil)
			kit.ToastInfo(p.c, device.ErrExitChanged.Error())
		}
		if info := p.probe.Peek(); info.ID != "" {
			peer, ok := next.Peer(info.ID)
			if !ok || !peer.Online || !next.Self.Online || next.Self.ID != p.state.Peek().Self.ID || next.Exit.ID == info.ID {
				p.probe.Set(device.Exit{})
			}
		}
		p.state.Set(next)
	}
}

func (p *page) run(work func(context.Context) error, success func()) {
	if p.ctx.Err() != nil || p.busy.Peek() {
		return
	}
	p.busy.Set(true)
	go func() {
		err := work(p.ctx)
		p.c.Post(func() {
			if p.ctx.Err() != nil {
				return
			}
			p.busy.Set(false)
			p.sync()
			if err != nil {
				kit.ToastError(p.c, err.Error())
			} else if success != nil {
				success()
			}
		})
	}()
}

func (p *page) header() {
	ui.Row().Style(row, s.Justify(s.SpaceBetween), s.Padding(14, 20), s.Wrap(true)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(12), s.NoShrink(true)).Children(func() {
			ui.Text("设备").Style(kit.TextHeading)
			kit.StatusBadgeLoading(func() string {
				st := p.state.Get()
				switch {
				case !st.Enabled:
					return "未组网"
				case st.LoginRequired:
					return "等待登录"
				case st.ApprovalRequired:
					return "等待批准"
				case !st.Self.Online:
					return "尚未连接"
				default:
					return "已组网"
				}
			}, func() kit.StatusTone {
				if p.state.Get().Self.Online {
					return kit.ToneSuccess
				}
				return kit.ToneNeutral
			}, p.busy.Get)
			kit.ControlledSwitch(func() bool { return p.state.Get().Enabled }, p.busy.Get,
				p.toggleNetwork, "", "devices-network", kit.WithAriaLabel("Tailscale 组网"))
		})
		kit.Tabs(p.tab, func() []kit.TabItem {
			return []kit.TabItem{{ID: host, Label: "共享本机出口"}, {ID: terminal, Label: "使用远程出口"}}
		}, kit.WithTabSize(kit.SizeSM), kit.WithAriaLabel("设备设置"))
	})
	ui.Box().Style(hairline)
}

func (p *page) welcome() {
	ui.Column().Style(fill, s.Overflow(s.Scroll), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinHeight(func() float32 {
			return max(0, p.size.Get().Height-120)
		}), s.Justify(s.Center)).Children(func() {
			ui.DynamicOn(func() string {
				st := p.state.Get()
				switch {
				case !st.Enabled:
					return p.tab.Get()
				case st.LoginRequired:
					return "login"
				case st.ApprovalRequired:
					return "approval"
				default:
					return "pending"
				}
			}, func(kind string) {
				title, note := "连接你的设备", "使用独立的 Tailscale 身份组网。只有你单独授权的设备，才能使用本机出口。"
				label, action := "开启 Tailscale 组网", p.toggleNetwork
				switch kind {
				case terminal:
					note = "组网后选择已授权的远程主机。本机无需保存主机的 YAML 或节点凭据。"
				case "login":
					title, note = "登录 Tailscale", "在浏览器中批准此设备加入组网。此操作不会切换系统代理或授予出口权限。"
					label, action = "打开登录页", p.login
				case "approval":
					title, note = "等待设备批准", "请联系组网管理员批准本机，批准后会自动刷新。"
					label, action = "刷新状态", p.check
				case "pending":
					title, note = "正在连接组网", "将使用独立的 Tailscale 节点，请检查本机网络。"
					label, action = "刷新状态", p.check
				}
				kit.EmptyState(iconDevices, title, note, func() {
					kit.Button(label, kit.WithVariant(kit.ButtonPrimary), kit.WithDisabled(p.busy), kit.WithOnClick(action))
				})
			})
		})
	})
}

func (p *page) login() {
	if link := p.Service.LoginURL(); link != "" {
		p.c.OpenURL(link)
	} else {
		kit.ToastInfo(p.c, "登录链接正在准备，请稍后再试")
	}
}

func (p *page) check() {
	check := p.Service.Check
	if selected := p.state.Peek().Selection(); selected.PeerID != "" {
		check = func(ctx context.Context) error { return p.Service.CheckExit(ctx, selected) }
	}
	p.run(check, func() { kit.ToastSuccess(p.c, "已更新设备状态") })
}

func (p *page) desktop() {
	ui.Column().Style(fill, s.Width(s.Fill)).Children(func() {
		p.overview()
		ui.Row().Style(fill, s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
			ui.Column().Style(s.Width(s.Percent(30)), s.MinWidth(224), s.MaxWidth(320),
				s.MinHeight(0), s.NoShrink(true), s.Padding(16, 14), s.Gap(10)).Children(p.list)
			ui.Box().Style(s.Width(1), s.Background(kit.Tokens.Border), s.NoShrink(true))
			ui.Column().Ref(&p.pane).Style(fill, s.Padding(16, 20), s.Overflow(s.Scroll)).Children(p.details)
		})
	})
}

func (p *page) compact() {
	ui.Column().Ref(&p.pane).Style(fill, s.Width(s.Fill), s.Overflow(s.Scroll)).Children(func() {
		p.overview()
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(14, 16), s.Gap(12)).Children(func() {
			p.picker()
			p.details()
		})
	})
}
