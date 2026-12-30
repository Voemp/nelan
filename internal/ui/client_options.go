package workspace

import (
	"context"

	"nelan/internal/client"
	"nelan/internal/device"
	"nelan/internal/store"
	"nelan/internal/ui/devices"
)

type meshController interface {
	devices.Controller
	InvalidateAccess()
	Close() error
}

// ClientOptions contains the desktop-owned services. File pickers are called
// on a worker. An empty path means the user dismissed the native dialog.
type ClientOptions struct {
	Manager     *client.Manager
	Mesh        meshController
	Dir         string
	Secrets     store.Secrets
	Takeover    device.Takeover
	PickYAML    func(context.Context) (string, error)
	SaveAs      func(context.Context, string) (string, error)
	SetTheme    func(string)
	DeviceError string
}

// Commands cross from the desktop tray and notifications to the mounted view.
type clientCommand struct {
	kind         string
	notification *devices.NotificationRequest
}

const (
	commandProxy   = "proxy"
	commandDevices = "devices"
)

func (ctrl *Controller) send(command clientCommand) bool {
	if ctrl == nil {
		return false
	}
	ctrl.mu.Lock()
	fn := ctrl.onClientCommand
	ctrl.mu.Unlock()
	if fn == nil {
		return false
	}
	fn(command)
	return true
}
func (ctrl *Controller) ToggleProxy() bool { return ctrl.send(clientCommand{kind: commandProxy}) }
func (ctrl *Controller) ShowDevices() bool { return ctrl.send(clientCommand{kind: commandDevices}) }

// ShowDeviceNotification sends a copy of the original outage to the view.
// Even a direct action only requests a confirmation.
func (ctrl *Controller) ShowDeviceNotification(request devices.NotificationRequest) bool {
	return ctrl.send(clientCommand{kind: commandDevices, notification: &request})
}
