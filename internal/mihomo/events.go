package mihomo

import (
	"context"
	"crypto/rand"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/net/websocket"
)

// Failure represents one warning from the core's dial retry loop, not proof
// that a whole request failed. ID is local to this observation, not a tracker ID.
// At is receipt time. No arbitrary log payloads or error text are retained.
type Failure struct {
	ID                       string
	At                       time.Time
	Network, Host, Port      string
	SourceIP, SourcePort     string
	Rule, RulePayload, Proxy string
	Kind, Reason             string
}

const maxFailures = 128

type observations struct {
	mu       sync.Mutex
	up, down int64
	rateAt   time.Time
	failures []Failure
}

func (o *observations) snapshot(snapshot *Snapshot) {
	o.mu.Lock()
	defer o.mu.Unlock()
	snapshot.UploadRate, snapshot.DownloadRate, snapshot.RateAt = o.up, o.down, o.rateAt
	snapshot.Failures = slices.Clone(o.failures)
}

func (o *observations) record(f Failure) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.failures) == maxFailures {
		copy(o.failures, o.failures[1:])
		o.failures = o.failures[:maxFailures-1]
	}
	o.failures = append(o.failures, f)
}

func (s *session) observe() {
	s.logsReady = make(chan struct{})
	s.observers.Go(func() {
		s.stream("/logs?level=warning", s.logsReady, func(ws *websocket.Conn) error {
			var event struct{ Type, Payload string }
			if err := websocket.JSON.Receive(ws, &event); err != nil {
				return err
			}
			if event.Type == "warning" {
				if f, ok := parseFailure(event.Payload); ok {
					s.events.record(f)
				}
			}
			return nil
		})
	})
	s.observers.Go(func() {
		s.stream("/traffic", nil, func(ws *websocket.Conn) error {
			var traffic struct{ Up, Down int64 }
			if err := websocket.JSON.Receive(ws, &traffic); err != nil {
				return err
			}
			s.events.mu.Lock()
			s.events.up, s.events.down, s.events.rateAt = traffic.Up, traffic.Down, time.Now()
			s.events.mu.Unlock()
			return nil
		})
	})
}

// A websocket handshake confirms subscription before Apply returns, even if
// no warnings have been generated. Reconnect only while this child lives.
func (s *session) stream(path string, ready chan struct{}, receive func(*websocket.Conn) error) {
	config, _ := websocket.NewConfig("ws://localhost"+path, "http://localhost")
	for s.ctx.Err() == nil {
		conn, err := s.dial(s.ctx, "", "")
		if err == nil {
			stop := context.AfterFunc(s.ctx, func() { conn.Close() })
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			ws, err := websocket.NewClient(config, conn)
			if err == nil {
				conn.SetDeadline(time.Time{})
				ws.MaxPayloadBytes = 64 << 10
				if ready != nil {
					close(ready)
					ready = nil
				}
				for receive(ws) == nil {
				}
			}
			stop()
			conn.Close()
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}

var (
	dialSource = regexp.MustCompile(`^(.+) ((?:\[[a-fA-F0-9:.]+\]|[\d.]+):\d+)(?:\([^\r\n]*\))?$`)
	domain     = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,253}$`)
	ruleType   = regexp.MustCompile(`^[A-Za-z0-9-]{1,48}$`)
)

func safeHost(host string) string {
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return ip.String()
	}
	if domain.MatchString(host) {
		return host
	}
	return ""
}

func safeLabel(label string) string {
	if len(label) > 256 || strings.Contains(label, "://") || strings.ContainsAny(label, "@?&#=\\") || strings.IndexFunc(label, unicode.IsControl) >= 0 {
		return ""
	}
	return label
}

func safeProcess(name string) string {
	if strings.Contains(name, "/") {
		return ""
	}
	return safeLabel(name)
}

func safeRulePayload(rule, payload string) string {
	switch strings.ToLower(strings.ReplaceAll(rule, "-", "")) {
	case "domain", "domainsuffix", "domainkeyword":
		return safeHost(payload)
	case "ipcidr", "ipcidr6", "srcipcidr":
		if network, err := netip.ParsePrefix(payload); err == nil {
			return network.String()
		}
	case "processname":
		return safeProcess(payload)
	case "srcport", "dstport", "geoip", "geosite", "ipset", "network", "ruleset", "inname", "intype":
		return safeLabel(payload)
	}
	return ""
}

// Parse only the narrow dial-warning form emitted by tunnel.logMetadataErr.
// Ignore unrelated warnings, internal probes, malformed endpoints, process
// details and the entire free-form error suffix after classification.
func parseFailure(payload string) (Failure, bool) {
	var f Failure
	if len(payload) > 64<<10 {
		return f, false
	}
	head, tail, ok := strings.Cut(payload, " --> ")
	if !ok {
		return f, false
	}
	switch {
	case strings.HasPrefix(head, "[TCP] dial "):
		f.Network = "tcp"
	case strings.HasPrefix(head, "[UDP] dial "):
		f.Network = "udp"
	default:
		return f, false
	}
	source := dialSource.FindStringSubmatch(head[len("[TCP] dial "):])
	if len(source) != 3 {
		return f, false
	}
	endpoint, err := netip.ParseAddrPort(source[2])
	if err != nil {
		return f, false
	}
	f.SourceIP, f.SourcePort = endpoint.Addr().String(), strconv.Itoa(int(endpoint.Port()))
	proxy, match, hasRule := strings.Cut(source[1], " (match ")
	if hasRule {
		if !strings.HasSuffix(match, ")") {
			return f, false
		}
		rule, value, ok := strings.Cut(strings.TrimSuffix(match, ")"), "/")
		if !ok || !ruleType.MatchString(rule) {
			return f, false
		}
		// Detach the retained fields from the original log string, including
		// any sensitive data in its unstructured suffix.
		f.Rule, f.RulePayload = strings.Clone(rule), strings.Clone(safeRulePayload(rule, value))
	}
	f.Proxy = strings.Clone(safeLabel(proxy))
	remote, detail, ok := strings.Cut(tail, " error: ")
	if !ok || detail == "" {
		return f, false
	}
	host, port, err := net.SplitHostPort(remote)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 {
		return f, false
	}
	f.Host, f.Port = strings.Clone(safeHost(host)), strconv.Itoa(int(n))
	if f.Host == "" {
		return f, false
	}
	f.ID, f.At = rand.Text(), time.Now()
	f.Kind, f.Reason = classify(detail)
	return f, true
}

func classify(detail string) (string, string) {
	s := strings.ToLower(detail)
	switch {
	case strings.Contains(s, "refused"), strings.Contains(s, "拒绝"):
		return "refused", "连接被拒绝"
	case strings.Contains(s, "timeout"), strings.Contains(s, "timed out"), strings.Contains(s, "deadline exceeded"), strings.Contains(s, "超时"):
		return "timeout", "连接超时"
	case strings.Contains(s, "no such host"), strings.Contains(s, "dns resolve failed"), strings.Contains(s, "couldn't find ip"):
		return "dns", "域名解析失败"
	case strings.Contains(s, "unreachable"), strings.Contains(s, "no route to host"):
		return "unreachable", "目标不可达"
	case strings.Contains(s, "reset by peer"):
		return "reset", "连接被重置"
	default:
		return "dial", "拨号失败"
	}
}
