// Package syncview provides a mountable, review-only upstream sync workspace.
package syncview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/egoist/mygo/ui"

	"nelan/internal/configsync"
	"nelan/internal/store"
)

// Incoming is the YAML already downloaded by the device agent after its own
// authorization checks. ID identifies the peer and file across revisions.
// Never pass a session credential as ID or Name.
type Incoming struct {
	ID, Name string
	Raw      []byte
}

type Options struct {
	Dir     string
	Secrets store.Secrets // pass the existing *store.SecretStore
	Current func() []byte
	Preview func(source string, raw []byte)
	Back    func()
	Locate  func(line int)

	// Optional initial inputs. No credential, file or network access on mount.
	Incoming    *Incoming
	Repository  configsync.Repository
	Module      string
	Environment configsync.Environment
}

type source struct {
	id, label, module string
	raw               []byte
	example           bool
}

type comparison struct {
	source
	plan      *configsync.Plan
	available []int
	findings  []configsync.Finding
	// An explicitly supplied common version is staged for inspection before saving.
	proposed []byte
}

func (v *comparison) provisional() bool { return v.plan.NeedsBaseline || v.proposed != nil }

type screen struct {
	diff    *comparison
	preview *configsync.Preview
	upload  *configsync.Upload
}

type message struct {
	text   string
	failed bool
}

type page struct {
	opts     Options
	c        *ui.Context
	ctx      context.Context
	client   configsync.GitHub
	view     *ui.Signal[screen]
	notice   *ui.Signal[message]
	busy     *ui.Signal[string]
	selected *ui.Set[int]

	tab, scope, custom, group      *ui.Signal[string]
	repo, branch, file, token, key *ui.Signal[string]
	encrypted                      *ui.Signal[bool]
	pasteName                      *ui.Signal[string]
}

// Page mounts in a bounded flex parent. Current, Locate, Preview and Back are
// always called on the UI thread. Nothing here applies a configuration.
func Page(opts Options) { mount(opts, nil) }

func mount(opts Options, transport http.RoundTripper) {
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	tab := "github"
	if opts.Incoming != nil {
		received := *opts.Incoming
		received.Raw = bytes.Clone(received.Raw)
		opts.Incoming = &received
		tab = "device"
	}
	scope, custom, group := initialScope(opts.Module)
	r := opts.Repository
	if r.Branch == "" {
		r.Branch = "main"
	}
	if r.Path == "" {
		r.Path = "config.yaml"
	}
	p := &page{opts: opts, c: ui.Current(), ctx: ctx,
		client: configsync.GitHub{Storage: configsync.Storage{Dir: opts.Dir, Secrets: opts.Secrets}, Transport: transport},
		view:   ui.NewSignal(screen{}), notice: ui.NewSignal(message{}), busy: ui.NewSignal(""), selected: ui.NewSet[int](),
		tab: ui.NewSignal(tab), scope: ui.NewSignal(scope), custom: ui.NewSignal(custom), group: ui.NewSignal(group),
		repo: ui.NewSignal(r.Repo), branch: ui.NewSignal(r.Branch), file: ui.NewSignal(r.Path),
		token: ui.NewSignal(""), key: ui.NewSignal(""), encrypted: ui.NewSignal(true), pasteName: ui.NewSignal(""),
	}
	p.render()
}

func (p *page) working() bool   { return p.busy.Get() != "" }
func (p *page) fail(err error)  { p.notice.Set(message{text: err.Error(), failed: true}) }
func (p *page) info(msg string) { p.notice.Set(message{text: msg}) }
func (p *page) show(v screen)   { p.notice.Set(message{}); p.view.Set(v) }

func (p *page) current() []byte {
	if p.opts.Current == nil {
		return nil
	}
	return bytes.Clone(ui.Untrack(p.opts.Current))
}

func (p *page) target() configsync.Repository {
	return configsync.Repository{Repo: strings.TrimSpace(p.repo.Peek()), Branch: strings.TrimSpace(p.branch.Peek()), Path: strings.TrimSpace(p.file.Peek())}
}

