// Standalone notification fixture for an offline emulator. This app has no
// VPN plugin, accounts or network services. Each notification needs a tap.
package main

import (
	"context"
	"fmt"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/notice"
	"nelan/internal/ui/kit"
)

func main() {
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{Title: "Nelan Notice Check", Content: ui.View(view)})
	})
	if err := mygo.App.Run(); err != nil {
		panic(err)
	}
}

func view() {
	c := ui.Current()
	c.SetThemes(kit.LightTheme(), kit.DarkTheme())
	ctx, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	var presenter notice.Presenter
	var revision uint64
	message := ui.NewSignal("尚未投递")
	count := ui.NewSignal(0)
	clicked := func(exit device.ExitSelection, id string) {
		c.Post(func() {
			if ctx.Err() != nil || exit.Revision != revision {
				return
			}
			if id == "" {
				id = "panel"
			}
			count.Set(count.Peek() + 1)
			message.Set(fmt.Sprintf("收到 %d %s", exit.Revision, id))
		})
	}
	send := func() {
		revision++
		n := device.Notification{
			ExitSelection: device.ExitSelection{Revision: revision, Blocked: true, PeerID: "A"},
			Title:         "家中主机 A 暂时不可用",
			Body:          "已暂停经 A 转发的流量。恢复连接后将自动继续。",
			Actions:       [2]string{"检查 A 状态", "切换到本地直连"},
		}
		pending := fmt.Sprintf("等待投递 %d", revision)
		message.Set(pending)
		go func() {
			err := presenter.Show(ctx, n, clicked)
			c.Post(func() {
				if ctx.Err() != nil || message.Peek() != pending {
					return
				}
				if err != nil {
					message.Set(fmt.Sprintf("系统未投递 %d", n.Revision))
					return
				}
				message.Set(fmt.Sprintf("已投递 %d", n.Revision))
			})
		}()
	}
	retire := func() {
		last := revision
		revision++
		message.Set(fmt.Sprintf("已恢复 %d", last))
		go presenter.RetireThrough(last)
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Gap(18), s.Justify(s.Center), s.Background(kit.Tokens.WindowBg)).Children(func() {
		ui.Text("离线系统通知测试").Style(kit.TextTitle)
		ui.Text(message).Style(kit.TextBody)
		ui.Text(func() string { return fmt.Sprintf("点击回调 %d 次", count.Get()) }).Style(kit.TextBody)
		kit.Button("模拟一次断线", kit.WithOnClick(send), kit.WithSize(kit.SizeLG))
		kit.Button("模拟恢复", kit.WithOnClick(retire), kit.WithSize(kit.SizeLG))
	})
}
