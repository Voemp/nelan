package notice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"

	"nelan/internal/assets"
	"nelan/internal/device"
)

func TestMain(m *testing.M) { os.Exit(apptest.Run(m)) }

func outage(revision uint64) device.Notification {
	return device.Notification{
		ExitSelection: device.ExitSelection{PeerID: "A", Revision: revision, Blocked: true},
		Title:         fmt.Sprintf("outage %d", revision), Body: "已暂停经 A 转发的流量。",
		Actions: [2]string{"检查 A 状态", "切换到本地直连"},
	}
}

func onlyNotification(t *testing.T) mygo.NotificationOptions {
	t.Helper()
	got := apptest.Notifications()
	if len(got) != 1 || got[0].ID == "" {
		t.Fatalf("want one notification with an ID, got %d", len(got))
	}
	return got[0]
}

func TestPresenterTaps(t *testing.T) {
	apptest.Reset()
	t.Cleanup(mygo.ClearNotifications)
	var p Presenter
	var previous string
	for i, tc := range []struct{ tap, want string }{
		{"", ""}, {"check", "check"}, {"direct", "direct"}, {"unknown", ""},
	} {
		ev := outage(uint64(i + 1))
		calls := 0
		open := func(exit device.ExitSelection, action string) {
			calls++
			if exit != ev.ExitSelection || action != tc.want {
				t.Errorf("tap %q opened %+v with %q", tc.tap, exit, action)
			}
		}
		if err := p.Show(t.Context(), ev, open); err != nil {
			t.Fatal(err)
		}
		got := onlyNotification(t)
		want := []mygo.NotificationAction{
			{ID: "check", Title: ev.Actions[0], Foreground: true},
			{ID: "direct", Title: ev.Actions[1], Foreground: true},
		}
		if got.ID == previous || got.Title != ev.Title || got.Body != ev.Body ||
			!bytes.Equal(got.Image, assets.WindowIconPNG) || !slices.Equal(got.Actions, want) {
			t.Fatalf("wrong ID, contents or buttons for %q", tc.tap)
		}
		previous = got.ID
		if tc.tap == "" {
			apptest.ClickNotification(got.ID)
		} else {
			apptest.ClickNotificationAction(got.ID, tc.tap)
		}
		apptest.ClickNotification(got.ID)
		if err := p.Show(t.Context(), ev, open); err != nil {
			t.Fatal(err)
		}
		if calls != 1 || len(apptest.Notifications()) != 0 {
			t.Fatalf("tap %q opened %d times or replayed the notification", tc.tap, calls)
		}
	}
}

func TestPresenterRetireThrough(t *testing.T) {
	apptest.Reset()
	t.Cleanup(mygo.ClearNotifications)
	other := mygo.NewNotification(mygo.NotificationOptions{Title: "update available"})
	if err := other.ShowContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	var p Presenter
	show := func(revision uint64) {
		t.Helper()
		if err := p.Show(t.Context(), outage(revision), func(device.ExitSelection, string) {
			t.Error("a retired notification opened")
		}); err != nil {
			t.Fatal(err)
		}
	}
	show(3)
	got := apptest.Notifications()
	if len(got) != 2 || got[0].ID != other.ID() {
		t.Fatal("missing update or outage notification")
	}
	id := got[1].ID
	p.RetireThrough(2)
	show(1)
	show(3)
	if got := apptest.Notifications(); len(got) != 2 || got[1].ID != id {
		t.Fatal("stale recovery or duplicate outage replaced the current notification")
	}
	p.RetireThrough(3)
	apptest.ClickNotification(id)
	apptest.ClickNotificationAction(id, "direct")
	p.RetireThrough(6)
	p.RetireThrough(4)
	show(5)
	show(6)
	if onlyNotification(t).ID != other.ID() {
		t.Fatal("recovery cleared an unrelated notification")
	}
}

