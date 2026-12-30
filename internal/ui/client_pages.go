package workspace

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/internal/ui/assistview"
	"nelan/internal/ui/devices"
	"nelan/internal/ui/kit"
	"nelan/internal/ui/reviewview"
	"nelan/internal/ui/subscriptions"
	"nelan/internal/ui/syncview"
)

func (v *clientView) page(page PageID) {
	ui.Show(func() bool { return v.working.Get() != "" }, func() {
		ui.Row().Style(clientRow, s.Padding(10, 18), s.Background(kit.Tokens.AccentSoft)).Children(func() {
			kit.Spinner(14, kit.Tokens.AccentFg)
			ui.Text(v.working).Style(kit.TextBody, s.TextColor(kit.Tokens.AccentFg))
		})
	})
	if page != PageReview {
		ui.Show(func() bool { return v.review.Get() != nil }, func() {
			ui.Row().Style(clientRow, s.Padding(5, 18), s.Background(kit.Tokens.WarningSoft)).Children(func() {
				ui.Text(func() string {
					if r := v.review.Get(); r != nil {
						return "待审阅 · " + r.Source
					}
					return ""
				}).Style(kit.TextBody, s.Grow(1), clipLabel)
				action("继续审阅", "resume-review", kit.ButtonSecondary, func() { v.navigate(PageReview) })
			})
		})
	}
	if page != PageReview && page != PageTopology {
		ui.Show(func() bool { return v.state.Get().Change.Revision != 0 }, func() {
			ui.Row().Style(clientRow, s.Padding(4, 18), s.Background(kit.Tokens.AccentSoft)).Children(func() {
				ui.Text(func() string { x := v.state.Get().Change; return x.Title + "  ·  " + x.Before + " → " + x.After }).Style(kit.TextBody, s.TextColor(kit.Tokens.AccentFg), s.Grow(1), clipLabel)
				action("定位", "change-locate", kit.ButtonGhost, func() { v.locatePath(v.state.Peek().Change.Path, true) })
				action("撤销切换", "change-undo", kit.ButtonSoftAccent, v.undo, kit.WithDisabled(v.busy))
			})
		})
	}
	panel := ui.Column().Key("page-"+string(page)).Style(fillPane, s.Overflow(s.Clip))
	for _, d := range destinations {
		if page == d.page {
			panel.Label(d.name)
		}
	}
	if page == PageSettings {
		panel.Label("设置")
	}
	panel.Children(func() {
		switch page {
		case PageHome:
			v.home()
		case PageStart:
			v.welcome()
		case PageProxies:
			v.proxies.Page()
		case PageConnections:
			v.list.Page()
		case PageRules:
			ui.Show(func() bool { return v.doc.Get() != nil }, v.rulesPage, func() { v.emptyConfig("规则") })
		case PageSubscriptions:
			v.padded(func() {
				subscriptions.Page(subscriptions.Options{Dir: v.Dir, Secrets: v.Secrets, Current: v.raw, Preview: v.preview})
			})
		case PageDevices:
			v.devicesPage()
		case PageDiagnostics:
			v.diagnostics()
		case PageEditor:
			ui.Row().Style(clientRow, s.Padding(10, 16, 6), s.Wrap(true)).Children(func() {
				ui.Text("配置编辑器").Style(kit.TextHeading, s.Grow(1))
				action("导入 YAML", "editor-import", kit.ButtonSecondary, v.pick)
				action("上游差异", "editor-sync", kit.ButtonSecondary, func() { v.incoming = nil; v.syncModule = ""; v.navigate(PageSync) })
				action("历史版本", "editor-history", kit.ButtonSecondary, v.showHistory, kit.WithIcon(kit.IconHistory))
			})
			ui.Column().Style(fillPane, s.Padding(6, 16, 16)).Children(v.editor.Expanded)
		case PageReview:
			ui.DynamicOn(v.review.Get, func(r *client.Review) {
				if r == nil {
					return
				}
				reviewview.Page(reviewview.Options{Review: r, Dir: v.Dir, Busy: v.busy, Apply: v.approve, Cancel: v.cancelReview,
					Partial: v.partial, Edit: v.editReview, RemoveControllers: v.removeControllers,
					Locate: func(line int) {
						if v.editor.Text() == string(r.Next.Raw) {
							v.expandEditor(true)
							v.editor.Locate(line)
						} else {
							for _, h := range r.Diff.Hunks {
								for _, l := range h.Lines {
									if l.NewLine == line {
										v.ask(fmt.Sprintf("候选配置 · 第 %d 行", line), l.Text+"\n可将候选载入编辑器查看完整上下文，生效文件保持不变。", "载入草稿", v.editReview)
										return
									}
								}
							}
							v.editReview()
						}
					},
				})
			})
		case PageHistory:
			reviewview.History(reviewview.HistoryOptions{Items: v.revisions, Current: client.Version(v.doc.Peek()), Back: func() { v.navigate(PageEditor) }, Preview: v.rollback})
		case PageSync:
			v.padded(func() {
				syncview.Page(syncview.Options{Dir: v.Dir, Secrets: v.Secrets, Current: v.raw, Preview: v.preview, Incoming: v.incoming, Module: v.syncModule, Locate: v.locateLine,
					Back: func() {
						if v.incoming != nil {
							v.navigate(PageDevices)
						} else if v.syncModule == "" {
							v.navigate(PageEditor)
						} else {
							v.navigate(PageRules)
						}
					}})
			})
		case PageAssist:
			ui.Row().Style(clientRow, s.Padding(10, 18, 0)).Children(func() {
				action("返回诊断", "back-diagnosis", kit.ButtonGhost, func() { v.navigate(PageDiagnostics) })
				ui.Text("仅共享手动批准的脱敏快照").Style(kit.TextCaption)
			})
			v.padded(func() { assistview.Page(&v.assist, v.selectedEvidence) })
		case PageTopology:
			v.graph(true)
		case PageSettings:
			v.w.renderSettingsPage()
		case PageAccess, PageApps, PageOverride, PageLogs:
			v.accessPage(page)
		}
	})
}

