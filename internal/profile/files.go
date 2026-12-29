package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Revision is a previous on-disk version, not proof of a successful core load.
type Revision struct {
	Version string
	SavedAt time.Time
}

type pending struct{ Before, After string }
type versions struct {
	History  []Revision
	LastGood string
	Pending  *pending
}

var (
	ErrBusy       = errors.New("另一个配置操作正在进行")
	ErrStale      = errors.New("配置或预览版本已变化，请重新预览")
	ErrHistory    = errors.New("配置历史不存在或已损坏")
	errUnsafeFile = errors.New("配置路径不是常规文件或目录")
	versionName   = regexp.MustCompile("^[a-f0-9]{64}$")
)

// Workspace contains exactly one active config.yaml. Private snapshots are
// inert data and are never implicitly merged into the running profile.
type Workspace struct{ dir string }

func (w *Workspace) Path() string       { return filepath.Join(w.dir, "config.yaml") }
func (w *Workspace) historyDir() string { return filepath.Join(w.dir, ".profile-history") }
func (w *Workspace) index() string      { return filepath.Join(w.historyDir(), "versions.json") }

func directory(path string, create bool) error {
	if create {
		if err := os.MkdirAll(path, 0700); err != nil {
			return err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errUnsafeFile
	}
	return nil
}

// readFile distinguishes an absent profile (nil) from an existing empty file.
func readFile(path string) ([]byte, error) {
	raw, _, err := readSnapshot(path)
	return raw, err
}

// Stat the opened file itself so its identity survives a later replacement.
func readSnapshot(path string) ([]byte, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errUnsafeFile
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	stamp, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !stamp.Mode().IsRegular() || !os.SameFile(info, stamp) {
		return nil, nil, ErrStale
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	return raw, stamp, nil
}

// ExportPrivate writes an explicitly chosen export with the same private
// permissions as the live profile. It must not replace workspace state.
func (w *Workspace) ExportPrivate(path string, raw []byte) error {
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	dest, err := filepath.Abs(filepath.Join(dir, filepath.Base(path)))
	if err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(w.dir)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(filepath.Join(root, ".profile-history"), dest); err == nil && filepath.IsLocal(rel) {
		return errUnsafeFile
	}
	if rel, err := filepath.Rel(filepath.Join(root, "config.yaml"), dest); err == nil && rel == "." {
		return errUnsafeFile
	}
	return atomicWrite(dest, raw, nil)
}

// Same-directory write. Check the current bytes after staging and syncing,
// immediately before the atomic rename, to catch edits during a slow check.
func atomicWrite(path string, raw []byte, check func() error) error {
	f, err := privateTemp(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if check != nil {
		if err = check(); err != nil {
			return err
		}
	}
	return os.Rename(f.Name(), path)
}

func (w *Workspace) lock() (*os.File, error) {
	if err := directory(w.historyDir(), true); err != nil {
		return nil, err
	}
	path := filepath.Join(w.historyDir(), "write.lock")
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errUnsafeFile
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = tryLock(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil // Closing releases the advisory lock even on process exit.
}

func (w *Workspace) state() (versions, error) {
	if err := directory(w.historyDir(), false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return versions{}, nil
		}
		return versions{}, err
	}
	data, err := readFile(w.index())
	if err != nil || data == nil {
		return versions{}, err
	}
	var state versions
	if err = json.Unmarshal(data, &state); err != nil {
		return versions{}, ErrHistory
	}
	for _, r := range state.History {
		if !versionName.MatchString(r.Version) {
			return versions{}, ErrHistory
		}
	}
	if state.LastGood != "" && !versionName.MatchString(state.LastGood) {
		return versions{}, ErrHistory
	}
	if p := state.Pending; p != nil && (!versionName.MatchString(p.After) || p.Before != "" && !versionName.MatchString(p.Before)) {
		return versions{}, ErrHistory
	}
	return state, nil
}

func (w *Workspace) saveState(state versions) error {
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return atomicWrite(w.index(), b, nil)
}

func (w *Workspace) snapshot(raw []byte) error {
	if raw == nil {
		return nil
	}
	path := filepath.Join(w.historyDir(), digest(raw)+".snapshot")
	existing, err := readFile(path)
	if err != nil {
		return err
	}
	if existing != nil {
		if !bytes.Equal(existing, raw) {
			return ErrHistory
		}
		return nil
	}
	return atomicWrite(path, raw, nil)
}

func (w *Workspace) snapshotBytes(version string) ([]byte, error) {
	if !versionName.MatchString(version) {
		return nil, ErrHistory
	}
	if err := directory(w.historyDir(), false); err != nil {
		return nil, err
	}
	b, err := readFile(filepath.Join(w.historyDir(), version+".snapshot"))
	if err != nil {
		return nil, err
	}
	if b == nil || digest(b) != version {
		return nil, ErrHistory
	}
	return b, nil
}

func versionOf(b []byte) string {
	if b == nil {
		return ""
	}
	return digest(b)
}

func (w *Workspace) expect(version string) error {
	active, err := readFile(w.Path())
	if err != nil {
		return err
	}
	if versionOf(active) != version {
		return ErrStale
	}
	return nil
}

func (w *Workspace) expectBase(p *Preview) error {
	raw, info, err := readSnapshot(w.Path())
	if err != nil {
		return err
	}
	if versionOf(raw) != p.BaseVersion {
		return ErrStale
	}
	if p.stamp != nil && (info == nil || !os.SameFile(info, p.stamp) || !info.ModTime().Equal(p.stamp.ModTime())) {
		return ErrStale
	}
	return nil
}

func (w *Workspace) restore(p *pending) error {
	raw, err := readFile(w.Path())
	if err != nil {
		return err
	}
	switch versionOf(raw) {
	case p.Before:
		return nil
	case p.After:
		if p.Before == "" {
			return os.Remove(w.Path())
		}
		prior, err := w.snapshotBytes(p.Before)
		if err != nil {
			return err
		}
		return atomicWrite(w.Path(), prior, func() error { return w.expect(p.After) })
	default:
		// A third party saved another file. Its bytes must win.
		return ErrStale
	}
}
