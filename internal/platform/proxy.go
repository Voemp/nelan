// Package platform adapts nelan to operating system network configuration.
// The proxy files configure the system proxy on Windows, macOS and Linux and
// restore it after a normal disable or an abnormal exit. The route files
// install the IPv4 routes of the TUN data plane on these platforms and
// remove them after a normal stop or an abnormal exit.
package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Endpoint is one proxy server setting, used for the HTTP and HTTPS proxy
// of one network scope.
type Endpoint struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Port    int    `json:"port"`
}

// ServiceProxy holds the proxy settings of one network scope. Windows has a
// single scope named "Internet" shared by HTTP and HTTPS. macOS has one
// scope per network service. Linux has one scope per desktop settings store.
type ServiceProxy struct {
	Name   string   `json:"name"`
	Web    Endpoint `json:"web"`
	Secure Endpoint `json:"secure"`

	// PACEnabled and PACURL describe a PAC auto-configuration script. They
	// are read for detection only; nelan never writes them.
	PACEnabled bool   `json:"pacEnabled,omitempty"`
	PACURL     string `json:"pacUrl,omitempty"`

	// UnsetKeys distinguishes absent desktop keys from explicit empty values
	// when a backend supports deleting individual overrides on restoration.
	UnsetKeys uint8 `json:"unsetKeys,omitempty"`
}

// ProxySettings is the system proxy state across every network scope.
type ProxySettings struct {
	Services []ServiceProxy `json:"services"`
}

// proxyBackend is the platform-specific read and write layer over the
// operating system's proxy settings.
type proxyBackend interface {
	// Read returns the current system proxy settings.
	Read(ctx context.Context) (*ProxySettings, error)
	// WriteService applies the settings of one network scope.
	WriteService(ctx context.Context, svc ServiceProxy) error
	// Notify tells the operating system that the settings changed.
	// Best effort; it never fails the operation.
	Notify()
}

// Some desktops have one activation switch and separately written host
// and port keys. Their valid partial states depend on the write order.
type proxyRestorePlanner interface {
	restoreTargets(journal, *ProxySettings) ([]ServiceProxy, error)
}

// Proxy configures and restores the system proxy. The journal at
// journalPath records the settings Enable replaced and the values written,
// so Disable or the next start after an abnormal exit can restore them.
// Only fields that still hold the written values are restored, so changes
// made by the user or other software during the run are kept.
type Proxy struct {
	backend     proxyBackend
	journalPath string
	mu          sync.Mutex
}

// OpenProxy builds the platform proxy controller and restores the settings
// left behind by the previous abnormal exit, if any. Platforms without
// system proxy support return an error.
func OpenProxy(journalPath string) (*Proxy, error) {
	backend, err := newProxyBackend()
	if err != nil {
		return nil, err
	}
	return openProxy(journalPath, backend)
}

