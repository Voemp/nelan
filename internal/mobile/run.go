//go:build android || ios

package mobile

import (
	"context"
	"io"
	"log"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/mobile/peers"
	"nelan/internal/notice"
	"nelan/internal/store"
	"nelan/internal/ui/kit"
)

type keychain struct{ mygo.SecretsModule }

func (k keychain) Set(key string, value []byte) error { return k.SecretsModule.Set(key, value) }

// Run opens the application without starting a VPN or signing in to a
// tailnet. A native VPN may already be running independently of the UI.
func Run() {
	log.SetOutput(io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var app *phoneApp
	mygo.App.WhenReady(func() {
		dir, err := mygo.App.Path(mygo.PathUserData)
		if err != nil || !filepath.IsAbs(dir) {
			mygo.NewWindow(mygo.WindowOptions{Title: "nelan", Content: ui.View(func() {
				ui.Current().SetThemes(kit.LightTheme(), kit.DarkTheme())
				scroll(func() {
					card(func() {
						ui.Text("本机配置目录不可用，请解锁设备并重新打开应用。").Style(kit.TextBody)
					})
				})
			})})
			return
		}
		temp, _ := mygo.App.Path(mygo.PathTemp)
		secrets := store.NewSecretStore(keychain{mygo.Secrets}, filepath.Join(dir, "secrets"))
		m := newSession(runtime.GOOS, secrets, nativeExchange)
		app = newApp(m, dir, documents{temp: temp, open: mygo.Dialog.Open, save: mygo.Dialog.SaveCopy})
		app.setBars = mygo.SystemBars.SetStyle
		if mygo.NotificationsSupported() {
			var banner notice.Presenter
			app.alerts.show = func(n device.Notification, tap func(device.ExitSelection, string)) {
				// The app's own warning remains available without permission.
				_ = banner.Show(ctx, n, tap)
			}
			app.alerts.retire = banner.RetireThrough
		}
		if mesh, err := peers.New(dir, secrets, m.localBusy, app.notify, app.alerts.retireThrough); err == nil {
			app.mesh = mesh
			m.remote = mesh.Remote
		}
		mygo.Power.OnSuspend(app.background)
		mygo.Power.OnResume(app.foreground)
		mygo.App.OnQuit(func() {
			cancel()
			app.background()
		})
		mygo.NewWindow(mygo.WindowOptions{Title: "nelan", Content: ui.View(func() { app.mount() })})
	})
	if err := mygo.App.Run(); err != nil {
		panic("nelan: mobile host failed")
	}
	if app != nil && app.mesh != nil {
		_ = app.mesh.Close()
	}
}
