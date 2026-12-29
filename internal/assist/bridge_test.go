package assist

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Short, isolated AF_UNIX roots even with long test names on Windows.
func isolated(t *testing.T) *Controller {
	t.Helper()
	root, err := os.MkdirTemp("", "na-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(root); err != nil {
			t.Errorf("session left files behind: %v", err)
		}
	})
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, root)
	}
	t.Setenv(SessionEnv, "")
	t.Setenv("NELAN_CONFIG_DIR", t.TempDir())
	c := &Controller{}
	t.Cleanup(c.Revoke)
	return c
}

func TestDefaultClosedScopeAndRevocation(t *testing.T) {
	c := isolated(t)
	p := Prepare(selected())
	if len(c.State().Shared) != 0 || c.Credential() != "" || callDesktop("", request{Name: GetNetworkStatus}).Outcome != denied {
		t.Fatal("not closed by default")
	}
	if c.Authorize(p, nil) == nil || c.Authorize(p, []string{InspectConnection, "apply"}) == nil || c.Credential() != "" {
		t.Fatal("invalid grant accepted")
	}
	if err := c.Authorize(p, []string{InspectConnection}); err != nil {
		t.Fatal(err)
	}
	key := c.Credential()
	if len(key) < 26 || strings.Contains(socketPath(key), key) || c.Authorize(p, []string{GetNetworkStatus}) == nil {
		t.Fatal("unsafe grant")
	}
	path := socketPath(key)
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "s" {
		t.Fatal("unexpected on-disk data", entries, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatal("not private", info, err)
		}
	}
	if err := privateDir(dir); err == nil {
		t.Fatal("reused existing directory")
	}
	id := decoded(t, p, InspectConnection)["connection_id"].(string)
	for _, tc := range []struct {
		req  request
		want string
	}{
		{request{Name: InspectConnection}, allowed},
		{request{Name: InspectConnection, Guard: id}, allowed},
		{request{Name: InspectConnection, Guard: "raw-id"}, mismatch},
		{request{Name: ExplainRoute}, denied},
		{request{Name: GetNetworkStatus}, denied},
		{request{Name: "raw-injection"}, invalid},
		{request{Name: InspectConnection, Invalid: true}, invalid},
	} {
		got := callDesktop(key, tc.req)
		if got.Outcome != tc.want || (tc.want == allowed && string(got.Result) != p.results[InspectConnection]) ||
			(tc.want != allowed && len(got.Result) != 0) {
			t.Fatalf("%s outcome %q want %q", tc.req.Name, got.Outcome, tc.want)
		}
	}
	state := c.State()
	if len(state.Calls) != 7 || len(state.Shared) != 1 || !state.ExpiresAt.After(time.Now()) {
		t.Fatal(state)
	}
	if raw, _ := json.Marshal(state); strings.Contains(string(raw), key) || strings.Contains(string(raw), "raw-") {
		t.Fatal("unsafe audit")
	}
	state.Shared[0].JSON = "{}"
	state.Calls[0].Tool = "tamper"
	if c.State().Calls[0].Tool != "inspect_connection" || c.State().Shared[0].JSON != p.results[InspectConnection] {
		t.Fatal("mutable state escaped")
	}
	c.Revoke()
	c.Revoke()
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket not removed", err)
	}
	if callDesktop(key, request{Name: InspectConnection}).Outcome != denied || len(c.State().Shared) > 0 || c.Credential() != "" || len(c.State().Calls) != 7 {
		t.Fatal("revoked session still live or audit lost")
	}
	if err := c.Authorize(p, []string{VerifyChange}); err != nil || key == c.Credential() || callDesktop(key, request{Name: VerifyChange}).Outcome != denied {
		t.Fatal("old session followed new grant", err)
	}
}

func TestWrongCredentialCannotReadOrForge(t *testing.T) {
	c := isolated(t)
	if err := c.Authorize(Prepare(selected()), []string{InspectConnection}); err != nil {
		t.Fatal(err)
	}
	key := c.Credential()
	peer, err := net.DialTimeout("unix", socketPath(key), bridgeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(bridgeTimeout))
	if err := send(peer, "wrong", "request", request{Name: InspectConnection}); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(peer); len(b) != 0 || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("unauthenticated access", err)
	}
	if len(c.State().Calls) != 0 {
		t.Fatal("unauthenticated request influenced audit")
	}
}

func TestExpiryAndRevocationOfIncompleteCall(t *testing.T) {
	c := isolated(t)
	p := Prepare(selected())
	if err := c.Authorize(p, []string{InspectConnection}); err != nil {
		t.Fatal(err)
	}
	key := c.Credential()
	peer, err := net.DialTimeout("unix", socketPath(key), bridgeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(bridgeTimeout))
	if _, err := io.ReadFull(peer, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	old := c.active
	c.mu.Unlock()
	c.Revoke()
	if b, err := io.ReadAll(peer); len(b) != 0 || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("accepted peer survived revoke", err)
	}
	if err := c.Authorize(p, []string{InspectConnection}); err != nil {
		t.Fatal(err)
	}
	c.stop(old)
	key = c.Credential()
	if key == "" {
		t.Fatal("stale timer revoked new grant")
	}
	c.mu.Lock()
	c.active.expires = time.Now().Add(-time.Second)
	c.mu.Unlock()
	if callDesktop(key, request{Name: InspectConnection}).Outcome != denied || c.Credential() != "" || len(c.State().Shared) > 0 {
		t.Fatal("expired grant accessible before timer")
	}
	if _, err := os.Stat(filepath.Dir(socketPath(key))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expired endpoint remained open", err)
	}
	if err := c.Authorize(p, []string{InspectConnection}); err != nil || c.Credential() == key {
		t.Fatal("expired grant blocked a new session", err)
	}
}

func TestBoundedAuditDuringConcurrentUse(t *testing.T) {
	c := isolated(t)
	if err := c.Authorize(Prepare(selected()), []string{GetNetworkStatus}); err != nil {
		t.Fatal(err)
	}
	key := c.Credential()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range maxCalls/4 + 1 {
				if callDesktop(key, request{Name: GetNetworkStatus}).Outcome != allowed {
					t.Error("authorized call denied")
					return
				}
				c.State()
			}
		})
	}
	wg.Wait()
	audit := c.State().Calls
	if len(audit) != maxCalls || audit[0].ID != 5 || audit[len(audit)-1].ID != maxCalls+4 {
		t.Fatal("audit not bounded")
	}
}
