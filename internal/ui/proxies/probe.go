package proxies

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

var gauge = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M3 19a10 10 0 1 1 18 0M12 14l5-6"/><circle cx="12" cy="14" r="1.5"/></svg>`))

type sample struct {
	delay        time.Duration
	at           time.Time
	target       string
	reported     bool
	summary      string // non-empty for a multi-sample selection window
	insufficient bool
}

func (p *page) latency(name string) time.Duration {
	if v, ok := p.samples.Get()[name]; ok {
		if v.insufficient {
			return 0
		}
		return v.delay
	}
	return time.Duration(p.data.Get().live[name].Delay) * time.Millisecond
}

func (p *page) delayText(name string) string {
	if v, ok := p.samples.Get()[name]; ok {
		switch {
		case !v.reported:
			return "未返回"
		case v.delay <= 0:
			return "未成功"
		case v.insufficient:
			return "样本不足"
		case v.summary != "":
			return fmt.Sprintf("%d ms · 选路", v.delay.Round(time.Millisecond).Milliseconds())
		default:
			return fmt.Sprintf("%d ms · 手测", v.delay.Milliseconds())
		}
	}
	if d := p.latency(name); d > 0 {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return "无结果"
}

func (p *page) basis(name string) string {
	if v, ok := p.samples.Get()[name]; ok {
		if v.summary != "" {
			return fmt.Sprintf("本机选路实测 · %s · %s · %s", v.at.Local().Format("15:04:05"), v.target, v.summary)
		}
		return fmt.Sprintf("本机手动测试 · %s · %s · %s", v.at.Local().Format("15:04:05"), v.target, p.delayText(name))
	}
	if d := p.latency(name); d > 0 {
		return fmt.Sprintf("内核最近记录 %d ms · 测试目标和时间未知", d.Milliseconds())
	}
	return "暂无成功的延迟记录"
}

// The confirmation binds to the entire live scope, not the rows currently
// visible through search, folds or sorting.
type probePlan struct {
	name, version string
	group         bool
	currentOnly   bool
	members       []string
}

// The bundled Mihomo v1.19.36 outboundgroup.URLTest.URLTest ignores
// the requested group URL and uses the configured one. The proxy endpoint
// still honors the explicit target and probes just the selected route.
func (c *catalog) usesOwnTarget(name string) bool {
	g := c.groups[name]
	return g != nil && strings.EqualFold(g.Type, "url-test") ||
		strings.EqualFold(strings.ReplaceAll(c.live[name].Type, "-", ""), "URLTest")
}

func (c *catalog) version() string {
	if c.document == nil {
		return ""
	}
	return c.document.Version
}

func (plan *probePlan) valid(c *catalog) bool {
	live, ok := c.live[plan.name]
	if !ok || c.document == nil || plan.version != c.version() {
		return false
	}
	return !plan.group || !c.usesOwnTarget(plan.name) && len(plan.members) > 0 && slices.Equal(plan.members, live.All)
}

func (p *page) begin(name string, group bool) {
	c := p.data.Peek()
	plan := &probePlan{name: name, version: c.version(), group: group, currentOnly: c.usesOwnTarget(name), members: []string{name}}
	if group {
		plan.members = slices.Clone(c.live[name].All)
	}
	if plan.valid(c) && !ui.Untrack(p.Busy) && p.probe.Peek() == nil {
		p.probe.Set(plan)
	}
}

func validTarget(target string) bool {
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		strings.ContainsAny(target, "#\\") || strings.IndexFunc(target, unicode.IsSpace) >= 0 || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && n > 0
	}
	return true
}

func (plan *probePlan) scope() string {
	if plan.group {
		return fmt.Sprintf("本机 Mihomo 将通过本组的全部 %d 个运行时成员分别访问目标，预计 %d 次探测。搜索和折叠不会缩小范围。", len(plan.members), len(plan.members))
	}
	if plan.currentOnly {
		return "本机 Mihomo 将经此组当前选路访问目标，预计 1 次探测。url-test 整组测速会改用组内配置的地址，因此这里只测试当前线路。"
	}
	return "本机 Mihomo 将通过此线路访问目标，预计 1 次探测。若选择的是策略组，内核按当时的策略选路。"
}

