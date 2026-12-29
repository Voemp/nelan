package peers

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

var (
	row     = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.NoShrink(true))
	flex    = s.Of(s.Grow(1), s.Basis(0), s.MinWidth(0))
	line    = s.Of(s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.MaxWidth(s.Fill))
	body    = s.Of(s.FontSize(14), s.TextColor(kit.Tokens.TextSecondary), s.Width(s.Fill))
	section = s.Of(s.Width(s.Fill), s.NoShrink(true), s.Padding(16), s.Gap(12),
		s.Radius(16), s.Background(kit.Tokens.CardBg))
)

func action(key, label string, variant kit.ButtonVariant, click func()) ui.Element {
	return kit.Button(label, kit.WithKey("peers-"+key), kit.WithOnClick(click), kit.WithVariant(variant),
		kit.WithSize(kit.SizeLG), kit.WithStyle(s.PaddingX(12)))
}

func note(icon *ui.SVG, text string) {
	ui.Row().Style(row, s.Align(s.Start), s.Gap(10)).Children(func() {
		kit.Icon(icon, 18, kit.Tokens.AccentFg)
		ui.Text(text).Style(body, flex)
	})
}

func divider() {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(kit.Tokens.Border), s.NoShrink(true))
}

func (p *page) network() {
	ui.Column().Style(section).Children(func() {
		ui.Row().Style(row).Children(func() {
			kit.Icon(kit.IconDevices, 23, kit.Tokens.AccentFg)
			ui.Text("Tailscale").Style(kit.TextTitle, line)
			kit.StatusBadgeLoading(func() string {
				st := p.state.Get()
				switch {
				case !st.Enabled:
					return "未组网"
				case st.LoginRequired:
					return "待登录"
				case st.ApprovalRequired:
					return "待批准"
				case st.Self.Online:
					return "已组网"
				default:
					return "连接中"
				}
			}, func() kit.StatusTone {
				if p.online() {
					return kit.ToneSuccess
				}
				return kit.ToneNeutral
			}, p.working.Get)
			ui.Box().Style(flex)
			ui.Show(func() bool { return p.state.Get().Enabled }, func() {
				kit.IconButton(kit.IconRefresh, "刷新组网", kit.WithKey("peers-refresh"), kit.WithSize(kit.SizeLG),
					kit.WithDisabled(p.disabled), kit.WithOnClick(p.check))
				kit.IconButton(kit.IconPower, "关闭组网", kit.WithKey("peers-off"), kit.WithSize(kit.SizeLG),
					kit.WithDisabled(p.disabled), kit.WithOnClick(p.toggle))
			})
		})
		ui.Show(p.online, func() {
			ui.Text(func() string {
				n := p.state.Get().Self
				return "本机  ·  " + name(n) + "  ·  " + n.IP.String()
			}).Style(kit.TextMuted, line)
		}, func() {
			ui.Text(func() string {
				st := p.state.Get()
				switch {
				case !st.Enabled:
					if st.Mode == device.Remote {
						return "重新加入原组网后，需通过出口与授权核验。"
					}
					return "使用独立的 Tailscale 身份连接你的电脑。加入组网后，再选择已授权的主机。"
				case st.LoginRequired:
					return "请在浏览器中登录 Tailscale，完成后返回这里。"
				case st.ApprovalRequired:
					return "请联系组网管理员批准这台手机。批准后会自动刷新。"
				default:
					return "正在等待 Tailscale 上线。若长时间没有变化，请检查网络后刷新。"
				}
			}).Style(body)
			ui.Show(func() bool { return !p.state.Get().Enabled }, func() {
				action("on", "开启组网", kit.ButtonPrimary, p.toggle).Style(s.Width(s.Fill)).Disabled(p.disabled)
			})
			ui.Show(func() bool { return p.state.Get().LoginRequired }, func() {
				action("login", "打开登录页", kit.ButtonPrimary, p.login).Style(s.Width(s.Fill)).Disabled(p.disabled)
			})
		})
	})
}