func (v *clientView) padded(fn func()) {
	ui.Column().Style(fillPane, s.Padding(16, 20)).Children(fn)
}
func (v *clientView) emptyConfig(name string) {
	kit.EmptyState(kit.IconCode, "还没有可用的"+name, "先导入现有 YAML，或从订阅建立一份本地配置。", func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			action("导入 YAML", "empty-import", kit.ButtonPrimary, v.pick)
			action("添加订阅", "empty-subscribe", kit.ButtonSecondary, func() { v.navigate(PageSubscriptions) })
		})
	})
}

func (v *clientView) devicesPage() {
	v.networkRecoveryBanner()
	recovering := func() bool { return v.state.Get().TerminalRecovery != 0 }
	ui.Show(recovering, func() {
		ui.Row().Style(clientRow, s.Background(kit.Tokens.WarningSoft), s.Padding(10, 16), s.Wrap(true)).Children(func() {
			kit.Icon(kit.IconAlert, 18, kit.Tokens.Warning)
			ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(3)).Children(func() {
				ui.Text("发往本机代理入口的请求已阻断").Style(kit.TextSection)
				ui.Text(func() string { return v.state.Get().Problem }).Style(kit.TextCaption, s.Width(s.Fill))
			})
			action("重试解除接管", "terminal-retry-release", kit.ButtonSecondary, v.confirmTerminalRelease, kit.WithDisabled(v.busy))
		})
	})
	if v.Mesh == nil {
		kit.EmptyState(kit.IconDevices, "设备服务不可用", cmp.Or(v.DeviceError, "请检查本机存储与授权状态。"), nil)
		return
	}
	devices.Page(devices.Options{Service: v.Mesh, Reveal: v.deviceReveal, Notification: v.deviceNotification, TerminalRecovery: recovering, NetworkRecovery: v.networkPending, Takeover: func(ctx context.Context, on bool) error {
		if v.Takeover == nil {
			return device.ErrTakeover
		}
		err := v.Takeover(ctx, on)
		v.post(v.update)
		return err
	}, OnConfig: func(n device.Node, raw []byte) {
		v.incoming = &syncview.Incoming{ID: n.ID, Name: n.Name, Raw: raw}
		v.syncModule = ""
		v.navigate(PageSync)
	}, OnDiagnostics: func(n device.Node, b []byte) {
		var report struct {
			Running, Tunnel, SystemProxy, Attention *bool
			Recovery                                bool
		}
		if json.Unmarshal(b, &report) != nil || report.Running == nil || report.Tunnel == nil || report.SystemProxy == nil || report.Attention == nil {
			kit.ToastWarning(v.c, "设备诊断摘要不可读")
			return
		}
		running := "内核已停止"
		if *report.Running {
			running = "内核运行中"
		}
		mode := "本机系统入口均关闭"
		if report.Recovery {
			mode = "主机网络待恢复 · 接管状态未确认"
		} else if *report.Tunnel {
			mode = "本机 TUN 已启用"
		} else if *report.SystemProxy {
			mode = "系统代理已启用"
		}
		if *report.Attention && !report.Recovery {
			mode += " · 有待处理问题"
		}
		v.ask(n.Name+" · 设备摘要", running+"\n"+mode+"\n授权摘要只反映对方设备上报的状态。请在会话记录中核对此次转发。", "知道了", func() {})
	}})
}

