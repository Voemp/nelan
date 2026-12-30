package main

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strings"
)

// The pinned Linux backend normally sweeps the whole RPDB priority band on
// both start and stop. Keep the actual successful additions instead. Work
// only on checked archives in the private build directory, never GOMODCACHE.
func (p platform) prepareLinuxRules(work string) error {
	deps := []struct {
		name, version, digest, dir, file string
		patch                            func(string) string
	}{
		{"github.com/metacubex/sing-tun", "v0.4.30", "3640c2fef73da1183139380e671aa26cbc88bf3acdfce1cb851201b05ac0eb6d", "linux-tun", "tun_linux.go", patchTUN},
		{"github.com/sagernet/netlink", "v0.0.0-20240612041022-b9a21c07ac6a", "895c0dbc63c8f45e072cb5af2da65755d6a0221a8958fb82822cc4135e035af5", "linux-netlink", "rule_linux.go", patchNetlink},
	}
	path := filepath.Join(work, "go.mod")
	mod, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, dep := range deps {
		if !strings.Contains(string(mod), "\n\t"+dep.name+" "+dep.version+"\n") &&
			!strings.Contains(string(mod), "\n\t"+dep.name+" "+dep.version+" // indirect\n") {
			return fmt.Errorf("Linux TUN dependency mismatch for %s", dep.name)
		}
		dir := filepath.Join(work, dep.dir)
		if err := p.download(work, dir, dep.name+"@"+dep.version, dep.digest); err != nil {
			return err
		}
		source := filepath.Join(dir, dep.file)
		raw, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		patched := dep.patch(string(raw))
		if patched == "" || !strings.Contains(patched, "ClaimRule(") {
			return fmt.Errorf("incompatible Linux TUN source %s", dep.file)
		}
		out, err := format.Source([]byte(patched))
		if err != nil {
			return fmt.Errorf("prepare %s: %w", dep.file, err)
		}
		if err := os.WriteFile(source, out, 0644); err != nil {
			return err
		}
		mod = fmt.Appendf(mod, "\nreplace %s %s => ./%s\n", dep.name, dep.version, dep.dir)
	}
	return os.WriteFile(path, mod, 0644)
}

func patchTUN(src string) string {
	src = strings.Replace(src, "ruleIndex6        []int", "ruleIndex6 []int\nownedRules []func() error", 1)
	src = strings.Replace(src, "err := netlink.RuleAdd(rule)", `release, err := netlink.ClaimRule(rule)
		if err == nil {
			t.ownedRules = append(t.ownedRules, release)
		}`, 1)
	start := strings.Index(src, "func (t *NativeTun) unsetRules() error {")
	end := strings.Index(src, "func (t *NativeTun) unsetAddresses()")
	if start < 0 || end <= start {
		return ""
	}
	return src[:start] + `func (t *NativeTun) unsetRules() error {
		t.ruleIndex6 = nil
		pending := t.ownedRules[:0]
		var result error
		for _, release := range t.ownedRules {
			if err := release(); err != nil && !errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.ESRCH) {
				pending = append(pending, release)
				result = E.Errors(result, err)
			}
		}
		t.ownedRules = pending
		return result
	}

	` + src[end:]
}

// Use the same rule encoder for both operations. A NOP action, unlike a
// wildcard deletion, must also be explicit in the delete request.
func patchNetlink(src string) string {
	src = strings.Replace(src, `"fmt"`, `"fmt"
		"os"
		"strconv"`, 1)
	src = strings.Replace(src, "func ruleHandle(rule *Rule, req *nl.NetlinkRequest) error {", `func ruleHandle(rule *Rule, req *nl.NetlinkRequest) error {
		return taggedRule(rule, req, 0)
	}

	func ClaimRule(rule *Rule) (func() error, error) {
		tag, err := strconv.ParseUint(os.Getenv("NELAN_RULE_PROTOCOL"), 10, 8)
		if err != nil || tag < 200 || tag > 239 {
			return nil, fmt.Errorf("Linux TUN requires an assigned policy protocol")
		}
		apply := func(command int, flags int) error {
			req := pkgHandle.newNetlinkRequest(command, flags|unix.NLM_F_ACK)
			return taggedRule(rule, req, uint8(tag))
		}
		if err := apply(unix.RTM_NEWRULE, unix.NLM_F_CREATE|unix.NLM_F_EXCL); err != nil {
			return nil, err
		}
		return func() error { return apply(unix.RTM_DELRULE, 0) }, nil
	}

	func taggedRule(rule *Rule, req *nl.NetlinkRequest, tag byte) error {`, 1)
	src = strings.Replace(src, "else if req.NlMsghdr.Flags&unix.NLM_F_CREATE", "else if tag != 0 || req.NlMsghdr.Flags&unix.NLM_F_CREATE", 1)
	return strings.Replace(src, "req.AddData(msg)", `req.AddData(msg)
	if tag != 0 {
		req.AddData(nl.NewRtAttr(unix.FRA_PROTOCOL, []byte{tag}))
	}`, 1)
}