func (p *page) scope() {
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 4), s.Gap(12)).Children(func() {
		ui.Text("本机仅作终端").Style(kit.TextSection)
		note(kit.IconApps, "仅转发应用主动发往本机 SOCKS5 端口的 TCP 请求。不更改系统设置，不接管整机、UDP 或系统 DNS。")
		note(kit.IconShield, "离开前台或出口离线时暂停转发。nelan 不会自动直连，其他应用可能自行回退。系统可能结束后台应用，重启后请核对端口。")
	})
}

const pageSize = 12

func (p *page) devices() {
	query := ui.NewSignal("")
	limit := ui.NewSignal(pageSize)
	rows := ui.NewMemoFunc(func() []device.Peer {
		list := p.state.Get().Peers
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		if len(list) <= pageSize || q == "" {
			return list
		}
		var filtered []device.Peer
		for _, peer := range list {
			if strings.Contains(strings.ToLower(peer.Name+" "+peer.ID+" "+peer.IP.String()), q) {
				filtered = append(filtered, peer)
			}
		}
		return filtered
	}, slices.Equal)
	ui.Column().Style(section, s.Gap(8)).Children(func() {
		ui.Row().Style(row, s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text("组网设备").Style(kit.TextTitle)
			ui.Text(func() string { return fmt.Sprintf("%d 台", len(rows.Get())) }).Style(kit.TextMuted)
		})
		ui.Show(func() bool { return len(p.state.Get().Peers) > pageSize }, func() {
			kit.TextField(query, kit.WithLeadingIcon(kit.IconSearch), kit.WithInputSize(kit.SizeLG), kit.WithFullWidth(),
				kit.WithAriaLabel("搜索设备"), kit.WithPlaceholder("名称、设备 ID 或地址"))
		})
		ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
			ui.Text(func() string {
				if len(p.state.Get().Peers) == 0 {
					return "暂无其他设备。请让电脑加入同一个 Tailscale 网络。"
				}
				return "没有匹配的设备。"
			}).Style(body)
		})
		ui.For(func() []device.Peer {
			list := rows.Get()
			return list[:min(limit.Get(), len(list))]
		}, func(v device.Peer) string { return v.ID }, func(v device.Peer) {
			divider()
			p.deviceRow(v.Node)
		})
		ui.Show(func() bool { return len(rows.Get()) > limit.Get() }, func() {
			action("more", "显示更多设备", kit.ButtonGhost, func() { limit.Set(limit.Peek() + pageSize) }).Style(s.Width(s.Fill))
		})
	})
}

func (p *page) deviceRow(n device.Node) {
	selected := func() bool { return p.selected.Get() == n.ID }
	box := ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(10))
	box.Children(func() {
		ui.ButtonBase().Label("选择设备 "+name(n)).Description(n.IP.String()+" · "+n.ID).Expanded(selected).Key("peer-"+n.ID).Disabled(p.disabled).
			Style(row, s.Direction(s.Horizontal), s.MinHeight(56), s.Gap(12), s.Radius(10),
				s.Pressed(s.Background(kit.Tokens.ControlPressed))).
			OnClick(func() {
				p.probe.Set(device.Exit{})
				if p.selected.Peek() == n.ID {
					p.selected.Set("")
					return
				}
				p.selected.Set(n.ID)
				box.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}).Children(func() {
			kit.Icon(kit.IconServer, 21, kit.Tokens.TextSecondary)
			ui.Column().Style(flex, s.Gap(4)).Children(func() {
				ui.Text(name(n)).Style(kit.TextSection, s.FontSize(15), line)
				ui.Text(n.IP.String()).Style(kit.TextMuted, line)
			})
			status, color := "离线", kit.Tokens.TextMuted
			if n.Online {
				status, color = "在线", kit.Tokens.Success
			}
			ui.Text(func() string {
				if n.Online && p.state.Get().Exit.ID == n.ID {
					return "当前出口"
				}
				return status
			}).Style(kit.TextMuted, s.TextColor(color), s.NoShrink(true))
			kit.Icon(kit.IconChevronDown, 16, kit.Tokens.TextMuted).Style(s.When(selected, s.Rotate(180)))
		})
		ui.Show(selected, func() { p.details(n) })
	})
}

