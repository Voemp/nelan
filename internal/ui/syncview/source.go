package syncview

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/configsync"
	"nelan/internal/ui/kit"
)

const (
	singleGroup  = "proxy-groups/"
	customModule = "other/"
)

var scopes = []string{"", "rules", "rule-providers", "proxy-groups", singleGroup, "proxies", "proxy-providers", "dns", "tun", customModule}

func initialScope(module string) (scope, custom, group string) {
	if name, ok := strings.CutPrefix(module, singleGroup); ok {
		return singleGroup, "", name
	}
	if slices.Contains(scopes, module) {
		return module, "", ""
	}
	return customModule, module, ""
}

func scopeLabel(scope string) string {
	switch scope {
	case "":
		return "整份 YAML"
	case singleGroup:
		return "单个策略组"
	case customModule:
		return "其他顶层模块"
	}
	if name, ok := strings.CutPrefix(scope, singleGroup); ok {
		return "策略组 · " + name
	}
	return scope
}

func (p *page) module() (string, error) {
	switch scope := p.scope.Peek(); scope {
	case singleGroup:
		if name := strings.TrimSpace(p.group.Peek()); name != "" {
			return configsync.GroupModule(name), nil
		}
		return "", errors.New("请填写策略组名称")
	case customModule:
		if name := strings.TrimSpace(p.custom.Peek()); name != "" && !strings.ContainsAny(name, "/\r\n") {
			return name, nil
		}
		return "", errors.New("请填写 YAML 顶层键名")
	default:
		return scope, nil
	}
}

var (
	fill    = s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	flex    = s.Of(s.Grow(1), s.MinWidth(0), s.Basis(0))
	row     = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.NoShrink(true))
	toolbar = s.Of(row, s.Padding(12, 20), s.Wrap(true))
)

func (p *page) button(label, key string, variant kit.ButtonVariant, click func(), extra ...kit.ButtonOption) {
	options := []kit.ButtonOption{kit.WithSize(kit.SizeSM), kit.WithKey("sync-" + key), kit.WithVariant(variant), kit.WithOnClick(click), kit.WithDisabled(p.working)}
	kit.Button(label, append(options, extra...)...)
}

func (p *page) render() {
	ui.Column().Style(fill, s.Height(s.Fill), s.Overflow(s.Clip), s.Background(kit.Tokens.CardBg)).Key("sync-page").Children(func() {
		ui.Row().Style(toolbar).Children(func() {
			if p.opts.Back != nil {
				p.button("返回规则", "back", kit.ButtonGhost, p.opts.Back, kit.WithIcon(kit.IconCode), kit.WithDisabled(false))
			}
			ui.Text("上游差异").Style(kit.TextTitle, flex, s.SingleLine(true))
			ui.Show(p.working, func() {
				kit.Spinner(14, kit.Tokens.Accent)
				ui.Text(p.busy).Style(kit.TextCaption)
			})
		})
		ui.Divider()
		ui.DynamicOn(p.notice.Get, func(n message) {
			if n.text == "" {
				return
			}
			bg, fg := kit.Tokens.SuccessSoft, kit.Tokens.Success
			if n.failed {
				bg, fg = kit.Tokens.DangerSoft, kit.Tokens.Danger
			}
			ui.Row().Style(row, s.Padding(8, 20), s.Background(bg)).Children(func() {
				ui.Text(n.text).Style(kit.TextBody, s.TextColor(fg), flex, s.MaxLines(3))
				kit.IconButton(kit.IconClose, "关闭提示", kit.WithSize(kit.SizeSM), kit.WithOnClick(func() { p.info("") }))
			})
		})
		ui.DynamicOn(p.view.Get, func(v screen) {
			switch {
			case v.upload != nil:
				p.approval(v.upload)
			case v.preview != nil:
				p.review(v.diff, v.preview)
			case v.diff != nil:
				p.differences(v.diff)
			default:
				p.sources()
			}
		})
	})
}

