//go:build !android && !ios

package desktop

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/assets"
	"nelan/internal/desktop/updater"
	"nelan/internal/device"
	"nelan/internal/network/tun"
	"nelan/internal/platform"
	"nelan/internal/store"
	"nelan/internal/ui"
	"nelan/internal/vpn"
)

// systemSecrets keeps MyGo's default access policy for unattended logins.
type systemSecrets struct{ mygo.SecretsModule }

// Native tests replace these at process initialization, before any recovery
// journal, OS keychain or file picker can be touched.
var isolatedDesktop bool
var secretBackend = func() store.Secrets { return systemSecrets{mygo.Secrets} }
var configureDesktop = func(*runtimeOptions, *workspace.ClientOptions) {}

func (s systemSecrets) Set(key string, value []byte) error {
	return s.SecretsModule.Set(key, value)
}

// Run starts the TUN helper or the desktop application.
func Run() {
	if runTUNHelper() {
		return
	}
	vpn.ConfigureGatewayHTTP()
	if runMain() {
		platform.ExitClean(0)
	}
}

func runMain() bool {
	logger := log.New(os.Stderr, "nelan: ", log.LstdFlags)
	// zju-connect writes raw gateway errors to the standard logger.
	log.SetOutput(io.Discard)
	// Wait for an exiting non-elevated instance if relaunched via UAC.
	platform.WaitForParentExit(os.Args[1:], 15*time.Second)

	if !mygo.App.RequestSingleInstanceLock() {
		return false
	}

	appDir := strings.TrimSpace(os.Getenv("NELAN_CONFIG_DIR"))
	if appDir == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			logger.Fatal(err)
		}
		appDir = filepath.Join(configDir, "nelan")
	}
	mygo.App.SetPath(mygo.PathUserData, appDir)

	mygo.Theme.SetSource(mygo.ThemeSystem)

	var settings *platform.Proxy
	var routes *platform.Routes
	var options workspace.NetworkOptions
	var startupErrors []string

	if !isolatedDesktop && platform.ProxySupported() {
		var err error
		settings, err = platform.OpenProxy(filepath.Join(appDir, "system-proxy.json"))
		if err != nil {
			startupErrors = append(startupErrors, "系统代理恢复失败："+err.Error())
		}
	}
	if !isolatedDesktop && tun.Supported() && platform.RoutesSupported() {
		var err error
		routes, err = platform.OpenRoutes(filepath.Join(appDir, "tun-routes.json"))
		if err != nil {
			startupErrors = append(startupErrors, "TUN 路由恢复失败："+err.Error())
		}
	}
	options.StartupError = strings.Join(startupErrors, "\n")
	for _, problem := range startupErrors {
		logger.Print(problem)
	}

	secrets := store.NewSecretStore(secretBackend(), filepath.Join(appDir, "secrets"))
	service, err := app.Open(filepath.Join(appDir, "config.json"), secrets, nil)
	if err != nil {
		logger.Fatal(err)
	}
	defer service.Close()

	socksMgr := app.NewSOCKSManager(service)
	if err := socksMgr.Apply(service.Settings()); err != nil {
		logger.Printf("SOCKS5 启动失败：%v", err)
	}
	defer socksMgr.Close()
	options.SOCKS = socksMgr

	if settings != nil {
		options.Proxy = app.NewProxyMode(settings, service.DialHTTPContext)
		options.Proxy.WithLogger(service.Logs())
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := options.Proxy.Close(ctx); err != nil {
				logger.Printf("还原系统代理失败：%v", err)
			}
		}()
	}
	if routes != nil {
		options.TUN = app.NewTunMode(service.IPv4Routes, service.DialTUNContext, systemTunStarter(routes))
		if access, ok := any(routes).(workspace.TUNAccess); ok && !platform.IsElevated() {
			options.TUNAccess = access
		}
		options.TUN.WithRoutes(routes)
		options.TUN.WithLogger(service.Logs())
		if options.Proxy != nil {
			app.LinkModes(options.Proxy, options.TUN)
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := options.TUN.Close(ctx); err != nil {
				logger.Printf("关闭 TUN 失败：%v", err)
			}
		}()
	}

	ctrl := &workspace.Controller{}
	options.Controller = ctrl
	var quitting atomic.Bool
	options.OnConfirmQuit = func() {
		quitting.Store(true)
		mygo.App.Quit()
	}
	if !isolatedDesktop && platform.CanElevate() && !platform.IsElevated() {
		options.RelaunchAsAdmin = func() error {
			if err := platform.RelaunchElevated(os.Getpid()); err != nil {
				return err
			}
			quitting.Store(true)
			mygo.App.Quit()
			return nil
		}
	}

	appVersion := strings.TrimSpace(mygo.App.Version())
	if appVersion == "" {
		appVersion = updater.DefaultVersion
	}
	updateMgr := updater.NewManager(updater.Options{
		CurrentVersion: appVersion,
		StatePath:      filepath.Join(appDir, "update-state.json"),
		OnRelaunch: func() {
			quitting.Store(true)
			mygo.App.Relaunch()
		},
		Logger: func(level, msg string) {
			service.Log(app.LogLevel(level), msg)
		},
	})
	options.Updater = updateMgr
	updateScheduler := updater.NewScheduler(updater.SchedulerOptions{
		Manager: updateMgr,
		Interval: func() time.Duration {
			return time.Duration(service.Settings().UpdateCheckIntervalSeconds) * time.Second
		},
		Logger: func(level, msg string) {
			service.Log(app.LogLevel(level), msg)
		},
	})
	options.TriggerUpdateCheck = updateScheduler.Trigger

	var win *mygo.Window
	var tray *mygo.Tray
	defer func() {
		if err := closeClient(options.Client); err != nil {
			logger.Printf("关闭客户端或恢复系统设置失败：%v", err)
		}
	}()
	trayIcons := &trayIconState{}
	if runtime.GOOS == "windows" {
		options.SetTrayIcon = func(monochrome bool) error {
			return trayIcons.setMonochrome(monochrome)
		}
	}
	trayCtx, cancelTray := context.WithCancel(context.Background())
	defer cancelTray()
	var proxyToggleBusy atomic.Bool

	showMainWindow := func() {
		if win == nil {
			return
		}
		if runtime.GOOS == "darwin" && mygo.App.ActivationPolicy() == mygo.ActivationPolicyAccessory {
			mygo.App.Dock.Show()
		}
		win.Show()
		win.Restore()
		win.Focus()
		updateScheduler.Trigger()
	}

	// Keep process alive when the main window is hidden to the system tray.
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if !quitting.Load() && !e.SessionEnding {
			e.PreventDefault()
			showMainWindow()
			ctrl.RequestQuit()
		}
	})
	mygo.App.OnQuitCanceled(func() {
		quitting.Store(false)
		updateMgr.RestartCanceled()
	})
	mygo.App.OnQuit(func() {
		cancelTray()
		trayIcons.detach()
		if tray != nil {
			tray.Destroy()
			tray = nil
		}
	})
	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		showMainWindow()
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			showMainWindow()
		}
	})

	mygo.App.WhenReady(func() {
		if !isolatedDesktop {
			options.OpenAtLogin = mygo.App.OpenAtLogin
			options.SetOpenAtLogin = mygo.App.SetOpenAtLogin
		}
		applyTheme(service.Appearance().Theme)
		resources, _ := mygo.App.Path(mygo.PathResources)
		run := runtimeOptions{dir: appDir, binary: helperExecutable(resources, "mihomo", mygo.App.IsPackaged()),
			secrets: secrets, service: service, modes: options, guard: newGuard(appDir),
			notify: func(ev device.Notification) {
				if isolatedDesktop || !mygo.NotificationsSupported() {
					return
				}
				handle := func() { showMainWindow(); ctrl.ShowDevices() }
				n := mygo.NewNotification(mygo.NotificationOptions{
					ID: "nelan-remote-offline", Title: ev.Title, Body: ev.Body, Image: assets.WindowIconPNG,
					Actions: []mygo.NotificationAction{
						{ID: "check", Title: ev.Actions[0], Foreground: true},
						{ID: "direct", Title: ev.Actions[1], Foreground: true},
					},
				})
				n.OnClick(handle)
				// Both actions open the handling panel. Direct access always
				// requires a second confirmation in the current device state.
				n.OnAction(func(string) { handle() })
				if err := n.Show(); err != nil {
					service.Log(app.LogWarn, "设备状态通知发送失败，请在设备页查看")
				}
			},
		}
		configureDesktop(&run, nil)
		desktopClient, openErr := newClient(run)
		if openErr != nil {
			service.Log(app.LogError, "无法打开代理配置工作区")
			options.StartupError = strings.TrimSpace(options.StartupError + "\n代理配置工作区不可用：" + openErr.Error())
		} else {
			attachDialogs(desktopClient, func() *mygo.Window { return win })
			configureDesktop(&run, desktopClient)
			options.Client = desktopClient
		}
		startHidden := service.SilentStartup() && mygo.App.WasOpenedAtLogin()
		area := mygo.Screen.PrimaryDisplay().WorkArea
		width, height := initialSize(area.Width, area.Height)
		win = mygo.NewWindow(mygo.WindowOptions{
			Hidden:               startHidden,
			Title:                "nelan",
			Width:                width,
			Height:               height,
			MinWidth:             840,
			MinHeight:            560,
			StateKey:             "main",
			TitleBarStyle:        mygo.TitleBarHiddenInset,
			TitleBarHeight:       32,
			TrafficLightPosition: &mygo.Point{X: 14, Y: 10},
			Content:              ui.View(workspace.View(service, socksMgr.Address(), options)),
		})
		if err := win.SetIcon(assets.WindowIconPNG); err != nil {
			logger.Printf("设置窗口图标失败：%v", err)
		}
		if runtime.GOOS == "darwin" {
			if err := mygo.App.Dock.SetIcon(assets.AppIconPNG); err != nil {
				logger.Printf("设置 Dock 图标失败：%v", err)
			}
		}
		win.OnClose(func(e *mygo.CloseEvent) {
			if !quitting.Load() {
				e.PreventDefault()
				win.Hide()
				// Keep a way to reopen the window if the menu bar item failed.
				if runtime.GOOS == "darwin" && tray != nil {
					mygo.App.Dock.Hide()
				}
			}
		})

		status := func(menu bool) string {
			if c := options.Client; c != nil {
				if text := clientTrayText(c); text != "" {
					return text
				}
			}
			if menu {
				return trayMenuStatusText(service.State())
			}
			return trayToolTipText(service.State())
		}
		initialTip := status(false)
		t, err := mygo.NewTray(trayOptionsWithBadge(runtime.GOOS, initialTip, service.MonochromeTray(), false))
		if err != nil {
			logger.Printf("创建系统托盘失败：%v", err)
			if startHidden {
				showMainWindow()
			}
		} else {
			tray = t
			if startHidden && runtime.GOOS == "darwin" {
				mygo.App.Dock.Hide()
			}
			trayIcons.attach(t, runtime.GOOS, service.MonochromeTray())
			tray.OnClick(showMainWindow)
			tray.OnRightClick(func() {
				items := []*mygo.MenuItem{
					{
						Label:    status(true),
						Disabled: true,
					},
					{
						Label: trayMenuShowWindowLabel,
						Click: func(*mygo.MenuItem, *mygo.Window) { showMainWindow() },
					},
				}
				if options.Proxy != nil {
					items = append(items,
						mygo.Separator(),
						&mygo.MenuItem{
							Label:   trayMenuSystemProxyLabel,
							Type:    mygo.MenuItemCheckbox,
							Checked: options.Proxy.Active(),
							Click: func(*mygo.MenuItem, *mygo.Window) {
								if options.Client != nil {
									ctrl.ToggleProxy()
									return
								}
								if !proxyToggleBusy.CompareAndSwap(false, true) {
									return
								}
								targetEnabled := !options.Proxy.Active()
								go func() {
									defer proxyToggleBusy.Store(false)
									defer ctrl.SyncNetworkState()
									ctx, cancel := context.WithTimeout(trayCtx, 20*time.Second)
									defer cancel()
									wasTUNActive := targetEnabled && options.TUN != nil && options.TUN.Active()
									if wasTUNActive {
										if err := options.TUN.Set(ctx, false); err != nil {
											service.Logf(app.LogError, "关闭 TUN 失败，未启用系统代理：%v", err)
											return
										}
									}
									err := options.Proxy.Set(ctx, targetEnabled)
									if err == nil {
										service.RecordNetworkMode(options.Proxy, options.TUN)
									}
									if err != nil && wasTUNActive && !options.Proxy.Active() {
										restore, stop := context.WithTimeout(trayCtx, app.TunStartTimeout())
										defer stop()
										_ = options.TUN.Restore(restore)
									}
								}()
							},
						},
					)
				}
				items = append(items,
					mygo.Separator(),
					&mygo.MenuItem{
						Label: trayMenuQuitLabel,
						Click: func(*mygo.MenuItem, *mygo.Window) {
							showMainWindow()
							ctrl.RequestQuit()
						},
					},
				)
				menu := mygo.NewMenu(items)
				tray.SetMenu(menu)
				tray.PopUpMenu()
				tray.SetMenu(nil)
			})

			go func() {
				ch, unsub := service.Subscribe()
				defer unsub()
				lastTip := initialTip
				tick := time.NewTicker(time.Second)
				defer tick.Stop()
				for {
					select {
					case <-ch:
					case <-tick.C:
					case <-trayCtx.Done():
						return
					}
					if tip := status(false); tip != lastTip {
						lastTip = tip
						t.SetToolTip(tip)
					}
				}
			}()
		}

		sendNotification := func(id, title, body string, onClick func()) {
			if isolatedDesktop || !mygo.NotificationsSupported() {
				service.Log(app.LogWarn, "当前环境不支持系统通知，已跳过通知发送")
				return
			}
			n := mygo.NewNotification(mygo.NotificationOptions{
				ID:    id,
				Title: title,
				Body:  body,
				Image: assets.WindowIconPNG,
			})
			if onClick != nil {
				n.OnClick(onClick)
			}
			if err := n.Show(); err != nil {
				logger.Printf("发送系统通知失败：%v", err)
				service.Logf(app.LogWarn, "发送系统通知失败：%v", err)
			}
		}

		service.SetNotifier(func(ev app.NotifyEvent) {
			id := ""
			if ev.ProfileID != "" {
				id = "nelan-disconnect-" + ev.ProfileID
			}
			sendNotification(id, ev.Title, ev.Body, func() {
				showMainWindow()
				if ev.NeedsAuth {
					ctrl.FocusProfileChallenge(ev.ProfileID)
				}
			})
		})

		if rolledBack := strings.TrimPrefix(strings.TrimSpace(mygo.Updater.RolledBack()), "v"); rolledBack != "" {
			msg := fmt.Sprintf("更新 v%s 首次启动异常，已自动回退到当前版本。", rolledBack)
			logger.Print(msg)
			service.Log(app.LogWarn, msg)
			sendNotification("nelan-update-rollback", "nelan 更新已回退", msg, showMainWindow)
		}

		flowReady := make(chan struct{})
		mgrCh, unsubMgr := updateMgr.Subscribe()
		svcCh, unsubSvc := service.Subscribe()
		go func() {
			defer unsubMgr()
			defer unsubSvc()
			runUpdateFlow(trayCtx, updateFlowOptions{
				Manager:        updateMgr,
				Settings:       service.Settings,
				ManagerChanges: mgrCh,
				ServiceChanges: svcCh,
				ShowWindow: func() {
					showMainWindow()
					ctrl.ShowSettings()
				},
				Notify: sendNotification,
				SetTrayBadge: func(show bool) {
					if err := trayIcons.setBadge(show); err != nil {
						logger.Printf("更新托盘图标失败：%v", err)
					}
				},
				WakeScheduler: updateScheduler.Wake,
				Logger: func(level, msg string) {
					service.Log(app.LogLevel(level), msg)
				},
				Ready: flowReady,
			})
		}()
		<-flowReady

		service.StartAutoLogin()
		if os.Getenv("NELAN_DISABLE_AUTO_UPDATE") != "1" {
			go updateScheduler.Run(trayCtx)
		}
	})

	if err := mygo.App.Run(); err != nil {
		logger.Print(err)
	}
	return true
}
