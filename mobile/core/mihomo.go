package core

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync/atomic"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/process"
	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/component/trie"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/dns"
	// v1.19.36 links config.temporaryUpdateGeneral from this package. Never
	// run the desktop executor, which owns system listeners and update jobs.
	_ "github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

// Mihomo's selector stores the current choice in an unsynchronized string.
// Publish an immutable copy for future dials. Existing streams keep their
// original chains, including when the group is nested in another selector.
type selector struct {
	*outboundgroup.Selector
	current atomic.Pointer[outboundgroup.Selector]
}

func (s *selector) choose(name string) error {
	next := *s.current.Load()
	if err := next.Set(name); err != nil {
		return errors.New("所选成员不在该策略组内")
	}
	s.current.Store(&next)
	return nil
}
func (s *selector) Now() string { return s.current.Load().Now() }
func (s *selector) Unwrap(m *C.Metadata, touch bool) C.Proxy {
	return s.current.Load().Unwrap(m, touch)
}
func (s *selector) SupportUDP() bool                { return s.current.Load().SupportUDP() }
func (s *selector) IsL3Protocol(m *C.Metadata) bool { return s.current.Load().IsL3Protocol(m) }
func (s *selector) DialContext(ctx context.Context, m *C.Metadata) (C.Conn, error) {
	return s.current.Load().DialContext(ctx, m)
}
func (s *selector) ListenPacketContext(ctx context.Context, m *C.Metadata) (C.PacketConn, error) {
	return s.current.Load().ListenPacketContext(ctx, m)
}

type configuration struct {
	*config.Config
	preview   Response
	choices   map[string]*selector
	dials     atomic.Pointer[ingress]
	resolvers dns.Resolvers
	mapper    *dns.ResolverEnhancer
	service   *dns.Service
}

// Call only after all old ingress has quiesced. Upstream parses its own raw
// representation of the reviewed document, including its rule wrappers.
func compile(r *reviewed, previous *configuration) (result *configuration, err error) {
	defer func() {
		if recover() != nil {
			result, err = nil, errYAML
		}
	}()
	cfg, err := config.ParseRawConfig(r.raw)
	if err != nil {
		return nil, errYAML
	}
	state := &configuration{Config: cfg, preview: r.preview(), choices: make(map[string]*selector)}
	defer func() {
		if result == nil {
			state.close()
		}
	}()
	if len(cfg.Rules) != len(state.preview.Rules) {
		return nil, errYAML
	}
	for _, rule := range cfg.Rules {
		if _, ok := rule.(C.RuleWrapper); !ok {
			return nil, errYAML
		}
	}
	for _, g := range state.preview.Groups {
		proxy, ok := cfg.Proxies[g.Name].(*adapter.Proxy)
		if !ok {
			return nil, errYAML
		}
		group, ok := proxy.Adapter().(outboundgroup.ProxyGroup)
		if !ok {
			return nil, errYAML
		}
		members := group.Proxies()
		if len(members) != len(g.All) {
			return nil, errYAML
		}
		for i, p := range members {
			if p.Name() != g.All[i] {
				return nil, errYAML
			}
		}
		if original, ok := group.(*outboundgroup.Selector); ok {
			s := &selector{Selector: original}
			s.current.Store(original)
			// All compatible providers and parent groups reference this same
			// *adapter.Proxy. Replace its adapter before anything can dial.
			proxy.ProxyAdapter = s
			state.choices[g.Name] = s
		}
	}
	for _, p := range cfg.Proxies {
		proxy, ok := p.(*adapter.Proxy)
		if !ok {
			return nil, errYAML
		}
		if _, group := proxy.Adapter().(outboundgroup.ProxyGroup); !group {
			proxy.ProxyAdapter = &guardedAdapter{proxy.Adapter(), &state.dials}
		}
	}
	if d := cfg.DNS; d.Enable {
		ip6 := d.IPv6 && cfg.General.IPv6
		// The upstream DNS cache can retry asynchronously after cancellation.
		// Route its direct sockets through this configuration's guarded DIRECT
		// adapter. A stale retry must never use a later session's socket hook.
		for _, list := range [][]dns.NameServer{d.NameServer, d.DefaultNameserver, d.ProxyServerNameserver, d.DirectNameServer} {
			for i := range list {
				if list[i].ProxyName != "" || list[i].ProxyAdapter != nil {
					return nil, errYAML
				}
				list[i].ProxyAdapter = cfg.Proxies["DIRECT"]
			}
		}
		state.resolvers = dns.NewResolver(dns.Config{
			Main: d.NameServer, Default: d.DefaultNameserver, IPv6: ip6, IPv6Timeout: d.IPv6Timeout,
			ProxyServer: d.ProxyServerNameserver, DirectServer: d.DirectNameServer, DirectFollowPolicy: d.DirectFollowPolicy,
			CacheAlgorithm: d.CacheAlgorithm, CacheMaxSize: d.CacheMaxSize,
		})
		state.mapper = dns.NewEnhancer(dns.EnhancerConfig{
			IPv6: ip6, EnhancedMode: d.EnhancedMode, FakeIPPool: d.FakeIPPool, FakeIPSkipper: d.FakeIPSkipper,
			FakeIPTTL: d.FakeIPTTL, FakeIPDisableMapping: d.FakeIPDisableMapping, UseHosts: d.UseHosts,
		})
		// An app can retain a previously issued address across a reload. Keep
		// the binding and allocator position when the DNS mode and pool agree.
		if previous != nil && previous.mapper != nil && previous.DNS.EnhancedMode == d.EnhancedMode &&
			previous.DNS.FakeIPRange.Masked() == d.FakeIPRange.Masked() {
			state.mapper.PatchFrom(previous.mapper)
		}
		state.service = dns.NewService(state.resolvers, state.mapper)
	}
	return state, nil
}

