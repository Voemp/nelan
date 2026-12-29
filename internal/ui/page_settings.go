package workspace

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/desktop/updater"
	"nelan/internal/platform"
	"nelan/internal/store"
	"nelan/internal/ui/kit"
)

type updateBtnPhase uint8

const (
	updatePhaseCheck updateBtnPhase = iota
	updatePhaseChecking
	updatePhaseDownload
	updatePhaseDownloading
	updatePhaseReady
	updatePhaseInstalling
)

func updateButtonPhase(st updater.State) updateBtnPhase {
	switch st.Status {
	case updater.StatusChecking:
		return updatePhaseChecking
	case updater.StatusAvailable:
		return updatePhaseDownload
	case updater.StatusDownloading:
		return updatePhaseDownloading
	case updater.StatusReady:
		return updatePhaseReady
	case updater.StatusInstalling:
		return updatePhaseInstalling
	case updater.StatusError:
		if st.Installed {
			return updatePhaseReady
		}
		if st.LatestVersion != "" {
			return updatePhaseDownload
		}
		return updatePhaseCheck
	default:
		return updatePhaseCheck
	}
}

var thanksChevronRotateTransition = ui.Animate(&ui.Transition{
	Animation: ui.Animation{Duration: kit.DurSelect, Ease: kit.EaseOut},
	Pose:      true,
})

type thanksProject struct {
	name string
	desc string
	url  string
}

var openSourceThanks = []thanksProject{
	{name: "MyGo", desc: "纯 Go 跨平台桌面 GUI 框架", url: "https://github.com/egoist/mygo"},
	{name: "zju-connect", desc: "aTrust / EasyConnect 协议与隧道底层支持", url: "https://github.com/Mythologyli/zju-connect"},
	{name: "sing-tun", desc: "跨平台 TUN 虚拟网卡实现", url: "https://github.com/SagerNet/sing-tun"},
	{name: "gVisor", desc: "用户态网络协议栈 (netstack)", url: "https://github.com/google/gvisor"},
	{name: "aTrustHub", desc: "多接入点管理与分流产品参考", url: "https://github.com/weigram/aTrustHub"},
}

func validateListenAddr(raw string) (string, string) {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		return "", "监听地址不能为空"
	}
	if strings.EqualFold(addr, "localhost") {
		return "localhost", ""
	}
	ip := net.ParseIP(addr)
	if ip == nil || !ip.IsLoopback() {
		return "", "SOCKS5 监听地址必须是回环地址（如 127.0.0.1、::1 或 localhost）"
	}
	return addr, ""
}

func validateSOCKSPort(raw string) (int, string) {
	port, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || port < 1 || port > 65535 {
		return 0, "统一入口端口必须是 1 到 65535 之间的整数"
	}
	return port, ""
}

func validateHealthInterval(raw string) (int, string) {
	interval, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || interval < store.MinHealthCheckIntervalSeconds || interval > store.MaxHealthCheckIntervalSeconds {
		return 0, fmt.Sprintf("健康检查间隔必须是 %d 到 %d 秒之间的整数", store.MinHealthCheckIntervalSeconds, store.MaxHealthCheckIntervalSeconds)
	}
	return interval, ""
}

func settingsEqual(a, b store.Settings) bool {
	return a.ListenAddress == b.ListenAddress &&
		a.SOCKSPort == b.SOCKSPort &&
		a.IsSOCKSEnabled() == b.IsSOCKSEnabled() &&
		a.HealthCheckIntervalSeconds == b.HealthCheckIntervalSeconds &&
		a.IsAutoReconnect() == b.IsAutoReconnect() &&
		a.IsNotifyOnDisconnect() == b.IsNotifyOnDisconnect() &&
		a.UpdateCheckIntervalSeconds == b.UpdateCheckIntervalSeconds &&
		a.IsNotifyOnUpdate() == b.IsNotifyOnUpdate() &&
		a.IsTrayUpdateBadge() == b.IsTrayUpdateBadge() &&
		a.IsAutoDownloadUpdates() == b.IsAutoDownloadUpdates()
}

var updateCheckIntervals = []struct {
	label   string
	seconds int
}{
	{"6 小时", 6 * 60 * 60},
	{"12 小时", 12 * 60 * 60},
	{"24 小时", 24 * 60 * 60},
	{"3 天", 3 * 24 * 60 * 60},
	{"7 天", 7 * 24 * 60 * 60},
}

