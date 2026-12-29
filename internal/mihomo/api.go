package mihomo

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

// Snapshot is intended for the local UI. Totals are bytes for this core
// process; rates are the most recent bytes/second reported by /traffic.
// RateAt is zero until the first sample. Connections are live, not a history.
type Snapshot struct {
	Status
	At                         time.Time
	UploadTotal, DownloadTotal int64
	UploadRate, DownloadRate   int64
	RateAt                     time.Time
	Connections                []Connection
	Proxies                    map[string]Proxy
	Failures                   []Failure
}

// Connection retains the core's chain order and actual rule match.
type Connection struct {
	ID                string
	Start             time.Time
	Metadata          Metadata
	Upload, Download  int64
	Chains            []string
	Rule, RulePayload string
}

// Metadata deliberately omits authentication identities, full local paths and
// other unneeded fields returned by /connections. Addresses are local UI data.
type Metadata struct {
	Network, Type                  string
	SourceIP, SourcePort           string
	DestinationIP, DestinationPort string
	Host, Process, InboundName     string
	InboundIP, InboundPort         string
	DNSMode                        string
}

// Proxy.All is in core order. Delay is the last recorded value in milliseconds;
// zero means no successful measurement is available.
type Proxy struct {
	Name, Type, Now string
	All             []string
	Alive           bool
	Delay           int
}

func (e *Engine) active() (*session, Status, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.current == nil || !e.status.Running || e.current.ctx.Err() != nil {
		return nil, e.status, ErrNotRunning
	}
	return e.current, e.status, nil
}

// Snapshot reads narrow projections only: the full /proxies object can include
// test URLs, provider information and other configuration details.
func (e *Engine) Snapshot(ctx context.Context) (Snapshot, error) {
	s, status, err := e.active()
	if err != nil {
		return Snapshot{Status: status}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var live struct {
		UploadTotal, DownloadTotal int64
		Connections                []Connection
	}
	if err := s.request(ctx, http.MethodGet, "/connections", nil, &live); err != nil {
		return Snapshot{Status: e.Status()}, err
	}
	at := time.Now()
	var routes struct {
		Proxies map[string]struct {
			Proxy
			History []struct{ Delay int }
		}
	}
	if err := s.request(ctx, http.MethodGet, "/proxies", nil, &routes); err != nil {
		return Snapshot{Status: e.Status()}, err
	}
	if s.ctx.Err() != nil {
		return Snapshot{Status: e.Status()}, ErrNotRunning
	}
	result := Snapshot{
		Status: status, At: at, UploadTotal: live.UploadTotal, DownloadTotal: live.DownloadTotal,
		Connections: live.Connections, Proxies: make(map[string]Proxy, len(routes.Proxies)),
	}
	for name, entry := range routes.Proxies {
		p := entry.Proxy
		if n := len(entry.History); n > 0 {
			p.Delay = entry.History[n-1].Delay
		}
		result.Proxies[name] = p
	}
	for i := range result.Connections {
		c := &result.Connections[i]
		c.RulePayload = safeRulePayload(c.Rule, c.RulePayload)
		c.Metadata.Process = safeProcess(c.Metadata.Process)
		c.Metadata.Host = safeHost(c.Metadata.Host)
	}
	s.events.snapshot(&result)
	return result, nil
}

var (
	ErrArgument  = errors.New("Mihomo 操作参数无效")
	connectionID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

func validName(name string) bool {
	return name != "" && name != "." && name != ".."
}

func (e *Engine) action(ctx context.Context, method, path string, payload, result any, limit time.Duration) error {
	s, _, err := e.active()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return s.request(ctx, method, path, payload, result)
}

// Select changes only the runtime selection. No list is reordered in YAML.
func (e *Engine) Select(ctx context.Context, group, node string) error {
	if !validName(group) || node == "" {
		return ErrArgument
	}
	return e.action(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), map[string]string{"name": node}, nil, 5*time.Second)
}

// Disconnect closes one tracker. The empty ID must never become a mass close.
func (e *Engine) Disconnect(ctx context.Context, id string) error {
	if !connectionID.MatchString(id) {
		return ErrArgument
	}
	return e.action(ctx, http.MethodDelete, "/connections/"+id, nil, nil, 5*time.Second)
}

func (e *Engine) DisconnectAll(ctx context.Context) error {
	return e.action(ctx, http.MethodDelete, "/connections", nil, nil, 5*time.Second)
}

// Delay explicitly probes target through node or the current choice of a group.
// There is no implicit external test URL. The upstream timeout is int16 ms.
func (e *Engine) Delay(ctx context.Context, node, target string, timeout time.Duration) (time.Duration, error) {
	q, err := delayQuery(target, timeout)
	if err != nil || !validName(node) {
		return 0, ErrArgument
	}
	var result struct{ Delay int }
	err = e.action(ctx, http.MethodGet, "/proxies/"+url.PathEscape(node)+"/delay?"+q, nil, &result, timeout+time.Second)
	if err != nil {
		return 0, err
	}
	if result.Delay <= 0 {
		return 0, ErrController
	}
	return time.Duration(result.Delay) * time.Millisecond, nil
}

// GroupDelay probes all members without clearing a manually fixed selection.
// A zero value is an unsuccessful measurement reported by the core.
func (e *Engine) GroupDelay(ctx context.Context, group, target string, timeout time.Duration) (map[string]time.Duration, error) {
	q, err := delayQuery(target, timeout)
	if err != nil || !validName(group) {
		return nil, ErrArgument
	}
	var delays map[string]int
	err = e.action(ctx, http.MethodGet, "/group/"+url.PathEscape(group)+"/delay?keep-fixed=true&"+q, nil, &delays, timeout+time.Second)
	if err != nil {
		return nil, err
	}
	result := make(map[string]time.Duration, len(delays))
	for name, ms := range delays {
		result[name] = time.Duration(ms) * time.Millisecond
	}
	return result, nil
}

func delayQuery(target string, timeout time.Duration) (string, error) {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || timeout < time.Millisecond || timeout > 32767*time.Millisecond {
		return "", ErrArgument
	}
	return url.Values{"url": {target}, "timeout": {strconv.FormatInt(timeout.Milliseconds(), 10)}}.Encode(), nil
}
