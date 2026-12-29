package mobile

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"time"
	"unicode/utf8"

	"nelan/internal/profile"
)

type candidate struct {
	Source    string
	Diff      *profile.Preview
	Next      *profile.Document
	LocalOnly bool
	Running   bool
	LiveBase  string
}

type intent int

const (
	saveOnly intent = iota
	connect
	recoverLast
	reload
)

func (m *session) prepare(ctx context.Context, source, base string, raw []byte) (*candidate, error) {
	if len(raw) == 0 || len(raw) > maxYAML || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, errSource
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.snapshot()
	if base != s.Index.Current.Version || !s.Known || s.Index.Pending != nil {
		return nil, profile.ErrStale
	}
	var before []byte
	if s.Document != nil {
		before = s.Document.Raw
	}
	diff, err := profile.Compare(before, raw)
	if err != nil {
		return nil, err
	}
	d, err := profile.Parse(diff.Raw())
	if err != nil {
		return nil, err
	}
	p := &candidate{Source: source, Diff: diff, Next: d, Running: s.Live.Running, LiveBase: s.Live.Revision}
	r, err := m.call(ctx, request{Op: "review", YAML: string(raw)})
	if err != nil {
		if m.platform != "ios" || r.Code != "review_unavailable" || s.Live.Running {
			return nil, err
		}
		// A disconnected iOS provider cannot always receive review messages.
		// Local validation never grants permission or implies kernel approval.
		p.LocalOnly = true
	}
	return p, nil
}

func (m *session) historical(ctx context.Context, id string) (*candidate, error) {
	s := m.snapshot()
	if !s.Index.uses(id) || s.Index.Pending != nil {
		return nil, profile.ErrStale
	}
	d, err := loadDocument(m.secrets, id)
	if err != nil || d == nil {
		return nil, errStorage
	}
	return m.prepare(ctx, "回退配置", s.Index.Current.Version, d.Raw)
}

func (m *session) partial(ctx context.Context, p *candidate, ids []int) (*candidate, error) {
	if p == nil || p.Diff == nil {
		return nil, profile.ErrSelection
	}
	if p.Running != m.snapshot().Live.Running || p.LiveBase != m.snapshot().Live.Revision {
		return nil, profile.ErrStale
	}
	subset, err := p.Diff.Select(ids...)
	if err != nil {
		return nil, err
	}
	return m.prepare(ctx, p.Source, p.Diff.BaseVersion, subset.Raw())
}

func (m *session) verifyCandidate(p *candidate, s *state) error {
	if p == nil || p.Next == nil || p.Diff == nil || p.Diff.Version != p.Next.Version ||
		p.Diff.BaseVersion != s.Index.Current.Version || p.Running != s.Live.Running || p.LiveBase != s.Live.Revision ||
		!bytes.Equal(p.Next.Raw, p.Diff.Raw()) || version(p.Next.Raw) != p.Next.Version || s.Index.Pending != nil {
		return profile.ErrStale
	}
	if !s.Known || s.Live.State == "starting" || s.Live.State == "stopping" {
		return errTransport
	}
	if s.Live.Running && (s.Live.Revision != s.Index.Current.Version || p.LocalOnly) {
		return errRunning
	}
	var before []byte
	if s.Document != nil {
		before = s.Document.Raw
	}
	actual, err := profile.Compare(before, p.Next.Raw)
	if err != nil || !reflect.DeepEqual(actual.Hunks, p.Diff.Hunks) {
		return profile.ErrStale
	}
	return nil
}

// commit never authorizes a system change on preview, foreground resume, or
// startup. Call only from a confirmation bound to this candidate and scope.
func (m *session) commit(ctx context.Context, p *candidate, how intent, choose scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if how != saveOnly {
		m.acquiring.Store(true)
		defer m.acquiring.Store(false)
		if m.remote != nil && m.remote() {
			return errRemote
		}
	}
	if err := m.refreshLocked(ctx); err != nil {
		return err
	}
	s := m.snapshot()
	if err := m.verifyCandidate(p, s); err != nil {
		return err
	}
	d := p.Next
	i := s.Index
	next := revision{Version: d.Version, Saved: time.Now().UTC()}
	q := request{YAML: string(d.Raw), Revision: d.Version}
	switch how {
	case saveOnly:
		if s.Live.Running {
			return errRunning
		}
	case connect, recoverLast:
		if s.Live.Running {
			return errRunning
		}
		if err := choose.validate(m.platform); err != nil {
			return err
		}
		q.Op = "start"
		if how == recoverLast {
			if i.LastGood != d.Version {
				return profile.ErrStale
			}
			if m.platform == "android" {
				q.Op = "recover"
			}
		}
		q.Mode, q.PackageName, q.RootConfirmed = choose.Mode, choose.PackageName, choose.RootConfirmed
	case reload:
		if !s.Live.Running {
			return errRunning
		}
		q.Op = "reload"
		q.Base = s.Live.Revision
	default:
		return profile.ErrSelection
	}
	if how != saveOnly && !mobileDNS(d) {
		return errDNS
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !i.uses(d.Version) {
		if err := saveDocument(m.secrets, d); err != nil {
			return err
		}
	} else if _, err := loadDocument(m.secrets, d.Version); err != nil {
		return err
	}
	if how == saveOnly {
		updated := i.promote(next, false)
		if err := updated.write(m.secrets); err != nil {
			return err
		}
		updated.prune(m.secrets, i)
		m.publish(updated, d, s.Live, "")
		return nil
	}
	i.Pending = &pending{next, q.Mode, q.PackageName}
	if how == reload {
		i.Pending.Mode, i.Pending.PackageName = s.Live.Mode, s.Live.PackageName
	}
	if err := i.write(m.secrets); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return m.reconcile(ctx, p, err)
	}
	if m.remote != nil && m.remote() {
		return m.reconcile(ctx, p, errRemote)
	}
	r, err := m.call(ctx, q)
	if err != nil {
		return m.reconcile(ctx, p, err)
	}
	if !r.Running || r.Revision != q.Revision {
		return m.reconcile(ctx, p, errNative)
	}
	if r.Mode != i.Pending.Mode || r.PackageName != i.Pending.PackageName {
		// This start belongs to this request, but its scope is not the one
		// authorized. Release it; never retry with a wider scope.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_, _ = m.call(cleanup, request{Op: "stop"})
		return m.reconcile(ctx, p, errRunning)
	}
	updated := i.promote(next, true)
	if err := updated.write(m.secrets); err != nil {
		// The durable intent is already present. Do not claim a rollback or
		// issue a second reload if only the acknowledgement write failed.
		m.publish(i, s.Document, r, errStorage.Error())
		return errStorage
	}
	updated.prune(m.secrets, i)
	m.publish(updated, d, r, "")
	return nil
}

// A broken reply may follow a successful commit. Query once, without ever
// replaying a user approval or initiating another VPN authorization prompt.
func (m *session) reconcile(ctx context.Context, p *candidate, cause error) error {
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := m.refreshLocked(check); err != nil {
		return errors.Join(cause, err)
	}
	s := m.snapshot()
	if s.Live.Running && s.Live.Revision == p.Next.Version && s.Index.Current.Version == p.Next.Version &&
		p.LiveBase != p.Next.Version {
		return nil
	}
	return cause
}

func mobileDNS(d *profile.Document) bool {
	if d == nil || d.PublicSetting("dns.enable") != "true" {
		return false
	}
	_, ok := d.Locate("dns.nameserver")
	return ok
}
