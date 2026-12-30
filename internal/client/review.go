package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"nelan/internal/mihomo"
	"nelan/internal/profile"
)

// Review is immutable. The file on disk can be newer than the running
// document (an external editor). Keep the two comparisons separate.
type Review struct {
	Source             string
	Before, Next       *profile.Document
	Diff               *profile.Preview
	File               *profile.Preview
	External           bool
	Warnings, Blockers []string
}

func Version(d *profile.Document) string {
	if d == nil {
		return ""
	}
	return d.Version
}
func Raw(d *profile.Document) []byte {
	if d == nil {
		return nil
	}
	return d.Raw
}

func (m *Manager) Preview(ctx context.Context, source, base string, raw []byte) (*Review, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	state := m.State()
	if base != Version(state.Document) {
		return nil, profile.ErrStale
	}
	file, err := m.files.PreviewAt(base, raw)
	if err != nil {
		return nil, err
	}
	return m.review(state, source, file, false)
}

// ReviewDisk lets the user inspect the current external file or explicitly
// replace it with another candidate. It never silently updates the base.
func (m *Manager) ReviewDisk(source string, raw []byte) (*Review, error) {
	state := m.State()
	if raw == nil {
		d, err := m.files.Load()
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, errors.New("配置文件已移走，可从编辑器或版本历史重新保存")
		}
		raw = d.Raw
		file, err := m.files.PreviewAt(d.Version, raw)
		if err != nil {
			return nil, err
		}
		return m.review(state, source, file, true)
	}
	file, err := m.files.Preview(raw)
	if err != nil {
		return nil, err
	}
	return m.review(state, source, file, true)
}

func (m *Manager) Partial(r *Review, ids ...int) (*Review, error) {
	if r == nil || r.Diff == nil || r.File == nil {
		return nil, profile.ErrSelection
	}
	p, err := r.Diff.Select(ids...)
	if err != nil {
		return nil, err
	}
	state := m.State()
	if Version(state.Document) != Version(r.Before) {
		return nil, profile.ErrStale
	}
	if r.File == r.Diff {
		return m.review(state, r.Source, p, r.External)
	}
	return m.revise(r, p.Raw())
}

// WithoutControllers is a revision of a specific candidate. A new preview
// would inadvertently accept a different file selected by an external editor.
func (m *Manager) WithoutControllers(r *Review) (*Review, error) {
	if r == nil || r.File == nil || r.Next == nil || !bytes.Equal(r.File.Raw(), r.Next.Raw) {
		return nil, profile.ErrStale
	}
	raw, err := RemoveControllers(r.Next.Raw)
	if err != nil {
		return nil, err
	}
	next, err := m.revise(r, raw)
	if err == nil {
		next.Warnings = append(next.Warnings, "已从候选中移除外部控制器声明。内核将使用本机专用控制通道，原外部面板将无法接入。")
	}
	return next, err
}

func (m *Manager) revise(r *Review, raw []byte) (*Review, error) {
	state := m.State()
	if Version(state.Document) != Version(r.Before) {
		return nil, profile.ErrStale
	}
	f, err := m.files.Revise(r.File, raw)
	if err != nil {
		return nil, err
	}
	return m.review(state, r.Source, f, r.External)
}

func (m *Manager) review(s *State, source string, file *profile.Preview, external bool) (*Review, error) {
	d, err := profile.Parse(file.Raw())
	if err != nil {
		return nil, err
	}
	r := &Review{Source: source, Before: s.Document, Next: d, File: file, Diff: file, External: external}
	if s.NetworkRecovery != 0 {
		r.Blockers = append(r.Blockers, "请先在首页完成网络恢复，再重新预览")
	}
	if _, err := plan(d); err != nil {
		r.Blockers = append(r.Blockers, err.Error())
	}
	if external && file.BaseVersion != Version(s.Document) {
		if file.Version == file.BaseVersion {
			r.Diff, err = profile.Compare(Raw(s.Document), d.Raw)
			if err != nil {
				return nil, err
			}
		}
		r.Warnings = append(r.Warnings, "磁盘文件与上次启用的配置不同。确认将替换磁盘文件并重新加载内核。")
	}
	if file.InvalidBase {
		r.Warnings = append(r.Warnings, "磁盘原文已损坏，差异中的原值已全部遮蔽。")
	}
	if d.Tun {
		r.Warnings = append(r.Warnings, "此配置将启用 TUN，可能改变系统路由。已开启的本机系统代理将关闭。")
		if m.guard == nil {
			r.Blockers = append(r.Blockers, ErrNoGuard.Error())
		}
	} else if s.Tun {
		r.Warnings = append(r.Warnings, "应用后关闭 TUN，原先经过虚拟网卡的流量将退出接管。")
	}
	if s.Proxy && !s.Terminal && !d.Tun && s.ProxyTarget != Loopback(d.MixedPort) {
		r.Warnings = append(r.Warnings, "当前系统代理也将切换到新的混合端口。")
	}
	if s.Terminal && d.Tun {
		r.Blockers = append(r.Blockers, ErrTerminal.Error())
	}
	if s.Proxy && !s.Terminal && !d.Tun && d.MixedPort == 0 {
		r.Blockers = append(r.Blockers, ErrMixed.Error())
	}
	if m.legacy != nil && m.legacy.Active() {
		r.Blockers = append(r.Blockers, ErrAccessTun.Error())
	}
	if s.Proxy && !s.Terminal && s.ProxyTarget == "" {
		r.Blockers = append(r.Blockers, ErrAccessProxy.Error())
	}
	if err := validateManagement(d.Raw); err != nil {
		r.Blockers = append(r.Blockers, err.Error())
	}
	if m.access != nil {
		if err := m.access.Preflight(d.Raw); err != nil {
			r.Blockers = append(r.Blockers, err.Error())
		}
	}
	known := map[string]bool{}
	if s.Running && s.Document != nil {
		for _, l := range s.Document.Listeners {
			known[l.Network+l.Address] = true
		}
	}
	probes := 0
	limited := false
	conflicts := d.CheckPorts(func(network, address string) error {
		if known[network+address] {
			return nil
		}
		host, _, _ := net.SplitHostPort(address)
		if !net.ParseIP(host).IsLoopback() {
			return nil
		}
		if probes >= 256 {
			limited = true
			return nil
		}
		probes++
		return profile.ProbePort(network, address)
	})
	if limited {
		r.Warnings = append(r.Warnings, "监听端口较多，已检查前 256 个新增回环端口，其余需要在启用后核对。")
	}
	for _, c := range conflicts {
		r.Blockers = append(r.Blockers, fmt.Sprintf("第 %d 行 · %s 的 %s 端口 %d 不可用", c.Line, c.Path, strings.ToUpper(c.Network), c.Port))
	}
	for _, l := range d.Listeners {
		host, _, _ := net.SplitHostPort(l.Address)
		if !net.ParseIP(host).IsLoopback() {
			r.Warnings = append(r.Warnings, fmt.Sprintf("第 %d 行 · %s 可能允许其他设备连接，请核对访问范围和认证。", l.Line, l.Path))
		}
	}
	for _, dep := range d.Dependencies {
		note := "需要本机文件，请确认内核资源目录内已提供相应文件。"
		switch {
		case dep.Remote:
			note = "确认后内核可能联网获取或自行更新，后续内容不会逐次审阅。"
			if dep.Interval > 0 {
				note += fmt.Sprintf("配置间隔 %d 秒。", dep.Interval)
			}
		case dep.Cache:
			note = "由内核管理的本地缓存。"
		}
		r.Warnings = append(r.Warnings, fmt.Sprintf("第 %d 行 · %s · %s", dep.Line, dep.Kind, note))
	}
	r.Warnings = slices.Compact(r.Warnings)
	return r, nil
}

