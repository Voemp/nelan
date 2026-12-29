package subscription

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"nelan/internal/store"
)

// Library holds input material and provenance only. The on-disk index contains
// an opaque revision. All source records, scripts, history and fingerprints
// are protected by the same Secrets service as the rest of the application.
type Library struct {
	Dir     string
	Secrets store.Secrets
}

type Catalog struct {
	Revision string `json:"-"`
	Sources  []Source
	Links    []Link
	History  []Record
	Pending  *Pending
}

type Record struct {
	Time                 time.Time
	Source, Status, Mode string
	Reports              []Report
	Changes              int
}

type Pending struct {
	Source, Digest string
	Links          []Link
}

const (
	Staged    = "已送审"
	Confirmed = "已批准"
	Rejected  = "未采纳"
)

var (
	ErrRevision     = errors.New("订阅来源或批准记录已变化，请重新载入后再预览")
	ErrApproval     = errors.New("批准内容与订阅候选不同，保留上一次来源基线")
	secretErr       = errors.New("无法读写订阅凭据，请检查系统凭据存储")
	indexErr        = errors.New("无法读写订阅索引，请检查工作区目录")
	revisionPattern = regexp.MustCompile("^[A-Z2-7]{26,64}$")
	libraryMu       sync.Mutex
)

func (l Library) index() string { return filepath.Join(l.Dir, "subscriptions.json") }

func (l Library) secretKey(revision string) string {
	return "nelan.subscription." + digest([]byte(filepath.Clean(l.Dir)))[:16] + "." + revision
}

func (l Library) vault() store.Secrets {
	if _, ok := l.Secrets.(*store.SecretStore); ok {
		return l.Secrets
	}
	return store.NewSecretStore(l.Secrets, filepath.Join(l.Dir, "secrets"))
}

type indexFile struct {
	Version  int
	Revision string
}

func (l Library) read() (*Catalog, error) {
	if l.Dir == "" {
		return nil, indexErr
	}
	if l.Secrets == nil {
		return nil, secretErr
	}
	raw, err := os.ReadFile(l.index())
	if errors.Is(err, os.ErrNotExist) {
		return &Catalog{}, nil
	}
	var index indexFile
	if err != nil || len(raw) > 512 || json.Unmarshal(raw, &index) != nil || index.Version != 1 || !revisionPattern.MatchString(index.Revision) {
		return nil, indexErr
	}
	data, err := l.vault().Get(l.secretKey(index.Revision))
	if err != nil || len(data) == 0 {
		return nil, secretErr
	}
	c := &Catalog{Revision: index.Revision}
	if json.Unmarshal(data, c) != nil {
		return nil, secretErr
	}
	return c, nil
}

func (l Library) Load() (*Catalog, error) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	return l.read()
}

// Write the private snapshot under a fresh key, then publish its pointer
// atomically. If publishing fails, the preceding snapshot remains readable.
func (l Library) write(c *Catalog) error {
	raw, err := json.Marshal(c)
	if err != nil || len(raw) > 64<<20 {
		return errors.New("订阅记录过大，请减少粘贴内容")
	}
	if os.MkdirAll(l.Dir, 0700) != nil {
		return indexErr
	}
	next := rand.Text()
	key := l.secretKey(next)
	vault := l.vault()
	if vault.Set(key, raw) != nil {
		return secretErr
	}
	index, _ := json.Marshal(indexFile{1, next})
	if err := publish(l.Dir, l.index(), index); err != nil {
		_ = vault.Delete(key)
		return indexErr
	}
	if c.Revision != "" {
		_ = vault.Delete(l.secretKey(c.Revision))
	}
	c.Revision = next
	return nil
}

