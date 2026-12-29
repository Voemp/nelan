package profile

import (
	"bytes"
	"errors"
	"net/netip"
	"testing"
)

func TestWithDNSIsExplicitAndBytePreserving(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.53")
	added := []byte("dns: {enable: true, ipv6: false, nameserver: [192.0.2.53], default-nameserver: [192.0.2.53]}")
	for _, raw := range []string{
		"mode: rule\n# tail\n",
		"\ufeff# 说明\r\n---\r\nmode: rule\r\n...\r\n",
		"{mode: rule, rules: ['MATCH,DIRECT']}\n",
		"{}",
	} {
		d, err := Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		next, err := d.WithDNS(ip)
		if err != nil {
			t.Fatalf("adding to %q: %v", raw, err)
		}
		if string(d.Raw) != raw || !bytes.Contains(next, added) {
			t.Fatalf("lost data: %q", next)
		}
		for _, sep := range []string{"\r\n", "\n", ", ", ""} {
			if bytes.Equal(bytes.Replace(next, append(bytes.Clone(added), sep...), nil, 1), d.Raw) {
				next = nil
				break
			}
		}
		if next != nil {
			t.Fatalf("unrelated bytes changed in %q", next)
		}
	}
	for _, raw := range []string{"dns: {}", "dns: null", "base: &base {dns: {enable: false}}\n<<: *base\n"} {
		d, err := Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.WithDNS(ip); !errors.Is(err, ErrUnsafeEdit) {
			t.Fatalf("clobbered %q: %v", raw, err)
		}
	}
	d, _ := Parse([]byte("mode: rule\n"))
	for _, bad := range []string{"127.0.0.1", "0.0.0.0", "198.18.0.2", "198.19.4.22", "::1", "2001:db8::1", "224.0.0.1", "255.255.255.255"} {
		if _, err := d.WithDNS(netip.MustParseAddr(bad)); err == nil {
			t.Fatal(bad)
		}
	}
}