var updateCheckIntervalLabels = func() []string {
	labels := make([]string, len(updateCheckIntervals))
	for i, opt := range updateCheckIntervals {
		labels[i] = opt.label
	}
	return labels
}()

func updateCheckIntervalLabel(seconds int) string {
	for _, opt := range updateCheckIntervals {
		if opt.seconds == seconds {
			return opt.label
		}
	}
	return "24 小时"
}

func updateCheckIntervalSeconds(label string) int {
	for _, opt := range updateCheckIntervals {
		if opt.label == label {
			return opt.seconds
		}
	}
	return store.DefaultUpdateCheckIntervalSeconds
}

func socksSettingsChanged(a, b store.Settings) bool {
	return a.ListenAddress != b.ListenAddress ||
		a.SOCKSPort != b.SOCKSPort ||
		a.IsSOCKSEnabled() != b.IsSOCKSEnabled()
}

func (w *workspace) renderSettingsPage() {
	c := ui.Current()
	if w.options.TriggerUpdateCheck != nil {
		w.options.TriggerUpdateCheck()
	}
	committed := w.service.Settings()

	listenAddr := ui.NewSignal(committed.ListenAddress)
	socksPort := ui.NewSignal(strconv.Itoa(committed.SOCKSPort))
	socksEnabled := ui.NewSignal(committed.IsSOCKSEnabled())
	healthInterval := ui.NewSignal(strconv.Itoa(committed.HealthCheckIntervalSeconds))
	autoReconnect := ui.NewSignal(committed.IsAutoReconnect())
	notifyOnDisconnect := ui.NewSignal(committed.IsNotifyOnDisconnect())
	updateInterval := ui.NewSignal(updateCheckIntervalLabel(committed.UpdateCheckIntervalSeconds))
	notifyOnUpdate := ui.NewSignal(committed.IsNotifyOnUpdate())
	trayUpdateBadge := ui.NewSignal(committed.IsTrayUpdateBadge())
	autoDownloadUpdates := ui.NewSignal(committed.IsAutoDownloadUpdates())

	listenAddrErr := ui.NewSignal("")
	socksPortErr := ui.NewSignal("")
	healthIntervalErr := ui.NewSignal("")

	var pendingTimer func()
	pendingDirty := false

	commitSettings := func() {
		if pendingTimer != nil {
			pendingTimer()
			pendingTimer = nil
		}
		pendingDirty = false

		next := committed

		if addr, errMsg := validateListenAddr(listenAddr.Peek()); errMsg != "" {
			listenAddrErr.Set(errMsg)
		} else {
			listenAddrErr.Set("")
			next.ListenAddress = addr
		}

		if port, errMsg := validateSOCKSPort(socksPort.Peek()); errMsg != "" {
			socksPortErr.Set(errMsg)
		} else {
			socksPortErr.Set("")
			next.SOCKSPort = port
		}

		if interval, errMsg := validateHealthInterval(healthInterval.Peek()); errMsg != "" {
			healthIntervalErr.Set(errMsg)
		} else {
			healthIntervalErr.Set("")
			next.HealthCheckIntervalSeconds = interval
		}

		next.SOCKSEnabled = store.BoolPtr(socksEnabled.Peek())
		next.AutoReconnect = store.BoolPtr(autoReconnect.Peek())
		next.NotifyOnDisconnect = store.BoolPtr(notifyOnDisconnect.Peek())
		next.UpdateCheckIntervalSeconds = updateCheckIntervalSeconds(updateInterval.Peek())
		next.NotifyOnUpdate = store.BoolPtr(notifyOnUpdate.Peek())
		next.TrayUpdateBadge = store.BoolPtr(trayUpdateBadge.Peek())
		next.AutoDownloadUpdates = store.BoolPtr(autoDownloadUpdates.Peek())

		if settingsEqual(next, committed) {
			return
		}

		prev := committed
		err := w.service.UpdateSettings(next)
		var conflict *app.UnifiedSOCKSPortConflict
		if errors.As(err, &conflict) {
			socksPortErr.Set(err.Error())
			if next.SOCKSPort != committed.SOCKSPort {
				next.SOCKSPort = committed.SOCKSPort
				if settingsEqual(next, committed) {
					return
				}
				err = w.service.UpdateSettings(next)
			}
		}
		if err != nil {
			socksEnabled.Set(committed.IsSOCKSEnabled())
			autoReconnect.Set(committed.IsAutoReconnect())
			notifyOnDisconnect.Set(committed.IsNotifyOnDisconnect())
			updateInterval.Set(updateCheckIntervalLabel(committed.UpdateCheckIntervalSeconds))
			notifyOnUpdate.Set(committed.IsNotifyOnUpdate())
			trayUpdateBadge.Set(committed.IsTrayUpdateBadge())
			autoDownloadUpdates.Set(committed.IsAutoDownloadUpdates())
			if !errors.Is(err, net.ErrClosed) {
				kit.ToastError(c, err.Error())
			}
			return
		}
		committed = w.service.Settings()

		if socksSettingsChanged(committed, prev) {
			_ = w.applySOCKSSettings(committed)
		}
	}

	type textDraft struct {
		listenAddr     string
		socksPort      string
		healthInterval string
	}

	scheduleTextCommit := func(v textDraft) {
		if strings.TrimSpace(v.listenAddr) == committed.ListenAddress &&
			strings.TrimSpace(v.socksPort) == strconv.Itoa(committed.SOCKSPort) &&
			strings.TrimSpace(v.healthInterval) == strconv.Itoa(committed.HealthCheckIntervalSeconds) {
			if pendingTimer != nil {
				pendingTimer()
				pendingTimer = nil
			}
			pendingDirty = false
			listenAddrErr.Set("")
			socksPortErr.Set("")
			healthIntervalErr.Set("")
			return
		}
		if pendingTimer != nil {
			pendingTimer()
			pendingTimer = nil
		}
		pendingDirty = true
		pendingTimer = c.After(350*time.Millisecond, func() {
			pendingTimer = nil
			commitSettings()
		})
	}

	textMounted := false
	ui.Watch(func() textDraft {
		return textDraft{
			listenAddr:     listenAddr.Get(),
			socksPort:      socksPort.Get(),
			healthInterval: healthInterval.Get(),
		}
	}, func(v, _ textDraft) {
		if !textMounted {
			textMounted = true
			return
		}
		scheduleTextCommit(v)
	})

	type discreteSettings struct {
		socksEnabled        bool
		autoReconnect       bool
		notifyOnDisconnect  bool
		updateInterval      string
		notifyOnUpdate      bool
		trayUpdateBadge     bool
		autoDownloadUpdates bool
	}

	ui.Watch(func() discreteSettings {
		return discreteSettings{
			socksEnabled:        socksEnabled.Get(),
			autoReconnect:       autoReconnect.Get(),
			notifyOnDisconnect:  notifyOnDisconnect.Get(),
			updateInterval:      updateInterval.Get(),
			notifyOnUpdate:      notifyOnUpdate.Get(),
			trayUpdateBadge:     trayUpdateBadge.Get(),
			autoDownloadUpdates: autoDownloadUpdates.Get(),
		}
	}, func(v, _ discreteSettings) {
		// Ignore the initial snapshot and a rollback after a write failure.
		if v.socksEnabled == committed.IsSOCKSEnabled() &&
			v.autoReconnect == committed.IsAutoReconnect() &&
			v.notifyOnDisconnect == committed.IsNotifyOnDisconnect() &&
			v.updateInterval == updateCheckIntervalLabel(committed.UpdateCheckIntervalSeconds) &&
			v.notifyOnUpdate == committed.IsNotifyOnUpdate() &&
			v.trayUpdateBadge == committed.IsTrayUpdateBadge() &&
			v.autoDownloadUpdates == committed.IsAutoDownloadUpdates() {
			return
		}
		commitSettings()
	})

	ui.OnCleanup(func() {
		if pendingTimer != nil {
			pendingTimer()
			pendingTimer = nil
		}
		if pendingDirty {
			commitSettings()
		}
	})

	renderSettingRow := func(title, caption string, errSig *ui.Signal[string], control func()) {
		renderRow := func() {
			ui.Row().Style(
				style.Width(style.Fill),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(16),
			).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(title).Style(kit.TextBody, style.FontWeight(style.Medium))
					ui.Text(caption).Style(kit.TextCaption)
				})
				if control != nil {
					control()
				}
			})
		}
		if errSig == nil {
			renderRow()
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			renderRow()
			ui.Show(func() bool { return errSig.Get() != "" }, func() {
				ui.Row().Style(
					style.Width(style.Fill),
					style.Justify(style.End),
					style.NoShrink(true),
					kit.CollapseTransition,
					style.Enter(style.Collapse(true), style.Opacity(0)),
					style.Exit(style.Collapse(true), style.Opacity(0)),
				).Children(func() {
					ui.Text(errSig).Style(
						style.FontSize(12),
						style.TextColor(kit.Tokens.Danger),
						style.TextAlign(style.End),
					)
				})
			})
		})
	}

	ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.PaddingTop(18), style.PaddingX(24), style.PaddingBottom(20), style.Gap(12)).Children(func() {
			if w.client != nil {
				w.client.settings()
			}
			// Network & Proxy card
			kit.Card(func() {
				ui.Text("网络与代理").Style(kit.TextTitle)

				if w.options.TUN != nil || w.options.Proxy != nil {
					const title = "记住上次网络模式"
					renderSettingRow(title, "连接后恢复系统代理或 TUN。部分路由模式仅本次生效。", nil, func() {
						kit.ControlledSwitch(w.rememberMode.Get, func() bool {
							return w.busy.Get() || w.tunBusy.Get() || w.proxyBusy.Get()
						}, func() {
							enable := !w.rememberMode.Peek()
							w.startupMode = store.ModeForget
							w.run(func() error {
								return w.service.RememberNetworkMode(enable, w.options.Proxy, w.options.TUN)
							}, func() { w.rememberMode.Set(enable) })
						}, "", "switch-remember-network", kit.WithAriaLabel(title))
					})
					ui.Divider()
				}

				if w.options.TUNAccess != nil {
					renderSettingRow("复用 TUN 授权", "连接后关闭 TUN 再安装助手，仅限当前版本和路由。删除应用前请先移除助手。", nil, w.renderTUNAccess)
					ui.Divider()
				}

				renderSettingRow(
					"开启统一入口 SOCKS5 代理",
					"在本地提供统一 SOCKS5 入口，供系统代理或第三方工具接入",
					nil,
					func() {
						kit.Switch(socksEnabled, "",
							kit.WithKey("switch-socks-enabled"),
							kit.WithAriaLabel("开启统一入口 SOCKS5 代理"),
						)
					},
				)

				ui.Divider()

				renderSettingRow(
					"监听地址",
					"仅允许本机回环地址，例如 127.0.0.1 或 localhost",
					listenAddrErr,
					func() {
						ui.Box().Style(style.Width(180), style.NoShrink(true)).Children(func() {
							kit.TextField(listenAddr,
								kit.WithPlaceholder("127.0.0.1"),
								kit.WithKey("input-listen-addr"),
								kit.WithAriaLabel("监听地址"),
								kit.WithInputSize(kit.SizeMD),
								kit.WithInvalid(func() bool { return listenAddrErr.Get() != "" }),
								kit.WithOnSubmit(commitSettings),
								kit.WithFullWidth(),
								kit.WithStyle(style.MinWidth(0)),
							)
						})
					},
				)

				ui.Divider()

				renderSettingRow(
					"统一入口端口",
					"本地 SOCKS5 监听端口，范围 1 至 65535",
					socksPortErr,
					func() {
						ui.Box().Style(style.Width(120), style.NoShrink(true)).Children(func() {
							kit.TextField(socksPort,
								kit.WithPlaceholder("1080"),
								kit.WithKey("input-socks-port"),
								kit.WithAriaLabel("统一入口端口"),
								kit.WithInputSize(kit.SizeMD),
								kit.WithInvalid(func() bool { return socksPortErr.Get() != "" }),
								kit.WithOnSubmit(commitSettings),
								kit.WithFullWidth(),
								kit.WithStyle(style.MinWidth(0)),
							)
						})
					},
				)

				ui.Show(func() bool { return w.socksErr.Get() != "" }, func() {
					ui.Row().Style(
						style.Width(style.Fill),
						style.Align(style.Center),
						style.Gap(8),
						style.Padding(8, 12),
						style.Radius(10),
						style.Background(kit.Tokens.DangerSoft),
						style.BorderWidth(1),
						style.BorderColor(kit.Tokens.Danger.Alpha(0.28)),
						style.NoShrink(true),
						kit.CollapseTransition,
						style.Enter(style.Collapse(true), style.Opacity(0)),
						style.Exit(style.Collapse(true), style.Opacity(0)),
					).Children(func() {
						kit.Icon(kit.IconAlert, 15, kit.Tokens.Danger)
						ui.Text(func() string {
							return "SOCKS5 监听失败：" + w.socksErr.Get()
						}).Style(
							kit.TextCaption,
							style.TextColor(kit.Tokens.Danger),
							style.Grow(1),
							style.MinWidth(0),
						)
						kit.Button("重试监听",
							kit.WithVariant(kit.ButtonSecondary),
							kit.WithSize(kit.SizeSM),
							kit.WithIcon(kit.IconRefresh),
							kit.WithKey("btn-retry-socks"),
							kit.WithDisabled(w.busy),
							kit.WithOnClick(func() {
								if err := w.applySOCKSSettings(w.service.Settings()); err != nil {
									kit.ToastError(c, "SOCKS5 监听失败："+err.Error())
									return
								}
								kit.ToastSuccess(c, "SOCKS5 监听已恢复")
							}),
						)
					})
				})
			}, style.Padding(16), style.Gap(12))

			// Health Check & Auto Reconnect card
			kit.Card(func() {
				ui.Text("健康检查与重连").Style(kit.TextTitle)

				renderSettingRow(
					"连接断开时自动重连",
					"检测到断开时自动尝试重新登录",
					nil,
					func() {
						kit.Switch(autoReconnect, "",
							kit.WithKey("switch-auto-reconnect"),
							kit.WithAriaLabel("连接断开时自动重连"),
						)
					},
				)

				ui.Divider()

				renderSettingRow(
					"连接断开时发送通知",
					"检测到连接断开或需要重新验证时发送系统通知",
					nil,
					func() {
						kit.Switch(notifyOnDisconnect, "",
							kit.WithKey("switch-notify-on-disconnect"),
							kit.WithAriaLabel("连接断开时发送通知"),
						)
					},
				)

				ui.Divider()

				renderSettingRow(
					"健康检查间隔（秒）",
					"aTrust 按此间隔保活，EasyConnect 每 60 秒独立保活",
					healthIntervalErr,
					func() {
						ui.Row().Style(
							style.Align(style.Center),
							style.Justify(style.End),
							style.Gap(6),
							style.Wrap(true),
							style.NoShrink(true),
						).Children(func() {
							for _, preset := range []int{30, 60, 120, 300} {
								sec := preset
								isSelected := func() bool {
									return strings.TrimSpace(healthInterval.Get()) == strconv.Itoa(sec)
								}
								kit.Button(fmt.Sprintf("%d秒", sec),
									kit.WithSize(kit.SizeSM),
									kit.WithVariant(kit.ButtonSecondary),
									kit.WithStyle(
										style.When(isSelected,
											style.Background(kit.Tokens.AccentSoft),
											style.BorderColor(kit.Tokens.AccentBorder),
											style.TextColor(kit.Tokens.AccentFg),
										),
									),
									kit.WithOnClick(func() {
										healthInterval.Set(strconv.Itoa(sec))
										commitSettings()
									}),
								)
							}
							ui.Box().Style(style.Width(88), style.NoShrink(true)).Children(func() {
								kit.TextField(healthInterval,
									kit.WithPlaceholder("60"),
									kit.WithKey("input-health-interval"),
									kit.WithAriaLabel("健康检查间隔（秒）"),
									kit.WithInputSize(kit.SizeMD),
									kit.WithInvalid(func() bool { return healthIntervalErr.Get() != "" }),
									kit.WithOnSubmit(commitSettings),
									kit.WithFullWidth(),
									kit.WithStyle(style.MinWidth(0)),
								)
							})
						})
					},
				)
			}, style.Padding(16), style.Gap(12))

			if w.options.OpenAtLogin != nil && w.options.SetOpenAtLogin != nil {
				enabled := ui.NewSignal(w.options.OpenAtLogin())
				silent := ui.NewSignal(w.service.SilentStartup())
				kit.Card(func() {
					ui.Text("启动").Style(kit.TextTitle)
					renderSettingRow("开机自启", "登录系统后自动启动 nelan", nil, func() {
						kit.ControlledSwitch(enabled.Get, nil, func() {
							next := !enabled.Peek()
							err := w.options.SetOpenAtLogin(next)
							enabled.Set(w.options.OpenAtLogin())
							if err != nil {
								kit.ToastError(c, "设置开机自启失败："+err.Error())
							} else if enabled.Peek() != next {
								kit.ToastError(c, "开机自启设置未生效，请检查系统登录项")
							}
						}, "", "switch-open-at-login", kit.WithAriaLabel("开机自启"))
					})
					ui.Divider()
					renderSettingRow("静默启动", "开机自启时隐藏主窗口，仅在系统托盘中运行", nil, func() {
						kit.ControlledSwitch(func() bool { return enabled.Get() && silent.Get() },
							func() bool { return !enabled.Get() }, func() {
								next := !silent.Peek()
								if err := w.service.SetSilentStartup(next); err != nil {
									kit.ToastError(c, err.Error())
									return
								}
								silent.Set(next)
							}, "", "switch-silent-startup", kit.WithAriaLabel("静默启动"))
					})
				}, style.Padding(16), style.Gap(12))
			}

			if setIcon := w.options.SetTrayIcon; setIcon != nil {
				monochrome := ui.NewSignal(w.service.MonochromeTray())
				kit.Card(func() {
					ui.Text("外观").Style(kit.TextTitle)
					const title = "单色托盘图标"
					renderSettingRow(title, "使用拱门图标，随任务栏背景自动切换黑白", nil, func() {
						kit.ControlledSwitch(monochrome.Get, nil, func() {
							next := !monochrome.Peek()
							if err := setIcon(next); err != nil {
								kit.ToastError(c, err.Error())
								return
							}
							if err := w.service.SetMonochromeTray(next); err != nil {
								kit.ToastError(c, errors.Join(err, setIcon(!next)).Error())
								return
							}
							monochrome.Set(next)
						}, "", "switch-monochrome-tray", kit.WithAriaLabel(title))
					})
				}, style.Padding(16), style.Gap(12))
			}

			// App update preferences card
			kit.Card(func() {
				ui.Text("应用更新").Style(kit.TextTitle)

				renderSettingRow(
					"检查更新间隔",
					"应用在后台运行时按此间隔自动检查新版本",
					nil,
					func() {
						ui.Box().Style(style.Width(140), style.NoShrink(true)).Children(func() {
							kit.Select(updateInterval, updateCheckIntervalLabels,
								kit.WithKey("select-update-interval"),
								kit.WithAriaLabel("检查更新间隔"),
								kit.WithSelectWidth(140),
								kit.WithSelectSize(kit.SizeMD),
							)
						})
					},
				)

				ui.Divider()

				renderSettingRow(
					"有新版本时发送系统通知",
					"发现新版本或更新下载完成时发送系统通知",
					nil,
					func() {
						kit.Switch(notifyOnUpdate, "",
							kit.WithKey("switch-notify-on-update"),
							kit.WithAriaLabel("有新版本时发送系统通知"),
						)
					},
				)

				ui.Divider()

				renderSettingRow(
					"托盘图标显示新版角标",
					"有新版本时在托盘图标右上角显示圆点提示",
					nil,
					func() {
						kit.Switch(trayUpdateBadge, "",
							kit.WithKey("switch-tray-update-badge"),
							kit.WithAriaLabel("托盘图标显示新版角标"),
						)
					},
				)

				ui.Divider()

				renderSettingRow(
					"自动下载更新",
					"发现新版本后自动在后台下载，重启应用后生效",
					nil,
					func() {
						kit.Switch(autoDownloadUpdates, "",
							kit.WithKey("switch-auto-download-updates"),
							kit.WithAriaLabel("自动下载更新"),
						)
					},
				)
			}, style.Padding(16), style.Gap(12))

			// About nelan card
			kit.Card(func() {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(14)).Children(func() {
					ui.Image(logoBitmap).Style(style.Size(48, 48), style.Radius(11), style.NoShrink(true))
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
							ui.Icon(wordmarkSVG).Style(
								style.Width(99),
								style.Height(33),
								style.TextColor(kit.Tokens.TextPrimary),
								style.NoShrink(true),
							).Label("nelan")
							kit.Badge(func() string {
								v := strings.TrimPrefix(strings.TrimSpace(w.updateState.Get().CurrentVersion), "v")
								if v == "" {
									v = updater.DefaultVersion
								}
								return "v" + v
							}, kit.ToneAccent)
						})
						ui.Text("多接入点 aTrust / EasyConnect 桌面客户端").Style(kit.TextMuted)
						ui.Text("开源协议 AGPL-3.0").Style(kit.TextCaption)
					})
					ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
						ui.DynamicOn(func() updateBtnPhase {
							return updateButtonPhase(w.updateState.Get())
						}, func(phase updateBtnPhase) {
							switch phase {
							case updatePhaseChecking:
								kit.Button("检查中…",
									kit.WithVariant(kit.ButtonSecondary),
									kit.WithSize(kit.SizeSM),
									kit.WithLoading(true),
									kit.WithKey("btn-check-update"),
								)
							case updatePhaseDownload:
								kit.Button(func() string {
									return "下载更新 v" + w.updateState.Get().LatestVersion
								},
									kit.WithVariant(kit.ButtonPrimary),
									kit.WithSize(kit.SizeSM),
									kit.WithIcon(kit.IconDownload),
									kit.WithKey("btn-check-update"),
									kit.WithOnClick(func() {
										w.startDownloadUpdate(c)
									}),
								)
							case updatePhaseDownloading:
								kit.Button(func() string {
									return fmt.Sprintf("下载中 %d%%", clampPercent(w.updateState.Get().Progress))
								},
									kit.WithVariant(kit.ButtonSoftAccent),
									kit.WithSize(kit.SizeSM),
									kit.WithLoading(true),
									kit.WithKey("btn-check-update"),
									kit.WithStyle(style.FontFeatures("tnum")),
								)
							case updatePhaseReady:
								kit.Button("安装并重启",
									kit.WithVariant(kit.ButtonPrimary),
									kit.WithSize(kit.SizeSM),
									kit.WithIcon(kit.IconRefresh),
									kit.WithKey("btn-check-update"),
									kit.WithOnClick(func() {
										w.startInstallUpdate(c)
									}),
								)
							case updatePhaseInstalling:
								kit.Button("正在重启…",
									kit.WithVariant(kit.ButtonPrimary),
									kit.WithSize(kit.SizeSM),
									kit.WithLoading(true),
									kit.WithKey("btn-check-update"),
								)
							default:
								kit.Button("检查更新",
									kit.WithVariant(kit.ButtonSecondary),
									kit.WithSize(kit.SizeSM),
									kit.WithIcon(kit.IconRefresh),
									kit.WithKey("btn-check-update"),
									kit.WithDisabled(w.options.Updater == nil),
									kit.WithOnClick(func() {
										w.startCheckUpdate(c)
									}),
								)
							}
						})
						kit.Button("访问开源仓库",
							kit.WithVariant(kit.ButtonSecondary),
							kit.WithSize(kit.SizeSM),
							kit.WithIcon(kit.IconExternalLink),
							kit.WithKey("btn-open-repo"),
							kit.WithOnClick(func() {
								c.OpenURL("https://github.com/Voemp/nelan")
							}),
						)
					})
				})

				ui.Show(func() bool { return canDeferUpdate(w.updateState.Get()) }, func() {
					ui.Row().Style(
						style.Width(style.Fill),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(12),
						style.Padding(10, 12),
						style.Radius(10),
						style.Background(kit.Tokens.AccentSoft),
						style.BorderWidth(1),
						style.BorderColor(kit.Tokens.AccentBorder),
					).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Text(func() string {
								st := w.updateState.Get()
								if st.Status == updater.StatusError {
									return "新版本 v" + st.LatestVersion + " 下载未完成"
								}
								return "发现新版本 v" + st.LatestVersion
							}).Style(kit.TextBody, style.FontWeight(style.Medium))
							ui.Text("可以稍后提醒（24 小时后），或跳过此版本不再自动提示").Style(kit.TextCaption)
						})
						ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
							kit.Button("稍后提醒",
								kit.WithVariant(kit.ButtonSecondary),
								kit.WithSize(kit.SizeSM),
								kit.WithKey("btn-snooze-update"),
								kit.WithOnClick(func() {
									w.startSnoozeUpdate(c)
								}),
							)
							kit.Button("跳过此版本",
								kit.WithVariant(kit.ButtonSecondary),
								kit.WithSize(kit.SizeSM),
								kit.WithKey("btn-skip-update"),
								kit.WithOnClick(func() {
									w.startSkipUpdate(c)
								}),
							)
						})
					})
				})

				ui.Divider()

				thanksExpanded := ui.NewSignal(false)

				ui.ButtonBase().
					Key("btn-toggle-thanks").
					Label("致谢开源项目").
					Expanded(thanksExpanded).
					Style(
						style.Direction(style.Horizontal),
						style.Width(style.Fill),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Padding(6, 8),
						style.Radius(8),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(kit.Tokens.SubCardHover)),
						kit.HoverTransition,
					).
					OnClick(func() {
						thanksExpanded.Set(!thanksExpanded.Peek())
					}).
					Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
							ui.Text("致谢开源项目").Style(kit.TextSection)
							kit.Badge(fmt.Sprintf("%d 个", len(openSourceThanks)), kit.ToneNeutral, style.FontFeatures("tnum"))
						})
						kit.Icon(kit.IconChevronDown, 15, kit.Tokens.TextMuted).Style(
							thanksChevronRotateTransition,
							style.When(thanksExpanded, style.Rotate(180)),
						)
					})

				ui.Show(thanksExpanded, func() {
					ui.Column().Style(
						style.Width(style.Fill),
						style.Gap(6),
						style.NoShrink(true),
						kit.CollapseTransition,
						style.Enter(style.Collapse(true), style.Opacity(0)),
						style.Exit(style.Collapse(true), style.Opacity(0)),
					).Children(func() {
						for _, proj := range openSourceThanks {
							p := proj
							ui.Row().Key("thanks-card-"+p.name).Label("thanks-card-"+p.name).Style(
								style.Width(style.Fill),
								style.Align(style.Center),
								style.Gap(10),
								style.Padding(8, 12),
								style.Radius(10),
								style.Background(kit.Tokens.CardBg),
								style.BorderWidth(1),
								style.BorderColor(kit.Tokens.Border),
							).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
									ui.Text(p.name).Style(kit.TextBody, style.FontWeight(style.Semibold))
									ui.Text(p.desc).Style(kit.TextCaption)
								})
								kit.Button("GitHub",
									kit.WithSize(kit.SizeSM),
									kit.WithVariant(kit.ButtonSecondary),
									kit.WithIcon(kit.IconExternalLink),
									kit.WithAriaLabel("访问 "+p.name),
									kit.WithOnClick(func() { c.OpenURL(p.url) }),
								)
							})
						}
					})
				})
			}, style.Padding(16), style.Gap(12))
		})
	})
}

