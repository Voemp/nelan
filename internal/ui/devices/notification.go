package devices

import (
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

type NotificationAction string

const (
	OpenPanel    NotificationAction = ""
	CheckStatus  NotificationAction = "check"
	PromptDirect NotificationAction = "direct"
)

type NotificationRequest struct {
	Exit   device.ExitSelection
	Action NotificationAction
}

func (p *page) watchNotifications() {
	// Consume immediately. Any wait for an earlier action is local to
	// this page and cannot replay on a later visit.
	pending := ui.NewSignal[*NotificationRequest](nil)
	ui.Watch(p.Notification.Get, func(req, _ *NotificationRequest) {
		if req != nil {
			p.Notification.Set(nil)
			pending.Set(req)
		}
	})
	ui.Watch(func() *NotificationRequest {
		if p.busy.Get() {
			return nil
		}
		return pending.Get()
	}, func(req, _ *NotificationRequest) {
		if req == nil || p.ctx.Err() != nil {
			return
		}
		pending.Set(nil)
		p.sync()
		if !req.Exit.Blocked || req.Exit.PeerID == "" || req.Exit.Revision == 0 || req.Exit != p.state.Peek().Selection() {
			kit.ToastInfo(p.c, "这次断线已结束，请查看当前设备状态")
			return
		}
		p.tab.Set(terminal)
		p.reveal(req.Exit.PeerID)
		p.ask.Set(nil)
		switch req.Action {
		case CheckStatus:
			p.check()
		case PromptDirect:
			p.direct()
		}
	})
}
