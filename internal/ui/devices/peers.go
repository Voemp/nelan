package devices

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

func nodeName(n device.Node) string {
	if n.Name != "" {
		return n.Name
	}
	if n.ID != "" {
		return n.ID
	}
	return "未选择设备"
}

func identity(n device.Node) string {
	return nodeName(n) + "  ·  " + n.IP.String() + "  ·  " + n.ID
}

func address(n device.Node) {
	if !n.IP.IsValid() {
		return
	}
	ip := n.IP.String()
	ui.ButtonBase().Label("复制组网地址 "+ip).
		Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.Padding(5, 6),
			s.Radius(6), s.MinWidth(0), s.MaxWidth(190), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(kit.Tokens.ControlHover))).
		OnClick(func() {
			c := ui.Current()
			c.WriteClipboard(ip)
			kit.ToastSuccess(c, "已复制组网地址")
		}).Children(func() {
		ui.Text(ip).Style(kit.TextCaption, oneLine)
		kit.Icon(kit.IconCopy, 13, kit.Tokens.TextMuted)
	})
}

func (p *page) list() {
	ui.Row().Style(row, s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text("我的设备").Style(kit.TextSection)
		ui.Text(func() string { return fmt.Sprintf("%d 台", len(p.rows.Get())) }).Style(kit.TextCaption)
	})
	var search ui.Element
	kit.TextField(p.query, kit.WithInputRef(&search), kit.WithLeadingIcon(kit.IconSearch), kit.WithInputSize(kit.SizeSM),
		kit.WithPlaceholder("搜索设备或 IP"), kit.WithAriaLabel("搜索设备或 IP"), kit.WithFullWidth())
	ui.Shortcut(ui.Cmd, ui.KeyF, func() { search.Focus() })
	ui.Column().Style(fill, s.Width(s.Fill)).Children(func() {
		list := ui.List(p.rows.Get, func(v device.Peer) string { return v.ID }, func(v device.Peer, _ ui.ListRow) {
			selected := func() bool { return v.ID == p.chosen.Get().ID }
			color, status := kit.Tokens.TextMuted, "离线"
			if v.Online {
				color, status = kit.Tokens.Success, "在线"
			}
			if v.Connections != 0 {
				status = "使用中"
			}
			ui.Row().Style(row, s.Padding(10), s.Height(56), s.Radius(9),
				s.Hover(s.Background(kit.Tokens.ControlHover)),
				s.When(selected, s.Background(kit.Tokens.AccentSoft))).Children(func() {
				ui.Box().Style(s.Size(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					kit.Icon(iconFor(v.Node), 21, kit.Tokens.TextSecondary).
						Style(s.When(selected, s.TextColor(kit.Tokens.AccentFg)))
					ui.Box().Style(s.Position(s.Absolute), s.Right(0), s.Bottom(0), s.Size(8),
						s.Radius(4), s.Background(color), s.BorderWidth(1), s.BorderColor(kit.Tokens.CardBg))
				})
				ui.Column().Style(fill, s.Gap(3)).Children(func() {
					ui.Text(nodeName(v.Node)).Style(kit.TextBody, oneLine, s.FontWeight(s.Medium),
						s.When(selected, s.TextColor(kit.Tokens.AccentFg)))
					ui.Text(v.IP.String()).Style(kit.TextCaption, oneLine)
				})
				ui.Text(status).Style(kit.TextCaption, s.NoShrink(true))
			})
		}).Select(p.id).RowLabel(func(v device.Peer) string { return "选择设备 " + nodeName(v.Node) }).
			RowHeight(60).RowStyle(s.Of(s.Padding(0), s.Align(s.Center), s.Cursor(s.CursorPointer)))
		list.Style(fill, s.Width(s.Fill), s.Background(s.Transparent))
		if p.jump != nil {
			ui.Watch(p.jump.Get, func(id, _ string) {
				if id == "" {
					return
				}
				p.jump.Set("")
				if id == p.id.Peek() {
					for i, peer := range p.rows.Peek() {
						if peer.ID == id {
							list.ScrollTo(i, s.Center)
							break
						}
					}
				}
			})
		}
	})
}

