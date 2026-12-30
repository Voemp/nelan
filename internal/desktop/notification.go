//go:build !android && !ios

package desktop

import (
	"context"

	"nelan/internal/device"
	"nelan/internal/notice"
	"nelan/internal/ui/devices"
)

type deviceNotifications struct {
	showWindow func()
	open       func(devices.NotificationRequest) bool
	presenter  notice.Presenter
}

func (d *deviceNotifications) show(ctx context.Context, ev device.Notification) error {
	return d.presenter.Show(ctx, ev, func(exit device.ExitSelection, action string) {
		d.showWindow()
		d.open(devices.NotificationRequest{Exit: exit, Action: devices.NotificationAction(action)})
	})
}
