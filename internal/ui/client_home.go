package workspace

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/internal/traffic"
	"nelan/internal/ui/connections"
	"nelan/internal/ui/kit"
	"nelan/internal/ui/topology"
)

const PageStart PageID = "start"

func (v *clientView) networkPending() bool { return v.state.Get().NetworkRecovery != 0 }

func (v *clientView) networkRecoveryBanner() {
	ui.Show(v.networkPending, func() {
		ui.Row().Style(clientRow, s.Background(kit.Tokens.WarningSoft), s.Padding(6, 16)).Children(func() {
			kit.Icon(kit.IconAlert, 16, kit.Tokens.Warning)
			ui.Text(func() string { return v.state.Get().Problem }).Style(kit.TextBody, s.Grow(1), s.MinWidth(0), s.MaxLines(3))
			action("重试恢复", "network-retry", kit.ButtonSecondary, v.confirmNetworkRecovery, kit.WithDisabled(v.busy))
		})
	})
}

func (v *clientView) confirmNetworkRecovery() {
	recovery := v.state.Peek().NetworkRecovery
	v.ask("恢复本机网络设置", "只重试还原本次未清理的代理或路由。若内核未能停止或运行版本不一致，将停止本机内核。部分连接会中断，应用可能改为本机直连。不会启动内核或改写配置。", "确认恢复", func() {
		v.do("正在恢复网络设置", func(ctx context.Context) error {
			return v.Manager.RetryNetworkRecovery(ctx, recovery)
		}, func() { kit.ToastSuccess(v.c, "本机网络设置已恢复") })
	})
}

func (v *clientView) home() {
	if v.w.options.StartupError != "" {
		ui.Text(v.w.options.StartupError).Style(kit.TextBody, s.TextColor(kit.Tokens.Danger), s.Width(s.Fill), s.Padding(10, 18))
	}
	v.networkRecoveryBanner()
	ui.Show(func() bool {
		st := v.state.Get()
		return st.NetworkRecovery == 0 && st.TerminalRecovery == 0 && (st.DiskChanged || st.Problem != "")
	}, func() {
		ui.Row().Style(clientRow, s.Background(kit.Tokens.WarningSoft), s.Padding(6, 16)).Children(func() {
			kit.Icon(kit.IconAlert, 16, kit.Tokens.Warning)
			ui.Text(func() string { return cmp.Or(v.state.Get().Problem, "配置文件发生变化，请重新审阅") }).Style(kit.TextBody, s.Grow(1), s.MinWidth(0), s.MaxLines(3))
			action("检查磁盘版本", "home-disk", kit.ButtonSecondary, v.disk)
			action("编辑配置", "home-repair", kit.ButtonGhost, func() { v.expandEditor(true) })
		})
	})
	ui.DynamicOn(func() string {
		if v.state.Get().Terminal {
			return "terminal"
		}
		if v.doc.Get() != nil {
			return "local"
		}
		if v.enabled.Get() && len(v.w.state.Get().Profiles) > 0 {
			return "legacy"
		}
		return "start"
	}, func(mode string) {
		switch mode {
		case "local":
			v.dashboard()
		case "terminal":
			v.devicesPage()
		case "legacy":
			ui.Row().Style(clientRow, s.Padding(8, 16), s.Wrap(true)).Children(func() {
				ui.Text("安全接入").Style(kit.TextSection, s.Grow(1))
				action("应用", "nav-apps", kit.ButtonGhost, func() { v.navigate(PageApps) })
				action("覆写", "nav-override", kit.ButtonGhost, func() { v.navigate(PageOverride) })
				action("日志", "nav-logs", kit.ButtonGhost, func() { v.navigate(PageLogs) })
				action("配置代理", "home-configure", kit.ButtonSoftAccent, func() { v.navigate(PageStart) }, kit.WithIcon(kit.IconPlus))
			})
			ui.Divider()
			ui.Column().Style(fillPane).Children(v.w.renderHomePage)
		default:
			v.welcome()
		}
	})
}

