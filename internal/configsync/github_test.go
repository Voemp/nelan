package configsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"nelan/internal/store"
)

type memorySecrets map[string][]byte

func (m memorySecrets) Set(k string, v []byte) error { m[k] = bytes.Clone(v); return nil }
func (m memorySecrets) Delete(k string) error        { delete(m, k); return nil }
func (m memorySecrets) Get(k string) ([]byte, error) {
	if v, ok := m[k]; ok {
		return bytes.Clone(v), nil
	}
	return nil, mygo.ErrSecretNotFound
}

func testStorage(t *testing.T) Storage {
	t.Helper()
	dir := t.TempDir()
	return Storage{Dir: dir, Secrets: store.NewSecretStore(memorySecrets{}, filepath.Join(dir, "secrets"))}
}

func TestBaselineUsesSecretStoreAndSeparateNamespaces(t *testing.T) {
	s := testStorage(t)
	const credential = "node-password-sample"
	large := []byte("password: " + credential + "\n#" + strings.Repeat("x", 4096))
	if err := s.SetBaseline("github:one", "rules", large); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Join(s.Dir, "secrets"))
	if err != nil || len(files) != 1 {
		t.Fatalf("vault files %v, %v", files, err)
	}
	b, err := os.ReadFile(filepath.Join(s.Dir, "secrets", files[0].Name()))
	if err != nil || bytes.Contains(b, []byte(credential)) {
		t.Fatalf("unencrypted vault or read error: %v", err)
	}
	for _, pair := range [][2]string{{"github:one", ""}, {"device:one", "rules"}, {"github:two", "rules"}} {
		if b, err := s.Baseline(pair[0], pair[1]); err != nil || b != nil {
			t.Fatalf("unexpected baseline %s, %v", pair, err)
		}
	}
	reopened := Storage{Dir: s.Dir, Secrets: s.Secrets}
	b, err = reopened.Baseline("github:one", "rules")
	if err != nil || !bytes.Equal(b, large) {
		t.Fatalf("baseline not restored: %v", err)
	}
	if err := reopened.SetBaseline("github:one", "rules", nil); err != nil {
		t.Fatal(err)
	}
	if b, err := s.Baseline("github:one", "rules"); err != nil || b != nil {
		t.Fatal("forgotten baseline remains")
	}
	if _, err := (Storage{}).Baseline("source", ""); err == nil {
		t.Fatal("storage failure looked like first sync")
	}
}

const fakeToken = "fake-github-authorization"

var target = Repository{Repo: "demo/private", Branch: "ready/v1", Path: "配置/a b#1.yaml"}
var content = []byte("# keep the source verbatim\r\nproxies: [{name: One, password: superprivate}]\r\nrules: ['MATCH,One']\r\n")

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func loopback(t *testing.T, h http.HandlerFunc) GitHub {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	local, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := testStorage(t)
	if err := s.SetToken(target.Repo, fakeToken); err != nil {
		t.Fatal(err)
	}
	return GitHub{Storage: s, Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer "+fakeToken {
			t.Error("incorrect API host or authorization")
			return nil, errors.New("wrong host")
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = local.Scheme, local.Host
		return server.Client().Transport.RoundTrip(r)
	})}
}

type mockRepo struct {
	mu       sync.Mutex
	public   bool
	conflict bool
	large    bool
	writes   int
	gets     int
	file     []byte
}

const sha = "0123456789abcdef0123456789abcdef01234567"

