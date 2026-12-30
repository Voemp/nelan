package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"nelan/internal/profile"
	"nelan/internal/store"
	"nelan/internal/traffic"
)

type transport func(ctx context.Context, request string) (string, error)

type request struct {
	Op            string `json:"op"`
	YAML          string `json:"yaml,omitempty"`
	Revision      string `json:"revision,omitempty"`
	Base          string `json:"base,omitempty"`
	Mode          string `json:"mode,omitempty"`
	PackageName   string `json:"packageName,omitempty"`
	RootConfirmed bool   `json:"rootConfirmed,omitempty"`
	Group         string `json:"group,omitempty"`
	Node          string `json:"node,omitempty"`
	SelectionID   string `json:"selectionID,omitempty"`
}

type group struct {
	Name, Type, Now string
	All             []string
	Line            int
}
type rule struct {
	Line int
	Text string
	Hits uint64
}
type connection struct {
	ID, Revision, Host, DestinationIP, Network, Type, Rule, RulePayload string
	Start                                                               time.Time
	DestinationPort                                                     uint16
	Chains                                                              []string
	Upload, Download                                                    int64
}
type response struct {
	OK                                                   bool
	Error, Code                                          string
	State, Status, Mode, PackageName                     string
	Running, CleanupPending                              bool
	Version, Revision, SelectionID                       string
	MixedPort                                            int
	Groups                                               []group
	Rules                                                []rule
	Connections                                          []connection
	UploadTotal, DownloadTotal, UploadRate, DownloadRate int64
	BlockedSockets                                       uint64
	Truncated                                            bool
	NotificationsEnabled                                 *bool
}

type scope struct {
	Mode, PackageName string
	RootConfirmed     bool
}

var packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

func (s scope) validate(platform string) error {
	if platform == "ios" && s.Mode == "packet" && s.PackageName == "" && !s.RootConfirmed {
		return nil
	}
	if platform != "android" || s.Mode != "vpn" && s.Mode != "tun" && s.Mode != "root" {
		return errors.New("接管方式不适用于当前设备")
	}
	if s.Mode == "root" && !s.RootConfirmed {
		return errors.New("请确认仅使用已有 root 网络权限")
	}
	if s.PackageName != "" && (len(s.PackageName) > 255 || !packageName.MatchString(s.PackageName)) {
		return errors.New("应用包名无效，请检查需要接管的应用")
	}
	return nil
}

var (
	errTransport = errors.New("暂时无法确认服务状态，请刷新后重试")
	errNative    = errors.New("内核未确认请求，请检查系统权限和配置")
	errRunning   = errors.New("运行版本与本机版本不一致，请先核对状态或断开连接")
	errRemote    = errors.New("当前正在使用设备出口，请先在设备页确认切回本机")
	errDNS       = errors.New("移动隧道需要在 YAML 中启用 dns.enable 并明确指定 dns.nameserver")
)

type state struct {
	Known    bool
	Document *profile.Document
	Index    index
	Live     response
	Records  []traffic.Record
	Choices  map[string]string
	Hits     map[int]uint64
	Problem  string
}

// Interrupted after a process exit can be retried. A service still releasing
// descriptors or restoring routes must finish before either exit can start.
func (r response) transitioning() bool {
	return r.CleanupPending || r.State == "authorizing" || r.State == "starting" || r.State == "stopping"
}
func (s *state) busy() bool {
	return !s.Known || s.Live.Running || s.Live.transitioning() || s.Index.Pending != nil
}
func (s *state) scopeText() string {
	if !s.Known {
		return "接管状态待核实"
	}
	if s.Live.CleanupPending {
		return "接管资源尚未释放，请重试断开"
	}
	if s.Live.Running {
		mode, apps, dns := "系统 VPN", "排除本应用", ""
		switch s.Live.Mode {
		case "root":
			mode, apps, dns = "root TUN", "当前用户的普通应用，排除本应用", "，系统 DNS 不变"
		case "tun":
			mode = "TUN（通过系统 VPN）"
		case "packet":
			return "系统隧道 · IPv4 TCP 与 UDP"
		}
		if s.Live.PackageName != "" {
			apps = "仅应用 " + s.Live.PackageName
		}
		return mode + " · IPv4 TCP 与 UDP，" + apps + dns
	}
	switch s.Live.State {
	case "interrupted":
		return "接管已中断，请核对系统状态"
	case "revoked":
		return "系统授权已撤销"
	case "authorizing":
		return "等待系统授权"
	case "starting":
		return "系统正在连接"
	case "stopping":
		return "系统正在断开"
	}
	return "未接管系统"
}

