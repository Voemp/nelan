//go:build !android && !ios

package desktop

import (
	"context"
	"net/netip"
	"os"

	"nelan/internal/app"
	"nelan/internal/network/tun"
	"nelan/internal/platform"
)

func runTUNHelper() bool {
	handled, err := platform.RunTUNHelper(os.Args[1:])
	if err != nil {
		os.Exit(1)
	}
	return handled
}

func systemTunStarter(routes *platform.Routes) app.TunStarter {
	if platform.IsElevated() {
		return nil
	}
	return func(ctx context.Context, prefixes []netip.Prefix, dial tun.Dial) (app.TunDevice, error) {
		return routes.StartAuthorizedTUN(ctx, prefixes, dial)
	}
}
