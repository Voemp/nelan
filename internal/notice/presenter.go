// Package notice presents remote exit outages through MyGo notifications.
package notice

import (
	"context"
	"sync"

	"github.com/egoist/mygo"

	"nelan/internal/assets"
	"nelan/internal/device"
)

// Presenter keeps the newest outage for one device service. Its zero value
// is ready for use. Show and RetireThrough may run concurrently on workers.
type Presenter struct {
	mu       sync.Mutex
	revision uint64
	current  delivery
}

type delivery struct {
	stop  func() // cancel pending authorization or stop watching the lifetime
	shown *mygo.Notification
}

func (d delivery) dismiss() {
	if d.stop != nil {
		d.stop()
	}
	if d.shown != nil {
		d.shown.Close()
	}
}

// Show waits for delivery, which may require the user's permission. A tap
// calls open on the main thread with the original exit and "", "check" or
// "direct". The latter only requests a confirmation from the host.
func (p *Presenter) Show(ctx context.Context, ev device.Notification, open func(device.ExitSelection, string)) error {
	return p.show(ctx, ev, open, (*mygo.Notification).ShowContext)
}

func (p *Presenter) show(ctx context.Context, ev device.Notification, open func(device.ExitSelection, string),
	send func(*mygo.Notification, context.Context) error,
) error {
	p.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return err
	}
	if ev.Revision <= p.revision {
		p.mu.Unlock()
		return nil
	}
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	previous := p.current
	p.revision, p.current = ev.Revision, delivery{stop: cancel}
	p.mu.Unlock()
	previous.dismiss()

	// Let MyGo allocate a fresh ID. A late tap or authorization result
	// must never be routed to a later outage.
	n := mygo.NewNotification(mygo.NotificationOptions{
		Title: ev.Title, Body: ev.Body, Image: assets.WindowIconPNG,
		Actions: []mygo.NotificationAction{
			{ID: "check", Title: ev.Actions[0], Foreground: true},
			{ID: "direct", Title: ev.Actions[1], Foreground: true},
		},
	})
	tap := func(action string) {
		d := p.takeThrough(ev.Revision)
		if d.stop == nil {
			return
		}
		d.stop()
		if action != "check" && action != "direct" {
			action = ""
		}
		if ctx.Err() == nil && open != nil {
			open(ev.ExitSelection, action)
		}
	}
	n.OnClick(func() {
		n.Close() // MyGo only removes the banner automatically on an action.
		tap("")
	})
	n.OnAction(tap)

	err := send(n, wait)
	if err == nil && ctx.Err() != nil {
		n.Close()
		err = ctx.Err()
	}
	p.mu.Lock()
	if p.revision != ev.Revision || p.current.stop == nil {
		p.mu.Unlock()
		// Delivery may have won the race with cancellation. Only the
		// caller's own cancellation is an error for a superseded request.
		if err == nil {
			n.Close()
		}
		return ctx.Err()
	}
	if err != nil {
		p.current = delivery{}
	} else {
		// ShowContext governs delivery only. Also withdraw an already
		// delivered notification when its host shuts down.
		stop := context.AfterFunc(ctx, func() { p.RetireThrough(ev.Revision) })
		p.current = delivery{stop: func() { stop() }, shown: n}
	}
	p.mu.Unlock()
	return err
}

// RetireThrough withdraws the current notification up to and including
// revision. A delayed worker cannot show that outage after recovery.
func (p *Presenter) RetireThrough(revision uint64) {
	p.takeThrough(revision).dismiss()
}

func (p *Presenter) takeThrough(revision uint64) delivery {
	p.mu.Lock()
	defer p.mu.Unlock()
	if revision < p.revision {
		return delivery{}
	}
	d := p.current
	p.revision, p.current = revision, delivery{}
	return d
}
