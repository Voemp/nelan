package topology

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	ViewSimple   = "simple"
	ViewDetail   = "detail"
	ViewProtocol = "protocol"
	ViewReturn   = "return"
)

// Path is a display-safe snapshot of one connection. ID must be stable and
// unique across live and historical records. Supply the actual values from
// that version of the configuration, never secrets or the current defaults
// substituted for missing history. Leave unavailable fields empty.
type Path struct {
	ID, App, Device, Engine, Entry string
	Executor                       string  // Device running Engine, if known separately from the source.
	SourceIcon                     *ui.SVG // Optional shared line icon for the application or device.
	Host, Port, Network            string  // Port is the destination port, e.g. "443".
	Rule, Condition, Group, Node   string
	Protocol, Server, ServerPort   string // Proxy type and service, or "DIRECT".
	DNS, Resolver, Alternative     string // Configuration references, not observed hops.
	Version, Time                  string
	Historical, Predicted          bool

	// Failure is a recorded error. Set FailedAt to a field name (e.g. "dns")
	// only if that specific stage is confirmed. Otherwise no node is blamed.
	Failure, FailedAt string

	// Independent return observations, already formatted for display.
	// A received byte count does not imply forwarding or application receipt.
	FirstByte, Received, Forwarded, Delivered string
}

// Options binds Canvas to caller-owned signals. All callbacks run on the UI
// thread. OnSelect follows a user selection, after Selected has been updated.
// OnLocate identifies the connection as well as the requested field so the
// caller can resolve it against the correct snapshot, even for historical IDs.
// Fields are app, entry, engine, rule, group, node, target, dns, resolver,
// alternative, server, port, type and return.
type Options struct {
	Paths                 func() []Path
	Selected, View        *ui.Signal[string]
	OnSelect              func(id string)
	OnLocate              func(id, field string)
	OnDetails, OnDiagnose func(id string)
	OnExpand              func()
	Expanded              bool
}

func join(parts ...string) string {
	var result []string
	for _, item := range parts {
		if item != "" {
			result = append(result, item)
		}
	}
	return strings.Join(result, " · ")
}

func (p Path) kind() string {
	switch v := strings.ToUpper(strings.TrimSpace(p.Protocol)); v {
	case "":
		switch strings.ToUpper(p.Node) {
		case "DIRECT", "直连":
			return "DIRECT"
		case "REJECT", "REJECT-DROP":
			return "REJECT"
		}
	case "直连":
		return "DIRECT"
	case "REJECT-DROP":
		return "REJECT"
	default:
		return v
	}
	return ""
}

func (p Path) exit() string {
	switch p.kind() {
	case "DIRECT":
		return "直连"
	case "REJECT":
		return "拒绝"
	}
	return cmp.Or(p.Node, p.Protocol, "出口未记录")
}

func (p Path) context(view string) string {
	if p.ID == "" {
		return ""
	}
	var scope string
	if p.Historical {
		scope = join("历史", cmp.Or(p.Version, "版本未记录"))
	}
	if p.Predicted {
		scope = join(scope, "配置推演")
	}
	switch view {
	case ViewProtocol:
		return join(scope, "协议示意", "非实测")
	case ViewReturn:
		return join(scope, "远端路径不可见")
	}
	if scope != "" {
		return join(scope, p.Time)
	}
	return join(p.Host, p.Network)
}

func (p *Path) live() bool { return p.ID != "" && !p.Historical && !p.Predicted }

// An explicit selection which has disappeared must not silently switch a
// historical investigation to an unrelated live connection.
func selectedPath(paths []Path, id string) Path {
	var first Path
	for i := range paths {
		p := &paths[i]
		if p.ID == "" {
			continue
		}
		if id != "" {
			if p.ID == id {
				return *p
			}
			continue
		}
		if p.live() {
			return *p
		}
		if first.ID == "" {
			first = *p
		}
	}
	return first
}

// A branch's representative is always the selected connection when it belongs
// to this branch. Source and exit aggregation never joins unrelated evidence.
type branch struct {
	path   *Path
	count  int
	other  int
	varied bool
}

func branches(paths []Path, selected Path, sources bool, capacity int) []branch {
	if selected.Historical || selected.Predicted {
		return []branch{{path: &selected, count: 1}}
	}
	type key struct{ a, b, c, d, e string }
	indices := make(map[key]int)
	var groups []branch
	chosen := 0
	for index := range paths {
		p := &paths[index]
		if !p.live() || p.Engine != selected.Engine || p.Executor != selected.Executor || p.Version != selected.Version {
			continue
		}
		var k key
		if sources {
			k = key{a: p.Device, b: p.App}
		} else {
			k = key{p.Group, p.Node, p.kind(), p.Server, p.ServerPort}
		}
		i, ok := indices[k]
		if !ok {
			i = len(groups)
			indices[k] = i
			groups = append(groups, branch{path: p})
		}
		groups[i].count++
		groups[i].varied = groups[i].varied || p.Host != groups[i].path.Host
		if p.ID == selected.ID {
			chosen = i
			groups[i].path = p
		}
	}
	if len(groups) <= capacity {
		return groups
	}
	// Keep every card readable even with a very large number of groups. The
	// overflow card advances to a real hidden branch. Repeated clicks must
	// eventually expose all groups, even in the smallest viewport.
	shown := make([]branch, capacity)
	for i := range capacity {
		shown[i] = groups[(chosen+i)%len(groups)]
	}
	more := &shown[capacity-1]
	more.other = len(groups) - capacity + 1
	for i := capacity; i < len(groups); i++ {
		more.count += groups[(chosen+i)%len(groups)].count
	}
	return shown
}

func (b branch) summary() string {
	if b.other > 0 {
		return fmt.Sprintf("%d 组 · %d 条", b.other, b.count)
	}
	return fmt.Sprintf("%d 条连接", b.count)
}
