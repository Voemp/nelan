package subscriptions

import (
	"context"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sub "nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

func field(v *ui.Signal[string], key, label, placeholder string, opts ...kit.InputOption) {
	args := []kit.InputOption{kit.WithKey(key), kit.WithLabel(label), kit.WithPlaceholder(placeholder), kit.WithFullWidth()}
	kit.TextField(v, append(args, opts...)...)
}

func area(v *ui.Signal[string], key, label, placeholder string, height float32) {
	ui.TextArea(v).Placeholder(placeholder).Label(label).Key(key).Style(
		s.Width(s.Fill), s.Height(height), s.NoShrink(true), s.Padding(10, 12),
		s.Background(kit.Tokens.ControlBg), s.TextColor(kit.Tokens.TextPrimary),
		s.FontSize(13), s.BorderColor(kit.Tokens.Border), s.BorderWidth(1), s.Radius(9),
		s.Focused(s.BorderColor(kit.Tokens.Accent)))
}

func (p *page) editor(c *sub.Catalog, id string) {
	var src sub.Source
	title := "添加订阅"
	for _, item := range c.Sources {
		if item.ID == id {
			src = item
			title = "编辑订阅"
			break
		}
	}
	name, url, auth := ui.NewSignal(src.Name), ui.NewSignal(src.URL), ui.NewSignal(src.Authorization)
	text, script := ui.NewSignal(src.Text), ui.NewSignal(src.Pipeline)
	groups, before := ui.NewSignal(strings.Join(src.Groups, "，")), ui.NewSignal(src.Before)
	showAuth := ui.NewSignal(src.Authorization != "")
	advanced := ui.NewSignal(src.Pipeline != "" || len(src.Groups) > 0 || src.Before != "")
	confirm := ui.NewSignal(false)
	kind := "url"
	if src.Text != "" {
		kind = "text"
	}
	choice := ui.NewSignal(kind)
	var back func()
	if len(c.Sources) > 0 {
		back = func() { p.home(c) }
	}
	p.header(title, back, func() {
		if id != "" {
			p.iconButton(kit.IconTrash, "移除来源", "sub-remove", kit.ButtonDangerOutline, func() { confirm.Set(true) })
		} else if len(c.Sources) == 0 && len(c.History) > 0 {
			p.historyButton()
		}
	})
	ui.Show(confirm, func() {
		ui.ScrollView().Style(flex, s.Gap(10)).Children(func() {
			ui.Text("移除“"+src.Name+"”及其凭据？").Style(kit.TextSection, s.Width(s.Fill), s.NoShrink(true))
			ui.Text("当前 YAML 中的节点会保留，今后不再从这个来源更新。已记录的处理历史仍可查看。").Style(kit.TextMuted, s.Width(s.Fill), s.NoShrink(true))
		})
		ui.Row().Style(bar).Children(func() {
			p.button("取消", "sub-remove-cancel", kit.ButtonSecondary, func() { confirm.Set(false) })
			p.button("确认移除", "sub-remove-confirm", kit.ButtonDanger, func() {
				run(p, "正在移除", func(context.Context) (*sub.Catalog, error) { return p.lib.DeleteSource(c.Revision, id) }, p.home)
			})
		})
	}, func() {
		ui.ScrollView().Style(flex).Label("订阅表单").Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(14), s.When(p.compact, s.Gap(8)), s.Padding(2, 8, 16, 2)).Children(func() {
				ui.DynamicOn(p.compact, func(compact bool) {
					opts := []kit.TabsOption{kit.WithTabSize(kit.SizeSM), kit.WithKey("sub-input-kind"), kit.WithStyle(s.AlignSelf(s.Start))}
					if compact {
						opts = append(opts, kit.WithFullWidth(), kit.WithTabSize(kit.SizeMD))
					}
					kit.Tabs(choice, func() []kit.TabItem {
						return []kit.TabItem{{ID: "url", Label: "订阅地址"}, {ID: "text", Label: "粘贴内容"}}
					}, opts...)
				})
				field(name, "sub-name", "来源名称", "留空自动命名")
				ui.Show(func() bool { return choice.Get() == "url" }, func() {
					// A newly pasted link always starts hidden, even if the user
					// had revealed the previous link to check it.
					pastes := ui.NewSignal(0)
					ui.DynamicOn(pastes.Get, func(int) {
						field(url, "sub-url", "订阅链接", "https://…", kit.WithPassword(true))
					})
					ui.Show(p.compact, func() {
						ui.Row().Style(bar).Children(func() {
							p.checkbox(showAuth, "使用请求认证", "sub-auth-toggle")
							ui.Box().Style(fill)
							p.button("粘贴链接", "sub-paste-url", kit.ButtonSoftAccent, func() {
								if v := strings.TrimSpace(p.clipboard()); v != "" {
									if strings.ContainsAny(v, "\r\n") {
										p.problem.Set("链接只能有一行。导入节点或 YAML 请切换到“粘贴内容”。")
										return
									}
									url.Set(v)
									pastes.Set(pastes.Peek() + 1)
								}
							})
						})
					}, func() { p.checkbox(showAuth, "使用 Authorization 请求头", "sub-auth-toggle") })
					ui.Show(showAuth, func() { field(auth, "sub-auth", "请求认证", "例如 Bearer …", kit.WithPassword(true)) })
				}, func() {
					showText := ui.NewSignal(false)
					ui.Row().Style(bar).Children(func() {
						p.button("从剪贴板粘贴", "sub-paste", kit.ButtonSoftAccent, func() {
							if v := p.clipboard(); v != "" {
								showText.Set(false)
								text.Set(v)
							}
						})
						ui.Text(func() string {
							if text.Get() == "" {
								return "支持完整 YAML、节点列表或 Base64 链接"
							}
							return fmt.Sprintf("已输入 %d 字节", len(text.Get()))
						}).Style(kit.TextCaption, fill, s.SingleLine(p.wide))
					})
					p.checkbox(showText, "显示并编辑内容（可能包含认证信息）", "sub-show-text").Style(s.Width(s.Fill))
					ui.Show(showText, func() { area(text, "sub-text", "订阅内容", "在这里粘贴 YAML 或节点链接", 132) })
				})
				ui.Row().Style(bar).Children(func() {
					kit.Icon(kit.IconShield, 16, kit.Tokens.AccentFg)
					ui.Text("来源和认证保存在本机凭据存储中。节点凭据会进入待审阅的 YAML。").Style(kit.TextCaption, fill)
				})
				ui.Divider()
				p.checkbox(advanced, "筛选、重命名与分组", "sub-advanced")
				ui.Show(advanced, func() {
					field(groups, "sub-groups", "目标组", "逗号分隔，留空沿用已有成员")
					field(before, "sub-before", "新增节点插入位置", "节点名称，留空追加到末尾")
					ui.Text("不存在的组会新建为手动选择组。已有组保留类型，新成员优先插在指定节点前。").Style(kit.TextCaption)
					p.pipeline(script)
				})
				ui.Show(p.compact, func() {
					ui.Text("保存来源不会更改当前配置。").Style(kit.TextCaption)
				})
			})
		})
		ui.Divider()
		save := func(preview bool) {
			next := sub.Source{ID: id, Name: strings.TrimSpace(name.Peek())}
			if next.Name == "" {
				for n := 1; ; n++ {
					next.Name = fmt.Sprintf("订阅 %d", n)
					if !slices.ContainsFunc(c.Sources, func(s sub.Source) bool { return s.Name == next.Name && s.ID != id }) {
						break
					}
				}
			}
			if choice.Peek() == "url" {
				next.URL = strings.TrimSpace(url.Peek())
				if showAuth.Peek() {
					next.Authorization = strings.TrimSpace(auth.Peek())
				}
			} else {
				next.Text = text.Peek()
			}
			if advanced.Peek() {
				next.Pipeline = script.Peek()
				next.Before = strings.TrimSpace(before.Peek())
				for g := range strings.SplitSeq(strings.ReplaceAll(groups.Peek(), "，", ","), ",") {
					if group := strings.TrimSpace(g); group != "" && !slices.Contains(next.Groups, group) {
						next.Groups = append(next.Groups, group)
					}
				}
			}
			run(p, "正在保存来源", func(context.Context) (*sub.Catalog, error) {
				return p.lib.SaveSource(c.Revision, next)
			}, func(fresh *sub.Catalog) {
				p.home(fresh)
				if !preview {
					return
				}
				for _, saved := range fresh.Sources {
					if saved.Name == next.Name {
						p.prepare(fresh, []sub.Source{saved})
						break
					}
				}
			})
		}
		ui.Row().Style(bar).Children(func() {
			ui.Show(p.wide, func() { ui.Text("送审前不会更改当前配置。").Style(kit.TextCaption, fill, line) })
			p.button("仅保存来源", "sub-save", kit.ButtonSecondary, func() { save(false) }).Style(s.When(p.compact, s.Grow(1)))
			p.button("保存并预览", "sub-save-preview", kit.ButtonPrimary, func() { save(true) }).Style(s.When(p.compact, s.Grow(1)))
		})
	})
}

