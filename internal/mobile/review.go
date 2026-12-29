package mobile

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

type reviewRow struct {
	key  int
	hunk int
	line profile.DiffLine
}

func steps(diff *profile.Preview) []reviewRow {
	var list []reviewRow
	for _, h := range diff.Hunks {
		list = append(list, reviewRow{key: len(list), hunk: h.ID})
		for _, l := range h.Lines {
			list = append(list, reviewRow{key: len(list), line: l})
		}
	}
	return list
}

func (v *phoneView) reviewPage() {
	ui.DynamicOn(v.plan.Get, func(p *reviewPlan) {
		if p == nil {
			return
		}
		q := p.item
		d := q.Next
		rows := steps(q.Diff)
		count := len(q.Diff.Hunks)
		omit := ui.NewSignalFunc(map[int]bool{}, maps.Equal[map[int]bool, map[int]bool])
		ui.Column().Style(fill, s.Gap(8), s.Padding(4, 12, 12, 12)).Children(func() {
			ui.Column().Style(cardStyle, s.Padding(10, 12), s.Gap(5)).Children(func() {
				ui.Text(q.Source+" · "+short(d.Version)).Style(kit.TextSection, line, s.Width(s.Fill))
				ui.Text(summary(d)).Style(subtle)
				if q.LocalOnly {
					ui.Text("仅本机预检，iOS 扩展仍需在连接时校验。").Style(kit.TextBody)
				}
				if q.Running {
					ui.Text("重载会影响后续连接，部分已有连接可能需要重建。").Style(subtle)
				} else if d.MixedPort > 0 {
					ui.Text(fmt.Sprintf("连接后本机应用可访问 127.0.0.1:%d。", d.MixedPort)).Style(subtle)
				}
				if !mobileDNS(d) {
					if _, ok := d.Locate("dns"); !ok {
						button("添加 DNS 后复核", "review-dns", kit.ButtonSoftAccent, func() { v.push("dns") }, kit.WithFullWidth())
					} else {
						ui.Text("请在原文中启用 DNS 并明确填写上游后再连接。").Style(subtle)
					}
				}
			})
			if count != 0 {
				ui.Row().Style(row).Children(func() {
					ui.Text(func() string { return fmt.Sprintf("采纳 %d / %d 处变更", count-len(omit.Get()), count) }).Style(kit.TextSection, flex)
					ui.Text("敏感字段已遮蔽").Style(kit.TextCaption)
				})
				ui.List(func() []reviewRow { return rows }, func(r reviewRow) int { return r.key }, func(r reviewRow, _ ui.ListRow) {
					if r.hunk > 0 {
						label := fmt.Sprintf("变更 %d", r.hunk)
						if count > 1 {
							button(func() string {
								if omit.Get()[r.hunk] {
									return label + " · 已排除"
								}
								return label + " · 已选中"
							}, "hunk-"+strconv.Itoa(r.hunk), kit.ButtonGhost, func() {
								skip := maps.Clone(omit.Peek())
								if skip[r.hunk] {
									delete(skip, r.hunk)
								} else {
									skip[r.hunk] = true
								}
								omit.Set(skip)
							}, kit.WithFullWidth(), kit.WithStyle(s.Justify(s.Start), s.When(func() bool { return !omit.Get()[r.hunk] }, s.TextColor(kit.Tokens.AccentFg))))
						} else {
							ui.Text(label).Style(kit.TextCaption, s.Padding(6, 10))
						}
						return
					}
					diffLine(r.line)
				}).Label("脱敏的行变更").Style(fill, s.Background(kit.Tokens.CardBg), s.Radius(12), s.Padding(4))
			} else {
				ui.Column().Style(fill, s.Justify(s.Center), s.Align(s.Center)).Children(func() { ui.Text("与本机原文一致").Style(kit.TextSection) })
			}
			ui.Show(func() bool { return len(omit.Get()) > 0 }, func() {
				button("仅预览所选变更", "review-selected", kit.ButtonPrimary, func() {
					var ids []int
					for _, h := range q.Diff.Hunks {
						if !omit.Peek()[h.ID] {
							ids = append(ids, h.ID)
						}
					}
					v.subset(ids)
				}, kit.WithDisabled(func() bool { return len(omit.Get()) == count }), kit.WithFullWidth())
			}, func() {
				if q.Running {
					button("确认并重载", "review-reload", kit.ButtonPrimary, func() { v.approve(p, reload, scope{}) }, kit.WithFullWidth(), kit.WithDisabled(!mobileDNS(d) || count == 0))
				} else {
					ui.Row().Style(row).Children(func() {
						button("仅保存", "review-save", kit.ButtonSecondary, func() { v.approve(p, saveOnly, scope{}) }, kit.WithStyle(flex))
						label := "选择接管范围"
						if p.recovery != "" {
							label = "检查恢复范围"
						}
						button(label, "review-connect", kit.ButtonPrimary, func() { v.push("authorize") }, kit.WithStyle(flex), kit.WithDisabled(!mobileDNS(d)))
					})
				}
			})
		})
	})
}

