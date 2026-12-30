package peers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

type dialog struct {
	title, body, action string
	accept              func()
	valid               func() bool
}

func (p *page) alert(title, body string) { p.dialog.Set(&dialog{title: title, body: body}) }

func (p *page) modal() {
	kit.ModalFor(p.dialog, 360, func(q *dialog, panel ui.Element) {
		panel.Label(q.title).Key("peers-dialog").Children(func() {
			ui.Text(q.title).Style(kit.TextTitle, s.Width(s.Fill))
			ui.Column().Style(s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Scroll)).Children(func() {
				ui.Text(q.body).Style(body, s.NoShrink(true))
			})
			ui.Row().Style(row, s.Justify(s.End)).Children(func() {
				dismiss := "知道了"
				if q.accept != nil {
					dismiss = "取消"
				}
				action("cancel", dismiss, kit.ButtonSecondary, func() { p.dialog.Set(nil) })
				if q.accept != nil {
					action("confirm", q.action, kit.ButtonPrimary, func() {
						if p.dialog.Peek() != q {
							return
						}
						p.dialog.Set(nil)
						if q.valid != nil && !q.valid() {
							p.alert("设备状态已变化", "请重新检查授权。")
							return
						}
						q.accept()
					}).Disabled(p.disabled)
				}
			})
		})
	}, kit.WithModalStyle(s.Padding(18), s.MaxHeight(s.Fill)))
}

// Do not show arbitrary transport errors, login links or configuration data.
func problem(err error) string {
	for _, known := range []error{errChanged, errLocal, device.ErrDenied, device.ErrOffline, device.ErrIdentity,
		device.ErrBlocked, device.ErrUnavailable, device.ErrProtected, device.ErrExitChanged} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if errors.Is(err, device.ErrTakeover) {
		return "无法更改本机 SOCKS5 入口，请重新检查。"
	}
	return "请检查组网状态和本机凭据存储后重试。"
}

func name(n device.Node) string {
	clean := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, n.Name))
	if clean == "" {
		return n.ID
	}
	return clean
}

func identity(n device.Node) string {
	return name(n) + "  ·  " + n.IP.String() + "\n设备 ID  " + n.ID
}

func (p *page) toggle() {
	st := p.state.Peek()
	toggle := func() {
		p.run(func(ctx context.Context) error { return p.ctrl.setEnabled(ctx, !st.Enabled) }, nil)
	}
	if st.Enabled && st.Mode == device.Remote {
		p.dialog.Set(&dialog{title: "关闭 Tailscale 组网", body: "回环端口会继续保留，所有经此入口的请求将暂停。重新组网并验证出口后才会恢复。", action: "确认关闭", accept: toggle})
		return
	}
	toggle()
}

func (p *page) login() {
	// The service only exposes a validated HTTPS login.tailscale.com URL.
	if link := p.ctrl.service.LoginURL(); link != "" {
		p.window.OpenURLThen(link, func(err error) {
			if p.ctx.Err() == nil && err != nil {
				p.alert("未能打开登录页", "请检查默认浏览器后重试。")
			}
		})
	} else {
		p.alert("登录链接尚未就绪", "请稍后刷新组网状态。")
	}
}

func (p *page) check() {
	exit := p.state.Peek().Selection()
	if exit.PeerID == "" {
		p.run(p.ctrl.check, nil)
		return
	}
	p.run(func(ctx context.Context) error { return p.ctrl.checkExit(ctx, exit) }, nil)
}

func (p *page) direct() {
	st := p.state.Peek()
	expected := st.Selection()
	p.dialog.Set(&dialog{
		title: "切回本地网络", action: "确认切回",
		body:  "将关闭本机回环端口并断开现有连接。请在使用代理的应用中移除该地址。\n\n本机直连将不经过 " + name(st.Exit.Node) + "，主机规则不再生效，受保护的目标可能无法访问。本机无法识别全部私有目标。",
		valid: func() bool { return p.state.Peek().Selection() == expected },
		accept: func() {
			p.run(func(ctx context.Context) error { return p.ctrl.direct(ctx, expected) }, func() { p.scroll.ScrollTo(0, 0) })
		},
	})
}

