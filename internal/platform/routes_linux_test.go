//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

type mockLinuxTable struct {
	t             *testing.T
	path          string
	rows          []linuxRouteRow
	adds, deletes int
	onAdd         func(linuxRouteRow) error
	failDelete    bool
}

func newLinuxTable(t *testing.T) *mockLinuxTable {
	return &mockLinuxTable{t: t, path: filepath.Join(t.TempDir(), "tun-routes.json")}
}

func (m *mockLinuxTable) backend() *linuxRoutes {
	return &linuxRoutes{
		index: func(string) (int, error) { return 47, nil },
		list: func(p netip.Prefix) ([]linuxRouteRow, error) {
			var rows []linuxRouteRow
			for _, row := range m.rows {
				if row.Prefix == p {
					rows = append(rows, row)
				}
			}
			return rows, nil
		},
		add: func(row linuxRouteRow) error {
			m.adds++
			j, found, err := readRoutesJournal(m.path)
			if err != nil || !found || !slices.Contains(j.Written, row.Route) {
				m.t.Fatalf("no write-ahead record for %v: %v", row, err)
			}
			if m.onAdd != nil {
				if err := m.onAdd(row); err != nil {
					return err
				}
			}
			m.rows = append(m.rows, row)
			return nil
		},
		del: func(row linuxRouteRow) error {
			m.deletes++
			if m.failDelete {
				return syscall.EPERM
			}
			i := slices.Index(m.rows, row)
			if i < 0 {
				m.t.Fatalf("deleting an unowned row: %+v", row)
			}
			m.rows = slices.Delete(m.rows, i, i+1)
			return nil
		},
		owned: make(map[Route]linuxRouteRow),
	}
}

func (m *mockLinuxTable) open() *Routes {
	m.t.Helper()
	r, err := openRoutes(m.path, m.backend())
	if err != nil {
		m.t.Fatal(err)
	}
	return r
}

var linuxTestPrefixes = []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16"), netip.MustParsePrefix("172.20.0.0/16")}

func TestLinuxRoutesRollbackPartialAdd(t *testing.T) {
	table := newLinuxTable(t)
	table.onAdd = func(row linuxRouteRow) error {
		if row.Prefix == linuxTestPrefixes[1] {
			return syscall.EPERM
		}
		return nil
	}
	err := table.open().Install(t.Context(), "nelan0", linuxTestPrefixes)
	if !errors.Is(err, syscall.EPERM) || !strings.Contains(err.Error(), "CAP_NET_ADMIN") {
		t.Fatalf("missing permission guidance: %v", err)
	}
	if len(table.rows) != 0 || table.deletes != 1 {
		t.Fatalf("partial rollback: %+v", table)
	}
	if _, err := os.Stat(table.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal left after rollback: %v", err)
	}
}

func TestLinuxRoutesPreserveOtherTablesAndRacingAdd(t *testing.T) {
	table := newLinuxTable(t)
	policy := linuxRouteRow{Route: Route{Prefix: linuxTestPrefixes[0], Interface: "nelan0", Scoped: true}}
	table.rows = []linuxRouteRow{policy}
	r := table.open()
	var conflict *RouteConflictError
	if err := r.Install(t.Context(), "nelan0", linuxTestPrefixes); !errors.As(err, &conflict) || table.adds != 0 {
		t.Fatalf("ignored policy route: %v", err)
	}
	table.rows = nil
	table.onAdd = func(row linuxRouteRow) error {
		row.metric = 100
		table.rows = append(table.rows, row)
		return syscall.EEXIST
	}
	if err := r.Install(t.Context(), "nelan0", linuxTestPrefixes); err == nil || len(table.rows) != 1 || table.deletes != 0 {
		t.Fatalf("removed racing owner: %+v, %v", table, err)
	}
}

func TestLinuxRoutesRequireExactAcknowledgedEntry(t *testing.T) {
	for _, change := range []func(*linuxRouteRow){
		func(r *linuxRouteRow) { r.metric++ }, func(r *linuxRouteRow) { r.index++ }, func(r *linuxRouteRow) { r.plain = false },
		func(r *linuxRouteRow) { r.Gateway = netip.MustParseAddr("10.1.0.1") }, func(r *linuxRouteRow) { r.Interface = "vpn0" },
	} {
		table := newLinuxTable(t)
		r := table.open()
		if err := r.Install(t.Context(), "nelan0", linuxTestPrefixes); err != nil {
			t.Fatal(err)
		}
		change(&table.rows[0])
		replacement := table.rows[0]
		if err := r.Remove(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(table.rows) != 1 || table.rows[0] != replacement || table.deletes != 1 {
			t.Fatalf("replacement lost: %+v", table)
		}
	}
}

func TestLinuxRoutesRecoveryWaitsForInterfaceRelease(t *testing.T) {
	table := newLinuxTable(t)
	r := table.open()
	if err := r.Install(t.Context(), "nelan0", linuxTestPrefixes[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := openRoutes(table.path, table.backend()); err == nil || table.deletes != 0 {
		t.Fatalf("new process claimed a live interface: %v", err)
	}
	if _, found, err := readRoutesJournal(table.path); !found || err != nil {
		t.Fatalf("lost journal: %v", err)
	}
	table.rows = nil // Linux removes the routes when the nonpersistent TUN closes.
	table.open()
	if _, err := os.Stat(table.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery not completed: %v", err)
	}
}

func TestLinuxRoutesUnacknowledgedAddNeverAuthorizesDelete(t *testing.T) {
	table := newLinuxTable(t)
	r := table.open()
	if err := r.Install(t.Context(), "nelan0", linuxTestPrefixes[:1]); err != nil {
		t.Fatal(err)
	}
	old := table.rows[0]
	table.rows = nil // The original interface went away before Remove.
	if err := r.Remove(t.Context()); err != nil {
		t.Fatal(err)
	}
	table.onAdd = func(linuxRouteRow) error {
		// Another owner now has an indistinguishable entry. Even the old
		// interface index and metric have been reused.
		table.rows = append(table.rows, old)
		return syscall.EEXIST
	}
	if err := r.Install(t.Context(), "nelan0", linuxTestPrefixes[:1]); err == nil {
		t.Fatal("claimed a racing owner's entry")
	}
	if table.deletes != 0 || !slices.Equal(table.rows, []linuxRouteRow{old}) {
		t.Fatalf("deleted an unacknowledged entry: %+v", table)
	}
	if _, found, err := readRoutesJournal(table.path); !found || err != nil {
		t.Fatalf("lost recovery record: %v", err)
	}
}

func TestLinuxRoutesRetryRemovalAndCancellation(t *testing.T) {
	table := newLinuxTable(t)
	r := table.open()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Install(ctx, "nelan0", linuxTestPrefixes); !errors.Is(err, context.Canceled) || table.adds != 0 {
		t.Fatalf("canceled install: %v", err)
	}
	if err := r.Install(t.Context(), "nelan0", linuxTestPrefixes[:1]); err != nil {
		t.Fatal(err)
	}
	table.failDelete = true
	if err := r.Remove(t.Context()); err == nil {
		t.Fatal("ignored failure")
	}
	if _, found, err := readRoutesJournal(table.path); !found || err != nil {
		t.Fatalf("lost journal: %v", err)
	}
	table.failDelete = false
	if err := r.Remove(t.Context()); err != nil || len(table.rows) != 0 {
		t.Fatalf("retry failed: %v", err)
	}
}