func (v *clientView) welcome() {
	short := func() bool { return v.viewport.Get().Height < 710 }
	ui.Column().Style(fillPane, s.Align(s.Center), s.Justify(s.Center), s.Padding(16, 28)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(640), s.Gap(func() float32 {
			if short() {
				return 10
			}
			return 16
		})).Children(func() {
			hero := ui.Column().Key("welcome-hero").Style(
				s.Width(s.Fill), s.Height(func() float32 {
					if short() {
						return 94
					}
					return 132
				}), s.NoShrink(true),
				s.PaddingX(24), s.Justify(s.Center), s.Gap(7), s.Radius(16), ui.GradientFill(kit.HeroGradient), s.Overflow(s.Clip))
			hero.Draw(func(p *ui.Painter, r ui.Rect) { paintHeroPortalMark(p, r, .75) })
			hero.Children(func() {
				ui.Text("选择连接方式").Style(s.FontSize(25), s.FontWeight(s.Bold), s.TextColor(kit.Tokens.AccentText))
				ui.Text("导入后先检查配置，确认后再启用。").Style(kit.TextBody, s.TextColor(s.RGBA(255, 255, 255, .9)))
			})
			items := []struct {
				name, detail, key string
				icon              *ui.SVG
				fn                func()
			}{
				{"粘贴机场订阅", "从订阅建立配置，后续只更新节点", "start-subscription", kit.IconSubscriptions, func() { v.navigate(PageSubscriptions) }},
				{"导入已有 YAML", "保留注释、规则和策略组的顺序", "start-import", kit.IconCode, v.pick},
				{"使用另一台设备", "加入组网，由已授权的设备分流", "start-device", kit.IconDevices, func() { v.navigate(PageDevices) }},
			}
			for _, item := range items {
				ui.ButtonBase().Key(item.key).Label(item.name).OnClick(item.fn).
					Style(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true), s.Gap(14),
						s.Height(func() float32 {
							if short() {
								return 68
							}
							return 80
						}), s.PaddingX(18), s.Background(kit.Tokens.CardBg),
						s.BorderWidth(1), s.BorderColor(kit.Tokens.Border), s.Radius(13), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(kit.Tokens.SubCardBg), s.BorderColor(kit.Tokens.AccentBorder)), kit.HoverTransition).
					Children(func() {
						kit.IconTile(item.icon, kit.ToneAccent, 39)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
							ui.Text(item.name).Style(kit.TextSection, s.FontSize(15))
							ui.Text(item.detail).Style(kit.TextMuted, clipLabel)
						})
						kit.Icon(kit.IconChevronDown, 16, kit.Tokens.TextMuted).Style(s.Rotate(-90))
					})
			}
			ui.Row().Style(clientRow, s.Justify(s.Center)).Children(func() {
				action("安全接入", "start-access", kit.ButtonGhost, func() { v.navigate(PageAccess) }, kit.WithIcon(kit.IconShield))
				ui.Text("aTrust 与 EasyConnect 可独立使用").Style(kit.TextCaption, clipLabel)
			})
		})
	})
}

func (v *clientView) toggleMesh() {
	if v.Mesh == nil {
		v.navigate(PageDevices)
		return
	}
	st := v.mesh.Peek()
	if !st.Enabled && !st.CanReconnect {
		v.navigate(PageDevices)
		return
	}
	run := func() {
		v.do("正在更新组网状态", func(context.Context) error { return v.Mesh.SetEnabled(!st.Enabled) }, nil)
	}
	if st.Enabled && (st.Sharing || st.Mode == device.Remote) {
		v.ask("关闭 Tailscale 组网", "共享会停止，设备授权保留。正在使用远程出口的终端将暂停转发。", "关闭组网", run)
		return
	}
	run()
}

func (v *clientView) power() {
	if v.state.Peek().NetworkRecovery != 0 {
		v.confirmNetworkRecovery()
		return
	}
	if v.state.Peek().Running {
		v.ask("停止本机内核", "将解除本机系统代理或 TUN 接管，已有代理连接会断开。已授权的远程终端将暂停转发。", "停止内核", func() {
			v.do("正在恢复网络设置", v.Manager.Stop, nil)
		})
		return
	}
	v.do("正在启动本机内核", func(ctx context.Context) error { return v.Manager.Start(ctx, false) }, nil)
}

