// Package diagnostics renders the connection and application diagnosis flows.
// The caller owns the selected traffic ID and any reviewed policy actions.
package diagnostics

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/diagnosis"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

type Options struct {
	// Reactive readers run on the UI thread and must be local and read-only.
	Records                    func() []traffic.Record
	Selected                   *ui.Signal[string]
	AppMode                    bool
	Status, Version, CheckFrom func() string
	Expected, Forecast         func(traffic.Record) string

	// Policy callbacks open an existing view or candidate. The page does
	// not apply any changes or write to the real configuration.
	OnConnection                   func(traffic.Record)
	OnRules, OnPreview, OnFavorite func(traffic.Record, string)

	// Check runs off the UI thread once per explicit confirmation. The
	// integration must honor ctx, enforce device and protected-resource
	// policy, and must not fall back to another location or target.
	Check      func(context.Context, traffic.Record) (diagnosis.CheckResult, error)
	OnVerified func(traffic.Record, diagnosis.Verification)

	// Optional platform adapters, also called off the UI thread. Nil uses
	// the local process picker and the scoped TCP sampler.
	Applications func(context.Context) ([]diagnosis.Application, error)
	Sample       diagnosis.SampleFunc
}

const (
	recordsTab = "连接记录"
	appsTab    = "应用连不上"
)

var (
	bounded = s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	line    = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.NoShrink(true))
	single  = s.Of(s.SingleLine(true), s.NoWrap(true), s.MinWidth(0), s.Overflow(s.Clip))
)

func read(fn func() string, fallback string) string {
	if fn == nil {
		return fallback
	}
	return cmp.Or(fn(), fallback)
}

func stamp(at time.Time) string {
	if at.IsZero() {
		return "时间未知"
	}
	return at.Local().Format("01-02 15:04:05")
}

// Page belongs inside a bounded flex container. Lists and scrolling details
// are sibling modes so a virtual list is never nested in a ScrollView.
func Page(o Options) {
	if o.Selected == nil {
		o.Selected = ui.NewSignal("")
	}
	if o.Records == nil {
		o.Records = func() []traffic.Record { return nil }
	}
	initial := recordsTab
	if o.AppMode {
		initial = appsTab
	}
	mode := ui.NewSignal(initial)
	candidateName := ui.NewSignal("")
	ui.Column().Style(bounded).Children(func() {
		ui.Row().Style(line, s.Padding(12, 20)).Children(func() {
			ui.Text("诊断").Style(kit.TextHeading, s.Grow(1))
			kit.Tabs(mode, func() []kit.TabItem {
				return []kit.TabItem{{ID: recordsTab, Label: recordsTab}, {ID: appsTab, Label: appsTab}}
			}, kit.WithKey("diagnostics-mode"), kit.WithTabSize(kit.SizeSM), kit.WithAriaLabel("诊断对象"))
		})
		ui.Divider()
		ui.Text(func() string {
			return "本机现状    " + read(o.Status, "接管状态未知") + "    ·    当前配置 " + read(o.Version, "版本未知")
		}).Style(kit.TextMuted, s.Background(kit.Tokens.SubCardBg), s.Width(s.Fill), s.NoShrink(true), s.Padding(9, 20))
		ui.DynamicOn(mode.Get, func(tab string) {
			if tab == appsTab {
				applications(o, func(name string) {
					candidateName.Set(name)
					mode.Set(recordsTab)
				})
			} else {
				connections(o, candidateName, func() {
					candidateName.Set("")
					mode.Set(appsTab)
				})
			}
		})
	})
}

func scrollBody(body func()) {
	ui.ScrollView().Style(bounded).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(12), s.Padding(16, 20, 24)).Children(body)
	})
}

func button(label, key string, variant kit.ButtonVariant, click func(), options ...kit.ButtonOption) ui.Element {
	options = append(options, kit.WithSize(kit.SizeSM), kit.WithKey(key), kit.WithVariant(variant), kit.WithOnClick(click))
	return kit.Button(label, options...)
}

func searchBox(query *ui.Signal[string], name, key string) {
	kit.TextField(query, kit.WithLeadingIcon(kit.IconSearch), kit.WithPlaceholder(name),
		kit.WithAriaLabel(name), kit.WithKey(key), kit.WithInputSize(kit.SizeSM), kit.WithFullWidth())
}

func pickerRow(title, subtitle func() string, key string, row ui.ListRow, choose func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.PaddingX(20), s.Gap(10), s.Height(54),
		s.When(row.Selected, s.Background(kit.Tokens.AccentSoft)), s.Hover(s.Background(kit.Tokens.SidebarHoverBg)),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(kit.TextSection, single, s.Width(s.Fill))
			ui.Text(subtitle).Style(kit.TextCaption, single, s.Width(s.Fill))
		})
		button("选择", key, kit.ButtonSoftAccent, choose, kit.WithAriaLabel(func() string { return "选择 " + title() }))
	})
}

func field(label string, value func() string) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Start)).Children(func() {
		ui.Text(label).Style(kit.TextMuted, s.Width(84), s.NoShrink(true))
		ui.Text(value).Style(kit.TextBody, s.Grow(1), s.MinWidth(0))
	})
}

func findings(report func() diagnosis.Report) {
	ui.Divider()
	ui.Text("证据与缺口").Style(kit.TextTitle)
	field("最后确认", func() string { return report().LastConfirmed })
	ui.Show(func() bool { return report().FirstFailure != "" }, func() {
		field("首个失败", func() string { return report().FirstFailure })
	})
	for _, item := range []struct {
		name string
		text func(diagnosis.Report) []string
	}{
		{"确定事实", func(r diagnosis.Report) []string { return r.Facts }},
		{"可能原因", func(r diagnosis.Report) []string { return r.Hypotheses }},
		{"尚不能确定", func(r diagnosis.Report) []string { return r.Unknowns }},
		{"下一步", func(r diagnosis.Report) []string { return r.Next }},
	} {
		ui.Show(func() bool { return len(item.text(report())) > 0 }, func() {
			field(item.name, func() string { return strings.Join(item.text(report()), "\n") })
		})
	}
}

// A user's report of the original operation is kept separate from what a
// synthetic check can prove. It is never turned into a controller event.
func originalOperation(report func() diagnosis.Report) {
	result := ui.NewSignal("")
	ui.Divider()
	ui.Text("单变量对照").Style(kit.TextTitle)
	ui.Text(func() string { return report().Experiment }).Style(kit.TextBody, s.Width(s.Fill))
	ui.Text("原应用验证").Style(kit.TextSection)
	ui.Text("请在原应用、原业务阶段确认结果。这里仅记录你的反馈，不会发起访问。").Style(kit.TextMuted, s.Width(s.Fill))
	ui.Row().Style(line).Children(func() {
		for _, label := range []string{"原操作成功", "仍然失败"} {
			button(label, "diagnostics-feedback-"+label, kit.ButtonSecondary, func() {
				result.Set(fmt.Sprintf("用户反馈 · %s · %s", label, stamp(ui.Current().Now())))
			})
		}
		ui.Show(func() bool { return result.Get() != "" }, func() {
			button("清除反馈", "diagnostics-reset-feedback", kit.ButtonGhost, func() { result.Set("") })
		})
	})
	ui.Text(func() string { return cmp.Or(result.Get(), "原操作尚未验证") }).Style(kit.TextMuted, s.Width(s.Fill))
}