func (p *page) sources() {
	ui.Row().Style(toolbar).Children(func() {
		kit.Tabs(p.tab, func() []kit.TabItem {
			busy := p.working()
			items := []kit.TabItem{{ID: "github", Label: "GitHub 私有仓库", Disabled: busy}, {ID: "paste", Label: "YAML 覆写", Disabled: busy}}
			if p.opts.Incoming != nil {
				items = append(items, kit.TabItem{ID: "device", Label: "授权设备", Disabled: busy})
			}
			return items
		}, kit.WithKey("sync-source"), kit.WithTabSize(kit.SizeSM), kit.WithAriaLabel("同步来源"))
		ui.Box().Style(flex)
		ui.Text("仅手动同步").Style(kit.TextCaption)
	})
	ui.ScrollView().Style(fill).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 20, 20, 20), s.Gap(16)).Children(func() {
			ui.Row().Style(row, s.Wrap(true)).Children(func() {
				ui.Text("跟踪范围").Style(kit.TextSection)
				kit.Select(p.scope, scopes, kit.WithSelectFormat(func(id string) (string, string) { return scopeLabel(id), "" }),
					kit.WithSelectWidth(184), kit.WithSelectSize(kit.SizeSM), kit.WithDisabled(p.working), kit.WithAriaLabel("选择跟踪范围"), kit.WithKey("sync-scope"))
				ui.DynamicOn(p.scope.Get, func(scope string) {
					switch scope {
					case singleGroup:
						p.field(p.group, "策略组名称", "group", "文件中的完整组名", false)
					case customModule:
						p.field(p.custom, "模块名称", "custom", "例如 listeners", false)
					default:
						info := "比较整份文件，可逐项选择"
						if scope != "" {
							info = "仅跟踪 " + scope + "，其他模块保持本地内容"
						}
						ui.Text(info).Style(kit.TextCaption, s.Grow(1), s.MinWidth(100))
					}
				})
			})
			ui.Divider()
			ui.DynamicOn(p.tab.Get, func(tab string) {
				switch tab {
				case "device":
					if in := p.opts.Incoming; in != nil {
						ui.Row().Style(row).Children(func() {
							kit.Icon(kit.IconServer, 18, kit.Tokens.AccentFg)
							ui.Text(in.Name).Style(kit.TextSection, flex, s.SingleLine(true))
							ui.Text(fmt.Sprintf("%d 字节", len(in.Raw))).Style(kit.TextCaption)
						})
						ui.Text("使用设备页已获准下载的 YAML。仅比较此副本，不连接对方设备或传送本机身份。").Style(kit.TextMuted)
					}
				case "paste":
					p.field(p.pasteName, "覆写来源名称", "paste-name", "每次比较同一份覆写时使用相同名称", false)
					ui.Text("复制上游 YAML 后点击下方按钮。仅在点击时读取剪贴板，不执行脚本。").Style(kit.TextMuted)
					ui.Divider()
					ui.Row().Style(row, s.Wrap(true)).Children(func() {
						ui.Text("离线示例仅比较 rules 中两处策略与一次顺序调整，不读取剪贴板或仓库。").Style(kit.TextMuted, flex)
						p.button("比较示例规则", "example", kit.ButtonSoftAccent, p.example)
					})
				default:
					p.githubForm()
				}
			})
		})
	})
	ui.Divider()
	ui.Row().Style(toolbar).Children(func() {
		ui.Text("拉取只比较差异，应用需另行审阅。").Style(kit.TextCaption, flex, s.MaxLines(2))
		ui.DynamicOn(p.tab.Get, func(tab string) {
			switch tab {
			case "github":
				p.button("准备上传", "prepare", kit.ButtonSecondary, p.prepare)
				p.button("拉取并比较", "pull", kit.ButtonPrimary, p.compare, kit.WithIcon(kit.IconDownload))
			case "device":
				p.button("比较设备配置", "compare-device", kit.ButtonPrimary, p.compare)
			case "paste":
				p.button("读取剪贴板并比较", "compare-paste", kit.ButtonPrimary, p.compare)
			}
		})
	})
}

func (p *page) field(val *ui.Signal[string], label, key, hint string, secret bool) {
	ui.Column().Style(s.Grow(1), s.MinWidth(150), s.Basis(0)).Children(func() {
		kit.TextField(val, kit.WithInputSize(kit.SizeSM), kit.WithLabel(label), kit.WithPlaceholder(hint), kit.WithPassword(secret),
			kit.WithDisabled(p.working), kit.WithFullWidth(), kit.WithKey("sync-"+key), kit.WithAriaLabel(label))
	})
}

