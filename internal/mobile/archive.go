// Package mobile owns the phone workspace. The native VPN service, not the
// foreground window, is authoritative for all active connections and routes.
package mobile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"

	"nelan/internal/profile"
	"nelan/internal/store"
)

const (
	maxYAML      = 2 << 20
	indexKey     = "nelan.mobile.versions.v1"
	filePrefix   = "nelan.mobile.yaml."
	keepVersions = 10
)

var (
	errStorage = errors.New("无法读取或保存本机配置，请检查系统安全存储和设备锁定状态")
	errSource  = errors.New("请使用非空、有效的 UTF-8 YAML，大小不超过 2 MiB")
)

type revision struct {
	Version string
	Saved   time.Time
}

// The index fits in one small platform secret. Each full document is a
// content-addressed secret (large values use store.SecretStore's vault).
// Pending is only written after explicit approval, before a native mutation.
// After a crash, only the service reporting that exact revision can commit it.
type index struct {
	Current  revision
	History  []revision
	LastGood string
	Pending  *pending
}

type pending struct {
	revision
	Mode, PackageName string
}

func version(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func validVersion(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func readIndex(s store.Secrets) (index, error) {
	b, err := s.Get(indexKey)
	if errors.Is(err, mygo.ErrSecretNotFound) || err == nil && len(b) == 0 {
		return index{}, nil
	}
	var i index
	if err != nil || json.Unmarshal(b, &i) != nil || len(i.History) > keepVersions ||
		i.Current.Version != "" && !validVersion(i.Current.Version) ||
		i.LastGood != "" && !validVersion(i.LastGood) ||
		i.Pending != nil && !validVersion(i.Pending.Version) {
		return index{}, errStorage
	}
	for _, r := range i.History {
		if !validVersion(r.Version) {
			return index{}, errStorage
		}
	}
	return i, nil
}

func (i index) write(s store.Secrets) error {
	b, err := json.Marshal(i)
	if err != nil || len(b) > mygo.MaxSecretSize || s.Set(indexKey, b) != nil {
		return errStorage
	}
	return nil
}

func (i index) uses(id string) bool {
	if id == "" {
		return false
	}
	return id == i.Current.Version || id == i.LastGood || i.Pending != nil && i.Pending.Version == id || slices.ContainsFunc(i.History, func(r revision) bool { return r.Version == id })
}

func (i index) promote(next revision, verified bool) index {
	prev := i.Current
	i.Pending = nil
	if prev.Version != next.Version {
		h := make([]revision, 0, keepVersions)
		if prev.Version != "" {
			h = append(h, prev)
		}
		for _, r := range i.History {
			if r.Version != next.Version && r.Version != prev.Version && len(h) < keepVersions {
				h = append(h, r)
			}
		}
		i.History = h
		i.Current = next
	}
	if verified {
		i.LastGood = next.Version
	}
	return i
}

// Delete only after the new index has been committed. A failed cleanup can
// leave an unreferenced secret but cannot damage the known working document.
func (i index) prune(s store.Secrets, previous index) {
	remove := func(id string) {
		if id != "" && !i.uses(id) {
			_ = s.Delete(filePrefix + id)
		}
	}
	remove(previous.LastGood)
	if previous.Pending != nil {
		remove(previous.Pending.Version)
	}
	for _, r := range previous.History {
		remove(r.Version)
	}
}

func loadDocument(s store.Secrets, id string) (*profile.Document, error) {
	if id == "" {
		return nil, nil
	}
	if !validVersion(id) {
		return nil, errStorage
	}
	raw, err := s.Get(filePrefix + id)
	if err != nil || len(raw) > maxYAML || version(raw) != id {
		return nil, errStorage
	}
	d, err := profile.Parse(raw)
	if err != nil {
		return nil, errStorage
	}
	return d, nil
}

func saveDocument(s store.Secrets, d *profile.Document) error {
	if d == nil || len(d.Raw) > maxYAML || len(d.Raw) == 0 || !utf8.Valid(d.Raw) || version(d.Raw) != d.Version {
		return errSource
	}
	key := filePrefix + d.Version
	if s.Set(key, d.Raw) != nil {
		return errStorage
	}
	// Read back before handing ownership to a process which may outlive us.
	stored, err := s.Get(key)
	if err != nil || !bytes.Equal(stored, d.Raw) {
		return errStorage
	}
	return nil
}
