package rulesview

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/policy"
	"nelan/internal/ui/kit"
)

type form struct {
	target, network, expected *ui.Signal[string]
	extra, applied            *ui.Signal[policy.Query]
	more                      *ui.Signal[bool]
	dirty                     *ui.Memo[bool]
}

func newForm(opts Options) *form {
	q := opts.Query
	network := strings.ToUpper(q.Network)
	if q == (policy.Query{}) {
		network = "TCP"
	}
	f := &form{target: ui.NewSignal(q.Address()), network: ui.NewSignal(network), expected: ui.NewSignal(opts.Expected),
		extra: ui.NewSignal(metadata(q)), applied: ui.NewSignal(q), more: ui.NewSignal(false)}
	f.dirty = ui.NewMemo(func() bool {
		applied := f.applied.Get()
		return applied != (policy.Query{}) && (f.target.Get() != applied.Address() || f.network.Get() != strings.ToUpper(applied.Network) || f.extra.Get() != metadata(applied))
	})
	ui.Watch(f.target.Get, func(target, _ string) {
		// Never silently reuse a historical DNS answer for a different host.
		old, extra := f.applied.Peek(), f.extra.Peek()
		if old.Host != "" && old.IP != "" && extra.IP == old.IP && target != old.Address() {
			extra.IP = ""
			f.extra.Set(extra)
		}
	})
	return f
}

func metadata(q policy.Query) policy.Query {
	if q.Host == "" {
		q.IP = ""
	}
	q.Host, q.Port, q.Network = "", 0, ""
	return q
}

func (f *form) use(q policy.Query) {
	f.target.Set(q.Address())
	f.network.Set(strings.ToUpper(q.Network))
	f.extra.Set(metadata(q))
	f.applied.Set(q)
}

func (f *form) read() (policy.Query, error) {
	addr, err := policy.NewQuery(f.target.Peek(), f.network.Peek())
	if err != nil {
		return policy.Query{}, err
	}
	q := f.extra.Peek()
	q.Host, q.Port, q.Network = addr.Host, addr.Port, addr.Network
	if addr.IP != "" {
		if q.IP != "" && q.IP != addr.IP {
			return policy.Query{}, errors.New("目标和补充条件的 IP 不一致")
		}
		q.IP = addr.IP
	}
	return q, nil
}

type request struct {
	query    policy.Query
	expected string
}

type prediction struct {
	request
	diagnosis *policy.Diagnosis
}

func (v *view) request() request { return request{v.form.applied.Get(), v.form.expected.Get()} }

func (v *view) diagnosis() *policy.Diagnosis {
	if v.form.dirty.Get() {
		return nil
	}
	if r := v.analysis.Get(); r != nil && r.request == v.request() {
		return r.diagnosis
	}
	return nil
}

func (v *view) run() {
	q, err := v.form.read()
	if err != nil {
		v.notice.Set(err.Error())
		return
	}
	v.notice.Set("")
	v.form.use(q)
	v.search.Set("")
	v.tab.Set("rules")
	if pred := v.analysis.Peek(); pred != nil && pred.query == q && pred.diagnosis != nil {
		v.reveal(resultIndex(pred.diagnosis.Result))
	}
}

func (v *view) queryBar() {
	f := v.form
	ui.Row().Style(row, style.Wrap(true)).Children(func() {
		ui.Box().Style(flex, style.MinWidth(165)).Children(func() {
			kit.TextField(f.target, kit.WithPlaceholder("域名或 IP，可带端口"), kit.WithAriaLabel("推演目标"), kit.WithOnSubmit(v.run),
				kit.WithInputSize(kit.SizeMD), kit.WithKey("rules-query"), kit.WithFullWidth())
		})
		kit.Select(f.network, []string{"TCP", "UDP", ""}, kit.WithSelectWidth(78), kit.WithAriaLabel("传输协议"), kit.WithKey("rules-network"),
			kit.WithSelectFormat(func(s string) (string, string) {
				if s == "" {
					return "未知", ""
				}
				return s, ""
			}))
		kit.Button(func() string {
			if f.extra.Get() != (policy.Query{}) {
				return "已加条件"
			}
			return "更多条件"
		},
			kit.WithVariant(kit.ButtonGhost), kit.WithKey("rules-more"), kit.WithOnClick(func() { f.more.Set(true) }))
		kit.Button("规则推演", kit.WithVariant(kit.ButtonPrimary), kit.WithKey("rules-run"), kit.WithOnClick(v.run))
		kit.SelectDynamic(f.expected, func() []string { return append([]string{""}, v.p.Targets()...) },
			kit.WithAriaLabel("期望策略"), kit.WithKey("rules-expected"), kit.WithSelectWidth(126), kit.WithStyle(style.Width(138)),
			kit.WithSelectFormat(func(s string) (string, string) {
				if s == "" {
					return "未指定期望", ""
				}
				return s, ""
			}))
		button("收藏目标", "rules-save-favorite", kit.ButtonSecondary, v.saveFavorite, kit.WithDisabled(func() bool { return v.busy.Get() || v.favoriteErr != nil }))
	})
	kit.Modal(f.more, 540, v.conditions, kit.WithModalTitle("补充匹配条件"),
		kit.WithModalStyle(style.Padding(18), style.Gap(9), style.MaxHeight(style.Fill), style.Overflow(style.Scroll)))
}