func TestPresenterConcurrentDelivery(t *testing.T) {
	apptest.Reset()
	t.Cleanup(mygo.ClearNotifications)
	var p Presenter
	var opened device.ExitSelection
	open := func(exit device.ExitSelection, _ string) { opened = exit }
	var wg sync.WaitGroup
	for _, rev := range []uint64{1, 3, 5, 3, 7, 9, 5, 9, 7, 1} {
		wg.Go(func() {
			p.RetireThrough(rev - 1)
			if err := p.Show(t.Context(), outage(rev), open); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got := onlyNotification(t)
	apptest.ClickNotificationAction(got.ID, "check")
	if got.Title != outage(9).Title || opened != outage(9).ExitSelection {
		t.Fatalf("latest outage lost: %q opened %+v", got.Title, opened)
	}
}

func TestPresenterCancellationAndErrors(t *testing.T) {
	apptest.Reset()
	t.Cleanup(mygo.ClearNotifications)
	t.Cleanup(func() { apptest.FailNotifications(nil) })
	var p Presenter
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.Show(ctx, outage(9), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled Show returned %v", err)
	}
	for i, failure := range []error{mygo.ErrNotificationsDenied, errors.ErrUnsupported} {
		apptest.FailNotifications(failure)
		ev := outage(uint64(i + 1))
		if err := p.Show(t.Context(), ev, nil); !errors.Is(err, failure) {
			t.Fatalf("Show returned %v, want %v", err, failure)
		}
		apptest.FailNotifications(nil)
		if err := p.Show(t.Context(), ev, nil); err != nil || len(apptest.Notifications()) != 0 {
			t.Fatalf("retried a failed delivery: %v", err)
		}
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	if err := p.Show(ctx, outage(3), func(device.ExitSelection, string) {
		t.Error("tap outlived the caller")
	}); err != nil {
		t.Fatal(err)
	}
	id := onlyNotification(t).ID
	cancel()
	apptest.ClickNotificationAction(id, "direct")
}

func TestPresenterPendingAuthorization(t *testing.T) {
	for _, step := range []string{"recover", "replace", "cancel"} {
		t.Run(step, func(t *testing.T) {
			apptest.Reset()
			t.Cleanup(mygo.ClearNotifications)
			var p Presenter
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan struct{})
			result := make(chan error, 1)
			go func() {
				result <- p.show(ctx, outage(3), nil, func(_ *mygo.Notification, wait context.Context) error {
					close(started)
					select {
					case <-wait.Done():
						return wait.Err()
					case <-time.After(3 * time.Second):
						t.Error("permission wait blocked retirement or cancellation")
						return context.DeadlineExceeded
					}
				})
			}()
			<-started
			var want error
			switch step {
			case "recover":
				p.RetireThrough(3)
			case "replace":
				if err := p.Show(t.Context(), outage(5), nil); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
				want = context.Canceled
			}
			if err := <-result; !errors.Is(err, want) {
				t.Fatalf("pending Show returned %v, want %v", err, want)
			}
			if step == "replace" {
				if onlyNotification(t).Title != outage(5).Title {
					t.Fatal("a canceled delivery cleared its successor")
				}
			} else if len(apptest.Notifications()) != 0 {
				t.Fatal("canceled notification remained visible")
			}
		})
	}
}

func TestPresenterLateSuccess(t *testing.T) {
	// The native service accepted the first notification, but its success
	// reply reaches the worker only after a new outage or recovery.
	for _, step := range []string{"recover", "replace", "cancel"} {
		t.Run(step, func(t *testing.T) {
			apptest.Reset()
			t.Cleanup(mygo.ClearNotifications)
			var p Presenter
			var opened device.ExitSelection
			open := func(exit device.ExitSelection, _ string) { opened = exit }
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var want error
			err := p.show(ctx, outage(1), open, func(n *mygo.Notification, wait context.Context) error {
				if err := n.ShowContext(wait); err != nil {
					return err
				}
				switch step {
				case "recover":
					p.RetireThrough(1)
				case "replace":
					if err := p.Show(t.Context(), outage(3), open); err != nil {
						return err
					}
					// The old action is still registered with MyGo here.
					apptest.ClickNotificationAction(n.ID(), "direct")
				case "cancel":
					cancel()
					want = context.Canceled
				}
				if wait.Err() == nil {
					t.Fatal("previous delivery was not canceled")
				}
				return nil
			})
			if !errors.Is(err, want) || opened.Revision != 0 {
				t.Fatalf("late success returned %v and opened %+v", err, opened)
			}
			if step == "replace" {
				apptest.ClickNotification(onlyNotification(t).ID)
				if opened != outage(3).ExitSelection {
					t.Fatal("late success changed the new banner's callback")
				}
			} else if len(apptest.Notifications()) != 0 {
				t.Fatal("late success restored a retired banner")
			}
		})
	}
}