func (p *page) probeDialog(plan *probePlan, panel ui.Element) {
	const (
		enter = iota
		review
		testing
		finished
		changed
	)
	c := ui.Current()
	draft := ui.NewSignal("")
	stage := ui.NewSignal(enter)
	message := ui.NewSignal("")
	target := func() string { return strings.TrimSpace(draft.Get()) }
	var cancel context.CancelFunc
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	ui.Watch(func() bool {
		return p.probe.Get() == plan && plan.valid(p.data.Get())
	}, func(valid, _ bool) {
		if !valid {
			stop()
			if p.probe.Peek() == plan && stage.Peek() != finished {
				stage.Set(changed)
			}
		}
	})
	confirm := func() {
		address := ui.Untrack(target)
		if stage.Peek() != review || !validTarget(address) || ui.Untrack(p.Busy) ||
			p.probe.Peek() != plan || !plan.valid(p.data.Peek()) {
			return
		}
		ctx, cancelRequest := context.WithCancel(context.Background())
		cancel = cancelRequest
		stage.Set(testing)
		delay := p.Delay
		go func() {
			result, err := delay(ctx, plan.name, address, plan.group)
			if ctx.Err() != nil {
				return
			}
			c.Post(func() {
				if ctx.Err() != nil || p.probe.Peek() != plan || !plan.valid(p.data.Peek()) {
					return
				}
				stop()
				if err != nil {
					// Transport errors can contain the unredacted request URL.
					message.Set("未能完成测试。请检查内核运行状态和目标地址。")
				} else {
					message.Set(p.record(plan, address, c.Now(), result))
				}
				stage.Set(finished)
			})
		}()
	}
	panel.Children(func() {
		ui.Text("延迟测试  /  "+plan.name).Style(kit.TextTitle, clip, s.Width(s.Fill)).Tooltip(plan.name)
		ui.Text(plan.scope()).Style(kit.TextBody, s.Width(s.Fill))
		ui.DynamicOn(stage.Get, func(step int) {
			switch step {
			case enter:
				bad := func() bool { return target() != "" && !validTarget(target()) }
				kit.TextField(draft, kit.WithFullWidth(), kit.WithAriaLabel("测试目标"), kit.WithPlaceholder("输入 HTTP 或 HTTPS 地址"),
					kit.WithInvalid(bad), kit.WithKey("proxies-test-target"))
				ui.Text(func() string {
					if bad() {
						return "请填写完整的 HTTP(S) 地址，不含账号、密码或片段。"
					}
					return "请使用不含敏感信息的地址。核对并确认后才会发出请求。"
				}).Style(kit.TextCaption, s.When(bad, s.TextColor(kit.Tokens.Danger)), s.Width(s.Fill))
			case review, testing:
				ui.Text(target).Style(kit.TextSection, s.BreakAll(true), s.Width(s.Fill), s.MaxLines(4)).Tooltip(target)
				ui.Text("目标可见出口地址，直连时可见本机网络出口。每次探测会发送 HEAD 请求，开启统一延迟时可能发送两次。").Style(kit.TextMuted, s.Width(s.Fill))
			case finished:
				ui.Text(message).Style(kit.TextBody, s.Width(s.Fill))
			case changed:
				ui.Text("配置、内核或成员范围已变化。请关闭并重新核对。").Style(kit.TextBody, s.TextColor(kit.Tokens.Warning), s.Width(s.Fill))
			}
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(8)).Children(func() {
				closeLabel := "取消"
				if step == changed || step == finished {
					closeLabel = "关闭"
				}
				kit.Button(closeLabel, kit.WithOnClick(func() { stop(); p.probe.Set(nil) }))
				switch step {
				case enter:
					kit.Button("核对范围", kit.WithVariant(kit.ButtonPrimary),
						kit.WithDisabled(func() bool { return !validTarget(target()) || p.Busy() }),
						kit.WithOnClick(func() { stage.Set(review) }))
				case review:
					kit.Button("更改目标", kit.WithOnClick(func() { stage.Set(enter) }))
					kit.Button("确认测速", kit.WithKey("proxies-test-confirm"), kit.WithVariant(kit.ButtonPrimary),
						kit.WithDisabled(p.Busy), kit.WithOnClick(confirm))
				case testing:
					ui.Text("正在测试…").Style(kit.TextMuted)
				}
			})
		})
	})
}

func (p *page) record(plan *probePlan, address string, at time.Time, results map[string]time.Duration) string {
	target, _, query := strings.Cut(address, "?")
	if query {
		target += "?…"
	}
	next := maps.Clone(p.samples.Peek())
	success, missing := 0, 0
	for _, name := range plan.members {
		d, ok := results[name]
		next[name] = sample{delay: d, at: at, target: target, reported: ok}
		if !ok {
			missing++
		} else if d > 0 {
			success++
		}
	}
	p.samples.Set(next)
	return fmt.Sprintf("本次测试共 %d 项，成功 %d 项，未成功 %d 项，未返回 %d 项。", len(plan.members), success, len(plan.members)-success-missing, missing)
}
