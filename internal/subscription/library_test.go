package subscription

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"nelan/internal/store"
)

type memorySecrets struct {
	mu     sync.Mutex
	values map[string][]byte
	fail   bool
}

func (m *memorySecrets) Get(key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return bytes.Clone(m.values[key]), nil
}
func (m *memorySecrets) Set(key string, v []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("private data in credentials failure")
	}
	if m.values == nil {
		m.values = map[string][]byte{}
	}
	m.values[key] = bytes.Clone(v)
	return nil
}
func (m *memorySecrets) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.values, key)
	return nil
}

func TestLibraryNeverPublishesPending(t *testing.T) {
	dir := t.TempDir()
	keys := &memorySecrets{}
	lib := Library{dir, store.NewSecretStoreWithLimit(keys, filepath.Join(dir, "secrets"), 128)}
	c, err := lib.Load()
	if err != nil || len(c.Sources) > 0 {
		t.Fatal(err)
	}
	text := local(complete)
	text.ID = ""
	c, err = lib.SaveSource(c.Revision, text)
	if err != nil {
		t.Fatal(err)
	}
	b := prepare(t, c.Sources...)
	p := plan(t, b, "", nil, PlanOptions{})
	stage := func() string {
		t.Helper()
		c, err = lib.Stage(c.Revision, b, p)
		if err != nil {
			t.Fatal(err)
		}
		return c.Pending.Source
	}
	first := stage()
	reloaded, err := lib.Load()
	if err != nil || len(reloaded.Links) != 0 || reloaded.Pending == nil || reloaded.History[0].Status != Staged {
		t.Fatal("premature approval")
	}
	if err := lib.Complete(first, []byte("different")); !errors.Is(err, ErrApproval) {
		t.Fatalf("expected approval mismatch: %v", err)
	}
	c, err = lib.Load()
	if err != nil || len(c.Links) != 0 || c.History[0].Status != Rejected {
		t.Fatal("partial acceptance incorrectly advanced baseline")
	}
	second := stage()
	if err := lib.Complete(second, nil); err != nil {
		t.Fatal(err)
	}
	c, err = lib.Load()
	if err != nil || len(c.Links) != 0 || c.Pending != nil {
		t.Fatal("cancel advanced baseline")
	}
	third := stage()
	if err := lib.Complete(second, p.Raw); err != nil {
		t.Fatal(err)
	}
	c, err = lib.Load()
	if err != nil || len(c.Links) != 0 || c.Pending.Source != third {
		t.Fatal("obsolete preview changed state")
	}
	if err := lib.Complete(third, p.Raw); err != nil {
		t.Fatal(err)
	}
	c, err = lib.Load()
	if err != nil || len(c.Links) != 2 || c.Pending != nil || c.History[0].Status != Confirmed {
		t.Fatalf("lost approval: %+v %v", c, err)
	}
	id := c.Sources[0].ID
	next := Source{Name: "other", URL: "https://example.invalid/private-token", Authorization: "Bearer protected-secret", Pipeline: "set password=test-data"}
	c, err = lib.SaveSource(c.Revision, next)
	if err != nil {
		t.Fatal(err)
	}
	c, err = lib.MoveSource(c.Revision, id, 1)
	if err != nil || c.Sources[0].Name != "other" {
		t.Fatal(err)
	}
	if _, err := lib.DeleteSource("stale", id); !errors.Is(err, ErrRevision) {
		t.Fatalf("stale write allowed: %v", err)
	}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if d.Name() == "config.json" {
			t.Fatal("wrote runtime config")
		}
		for _, private := range []string{"example.invalid", "private-token", "protected-secret", "test-data", "server:", "password", "工作", "proxy-groups"} {
			if bytes.Contains(raw, []byte(private)) {
				t.Errorf("found plaintext in %s", path)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c, err = lib.DeleteSource(c.Revision, id)
	if err != nil || len(c.Sources) != 1 || len(c.Links) != 0 || len(c.History) != 3 {
		t.Fatalf("delete did not detach: %v", err)
	}
}

func TestFailedOrConcurrentSavePreservesSnapshot(t *testing.T) {
	keys := &memorySecrets{}
	lib := Library{t.TempDir(), keys}
	s := Source{Name: "work", URL: "https://example.invalid/subscription"}
	first, err := lib.SaveSource("", s)
	if err != nil {
		t.Fatal(err)
	}
	keys.fail = true
	s.Name = "new"
	if _, err := lib.SaveSource(first.Revision, s); err != secretErr {
		t.Errorf("unsafe failure: %v", err)
	}
	keys.fail = false
	c, err := lib.Load()
	if err != nil || c.Revision != first.Revision || c.Sources[0].Name != "work" {
		t.Fatal("failed save corrupted state")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() { _, err := lib.SaveSource(c.Revision, s); errs <- err })
	}
	wg.Wait()
	e1, e2 := <-errs, <-errs
	if (e1 == nil) == (e2 == nil) || (!errors.Is(e1, ErrRevision) && !errors.Is(e2, ErrRevision)) {
		t.Fatalf("unexpected concurrent results: %v %v", e1, e2)
	}
	if _, err := (Library{lib.Dir, &memorySecrets{}}).Load(); !errors.Is(err, secretErr) {
		t.Fatalf("missing secrets accepted: %v", err)
	}
}
