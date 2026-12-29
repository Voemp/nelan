package mobile

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"nelan/internal/profile"
	"nelan/internal/store"
)

type testKeyring struct {
	mu   sync.Mutex
	keys map[string][]byte
	fail string
}

func (s *testKeyring) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.keys[key]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return bytes.Clone(b), nil
}
func (s *testKeyring) Set(key string, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key == s.fail || len(b) > mygo.MaxSecretSize {
		return errors.New("storage failure")
	}
	if s.keys == nil {
		s.keys = make(map[string][]byte)
	}
	s.keys[key] = bytes.Clone(b)
	return nil
}
func (s *testKeyring) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.keys, key)
	return nil
}

func TestSealedConfigAndBoundedHistory(t *testing.T) {
	base := new(testKeyring)
	dir := t.TempDir()
	s := store.NewSecretStore(base, dir)
	i, err := readIndex(s)
	if err != nil || i.Current.Version != "" {
		t.Fatal(err)
	}
	var expected string
	for n := range 15 {
		raw := append(fmt.Appendf(nil, "# 配置 %d\r\nrules: [MATCH,DIRECT]\r\n# ", n), bytes.Repeat([]byte("private material "), 240)...)
		raw = bytes.Replace(raw, []byte("[MATCH,DIRECT]"), []byte("['MATCH,DIRECT']"), 1)
		d, err := profile.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := saveDocument(s, d); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			expected = d.Version
		}
		previous := i
		i = i.promote(revision{d.Version, time.Now().UTC()}, n == 0)
		if err = i.write(s); err != nil {
			t.Fatal(err)
		}
		i.prune(s, previous)
		i, err = readIndex(s)
		if err != nil {
			t.Fatal(err)
		}
		got, err := loadDocument(s, i.Current.Version)
		if err != nil || !bytes.Equal(got.Raw, raw) {
			t.Fatal("original lost", err)
		}
	}
	if len(i.History) != keepVersions || i.LastGood != expected {
		t.Fatal("lost known good")
	}
	if _, err := loadDocument(s, expected); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != keepVersions+2 {
		t.Fatalf("expected bounded encrypted snapshots: %d %v", len(files), err)
	}
	for _, entry := range files {
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil || bytes.Contains(raw, []byte("private material")) {
			t.Fatal("plaintext in vault", err)
		}
	}
	base.fail = indexKey
	if err := i.write(s); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
	base.fail = ""
	if err := s.Set(filePrefix+expected, []byte("mode: rule")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDocument(s, expected); !errors.Is(err, errStorage) {
		t.Fatal("substituted profile", err)
	}
}