func (w *workspace) renderTUNAccess() {
	disabled := func() bool {
		return w.tunOn.Get() || w.tunBusy.Get() || w.proxyBusy.Get()
	}
	ui.Row().Style(style.Gap(8), style.NoShrink(true)).Children(func() {
		kit.Button(func() string {
			if w.accessInstalled.Get() {
				return "更新授权"
			}
			return "安装助手"
		}, kit.WithVariant(kit.ButtonSecondary), kit.WithSize(kit.SizeSM),
			kit.WithKey("btn-grant-tun"), kit.WithDisabled(disabled),
			kit.WithLoading(func() bool { return w.accessAction.Get() == "grant" }),
			kit.WithOnClick(func() { w.changeTUNAccess(true) }))
		ui.Show(w.accessInstalled.Get, func() {
			kit.Button("移除助手", kit.WithVariant(kit.ButtonGhost), kit.WithSize(kit.SizeSM),
				kit.WithKey("btn-revoke-tun"), kit.WithDisabled(disabled),
				kit.WithLoading(func() bool { return w.accessAction.Get() == "remove" }),
				kit.WithOnClick(func() { w.changeTUNAccess(false) }))
		})
	})
}

func (w *workspace) changeTUNAccess(enable bool) {
	access := w.options.TUNAccess
	if access == nil || w.tunBusy.Peek() || w.proxyBusy.Peek() || w.tunOn.Peek() {
		return
	}
	c := ui.Current()
	w.tunBusy.Set(true)
	if enable {
		w.accessAction.Set("grant")
	} else {
		w.accessAction.Set("remove")
	}
	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, 3*time.Minute)
		defer cancel()
		err := access.SetTUNAccess(ctx, enable, w.service.IPv4Routes())
		installed := access.TUNAccessInstalled()
		c.Post(func() {
			if w.ctx.Err() != nil {
				return
			}
			w.accessInstalled.Set(installed)
			w.accessAction.Set("")
			w.tunBusy.Set(false)
			switch {
			case errors.Is(err, platform.ErrElevationCanceled):
				kit.ToastInfo(c, "已取消管理员授权")
			case err != nil:
				kit.ToastError(c, err.Error())
			case enable:
				kit.ToastSuccess(c, "已保存当前 TUN 路由的授权")
			default:
				kit.ToastInfo(c, "已移除 TUN 网络助手")
			}
		})
	}()
}
