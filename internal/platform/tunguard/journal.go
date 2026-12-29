package tunguard

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const (
	version    = 1
	maxJournal = 8 << 20
)

type record struct {
	Version  int            `json:"version"`
	Token    string         `json:"token"`
	Platform string         `json:"platform"`
	Plan     Plan           `json:"plan"`
	Targets  []netip.Prefix `json:"targets"`
	Before   []Route        `json:"before,omitempty"`
	Observed *Evidence      `json:"observed,omitempty"`

	// Only retained in memory. A fresh controller can check for release,
	// but cannot adopt the adapter or accept a changed journal as its own.
	digest   [sha256.Size]byte
	previous map[int]uint64
}

func readRecord(path string) (record, bool, error) {
	if strings.TrimSpace(path) == "" {
		return record{}, false, errors.New("未提供 TUN 恢复日志路径")
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return record{}, false, nil
	}
	if err != nil {
		return record{}, false, err
	}
	invalid := errors.New("Mihomo TUN 恢复日志损坏或格式不兼容，已保留原文件")
	if !info.Mode().IsRegular() || info.Size() > maxJournal {
		return record{}, false, invalid
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return record{}, false, err
	}
	var j record
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&j) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) ||
		j.Version != version || len(j.Token) < 26 || len(j.Token) > 128 || j.Plan.validate(j.Platform) != nil {
		return record{}, false, invalid
	}
	targets, err := j.Plan.targets(j.Platform)
	if err != nil || !slices.Equal(j.Targets, targets) {
		return record{}, false, invalid
	}
	if o := j.Observed; o != nil && (o.Index <= 0 || !deviceNameEqual(j.Platform, o.Device, j.Plan.Device) || len(o.Routes) != len(targets)) {
		return record{}, false, invalid
	}
	j.digest = sha256.Sum256(data)
	return j, true, nil
}

func (j record) unchanged(path string) error {
	current, found, err := readRecord(path)
	if err != nil {
		return err
	}
	if !found || current.digest != j.digest {
		return fmt.Errorf("%w：恢复日志在核验期间已变化", ErrPending)
	}
	return nil
}

func publish(path string, j *record, exclusive bool) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if len(data) > maxJournal {
		return errors.New("TUN 恢复日志过大")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".nelan-mihomo-tun-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	if exclusive {
		// Publish without replacing an earlier journal, even if another
		// Prepare raced us between preflight and this write.
		if err := os.Link(tmp, path); err != nil {
			if errors.Is(err, os.ErrExist) {
				return ErrPending
			}
			return fmt.Errorf("无法独占发布 TUN 日志：%w", err)
		}
	} else {
		if err := j.unchanged(path); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
	}
	j.digest = sha256.Sum256(data)
	if runtime.GOOS != "windows" {
		parent, err := os.Open(dir)
		if err != nil {
			return err
		}
		defer parent.Close()
		return parent.Sync()
	}
	return nil
}