func (c *configuration) activate() {
	tunnel.UpdateProxies(c.Proxies, c.Providers)
	tunnel.UpdateRules(c.Rules, c.SubRules, c.RuleProviders)
	tunnel.SetMode(c.General.Mode)
	tunnel.SetFindProcessMode(process.FindProcessOff)
	dialer.SetTcpConcurrent(c.General.TCPConcurrent)
	adapter.UnifiedDelay.Store(c.General.UnifiedDelay)
	resolver.DisableIPv6 = !c.General.IPv6
	resolver.DefaultHosts = resolver.NewHosts(c.Hosts)
	if d := c.DNS; d.Enable {
		r := c.resolvers
		resolver.DefaultResolver = r
		resolver.DefaultHostMapper = c.mapper
		resolver.DefaultService = c.service
		resolver.UseSystemHosts = d.UseSystemHosts
		resolver.ProxyServerHostResolver = r.Resolver
		if r.ProxyResolver.Invalid() {
			resolver.ProxyServerHostResolver = r.ProxyResolver
		}
		resolver.DirectHostResolver = r.Resolver
		if r.DirectResolver.Invalid() {
			resolver.DirectHostResolver = r.DirectResolver
		}
	}
	tunnel.OnRunning()
}

// Every provider allowed by review is an in-memory compatible provider.
// Its only background job is an explicitly reviewed health check.
func (c *configuration) startChecks() {
	for _, provider := range c.Providers {
		_ = provider.Initial()
	}
}

func (c *configuration) close() {
	for _, p := range c.Providers {
		if closer, ok := p.(io.Closer); ok {
			_ = closer.Close()
		}
	}
	for _, p := range c.Proxies {
		_ = p.Close()
	}
}

func clearConfiguration() {
	if r := resolver.DefaultResolver; r != nil {
		r.ResetConnection()
	}
	resolver.DefaultResolver = nil
	resolver.DefaultHostMapper = nil
	resolver.DefaultService = nil
	resolver.DirectHostResolver = nil
	resolver.ProxyServerHostResolver = nil
	resolver.UseSystemHosts = false
	resolver.DefaultHosts = resolver.NewHosts(trie.New[resolver.HostValue]())
	tunnel.UpdateRules(nil, nil, nil)
	tunnel.UpdateProxies(nil, nil)
}

func (c *configuration) snapshot() Response {
	out := c.preview
	out.Running = true
	out.Groups = slices.Clone(out.Groups)
	for i, g := range out.Groups {
		out.Groups[i].All = slices.Clone(g.All)
		out.Groups[i].Now = c.Proxies[g.Name].Adapter().(outboundgroup.ProxyGroup).Now()
	}
	mgr := statistic.DefaultManager
	mgr.Range(func(t statistic.Tracker) bool {
		info := t.Info()
		m := info.Metadata
		if m.Type == C.INNER {
			return true
		}
		if len(out.Connections) >= 256 {
			out.Truncated = true
			return false
		}
		entry := Connection{
			ID: t.ID(), Start: info.Start, Revision: out.Revision, DestinationPort: m.DstPort,
			Network: m.NetWork.String(), Type: m.Type.String(), Rule: info.Rule, RulePayload: info.RulePayload,
			Chains: slices.Clone([]string(info.Chain)), Upload: info.UploadTotal.Load(), Download: info.DownloadTotal.Load(),
		}
		if m.DstIP.IsValid() {
			entry.DestinationIP = m.DstIP.String()
		}
		if safeName(m.Host) {
			entry.Host = m.Host
		}
		out.Connections = append(out.Connections, entry)
		return true
	})
	// Upstream publishes matches and aggregate byte counts before updating
	// each tracker. Sample the totals last so they include the observed rows.
	out.Rules = slices.Clone(out.Rules)
	for i, r := range c.Rules {
		out.Rules[i].Hits = r.(C.RuleWrapper).HitCount()
	}
	out.UploadTotal, out.DownloadTotal = mgr.Total()
	out.UploadRate, out.DownloadRate = mgr.Now()
	return out
}
