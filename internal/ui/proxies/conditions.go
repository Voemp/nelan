package proxies

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

const (
	direct    = "本机直连目标"
	unrelayed = "节点未指定中转"
	via       = "经指定中转"
	unknown   = "中转未知"
)

// Applying a display filter is never authority to probe or select a node.
type conditions struct {
	line, route, relay string
	region, carrier    string
}

func (f conditions) accepts(name string, node profile.Proxy, facts subscription.Facts) bool {
	if f.line != "" && f.line != name {
		return false
	}
	if f.region != "" || f.carrier != "" {
		policy := subscription.Policy{Region: f.region, Carrier: f.carrier}
		if policy.Exclusion(subscription.Observation{Name: name, Type: node.Type, Facts: facts}) != "" {
			return false
		}
	}
	switch f.route {
	case direct:
		return name == "DIRECT" || strings.EqualFold(node.Type, "direct") && node.DialerProxy == ""
	case unrelayed:
		return concrete(node) && node.DialerProxy == ""
	case via:
		return f.relay != "" && node.DialerProxy == f.relay
	case unknown:
		return node.Name == "" && !isBuiltin(name)
	}
	return f.route == ""
}

func isBuiltin(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL":
		return true
	}
	return false
}

func (m *Model) conditions() conditions {
	f := conditions{line: m.lineName.Get(), route: m.route.Get(),
		region: strings.TrimSpace(m.region.Get()), carrier: strings.TrimSpace(m.carrier.Get())}
	if f.route == via {
		f.relay = m.relay.Get()
	}
	return f
}

func (m *Model) resetConditions() {
	m.lineName.Set("")
	m.route.Set("")
	m.relay.Set("")
	m.region.Set("")
	m.carrier.Set("")
	m.filtering.Set(false)
}

var funnel = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M3 4h18l-7 9v5l-4 2v-7z"/></svg>`))

func (p *page) filters() {
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(6), s.PaddingBottom(10)).Children(func() {
		ui.Row().Style(line, s.Wrap(true)).Children(func() {
			kit.TextField(p.lineName, kit.WithPlaceholder("指定线路完整名称"), kit.WithInputSize(kit.SizeSM),
				kit.WithAriaLabel("指定线路"), kit.WithStyle(s.Width(156)))
			kit.TextField(p.region, kit.WithPlaceholder("地区"), kit.WithInputSize(kit.SizeSM),
				kit.WithAriaLabel("筛选地区"), kit.WithStyle(s.Width(100)))
			kit.TextField(p.carrier, kit.WithPlaceholder("运营商"), kit.WithInputSize(kit.SizeSM),
				kit.WithAriaLabel("筛选运营商"), kit.WithStyle(s.Width(118)))
			kit.Select(p.route, []string{"", direct, unrelayed, via, unknown},
				kit.WithAriaLabel("中转条件"), kit.WithSelectWidth(148), kit.WithSelectSize(kit.SizeSM),
				kit.WithSelectFormat(func(v string) (string, string) {
					if v == "" {
						return "全部路径", ""
					}
					return v, ""
				}))
			ui.Show(func() bool { return p.route.Get() == via }, func() {
				kit.TextField(p.relay, kit.WithPlaceholder("中转节点或组完整名称"), kit.WithInputSize(kit.SizeSM),
					kit.WithAriaLabel("指定中转"), kit.WithStyle(s.Width(180)))
			})
			small("重置条件", p.resetConditions)
		})
		ui.Text("仅筛选当前视图。中转依据 dialer-proxy 声明。未经本地确认的地区、运营商未知，可在节点详情中核实。").
			Style(kit.TextCaption, s.Width(s.Fill), s.PaddingX(20))
	})
}