func (p *page) clipboard() string {
	v := p.c.Clipboard().Text()
	if strings.TrimSpace(v) == "" {
		p.problem.Set("剪贴板中没有文本")
		return ""
	}
	p.problem.Set("")
	return v
}

func (p *page) pipeline(script *ui.Signal[string]) {
	presets := []string{"清理标签", "保留匹配", "排除匹配", "重命名", "去重", "按名称升序", "按名称降序", "字段映射", "条件赋值"}
	examples := map[string]string{
		"清理标签": "clean", "保留匹配": "keep .+", "排除匹配": "drop 到期|剩余流量",
		"重命名": "rename ^旧名称 => 新名称", "去重": "dedupe", "按名称升序": "sort asc",
		"按名称降序": "sort desc", "字段映射": "map host => server", "条件赋值": "when ^指定线路 : set udp=true",
	}
	selected := ui.NewSignal(presets[0])
	ui.Show(p.compact, func() { ui.Text("处理脚本").Style(kit.TextSection) })
	ui.Row().Style(bar).Children(func() {
		ui.Show(p.wide, func() { ui.Text("处理脚本").Style(kit.TextSection, fill) })
		kit.Select(selected, presets, kit.WithSelectSize(kit.SizeSM), kit.WithSelectWidth(122), kit.WithKey("sub-step"), kit.WithAriaLabel("处理指令"),
			kit.WithStyle(s.When(p.compact, s.Grow(1), s.Height(kit.ControlHeight(kit.SizeLG)))))
		p.button("添加步骤", "sub-step-add", kit.ButtonSecondary, func() {
			prev := strings.TrimSpace(script.Peek())
			if prev != "" {
				prev += "\n"
			}
			script.Set(prev + examples[selected.Peek()])
		})
	})
	area(script, "sub-script", "处理脚本", "每行一个步骤。直接调整行序即可更改执行顺序。", 124)
	ui.Text("按行从上到下执行，最多 32 步。筛选和重命名支持正则，去重忽略名称。脚本只接触此来源的节点，不能访问网络、文件或系统命令。").Style(kit.TextCaption)
}