func (p *page) details(n device.Node) {
	panel := ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(12), s.PaddingBottom(8))
	panel.Children(func() {
		ui.Text("设备 ID  "+n.ID).Style(kit.TextMuted, line)
		if !n.Online {
			ui.Text("设备离线，暂时无法检查授权。").Style(body)
			return
		}
		current := func() bool { return p.remote() && p.state.Get().Exit.ID == n.ID }
		exit := ui.NewMemo(func() device.Exit { return rights(p.state.Get(), p.probe.Get(), n.ID) })
		ui.Show(func() bool { return current() && exit.Get().ID == "" }, func() {
			ui.Text("当前授权待核验，请检查出口。").Style(body)
		})
		ui.Show(func() bool { return exit.Get().ID != "" }, func() {
			p.permissions(exit.Get)
			ui.Show(func() bool { return !current() && usable(exit.Get()) }, func() {
				ui.Show(p.localBusy, func() { ui.Text(errLocal.Error()).Style(body, s.TextColor(kit.Tokens.Warning)) })
				action("use", "使用此出口", kit.ButtonPrimary, func() { p.activate(n) }).
					Style(s.Width(s.Fill)).Disabled(func() bool { return p.disabled() || p.localBusy.Get() })
			})
			ui.Row().Style(row).Children(func() {
				ui.Show(func() bool { return exit.Get().Permissions.Config && p.onConfig != nil }, func() {
					action("config", "下载 YAML", kit.ButtonSecondary, func() { p.download(n, true) }).Style(flex).Disabled(p.disabled)
				})
				ui.Show(func() bool { return exit.Get().Permissions.Diagnostics }, func() {
					action("diagnostics", "查看诊断", kit.ButtonSecondary, func() { p.download(n, false) }).Style(flex).Disabled(p.disabled)
				})
			})
		})
		ui.Show(func() bool { return !current() }, func() {
			action("probe", "检查授权", kit.ButtonSoftAccent, func() { p.inspect(n) }).Style(s.Width(s.Fill)).Disabled(p.disabled)
		})
		ui.Watch(func() bool { return exit.Get().ID != "" }, func(known, _ bool) {
			if known {
				panel.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		})
	})
	panel.ScrollIntoView(ui.ScrollIntoViewOptions{})
}

func usable(e device.Exit) bool { return e.Online && e.Permissions.Exit && e.Sharing && e.Ready }

func (p *page) permissions(exit func() device.Exit) {
	grant := func(label string, allowed func(device.Exit) bool) {
		ui.Row().Style(row, s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(label).Style(kit.TextBody)
			ui.Text(func() string {
				if !allowed(exit()) {
					return "未授权"
				}
				return "已授权"
			}).Style(kit.TextMuted, s.When(func() bool { return allowed(exit()) }, s.TextColor(kit.Tokens.Success)))
		})
	}
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Radius(12), s.Background(kit.Tokens.SubCardBg),
		s.Padding(12), s.Gap(8)).Children(func() {
		grant("远程出口", func(e device.Exit) bool { return e.Permissions.Exit })
		grant("安全接入", func(e device.Exit) bool { return e.Permissions.Secure && e.Permissions.Exit })
		grant("下载 YAML", func(e device.Exit) bool { return e.Permissions.Config })
		grant("诊断摘要", func(e device.Exit) bool { return e.Permissions.Diagnostics })
		divider()
		ui.Text(func() string {
			e := exit()
			switch {
			case !e.Permissions.Exit:
				return "请在主机上单独授权本机使用出口。"
			case !e.Sharing:
				return "主机未开启出口共享。"
			case !e.Ready:
				return "主机代理暂不可用。"
			case e.Permissions.Secure && !e.SecureReady:
				return "普通出口可用，安全接入暂不可用。"
			default:
				return "出口可用  ·  " + latency(e)
			}
		}).Style(kit.TextMuted, s.Width(s.Fill))
	})
}
