// Package traffic keeps observations from a single forwarding engine. Snapshots
// are evidence of what the controller reported, not packet captures.
package traffic

import (
	"cmp"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

type State string

const (
	Active State = "活跃"
	Ended  State = "已结束"
	Failed State = "失败"
)

// Record contains no configuration text, node credentials, URL, or payload.
// Started is a reported start time, Seen and Last are sampling times. Zero
// means unavailable, in particular for a failed dial without an active stream.
type Record struct {
	ID, CoreID                              string
	State                                   State
	Started, Seen, Last, Ended, FirstReturn time.Time
	Device, Entry, App, Network             string
	SourceIP, SourcePort, Host, IP, Port    string
	Version, Rule, Payload                  string
	Chain                                   []string // Mihomo order, from final node back to outer group.
	Up, Down                                int64
	Reason                                  string
	// DialPolicy is the value in a warning. It can be a group, not the
	// actual final node. A failed attempt has no proven successful chain.
	DialPolicy string
}

func (r Record) Target() string {
	h := cmp.Or(r.Host, r.IP)
	if h == "" || r.Port == "" {
		return h
	}
	return net.JoinHostPort(h, r.Port)
}

func (r Record) Node() string {
	if len(r.Chain) == 0 {
		return ""
	}
	return r.Chain[0]
}

func (r Record) Group() string {
	if len(r.Chain) < 2 {
		return ""
	}
	return r.Chain[len(r.Chain)-1]
}

func (r Record) Match() string {
	if r.Payload == "" {
		return r.Rule
	}
	return r.Rule + "," + r.Payload
}

func (r Record) Time() time.Time {
	if !r.Started.IsZero() {
		return r.Started
	}
	return r.Seen
}

func (r Record) Touches(name string) bool {
	return name != "" && (r.DialPolicy == name || slices.Contains(r.Chain, name))
}

type Rate struct {
	At       time.Time
	Up, Down float64 // bytes per second
}

type Frame struct {
	// Run must change on process restart. At must increase within a run.
	Run          string
	At           time.Time
	Up, Down     int64
	Live, Errors []Record
}

type Snapshot struct {
	Records []Record
	Rates   []Rate
	Active  int
}

func (s Snapshot) Find(id string) (Record, bool) {
	for _, r := range s.Records {
		if r.ID == id {
			return r, true
		}
	}
	return Record{}, false
}

// History is owned by the sampler. Consumers receive immutable snapshots.
// We bound closed history independently of the number of current streams.
type History struct {
	run       string
	last      time.Time
	up, down  int64
	live      map[string]Record
	history   []Record
	errors    map[string]bool
	rates     []Rate
	revisions []revision
}

type revision struct {
	at      time.Time
	version string
}

const MaxClosed = 2000

// Change marks when a configuration became effective. Pass an empty version
// during a non-atomic reload, so overlapping dials are never misattributed.
func (h *History) Change(at time.Time, version string) {
	if n := len(h.revisions); n != 0 {
		if h.revisions[n-1].version == version {
			return
		}
		if at.Before(h.revisions[n-1].at) {
			return
		}
	}
	h.revisions = append(h.revisions, revision{at, version})
	if len(h.revisions) > 128 {
		h.revisions = slices.Clone(h.revisions[len(h.revisions)-128:])
	}
}

func (h *History) versionAt(at time.Time) string {
	for i := len(h.revisions) - 1; i >= 0; i-- {
		if !at.Before(h.revisions[i].at) {
			return h.revisions[i].version
		}
	}
	return ""
}

// Close ends observation of this engine only when it is known to have
// stopped. A missed poll leaves live connections and rate baselines intact.
func (h *History) Close(at time.Time) {
	if h.run == "" {
		return
	}
	for _, r := range h.live {
		h.end(r, at)
	}
	h.last = time.Time{}
	h.run = ""
	h.live = nil
	h.rates = nil
	h.errors = nil
	h.bound()
}

func (h *History) end(r Record, at time.Time) {
	r.State = Ended
	r.Ended = at
	h.history = append(h.history, r)
}

func newest(a, b Record) int {
	if d := b.Time().Compare(a.Time()); d != 0 {
		return d
	}
	return strings.Compare(a.ID, b.ID)
}

func (h *History) bound() {
	if len(h.history) <= MaxClosed {
		return
	}
	// Bound by when a connection left the stream, not when a long download began.
	slices.SortFunc(h.history, func(a, b Record) int { return b.Ended.Compare(a.Ended) })
	clear(h.history[MaxClosed:])
	h.history = h.history[:MaxClosed]
}

// Observe accepts only a complete successful controller snapshot. A repeated
// failure in the controller's rolling error buffer is recorded exactly once.
func (h *History) Observe(f Frame) {
	if f.Run == "" || f.At.IsZero() {
		return
	}
	if f.Run != h.run {
		h.Close(f.At)
		h.run = f.Run
	}
	if !f.At.After(h.last) {
		return
	}
	if !h.last.IsZero() && f.Up >= h.up && f.Down >= h.down {
		dt := f.At.Sub(h.last).Seconds()
		h.rates = append(h.rates, Rate{f.At, float64(f.Up-h.up) / dt, float64(f.Down-h.down) / dt})
	}
	for len(h.rates) > 0 && (len(h.rates) > 60 || f.At.Sub(h.rates[0].At) >= time.Minute) {
		h.rates = h.rates[1:]
	}
	h.up, h.down, h.last = f.Up, f.Down, f.At
	next := make(map[string]Record, len(f.Live))
	for _, r := range f.Live {
		if r.CoreID == "" {
			continue
		}
		if _, dup := next[r.CoreID]; dup {
			continue
		}
		if old, ok := h.live[r.CoreID]; ok && (old.Started.Equal(r.Started) || r.Started.IsZero()) {
			old.Up, old.Down = r.Up, r.Down
			r = old
			delete(h.live, r.CoreID)
		} else {
			r.ID = f.Run + "/c/" + r.CoreID + "/" + strconv.FormatInt(r.Started.UnixNano(), 10)
			r.Seen = f.At
			// An embedded engine can identify the exact version attached
			// to a tracker, including flows predating the foreground app.
			// Desktop sidecars provide timestamps only.
			if r.Version == "" {
				r.Version = h.versionAt(r.Started)
			}
			r.State = Active
			r.Chain = slices.Clone(r.Chain)
		}
		if r.Down > 0 && r.FirstReturn.IsZero() {
			r.FirstReturn = f.At
		}
		r.Last = f.At
		next[r.CoreID] = r
	}
	for _, r := range h.live {
		h.end(r, f.At)
	}
	h.live = next
	failures := make(map[string]bool, len(f.Errors))
	for _, r := range f.Errors {
		if r.CoreID == "" || failures[r.CoreID] {
			continue
		}
		failures[r.CoreID] = true
		if h.errors[r.CoreID] {
			continue
		}
		r.ID = f.Run + "/f/" + r.CoreID
		r.State = Failed
		r.Version = h.versionAt(r.Started)
		r.Seen = f.At
		r.Last = f.At
		r.Ended = r.Time()
		r.Chain = slices.Clone(r.Chain)
		h.history = append(h.history, r)
	}
	h.errors = failures
	h.bound()
}

func (h *History) Snapshot() Snapshot {
	records := make([]Record, 0, len(h.history)+len(h.live))
	for _, r := range h.live {
		records = append(records, r)
	}
	records = append(records, h.history...)
	slices.SortFunc(records, newest)
	return Snapshot{Records: records, Rates: slices.Clone(h.rates), Active: len(h.live)}
}

func (h *History) ClearClosed() {
	h.history = nil
	// Keep the controller watermark so a subsequent poll cannot undo deletion.
}
