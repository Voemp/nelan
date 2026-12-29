package proxies

import (
	"cmp"
	"fmt"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/subscription"
	"nelan/internal/ui/kit"
)

// A Location includes the exact document digest and the definition path.
// A provider name alone cannot identify a stable endpoint between refreshes.
type localFacts map[profile.Location]subscription.Facts

func concrete(n profile.Proxy) bool {
	return n.Version != "" && n.Path != "" && !n.Ambiguous && n.Type != "" &&
		(subscription.Policy{}).Exclusion(subscription.Observation{Name: n.Name, Type: n.Type}) == ""
}

func attributes(f subscription.Facts) string {
	if !f.Verified {
		return "地区、运营商未知"
	}
	return fmt.Sprintf("地区 %s · 运营商 %s（本机确认）", cmp.Or(f.Region, "未知"), cmp.Or(f.Carrier, "未知"))
}

func validAttribute(s string) bool {
	return utf8.RuneCountInString(s) <= 48 && !strings.ContainsAny(s, ":/@?#\\") &&
		strings.IndexFunc(s, unicode.IsControl) < 0 && s != "未知" && !strings.EqualFold(s, "unknown")
}

func (p *page) factsDialog(n *profile.Proxy, panel ui.Element) {
	old := p.facts.Peek()[n.Location]
	region, carrier := ui.NewSignal(old.Region), ui.NewSignal(old.Carrier)
	draft := func() subscription.Facts {
		return subscription.Facts{Region: strings.TrimSpace(region.Get()), Carrier: strings.TrimSpace(carrier.Get()), Verified: true}
	}
	stale := func() bool { return p.order.Get().nodes[n.Name] != *n }
	invalid := func() bool {
		f := draft()
		return !validAttribute(f.Region) || !validAttribute(f.Carrier)
	}
	disabled := func() bool {
		f := draft()
		return stale() || invalid() || f.Region == "" && f.Carrier == "" || old == f
	}
	save := func(clear bool) {
		if p.editing.Peek() != n || !concrete(*n) || ui.Untrack(stale) || !clear && ui.Untrack(disabled) {
			return
		}
		next := maps.Clone(p.facts.Peek())
		if clear {
			delete(next, n.Location)
		} else {
			next[n.Location] = ui.Untrack(draft)
		}
		p.facts.Set(next)
		p.editing.Set(nil)
	}
	panel.Children(func() {
		ui.Text("核实节点属性  /  "+n.Name).Style(kit.TextTitle, clip, s.Width(s.Fill)).Tooltip(n.Name)
		ui.Text(fmt.Sprintf("%s · 本文件第 %d 行。仅填写你已核实的信息，未知留空。名称和延迟不能证明属地，固定地区不保证固定公网 IP。", n.Type, n.Line)).
			Style(kit.TextBody, s.Width(s.Fill))
		kit.TextField(region, kit.WithLabel("地区"), kit.WithAriaLabel("已核实地区"), kit.WithFullWidth())
		kit.TextField(carrier, kit.WithLabel("运营商"), kit.WithAriaLabel("已核实运营商"), kit.WithFullWidth())
		ui.Text(func() string {
			switch {
			case stale():
				return "节点定义已变更，请关闭后重新核实。"
			case invalid():
				return "请填写不超过 48 个字的名称，不要输入网址或凭据。未知请留空。"
			default:
				return "仅在本机内存中用于此节点，配置更改或退出后清除。不上传，也不写入 YAML。"
			}
		}).Style(kit.TextMuted, s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Wrap(true)).Children(func() {
			if old.Verified {
				small("清除记录", func() { save(true) }).Disabled(stale)
			}
			kit.Button("取消", kit.WithOnClick(func() { p.editing.Set(nil) }))
			kit.Button("确认本地记录", kit.WithVariant(kit.ButtonPrimary), kit.WithDisabled(disabled), kit.WithOnClick(func() { save(false) }))
		})
	})
}