// Never use a stale stored credential while the user is editing its replacement.
func (p *page) credentialsReady() bool {
	if p.token.Peek() != "" || p.key.Peek() != "" {
		p.fail(errors.New("请先保存或清空尚未保存的令牌和备份密钥"))
		return false
	}
	return true
}

// Only immutable inputs cross into work. All state transitions, including
// failure and stale-result handling, return through the captured UI context.
func (p *page) run(label string, work func(context.Context) (func(), error)) {
	if p.busy.Peek() != "" || p.ctx.Err() != nil {
		return
	}
	p.busy.Set(label)
	p.notice.Set(message{})
	c, ctx := p.c, p.ctx
	go func() {
		done, err := work(ctx)
		if ctx.Err() != nil {
			return
		}
		c.Post(func() {
			if ctx.Err() != nil {
				return
			}
			p.busy.Set("")
			if err != nil {
				p.fail(err)
				return
			}
			if done != nil {
				done()
			}
		})
	}()
}

func (p *page) saveCredential(kind string) {
	r, token, key := p.target(), strings.TrimSpace(p.token.Peek()), strings.TrimSpace(p.key.Peek())
	if kind == "token" && token == "" || kind == "key" && key == "" {
		p.fail(errors.New("请先输入要保存的令牌或密钥"))
		return
	}
	p.run("正在更新本机凭据", func(context.Context) (func(), error) {
		switch kind {
		case "token":
			return func() { p.token.Set(""); p.info("授权令牌已保存，仅供此仓库使用") }, p.client.SetToken(r.Repo, token)
		case "remove":
			return func() { p.token.Set(""); p.info("已移除本机保存的仓库令牌") }, p.client.SetToken(r.Repo, "")
		default:
			return func() { p.key.Set(""); p.info("备份密钥已保存，仅用于此分支和文件") }, p.client.SetBackupKey(r, key)
		}
	})
}

func (p *page) compare() {
	module, err := p.module()
	if err != nil {
		p.fail(err)
		return
	}
	s := source{module: module}
	tab, target, local := p.tab.Peek(), p.target(), p.current()
	switch tab {
	case "device":
		in := p.opts.Incoming
		if in == nil || in.ID == "" || len(in.Raw) == 0 {
			p.fail(errors.New("请从已授权的设备获取配置"))
			return
		}
		s.id, s.label, s.raw = "device:"+in.ID, "设备 · "+in.Name, in.Raw
	case "paste":
		name := strings.TrimSpace(p.pasteName.Peek())
		if name == "" || strings.ContainsAny(name, "\r\n#?@") || strings.Contains(name, "://") {
			p.fail(errors.New("请为覆写来源指定固定名称，避免使用订阅地址"))
			return
		}
		s.id, s.label, s.raw = "paste:"+name, "覆写 · "+name, []byte(p.c.Clipboard().Text())
	default:
		if !p.credentialsReady() {
			return
		}
		s.id, s.label = target.Source(), "GitHub · "+target.String()
	}
	p.run("正在读取上游并比较", func(ctx context.Context) (func(), error) {
		if tab == "github" {
			remote, err := p.client.Pull(ctx, target)
			if err != nil {
				return nil, err
			}
			s.raw = remote.Raw
			if remote.Encrypted {
				s.label += " · 已解密"
			}
		}
		base, err := p.client.Baseline(s.id, s.module)
		if err != nil {
			return nil, err
		}
		return p.compared(s, local, base, nil)
	})
}

func (p *page) example() {
	local := p.current()
	s := source{example: true, label: "示例覆写 · rules.yaml", module: "rules", raw: local}
	p.run("正在比较示例规则", func(context.Context) (func(), error) { return p.compared(s, local, nil, nil) })
}

