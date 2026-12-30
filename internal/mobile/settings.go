package mobile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/store"
	"nelan/internal/ui/kit"
)

func (v *phoneView) authorize() {
	ui.DynamicOn(v.plan.Get, func(p *reviewPlan) {
		if p == nil {
			return
		}
		d := p.item.Next
		android := v.m.platform == "android"
		mode := ui.NewSignal("packet")
		if android {
			mode = ui.NewSignal("vpn")
		}
		pkg := ui.NewSignal("")
		single, confirmed := ui.NewSignal(false), ui.NewSignal(false)
		root := func() bool { return mode.Get() == "root" }
		ui.Watch(mode.Get, func(_, _ string) { confirmed.Set(false) })
		choice := func() scope {
			sel := scope{Mode: mode.Get(), RootConfirmed: root() && confirmed.Get()}
			if single.Get() {
				sel.PackageName = strings.TrimSpace(pkg.Get())
			}
			return sel
		}
		scroll(func() {
			card(func() {
				ui.Text(p.item.Source+" · "+short(d.Version)).Style(kit.TextSection, s.Width(s.Fill))
				ui.Text(summary(d)).Style(subtle)
				if p.item.LocalOnly {
					ui.Text("目前只完成本机预检。iOS 扩展将在连接时校验，未获确认不会替换已保存的版本。").Style(kit.TextBody)
				}
				if d.MixedPort > 0 {
					ui.Text(fmt.Sprintf("其他本机应用也可使用 127.0.0.1:%d 的 HTTP 与 SOCKS 入口。", d.MixedPort)).Style(kit.TextBody)
				}
				ui.Show(v.edit.Dirty, func() {
					ui.Text("仅使用本次审阅的版本，未采纳的草稿内容不会同时生效。").Style(subtle)
				})
			})
			card(func() {
				if android {
					ui.Text("接管方式").Style(kit.TextTitle)
					kit.Tabs(mode, func() []kit.TabItem {
						return []kit.TabItem{{ID: "vpn", Label: "系统 VPN"}, {ID: "tun", Label: "TUN"}, {ID: "root", Label: "root TUN"}}
					}, kit.WithFullWidth(), kit.WithAriaLabel("接管方式"), kit.WithTabSize(kit.SizeLG))
					ui.Show(root, func() {
						ui.Text("只使用服务已持有的网络管理权限，不会请求提权。接管当前用户普通应用的 IPv4 流量，不更改系统 DNS。缺少权限将拒绝连接。").Style(subtle)
						kit.Checkbox(confirmed, "允许使用已有 root 权限", "root-confirm").Style(s.MinHeight(40))
					}, func() {
						ui.Text("两种入口都需要系统 VPN 授权。接管 IPv4 的 TCP、UDP 和 DNS，排除 nelan 自身。").Style(subtle)
					})
					kit.Checkbox(single, "仅接管指定应用", "scope-single").Style(s.MinHeight(40))
					ui.Show(single, func() {
						kit.TextField(pkg, kit.WithInputSize(kit.SizeLG), kit.WithFullWidth(), kit.WithAriaLabel("应用包名"), kit.WithPlaceholder("应用包名"), kit.WithKey("scope-app"))
						ui.Text("若应用不可用，连接将停止，不扩大接管范围。").Style(subtle)
					})
				} else {
					ui.Text("iOS 系统隧道").Style(kit.TextTitle)
					ui.Text("确认后请求系统 VPN 授权，由隧道扩展处理 IPv4 的 TCP、UDP 和 DNS。你可以在设置中断开并撤销授权。").Style(subtle)
				}
				ui.Text("不覆盖 IPv6 与 ICMP。连接后流量将按所选配置分流，请仅使用可信来源。").Style(subtle)
				label := "确认并连接"
				if p.recovery != "" {
					label = "确认恢复连接"
				}
				button(label, "authorize-connect", kit.ButtonPrimary, func() {
					if single.Peek() && strings.TrimSpace(pkg.Peek()) == "" {
						v.say("请先填写应用包名", true)
						return
					}
					v.approve(p, connect, ui.Untrack(choice))
				}, kit.WithFullWidth(), kit.WithDisabled(func() bool {
					sel := choice()
					return v.working() || v.remote.Get() || v.st.Get().busy() || single.Get() && sel.PackageName == "" || sel.validate(v.m.platform) != nil
				}))
			})
		})
	})
}