// Exactly one controller owns the native command stream. Readers on the UI
// thread only load published immutable snapshots. Peer arbitration never takes
// a lock held across an OS permission prompt.
type session struct {
	mu        sync.Mutex
	platform  string
	secrets   store.Secrets
	send      transport
	remote    func() bool
	acquiring atomic.Bool
	published atomic.Pointer[state]
	history   traffic.History
	sampled   time.Time
	run       uint64
}

func newSession(platform string, s store.Secrets, send transport) *session {
	m := &session{platform: platform, secrets: s, send: send}
	m.published.Store(&state{})
	return m
}
func (m *session) snapshot() *state { return m.published.Load() }
func (m *session) localBusy() bool  { return m.acquiring.Load() || m.snapshot().busy() }

func (m *session) call(ctx context.Context, q request) (response, error) {
	if err := ctx.Err(); err != nil {
		return response{}, err
	}
	data, err := json.Marshal(q)
	if err != nil || m.send == nil {
		return response{}, errTransport
	}
	raw, err := m.send(ctx, string(data))
	if ctx.Err() != nil {
		return response{}, ctx.Err()
	}
	if err != nil || len(raw) > 24<<20 || !utf8.ValidString(raw) {
		return response{}, errTransport
	}
	var r response
	var header struct {
		OK      *bool
		Running *bool
	}
	if json.Unmarshal([]byte(raw), &header) != nil || header.OK == nil || json.Unmarshal([]byte(raw), &r) != nil {
		return response{}, errTransport
	}
	if !r.OK {
		if r.Error == "" || len(r.Error) > 500 || strings.ContainsAny(r.Error, "\r\n") || strings.Contains(r.Error, "://") {
			return r, errNative
		}
		return r, errors.New(r.Error)
	}
	if q.Op == "review" {
		if r.Revision != version([]byte(q.YAML)) {
			return response{}, profile.ErrStale
		}
		return r, nil
	}
	if header.Running == nil || r.Running && !validVersion(r.Revision) {
		return response{}, errTransport
	}
	if r.Running {
		if err := (scope{Mode: r.Mode, PackageName: r.PackageName, RootConfirmed: r.Mode == "root"}).validate(m.platform); err != nil {
			return response{}, errTransport
		}
	}
	return r, nil
}

func (m *session) publish(i index, d *profile.Document, r response, problem string) {
	old := m.snapshot()
	n := &state{Known: true, Document: d, Index: i, Live: r, Problem: problem, Choices: map[string]string{}, Hits: map[int]uint64{}}
	now := time.Now()
	// Consecutive service replies can arrive in one OS clock tick. History
	// requires strictly ordered observations and must not miss the second.
	if !now.After(m.sampled) {
		now = m.sampled.Add(time.Nanosecond)
	}
	m.sampled = now
	if !r.Running {
		m.history.Close(now)
	} else {
		if !old.Live.Running || old.Live.UploadTotal > r.UploadTotal || old.Live.DownloadTotal > r.DownloadTotal {
			m.run++
		}
		if r.Revision != i.Current.Version {
			if n.Problem == "" {
				n.Problem = errRunning.Error()
			}
		} else {
			for _, g := range r.Groups {
				if g.Now != "" {
					n.Choices[g.Name] = g.Now
				}
			}
			for _, v := range r.Rules {
				if v.Line > 0 {
					n.Hits[v.Line] = v.Hits
				}
			}
		}
		f := traffic.Frame{At: now, Run: strconv.FormatUint(m.run, 10), Up: r.UploadTotal, Down: r.DownloadTotal}
		for _, c := range r.Connections {
			if c.ID == "" || c.DestinationPort == 0 {
				continue
			}
			ip := ""
			if a, err := netip.ParseAddr(c.DestinationIP); err == nil {
				ip = a.String()
			}
			v := c.Revision
			if !validVersion(v) {
				v = ""
			}
			f.Live = append(f.Live, traffic.Record{ID: f.Run + "/c/" + c.ID + "/" + strconv.FormatInt(c.Start.UnixNano(), 10),
				CoreID: c.ID, Started: c.Start, State: traffic.Active, Device: "本机", Seen: now, Last: now, Entry: c.Type,
				Host: c.Host, IP: ip, Port: strconv.Itoa(int(c.DestinationPort)), Network: c.Network,
				Version: v, Rule: c.Rule, Payload: c.RulePayload, Chain: slices.Clone(c.Chains), Up: c.Upload, Down: c.Download})
		}
		if r.Truncated {
			// Omission from a partial list is not evidence that a flow ended.
			n.Records = f.Live
		} else {
			m.history.Observe(f)
		}
	}
	if !r.Truncated {
		n.Records = m.history.Snapshot().Records
	}
	m.published.Store(n)
}