func (p *page) githubForm() {
	ui.Row().Style(row, s.Wrap(true)).Children(func() {
		p.field(p.repo, "私有仓库", "repo", "owner/repo", false)
		p.field(p.branch, "分支", "branch", "main", false)
		p.field(p.file, "文件路径", "path", "目录/config.yaml", false)
	})
	ui.Row().Style(row, s.Align(s.End), s.Wrap(true)).Children(func() {
		p.field(p.token, "GitHub 授权令牌", "token", "留空使用此仓库已保存的令牌", true)
		p.button("保存授权", "save-token", kit.ButtonSoftAccent, func() { p.saveCredential("token") })
		p.button("移除令牌", "remove-token", kit.ButtonGhost, func() { p.saveCredential("remove") })
	})
	ui.Text("令牌只保存在本机凭据库。拉取需仓库内容读取权限，上传另需写入权限。").Style(kit.TextCaption)
	ui.Divider()
	ui.Row().Style(row, s.Wrap(true)).Children(func() {
		kit.Icon(kit.IconShield, 16, kit.Tokens.AccentFg)
		ui.Text("备份保护").Style(kit.TextSection, flex)
		kit.Checkbox(p.encrypted, "上传时加密", "sync-encrypted").Disabled(p.working)
	})
	ui.Row().Style(row, s.Align(s.End), s.Wrap(true)).Children(func() {
		p.field(p.key, "文件备份密钥", "key", "生成新密钥或粘贴原密钥，再保存", true)
		p.button("生成密钥", "generate", kit.ButtonSecondary, func() {
			p.key.Set(configsync.NewBackupKey())
			p.info("请先安全另存此密钥，再点击保存。其他设备恢复备份时也需要它。")
		})
		p.button("保存密钥", "save-key", kit.ButtonSoftAccent, func() { p.saveCredential("key") })
	})
	ui.Text("密钥按仓库、分支和文件保存。更换前请另存旧密钥，否则历史加密备份将无法恢复。").Style(kit.TextCaption)
	ui.Text("配置可能包含节点密码、订阅地址和注释。明文会进入 Git 历史，改为加密也不会清除旧版本。").Style(kit.TextBody, s.TextColor(kit.Tokens.Warning))
}

func (p *page) approval(u *configsync.Upload) {
	ui.ScrollView().Style(fill).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(22), s.Gap(14)).Children(func() {
			ui.Text("确认这一次上传").Style(kit.TextTitle)
			ui.Text(u.Target().String()).Style(kit.TextBody)
			action := "替换现有文件"
			if u.CreatesFile() {
				action = "创建新文件"
			}
			ui.Text(fmt.Sprintf("%s · %s · %d 字节", scopeLabel(u.Module()), action, u.Size())).Style(kit.TextSection)
			if u.Encrypted() {
				ui.Text("将上传 AES-256-GCM 加密备份。请确认你已另存密钥。仓库仍会保留文件名与提交历史。").Style(kit.TextBody)
			} else {
				ui.Text("将上传明文 YAML。仓库读者可以查看节点密码、订阅地址及注释。删除文件无法清除 Git 历史。").Style(kit.TextSection, s.TextColor(kit.Tokens.Danger))
			}
			ui.Divider()
			ui.Text("仅上传所列范围。GitHub 令牌、备份密钥、应用会话与设备授权不会附加到文件中。").Style(kit.TextMuted)
			ui.Text("本次上传不会应用配置，也不会更新本机基线。").Style(kit.TextMuted)
		})
	})
	ui.Divider()
	ui.Row().Style(toolbar, s.Justify(s.End)).Children(func() {
		p.button("取消", "cancel-upload", kit.ButtonSecondary, func() { p.show(screen{}) })
		label, variant := "批准上传加密备份", kit.ButtonPrimary
		if !u.Encrypted() {
			label, variant = "批准上传明文", kit.ButtonDanger
		}
		p.button(label, "approve", variant, func() { p.approve(u) })
	})
}
