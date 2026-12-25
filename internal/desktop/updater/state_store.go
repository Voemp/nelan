package updater

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// persistedState is stored in the app data directory so update check timing,
// retry backoff, snoozed reminders, and skipped versions survive restarts.
type persistedState struct {
	LastAttemptAtUnixNano int64  `json:"last_attempt_at_unix_nano,omitempty"`
	FailureCount          int    `json:"failure_count,omitempty"`
	SkippedVersion        string `json:"skipped_version,omitempty"`
	SnoozedVersion        string `json:"snoozed_version,omitempty"`
	SnoozedUntilUnixNano  int64  `json:"snoozed_until_unix_nano,omitempty"`
}

func (p persistedState) lastAttemptAt() time.Time {
	if p.LastAttemptAtUnixNano <= 0 {
		return time.Time{}
	}
	return time.Unix(0, p.LastAttemptAtUnixNano)
}

func (p persistedState) snoozedUntil() time.Time {
	if p.SnoozedUntilUnixNano <= 0 {
		return time.Time{}
	}
	return time.Unix(0, p.SnoozedUntilUnixNano)
}

func loadPersistedState(path string) (persistedState, error) {
	if path == "" {
		return persistedState{}, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return persistedState{}, nil
	}
	if err != nil {
		return persistedState{}, err
	}
	var p persistedState
	if err := json.Unmarshal(data, &p); err != nil {
		return persistedState{}, err
	}
	p.SkippedVersion = normalizeVersion(p.SkippedVersion)
	p.SnoozedVersion = normalizeVersion(p.SnoozedVersion)
	return p, nil
}

func savePersistedState(path string, p persistedState) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".nelan-update-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(p); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
