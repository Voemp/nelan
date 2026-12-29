package mobile

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/egoist/mygo"
)

// The OS picker makes a sandbox copy on phones. Never write back to a
// provider's path or treat an arbitrary returned name as a disposable file.
type documents struct {
	temp string
	open func(mygo.OpenDialogOptions) ([]string, error)
	save func(string, string) (string, error)
}

var (
	errOpen   = errors.New("无法读取所选文件，请检查文件是否已下载到本机")
	errExport = errors.New("无法保存副本，请检查目标位置和存储权限")
)

func usable(raw []byte) bool {
	return len(raw) > 0 && len(raw) <= maxYAML && utf8.Valid(raw) && !bytes.ContainsRune(raw, 0)
}

func (d documents) importFile(ctx context.Context) ([]byte, error) {
	if d.open == nil {
		return nil, errOpen
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Mobile providers often classify .yaml as unknown binary data. In
	// particular, MimeTypeMap can recognize only .txt in a list of these
	// extensions, silently disabling the YAML files in Downloads. Validate
	// the actual copy instead of filtering on a provider's guessed type.
	paths, err := d.open(mygo.OpenDialogOptions{Title: "导入 YAML"})
	if err != nil || len(paths) > 1 {
		return nil, errOpen
	}
	if len(paths) == 0 || paths[0] == "" {
		return nil, context.Canceled
	}
	path := paths[0]
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errOpen
	}
	// Resolve both paths. The app temp directory can itself be a symlink.
	root, rootErr := filepath.EvalSymlinks(d.temp)
	actual, fileErr := filepath.EvalSymlinks(path)
	if d.temp != "" && rootErr == nil && fileErr == nil && filepath.IsAbs(root) {
		if rel, e := filepath.Rel(root, actual); e == nil && filepath.IsLocal(rel) && rel != "." {
			defer func() {
				if current, e := os.Lstat(actual); e == nil && os.SameFile(info, current) {
					_ = os.Remove(actual)
				}
			}()
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if info.Size() <= 0 || info.Size() > maxYAML {
		return nil, errSource
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errOpen
	}
	defer f.Close()
	if opened, e := f.Stat(); e != nil || !os.SameFile(info, opened) {
		return nil, errOpen
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxYAML+1))
	if err != nil {
		return nil, errOpen
	}
	if !usable(raw) {
		return nil, errSource
	}
	return raw, ctx.Err()
}

// Called only after an explicit export confirmation. The phone backend
// requires a named source while the system picker is open.
func (d documents) exportFile(ctx context.Context, raw []byte) error {
	if !usable(raw) {
		return errSource
	}
	if d.save == nil || !filepath.IsAbs(d.temp) {
		return errExport
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	f, err := os.CreateTemp(d.temp, "nelan-*.yaml")
	if err != nil {
		return errExport
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if closeErr := f.Close(); closeErr != nil || err != nil {
		return errExport
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	path, err := d.save(f.Name(), "config.yaml")
	if err != nil {
		return errExport
	}
	if path == "" {
		return context.Canceled
	}
	return nil
}