func openProxy(journalPath string, backend proxyBackend) (*Proxy, error) {
	p := &Proxy{backend: backend, journalPath: journalPath}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.restore(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

const journalVersion = 1

// writeAttempts bounds retries for one system proxy write. Writes can fail
// transiently while the OS configuration daemon is busy; a short retry
// covers that without masking a real failure.
const writeAttempts = 3

// Enable points the system proxy at the local HTTP entry point at address.
// An existing active third-party proxy or PAC script cannot be carried
// through nelan, so Enable refuses with an explanation and leaves the
// settings untouched. The journal is written before any change, so a crash
// between the journal write and the application can still be recovered.
func (p *Proxy) Enable(ctx context.Context, address string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	host, port, err := splitProxyAddress(address)
	if err != nil {
		return err
	}
	prev, found, err := readJournal(p.journalPath)
	if err != nil {
		return err
	}
	if found {
		// Replacing the journal in-place would lose ownership of services
		// still pointing at the old port if a later write fails.
		if _, err := p.availableSettings(ctx, prev.Written); err != nil {
			return err
		}
		if err := p.restore(ctx); err != nil {
			return err
		}
	}
	saved, err := p.availableSettings(ctx, nil)
	if err != nil {
		return err
	}
	written := &ProxySettings{Services: make([]ServiceProxy, len(saved.Services))}
	for i, svc := range saved.Services {
		written.Services[i] = ServiceProxy{
			Name:   svc.Name,
			Web:    Endpoint{Enabled: true, Server: host, Port: port},
			Secure: Endpoint{Enabled: true, Server: host, Port: port},
		}
	}
	entry := journal{Version: journalVersion, Address: address, Saved: saved, Written: written}
	if err := writeJournal(p.journalPath, entry); err != nil {
		return fmt.Errorf("记录系统代理恢复日志失败：%w", err)
	}
	for _, svc := range written.Services {
		if err := retryWrite(ctx, func(ctx context.Context) error {
			return p.backend.WriteService(ctx, svc)
		}); err != nil {
			rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			rollbackErr := p.restore(rollback)
			if rollbackErr != nil {
				return errors.Join(fmt.Errorf("写入网络服务 %q 的系统代理失败：%w", svc.Name, err), rollbackErr)
			}
			return fmt.Errorf("写入网络服务 %q 的系统代理失败，已回滚：%w", svc.Name, err)
		}
	}
	p.backend.Notify()
	return nil
}

// Disable restores the system proxy settings nelan replaced. A field the
// user or another program changed while nelan held it is left alone. Safe
// to call when the proxy was never enabled.
func (p *Proxy) Disable(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.restore(ctx)
}

// restore applies the journal: for every written scope whose current
// endpoints still equal the written values, the saved endpoints are written
// back. The journal is removed once nothing is left to restore; a failed
// restore keeps it so the next start retries.
func (p *Proxy) restore(ctx context.Context) error {
	journal, found, err := readJournal(p.journalPath)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	current, err := p.backend.Read(ctx)
	if err != nil {
		return fmt.Errorf("读取系统代理设置失败：%w", err)
	}
	var targets []ServiceProxy
	if planner, ok := p.backend.(proxyRestorePlanner); ok {
		targets, err = planner.restoreTargets(journal, current)
		if err != nil {
			return fmt.Errorf("无法安全恢复系统代理，日志已保留：%w", err)
		}
	} else {
		for _, written := range journal.Written.Services {
			cur := findService(current, written.Name)
			saved := findService(journal.Saved, written.Name)
			if cur == nil || saved == nil {
				continue // The network service no longer exists.
			}
			next := *cur
			next.Web = restoreEndpoint(cur.Web, written.Web, saved.Web)
			next.Secure = restoreEndpoint(cur.Secure, written.Secure, saved.Secure)
			if next != *cur {
				targets = append(targets, next)
			}
		}
	}
	var failed []string
	restored := false
	for _, next := range targets {
		if err := retryWrite(ctx, func(ctx context.Context) error {
			return p.backend.WriteService(ctx, next)
		}); err != nil {
			failed = append(failed, fmt.Sprintf("%s：%v", next.Name, err))
			continue
		}
		restored = true
	}
	if restored {
		p.backend.Notify()
	}
	if len(failed) > 0 {
		return fmt.Errorf("恢复系统代理设置失败（%s），日志已保留，下次启动会重试", strings.Join(failed, "；"))
	}
	if err := os.Remove(p.journalPath); err != nil {
		return fmt.Errorf("系统代理已恢复，但删除日志 %s 失败：%w", p.journalPath, err)
	}
	return nil
}

func restoreEndpoint(current, written, saved Endpoint) Endpoint {
	if current.Server != written.Server || current.Port != written.Port {
		return current
	}
	if current.Enabled != written.Enabled {
		saved.Enabled = current.Enabled
	}
	return saved
}

func (p *Proxy) availableSettings(ctx context.Context, owned *ProxySettings) (*ProxySettings, error) {
	current, err := p.backend.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取系统代理设置失败：%w", err)
	}
	if len(current.Services) == 0 {
		return nil, errors.New("没有可设置代理的网络服务")
	}
	for _, svc := range current.Services {
		if svc.PACEnabled {
			return nil, fmt.Errorf("网络服务 %q 启用了 PAC 自动配置，nelan 无法接续，已保留原设置", svc.Name)
		}
		var written *ServiceProxy
		if owned != nil {
			written = findService(owned, svc.Name)
		}
		if svc.Web.Enabled && (written == nil || svc.Web != written.Web) {
			return nil, fmt.Errorf("网络服务 %q 已启用系统代理 %s，nelan 无法接续，已保留原设置", svc.Name, describeEndpoint(svc.Web))
		}
		if svc.Secure.Enabled && (written == nil || svc.Secure != written.Secure) {
			return nil, fmt.Errorf("网络服务 %q 已启用 HTTPS 系统代理 %s，nelan 无法接续，已保留原设置", svc.Name, describeEndpoint(svc.Secure))
		}
	}
	return current, nil
}

func findService(settings *ProxySettings, name string) *ServiceProxy {
	for i := range settings.Services {
		if settings.Services[i].Name == name {
			return &settings.Services[i]
		}
	}
	return nil
}

func describeEndpoint(ep Endpoint) string {
	if ep.Port > 0 {
		return net.JoinHostPort(ep.Server, strconv.Itoa(ep.Port))
	}
	return ep.Server
}

func splitProxyAddress(address string) (host string, port int, err error) {
	host, portStr, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return "", 0, fmt.Errorf("系统代理地址 %q 无效，请使用回环地址和端口", address)
	}
	port, err = strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("系统代理地址 %q 的端口无效", address)
	}
	return host, port, nil
}

