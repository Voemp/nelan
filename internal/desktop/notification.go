//go:build !android && !ios

package desktop

import (
	"context"
	"sync"

	"github.com/egoist/mygo"

	"nelan/internal/assets"
	"nelan/internal/device"
	"nelan/internal/ui/devices"
)

type deviceNotifications struct {
	showWindow func()
	open       func(devices.NotificationRequest) bool

	mu       sync.Mutex
	revision uint64
	active   *mygo.Notification
}

func (d *deviceNotifications) show(ctx context.Context, ev device.Notification) error {
	// Device callbacks run on workers and can arrive out of order. Keep
	// only the newest banner, with MyGo's unique ID for each delivery.
	// Reusing an ID would send late taps to a different outage's handler.
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if ev.Revision <= d.revision {
		return nil
	}
	d.revision = ev.Revision
	if d.active != nil {
		d.active.Close()
		d.active = nil
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		Title: ev.Title, Body: ev.Body, Image: assets.WindowIconPNG,
		Actions: []mygo.NotificationAction{
			{ID: string(devices.CheckStatus), Title: ev.Actions[0], Foreground: true},
			{ID: string(devices.PromptDirect), Title: ev.Actions[1], Foreground: true},
		},
	})
	open := func(action devices.NotificationAction) {
		if ctx.Err() == nil {
			d.showWindow()
			d.open(devices.NotificationRequest{Exit: ev.ExitSelection, Action: action})
		}
	}
	n.OnClick(func() {
		n.Close()
		open(devices.OpenPanel)
	})
	n.OnAction(func(id string) {
		switch action := devices.NotificationAction(id); action {
		case devices.CheckStatus, devices.PromptDirect:
			open(action)
		default:
			open(devices.OpenPanel)
		}
	})
	if err := n.ShowContext(ctx); err != nil {
		return err
	}
	d.active = n
	return nil
}