func (v *view) conditions(panel ui.Element) {
	q := v.form.extra.Peek()
	var uid, dscp string
	if q.UID != 0 {
		uid = strconv.FormatUint(uint64(q.UID), 10)
	}
	if q.HasDSCP {
		dscp = strconv.Itoa(int(q.DSCP))
	}
	draft := []struct {
		label, placeholder string
		value              *ui.Signal[string]
	}{
		{"目标 IP", "有解析结果时填写", ui.NewSignal(q.IP)},
		{"进程名", "如 browser.exe", ui.NewSignal(q.Process)},
		{"进程路径", "完整路径，可选", ui.NewSignal(q.ProcessPath)},
		{"源 IP", "如 192.168.1.2", ui.NewSignal(q.SourceIP)},
		{"源端口", "1 至 65535", ui.NewSignal(portText(q.SourcePort))},
		{"入站类型", "如 HTTP 或 TUN", ui.NewSignal(q.InType)},
		{"入站名称", "与配置中的名称一致", ui.NewSignal(q.InName)},
		{"入站端口", "1 至 65535", ui.NewSignal(portText(q.InPort))},
		{"进程 UID", "Linux 或 Android，可选", ui.NewSignal(uid)},
		{"DSCP", "0 至 63，可选", ui.NewSignal(dscp)},
		{"入站用户", "入站身份名称，可选", ui.NewSignal(q.InUser)},
	}
	warning := ui.NewSignal("")
	panel.Children(func() {
		ui.Text("补充匹配条件").Style(kit.TextTitle)
		ui.Text("空白项按未知处理。推演只读取已有信息，不发起网络请求。").Style(kit.TextMuted)
		for i := 0; i < len(draft); i += 2 {
			ui.Row().Style(row).Children(func() {
				for _, field := range draft[i:min(i+2, len(draft))] {
					ui.Box().Style(flex, style.Width(0)).Children(func() {
						kit.TextField(field.value, kit.WithLabel(field.label), kit.WithAriaLabel("填写"+field.label), kit.WithKey("rules-extra-"+field.label),
							kit.WithPlaceholder(field.placeholder), kit.WithFullWidth(), kit.WithInputSize(kit.SizeSM))
					})
				}
			})
		}
		ui.Show(func() bool { return warning.Get() != "" }, func() { ui.Text(warning).Style(kit.TextMuted, style.TextColor(kit.Tokens.Danger)) })
		ui.Row().Style(row).Children(func() {
			button("清空条件", "rules-extra-clear", kit.ButtonGhost, func() {
				for _, field := range draft {
					field.value.Set("")
				}
				q = policy.Query{}
				warning.Set("")
			})
			ui.Box().Style(flex)
			button("取消", "rules-extra-cancel", kit.ButtonSecondary, func() { v.form.more.Set(false) })
			button("使用条件", "rules-extra-ok", kit.ButtonPrimary, func() {
				get := func(i int) string { return strings.TrimSpace(draft[i].value.Peek()) }
				q.IP, q.Process, q.ProcessPath, q.SourceIP, q.InType, q.InName = get(0), get(1), get(2), get(3), get(5), get(6)
				for _, ip := range []string{q.IP, q.SourceIP} {
					if _, err := netip.ParseAddr(ip); ip != "" && err != nil {
						warning.Set("请输入有效的 IP 地址")
						return
					}
				}
				for i, ptr := range map[int]*uint16{4: &q.SourcePort, 7: &q.InPort} {
					*ptr = 0
					if get(i) == "" {
						continue
					}
					n, err := strconv.ParseUint(get(i), 10, 16)
					if err != nil || n == 0 {
						warning.Set("端口应为 1 至 65535")
						return
					}
					*ptr = uint16(n)
				}
				q.UID, q.DSCP, q.HasDSCP, q.InUser = 0, 0, get(9) != "", get(10)
				if get(8) != "" {
					n, err := strconv.ParseUint(get(8), 10, 32)
					if err != nil || n == 0 {
						warning.Set("请输入大于 0 的进程 UID")
						return
					}
					q.UID = uint32(n)
				}
				if q.HasDSCP {
					n, err := strconv.ParseUint(get(9), 10, 6)
					if err != nil {
						warning.Set("DSCP 应为 0 至 63")
						return
					}
					q.DSCP = uint8(n)
				}
				v.form.extra.Set(q)
				v.form.more.Set(false)
				if v.form.target.Peek() != "" {
					v.run()
				}
			})
		})
	})
}

