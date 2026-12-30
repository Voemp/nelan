package devices

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

func (p *page) overview() {
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(14, 18), s.Gap(12)).Children(func() {
		ui.Row().Style(row, s.Justify(s.SpaceBetween), s.Wrap(true)).Children(func() {
			ui.DynamicOn(func() device.Node { return p.state.Get().Self }, func(n device.Node) {
				ui.Row().Style(s.Gap(7), s.Align(s.Center), s.MinWidth(0), s.Grow(1), s.Wrap(true)).Children(func() {
					name := "本机"
					if n.ID != "" {
						name = nodeName(n)
					}
					ui.Text(name).Style(kit.TextSection, oneLine, s.MaxWidth(200))
					address(n)
					ui.Text(n.OS).Style(kit.TextCaption)
				})
			})
			ui.Show(func() bool { return p.tab.Get() == host }, func() {
				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						st := p.state.Get()
						if !st.HostReady && !st.Sharing {
							return "本机代理未就绪"
						}
						return "允许设备使用本机出口"
					}).Style(kit.TextBody)
					kit.ControlledSwitch(func() bool { return p.state.Get().Sharing }, func() bool {
						st := p.state.Get()
						return p.busy.Get() || !st.Sharing && !st.HostReady
					}, p.toggleSharing, "", "devices-sharing", kit.WithAriaLabel("允许设备使用本机出口"))
				})
			}, func() {
				ui.Show(func() bool { return p.state.Get().Mode == device.Remote && !p.state.Get().Blocked }, func() {
					kit.Button("切换到本地直连", kit.WithSize(kit.SizeSM),
						kit.WithDisabled(func() bool { return p.busy.Get() || p.Takeover == nil }), kit.WithOnClick(p.direct))
				}, func() {
					ui.Text("代理终端  ·  无需本机 YAML").Style(kit.TextMuted)
				})
			})
		})
		ui.DynamicOn(p.diagram, topology)
		ui.Show(func() bool { return p.state.Get().Blocked }, p.blocked, func() {
			ui.Show(func() bool { return p.state.Get().Recovered }, func() {
				ui.Text("A 已恢复，已继续转发。已有连接可能需要重新建立。").
					Style(kit.TextMuted, s.TextColor(kit.Tokens.Success))
			})
		})
		ui.Show(func() bool { return p.state.Get().LoginRequired }, func() {
			kit.Button("打开 Tailscale 登录页", kit.WithSize(kit.SizeSM), kit.WithOnClick(p.login))
		})
	})
	ui.Box().Style(hairline)
}

func (p *page) blocked() {
	ui.Row().Style(row, s.Wrap(true), s.Padding(12), s.Background(kit.Tokens.WarningSoft), s.Radius(10)).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Grow(1), s.MinWidth(220)).Children(func() {
			kit.Icon(kit.IconAlert, 19, kit.Tokens.Warning)
			ui.Column().Style(fill, s.Gap(3)).Children(func() {
				ui.Text("出口不可用，转发已暂停").Style(kit.TextSection)
				ui.Text(func() string {
					st := p.state.Get()
					if !st.Enabled {
						return "本机仍在接管。请重新开启组网，等待出口恢复。"
					}
					return st.Reason + "。本机仍在接管，恢复后自动继续。"
				}).Style(kit.TextCaption)
			})
		})
		ui.Row().Style(s.Gap(7), s.Wrap(true), s.Align(s.Center)).Children(func() {
			kit.Button("检查 A 状态", kit.WithSize(kit.SizeSM), kit.WithDisabled(p.busy), kit.WithOnClick(p.check))
			kit.Button("切换到本地直连", kit.WithVariant(kit.ButtonSoftAccent), kit.WithSize(kit.SizeSM),
				kit.WithDisabled(func() bool { return p.busy.Get() || p.Takeover == nil }), kit.WithOnClick(p.direct))
		})
	})
}

type diagram struct {
	from, to                               device.Node
	left, right, link, detail              string
	internet, access                       string
	active, public, secure, paused, direct bool
	narrow                                 bool
}

func (p *page) diagram() diagram {
	st, selected := p.state.Get(), p.chosen.Get()
	v := diagram{from: selected.Node, to: st.Self, right: "本机 · 出口主机",
		narrow: p.size.Get().Width < 610, internet: "未转发", access: "未授权"}
	if p.tab.Get() == terminal {
		v.from, v.to, v.left, v.right = st.Self, selected.Node, "本机 · 代理终端", "候选出口"
		v.link, v.detail = "尚未接管", "选择远程出口"
		if v.from.ID == "" {
			v.from.Name = "本机"
		}
		if p.recovering() {
			v.link, v.detail, v.access, v.paused = "接管未完成", "入口阻断中", "未转发", true
			return v
		}
		if p.NetworkRecovery != nil && p.NetworkRecovery() {
			v.link, v.detail, v.access, v.paused = "本机网络待恢复", "接管状态未确认", "未确认", true
			return v
		}
		switch st.Mode {
		case device.Direct:
			v.direct, v.active = true, true
			v.left, v.link, v.detail = "本地直连", "本机网络", "不经过 A"
			v.internet = "由本机 B 直连"
		case device.Remote:
			v.to, v.right = st.Exit.Node, "所选出口"
			if st.Blocked {
				v.link, v.detail, v.access, v.paused = "出口不可用", "转发已暂停", "未转发", true
				return v
			}
			v.active, v.link, v.detail = true, "组网已连通", "可经 A 转发"
			for _, e := range st.Forwarded {
				if e.HostID == st.Exit.ID && e.TerminalID == st.Self.ID && !e.Closed {
					v.detail = "经 A 转发"
					break
				}
			}
			if st.Exit.Latency > 0 {
				v.link = fmt.Sprintf("组网 · %d ms", max(1, st.Exit.Latency.Round(time.Millisecond).Milliseconds()))
			}
			v.internet, v.public = "出口可用", true
			if st.Exit.Permissions.Secure {
				v.access = "暂不可用"
				if st.Exit.SecureReady {
					v.secure, v.access = true, "已授权资源"
				}
			}
		}
		return v
	}
	status := "离线"
	if selected.Online {
		status = "在线"
	}
	v.left = strings.Trim(selected.OS+" · "+status, " ·")
	if selected.Permissions.Secure {
		v.access = "未转发"
	}
	switch {
	case selected.ID == "":
		v.left, v.link, v.detail = "组网设备", "等待设备", "未建立连接"
	case !selected.Online:
		v.link, v.detail = "设备离线", "未建立连接"
	case !st.Sharing:
		v.link, v.detail = "共享已关闭", "保留设备授权"
	case !st.HostReady:
		v.link, v.detail = "服务不可用", "转发已暂停"
	case !selected.Permissions.Exit:
		v.link, v.detail = "未获出口授权", "等待授权"
	default:
		v.link, v.detail, v.internet = "出口已授权", "等待连接", "出口可用"
		if selected.Connections > 0 {
			v.active, v.link = true, "正在转发"
			v.detail = fmt.Sprintf("%d 条连接", selected.Connections)
		}
		if selected.Connections > selected.Secure {
			v.internet, v.public = "正在转发", true
		}
		if selected.Permissions.Secure && st.SecureReady {
			v.access = "已授权资源"
			if selected.Secure > 0 {
				v.secure, v.access = true, "正在转发"
			}
		}
	}
	return v
}