func (v *clientView) confirmTerminalRelease() {
	recovery := v.state.Peek().TerminalRecovery
	v.ask("解除本机系统代理接管", "将重试还原系统代理设置。成功后，原先受阻断的应用可能通过本机网络直连，远程设备的分流规则不会生效，受保护的目标可能无法访问。还原失败时，本机代理入口会继续阻断请求。", "确认解除接管", func() {
		v.do("正在还原系统代理", func(ctx context.Context) error {
			return v.Manager.RetryTerminalRelease(ctx, recovery)
		}, func() { kit.ToastSuccess(v.c, "已还原系统代理设置") })
	})
}

func (v *clientView) settings() {
	v.networkRecoveryBanner()
	kit.Card(func() {
		ui.Text("外观与配置").Style(kit.TextTitle)
		ui.Row().Style(clientRow, s.Wrap(true)).Children(func() {
			ui.Text("主题").Style(kit.TextBody, s.Grow(1))
			for _, option := range []struct{ key, label string }{{"", "跟随系统"}, {"light", "浅色"}, {"dark", "深色"}} {
				ui.ButtonBase().Key("theme-" + option.key).Label(option.label).Checked(func() bool { return v.theme.Get() == option.key }).
					BaseStyle(filterPillBaseStyle).OnClick(func() {
					v.theme.Set(option.key)
					if v.SetTheme != nil {
						v.SetTheme(option.key)
					}
					v.appearance()
				}).Children(func() { ui.Text(option.label).Style(clipLabel) })
			}
		})
		ui.Divider()
		ui.Row().Style(clientRow, s.Wrap(true)).Children(func() {
			ui.Text("本机配置").Style(kit.TextSection, s.Grow(1))
			action("导入 YAML", "settings-import", kit.ButtonSecondary, v.pick)
			action("历史版本", "settings-history", kit.ButtonSecondary, v.showHistory)
			action("上游差异", "settings-sync", kit.ButtonSecondary, func() { v.incoming = nil; v.syncModule = ""; v.navigate(PageSync) })
		})
		ui.Text(func() string { return "配置目录  ·  " + v.Manager.Dir() }).Style(kit.TextCaption, s.Width(s.Fill))
		ui.Text("外部规则与本地证书等依赖请放在配置目录下的 resources 文件夹。").Style(kit.TextCaption, s.Width(s.Fill))
		ui.Show(func() bool { return v.state.Get().DiskChanged || v.doc.Get() != nil }, func() {
			action("检查磁盘版本", "settings-disk", kit.ButtonGhost, v.disk)
		})
	}, s.Width(s.Fill), s.Gap(12))
	kit.Card(func() {
		ui.Text("扩展与隐私").Style(kit.TextTitle)
		ui.Row().Style(clientRow).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text("安全接入").Style(kit.TextSection)
				ui.Text("aTrust、EasyConnect 及按资源分流").Style(kit.TextCaption)
			})
			ui.Show(v.enabled, func() {
				action("管理接入点", "manage-access", kit.ButtonSoftAccent, func() { v.navigate(PageAccess) })
			})
			kit.ControlledSwitch(v.enabled.Get, v.busy, v.confirmAccess, "", "plugin-enabled", kit.WithAriaLabel("启用安全接入"))
		})
		ui.Divider()
		ui.Row().Style(clientRow).Children(func() {
			ui.Text("AI 只读诊断").Style(kit.TextBody, s.Grow(1))
			action("MCP 与诊断授权", "settings-assist", kit.ButtonSecondary, func() { v.navigate(PageAssist) })
			action("日志", "settings-logs", kit.ButtonSecondary, func() { v.navigate(PageLogs) })
		})
	}, s.Width(s.Fill), s.Gap(12))
}