func diffLine(l profile.DiffLine) {
	n, color, bg := l.NewLine, kit.Tokens.TextSecondary, kit.Tokens.CardBg
	if l.Kind == "-" {
		n, color, bg = l.OldLine, kit.Tokens.DangerText, kit.Tokens.DangerSoft
	}
	if l.Kind == "+" {
		color, bg = kit.Tokens.TextPrimary, kit.Tokens.SuccessSoft
	}
	ui.Row().Style(row, s.Gap(6), s.Padding(4, 6), s.Background(bg), s.Align(s.Start)).Children(func() {
		ui.Text(fmt.Sprintf("%s %d", l.Kind, n)).Style(kit.TextCaption, s.TextColor(color), s.MinWidth(38))
		ui.Text(l.Text).Style(kit.TextBody, flex, s.TextColor(color))
	})
}

func (v *phoneView) dnsPage() {
	server := ui.NewSignal("")
	add := func() { v.addDNS(server.Peek()) }
	scroll(func() {
		card(func() {
			ui.Text("选择 DNS 服务器").Style(kit.TextTitle)
			ui.Text("此配置没有 DNS 区段。系统隧道需要明确的上游。填写你信任的 IPv4 地址，查询与引导解析都将通过普通 DNS 发送到该服务器。").Style(subtle)
			kit.TextField(server, kit.WithKey("dns-server"), kit.WithAriaLabel("DNS 服务器"), kit.WithInputSize(kit.SizeLG), kit.WithFullWidth(), kit.WithPlaceholder("IPv4 地址"), kit.WithOnSubmit(add))
			button("生成新预览", "add-dns", kit.ButtonPrimary, add, kit.WithFullWidth(), kit.WithDisabled(func() bool { return strings.TrimSpace(server.Get()) == "" }))
		})
	})
}

func (v *phoneView) original() {
	ui.DynamicOn(v.plan.Get, func(p *reviewPlan) {
		if p == nil {
			return
		}
		raw := p.item.Next.Raw
		lines := strings.Split(string(raw), "\n")
		numbers := make([]int, len(lines))
		for i := range numbers {
			numbers[i] = i
		}
		ui.Column().Style(fill, s.Padding(6, 12, 12, 12), s.Gap(10)).Children(func() {
			ui.Text("原文可能包含节点密码或订阅地址，请注意屏幕隐私。").Style(subtle)
			ui.List(func() []int { return numbers }, func(n int) int { return n }, func(n int, _ ui.ListRow) {
				diffLine(profile.DiffLine{NewLine: n + 1, Text: strings.TrimSuffix(lines[n], "\r")})
			}).Label("候选 YAML 原文").Style(fill, s.Background(kit.Tokens.CardBg), s.Radius(12), s.Padding(4))
			v.draftButton(raw)
		})
	})
}

func (v *phoneView) draftButton(raw []byte) {
	label := func() string {
		if v.edit.Dirty() {
			return "用此原文替换现有草稿"
		}
		return "放入草稿继续编辑"
	}
	button(label, "open-draft", kit.ButtonSecondary, func() { v.replaceDraft(raw) }, kit.WithFullWidth())
}

func (v *phoneView) repair() {
	ui.DynamicOn(v.fileError.Get, func(f *fileProblem) {
		if f == nil {
			return
		}
		scroll(func() {
			card(func() {
				ui.Text("未通过预检").Style(kit.TextTitle)
				ui.Text(f.detail).Style(kit.TextBody)
				ui.Text("当前运行与已保存配置没有改变。可以在编辑器中修正后再预览。").Style(subtle)
				v.draftButton(f.raw)
			})
		})
	})
}

func (v *phoneView) exportPage() {
	scroll(func() {
		card(func() {
			ui.Text("导出原文副本").Style(kit.TextTitle)
			ui.Text("副本将包括当前编辑内容，可能含节点密码、密钥与订阅地址。请选择只有你能访问的位置。").Style(kit.TextBody)
			button("选择保存位置", "confirm-export", kit.ButtonPrimary, v.confirmExport, kit.WithFullWidth())
		})
	})
}
