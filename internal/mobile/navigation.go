package mobile

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/assets"
	"nelan/internal/ui/kit"
	"nelan/internal/ui/subscriptions"
)

var (
	fill      = s.Of(s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0))
	flex      = s.Of(s.Grow(1), s.MinWidth(0), s.Width(0))
	row       = s.Of(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(8))
	line      = s.Of(s.SingleLine(true), s.MaxLines(1), s.MinWidth(0), s.Overflow(s.Clip))
	subtle    = s.Of(kit.TextMuted, s.TextColor(kit.Tokens.TextSecondary), s.Width(s.Fill))
	cardStyle = s.Of(s.Width(s.Fill), s.NoShrink(true), s.Radius(16), s.Gap(12), s.Padding(16), s.Background(kit.Tokens.CardBg))
	logo      = func() *ui.Bitmap {
		b, err := ui.DecodeBitmap(assets.LogoPNG)
		if err != nil {
			panic("invalid application icon")
		}
		return b
	}()
	wordmark = ui.MustParseSVG([]byte(assets.WordmarkSVG))
)

type destination struct {
	id, name string
	icon     *ui.SVG
}

var nav = []destination{
	{"home", "首页", kit.IconHome}, {"proxies", "代理", kit.IconRoutes},
	{"connections", "连接", kit.IconActivity}, {"rules", "规则", kit.IconRules},
	{"subscriptions", "订阅", kit.IconSubscriptions}, {"devices", "设备", kit.IconDevices},
	{"diagnostics", "诊断", kit.IconAnalysis},
}

func button[V ui.StringValue](text V, key string, variant kit.ButtonVariant, click func(), extra ...kit.ButtonOption) ui.Element {
	return kit.Button(text, append(extra, kit.WithKey(key), kit.WithOnClick(click), kit.WithSize(kit.SizeLG), kit.WithVariant(variant), kit.WithStyle(s.PaddingX(12)))...)
}
func icon(image *ui.SVG, title string, fn func()) ui.Element {
	return kit.IconButton(image, title, kit.WithSize(kit.SizeLG), kit.WithOnClick(fn))
}
func scroll(content func()) {
	ui.ScrollView().Style(fill).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(10, 16, 24, 16), s.Gap(14), s.NoShrink(true)).Children(content)
	})
}
func card(content func()) { ui.Column().Style(cardStyle).Children(content) }
func next(icon *ui.SVG, label, detail string, fn func()) ui.Element {
	return ui.ButtonBase().Label(label).Style(row, s.Direction(s.Horizontal), s.MinHeight(54), s.Padding(6, 2), s.Gap(12), s.Radius(10), s.Pressed(s.Background(kit.Tokens.ControlPressed))).OnClick(fn).Children(func() {
		ui.Box().Style(s.Size(36), s.Align(s.Center), s.Justify(s.Center), s.Radius(10), s.NoShrink(true), s.Background(kit.Tokens.AccentSoft)).Children(func() { kit.Icon(icon, 19, kit.Tokens.AccentFg) })
		ui.Column().Style(flex, s.Gap(3)).Children(func() {
			ui.Text(label).Style(kit.TextSection, s.Width(s.Fill))
			if detail != "" {
				ui.Text(detail).Style(subtle)
			}
		})
		kit.Icon(kit.IconChevronDown, 16, kit.Tokens.TextMuted).Style(s.Rotate(-90))
	})
}

func (v *phoneView) layout() {
	ui.Column().Key("phone-workspace").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Background(kit.Tokens.WindowBg)).Children(func() {
		v.banners()
		v.router.View(v.page).Style(fill, s.Overflow(s.Clip))
	})
}

func (v *phoneView) banners() {
	ui.Show(func() bool { return v.feedback.Get().Warning && v.feedback.Get().Text != "" }, func() {
		ui.Row().Style(row, s.Padding(4, 10, 4, 16), s.Background(kit.Tokens.WarningSoft)).Children(func() {
			ui.Text(func() string { return v.feedback.Get().Text }).Role(ui.RoleStatus).Style(kit.TextBody, flex, s.MaxLines(4))
			icon(kit.IconClose, "关闭提示", func() { v.say("", false) })
		})
	})
	ui.Show(func() bool { return v.notice.Get().Title != "" }, func() {
		ui.Row().Style(row, s.Padding(6, 12), s.Background(kit.Tokens.WarningSoft)).Children(func() {
			ui.Column().Style(flex, s.Gap(3)).Children(func() {
				ui.Text(func() string { return v.notice.Get().Title }).Style(kit.TextSection)
				ui.Text(func() string { return v.notice.Get().Body }).Style(kit.TextBody)
			})
			ui.Show(v.canOpenOutage, func() {
				button("查看出口", "peer-recovery", kit.ButtonSecondary, func() {
					v.openOutage(v.notice.Peek().ExitSelection, "")
				})
			}, func() {
				ui.Text("稍后可在设备页查看").Style(kit.TextCaption, s.MaxWidth(88))
			})
		})
	})
}

