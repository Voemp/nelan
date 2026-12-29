package mobile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
)

func TestSystemPickerBoundedCopy(t *testing.T) {
	tmp := t.TempDir()
	mine := filepath.Join(tmp, "config.yaml")
	other := filepath.Join(t.TempDir(), "original.yaml")
	path := mine
	d := documents{temp: tmp, open: func(o mygo.OpenDialogOptions) ([]string, error) {
		if o.Directory || o.Multiple || len(o.Filters) != 0 {
			t.Fatal("expected one file, including files with unknown MIME type")
		}
		return []string{path}, nil
	}}
	write := func(b []byte) {
		t.Helper()
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	absent := func() {
		t.Helper()
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("sandbox copy survived %v", err)
		}
	}
	for _, bad := range [][]byte{nil, {0x80}, {0}, bytes.Repeat([]byte{'x'}, maxYAML+1)} {
		write(bad)
		if _, err := d.importFile(t.Context()); !errors.Is(err, errSource) {
			t.Fatal(err)
		}
		absent()
	}
	for _, file := range []string{mine, other} {
		path = file
		write([]byte(sampleYAML))
		if raw, err := d.importFile(t.Context()); err != nil || string(raw) != sampleYAML {
			t.Fatal("import", err)
		}
		if path == mine {
			absent()
		} else if raw, err := os.ReadFile(other); err != nil || string(raw) != sampleYAML {
			t.Fatal("removed original file", err)
		}
	}
	path = mine
	if err := os.Symlink(other, path); err == nil {
		if _, err := d.importFile(t.Context()); !errors.Is(err, errOpen) {
			t.Fatal(err)
		}
		if _, err := os.Stat(other); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSaveCopyTemporaryFileLifetime(t *testing.T) {
	tmp := t.TempDir()
	for _, out := range []string{"success", "cancel", "error"} {
		var seen string
		d := documents{temp: tmp, save: func(file, name string) (string, error) {
			seen = file
			if filepath.Dir(file) != tmp || name != "config.yaml" {
				t.Fatal("wrong export")
			}
			if b, err := os.ReadFile(file); err != nil || string(b) != sampleYAML {
				t.Fatal("not exact document")
			}
			if out == "error" {
				return "", errors.New("private")
			}
			if out == "cancel" {
				return "", nil
			}
			return "content://selected", nil
		}}
		err := d.exportFile(t.Context(), []byte(sampleYAML))
		if !errors.Is(err, map[string]error{"success": nil, "error": errExport, "cancel": context.Canceled}[out]) {
			t.Fatal(err)
		}
		if _, e := os.Stat(seen); seen == "" || !errors.Is(e, os.ErrNotExist) {
			t.Fatal("temporary file survived")
		}
	}
}
