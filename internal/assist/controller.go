package assist

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	// SessionEnv is for the MCP host's per-process secret input, not argv.
	SessionEnv = "NELAN_MCP_SESSION"
	GrantTTL   = 15 * time.Minute
	maxCalls   = 128
)

// Controller belongs to the desktop workspace. Its zero value is closed.
// Revoke it when the workspace closes. All methods are safe for concurrent use.
type Controller struct {
	mu       sync.Mutex
	active   *grant
	calls    []Call
	sequence uint64
}

type grant struct {
	key      string
	expires  time.Time
	preview  Preview
	listener *net.UnixListener
	peer     net.Conn
	timer    *time.Timer
}

type State struct {
	ExpiresAt time.Time
	Shared    []Section
	Calls     []Call
}

type Call struct {
	ID            uint64
	At            time.Time
	Tool, Outcome string
}

func (c *Controller) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := State{Calls: slices.Clone(c.calls)}
	if g := c.liveLocked(); g != nil {
		state.ExpiresAt, state.Shared = g.expires, g.preview.Sections()
	}
	return state
}

// Credential is only for the desktop's explicit copy action. It is never in
// State, the preview, MCP messages, logs, filenames, or the application's config.
func (c *Controller) Credential() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if g := c.liveLocked(); g != nil {
		return g.key
	}
	return ""
}

// Authorize serves only the selected sections of this immutable preview.
// Changing the scope or taking a new snapshot requires a fresh grant.
func (c *Controller) Authorize(p Preview, selected []string) error {
	if len(selected) == 0 {
		return errors.New("请先选择需要共享的证据")
	}
	shared := Preview{results: make(map[string]string)}
	for _, name := range selected {
		value, ok := p.results[name]
		if !ok {
			return errors.New("所选证据不在本次预览中")
		}
		shared.results[name] = value
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.liveLocked() != nil {
		return errors.New("请先撤销已有授权")
	}
	g, err := listen(shared)
	if err != nil {
		return errors.New("无法建立本机专用通道，请检查本机临时目录的权限和路径长度")
	}
	c.active = g
	g.timer = time.AfterFunc(time.Until(g.expires), func() { c.stop(g) })
	go c.serve(g)
	return nil
}

// Revoke also closes an accepted but incomplete call. No previous grant can
// reappear, even if an earlier expiry timer runs after a new authorization.
func (c *Controller) Revoke() {
	c.stop(nil)
}

func (c *Controller) stop(expected *grant) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if g := c.active; g != nil && (expected == nil || g == expected) {
		c.stopLocked(g)
	}
}

// A desktop can resume after the displayed deadline before its timer fires.
// Close stale listeners on use so they neither serve data nor block a new grant.
func (c *Controller) liveLocked() *grant {
	if g := c.active; g != nil && !time.Now().Before(g.expires) {
		c.stopLocked(g)
	}
	return c.active
}

func (c *Controller) stopLocked(g *grant) {
	c.active = nil
	g.timer.Stop()
	if g.peer != nil {
		g.peer.Close()
	}
	path := g.listener.Addr().String()
	g.listener.Close()
	// The listener unlinks its own socket. Never walk or remove unrelated files.
	os.Remove(filepath.Dir(path))
}

// One local connection per call. Work, memory, and concurrent peers are bounded.
func (c *Controller) serve(g *grant) {
	defer c.stop(g)
	for {
		peer, err := g.listener.Accept()
		if err != nil {
			return
		}
		c.mu.Lock()
		if c.active != g {
			c.mu.Unlock()
			peer.Close()
			return
		}
		g.peer = peer
		c.mu.Unlock()
		c.exchange(g, peer)
		peer.Close()
		c.mu.Lock()
		g.peer = nil
		c.mu.Unlock()
	}
}

func (c *Controller) dispatch(g *grant, req request) reply {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.liveLocked() != g {
		return reply{Outcome: denied}
	}
	t, known := findTool(req.Name)
	result := reply{Outcome: denied}
	switch {
	case !known || req.Invalid || (req.Guard != "" && t.guard == ""):
		result.Outcome = invalid
	case g.preview.results[t.name] != "":
		data := g.preview.results[t.name]
		if req.Guard != "" {
			var fields map[string]json.RawMessage
			var expected string
			if json.Unmarshal([]byte(data), &fields) != nil || json.Unmarshal(fields[t.guard], &expected) != nil || req.Guard != expected {
				result.Outcome = mismatch
				break
			}
		}
		result = reply{Outcome: allowed, Result: json.RawMessage(data)}
	}
	if !known {
		t.name = "unknown"
	}
	c.sequence++
	if len(c.calls) == maxCalls {
		c.calls = slices.Delete(c.calls, 0, 1)
	}
	c.calls = append(c.calls, Call{c.sequence, time.Now(), t.name, result.Outcome})
	return result
}