func (v *clientView) confirmAccess() {
	if !v.enabled.Peek() {
		v.ask("启用安全接入", "启用后可添加 aTrust 或 EasyConnect 接入点。登录与写入代理配置分别操作，设备授权默认关闭。", "启用", func() { v.setAccess(true) })
		return
	}
	st := v.access.Peek()
	v.ask("停用安全接入", fmt.Sprintf("将关闭网关会话并撤销正在转发的安全接入流量。当前有 %d 条转发规则、%d 条阻断规则。如有引用，先审阅阻断替换方案。只保护实际接管的流量。", st.Forwarded, st.Blocked), "检查并停用", func() { v.accessDraft(true) })
}

func (v *clientView) accessPage(page PageID) {
	w := v.w
	if page == PageLogs && !v.enabled.Peek() {
		w.renderLogsPage()
		return
	}
	ui.Show(v.enabled, func() {
		ui.Row().Style(clientRow, s.Padding(10, 16), s.Wrap(true)).Children(func() {
			for _, p := range []struct {
				page  PageID
				title string
			}{{PageAccess, "安全接入"}, {PageApps, "应用"}, {PageOverride, "覆写"}, {PageLogs, "日志"}} {
				variant := kit.ButtonGhost
				if page == p.page {
					variant = kit.ButtonSoftAccent
				}
				action(p.title, "nav-"+string(p.page), variant, func() { v.navigate(p.page) })
			}
			ui.Box().Style(s.Grow(1))
			ui.Show(func() bool { return v.doc.Get() != nil }, func() {
				action("预览资源规则", "access-candidate", kit.ButtonSecondary, func() { v.accessDraft(false) }, kit.WithDisabled(v.busy))
			})
		})
		ui.Divider()
		ui.Column().Style(fillPane).Children(func() {
			switch page {
			case PageApps:
				w.renderAppsPage()
			case PageOverride:
				w.renderOverridePage()
			case PageLogs:
				w.renderLogsPage()
			default:
				w.renderHomePage()
			}
		})
	}, func() {
		kit.EmptyState(kit.IconShield, "独立使用安全接入", strings.Join([]string{"添加 aTrust 或 EasyConnect 接入点。", "无需订阅或本机代理配置。"}, ""), func() {
			action("启用安全接入", "enable-access", kit.ButtonPrimary, v.confirmAccess)
		})
	})
}