func portText(n uint16) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(int(n))
}

func (v *view) history() {
	h := v.opts.History
	if h == nil {
		return
	}
	version := h.Version
	if version == "" {
		version = "版本未知"
	}
	if h.Line > 0 {
		version += fmt.Sprintf(" · L%d", h.Line)
	}
	ui.Row().Style(row).Children(func() {
		ui.Text("历史命中").Style(kit.TextSection)
		var fields []string
		for _, part := range []string{version, h.Query.Address(), h.Query.Network, h.Target, h.Rule} {
			if part != "" {
				fields = append(fields, part)
			}
		}
		ui.Text(strings.Join(fields, "  ·  ")).Style(kit.TextMuted, line, flex).Key("rules-history").TooltipTruncated()
		if v.opts.Connections != nil && h.Rule != "" {
			button("查看记录", "rules-history-connections", kit.ButtonGhost, func() { v.opts.Connections(h.Rule) })
		}
		if r, ok := v.p.UniqueRule(h.Rule); ok {
			button("查看现位置", "rules-history-jump", kit.ButtonGhost, func() { v.reveal(r.Index); v.locate(r.Line) })
		} else if h.Rule != "" {
			ui.Text("当前版本无唯一对应项").Style(caption)
		}
	})
}

func resultIndex(r policy.Result) int {
	if r.Matched {
		return r.Rule.Index
	}
	for _, s := range r.Trace {
		if s.Status == policy.Unknown {
			return s.Index
		}
	}
	return -1
}

func (v *view) result() {
	ui.Watch(v.analysis.Get, func(next, prev *prediction) {
		if next == nil || next.diagnosis == nil || (prev != nil && prev.query == next.query) {
			return
		}
		if prev == nil && v.focus != "" || ui.Untrack(v.form.dirty.Get) {
			return
		}
		if v.tab.Peek() == "rules" && v.search.Peek() == "" {
			v.reveal(resultIndex(next.diagnosis.Result))
		}
	})
	ui.DynamicOn(v.diagnosis, func(d *policy.Diagnosis) {
		if d == nil {
			ui.Text(func() string {
				if v.form.dirty.Get() {
					return "推演条件已变化，请重新推演。"
				}
				if v.form.applied.Get() != (policy.Query{}) {
					return "正在推演当前配置…"
				}
				return "从上到下匹配，先符合条件的规则优先。推演不会发起网络请求。"
			}).Style(caption)
			return
		}
		r := d.Result
		q := v.form.applied.Peek()
		ui.Row().Style(row, style.Background(kit.Tokens.AccentSoft), style.Padding(9, 12), style.Radius(9)).Children(func() {
			ui.Column().Style(flex, style.Gap(3)).Children(func() {
				summary := r.Reason
				if r.Candidate != nil {
					summary += fmt.Sprintf(" · 候选第 %d 条 → %s", r.Candidate.Index+1, r.Candidate.Target)
				}
				if len(r.Path) > 1 {
					summary += " → " + strings.Join(r.Path[1:], " → ")
				}
				ui.Text("当前推演  ·  "+q.Address()+" "+q.Network+"  ·  "+summary).Style(kit.TextSection, line, style.TextColor(kit.Tokens.AccentFg)).Key("rules-prediction").TooltipTruncated()
				detail := d.Reason
				if !r.Certain {
					detail = "证据不足，无法确定出口。请补充匹配条件或查看内核实际记录。"
				}
				if d.State == policy.Unspecified && len(d.Shadowed) > 0 {
					detail = fmt.Sprintf("第 %d 条也符合条件，因顺序靠后未被选择", d.Shadowed[0].Index+1)
				}
				ui.Text(detail).Style(caption, style.TextColor(kit.Tokens.TextSecondary)).TooltipTruncated()
			})
			if index := resultIndex(r); index >= 0 {
				label := "查看命中"
				if !r.Certain {
					label = "查看缺口"
				}
				button(label, "rules-reveal", kit.ButtonGhost, func() { v.reveal(index) })
			}
			if ex := d.Swap; ex != nil {
				button("预览对调", "rules-swap", kit.ButtonPrimary, func() {
					v.preview(fmt.Sprintf("对调第 %d、%d 条规则", ex.First+1, ex.Second+1), func() ([]byte, error) { return v.p.Swap(ex.First, ex.Second) })
				}, kit.WithDisabled(v.readOnly))
			}
		})
	})
}
