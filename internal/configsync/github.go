package configsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

// Repository describes a single file on github.com. No URL or download_url
// from user input or a server response is used as an authorization destination.
type Repository struct {
	Repo   string // owner/name
	Branch string
	Path   string
}

var (
	repoPattern = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9._-]+$`)
	blobPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	ErrNotFound = errors.New("找不到指定分支或文件，请检查权限和路径")
	ErrChanged  = errors.New("版本或授权已变化，请重新比较并确认")
)

func validRepo(repo string) bool {
	return repoPattern.MatchString(repo) && !strings.HasSuffix(repo, "/.") && !strings.HasSuffix(repo, "/..")
}

func (r Repository) Validate() error {
	if !validRepo(r.Repo) {
		return errors.New("请填写 GitHub 仓库，格式为 owner/repo")
	}
	for _, path := range []string{r.Branch, r.Path} {
		if len(path) > 1024 || strings.Contains(path, "\\") || strings.IndexFunc(path, unicode.IsControl) != -1 {
			return errors.New("分支或文件路径无效")
		}
		for _, part := range strings.Split(path, "/") {
			if part == "" || part == "." || part == ".." {
				return errors.New("请指定分支和仓库内文件的相对路径")
			}
		}
	}
	if strings.ContainsAny(r.Branch, " ~^:?*[") || strings.Contains(r.Branch, "..") || strings.Contains(r.Branch, "@{") {
		return errors.New("请核对分支名称")
	}
	return nil
}

func (r Repository) Source() string {
	// Escape each component separately to avoid aliasing a/b + c and a + b/c.
	return "github:" + strings.ToLower(r.Repo) + "/" + url.PathEscape(r.Branch) + "/" + url.PathEscape(r.Path)
}

func (r Repository) String() string {
	return r.Repo + " · " + r.Branch + " · " + r.Path
}

func (r Repository) contents() string {
	parts := strings.Split(r.Path, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return "/contents/" + strings.Join(parts, "/")
}

type GitHub struct {
	Storage
	Transport http.RoundTripper // nil uses the standard HTTPS transport
}

type Remote struct {
	Raw       []byte
	SHA       string
	Encrypted bool
}

type request struct {
	repo   Repository
	token  []byte
	client http.Client
}

func (g GitHub) authorize(r Repository) (*request, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	token, err := g.read(g.key("token", strings.ToLower(r.Repo), ""))
	if err != nil {
		return nil, err
	}
	if len(token) == 0 {
		return nil, errors.New("请先保存该私有仓库的 GitHub 授权令牌")
	}
	return &request{repo: r, token: token, client: http.Client{
		Transport: g.Transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Never echo response bodies or transport errors, which can include credentials.
func (a *request) do(ctx context.Context, path string, data, result any) error {
	method := http.MethodGet
	var body io.Reader
	if data != nil {
		method = http.MethodPut
		b, err := json.Marshal(data)
		if err != nil {
			return errors.New("无法生成上传请求")
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.github.com/repos/"+a.repo.Repo+path, body)
	if err != nil {
		return errors.New("仓库文件地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+string(a.token))
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	req.Header.Set("User-Agent", "nelan-configsync")
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("GitHub 请求失败或超时，请检查网络与仓库状态")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusCreated:
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict, http.StatusUnprocessableEntity:
		return ErrChanged
	case http.StatusForbidden, http.StatusUnauthorized:
		return errors.New("GitHub 拒绝访问，请核对仓库授权、读写权限与请求限额")
	default:
		return fmt.Errorf("GitHub 请求失败（HTTP %d）", res.StatusCode)
	}
	if result == nil {
		return nil
	}
	const limit = 2 * MaxBytes
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit || json.Unmarshal(b, result) != nil {
		return errors.New("GitHub 返回的文件数据无效或过大")
	}
	return nil
}

func (a *request) private(ctx context.Context) (int64, error) {
	var repo struct {
		ID       int64
		Private  bool
		FullName string `json:"full_name"`
	}
	if err := a.do(ctx, "", nil, &repo); err != nil {
		return 0, err
	}
	if !repo.Private || repo.ID == 0 || !strings.EqualFold(repo.FullName, a.repo.Repo) {
		return 0, errors.New("仅支持已授权的 GitHub 私有仓库，请核对仓库身份与可见性")
	}
	return repo.ID, nil
}

type fileInfo struct {
	Type, SHA, Encoding, Content, Path string
	Size                               int
}

func (a *request) file(ctx context.Context) (fileInfo, error) {
	var f fileInfo
	if err := a.do(ctx, a.repo.contents()+"?ref="+url.QueryEscape(a.repo.Branch), nil, &f); err != nil {
		return fileInfo{}, err
	}
	if f.Type != "file" || f.Path != a.repo.Path || !blobPattern.MatchString(f.SHA) || f.Size < 0 || f.Size > MaxBytes+64 {
		return fileInfo{}, errors.New("请指定普通文件，YAML 最大 4 MiB")
	}
	return f, nil
}

// Pull performs only GETs. Neither a successful download nor a preview advances
// the baseline. Files above 1 MiB may need a second GET pinned to the blob SHA.
func (g GitHub) Pull(ctx context.Context, r Repository) (Remote, error) {
	a, err := g.authorize(r)
	if err != nil {
		return Remote{}, err
	}
	if _, err := a.private(ctx); err != nil {
		return Remote{}, err
	}
	f, err := a.file(ctx)
	if err != nil {
		return Remote{}, err
	}
	return g.decodeFile(ctx, a, f)
}

func (g GitHub) decodeFile(ctx context.Context, a *request, f fileInfo) (Remote, error) {
	if f.Encoding == "none" {
		var blob fileInfo
		if err := a.do(ctx, "/git/blobs/"+f.SHA, nil, &blob); err != nil {
			return Remote{}, err
		}
		if blob.SHA != f.SHA || blob.Size != f.Size {
			return Remote{}, ErrChanged
		}
		f = blob
	}
	raw, err := base64.StdEncoding.DecodeString(f.Content)
	if err != nil || f.Encoding != "base64" || len(raw) != f.Size {
		return Remote{}, errors.New("GitHub 文件内容不完整")
	}
	encrypted := bytes.HasPrefix(raw, []byte(header))
	if encrypted {
		key, err := g.read(g.key("backup", a.repo.Source(), ""))
		if err != nil {
			return Remote{}, err
		}
		raw, err = decodeBackup(key, raw)
		if err != nil {
			return Remote{}, err
		}
	}
	if _, err := parse(raw); err != nil {
		return Remote{}, err
	}
	return Remote{Raw: raw, SHA: f.SHA, Encrypted: encrypted}, nil
}

// Upload is a single-use approval bound to the exact local content, private
// repository identity, branch, path, previous blob SHA and encryption choice.
type Upload struct {
	client                      GitHub
	target                      Repository
	id                          int64
	sha                         string
	module                      string
	size                        int
	rawHash, tokenHash, keyHash [32]byte
	encrypted                   bool
	used                        atomic.Bool
}

func (u *Upload) CreatesFile() bool  { return u.sha == "" }
func (u *Upload) Encrypted() bool    { return u.encrypted }
func (u *Upload) Target() Repository { return u.target }
func (u *Upload) Module() string     { return u.module }
func (u *Upload) Size() int          { return u.size }

// PrepareUpload checks scope and snapshots the remote revision with GETs only.
func (g GitHub) PrepareUpload(ctx context.Context, r Repository, raw []byte, encrypted bool) (*Upload, error) {
	return g.PrepareScopedUpload(ctx, r, raw, "", encrypted)
}

// PrepareScopedUpload publishes a module as a standalone YAML file. Refuse to
// replace a mixed remote file with a fragment, even if its SHA still matches.
func (g GitHub) PrepareScopedUpload(ctx context.Context, r Repository, current []byte, module string, encrypted bool) (*Upload, error) {
	raw, err := payloadFor(current, module, false)
	if err != nil {
		return nil, err
	}
	a, err := g.authorize(r)
	if err != nil {
		return nil, err
	}
	key, err := g.read(g.key("backup", r.Source(), ""))
	if err != nil {
		return nil, err
	}
	if bytes.Contains(raw, a.token) || (len(key) != 0 && bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(key)))) {
		return nil, errors.New("YAML 中发现同步授权或备份密钥，已阻止上传")
	}
	if encrypted && len(key) != 32 {
		return nil, errors.New("请先为该文件保存备份密钥")
	}
	id, err := a.private(ctx)
	if err != nil {
		return nil, err
	}
	f, err := a.file(ctx)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if module != "" && f.SHA != "" {
		existing, err := g.decodeFile(ctx, a, f)
		if err != nil {
			return nil, err
		}
		if _, err := payloadFor(existing.Raw, module, true); err != nil {
			return nil, err
		}
	}
	return &Upload{client: g, target: r, id: id, sha: f.SHA, encrypted: encrypted, size: len(raw), module: module,
		rawHash: sha256.Sum256(current), tokenHash: sha256.Sum256(a.token), keyHash: sha256.Sum256(key)}, nil
}

// Approve is the only operation that issues a PUT. A stale, failed or consumed
// approval must be prepared anew. Never retry a possibly successful PUT.
func (u *Upload) Approve(ctx context.Context, current []byte) error {
	if u == nil || u.used.Swap(true) || sha256.Sum256(current) != u.rawHash {
		return ErrChanged
	}
	a, err := u.client.authorize(u.target)
	if err != nil {
		return err
	}
	if sha256.Sum256(a.token) != u.tokenHash {
		return ErrChanged
	}
	key, err := u.client.read(u.client.key("backup", u.target.Source(), ""))
	if err != nil {
		return err
	}
	if sha256.Sum256(key) != u.keyHash {
		return ErrChanged
	}
	payload, err := payloadFor(current, u.module, false)
	if err != nil {
		return err
	}
	if u.encrypted {
		c, err := backupCipher(key)
		if err != nil {
			return err
		}
		payload = c.Seal([]byte(header), nil, payload, []byte(header))
	}
	id, err := a.private(ctx)
	if err != nil {
		return err
	}
	if id != u.id {
		return ErrChanged
	}
	data := map[string]string{
		"message": "Back up nelan configuration",
		"branch":  u.target.Branch,
		"content": base64.StdEncoding.EncodeToString(payload),
	}
	if u.sha != "" {
		data["sha"] = u.sha
	}
	return a.do(ctx, u.target.contents(), data, nil)
}
