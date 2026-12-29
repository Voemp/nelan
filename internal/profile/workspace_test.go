package profile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	v1 = "# original\r\nmixed-port: 7890\r\nsecret: fixtureOld"
	v2 = "# reviewed\r\nmixed-port: 7891\r\nsecret: fixtureNew"
	v3 = "# external\r\nmixed-port: 7892\r\nsecret: fixtureExternal"
)

func mustOpen(t *testing.T, dir string) *Workspace {
	t.Helper()
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func fresh(t *testing.T) *Workspace {
	t.Helper()
	return mustOpen(t, filepath.Join(t.TempDir(), "工作区"))
}

func preview(t *testing.T, w *Workspace, raw string) *Preview {
	t.Helper()
	p, err := w.Preview([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func save(t *testing.T, w *Workspace, raw string, h Hooks) *Document {
	t.Helper()
	d, err := w.Apply(t.Context(), preview(t, w, raw), h)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func writeExternal(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0600); err != nil {
		t.Fatal(err)
	}
}

func assertDisk(t *testing.T, w *Workspace, want string) {
	t.Helper()
	b, err := os.ReadFile(w.Path())
	if want == "" {
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal("expected no active file")
		}
	} else if err != nil || string(b) != want {
		t.Fatalf("unexpected disk version %s (%v)", versionOf(b), err)
	}
}

func okHook(context.Context, []byte) error { return nil }

func TestWorkspaceLifecycleAndVersionedRollback(t *testing.T) {
	w := fresh(t)
	if d, err := w.Load(); d != nil || err != nil {
		t.Fatal("created default profile")
	}
	if d, err := w.LastGood(); d != nil || err != nil {
		t.Fatal("unexpected known good")
	}
	if history, err := w.History(); len(history) != 0 || err != nil {
		t.Fatal("unexpected history")
	}
	writeExternal(t, filepath.Join(w.dir, "config.json"), "unchanged")
	p, err := w.PreviewAt("", []byte(v1))
	if err != nil {
		t.Fatal(err)
	}
	assertDisk(t, w, "")
	var checked, applied bool
	initial, err := w.Apply(t.Context(), p, Hooks{
		Check: func(_ context.Context, b []byte) error {
			if string(b) != v1 {
				t.Fatal("bad check bytes")
			}
			assertDisk(t, w, "")
			b[0] = '!'
			checked = true
			return nil
		},
		Apply: func(_ context.Context, b []byte) error {
			if !checked || string(b) != v1 {
				t.Fatal("wrong callback order or shared buffer")
			}
			assertDisk(t, w, v1)
			b[0] = '!'
			applied = true
			return nil
		},
	})
	if err != nil || !applied || string(initial.Raw) != v1 {
		t.Fatal("initial activation", err)
	}
	initial.Raw[0] = '!'
	assertDisk(t, w, v1)
	saved := save(t, w, v2, Hooks{})
	w = mustOpen(t, w.dir)
	good, err := w.LastGood()
	if err != nil || string(good.Raw) != v1 {
		t.Fatal("save-only advanced known-good", err)
	}
	if err = w.MarkGood(initial.Version); !errors.Is(err, ErrStale) {
		t.Fatal("stale verification accepted")
	}
	if err = w.MarkGood(saved.Version); err != nil {
		t.Fatal(err)
	}
	good, err = w.LastGood()
	if err != nil || string(good.Raw) != v2 {
		t.Fatal("failed to persist known-good", err)
	}
	third := save(t, w, v3, Hooks{Apply: okHook})
	history, err := w.History()
	if err != nil || len(history) != 2 || history[0].Version != saved.Version || history[1].Version != initial.Version || history[0].SavedAt.IsZero() {
		t.Fatal("bad history", err)
	}
	rollback, err := w.PreviewRollback(initial.Version)
	if err != nil || rollback.BaseVersion != third.Version || string(rollback.Raw()) != v1 {
		t.Fatal("bad rollback preview", err)
	}
	assertDisk(t, w, v3)
	if _, err = w.Apply(t.Context(), rollback, Hooks{Apply: okHook}); err != nil {
		t.Fatal(err)
	}
	assertDisk(t, w, v1)
	history, err = w.History()
	if err != nil || len(history) != 2 || history[0].Version != third.Version || history[1].Version != saved.Version {
		t.Fatal("rollback destroyed history")
	}
	if _, err = w.Apply(t.Context(), rollback, Hooks{}); !errors.Is(err, ErrStale) {
		t.Fatal("stale confirmation accepted twice")
	}
	raw, err := os.ReadFile(filepath.Join(w.dir, "config.json"))
	if err != nil || string(raw) != "unchanged" {
		t.Error("touched application preferences")
	}
	index, err := os.ReadFile(w.index())
	if err != nil || bytes.Contains(index, []byte("fixture")) {
		t.Fatal("sensitive content in index")
	}
	err = filepath.WalkDir(w.dir, func(path string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(path, ".tmp") {
			t.Error("temp file left behind")
		}
		if runtime.GOOS != "windows" {
			info, err := e.Info()
			if err != nil {
				return err
			}
			if info.Mode().Perm()&0077 != 0 {
				t.Error("unsafe permissions", e.Name())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceRejectsStaleOrChangedPreviews(t *testing.T) {
	w := fresh(t)
	a := save(t, w, v1, Hooks{})
	for _, mutate := range []func(*Preview){
		func(p *Preview) { p.BaseVersion = "" },
		func(p *Preview) { p.Version = "other" },
		func(p *Preview) { p.Hunks[0].Lines[0].Text = "tampered" },
		func(p *Preview) { p.Hunks = nil },
	} {
		p := preview(t, w, v2)
		mutate(p)
		if _, err := w.Apply(t.Context(), p, Hooks{}); !errors.Is(err, ErrStale) {
			t.Error("accepted forged confirmation")
		}
		assertDisk(t, w, v1)
	}
	p := preview(t, w, v2)
	writeExternal(t, w.Path(), v3)
	if _, err := w.PreviewAt(a.Version, []byte(v2)); !errors.Is(err, ErrStale) {
		t.Error("stale draft base")
	}
	if _, err := w.Apply(t.Context(), p, Hooks{Check: func(context.Context, []byte) error {
		t.Error("checked stale candidate")
		return nil
	}}); !errors.Is(err, ErrStale) {
		t.Error("overwrote external edit")
	}
	assertDisk(t, w, v3)
	if err := os.Remove(w.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Apply(t.Context(), p, Hooks{}); !errors.Is(err, ErrStale) {
		t.Error("resurrected deleted file")
	}
	assertDisk(t, w, "")
}

func TestWorkspaceCheckAndApplyFailures(t *testing.T) {
	w := fresh(t)
	prior := save(t, w, v1, Hooks{Apply: okHook})
	p := preview(t, w, v2)
	sensitive := errors.New("fixtureSecretInCoreOutput")
	_, err := w.Apply(t.Context(), p, Hooks{Check: func(context.Context, []byte) error { return sensitive }, Apply: func(context.Context, []byte) error {
		t.Fatal("applied after failed check")
		return nil
	}})
	if !errors.Is(err, ErrCheck) || !errors.Is(err, sensitive) || strings.Contains(err.Error(), "fixtureSecret") {
		t.Error("check error was lost or leaked")
	}
	assertDisk(t, w, v1)
	for _, recoveryFails := range []bool{false, true} {
		calls := 0
		ctx, cancel := context.WithCancel(t.Context())
		p = preview(t, w, v2)
		_, err = w.Apply(ctx, p, Hooks{Apply: func(ctx context.Context, b []byte) error {
			calls++
			if calls == 1 {
				assertDisk(t, w, v2)
				cancel()
				return sensitive
			}
			assertDisk(t, w, v1)
			if string(b) != v1 || ctx.Err() != nil {
				t.Error("failed to compensate after caller cancellation")
			}
			if recoveryFails {
				return sensitive
			}
			return nil
		}})
		cancel()
		if calls != 2 || !errors.Is(err, ErrApply) || !errors.Is(err, sensitive) || errors.Is(err, ErrRestore) != recoveryFails || strings.Contains(err.Error(), "fixtureSecret") {
			t.Fatalf("failed compensation status %v", err)
		}
		assertDisk(t, w, v1)
		if _, e := w.Apply(t.Context(), p, Hooks{}); !errors.Is(e, ErrStale) {
			t.Error("a restored file requires fresh review")
		}
		if good, err := w.LastGood(); err != nil || good.Version != prior.Version {
			t.Fatal("failed activation marked good")
		}
		if history, err := w.History(); err != nil || len(history) != 0 {
			t.Fatal("failed activation left revision")
		}
	}
}

func TestExternalIdenticalReplacementStillInvalidatesSelection(t *testing.T) {
	w := fresh(t)
	current := save(t, w, v1, Hooks{})
	p, err := w.PreviewAt(current.Version, []byte(v2))
	if err != nil {
		t.Fatal(err)
	}
	selected, err := p.Select(1)
	if err != nil {
		t.Fatal(err)
	}
	if err = atomicWrite(w.Path(), []byte(v1), nil); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []*Preview{p, selected} {
		if _, err = w.Apply(t.Context(), stale, Hooks{}); !errors.Is(err, ErrStale) {
			t.Error("same bytes, replaced file must require new review")
		}
	}
	p = preview(t, w, v2)
	changed := p.stamp.ModTime().Add(-time.Minute)
	if err = os.Chtimes(w.Path(), changed, changed); err != nil {
		t.Fatal(err)
	}
	if _, err = w.Apply(t.Context(), p, Hooks{}); !errors.Is(err, ErrStale) {
		t.Error("changed modification time must require new review")
	}
	assertDisk(t, w, v1)
}

func TestFailedFirstImportStopsAndRemovesCandidate(t *testing.T) {
	w := fresh(t)
	calls := 0
	_, err := w.Apply(t.Context(), preview(t, w, v1), Hooks{Apply: func(_ context.Context, b []byte) error {
		calls++
		if b == nil {
			assertDisk(t, w, "")
			return nil
		}
		return errors.New("activation failed")
	}})
	if calls != 2 || !errors.Is(err, ErrApply) {
		t.Fatal("expected stop after failed first import", err)
	}
	w = mustOpen(t, w.dir)
	assertDisk(t, w, "")
	if good, err := w.LastGood(); err != nil || good != nil {
		t.Fatal("failed first import marked good")
	}
}

func TestExternalEditsDuringCallbacksArePreserved(t *testing.T) {
	for _, stage := range []string{"check", "apply"} {
		t.Run(stage, func(t *testing.T) {
			w := fresh(t)
			save(t, w, v1, Hooks{Apply: okHook})
			calls := 0
			_, err := w.Apply(t.Context(), preview(t, w, v2), Hooks{
				Check: func(context.Context, []byte) error {
					if stage == "check" {
						writeExternal(t, w.Path(), v3)
					}
					return nil
				},
				Apply: func(_ context.Context, raw []byte) error {
					calls++
					if string(raw) == v2 {
						writeExternal(t, w.Path(), v3)
					}
					return nil
				},
			})
			if !errors.Is(err, ErrStale) || stage == "check" && calls != 0 || stage == "apply" && calls != 2 {
				t.Fatal("concurrent edit missed", err)
			}
			assertDisk(t, mustOpen(t, w.dir), v3)
			if good, err := w.LastGood(); err != nil || string(good.Raw) != v1 {
				t.Fatal("changed previously verified source")
			}
		})
	}
}

func TestConcurrentWorkspaceAndCrashRecovery(t *testing.T) {
	w := fresh(t)
	a := save(t, w, v1, Hooks{Apply: okHook})
	other := mustOpen(t, w.dir)
	p := preview(t, w, v2)
	_, err := w.Apply(t.Context(), p, Hooks{Check: func(ctx context.Context, _ []byte) error {
		if _, e := other.Apply(ctx, p, Hooks{}); !errors.Is(e, ErrBusy) {
			t.Error("second writer entered", e)
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertDisk(t, w, v2)
	state, err := w.state()
	if err != nil {
		t.Fatal(err)
	}
	state.Pending = &pending{a.Version, p.Version}
	if err = w.saveState(state); err != nil {
		t.Fatal(err)
	}
	assertDisk(t, mustOpen(t, w.dir), v1)
	if err = w.saveState(state); err != nil {
		t.Fatal(err)
	}
	writeExternal(t, w.Path(), v3)
	assertDisk(t, mustOpen(t, w.dir), v3)
	state.Pending = &pending{"", versionOf([]byte(v3))}
	if err = w.saveState(state); err != nil {
		t.Fatal(err)
	}
	assertDisk(t, mustOpen(t, w.dir), "")
}

func TestRestoreInvalidExternalSourceAndCheckHistoryIntegrity(t *testing.T) {
	w := fresh(t)
	good := save(t, w, v1, Hooks{Apply: okHook})
	writeExternal(t, w.Path(), "secret: [fixtureBroken")
	if _, err := w.Load(); err == nil {
		t.Fatal("accepted damaged YAML")
	}
	p, err := w.PreviewRollback(good.Version)
	if err != nil || !p.InvalidBase {
		t.Fatal("couldn't safely replace damaged external file", err)
	}
	removed := 0
	for _, h := range p.Hunks {
		for _, line := range h.Lines {
			if line.Kind == "-" {
				removed++
				if line.Text != hidden {
					t.Fatal("damaged source was displayed")
				}
			}
		}
	}
	if removed != 1 {
		t.Fatal("expected one masked damaged line")
	}
	if _, err = w.Apply(t.Context(), p, Hooks{}); err != nil {
		t.Fatal(err)
	}
	assertDisk(t, w, v1)
	save(t, w, v2, Hooks{})
	writeExternal(t, filepath.Join(w.historyDir(), good.Version+".snapshot"), v3)
	if _, err = w.LastGood(); !errors.Is(err, ErrHistory) {
		t.Fatal("tampered snapshot accepted")
	}
	if _, err = w.PreviewRollback(good.Version); !errors.Is(err, ErrHistory) {
		t.Fatal("tampered history accepted")
	}
	if _, err = w.ReadVersion("../config.yaml"); !errors.Is(err, ErrHistory) {
		t.Fatal("invalid version accepted")
	}
	assertDisk(t, w, v2)
}

func TestConcurrentWriterCannotCommitOverPendingActivation(t *testing.T) {
	w := fresh(t)
	save(t, w, v1, Hooks{Apply: okHook})
	p := preview(t, w, v2)
	other := mustOpen(t, w.dir)
	second := preview(t, other, v3)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := w.Apply(t.Context(), p, Hooks{Apply: func(ctx context.Context, raw []byte) error {
			if string(raw) != v2 {
				return nil
			}
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("activation stopped before callback: %v", err)
	case <-entered:
	}
	if _, err := other.Apply(t.Context(), second, Hooks{}); !errors.Is(err, ErrBusy) {
		t.Error("second writer entered during activation", err)
	}
	if _, err := Open(w.dir); !errors.Is(err, ErrBusy) {
		t.Error("Open mistook ongoing activation for interrupted operation", err)
	}
	good, err := other.LastGood()
	if err != nil || string(good.Raw) != v1 {
		t.Error("pending candidate marked good before callback returned")
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if _, err = other.Apply(t.Context(), second, Hooks{}); !errors.Is(err, ErrStale) {
		t.Error("outdated preview accepted", err)
	}
	assertDisk(t, w, v2)
}

func TestCanceledCommitAndStorageFailureCompensate(t *testing.T) {
	for _, stage := range []string{"before", "check", "apply", "snapshot"} {
		t.Run(stage, func(t *testing.T) {
			w := fresh(t)
			save(t, w, v1, Hooks{Apply: okHook})
			p := preview(t, w, v2)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if stage == "before" {
				cancel()
			}
			var activations []string
			_, err := w.Apply(ctx, p, Hooks{
				Check: func(context.Context, []byte) error {
					if stage == "check" {
						cancel()
					}
					return nil
				},
				Apply: func(ctx context.Context, raw []byte) error {
					activations = append(activations, versionOf(raw))
					if string(raw) == v1 {
						if ctx.Err() != nil {
							t.Error("canceled recovery")
						}
						assertDisk(t, w, v1)
						return nil
					}
					switch stage {
					case "apply":
						cancel()
					case "snapshot":
						if e := os.Mkdir(filepath.Join(w.historyDir(), p.Version+".snapshot"), 0700); e != nil {
							t.Fatal(e)
						}
					}
					return nil
				},
			})
			if stage == "snapshot" {
				if !errors.Is(err, errUnsafeFile) {
					t.Error("snapshot failure was ignored", err)
				}
			} else if !errors.Is(err, context.Canceled) {
				t.Error("cancellation ignored", err)
			}
			if stage == "before" || stage == "check" {
				if len(activations) != 0 {
					t.Error("activated canceled candidate")
				}
			} else if len(activations) != 2 || activations[0] != p.Version || activations[1] != p.BaseVersion {
				t.Error("did not restore runtime")
			}
			assertDisk(t, mustOpen(t, w.dir), v1)
			if history, e := w.History(); e != nil || len(history) != 0 {
				t.Error("unsuccessful change entered history")
			}
			if good, e := w.LastGood(); e != nil || good.Version != p.BaseVersion {
				t.Error("unsuccessful change marked good")
			}
		})
	}
}

func TestAtomicWriteRefusedAtLastCheck(t *testing.T) {
	w := fresh(t)
	writeExternal(t, w.Path(), v1)
	err := atomicWrite(w.Path(), []byte(v2), func() error {
		writeExternal(t, w.Path(), v3)
		return ErrStale
	})
	if !errors.Is(err, ErrStale) {
		t.Fatal("late check failure ignored", err)
	}
	assertDisk(t, w, v3)
	if entries, e := os.ReadDir(w.dir); e != nil || len(entries) != 1 {
		t.Error("temporary file left after refused rename")
	}
}

func TestDamagedHistoryNeverOverwritesActiveFile(t *testing.T) {
	for _, data := range []string{"[", `{"LastGood":"../invalid"}`, `{"History":[{"Version":"../invalid"}]}`, `{"Pending":{"After":"../invalid"}}`} {
		w := fresh(t)
		save(t, w, v1, Hooks{Apply: okHook})
		writeExternal(t, w.index(), data)
		if _, err := Open(w.dir); !errors.Is(err, ErrHistory) {
			t.Fatal("invalid index accepted", err)
		}
		if _, err := w.Apply(t.Context(), preview(t, w, v2), Hooks{}); !errors.Is(err, ErrHistory) {
			t.Fatal("wrote through damaged index", err)
		}
		assertDisk(t, w, v1)
	}
}
