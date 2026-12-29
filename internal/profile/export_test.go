package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExportDoesNotReplaceLiveOrHistory(t *testing.T) {
	w, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(w.historyDir(), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{w.Path(), w.index()} {
		if w.ExportPrivate(path, []byte("secret")) == nil {
			t.Fatal("replaced workspace", path)
		}
	}
	out := filepath.Join(t.TempDir(), "backup.yaml")
	if err := w.ExportPrivate(out, []byte("test")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(out); err != nil || string(data) != "test" {
		t.Fatal("export", err)
	}
}