func (p *page) picker() {
	ui.Show(func() bool { return len(p.state.Get().Peers) != 0 }, func() {
		kit.SelectDynamic(p.id, func() []string {
			var ids []string
			for _, peer := range p.rows.Get() {
				ids = append(ids, peer.ID)
			}
			return ids
		}, kit.WithSelectFormat(func(id string) (string, string) {
			peer, ok := p.state.Get().Peer(id)
			if !ok {
				peer = p.chosen.Get()
			}
			if peer.ID == "" {
				return "", ""
			}
			return nodeName(peer.Node), peer.IP.String()
		}), kit.WithFullWidth(), kit.WithAriaLabel("选择设备"))
	})
}

func (p *page) details() {
	ui.Show(func() bool { return p.chosen.Get().ID != "" }, func() {
		ui.DynamicOn(func() device.Node { return p.chosen.Get().Node }, func(n device.Node) {
			ui.Row().Style(row, s.Wrap(true), s.Justify(s.SpaceBetween), s.PaddingBottom(12)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(9), s.MinWidth(0), s.Grow(1)).Children(func() {
					kit.Icon(iconFor(n), 23, kit.Tokens.AccentFg)
					ui.Column().Style(fill, s.Gap(3)).Children(func() {
						ui.Text(nodeName(n)).Style(kit.TextTitle, oneLine)
						ui.Text(strings.Trim(strings.Join([]string{n.OS, n.ID}, " · "), " ·")).Style(kit.TextCaption, oneLine)
					})
				})
				address(n)
			})
		})
		ui.Show(func() bool { return p.tab.Get() == host }, p.permissions, p.terminalDetails)
	}, func() {
		ui.Show(func() bool { return p.query.Get() != "" }, func() {
			kit.EmptyState(kit.IconSearch, "没有匹配的设备", "请检查设备名称或组网地址。", func() {
				kit.Button("清除搜索", kit.WithOnClick(func() { p.query.Set("") }))
			})
		}, func() {
			kit.EmptyState(iconDevices, "暂无其他设备", "在另一台设备上开启组网，并加入同一个 Tailscale 网络。", nil)
		})
	})
}

type permission struct {
	label, name, note, allow, revoke string
	needsExit                        bool
	field                            func(*device.Permissions) *bool
}

var permissions = []permission{
	{"使用本机出口", "出口", "允许通过本机代理上网。安全接入需要单独授权。",
		"此设备可选择本机作为出口。不会同时获得安全接入、配置或诊断权限。",
		"此设备将失去出口和安全接入权限，正在转发的连接会断开。", false,
		func(g *device.Permissions) *bool { return &g.Exit }},
	{"共享安全接入", "安全接入", "共享当前全部可用资源，范围随本机已批准的资源变化。",
		"允许使用本机当前全部可用的安全接入资源。范围随资源变化，不共享登录凭据、配置或管理权限。",
		"此设备会失去本机提供的安全接入资源，普通出口仍可使用。", true,
		func(g *device.Permissions) *bool { return &g.Secure }},
	{"下载配置", "配置下载", "允许下载当前 YAML，可能包含节点凭据和订阅地址。",
		"允许下载完整 YAML，其中可能含节点认证信息和订阅地址。此操作不会共享本机的组网和安全接入凭据。",
		"将阻止此设备再次下载配置。已下载的副本无法收回。", false,
		func(g *device.Permissions) *bool { return &g.Config }},
	{"查看诊断", "诊断查看", "允许查看本设备会话的规则类型、出口代号、端口与连接标识。",
		"此设备可查看自己会话的规则类型、匿名出口代号、回环端口、连接标识及本机允许共享的脱敏诊断结果。无法查看其他设备的会话或请求正文。",
		"此设备将无法再获取诊断详情。已授权的出口和基本回程信息仍可使用。", false,
		func(g *device.Permissions) *bool { return &g.Diagnostics }},
}

func (p *page) permissions() {
	for _, g := range permissions {
		needsExit := func() bool { return g.needsExit && !p.chosen.Get().Permissions.Exit }
		ui.Box().Style(hairline)
		ui.Row().Style(row, s.PaddingY(12)).Children(func() {
			ui.Column().Style(fill, s.Gap(4)).Children(func() {
				ui.Text(g.label).Style(kit.TextSection)
				ui.Text(func() string {
					if needsExit() {
						return "需先授予出口权限。"
					}
					return g.note
				}).Style(kit.TextCaption)
			})
			kit.ControlledSwitch(func() bool {
				current := p.chosen.Get().Permissions
				return *g.field(&current)
			}, func() bool { return p.busy.Get() || needsExit() }, func() { p.grant(g) },
				"", "devices-grant-"+g.label, kit.WithAriaLabel("授权"+g.label))
		})
	}
	p.sessionEvidence(true)
}

