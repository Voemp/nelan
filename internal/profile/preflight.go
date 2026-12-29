package profile

import (
	"cmp"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Dependency identifies the declaration, never the actual URL, key or file
// contents. Interval is the configured refresh interval in seconds. A cache
// path may be absent until the core has fetched its remote provider.
type Dependency struct {
	Location
	Kind          string
	Remote, Cache bool
	Interval      int
}

// Listener is one protocol on one inbound port. Address is host:port.
type Listener struct {
	Location
	Network, Address string
	Port             int
}

type PortConflict struct {
	Listener
	// OtherPath identifies an overlapping YAML listener. Empty means
	// the supplied probe could not bind. Probe errors are never printed.
	OtherPath string
}

func (d *Document) analyze() {
	add := func(path, kind string, remote, cache bool, interval int) {
		loc, ok := d.Locate(path)
		if !ok || value(d.node(path)) == "" {
			return
		}
		d.Dependencies = append(d.Dependencies, Dependency{loc, kind, remote, cache, interval})
	}
	for _, section := range []string{"proxy-providers", "rule-providers"} {
		providers, _ := d.collection(section, yaml.MappingNode)
		for i := 0; i < len(providers); i += 2 {
			p := child(section, providers[i].Value)
			interval, _ := strconv.Atoi(value(d.node(p + ".interval")))
			remote := value(d.node(p+".url")) != ""
			add(p+".url", section, true, false, interval)
			add(p+".path", section, false, remote, interval)
			check := p + ".health-check"
			if on, _ := readBool(d.node(check+".enable"), check); on {
				seconds, _ := strconv.Atoi(value(d.node(check + ".interval")))
				add(check+".url", "health-check", true, false, seconds)
			}
		}
	}
	for _, group := range d.Groups {
		interval, _ := strconv.Atoi(value(d.node(group.Path + ".interval")))
		add(group.Path+".url", "health-check", true, false, interval)
	}
	for path, f := range d.fields {
		if f.value.Kind != yaml.ScalarNode {
			continue
		}
		switch {
		case strings.HasPrefix(path, "geox-url."):
			add(path, "geo-data", true, false, 0)
		case path == "external-ui" || path == "external-ui-url":
			add(path, "external-ui", path == "external-ui-url", false, 0)
		case strings.HasPrefix(path, "tls.custom-certificates["),
			strings.HasSuffix(path, ".certificate"), strings.HasSuffix(path, ".private-key-path"),
			strings.HasSuffix(path, ".client-cert"), strings.HasSuffix(path, ".client-key"),
			path == "tls.private-key", path == "tls.ech-key":
			// PEM blocks and private keys can be inline data.
			if !strings.Contains(f.value.Value, "-----BEGIN") && !strings.ContainsAny(f.value.Value, "\r\n") {
				add(path, "certificate", false, false, 0)
			}
		}
	}
	slices.SortFunc(d.Dependencies, func(a, b Dependency) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column), cmp.Compare(a.Path, b.Path))
	})
	d.findListeners()
}

func (d *Document) findListeners() {
	add := func(path, host string, port int, tcp, udp bool) {
		if port <= 0 || port > 65535 {
			return
		}
		switch host {
		case "*":
			host = ""
		case "localhost":
			host = "127.0.0.1"
		}
		loc, _ := d.Locate(path)
		addr := net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
		if tcp {
			d.Listeners = append(d.Listeners, Listener{loc, "tcp", addr, port})
		}
		if udp {
			d.Listeners = append(d.Listeners, Listener{loc, "udp", addr, port})
		}
	}
	host := "127.0.0.1"
	if lan, _ := readBool(d.node("allow-lan"), "allow-lan"); lan {
		host = value(d.node("bind-address"))
	}
	for _, path := range []string{"mixed-port", "port", "socks-port", "redir-port", "tproxy-port"} {
		port, _ := readPort(d.node(path), path)
		add(path, host, port, true, path != "port" && path != "redir-port")
	}
	for _, path := range []string{"external-controller", "external-controller-tls", "dns.listen"} {
		dns := path == "dns.listen"
		if dns {
			if enabled, _ := readBool(d.node("dns.enable"), "dns.enable"); !enabled {
				continue
			}
		}
		h, p, err := net.SplitHostPort(value(d.node(path)))
		if err == nil {
			port, _ := strconv.Atoi(p)
			add(path, h, port, true, dns)
		}
	}
	listeners, _ := d.collection("listeners", yaml.SequenceNode)
	for i, listener := range listeners {
		p := item("listeners", i)
		port, _ := strconv.Atoi(value(lookup(listener, "port")))
		h := value(lookup(listener, "listen"))
		kind := value(lookup(listener, "type"))
		udp := kind != "http" && kind != "redir"
		if flag := lookup(listener, "udp"); flag != nil {
			udp, _ = readBool(flag, p+".udp")
		}
		add(p+".port", h, port, kind != "tuic" && kind != "hysteria2", udp)
	}
}

// PortProbe may skip listeners already owned by the running core. Use
// ProbePort to actually try binding, or nil for static checks only.
type PortProbe func(network, address string) error

func (d *Document) CheckPorts(probe PortProbe) []PortConflict {
	var conflicts []PortConflict
	for i, l := range d.Listeners {
		other := ""
		for _, old := range d.Listeners[:i] {
			if l.Port == old.Port && l.Network == old.Network && overlaps(l.Address, old.Address) {
				other = old.Path
				break
			}
		}
		if other != "" || probe != nil && probe(l.Network, l.Address) != nil {
			conflicts = append(conflicts, PortConflict{l, other})
		}
	}
	return conflicts
}

func overlaps(a, b string) bool {
	left, _, _ := net.SplitHostPort(a)
	right, _, _ := net.SplitHostPort(b)
	if left == right || left == "" || right == "" {
		return true
	}
	x, y := net.ParseIP(left), net.ParseIP(right)
	return x != nil && y != nil && (x.Equal(y) || (x.To4() == nil) == (y.To4() == nil) && (x.IsUnspecified() || y.IsUnspecified()))
}

// ProbePort immediately releases the socket. Only numeric local addresses
// are probed. No DNS resolution, remote traffic or configuration changes.
func ProbePort(network, address string) error {
	host, p, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(p)
	ip := net.ParseIP(host)
	if err != nil || port < 1 || port > 65535 || host != "" && ip == nil {
		return errors.New("监听地址无效")
	}
	switch network {
	case "tcp":
		listener, err := net.ListenTCP(network, &net.TCPAddr{IP: ip, Port: port})
		if err != nil {
			return err
		}
		return listener.Close()
	case "udp":
		listener, err := net.ListenUDP(network, &net.UDPAddr{IP: ip, Port: port})
		if err != nil {
			return err
		}
		return listener.Close()
	default:
		return errors.New("未知监听协议")
	}
}