func (p *page) activate(n device.Node) {
	st := p.state.Peek()
	owner := st.Self.ID
	title, action := "启用前台代理", "确认启用"
	note := "请在目标应用中指定本机随机端口。"
	if st.Mode == device.Remote {
		title, action = "切换前台代理出口", "确认切换"
		note = "将断开经 " + name(st.Exit.Node) + " 的连接，保留本机端口。"
	}
	p.dialog.Set(&dialog{title: title, body: identity(n) + "\n\n" + note + "SOCKS5 仅转发 TCP，不更改系统设置，不覆盖 UDP 或系统 DNS。本机其他应用也可能访问这个无密码端口。\n\n切到后台或出口离线时暂停转发，恢复前会重新核验。不会自动直连。断线时可能请求系统通知权限。拒绝后仍可在应用中查看。", action: action,
		valid: func() bool {
			return p.selected.Peek() == n.ID && p.state.Peek().Selection() == st.Selection() && usable(p.probe.Peek())
		},
		accept: func() {
			p.run(func(ctx context.Context) error { return p.ctrl.useRemote(ctx, owner, n.ID) }, func() {
				p.selected.Set("")
				p.scroll.ScrollTo(0, 0)
			})
		}})
}

func (p *page) inspect(n device.Node) {
	owner := p.state.Peek().Self.ID
	p.probe.Set(device.Exit{})
	var exit device.Exit
	p.run(func(ctx context.Context) error {
		var err error
		exit, err = p.ctrl.service.Probe(ctx, n.ID)
		return err
	}, func() {
		st := p.state.Peek()
		peer, ok := st.Peer(n.ID)
		if ok && peer.Online && st.Self.ID == owner && p.selected.Peek() == n.ID && exit.ID == n.ID {
			p.probe.Set(exit)
		}
	})
}

// The permissions in Snapshot.Peers are local grants to other devices.
// Only the authenticated host's reply says what this phone may request.
func rights(st device.Snapshot, probe device.Exit, id string) device.Exit {
	if st.Mode == device.Remote && st.Exit.ID == id {
		// An unreachable host leaves an identity-only placeholder. Missing
		// permissions in that placeholder do not imply the host revoked them.
		if st.Blocked && st.Exit.Latency == 0 {
			return device.Exit{}
		}
		return st.Exit
	}
	if probe.ID == id {
		return probe
	}
	return device.Exit{}
}

func (p *page) download(n device.Node, config bool) {
	owner := p.state.Peek().Self.ID
	title, label := "查看主机诊断", "获取诊断"
	description := "只读取这台主机允许共享的状态摘要，不会发起网络测试。"
	fetch := p.ctrl.service.Diagnostics
	if config {
		if p.onConfig == nil {
			return
		}
		title, label = "下载授权 YAML", "下载并审阅"
		description = "配置可能包含节点凭据和订阅地址。仅送往本机审阅页，不会自动保存、应用或上传。"
		fetch = p.ctrl.service.DownloadConfig
	}
	allowed := func(st device.Snapshot, probe device.Exit) bool {
		peer, ok := st.Peer(n.ID)
		if !st.Enabled || !ok || !peer.Online || !st.Self.Online || st.Self.ID != owner {
			return false
		}
		g := rights(st, probe, n.ID).Permissions
		return config && g.Config || !config && g.Diagnostics
	}
	valid := func() bool { return p.selected.Peek() == n.ID && allowed(p.state.Peek(), p.probe.Peek()) }
	p.dialog.Set(&dialog{title: title, body: identity(n) + "\n\n" + description, action: label, valid: valid, accept: func() {
		var raw []byte
		probe := p.probe.Peek()
		p.run(func(ctx context.Context) error {
			if !allowed(p.ctrl.service.Snapshot(), probe) {
				return errChanged
			}
			var err error
			raw, err = fetch(ctx, n.ID)
			return err
		}, func() {
			if !valid() {
				p.alert("设备状态已变化", "请重新检查授权。")
				return
			}
			if config {
				p.onConfig("组网设备 · "+name(n)+" ("+n.ID+")", raw)
			} else {
				p.dialog.Set(&dialog{title: "主机诊断摘要", body: name(n) + "\n\n" + diagnostics(raw), valid: valid})
			}
		})
	}})
}

// Display only the health fields exported by the desktop host. In particular
// no raw diagnostic payload or arbitrary version string goes into the UI.
func diagnostics(raw []byte) string {
	var report struct {
		Running, Tunnel, SystemProxy, Attention *bool
		Recovery                                bool
	}
	if json.Unmarshal(raw, &report) != nil || report.Running == nil || report.Tunnel == nil || report.SystemProxy == nil || report.Attention == nil {
		return "主机返回的诊断摘要不可读。"
	}
	state := func(on bool) string {
		if on {
			return "已开启"
		}
		return "已关闭"
	}
	text := "主机内核　" + state(*report.Running)
	if report.Recovery {
		text += "\n主机网络待恢复，接管状态未确认。"
	} else {
		text += "\n主机 TUN　" + state(*report.Tunnel) + "\n系统代理　" + state(*report.SystemProxy)
	}
	if *report.Attention && !report.Recovery {
		text += "\n主机有待处理的问题。"
	}
	return text + "\n\n本次请求是否命中规则，请查看会话结果。"
}