// retryWrite runs write up to writeAttempts times, with a short pause
// between attempts, and honors context cancellation.
func retryWrite(ctx context.Context, write func(context.Context) error) error {
	var err error
	for attempt := 0; attempt < writeAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err = write(ctx); err == nil {
			return nil
		}
		if attempt < writeAttempts-1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return err
}

// journal records what Enable replaced and wrote, so a later start or a
// Disable can restore it field by field.
type journal struct {
	Version int            `json:"version"`
	Address string         `json:"address"`
	Saved   *ProxySettings `json:"saved"`
	Written *ProxySettings `json:"written"`
}

func readJournal(path string) (journal, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return journal{}, false, nil
	}
	if err != nil {
		return journal{}, false, fmt.Errorf("读取系统代理恢复日志失败：%w", err)
	}
	var j journal
	if err := json.Unmarshal(data, &j); err != nil {
		return journal{}, false, fmt.Errorf("系统代理恢复日志 %s 已损坏：%w", path, err)
	}
	if !j.valid() {
		return journal{}, false, fmt.Errorf("系统代理恢复日志 %s 内容无效，未做改动", path)
	}
	return j, true, nil
}

func (j journal) valid() bool {
	if j.Version != journalVersion || j.Saved == nil || j.Written == nil || len(j.Written.Services) == 0 {
		return false
	}
	address := j.Address
	if address == "" {
		address = describeEndpoint(j.Written.Services[0].Web)
	}
	host, port, err := splitProxyAddress(address)
	if err != nil {
		return false
	}
	want := Endpoint{Enabled: true, Server: host, Port: port}
	seen := make(map[string]bool, len(j.Written.Services))
	for _, svc := range j.Written.Services {
		if svc.Name == "" || seen[svc.Name] || svc.Web != want || svc.Secure != want || findService(j.Saved, svc.Name) == nil {
			return false
		}
		seen[svc.Name] = true
	}
	return true
}

// writeJournal replaces the journal atomically via the shared atomic file
// writer used by every journal in this package.
func writeJournal(path string, j journal) error {
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicFile(path, data)
}