func (v *clientView) dashboard() {
	// Login and approval status arrive asynchronously after SetEnabled.
	// Only redirect on a transition, so the user can still return home.
	ui.Watch(func() bool {
		st := v.mesh.Get()
		return !st.LoginRequired && !st.ApprovalRequired
	}, func(clear, previouslyClear bool) {
		if previouslyClear && !clear {
			v.navigate(PageDevices)
		}
	})
	compact := func() bool { return v.viewport.Get().Height < 710 }
	ui.Column().Style(fillPane, s.Padding(12, 18, 8), s.Gap(9)).Children(func() {
		ui.Row().Style(clientRow).Children(func() {
			ui.Text("首页").Style(kit.TextHeading)
			ui.Text(func() string {
				if v.applied.Get() && v.state.Get().Running && !v.networkPending() {
					return "已校验并启用  ·  " + v.version()
				}
				return "config.yaml  ·  " + v.version()
			}).Style(kit.TextCaption, s.Grow(1), clipLabel, s.When(v.applied.Get, s.TextColor(kit.Tokens.Success)))
			action("应用连不上", "home-app-issue", kit.ButtonGhost, v.appProblem)
			action("安全接入", "home-access", kit.ButtonGhost, func() { v.navigate(PageAccess) }, kit.WithIcon(kit.IconShield))
			ui.Show(func() bool { return !v.networkPending() }, func() {
				kit.Button(func() string {
					if v.state.Get().Running {
						return "停止内核"
					}
					return "启动内核"
				},
					kit.WithIcon(kit.IconPower), kit.WithKey("core-power"), kit.WithSize(kit.SizeSM),
					kit.WithDisabled(v.busy), kit.WithOnClick(v.power))
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(func() float32 {
			if compact() {
				return 106
			}
			return 126
		}), s.Gap(12), s.NoShrink(true)).Children(func() {
			hero := ui.Column().Key("client-status").Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Padding(12, 16),
				s.Justify(s.SpaceBetween), s.Radius(14), ui.GradientFill(kit.HeroGradient), s.Overflow(s.Clip))
			hero.Draw(func(p *ui.Painter, r ui.Rect) {
				paintHeroPortalMark(p, r, min(.63, max(0, (r.W-260)/160)))
			})
			hero.Children(func() {
				ui.Text(func() string {
					st := v.state.Get()
					if st.NetworkRecovery != 0 {
						return "本机网络待恢复"
					}
					if !st.Running {
						return "内核已停止"
					}
					return "Mihomo  ·  " + cmp.Or(st.Process.Version, "运行中")
				}).Style(kit.TextCaption, s.TextColor(s.RGBA(255, 255, 255, .9)), clipLabel)
				ui.ButtonBase().Label("查看活跃连接").BaseStyle(s.Cursor(s.CursorPointer), s.Align(s.Start)).
					OnClick(func() { v.connections(traffic.Filter{State: traffic.Active}, "") }).Children(func() {
					ui.Text(func() string { return fmt.Sprintf("%d 条活跃连接", v.state.Get().Traffic.Active) }).Style(
						s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(kit.Tokens.AccentText), clipLabel)
				})
				ui.Text(v.scope).Style(kit.TextCaption, s.TextColor(kit.Tokens.AccentText), clipLabel, s.Width(s.Fill))
			})
			ui.Column().Style(s.Grow(1.35), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Gap(5),
				s.Padding(10, 12), s.Radius(13), s.Background(kit.Tokens.SubCardBg)).Children(func() {
				ui.Row().Style(clientRow).Children(func() {
					ui.Text("最近 60 秒").Style(kit.TextCaption, s.Grow(1))
					ui.Text(func() string {
						samples := v.state.Get().Traffic.Rates
						if len(samples) == 0 {
							return "等待采样"
						}
						last := samples[len(samples)-1]
						return "↓ " + connections.Bytes(int64(last.Down)) + "/s   ↑ " + connections.Bytes(int64(last.Up)) + "/s"
					}).Style(kit.TextBody, clipLabel, s.FontSize(12), s.TextColor(kit.Tokens.AccentFg))
				})
				topology.Rates(func() []topology.Sample {
					data := v.state.Get().Traffic.Rates
					out := make([]topology.Sample, len(data))
					for i, x := range data {
						out[i] = topology.Sample{At: x.At, Up: x.Up, Down: x.Down}
					}
					return out
				})
			})
		})
		ui.Row().Style(clientRow, s.Gap(12)).Children(func() {
			mode := func(title, key string, check, disable func() bool, run func()) {
				ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(39), s.Align(s.Center), s.PaddingX(12),
					s.Radius(10), s.Background(kit.Tokens.SubCardBg)).Children(func() {
					ui.Text(title).Style(kit.TextBody, s.Grow(1), clipLabel)
					kit.ControlledSwitch(check, func() bool { return v.busy() || disable() }, run, "", key, kit.WithAriaLabel(title))
				})
			}
			ui.Show(v.networkPending, func() {
				ui.Text("系统代理与 TUN 暂不可切换").Style(kit.TextMuted, s.Grow(2), s.Basis(0), clipLabel)
			}, func() {
				mode("系统代理", "client-proxy", func() bool { return v.state.Get().Proxy }, func() bool { return !v.state.Get().Running || v.w.options.Proxy == nil }, func() { v.toggle(client.System) })
				mode("TUN", "client-tun", func() bool { return v.state.Get().Tun }, func() bool { return !v.state.Get().Running }, func() { v.toggle(client.Tunnel) })
			})
			mode("Tailscale", "client-mesh", func() bool { return v.mesh.Get().Enabled }, func() bool { return v.Mesh == nil }, v.toggleMesh)
		})
		v.graph(false)
		ui.Divider()
		ui.Row().Style(clientRow).Children(func() {
			ui.Text("最近连接").Style(kit.TextSection, s.Grow(1))
			action("查看全部", "recent-all", kit.ButtonGhost, func() { v.connections(traffic.Filter{}, "") })
		})
		ui.Show(func() bool { return len(v.records()) == 0 }, func() {
			ui.Text("暂无连接记录").Style(kit.TextMuted, s.Width(s.Fill), s.PaddingBottom(10))
		})
		for i := range 3 {
			ui.Show(func() bool { return len(v.records()) > i && (i == 0 || !compact()) }, func() {
				r := func() traffic.Record {
					all := v.records()
					if i >= len(all) {
						return traffic.Record{}
					}
					return all[i]
				}
				ui.ButtonBase().Key(fmt.Sprintf("recent-%d", i)).Label(func() string { return r().Target() }).
					OnClick(func() { v.showRecord(ui.Untrack(r)) }).
					BaseStyle(s.Direction(s.Horizontal), clientRow, s.Height(28), s.Radius(7), s.PaddingX(8), s.Cursor(s.CursorPointer), s.Hover(s.Background(kit.Tokens.SubCardHover))).Children(func() {
					ui.Text(func() string { return cmp.Or(r().Target(), "目标未知") }).Style(kit.TextBody, s.Grow(1), clipLabel)
					ui.Text(func() string { return strings.ToUpper(r().Network) }).Style(kit.TextCaption, s.Width(42))
					ui.Text(func() string { return cmp.Or(r().Group(), r().Node(), r().DialPolicy, "—") }).Style(kit.TextCaption, s.Width(106), clipLabel)
					ui.Text(func() string { return r().Time().Local().Format("15:04:05") }).Style(kit.TextCaption, s.Width(64))
					ui.Text(func() string { return string(r().State) }).Style(kit.TextCaption, s.Width(45), s.When(func() bool { return r().State == traffic.Failed }, s.TextColor(kit.Tokens.Danger)))
				})
			})
		}
	})
}