func (m *mockRepo) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		const path = "/repos/demo/private"
		enc := json.NewEncoder(w)
		switch {
		case r.URL.Path == path && r.Method == http.MethodGet:
			enc.Encode(map[string]any{"id": 42, "full_name": target.Repo, "private": !m.public})
		case r.URL.Path == path+"/contents/"+target.Path && r.Method == http.MethodGet:
			m.gets++
			if r.URL.Query().Get("ref") != target.Branch {
				t.Error("missing branch")
			}
			if m.file == nil {
				w.WriteHeader(404)
				return
			}
			f := fileInfo{Type: "file", Path: target.Path, SHA: sha, Size: len(m.file), Encoding: "base64", Content: base64.StdEncoding.EncodeToString(m.file)}
			if m.large {
				f.Encoding, f.Content = "none", ""
			}
			enc.Encode(f)
		case r.URL.Path == path+"/git/blobs/"+sha && r.Method == http.MethodGet && m.large:
			enc.Encode(fileInfo{SHA: sha, Size: len(m.file), Encoding: "base64", Content: base64.StdEncoding.EncodeToString(m.file)})
		case r.URL.Path == path+"/contents/"+target.Path && r.Method == http.MethodPut:
			m.writes++
			var put map[string]string
			if err := json.NewDecoder(r.Body).Decode(&put); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			if put["branch"] != target.Branch || put["message"] == "" || (m.file != nil && put["sha"] != sha) || (m.file == nil && put["sha"] != "") {
				t.Error("wrong branch or missing file version")
			}
			if m.conflict {
				w.WriteHeader(409)
				return
			}
			var err error
			m.file, err = base64.StdEncoding.DecodeString(put["content"])
			if err != nil {
				t.Error(err)
			}
			w.WriteHeader(201)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(400)
		}
	}
}

