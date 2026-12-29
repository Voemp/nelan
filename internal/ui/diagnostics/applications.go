package diagnostics

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/diagnosis"
	"nelan/internal/ui/kit"
)

func applications(o Options, findRecords func(string)) {
	app := ui.NewSignal(diagnosis.Application{})
	symptom := ui.NewSignal(diagnosis.Missing)
	ui.Row().Style(line, s.Padding(12, 20)).Children(func() {
		ui.Text("遇到的现象").Style(kit.TextSection)
		kit.Select(symptom, []string{
			diagnosis.Missing, diagnosis.UWP, diagnosis.Accelerator, diagnosis.Loopback,
			diagnosis.DNS, diagnosis.Timeout, diagnosis.Remote,
		}, kit.WithKey("diagnostics-symptom"), kit.WithSelectWidth(206), kit.WithAriaLabel("遇到的现象"), kit.WithSelectSize(kit.SizeSM))
	})
	ui.DynamicOn(app.Get, func(a diagnosis.Application) {
		if a.PID == 0 {
			applicationPicker(o, symptom, func(chosen diagnosis.Application) { app.Set(chosen) })
			return
		}
		scrollBody(func() {
			ui.Row().Style(line).Children(func() {
				ui.Text(appLabel(a)).Style(kit.TextTitle, s.Grow(1), s.MinWidth(0))
				button("查找同名记录", "diagnostics-candidates", kit.ButtonSoftAccent, func() { findRecords(a.Name) })
				button("更换应用", "diagnostics-change-app", kit.ButtonSecondary, func() { app.Set(diagnosis.Application{}) })
			})
			ui.Text("实例启动于 "+stamp(time.UnixMilli(a.Created))+"  ·  同名进程与子进程分别核对").Style(kit.TextMuted, s.Width(s.Fill))
			observation(o, a, symptom)
		})
	})
}

func appLabel(a diagnosis.Application) string {
	return a.Name + "  ·  PID " + strconv.Itoa(int(a.PID))
}

func applicationPicker(o Options, symptom *ui.Signal[string], selectApp func(diagnosis.Application)) {
	c := ui.Current()
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	list := o.Applications
	if list == nil {
		list = diagnosis.Applications
	}
	apps := ui.NewSignalFunc([]diagnosis.Application(nil), slices.Equal)
	loading := ui.NewSignal(false)
	info := ui.NewSignal("仅在点击后读取本机可识别的进程名、PID 和启动时间。选择应用不会开启连接观察。")
	load := func() {
		if loading.Peek() {
			return
		}
		apps.Set(nil)
		loading.Set(true)
		info.Set("正在读取本机应用…")
		go func() {
			rows, err := list(ctx)
			c.Post(func() {
				if ctx.Err() != nil {
					return
				}
				loading.Set(false)
				switch {
				case err != nil:
					info.Set("无法读取应用列表。可以继续使用已有记录和下方的人工检查。")
				case len(rows) == 0:
					info.Set("没有可核实身份的实例。启动原应用后可重新读取。")
				default:
					info.Set("同名应用按 PID 和启动时间区分。选择实例后可先人工核对。")
					apps.Set(slices.Clone(rows))
				}
			})
		}()
	}
	ui.Column().Style(bounded).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, 20, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Row().Style(line).Children(func() {
				ui.Text("正在运行的本机应用").Style(kit.TextTitle, s.Grow(1))
				button("读取应用列表", "diagnostics-load-apps", kit.ButtonSoftAccent, load, kit.WithLoading(loading))
			})
			ui.Text(info).Style(kit.TextMuted, s.Width(s.Fill))
		})
		ui.Show(func() bool { return len(apps.Get()) > 0 }, func() {
			appList(apps, selectApp)
		}, func() {
			scrollBody(func() {
				manual := ui.NewMemoFunc(func() diagnosis.Report {
					return diagnosis.AnalyzeApplication(diagnosis.Scope{}, symptom.Get(), diagnosis.Observation{})
				}, nil)
				findings(manual.Get)
				ui.DynamicOn(symptom.Get, func(string) { originalOperation(manual.Get) })
			})
		})
	})
}

func appList(apps *ui.Signal[[]diagnosis.Application], choose func(diagnosis.Application)) {
	query := ui.NewSignal("")
	rowID := func(a diagnosis.Application) string { return fmt.Sprintf("%d-%d", a.PID, a.Created) }
	filtered := ui.NewMemoFunc(func() []diagnosis.Application {
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		var out []diagnosis.Application
		for _, a := range apps.Get() {
			if strings.Contains(strings.ToLower(appLabel(a)), q) {
				out = append(out, a)
			}
		}
		return out
	}, slices.Equal)
	ui.Box().Style(s.Width(s.Fill), s.Padding(0, 20, 10), s.NoShrink(true)).Children(func() {
		searchBox(query, "搜索应用名或 PID", "diagnostics-app-search")
	})
	ui.Show(func() bool { return len(filtered.Get()) == 0 }, func() {
		kit.EmptyState(kit.IconSearch, "没有匹配的实例", "可按 PID 搜索，或重新读取应用列表。", nil)
	}, func() {
		selected := ui.NewSignal("")
		ui.List(filtered, rowID, func(a diagnosis.Application, row ui.ListRow) {
			pickerRow(func() string { return appLabel(a) }, func() string {
				return "启动于 " + stamp(time.UnixMilli(a.Created))
			}, "diagnostics-app-"+rowID(a), row, func() { choose(a) })
		}).RowHeight(54).RowStyle(s.Of(s.Padding(0), s.Radius(0))).Style(bounded).
			Select(selected).RowLabel(appLabel).OnActivate(choose).Label("运行中的应用实例")
	})
}
