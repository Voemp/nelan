//go:build !linux || android

package tun

import (
	"context"

	"github.com/sagernet/sing-tun"
)

func openDevice(_ context.Context, name string) (tun.Tun, error) {
	return tun.New(deviceOptions(name))
}