func (v *phoneView) revoke() {
	scroll(func() {
		card(func() {
			ui.Text("断开并移除 nelan 的 VPN 配置？").Style(kit.TextTitle)
			ui.Text("系统隧道会停止，流量将按系统网络设置处理。保留本机的 YAML 与历史，下次连接需要重新授权。").Style(subtle)
			button("断开并撤销授权", "confirm-revoke", kit.ButtonDanger, func() { v.stop(true) }, kit.WithFullWidth())
			button("取消", "back-revoke", kit.ButtonSecondary, v.back, kit.WithFullWidth())
		})
	})
}

func (v *phoneView) historyPage() {
	scroll(func() {
		ui.Text("仅保留本机最近的 10 个历史版本。选择后先比较，确认前不会改变当前配置。").Style(subtle)
		ui.Show(func() bool { return v.st.Get().Index.LastGood != "" && !v.st.Get().busy() }, func() {
			card(func() {
				ui.Text(func() string { return "上次成功连接 · " + short(v.st.Get().Index.LastGood) }).Style(kit.TextSection)
				button("预览并恢复连接", "history-recover", kit.ButtonSoftAccent, func() { v.previous(v.st.Peek().Index.LastGood, true) }, kit.WithFullWidth())
			})
		})
		card(func() {
			ui.Show(func() bool { return len(v.st.Get().Index.History) == 0 }, func() { ui.Text("还没有历史版本").Style(subtle) })
			ui.For(func() []revision { return v.st.Get().Index.History }, func(r revision) string { return r.Version }, func(r revision) {
				next(kit.IconHistory, short(r.Version), r.Saved.Local().Format("2006-01-02 15:04:05"), func() { v.previous(r.Version, false) })
			})
		})
	})
}

func (v *phoneView) settings() {
	scroll(func() {
		card(func() {
			ui.Text("外观").Style(kit.TextTitle)
			ui.Row().Style(row).Children(func() {
				for _, item := range []struct{ id, label string }{{"system", "跟随系统"}, {"light", "浅色"}, {"dark", "深色"}} {
					button(item.label, "theme-"+item.id, kit.ButtonGhost, func() { v.setTheme(item.id) }, kit.WithStyle(flex, s.PaddingX(3),
						s.When(func() bool { return v.theme.Get() == item.id }, s.Background(kit.Tokens.AccentSoft), s.TextColor(kit.Tokens.AccentFg))))
				}
			})
		})
		card(func() {
			ui.Text("本机配置").Style(kit.TextTitle)
			next(kit.IconCode, "编辑 YAML", "编辑或粘贴原文，保留草稿", func() { v.push("editor") })
			next(kit.IconDownload, "导入 YAML", "先检查差异再保存", v.pick)
			next(kit.IconHistory, "版本历史", "回退原文或恢复上次可用版本", func() { v.push("history") })
		})
		card(func() {
			ui.Text("网络状态").Style(kit.TextTitle)
			ui.Text(v.scopeText).Style(kit.TextBody)
			ui.Text(func() string {
				st := v.st.Get()
				if !st.Known {
					return "暂时无法核实内核状态"
				}
				if !st.Live.Running {
					return "Mihomo · 未运行"
				}
				return "Mihomo · " + cmp.Or(st.Live.Version, "版本待核实") + " · " + short(st.Live.Revision)
			}).Style(subtle)
			button("刷新状态", "refresh-vpn", kit.ButtonSecondary, v.refresh, kit.WithFullWidth())
			if v.m.platform == "ios" {
				button("撤销系统授权", "revoke", kit.ButtonDangerOutline, func() { v.push("revoke") }, kit.WithFullWidth())
			} else {
				ui.Text("在 Android 系统设置中可管理 VPN 授权。更改接管范围前，请先断开。").Style(subtle)
			}
		})
	})
}

func (v *phoneView) applyTheme(id string) {
	// The system draws its icons over the app's surface. Their default
	// follows the device, which can differ from the in-app selection.
	bars := mygo.BarStyleAuto
	switch id {
	case "light":
		v.c.SetTheme(kit.LightTheme())
		bars = mygo.BarStyleDark
	case "dark":
		v.c.SetTheme(kit.DarkTheme())
		bars = mygo.BarStyleLight
	default:
		v.c.SetTheme(nil)
	}
	if v.setBars != nil {
		v.setBars(bars)
	}
}
func (v *phoneView) setTheme(id string) {
	if id == v.theme.Peek() {
		return
	}
	v.run("正在保存外观", func(ctx context.Context) error {
		path := filepath.Join(v.dir, "appearance.json")
		config, err := store.Load(path)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		config.Appearance.Theme = id
		if err != nil || store.Save(path, config) != nil {
			return errors.New("外观设置保存失败")
		}
		return nil
	}, func() {
		v.appearance = id
		v.theme.Set(id)
		v.applyTheme(id)
	})
}