func (p *page) selectedExit() device.Exit {
	peer := p.chosen.Get()
	st := p.state.Get()
	if !st.Self.Online || !peer.Online {
		return device.Exit{}
	}
	if st.Mode == device.Remote && st.Exit.ID == peer.ID {
		return st.Exit
	}
	if info := p.probe.Get(); info.ID == peer.ID && peer.Online {
		return info
	}
	return device.Exit{}
}

func (p *page) terminalDetails() {
	ui.Box().Style(hairline)
	ui.Column().Style(s.Width(s.Fill), s.PaddingY(14), s.Gap(12), s.NoShrink(true)).Children(func() {
		ui.Row().Style(row, s.Wrap(true), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(func() string {
				st, peer, exit := p.state.Get(), p.chosen.Get(), p.selectedExit()
				switch {
				case p.recovering():
					return "解除接管后才能重新选择远程出口。"
				case p.NetworkRecovery != nil && p.NetworkRecovery():
					return "请先完成本机网络恢复，再选择远程出口。"
				case !peer.Online:
					return "设备离线。"
				case st.Mode == device.Remote && peer.ID == st.Exit.ID:
					if st.Blocked {
						return "本机仍在接管，等待出口恢复。"
					}
					return "正在使用此出口。订阅、分流和节点均由主机管理。"
				case exit.ID == "":
					return "检查此设备是否允许本机使用出口、下载配置或查看诊断。"
				case !exit.Permissions.Exit:
					return "未获出口授权。请在主机上单独授权本机。"
				case !exit.Sharing || !exit.Ready:
					return "主机当前未共享出口或代理服务不可用。"
				default:
					return "已获出口授权，可以选择这台主机。"
				}
			}).Style(kit.TextBody, s.MaxWidth(s.Fill))
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MaxWidth(s.Fill), s.Wrap(true)).Children(func() {
				ui.Show(func() bool { return p.chosen.Get().ID != p.state.Get().Exit.ID }, func() {
					kit.Button("检查授权", kit.WithIcon(kit.IconRefresh), kit.WithSize(kit.SizeSM),
						kit.WithDisabled(func() bool { return p.busy.Get() || !p.chosen.Get().Online }), kit.WithOnClick(p.inspect))
					kit.Button("使用此出口", kit.WithVariant(kit.ButtonSoftAccent), kit.WithSize(kit.SizeSM),
						kit.WithDisabled(func() bool {
							return p.busy.Get() || p.recovering() || p.NetworkRecovery != nil && p.NetworkRecovery() || !p.chosen.Get().Online || p.Takeover == nil
						}),
						kit.WithOnClick(p.useRemote))
				}, func() {
					ui.Show(func() bool { return !p.state.Get().Blocked }, func() {
						kit.Button("检查 A 状态", kit.WithSize(kit.SizeSM), kit.WithDisabled(p.busy), kit.WithOnClick(p.check))
					})
				})
				ui.Show(func() bool { return p.selectedExit().Permissions.Config && p.OnConfig != nil }, func() {
					kit.Button("下载配置", kit.WithIcon(kit.IconDownload), kit.WithSize(kit.SizeSM), kit.WithDisabled(p.busy),
						kit.WithOnClick(func() { p.download(true) }))
				})
				ui.Show(func() bool { return p.selectedExit().Permissions.Diagnostics && p.OnDiagnostics != nil }, func() {
					kit.Button("查看诊断", kit.WithIcon(kit.IconLogs), kit.WithSize(kit.SizeSM), kit.WithDisabled(p.busy),
						kit.WithOnClick(func() { p.download(false) }))
				})
			})
		})
		p.sessionEvidence(false)
		ui.Text("系统代理仅覆盖遵循代理设置的应用的 TCP 请求。本机无需保存远程 YAML 或节点凭据。").Style(kit.TextCaption)
		if p.Takeover == nil {
			ui.Text("当前环境未提供系统代理接管。").Style(kit.TextCaption, s.TextColor(kit.Tokens.Warning))
		}
	})
}
