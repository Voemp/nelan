package diagnostics

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/diagnosis"
	"nelan/internal/ui/kit"
)

func observation(o Options, app diagnosis.Application, symptom *ui.Signal[string]) {
	c := ui.Current()
	target := ui.NewSignal("")
	duration := ui.NewSignal("30 秒")
	editing := ui.NewSignal(false)
	view := ui.NewSignal(diagnosis.Observation{})
	left := ui.NewSignal(0)
	scope := ui.NewMemo(func() diagnosis.Scope {
		peer, _ := netip.ParseAddrPort(strings.TrimSpace(target.Get()))
		limit := diagnosis.DefaultDuration
		switch duration.Get() {
		case "15 秒":
			limit = 15 * time.Second
		case "60 秒":
			limit = diagnosis.MaxDuration
		}
		return diagnosis.Scope{App: app, Target: peer, Duration: limit}
	})
	report := ui.NewMemoFunc(func() diagnosis.Report {
		return diagnosis.AnalyzeApplication(scope.Get(), symptom.Get(), view.Get())
	}, nil)

	var session *diagnosis.Session
	var cancelTick func()
	cleanup := func() {
		if cancelTick != nil {
			cancelTick()
			cancelTick = nil
		}
		if session != nil {
			session.Delete()
			session = nil
		}
	}
	ui.OnCleanup(cleanup)
	clearResult := func() {
		cleanup()
		view.Set(diagnosis.Observation{})
		editing.Set(false)
		target.Set("")
		duration.Set("30 秒")
		left.Set(0)
	}
	stop := func() {
		if session != nil {
			if cancelTick != nil {
				cancelTick()
			}
			session.Stop()
			view.Set(session.Snapshot())
		}
	}
	start := func() {
		if session != nil || !editing.Peek() {
			return
		}
		grant := scope.Peek()
		active, err := diagnosis.Start(context.Background(), grant, true, o.Sample)
		if err != nil {
			kit.ToastError(c, err.Error())
			return
		}
		session = active
		editing.Set(false)
		end := c.Now().Add(grant.Duration)
		var tick func()
		tick = func() {
			if active != session {
				return
			}
			value := active.Snapshot()
			remaining := end.Sub(c.Now())
			if value.Phase == diagnosis.Running && remaining <= 0 {
				active.Stop()
				value = active.Snapshot()
				value.Phase = diagnosis.Expired
			}
			view.Set(value)
			if value.Phase == diagnosis.Running {
				left.Set(int((remaining + time.Second - 1) / time.Second))
				cancelTick = c.After(min(time.Second, remaining), tick)
			}
		}
		tick()
	}

	ui.Show(func() bool { return view.Get().Phase != "" }, func() {
		observationResult(view, left, stop, clearResult)
		ui.Show(func() bool { return view.Get().Phase == diagnosis.Running }, func() {
			ui.Text(func() string {
				if symptom.Get() == diagnosis.Loopback {
					return "只观察已有连接，排除回送前不要重复访问。"
				}
				return "现在回到原应用，在同一业务阶段重试一次，再查看采样结果。"
			}).Style(kit.TextBody, s.TextColor(kit.Tokens.AccentFg), s.Width(s.Fill))
		})
	}, func() {
		ui.Show(editing, func() {
			kit.Card(func() {
				ui.Text("授权范围").Style(kit.TextSection)
				ui.Text("使用当前用户的进程与 TCP 连接表读取权限，不提权。只保留所选实例与一个对端匹配的采样时间、状态和次数。").Style(kit.TextBody, s.Width(s.Fill))
				ui.Text("不解析域名、不发起连接、不读取正文。结果仅在本页内存中，可提前停止或删除。更换应用、切换入口或离开时清空。").Style(kit.TextMuted, s.Width(s.Fill))
				ui.Row().Style(line).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(180)).Children(func() {
						kit.TextField(target, kit.WithKey("diagnostics-peer"), kit.WithAriaLabel("TCP 目标 IP 和端口"),
							kit.WithPlaceholder("目标 IP:端口 或 [IPv6]:端口"), kit.WithFullWidth(), kit.WithInputSize(kit.SizeSM))
					})
					kit.Select(duration, []string{"15 秒", "30 秒", "60 秒"}, kit.WithSelectWidth(96),
						kit.WithKey("diagnostics-duration"), kit.WithAriaLabel("观察时长"), kit.WithSelectSize(kit.SizeSM))
				})
				ui.Text(func() string {
					g := scope.Get()
					if err := g.Validate(); err != nil {
						return err.Error()
					}
					return fmt.Sprintf("%s  ·  TCP %s  ·  %s", appLabel(g.App), g.Target, duration.Get())
				}).Style(kit.TextBody, s.Width(s.Fill))
				ui.Text("经过本机代理时填写对应监听地址。UDP、短连接、系统拒绝或丢弃事件可能不可见。").Style(kit.TextCaption, s.Width(s.Fill))
				ui.Row().Style(line).Children(func() {
					button("暂不授权", "diagnostics-decline", kit.ButtonSecondary, clearResult)
					button("授权并开始", "diagnostics-grant", kit.ButtonPrimary, start,
						kit.WithDisabled(func() bool { return scope.Get().Validate() != nil }))
				})
			}, s.Width(s.Fill), s.Gap(9))
		}, func() {
			ui.Row().Style(line).Children(func() {
				button("短时增强观察", "diagnostics-observe", kit.ButtonSoftAccent, func() { editing.Set(true) })
				ui.Text("可选，默认 30 秒。未授权时仅使用已有证据。").Style(kit.TextCaption)
			})
		})
	})
	findings(report.Get)
	ui.DynamicOn(func() time.Time { return view.Get().Started }, func(time.Time) {
		ui.DynamicOn(symptom.Get, func(string) { originalOperation(report.Get) })
	})
}

func observationResult(view *ui.Signal[diagnosis.Observation], left *ui.Signal[int], stop, clearResult func()) {
	running := func() bool { return view.Get().Phase == diagnosis.Running }
	ui.Row().Style(line).Children(func() {
		kit.StatusBadgeDynamic(func() string {
			if running() {
				return fmt.Sprintf("观察中 · 剩余 %d 秒", left.Get())
			}
			return string(view.Get().Phase)
		}, func() kit.StatusTone {
			if running() {
				return kit.ToneAccent
			}
			if view.Get().Phase == diagnosis.Unavailable || view.Get().Phase == diagnosis.InstanceChanged {
				return kit.ToneWarning
			}
			return kit.ToneNeutral
		})
		ui.Show(running, func() {
			button("停止观察", "diagnostics-stop", kit.ButtonSecondary, stop)
		})
		button("删除观察结果", "diagnostics-delete", kit.ButtonDangerOutline, clearResult)
	})
	ui.Text(func() string {
		v := view.Get()
		end := v.StoppedAt
		if end.IsZero() {
			end = v.Until
		}
		return fmt.Sprintf("本机 TCP · %s · %s 至 %s\n采样 %d 次，匹配 %d 次。匹配次数不代表请求数。",
			v.Scope.Target, stamp(v.Started), end.Local().Format("15:04:05"), v.Samples, v.Hits)
	}).Style(kit.TextBody, s.Width(s.Fill))
	ui.Show(func() bool { return view.Get().Hits > 0 }, func() {
		field("最近匹配", func() string {
			v := view.Get()
			return stamp(v.LastHit) + "  ·  " + string(v.LastState)
		})
	})
}
