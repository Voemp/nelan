//go:build linux && !android

package tunguard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/netip"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

func policyRequest(ctx context.Context, msg netlink.Message) ([]netlink.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := netlink.Dial(unix.NETLINK_ROUTE, nil)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	deadline := time.Now().Add(time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := c.SetDeadline(deadline); err != nil {
		return nil, err
	}
	return c.Execute(msg)
}

func linuxRules(ctx context.Context, family int) ([]Rule, error) {
	h := make([]byte, unix.SizeofRtMsg)
	h[0] = byte(family)
	msgs, err := policyRequest(ctx, netlink.Message{
		Header: netlink.Header{Type: unix.RTM_GETRULE, Flags: netlink.Request | netlink.Dump}, Data: h,
	})
	if err != nil {
		return nil, err
	}
	var result []Rule
	for _, m := range msgs {
		if m.Header.Type != unix.RTM_NEWRULE || m.Header.Flags&netlink.DumpInterrupted != 0 {
			return nil, errors.New("Linux 策略路由快照不完整")
		}
		row, err := parseRule(m.Data)
		if err != nil {
			return nil, err
		}
		result = append(result, row.Rule)
	}
	return result, nil
}

type kernelRule struct {
	Rule
	protocol uint8
	body     []byte
}

// The high-level RuleList projection loses action, protocol and some
// selectors. Retain the kernel's entire fib_rule_hdr and attribute stream.
// Only the digest is journaled. Detach and unresolved bits describe live
// dependencies and can change when the TUN or a jump target disappears.
func parseRule(raw []byte) (kernelRule, error) {
	var r kernelRule
	if len(raw) < unix.SizeofRtMsg || raw[0] != unix.AF_INET && raw[0] != unix.AF_INET6 {
		return r, errors.New("无效的 Linux 策略路由头")
	}
	r.body = bytes.Clone(raw)
	flags := binary.NativeEndian.Uint32(raw[8:12]) &^ (unix.FIB_RULE_IIF_DETACHED | unix.FIB_RULE_OIF_DETACHED | unix.FIB_RULE_UNRESOLVED)
	binary.NativeEndian.PutUint32(r.body[8:12], flags)
	digest := sha256.Sum256(r.body)
	r.Signature = hex.EncodeToString(digest[:])
	r.IPv6, r.Table = raw[0] == unix.AF_INET6, int(raw[4])
	invert := flags&unix.FIB_RULE_INVERT != 0
	r.Restricted = invert || raw[1] != 0 || raw[3] != 0 || raw[7] != unix.FR_ACT_TO_TBL
	d, err := netlink.NewAttributeDecoder(raw[unix.SizeofRtMsg:])
	if err != nil {
		return r, err
	}
	var dns, suppress, source bool
	for d.Next() {
		switch d.Type() {
		case unix.FRA_PRIORITY:
			r.Priority = int(d.Uint32())
		case unix.FRA_TABLE:
			r.Table = int(d.Uint32())
		case unix.FRA_PROTOCOL:
			r.protocol = d.Uint8()
		case unix.FRA_GOTO:
			r.Goto = int(d.Uint32())
		case unix.FRA_IIFNAME:
			r.Input = d.String()
		case unix.FRA_OIFNAME:
			r.Output = d.String()
		case unix.FRA_SUPPRESS_PREFIXLEN:
			suppress = d.Uint32() == 0
		case unix.FRA_DPORT_RANGE:
			b := d.Bytes()
			dns = len(b) == 4 && binary.NativeEndian.Uint16(b[:2]) == 53 && binary.NativeEndian.Uint16(b[2:]) == 53
			r.Restricted = true
		case unix.FRA_SRC:
			a, ok := netip.AddrFromSlice(d.Bytes())
			source = ok && a.IsUnspecified() && a.Is6() == r.IPv6
		case unix.FRA_PAD:
		default:
			r.Restricted = true
		}
	}
	r.Restricted = r.Restricted || raw[2] != 0 && !source
	r.MainBypass = invert && suppress && dns && raw[7] == unix.FR_ACT_TO_TBL
	if r.Goto > 0 && raw[7] != unix.FR_ACT_GOTO {
		return r, errors.New("Linux 策略路由动作与跳转不一致")
	}
	return r, d.Err()
}
