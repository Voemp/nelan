package proxies

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

func (p *page) strip(r row) {
	ui.Row().Style(line, s.Gap(10), s.PaddingBottom(10), s.When(p.compact, s.PaddingBottom(1))).Children(func() {
		for _, id := range r.cells[:r.cols] {
			if id.name == "" {
				ui.Box().Style(flex)
				continue
			}
			p.member(id)
		}
	})
}

func (p *page) inspect(id item) {
	p.jump.Set(false)
	p.inspected.Set(&id)
}

func (p *page) activate(id item) {
	c := p.data.Peek()
	if p.Select == nil || !c.selectable(id) {
		p.inspect(id)
		return
	}
	p.requestSwitch(id, "手动选择")
}

func (p *page) member(id item) {
	current := func() bool { return p.data.Get().current(id) }
	inspect := func() { p.inspect(id) }
	manual := func() bool { return p.Select != nil && p.data.Get().selectable(id) }
	label := id.name
	if id.group != "" {
		label = id.group + " · " + id.name
	}
	ui.Row().Style(flex, s.Align(s.Center), s.Height(80), s.Padding(0, 8, 0, 14), s.Radius(10),
		s.BorderWidth(1), s.BorderColor(kit.Tokens.Border), s.Hover(s.Background(kit.Tokens.SubCardHover)),
		s.When(p.compact, s.Height(54), s.Radius(5), s.BorderColor(s.Transparent)),
		s.When(current, s.Background(kit.Tokens.AccentSoft), s.BorderColor(kit.Tokens.AccentBorder)),
		s.When(func() bool { return p.chosen.Get() == id }, s.BorderColor(kit.Tokens.Accent))).Children(func() {
		ui.ButtonBase().Label(label).Key(id).Checked(current).AccessSelected(current).
			Style(action, flex, s.Height(s.Fill), s.Gap(10)).
			Disabled(func() bool { return manual() && p.switchBusy() }).
			Tooltip(func() string {
				if manual() {
					return "切换 " + id.group + " 到 " + id.name + "，仅影响新连接"
				}
				return "查看 " + id.name + " 的选路依据"
			}).OnClick(func() { p.activate(id) }).Children(func() {
			if id.group != "" {
				ui.Box().Style(s.NoShrink(true), s.Size(17), s.Radius(9), s.BorderWidth(1), s.BorderColor(kit.Tokens.BorderStrong),
					s.Align(s.Center), s.Justify(s.Center),
					s.When(current, s.Background(kit.Tokens.Accent), s.BorderColor(kit.Tokens.Accent))).Children(func() {
					ui.Show(current, func() { kit.Icon(kit.IconCheck, 13, kit.Tokens.AccentText) })
				})
			}
			ui.Column().Style(flex, s.Gap(4)).Children(func() {
				ui.Text(id.name).Style(kit.TextSection, clip, s.Width(s.Fill),
					s.When(current, s.TextColor(kit.Tokens.AccentFg))).Tooltip(id.name)
				meta := func() string {
					c := p.data.Get()
					if c.conflictingSource(id) {
						return "运行时 · 同名节点来源未确认"
					}
					text := c.kind(id.name)
					switch {
					case id.group != "" && id.index < 0:
						text += " · 运行时"
					case id.group != "" && c.live[id.group].All != nil && !p.group(id.group).active[id.name]:
						text += " · 未加载"
					case c.nodes[id.name].DialerProxy != "":
						text += " · 经 " + c.nodes[id.name].DialerProxy
					}
					return text
				}
				ui.Text(meta).Style(kit.TextCaption, clip, s.Width(s.Fill)).Tooltip(meta)
			})
		})
		ui.Show(func() bool { return p.compact.Get() && p.size.Get().Width >= 560 }, func() {
			p.connections(id.name)
			if p.Locate != nil {
				ui.Show(func() bool { return p.data.Get().reference(id).Path != "" }, func() {
					small("组内引用", func() { p.locate(p.data.Peek().reference(id)) }).Label("定位" + label + "引用")
				})
			}
		})
		ui.ButtonBase().Style(action, s.Height(32), s.PaddingX(6), s.NoShrink(true)).Label("查看" + label + "详情").
			Tooltip(func() string { return p.basis(id.name) }).OnClick(inspect).Children(func() {
			ui.Text(func() string { return p.delayText(id.name) }).Style(kit.TextCaption,
				s.When(func() bool { return p.latency(id.name) > 0 }, s.TextColor(kit.Tokens.Success)))
		})
		ui.Show(func() bool { return p.Locate != nil && p.data.Get().memberDefinition(id).Path != "" }, func() {
			p.definitionLink(kit.IconCode, "定位"+label+"定义", id.name)
		}, func() {
			icon(kit.IconInfo, "查看"+label+"来源", inspect)
		})
	})
}