func TestManualPullAndSingleUseApproval(t *testing.T) {
	m := &mockRepo{file: content}
	g := loopback(t, m.handler(t))
	ctx := t.Context()
	remote, err := g.Pull(ctx, target)
	if err != nil || !bytes.Equal(remote.Raw, content) || remote.Encrypted || remote.SHA != sha {
		t.Fatalf("pull failed: %v", err)
	}
	if b, err := g.Baseline(target.Source(), ""); err != nil || b != nil {
		t.Fatal("pull created a baseline")
	}
	draft := append(bytes.Clone(content), '#', 'x')
	approval, err := g.PrepareUpload(ctx, target, draft, false)
	if err != nil || approval.CreatesFile() || approval.Encrypted() || approval.Target() != target || m.writes != 0 {
		t.Fatalf("unexpected prepare: %v", err)
	}
	if err := approval.Approve(ctx, content); !errors.Is(err, ErrChanged) || m.writes != 0 {
		t.Fatal("stale draft uploaded")
	}
	if err := approval.Approve(ctx, draft); !errors.Is(err, ErrChanged) || m.writes != 0 {
		t.Fatal("replayed cancelled approval")
	}
	approval, err = g.PrepareUpload(ctx, target, draft, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := approval.Approve(ctx, draft); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(m.file, draft) || m.writes != 1 {
		t.Fatal("plaintext upload changed the user's actual YAML")
	}
	if err := approval.Approve(ctx, draft); !errors.Is(err, ErrChanged) || m.writes != 1 {
		t.Fatal("approval reused")
	}
	m.conflict = true
	approval, err = g.PrepareUpload(ctx, target, content, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := approval.Approve(ctx, content); !errors.Is(err, ErrChanged) || m.writes != 2 || !bytes.Equal(m.file, draft) {
		t.Fatal("conflicting upload retried or replaced existing file")
	}
}

func TestPortableEncryptedBackup(t *testing.T) {
	m := &mockRepo{}
	g := loopback(t, m.handler(t))
	ctx := t.Context()
	if _, err := g.PrepareUpload(ctx, target, content, true); err == nil {
		t.Fatal("silently created key")
	}
	key := NewBackupKey()
	if err := g.SetBackupKey(target, key); err != nil {
		t.Fatal(err)
	}
	approval, err := g.PrepareUpload(ctx, target, content, true)
	if err != nil || !approval.CreatesFile() || m.writes != 0 {
		t.Fatalf("approval: %v", err)
	}
	if err := approval.Approve(ctx, content); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(m.file, []byte(header)) || bytes.Contains(m.file, []byte("superprivate")) || bytes.Contains(m.file, []byte(key)) || bytes.Contains(m.file, []byte(fakeToken)) {
		t.Fatal("unencrypted backup or credentials in payload")
	}
	receiver := loopback(t, m.handler(t))
	if _, err := receiver.Pull(ctx, target); err == nil {
		t.Fatal("opened without key")
	}
	if err := receiver.SetBackupKey(target, NewBackupKey()); err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.Pull(ctx, target); err == nil {
		t.Fatal("wrong key accepted")
	}
	if err := receiver.SetBackupKey(target, key); err != nil {
		t.Fatal(err)
	}
	m.large = true
	got, err := receiver.Pull(ctx, target)
	if err != nil || !got.Encrypted || !bytes.Equal(got.Raw, content) {
		t.Fatalf("encrypted pull failed: %v", err)
	}
	m.file[len(m.file)-1] ^= 1
	if _, err := receiver.Pull(ctx, target); err == nil {
		t.Fatal("corrupt backup accepted")
	}
}

func TestScopedUploadIsStandaloneAndProtectsOtherModules(t *testing.T) {
	m := &mockRepo{file: content}
	g := loopback(t, m.handler(t))
	ctx := t.Context()
	if _, err := g.PrepareScopedUpload(ctx, target, content, "rules", false); err == nil || m.writes != 0 {
		t.Fatal("would replace remote nodes with a rule fragment")
	}
	m.file = []byte("rules: []\n")
	a, err := g.PrepareScopedUpload(ctx, target, content, "rules", false)
	if err != nil || a.Module() != "rules" {
		t.Fatalf("prepare: %v", err)
	}
	if err := a.Approve(ctx, content); err != nil {
		t.Fatal(err)
	}
	if len(m.file) != a.Size() || bytes.Contains(m.file, []byte("superprivate")) || !bytes.Contains(m.file, []byte("MATCH,One")) {
		t.Fatal("scoped upload leaked unrelated nodes")
	}
	groups := []byte("proxy-groups: [{name: A, proxies: [One]}, {name: B, proxies: [Two]}]\n")
	got, err := payloadFor(groups, GroupModule("B"), false)
	if err != nil || bytes.Contains(got, []byte("One")) || !bytes.Contains(got, []byte("Two")) {
		t.Fatalf("wrong group: %s %v", got, err)
	}
	if _, err := payloadFor(groups, GroupModule("B"), true); err == nil {
		t.Fatal("would remove another group")
	}
}

func TestRefusePublicRepoRedirectAndStaleApproval(t *testing.T) {
	m := &mockRepo{public: true}
	ctx := t.Context()
	g := loopback(t, m.handler(t))
	if _, err := g.Pull(ctx, target); err == nil || m.gets != 0 {
		t.Fatal("public repo content fetched")
	}
	m.public = false
	approval, err := g.PrepareUpload(ctx, target, content, false)
	if err != nil {
		t.Fatal(err)
	}
	m.public = true
	if err := approval.Approve(ctx, content); err == nil || m.writes != 0 {
		t.Fatal("uploaded to public repo")
	}
	m.public = false
	approval, err = g.PrepareUpload(ctx, target, content, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.SetToken(target.Repo, "changed"); err != nil {
		t.Fatal(err)
	}
	if err := approval.Approve(ctx, content); !errors.Is(err, ErrChanged) || m.writes != 0 {
		t.Fatal("used changed token")
	}
	g = loopback(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/demo/private" {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/should-not-follow", http.StatusTemporaryRedirect)
	})
	if _, err := g.Pull(ctx, target); err == nil {
		t.Fatal("redirect accepted")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := g.Pull(ctx, target); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request: %v", err)
	}
}

func TestRejectUnsafeInputBeforeRequest(t *testing.T) {
	g := loopback(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network request") })
	for _, r := range []Repository{
		{"//bad.example", "main", "a.yaml"},
		{"org/repo", "", "a.yaml"},
		{"org/repo", "main", "../a.yaml"},
		{"org/repo", "main", "a//b.yaml"},
		{"org/repo", "main", "a\\path"},
		{"org/repo", "branch..x", "/root"},
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("accepted %v", r)
		}
	}
	for _, raw := range []string{
		"rules: []\nrules: []", "rules: []\n---\nsecret: token", "github-token: value",
		"device_identity: value", "plugins: [{pluginSession: something}]", "local-authorization: yes",
		"x: &x []\nother: *x", "secret: " + fakeToken, "secret: [invalid", "[]", strings.Repeat(" ", MaxBytes+1),
	} {
		if _, err := g.PrepareUpload(t.Context(), target, []byte(raw), false); err == nil || strings.Contains(err.Error(), fakeToken) {
			t.Fatal("unsafe config or error")
		}
	}
}