func (p *page) compared(s source, local, base, proposed []byte) (func(), error) {
	var plan *configsync.Plan
	var err error
	if s.example {
		plan, err = configsync.ExampleRules(local)
	} else {
		plan, err = configsync.Compare(base, local, s.raw, s.module)
	}
	if err != nil {
		return nil, err
	}
	v := &comparison{source: s, plan: plan, proposed: proposed}
	for _, item := range plan.Changes {
		if item.Selectable() {
			v.available = append(v.available, item.ID)
		}
	}
	v.findings, err = configsync.Preflight(s.raw, p.opts.Environment)
	if err != nil {
		return nil, err
	}
	return func() {
		if !plan.Matches(p.current()) {
			p.fail(configsync.ErrChanged)
			return
		}
		p.selected.Clear()
		p.show(screen{diff: v})
	}, nil
}

// Recompare uses the already downloaded bytes. Fetching a later revision is a
// distinct action on the source screen.
func (p *page) recompare(v *comparison, mode string) {
	if v.example {
		p.example()
		return
	}
	local := p.current()
	var proposed []byte
	if mode == "paste" {
		proposed = []byte(p.c.Clipboard().Text())
		if len(proposed) == 0 {
			p.fail(errors.New("剪贴板中没有可用的共同基线"))
			return
		}
	}
	p.run("正在重新比较", func(context.Context) (func(), error) {
		switch mode {
		case "align":
			return p.compared(v.source, local, nil, nil)
		case "paste":
			return p.compared(v.source, local, proposed, proposed)
		default:
			base, err := p.client.Baseline(v.id, v.module)
			if err != nil {
				return nil, err
			}
			return p.compared(v.source, local, base, nil)
		}
	})
}

func (p *page) establish(v *comparison) {
	local := p.current()
	if !v.plan.Matches(local) {
		p.fail(configsync.ErrChanged)
		return
	}
	p.run("正在保存共同基线", func(ctx context.Context) (func(), error) {
		base := v.proposed
		if base == nil {
			var err error
			base, err = v.plan.Correspondence()
			if err != nil {
				return nil, err
			}
		}
		done, err := p.compared(v.source, local, base, nil)
		if err != nil || ctx.Err() != nil {
			return nil, err
		}
		return done, p.client.SetBaseline(v.id, v.module, base)
	})
}

func (p *page) locate(v *comparison, line int) {
	if p.opts.Locate != nil && line > 0 {
		if !v.plan.Matches(p.current()) {
			p.fail(configsync.ErrChanged)
			return
		}
		p.opts.Locate(line)
	}
}

func (p *page) preview(v *comparison) {
	local, ids := p.current(), p.selected.PeekKeys()
	p.run("正在预检所选变更", func(context.Context) (func(), error) {
		candidate, err := v.plan.Preview(local, ids, p.opts.Environment)
		return func() {
			if !v.plan.Matches(p.current()) {
				p.fail(configsync.ErrChanged)
				return
			}
			p.show(screen{diff: v, preview: candidate})
		}, err
	})
}

func (p *page) handoff(v *comparison, candidate *configsync.Preview) {
	if p.opts.Preview == nil || candidate.Blocked() {
		return
	}
	if !v.plan.Matches(p.current()) {
		p.fail(configsync.ErrChanged)
		return
	}
	p.opts.Preview(fmt.Sprintf("%s · %s", v.label, scopeLabel(v.module)), bytes.Clone(candidate.Raw))
}

func (p *page) prepare() {
	if !p.credentialsReady() {
		return
	}
	module, err := p.module()
	if err != nil {
		p.fail(err)
		return
	}
	r, local, encrypt := p.target(), p.current(), p.encrypted.Peek()
	p.run("正在检查私有仓库和文件版本", func(ctx context.Context) (func(), error) {
		u, err := p.client.PrepareScopedUpload(ctx, r, local, module, encrypt)
		return func() {
			if !bytes.Equal(local, p.current()) {
				p.fail(configsync.ErrChanged)
				return
			}
			p.show(screen{upload: u})
		}, err
	})
}

func (p *page) approve(u *configsync.Upload) {
	local := p.current()
	p.show(screen{})
	p.run("正在上传已批准的版本", func(ctx context.Context) (func(), error) {
		err := u.Approve(ctx, local)
		return func() { p.info("已上传到 " + u.Target().String() + "，本地配置和基线未变") }, err
	})
}