func small(text string, fn func()) ui.Element {
	return kit.Button(text, kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost), kit.WithStyle(s.PaddingX(7)), kit.WithOnClick(fn))
}

func note(value func() string) {
	ui.Text(value).Style(kit.TextCaption, clip, s.Width(s.Fill)).Tooltip(value)
}

func (p *page) details() {
	ui.Divider()
	ui.Column().Key("proxies-details").Style(s.NoShrink(true), s.Width(s.Fill), s.Padding(10, 20, 14), s.Gap(5),
		s.Background(kit.Tokens.SubCardBg)).Children(func() {
		ui.DynamicOn(p.chosen.Get, func(id item) {
			name := id.name
			if name == "" {
				name = id.group
			}
			ui.Row().Style(line, s.PaddingX(0)).Children(func() {
				title := name
				if id.name != "" && id.group != "" {
					title = id.group + "  /  " + id.name
				}
				if name == "" {
					title = "当前配置或内核中找不到此项"
				}
				ui.Text(title).Style(kit.TextSection, flex, clip).Tooltip(title)
				if name != "" {
					ui.Show(func() bool {
						return p.order.Get().memberDefinition(id).Path != "" || id.name == "" && p.order.Get().definition(id.group).Path != ""
					}, func() {
						icon(kit.IconRoutes, "查看配置依赖", func() {
							c := p.order.Peek()
							if id.name == "" {
								p.openDependencies(c.definition(id.group))
							} else {
								p.openDependencies(c.memberDefinition(id))
							}
						})
					})
					p.connections(name)
				}
				icon(kit.IconClose, "关闭代理详情", func() { p.inspected.Set(nil); p.jump.Set(false) })
			})
			if name == "" {
				return
			}
			c := p.data.Get
			if id.group != "" {
				note(func() string {
					g := p.group(id.group)
					return fmt.Sprintf("%s · %s    当前选择链  %s", g.Type, policy(g.Type), c().path(id.group))
				})
				note(func() string {
					g := p.group(id.group)
					group := c().live[id.group]
					if group.All == nil {
						return "文件成员 · 内核未确认  " + g.candidates("", false) + source(g)
					}
					if len(group.All) == 0 {
						return "内核暂无运行时成员" + source(g)
					}
					return "内核其他候选  " + g.candidates(group.Now, true) + source(g)
				})
				change := func() string {
					if r := p.pending.Get(); r != nil && r.group == id.group {
						return "已请求 " + r.from + " → " + r.to + "，等待内核确认"
					}
					return p.latest.Get()[id.group].text
				}
				ui.Show(func() bool { return change() != "" }, func() { note(change) })
			}
			if id.name != "" {
				note(func() string {
					if c().conflictingSource(id) {
						return "同名节点来源未确认 · 地区、运营商未知 · 中转未知"
					}
					status := "内核状态未知"
					if live, ok := c().live[id.name]; ok {
						status = "内核未报告可用"
						if live.Alive {
							status = "内核报告可用"
						}
					}
					facts := p.facts.Get()[c().localNode(id).Location]
					return "线路  " + c().path(id.name) + "    " + attributes(facts) + "    " + status + "    " + p.basis(id.name)
				})
			} else {
				note(func() string { return p.basis(name) })
			}
			ui.Row().Style(line, s.PaddingX(0), s.Gap(4), s.Wrap(true)).Children(func() {
				if p.Locate != nil {
					if id.group != "" {
						small("组定义", func() { p.locate(p.data.Peek().definition(id.group)) })
					}
					ui.Show(func() bool { return c().reference(id).Path != "" }, func() {
						small("成员引用", func() { p.locate(p.data.Peek().reference(id)) }).
							Tooltip(func() string { return fieldHint(c().reference(id).Path, c().reference(id).Line) })
					})
					if id.name != "" {
						ui.Show(func() bool { return c().memberDefinition(id).Path != "" }, func() {
							small("成员定义", func() { p.locate(p.data.Peek().memberDefinition(id)) }).
								Tooltip(func() string { return fieldHint(c().memberDefinition(id).Path, c().memberDefinition(id).Line) })
						}, func() {
							ui.Text(func() string {
								if c().conflictingSource(id) {
									return "同名定义未关联"
								}
								return "本文件无节点定义"
							}).Style(kit.TextCaption)
						})
					}
					ui.For(func() []sourceLink { return p.order.Get().sources(id.group) },
						func(link sourceLink) string { return link.loc.Path }, func(link sourceLink) {
							small(link.label, func() { p.locate(link.loc) }).Tooltip(fieldHint(link.loc.Path, link.loc.Line))
						})
				}
				ui.Show(func() bool { return id.name != "" && c().groups[id.name] != nil }, func() {
					small("进入策略组", func() { p.Reveal(id.name, "") })
				})
				ui.Show(func() bool { return concrete(p.order.Get().localNode(id)) }, func() {
					small("核实节点属性", func() {
						if n := p.order.Peek().localNode(id); concrete(n) {
							p.editing.Set(&n)
						}
					})
				})
				if p.Preview != nil && id.group != "" {
					ui.Show(func() bool { return strings.EqualFold(p.group(id.group).Type, "url-test") }, func() {
						small("自动选择容差", func() {
							d := p.data.Peek()
							if g := d.groups[id.group]; g != nil && !ui.Untrack(p.Busy) {
								p.tuning.Set(&toleranceRequest{d.document, g.Group})
							}
						}).Disabled(p.Busy)
					})
				}
				if p.Delay != nil {
					kit.Button("测试延迟", kit.WithIcon(gauge), kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonGhost),
						kit.WithDisabled(func() bool { _, ok := c().live[name]; return p.Busy() || !ok || c().conflictingSource(id) }),
						kit.WithOnClick(func() { p.begin(name, false) }))
				}
				if p.Select != nil {
					ui.Show(func() bool { return c().selectable(id) }, func() {
						kit.Button("选择此线路", kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonSoftAccent),
							kit.WithDisabled(p.switchBusy), kit.WithOnClick(func() { p.activate(id) }))
					})
					p.autoAction(id.group, false)
					p.undoAction(id.group, false)
				}
			})
		})
	})
}

func fieldHint(path string, line int) string {
	return fmt.Sprintf("%s · 第 %d 行", path, line)
}

func policy(kind string) string {
	switch strings.ToLower(kind) {
	case "select":
		return "手动选择，仅影响新连接"
	case "url-test":
		return "内核按原组测速策略自动选择"
	case "fallback":
		return "内核按候选顺序故障转移"
	case "load-balance":
		return "由内核分配，实际出口见连接"
	case "relay":
		return "随附内核已不支持 relay 组。已保留原文，可在节点上配置 dialer-proxy 后预览。"
	}
	return "此组类型的支持情况未知，已保留原文，请核对内核兼容性。"
}

func source(g *section) string {
	var sources []string
	for _, u := range g.Use {
		sources = append(sources, u.Name)
	}
	if g.IncludeAll || g.IncludeAllProviders {
		sources = append(sources, "全部提供方")
	}
	if g.IncludeAll || g.IncludeAllProxies {
		sources = append(sources, "全部节点")
	}
	if len(sources) == 0 {
		return ""
	}
	return "    组来源  " + strings.Join(sources, "、")
}