// Keep the content stationary as an operation starts or its confirmation
// expires. Persistent warnings keep a separate, explicitly dismissed row.
func (v *phoneView) header(p, title string, main bool) {
	ui.Row().Style(row, s.Height(50), s.Padding(5, 10), s.Gap(6)).Children(func() {
		ui.Show(v.working, func() {
			ui.Text(v.busy).Role(ui.RoleStatus).Style(kit.TextSection, flex, s.TextColor(kit.Tokens.AccentFg))
			button("取消", "cancel-task", kit.ButtonGhost, func() {
				if v.cancel != nil {
					v.cancel()
				}
			})
		}, func() {
			ui.Show(v.router.CanGoBack, func() {
				icon(kit.IconChevronDown, "返回", v.back).Style(s.Rotate(90))
			})
			ui.Show(func() bool {
				msg := v.feedback.Get()
				return msg.Text != "" && !msg.Warning
			}, func() {
				kit.Icon(kit.IconCheckCircle, 18, kit.Tokens.Success)
				ui.Text(func() string { return v.feedback.Get().Text }).Role(ui.RoleStatus).Style(kit.TextBody, flex, s.MaxLines(2))
			}, func() {
				if p == "home" {
					ui.Image(logo).Style(s.Size(30), s.Radius(8), s.NoShrink(true), s.MarginLeft(6))
					ui.Icon(wordmark).Label("nelan").Style(s.Width(74), s.Height(25), s.TextColor(kit.Tokens.TextPrimary))
					ui.Box().Style(flex)
				} else {
					ui.Text(title).Style(kit.TextTitle, flex, line, s.PaddingLeft(4))
				}
			})
			switch p {
			case "editor":
				icon(kit.IconHistory, "版本历史", func() { v.push("history") })
				icon(kit.IconDownload, "导出 YAML", v.edit.Export)
			case "review":
				button("查看原文", "review-raw", kit.ButtonGhost, v.openProposal)
			default:
				if main {
					icon(kit.IconCode, "编辑配置", func() { v.push("editor") })
					if p == "home" {
						icon(kit.IconSettings, "设置", func() { v.push("settings") })
					}
				}
			}
		})
	})
}

func (v *phoneView) page(r *ui.Route) {
	p := strings.TrimPrefix(r.Path(), "/")
	title := map[string]string{"editor": "config.yaml", "review": "审阅配置", "authorize": "确认接管范围", "history": "版本历史",
		"settings": "设置", "dns": "设置 DNS", "repair": "检查配置", "export": "导出 YAML", "revoke": "撤销系统授权", "original": "候选原文"}[p]
	main := false
	for _, d := range nav {
		if p == d.id {
			title, main = d.name, true
			break
		}
	}
	r.Title(title)
	r.PreventPop(v.working)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		v.header(p, title, main)
		ui.Column().Style(fill, s.Overflow(s.Clip)).Children(func() {
			switch p {
			case "home":
				v.home()
			case "editor":
				ui.Column().Style(fill, s.Padding(0, 8, 8, 8)).Children(v.edit.Expanded)
			case "proxies":
				v.proxyList()
			case "connections":
				v.ins.Connections()
			case "rules":
				v.ins.Rules()
			case "diagnostics":
				v.ins.Diagnosis()
			case "subscriptions":
				ui.Column().Style(fill, s.Padding(6, 12), s.Background(kit.Tokens.CardBg)).Children(func() {
					subscriptions.Page(subscriptions.Options{Dir: v.dir, Secrets: v.m.secrets, Current: v.current, Preview: v.propose})
				})
			case "devices":
				if v.mesh == nil {
					scroll(func() {
						card(func() {
							ui.Text("设备存储暂不可用，请检查本机安全存储后重新打开应用。").Style(kit.TextBody)
						})
					})
				} else {
					v.mesh.PageWithRecovery(v.propose, v.recovery)
				}
			case "history":
				v.historyPage()
			case "settings":
				v.settings()
			case "review":
				v.reviewPage()
			case "original":
				v.original()
			case "authorize":
				v.authorize()
			case "dns":
				v.dnsPage()
			case "repair":
				v.repair()
			case "export":
				v.exportPage()
			case "revoke":
				v.revoke()
			}
		})
		if main {
			v.navbar(p)
		}
	})
}

func (v *phoneView) navbar(current string) {
	ui.Row().Style(row, s.Background(kit.Tokens.CardBg), s.Padding(4, 2, 6, 2), s.Gap(0)).Children(func() {
		for _, d := range nav {
			active := current == d.id
			color := kit.Tokens.TextSecondary
			if active {
				color = kit.Tokens.AccentFg
			}
			ui.ButtonBase().Key("tab-"+d.id).Label(d.name).Checked(active).OnClick(func() { v.tab(d.id) }).
				Style(flex, s.Height(54), s.Direction(s.Vertical), s.Align(s.Center), s.Justify(s.Center), s.Gap(3),
					s.Radius(12), s.When(active, s.Background(kit.Tokens.AccentSoft)), s.Pressed(s.Background(kit.Tokens.ControlPressed))).
				Children(func() {
					kit.Icon(d.icon, 20, color)
					ui.Text(d.name).Style(s.FontSize(12), s.TextColor(color), s.When(active, s.FontWeight(s.Semibold)), line)
				})
		}
	})
}
