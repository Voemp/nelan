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
	showAuth, showText := ui.NewSignal(src.Authorization != ""), ui.NewSignal(false)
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
			kit.IconButton(kit.IconTrash, "移除来源", kit.WithKey("sub-remove"), kit.WithVariant(kit.ButtonDangerOutline), kit.WithSize(kit.SizeSM), kit.WithDisabled(p.working), kit.WithOnClick(func() { confirm.Set(true) }))
		}
	})
	ui.Show(confirm, func() {
		ui.Text("移除“" + src.Name + "”及其凭据？").Style(kit.TextSection)
		ui.Text("当前 YAML 中的节点会保留，今后不再从这个来源更新。已记录的处理历史仍可查看。").Style(kit.TextMuted)
		ui.Row().Style(bar).Children(func() {
			p.button("取消", "sub-remove-cancel", kit.ButtonSecondary, func() { confirm.Set(false) })
			p.button("确认移除", "sub-remove-confirm", kit.ButtonDanger, func() {
				run(p, "正在移除", func(context.Context) (*sub.Catalog, error) { return p.lib.DeleteSource(c.Revision, id) }, p.home)
			})
		})
	}, func() {
		ui.ScrollView().Style(flex).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(14), s.Padding(2, 8, 16, 2)).Children(func() {
				kit.Tabs(choice, func() []kit.TabItem {
					return []kit.TabItem{{ID: "url", Label: "订阅地址"}, {ID: "text", Label: "粘贴内容"}}
				}, kit.WithTabSize(kit.SizeSM), kit.WithKey("sub-input-kind"), kit.WithStyle(s.AlignSelf(s.Start)))
				field(name, "sub-name", "来源名称", "留空自动命名")
				ui.Show(func() bool { return choice.Get() == "url" }, func() {
					field(url, "sub-url", "订阅链接", "https://…", kit.WithPassword(true))
					kit.Checkbox(showAuth, "使用 Authorization 请求头", "sub-auth-toggle")
					ui.Show(showAuth, func() { field(auth, "sub-auth", "请求认证", "例如 Bearer …", kit.WithPassword(true)) })
				}, func() {
					ui.Row().Style(bar).Children(func() {
						p.button("从剪贴板粘贴", "sub-paste", kit.ButtonSoftAccent, func() {
							v := p.c.Clipboard().Text()
							if strings.TrimSpace(v) == "" {
								p.problem.Set("剪贴板中没有文本")
								return
							}
							p.problem.Set("")
							text.Set(v)
						})
						ui.Text(func() string {
							if text.Get() == "" {
								return "支持完整 YAML、节点列表或 Base64 链接"
							}
							return fmt.Sprintf("已输入 %d 字节", len(text.Get()))
						}).Style(kit.TextCaption, fill, line)
					})
					kit.Checkbox(showText, "显示并编辑内容（可能包含认证信息）", "sub-show-text")
					ui.Show(showText, func() { area(text, "sub-text", "订阅内容", "在这里粘贴 YAML 或节点链接", 132) })
				})
				ui.Row().Style(bar).Children(func() {
					kit.Icon(kit.IconShield, 16, kit.Tokens.AccentFg)
					ui.Text("来源和认证保存在本机凭据存储中。节点凭据会进入待审阅的 YAML。").Style(kit.TextCaption, fill)
				})
				ui.Divider()
				kit.Checkbox(advanced, "筛选、重命名与分组", "sub-advanced")
				ui.Show(advanced, func() {
					field(groups, "sub-groups", "目标组", "用逗号分隔。留空沿用已有组成员")
					field(before, "sub-before", "新增节点插入位置", "填写要排在其前面的节点名称，留空追加到末尾")
					ui.Text("不存在的组会新建为手动选择组。已有组保留类型，新成员优先插在指定节点前。").Style(kit.TextCaption)
					p.pipeline(script)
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
			ui.Text("送审前不会更改当前配置。").Style(kit.TextCaption, fill, line)
			p.button("仅保存来源", "sub-save", kit.ButtonSecondary, func() { save(false) })
			p.button("保存并预览", "sub-save-preview", kit.ButtonPrimary, func() { save(true) })
		})
	})
}

func (p *page) pipeline(script *ui.Signal[string]) {
	presets := []string{"清理标签", "保留匹配", "排除匹配", "重命名", "去重", "按名称升序", "按名称降序", "字段映射", "条件赋值"}
	examples := map[string]string{
		"清理标签": "clean", "保留匹配": "keep .+", "排除匹配": "drop 到期|剩余流量",
		"重命名": "rename ^旧名称 => 新名称", "去重": "dedupe", "按名称升序": "sort asc",
		"按名称降序": "sort desc", "字段映射": "map host => server", "条件赋值": "when ^指定线路 : set udp=true",
	}
	selected := ui.NewSignal(presets[0])
	ui.Row().Style(bar).Children(func() {
		ui.Text("处理脚本").Style(kit.TextSection, fill)
		kit.Select(selected, presets, kit.WithSelectSize(kit.SizeSM), kit.WithSelectWidth(122), kit.WithKey("sub-step"), kit.WithAriaLabel("处理指令"))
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
