package profile

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"time"
)

var (
	ErrCheck   = errors.New("内核校验失败")
	ErrApply   = errors.New("内核应用失败")
	ErrRestore = errors.New("恢复上一版本失败")
)

// Hooks are synchronous. Check runs before changing config.yaml. Apply runs
// after installation and must return an error if activation/verification
// fails. On failure it is called again with the previous bytes (nil to stop
// after a failed first import). A nil Apply saves without marking known-good.
type Hooks struct {
	Check func(context.Context, []byte) error
	Apply func(context.Context, []byte) error
}

// callbackError preserves errors.Is/As without echoing untrusted YAML or
// unsanitized core output in a status message.
type callbackError struct{ stage, cause error }

func (e *callbackError) Error() string   { return e.stage.Error() }
func (e *callbackError) Unwrap() []error { return []error{e.stage, e.cause} }

// Open creates no default profile. If a prior process stopped after staging
// a candidate, roll it back only if that candidate is still on disk.
func Open(dir string) (*Workspace, error) {
	if dir == "" {
		return nil, errUnsafeFile
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = directory(dir, true); err != nil {
		return nil, err
	}
	w := &Workspace{dir: dir}
	state, err := w.state()
	if err != nil {
		return nil, err
	}
	if state.Pending != nil {
		lock, err := w.lock()
		if err != nil {
			return nil, err
		}
		defer lock.Close()
		if _, err = w.recoverPending(); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// Caller holds the workspace write lock.
func (w *Workspace) recoverPending() (versions, error) {
	state, err := w.state()
	if err != nil || state.Pending == nil {
		return state, err
	}
	if err = w.restore(state.Pending); err != nil && !errors.Is(err, ErrStale) {
		return versions{}, err
	}
	state.Pending = nil
	return state, w.saveState(state)
}

// Load returns nil, nil before the first import.
func (w *Workspace) Load() (*Document, error) {
	raw, err := readFile(w.Path())
	if err != nil || raw == nil {
		return nil, err
	}
	return Parse(raw)
}

// Preview always reads the actual disk contents. Use PreviewAt when the
// editor already knows which version it is modifying.
func (w *Workspace) Preview(candidate []byte) (*Preview, error) {
	return w.preview(nil, candidate)
}

func (w *Workspace) PreviewAt(baseVersion string, candidate []byte) (*Preview, error) {
	return w.preview(&baseVersion, candidate)
}

// Revise recomputes the display against the same on-disk file. Partial
// adoption of an external edit must never grant a fresh file identity.
func (w *Workspace) Revise(base *Preview, candidate []byte) (*Preview, error) {
	if base == nil || versionOf(base.base) != base.BaseVersion {
		return nil, ErrStale
	}
	if err := w.expectBase(base); err != nil {
		return nil, err
	}
	p, err := compare(base.base, candidate, true)
	if err != nil {
		return nil, err
	}
	p.stamp = base.stamp
	return p, nil
}

func (w *Workspace) preview(baseVersion *string, candidate []byte) (*Preview, error) {
	base, stamp, err := readSnapshot(w.Path())
	if err != nil {
		return nil, err
	}
	if baseVersion != nil && versionOf(base) != *baseVersion {
		return nil, ErrStale
	}
	p, err := compare(base, candidate, true)
	if err != nil {
		return nil, err
	}
	p.stamp = stamp
	return p, nil
}

// Apply confirms exactly this preview. It checks the disk version before the
// core check, immediately before installation and again after the callback.
func (w *Workspace) Apply(ctx context.Context, p *Preview, h Hooks) (*Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.next == nil || versionOf(p.base) != p.BaseVersion || digest(p.next) != p.Version {
		return nil, ErrStale
	}
	// Public display fields can be changed by UI code. Bind confirmation
	// to the actual reviewed diff as well as the candidate bytes.
	review, err := compare(p.base, p.next, true)
	if err != nil || p.InvalidBase != review.InvalidBase || !reflect.DeepEqual(p.Hunks, review.Hunks) {
		return nil, ErrStale
	}
	review.stamp = p.stamp
	p = review
	lock, err := w.lock()
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	state, err := w.recoverPending()
	if err != nil {
		return nil, err
	}
	if err = w.expectBase(p); err != nil {
		return nil, err
	}
	if h.Check != nil {
		if err = h.Check(ctx, p.Raw()); err != nil {
			return nil, &callbackError{ErrCheck, err}
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = w.expectBase(p); err != nil {
		return nil, err
	}

	changed := p.BaseVersion != p.Version
	if changed {
		if err = w.snapshot(p.base); err != nil {
			return nil, err
		}
		journal := state
		journal.Pending = &pending{p.BaseVersion, p.Version}
		if err = w.saveState(journal); err != nil {
			return nil, err
		}
		err = atomicWrite(w.Path(), p.next, func() error {
			if e := ctx.Err(); e != nil {
				return e
			}
			return w.expectBase(p)
		})
		if err != nil {
			return nil, errors.Join(err, w.saveState(state))
		}
	}

	fail := func(cause error) (*Document, error) {
		if changed {
			restoreErr := w.restore(&pending{p.BaseVersion, p.Version})
			if restoreErr == nil || errors.Is(restoreErr, ErrStale) {
				restoreErr = errors.Join(restoreErr, w.saveState(state))
			}
			if restoreErr != nil {
				cause = errors.Join(cause, ErrRestore, restoreErr)
			}
		}
		if h.Apply != nil {
			// Cancellation of the operation must not cancel compensation.
			recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if e := h.Apply(recovery, bytes.Clone(p.base)); e != nil {
				cause = errors.Join(cause, &callbackError{ErrRestore, e})
			}
		}
		return nil, cause
	}
	next := state
	if h.Apply != nil {
		if err = h.Apply(ctx, p.Raw()); err != nil {
			return fail(&callbackError{ErrApply, err})
		}
		if err = ctx.Err(); err != nil {
			return fail(err)
		}
		if err = w.expect(p.Version); err != nil {
			return fail(err)
		}
		if err = w.snapshot(p.next); err != nil {
			return fail(err)
		}
		next.LastGood = p.Version
	}
	if changed && !p.InvalidBase && p.base != nil {
		next.History = []Revision{{p.BaseVersion, time.Now().UTC()}}
		for _, r := range state.History {
			if r.Version != p.BaseVersion && r.Version != p.Version {
				next.History = append(next.History, r)
			}
		}
	}
	if err = ctx.Err(); err != nil {
		return fail(err)
	}
	if err = w.expect(p.Version); err != nil {
		return fail(err)
	}
	if changed || h.Apply != nil {
		if err = w.saveState(next); err != nil {
			return fail(err)
		}
	}
	return Parse(p.next)
}

// MarkGood records independent successful runtime verification of an already
// saved file. An external edit or an intervening apply invalidates the result.
func (w *Workspace) MarkGood(version string) error {
	lock, err := w.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	state, err := w.recoverPending()
	if err != nil {
		return err
	}
	d, err := w.Load()
	if err != nil {
		return err
	}
	if d == nil || d.Version != version {
		return ErrStale
	}
	if err = w.snapshot(d.Raw); err != nil {
		return err
	}
	if err = w.expect(version); err != nil {
		return err
	}
	state.LastGood = version
	return w.saveState(state)
}

func (w *Workspace) LastGood() (*Document, error) {
	state, err := w.state()
	if err != nil || state.LastGood == "" {
		return nil, err
	}
	return w.readSnapshot(state.LastGood)
}

// History lists previous distinct versions newest first.
func (w *Workspace) History() ([]Revision, error) {
	state, err := w.state()
	return state.History, err
}

func (w *Workspace) readSnapshot(version string) (*Document, error) {
	raw, err := w.snapshotBytes(version)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// ReadVersion loads an active, historical or last-known-good source for
// accurate navigation when Resolve cannot map an old location uniquely.
func (w *Workspace) ReadVersion(version string) (*Document, error) {
	if !versionName.MatchString(version) {
		return nil, ErrHistory
	}
	raw, err := readFile(w.Path())
	if err != nil {
		return nil, err
	}
	if versionOf(raw) == version {
		return Parse(raw)
	}
	state, err := w.state()
	if err != nil {
		return nil, err
	}
	if state.LastGood == version {
		return w.readSnapshot(version)
	}
	for _, r := range state.History {
		if r.Version == version {
			return w.readSnapshot(version)
		}
	}
	return nil, ErrHistory
}

// PreviewRollback follows the same confirmation and validation path as edits.
func (w *Workspace) PreviewRollback(version string) (*Preview, error) {
	previous, err := w.ReadVersion(version)
	if err != nil {
		return nil, err
	}
	return w.Preview(previous.Raw)
}
