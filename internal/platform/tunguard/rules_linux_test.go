//go:build linux && !android

package tunguard

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

func testRule(t *testing.T, tag, action uint8, flags uint32, extra func(*netlink.AttributeEncoder)) kernelRule {
	t.Helper()
	a := netlink.NewAttributeEncoder()
	a.Uint32(unix.FRA_TABLE, 2022)
	a.Uint32(unix.FRA_PRIORITY, 9002)
	a.Uint8(unix.FRA_PROTOCOL, tag)
	a.String(unix.FRA_IIFNAME, "lo")
	if extra != nil {
		extra(a)
	}
	attrs, err := a.Encode()
	if err != nil {
		t.Fatal(err)
	}
	h := make([]byte, unix.SizeofRtMsg)
	h[0], h[7] = unix.AF_INET, action
	binary.NativeEndian.PutUint32(h[8:], flags)
	buf := append(h, attrs...)
	orig := bytes.Clone(buf)
	r, err := parseRule(buf)
	if err != nil || !bytes.Equal(buf, orig) {
		t.Fatal("bad decode or modified system sample", err)
	}
	return r
}

func TestRuleFingerprint(t *testing.T) {
	base := testRule(t, 220, unix.FR_ACT_TO_TBL, 0, nil)
	if base.Table != 2022 || base.Priority != 9002 || base.Input != "lo" || base.Restricted || base.IPv6 || base.protocol != 220 {
		t.Fatal(base)
	}
	detached := testRule(t, 220, unix.FR_ACT_TO_TBL, unix.FIB_RULE_IIF_DETACHED, nil)
	if detached.Rule != base.Rule || !bytes.Equal(base.body, detached.body) {
		t.Fatal("transient flags must not change identity")
	}
	for _, other := range []kernelRule{
		testRule(t, 221, unix.FR_ACT_TO_TBL, 0, nil),
		testRule(t, 220, unix.FR_ACT_UNREACHABLE, 0, nil),
		testRule(t, 220, unix.FR_ACT_TO_TBL, unix.FIB_RULE_INVERT, nil),
		testRule(t, 220, unix.FR_ACT_TO_TBL, 0, func(a *netlink.AttributeEncoder) { a.Uint8(unix.FRA_IP_PROTO, unix.IPPROTO_TCP) }),
		testRule(t, 220, unix.FR_ACT_TO_TBL, 0, func(a *netlink.AttributeEncoder) { a.Uint8(234, 5) }),
	} {
		if other.Signature == base.Signature || other.protocol == base.protocol && !other.Restricted {
			t.Fatal("action, protocol or selector lost", other)
		}
	}
	for _, malformed := range [][]byte{nil, make([]byte, unix.SizeofRtMsg), base.body[:len(base.body)-2]} {
		if _, err := parseRule(malformed); err == nil {
			t.Fatal("accepted malformed rule")
		}
	}
}
