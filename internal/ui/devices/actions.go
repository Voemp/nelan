package devices

import (
	"context"
	"errors"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

type confirmation struct {
	title, body, action string
	run                 func()
	exit                device.ExitSelection
}

func (p *page) dialog() {
	kit.ModalFor(p.ask, 432, func(q *confirmation, panel ui.Element) {
		panel.Label(q.title).Children(func() {
			ui.Text(q.title).Style(kit.TextTitle)
			ui.Text(q.body).Style(kit.TextBody, s.TextColor(kit.Tokens.TextSecondary), s.Width(s.Fill))
			ui.Row().Style(row, s.Justify(s.End), s.Wrap(true)).Children(func() {
				kit.Button("取消", kit.WithOnClick(func() { p.ask.Set(nil) }))
				kit.Button(q.action, kit.WithVariant(kit.ButtonPrimary), kit.WithKey("devices-confirm"),
					kit.WithOnClick(func() {
						if p.ctx.Err() != nil || p.ask.Peek() != q {
							return
						}
						p.ask.Set(nil)
						q.run()
					}))
			})
		})
	})
}

func (p *page) toggleNetwork() {
	st := p.state.Peek()
	toggle := func() {
		p.probe.Set(device.Exit{})
		p.run(func(context.Context) error { return p.Service.SetEnabled(!st.Enabled) }, nil)
	}
	if st.Enabled && (st.Sharing || st.Mode == device.Remote) {
		p.ask.Set(&confirmation{
			title: "关闭 Tailscale 组网", body: "将停止共享，保留设备授权。已接管的远程流量会暂停，重新组网并验证出口后才能继续。",
			action: "关闭组网", run: toggle,
		})
		return
	}
	toggle()
}

func (p *page) toggleSharing() {
	on := !p.state.Peek().Sharing
	title, body, action := "共享本机出口", "只有单独授权的组网设备可以使用本机代理。安全接入、配置和诊断分别授权。", "开启共享"
	if !on {
		title, body, action = "停止共享本机出口", "正在使用本机出口的终端将暂停转发。现有授权会保留，配置下载与诊断权限不受影响。", "停止共享"
	}
	p.ask.Set(&confirmation{title: title, body: body, action: action, run: func() {
		p.run(func(context.Context) error { return p.Service.SetSharing(on) }, nil)
	}})
}

func (p *page) grant(g permission) {
	peer, owner := p.chosen.Peek(), p.state.Peek().Self.ID
	next := peer.Permissions
	on := !*g.field(&next)
	*g.field(&next) = on
	title, body, action := "授予"+g.name+"权限", g.allow, "授权此设备"
	if !on {
		title, body, action = "撤销"+g.name+"权限", g.revoke, "确认撤销"
	}
	p.ask.Set(&confirmation{title: title, body: identity(peer.Node) + "\n\n" + body, action: action, run: func() {
		p.run(func(context.Context) error {
			st := p.Service.Snapshot()
			now, ok := st.Peer(peer.ID)
			if !ok || st.Self.ID != owner || now.Permissions != peer.Permissions {
				return errors.New("设备或授权已变化，请重新确认")
			}
			return p.Service.SetPermissions(peer.ID, next)
		}, nil)
	}})
}

func (p *page) useRemote() {
	peer := p.chosen.Peek()
	p.ask.Set(&confirmation{title: "使用远程出口", body: identity(peer.Node) +
		"\n\n本机将通过系统代理，把遵循代理设置的应用的 TCP 请求交给这台主机。出口断线时暂停转发，不会自动直连。UDP 和系统 DNS 不在此范围内。",
		action: "确认切换", run: func() {
			p.run(func(ctx context.Context) error { return p.Service.UseRemote(ctx, peer.ID, p.Takeover) }, func() {
				p.id.Set(peer.ID)
			})
		}})
}

func (p *page) direct() {
	st := p.state.Peek()
	exit := st.Selection()
	if exit.PeerID == "" || p.Takeover == nil {
		return
	}
	p.ask.Set(&confirmation{
		title:  "切换到本地直连",
		body:   identity(st.Exit.Node) + "\n\n将解除本机的远程代理接管，由本机 B 直连。主机 A 的分流规则将不再执行，依赖 A 的受保护目标可能无法访问。本机无法识别全部私有目标。即使 A 恢复，也会保持本地直连。",
		action: "确认直连", exit: exit, run: func() {
			p.run(func(ctx context.Context) error {
				return p.Service.ConfirmDirectFor(ctx, exit, p.Takeover)
			}, nil)
		},
	})
}

func (p *page) inspect() {
	id := p.chosen.Peek().ID
	p.probe.Set(device.Exit{})
	var exit device.Exit
	p.run(func(ctx context.Context) error {
		var err error
		exit, err = p.Service.Probe(ctx, id)
		return err
	}, func() {
		if p.chosen.Peek().ID == id {
			p.probe.Set(exit)
		}
	})
}

func (p *page) download(config bool) {
	peer := p.chosen.Peek()
	title, action := "查看诊断详情", "获取诊断"
	note := "仅获取主机已允许共享的诊断结果，不会发起新的网络测试。"
	fetch, open := p.Service.Diagnostics, p.OnDiagnostics
	if config {
		title, action = "下载配置", "下载并审阅"
		note = "YAML 可能含节点认证信息和订阅地址。仅下载到本机审阅，不会覆盖或应用现有配置。"
		fetch, open = p.Service.DownloadConfig, p.OnConfig
	}
	if open == nil {
		return
	}
	p.ask.Set(&confirmation{title: title, body: identity(peer.Node) + "\n\n" + note, action: action, run: func() {
		var data []byte
		p.run(func(ctx context.Context) error {
			var err error
			data, err = fetch(ctx, peer.ID)
			return err
		}, func() { open(peer.Node, data) })
	}})
}