// A conflicting controller must be removed in a user-visible draft. The core
// repeats this check at execution time, including for YAML aliases.
func validateManagement(raw []byte) error {
	var fields map[string]yaml.Node
	if yaml.Unmarshal(raw, &fields) != nil {
		return mihomo.ErrInvalidConfig
	}
	for _, name := range []string{"external-controller", "external-controller-tls", "external-controller-unix", "external-controller-pipe"} {
		f := fields[name]
		if f.Value != "" && f.Tag != "!!null" {
			return mihomo.ErrControllerConflict
		}
	}
	return nil
}

// RemoveControllers edits only plain top-level declarations. Reparse and check
// the result before offering it. Never rewrite aliases, blocks or flow YAML.
func RemoveControllers(raw []byte) ([]byte, error) {
	var root yaml.Node
	if yaml.Unmarshal(raw, &root) != nil || len(root.Content) != 1 {
		return nil, mihomo.ErrInvalidConfig
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode || doc.Style&yaml.FlowStyle != 0 {
		return nil, profile.ErrUnsafeEdit
	}
	lines := bytes.SplitAfter(raw, []byte("\n"))
	changed := false
	for i := 0; i < len(doc.Content); i += 2 {
		key, val := doc.Content[i], doc.Content[i+1]
		switch key.Value {
		case "external-controller", "external-controller-tls", "external-controller-unix", "external-controller-pipe":
			if val.Kind != yaml.ScalarNode || key.Line != val.Line || val.Anchor != "" || val.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
				return nil, profile.ErrUnsafeEdit
			}
			lines[key.Line-1] = nil
			changed = true
		}
	}
	out := bytes.Join(lines, nil)
	if !changed || validateManagement(out) != nil {
		return nil, profile.ErrUnsafeEdit
	}
	if _, err := profile.Parse(out); err != nil {
		return nil, err
	}
	return out, nil
}

const MaxImport = 8 << 20

func ImportFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxImport {
		return nil, errors.New("请选择不超过 8 MiB 的常规 YAML 文件")
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxImport+1))
	if len(b) > MaxImport {
		return nil, errors.New("配置文件已超过 8 MiB")
	}
	return b, err
}

func (m *Manager) History() ([]profile.Revision, error) { return m.files.History() }
func (m *Manager) ReadVersion(version string) (*profile.Document, error) {
	return m.files.ReadVersion(version)
}
func (m *Manager) Rollback(version string) (*Review, error) {
	p, err := m.files.PreviewRollback(version)
	if err != nil {
		return nil, err
	}
	s := m.State()
	return m.review(s, "回退配置", p, p.BaseVersion != Version(s.Document))
}

// Export refuses the live file so the save dialog cannot bypass review.
func (m *Manager) Export(path string, data []byte) error {
	if sameFile(path, m.files.Path()) {
		return errors.New("生效文件需要在编辑器中预览并应用，请另选导出位置")
	}
	return m.files.ExportPrivate(path, data)
}
func sameFile(a, b string) bool {
	a, _ = filepath.Abs(a)
	b, _ = filepath.Abs(b)
	if strings.EqualFold(a, b) {
		return true
	}
	x, e1 := os.Stat(a)
	y, e2 := os.Stat(b)
	return e1 == nil && e2 == nil && os.SameFile(x, y)
}