func (m *session) uncertain(err error) error {
	n := *m.snapshot()
	n.Known = false
	n.Problem = err.Error()
	// Keep the sampler's last frame intact for recovery. Do not present a
	// missed poll as a current selection, rule hit or end-of-stream event.
	n.Choices, n.Hits = nil, nil
	records := n.Records
	n.Records = nil
	for _, r := range records {
		if r.State != traffic.Active {
			n.Records = append(n.Records, r)
		}
	}
	m.published.Store(&n)
	return err
}

func (m *session) refresh(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.refreshLocked(ctx)
}

func (m *session) refreshLocked(ctx context.Context) error {
	r, err := m.call(ctx, request{Op: "snapshot"})
	if err != nil {
		return m.uncertain(err)
	}
	i, err := readIndex(m.secrets)
	if err != nil {
		return m.uncertain(err)
	}
	if p := i.Pending; p != nil && !r.transitioning() {
		before := i
		switch {
		case r.Running && r.Revision == p.Version:
			if r.Mode != p.Mode || r.PackageName != p.PackageName {
				m.publish(i, m.snapshot().Document, r, errRunning.Error())
				return errRunning
			}
			if _, err := loadDocument(m.secrets, p.Version); err != nil {
				return m.uncertain(err)
			}
			i = i.promote(p.revision, true)
		case !r.Running || r.Revision == i.Current.Version:
			i.Pending = nil
		default:
			return m.uncertain(errRunning)
		}
		if err := i.write(m.secrets); err != nil {
			return m.uncertain(err)
		}
		i.prune(m.secrets, before)
	}
	d := m.snapshot().Document
	if d == nil || d.Version != i.Current.Version {
		d, err = loadDocument(m.secrets, i.Current.Version)
		if err != nil {
			return m.uncertain(err)
		}
	}
	m.publish(i, d, r, "")
	return nil
}

func (m *session) stop(ctx context.Context, revoke bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	op := "stop"
	if revoke {
		if m.platform != "ios" {
			return errors.New("请在系统 VPN 设置中管理授权")
		}
		op = "revoke"
	}
	r, err := m.call(ctx, request{Op: op})
	if err != nil {
		return m.uncertain(err)
	}
	if r.Running || r.transitioning() {
		return m.uncertain(errTransport)
	}
	prev := m.snapshot()
	m.publish(prev.Index, prev.Document, r, "")
	return m.refreshLocked(ctx)
}

// change captures the state seen by the user. Only a confirmed response can
// create the inverse action, bound to its new runtime selection ID.
type change struct{ base, selectionID, group, from, to string }

func (a change) current(s *state) bool {
	return a.from != "" && a.to != "" && a.selectionID != "" && s.Known && s.Live.Running &&
		!s.Live.transitioning() && s.Index.Pending == nil && s.Index.Current.Version == a.base &&
		s.Live.Revision == a.base && s.Live.SelectionID == a.selectionID && s.Choices[a.group] == a.from
}

func (m *session) selectNode(ctx context.Context, a change) (change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return change{}, err
	}
	if err := m.refreshLocked(ctx); err != nil {
		return change{}, err
	}
	s := m.snapshot()
	if !a.current(s) {
		return change{}, profile.ErrStale
	}
	found := false
	for _, g := range s.Live.Groups {
		if g.Name == a.group && strings.EqualFold(g.Type, "select") && g.Now == a.from && slices.Contains(g.All, a.to) && slices.Contains(g.All, a.from) {
			found = true
			break
		}
	}
	if !found {
		return change{}, errors.New("当前手动组没有此选项")
	}
	r, err := m.call(ctx, request{Op: "select", Base: a.base, SelectionID: a.selectionID, Group: a.group, Node: a.to})
	if err != nil {
		_ = m.refreshLocked(ctx)
		return change{}, err
	}
	if !r.Running || r.Revision != a.base {
		return change{}, m.uncertain(profile.ErrStale)
	}
	m.publish(s.Index, s.Document, r, "")
	undo := change{base: a.base, selectionID: r.SelectionID, group: a.group, from: a.to, to: a.from}
	if r.SelectionID == a.selectionID || !undo.current(m.snapshot()) {
		return change{}, errors.New("内核尚未确认新选择")
	}
	return undo, nil
}
