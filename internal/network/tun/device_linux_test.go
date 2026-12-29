//go:build linux && !android

package tun

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"testing"

	singtun "github.com/sagernet/sing-tun"
)

type fakeLinuxTUN struct {
	singtun.Tun
	closed int
}

func (d *fakeLinuxTUN) Close() error { d.closed++; return nil }

func TestLinuxDeviceRefusesReservedSubnetCollision(t *testing.T) {
	for _, conflict := range []string{"198.18.0.2/32", "198.18.0.0/30", "198.18.0.0/15"} {
		_, err := openLinuxDevice(t.Context(), "nelan0", []netip.Prefix{netip.MustParsePrefix(conflict)}, nil, nil)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("%s: %v", conflict, err)
		}
	}
}

func TestLinuxDeviceReleasesOnlyItsOwnDescriptor(t *testing.T) {
	for _, failure := range []string{"create", "configure", "cancel", ""} {
		d := &fakeLinuxTUN{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		create := func(o singtun.Options) (singtun.Tun, error) {
			if !o.EXP_ExternalConfiguration || o.AutoRoute || o.DNSModeOrDefault() != singtun.DNSModeDisabled {
				t.Fatalf("unsafe options %+v", o)
			}
			if failure == "create" {
				return nil, os.ErrPermission
			}
			if failure == "cancel" {
				cancel()
			}
			return d, nil
		}
		configure := func(raw singtun.Tun, o singtun.Options) error {
			if raw != d || o.Name != "nelan0" || o.MTU != 1400 || o.Inet4Address[0].String() != "198.18.0.1/30" {
				t.Fatalf("unexpected configuration %+v", o)
			}
			if failure == "cancel" || failure == "create" {
				t.Fatal("configured after failure")
			}
			if failure == "configure" {
				return os.ErrPermission
			}
			return nil
		}
		device, err := openLinuxDevice(ctx, "nelan0", []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, create, configure)
		if failure == "" {
			if err != nil || device != d || d.closed != 0 {
				t.Fatalf("device=%v error=%v closes=%d", device, err, d.closed)
			}
			device.Close()
		} else if err == nil || device != nil {
			t.Fatalf("ignored %s failure: %v", failure, err)
		}
		if failure == "create" && d.closed != 0 || failure != "create" && d.closed != 1 {
			t.Fatalf("%s: closes=%d", failure, d.closed)
		}
	}
}
