//go:build !android && !ios

package desktop

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"

	"nelan/internal/device"
	"nelan/internal/ui/devices"
)

// Only the fake desktop runs. All notifications and taps stay in memory.
func TestMain(m *testing.M) { os.Exit(apptest.Run(m)) }

func outage(revision uint64) device.Notification {
	return device.Notification{
		ExitSelection: device.ExitSelection{PeerID: "test-A", Revision: revision, Blocked: true},
		Title:         "家中主机 A 暂时不可用", Body: "已暂停经 A 转发的流量。恢复连接后将自动继续。",
		Actions: [2]string{"检查 A 状态", "切换到本地直连"},
	}
}

func TestDeviceNotificationClickAndActions(t *testing.T) {
	apptest.Reset()
	t.Cleanup(mygo.ClearNotifications)
	var windows int
	var requests []devices.NotificationRequest
	d := deviceNotifications{
		showWindow: func() { windows++ },
		open: func(req devices.NotificationRequest) bool {
			if windows != len(requests)+1 {
				t.Error("notification opened before the window was shown")
			}
			requests = append(requests, req)
			return true
		},
	}
	for i, tc := range []struct {
		action string
		want   devices.NotificationAction
	}{{"", devices.OpenPanel}, {"check", devices.CheckStatus}, {"direct", devices.PromptDirect}, {"unknown", devices.OpenPanel}} {
		ev := outage(uint64(i + 1))
		if err := d.show(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
		got := apptest.Notifications()
		want := []mygo.NotificationAction{
			{ID: "check", Title: ev.Actions[0], Foreground: true},
			{ID: "direct", Title: ev.Actions[1], Foreground: true},
		}
		if len(got) != 1 || got[0].Title != ev.Title || got[0].Body != ev.Body || !slices.Equal(got[0].Actions, want) {
			t.Fatalf("unexpected notification for %q", tc.action)
		}
		if tc.action == "" {
			apptest.ClickNotification(got[0].ID)
		} else {
			apptest.ClickNotificationAction(got[0].ID, tc.action)
		}
		if windows != i+1 || len(requests) != i+1 || requests[i] != (devices.NotificationRequest{Exit: ev.ExitSelection, Action: tc.want}) {
			t.Fatalf("wrong routing for %q: %d windows, %+v", tc.action, windows, requests)
		}
		if len(apptest.Notifications()) != 0 {
			t.Fatal("handled banner remained active")
		}
	}
}

func TestDeviceNotificationStaleTapsAndDeliveryFailure(t *testing.T) {
	apptest.Reset()
	t.Cleanup(mygo.ClearNotifications)
	var windows int
	var request devices.NotificationRequest
	d := deviceNotifications{
		showWindow: func() { windows++ },
		open:       func(r devices.NotificationRequest) bool { request = r; return true },
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, second := outage(1), outage(3)
	if err := d.show(ctx, first); err != nil {
		t.Fatal(err)
	}
	oldID := apptest.Notifications()[0].ID
	if err := d.show(ctx, second); err != nil {
		t.Fatal(err)
	}
	shown := apptest.Notifications()
	if len(shown) != 1 || shown[0].ID == oldID {
		t.Fatal("new incident reused the old notification")
	}
	var wg sync.WaitGroup
	for _, ev := range []device.Notification{first, second, first, second} {
		wg.Go(func() {
			if err := d.show(ctx, ev); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	apptest.ClickNotificationAction(oldID, "direct")
	apptest.ClickNotification(oldID)
	if got := apptest.Notifications(); len(got) != 1 || got[0].ID != shown[0].ID || windows != 0 {
		t.Fatal("late delivery replaced the banner or redirected an old tap")
	}
	apptest.ClickNotificationAction(shown[0].ID, "check")
	if windows != 1 || request.Exit != second.ExitSelection || request.Action != devices.CheckStatus {
		t.Fatal("new banner did not keep its own event")
	}
	apptest.FailNotifications(mygo.ErrNotificationsDenied)
	t.Cleanup(func() { apptest.FailNotifications(nil) })
	if err := d.show(ctx, outage(4)); !errors.Is(err, mygo.ErrNotificationsDenied) {
		t.Fatalf("missing delivery error: %v", err)
	}
	apptest.FailNotifications(nil)
	if err := d.show(ctx, outage(5)); err != nil {
		t.Fatal(err)
	}
	// Cancel can withdraw the banner before the platform reports the tap.
	lastID := apptest.Notifications()[0].ID
	cancel()
	apptest.ClickNotificationAction(lastID, "direct")
	if windows != 1 || request.Action != devices.CheckStatus {
		t.Fatal("callback outlived the desktop")
	}
}