func publish(dir, path string, data []byte) error {
	f, err := os.CreateTemp(dir, ".subscriptions-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer func() { _ = f.Close(); _ = os.Remove(name) }()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func (l Library) change(revision string, mutate func(*Catalog) error) (*Catalog, error) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	c, err := l.read()
	if err != nil {
		return nil, err
	}
	if c.Revision != revision {
		return nil, ErrRevision
	}
	if c.Pending != nil {
		c.finish(Rejected)
	}
	if err = mutate(c); err != nil {
		return nil, err
	}
	if err = l.write(c); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Catalog) index(id string) int {
	return slices.IndexFunc(c.Sources, func(s Source) bool { return s.ID == id })
}

// SaveSource appends a source with an empty ID or updates an existing ID.
func (l Library) SaveSource(revision string, s Source) (*Catalog, error) {
	return l.change(revision, func(c *Catalog) error {
		s.Name = strings.TrimSpace(s.Name)
		if strings.Contains(s.Name, "://") {
			return errors.New("请使用不含地址的来源名称")
		}
		for _, other := range c.Sources {
			if other.ID != s.ID && other.Name == s.Name {
				return errors.New("来源名称已使用")
			}
		}
		if s.ID == "" {
			if len(c.Sources) >= 64 {
				return errors.New("订阅来源已达 64 个")
			}
			s.ID = rand.Text()
			c.Sources = append(c.Sources, s)
		} else {
			i := c.index(s.ID)
			if i < 0 {
				return ErrRevision
			}
			c.Sources[i] = s
		}
		return s.validate()
	})
}

func (l Library) MoveSource(revision, id string, delta int) (*Catalog, error) {
	return l.change(revision, func(c *Catalog) error {
		i := c.index(id)
		if i < 0 || (delta != 1 && delta != -1) || i+delta < 0 || i+delta >= len(c.Sources) {
			return ErrRevision
		}
		c.Sources[i], c.Sources[i+delta] = c.Sources[i+delta], c.Sources[i]
		return nil
	})
}

// DeleteSource detaches its links. It never deletes nodes from the YAML.
func (l Library) DeleteSource(revision, id string) (*Catalog, error) {
	return l.change(revision, func(c *Catalog) error {
		i := c.index(id)
		if i < 0 {
			return ErrRevision
		}
		c.Sources = slices.Delete(c.Sources, i, i+1)
		c.Links = slices.DeleteFunc(c.Links, func(v Link) bool { return v.SourceID == id })
		return nil
	})
}

func (c *Catalog) finish(status string) {
	if len(c.History) > 0 && c.History[0].Source == c.Pending.Source {
		c.History[0].Status = status
	}
	c.Pending = nil
}

// Stage persists a hash and proposed associations, never a second YAML.
// Pass Pending.Source to the workspace review verbatim.
func (l Library) Stage(revision string, b *Batch, p *Proposal) (*Catalog, error) {
	if b == nil || len(b.Reports) == 0 || p == nil || len(p.Raw) == 0 || len(p.Conflicts) != 0 {
		return nil, errors.New("请先生成完整候选并处理所有冲突")
	}
	return l.change(revision, func(c *Catalog) error {
		reports := slices.Clone(b.Reports)
		for i, r := range reports {
			if c.index(r.ID) < 0 {
				return ErrRevision
			}
			reports[i].Names = nil
			reports[i].Steps = nil
		}
		label := safeLabel(reports[0].Name)
		if len(reports) > 1 {
			label += " 等多个来源"
		}
		source := "订阅 · " + label + " · " + rand.Text()[:10]
		c.Pending = &Pending{source, digest(p.Raw), slices.Clone(p.Links)}
		r := Record{Time: time.Now().UTC(), Source: source, Status: Staged, Mode: p.Mode, Reports: reports, Changes: len(p.Changes)}
		c.History = append([]Record{r}, c.History...)
		c.History = c.History[:min(len(c.History), 50)]
		return nil
	})
}

// Complete must be called after the workspace accepts a subscription preview.
// Pass its original source string and the actual approved bytes. nil cancels.
// Other sources and obsolete previews are harmless. A mismatch never advances
// the baseline, including when the workspace accepts only some changes.
func (l Library) Complete(source string, approved []byte) error {
	if !strings.HasPrefix(source, "订阅 · ") {
		return nil
	}
	libraryMu.Lock()
	defer libraryMu.Unlock()
	c, err := l.read()
	if err != nil {
		return err
	}
	if c.Pending == nil || c.Pending.Source != source {
		return nil
	}
	mismatch := approved != nil && digest(approved) != c.Pending.Digest
	if approved == nil || mismatch {
		c.finish(Rejected)
	} else {
		c.Links = c.Pending.Links
		c.finish(Confirmed)
	}
	if err = l.write(c); err != nil {
		return err
	}
	if mismatch {
		return ErrApproval
	}
	return nil
}
