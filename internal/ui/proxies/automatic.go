package proxies

import (
	"context"
	"maps"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"nelan/internal/subscription"
)

const (
	repeatRounds   = 3
	repeatInterval = 30 * time.Second
)

type autoRequest struct {
	group, version string
	history        bool
}

// Reports live only in the workspace. Never retain path/query strings,
// transport errors, subscription content or controller credentials here.
type autoReport struct {
	at                               time.Time
	before, selected, reason, target string
	policy                           subscription.Policy
	rows                             []candidate
	round, total                     int
	request                          *switchRequest
	confirmed                        bool
	previous                         *autoReport // only earlier rounds of this authorization
}

func (m *Model) saveReport(group string, report *autoReport) {
	next := maps.Clone(m.reports.Peek())
	next[group] = report
	m.reports.Set(next)
}

func (m *Model) recordRound(group string, report *autoReport) {
	next := maps.Clone(m.samples.Peek())
	for _, row := range report.rows {
		if row.Samples > 0 {
			next[row.Name] = sample{delay: row.Latency, at: report.at, target: report.target, reported: true,
				summary: row.summary(), insufficient: !row.Available}
		}
	}
	m.samples.Set(next)
	m.saveReport(group, report)
}

func validAutoTarget(address string) bool {
	return validTarget(address) && !strings.Contains(address, "?")
}

func targetOrigin(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	if u.Path != "" && u.Path != "/" {
		return u.Scheme + "://" + u.Host + "/…"
	}
	return u.Scheme + "://" + u.Host + u.Path
}

type autoStage int

const (
	configure autoStage = iota
	reviewScope
	measuring
	awaitingCore
	betweenRounds
	complete
)

type autoSession struct {
	*page
	window          *ui.Context
	dialog          *autoRequest
	stage           *ui.Signal[autoStage]
	progress        *ui.Signal[int]
	older           *ui.Signal[int]
	scope           *selectionScope
	target, current string
	round, total    int
	request         *switchRequest
	hasReport       bool
	cancel          func()
	message         string
}

func (a *autoSession) stop() {
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
}

func (a *autoSession) finish(message string) {
	a.stop()
	a.target, a.message = "", message
	a.stage.Set(complete)
}

func (a *autoSession) close() {
	a.stop()
	a.automatic.Set(nil)
}

const (
	scopeChanged  = "配置、组成员、当前线路或内核状态已变化，本次授权已停止。"
	windowClosed  = "窗口已离开前台，自动选择已停止。"
	windowExpired = "本轮测量超时，未使用不完整的结果。"
)

// The same checks run reactively (cancel immediately) and in handlers (no
// stale approval, result or timer can race the next frame).
func (a *autoSession) problem() string {
	if a.automatic.Get() != a.dialog {
		return windowClosed
	}
	stage := a.stage.Get()
	if stage == configure || stage == complete {
		return ""
	}
	if !a.window.WindowActive().Get() {
		return windowClosed
	}
	c, facts := a.data.Get(), a.facts.Get()
	if stage == awaitingCore {
		if a.pending.Get() == a.request && (a.scope.valid(c, facts, a.current) || a.scope.valid(c, facts, a.request.to)) {
			return ""
		}
		if a.latest.Get()[a.scope.group].request == a.request && a.scope.valid(c, facts, a.request.to) {
			return "confirmed"
		}
		return "未取得本次切换的内核确认，已停止自动选择。"
	}
	if !a.scope.valid(c, facts, a.current) || a.pending.Get() != nil || stage != betweenRounds && a.Busy() {
		return scopeChanged
	}
	return ""
}

func (a *autoSession) observe() {
	ui.OnCleanup(a.stop)
	ui.Watch(a.problem, func(problem, _ string) {
		switch {
		case a.automatic.Peek() != a.dialog:
			a.stop()
		case problem == "confirmed":
			a.current = a.request.to
			a.nextRound()
		case problem != "":
			a.finish(problem)
		}
	})
}

func (a *autoSession) start() {
	stage := a.stage.Peek()
	if stage != reviewScope && stage != betweenRounds || a.scope == nil || a.scope.eligible == 0 ||
		a.round >= a.total || !validAutoTarget(a.target) {
		return
	}
	if ui.Untrack(a.problem) != "" || ui.Untrack(a.switchBusy) {
		a.finish(scopeChanged)
		return
	}
	a.stop()
	a.round++
	a.progress.Set(0)
	a.stage.Set(measuring)
	ctx, cancel := context.WithTimeout(context.Background(), roundTimeout)
	timer := a.window.After(roundTimeout, func() { a.finish(windowExpired) })
	a.cancel = func() {
		timer()
		cancel()
	}
	window, plan, target, delay := a.window, a.scope, a.target, a.Delay
	go func() {
		rows := plan.measure(ctx, target, delay, func(n int) {
			if n%max(1, plan.eligible/100) == 0 || n == plan.eligible {
				window.Post(func() {
					if ctx.Err() == nil && n > a.progress.Peek() {
						a.progress.Set(n)
					}
				})
			}
		})
		if ctx.Err() != nil {
			return
		}
		window.Post(func() {
			if ctx.Err() != nil || a.stage.Peek() != measuring {
				return
			}
			a.stop()
			if problem := ui.Untrack(a.problem); problem != "" {
				a.finish(problem)
				return
			}
			a.decide(rows)
		})
	}()
}

func (a *autoSession) decide(rows []candidate) {
	group, now := a.scope.group, a.window.Now()
	previous := subscription.Selection{Name: a.current}
	if last := a.latest.Peek()[group]; last.to == a.current {
		previous.Since = last.at // never start or reset the hold-down on a click
	}
	choice := a.scope.choose(now, previous, rows)
	report := &autoReport{at: now, before: a.current, selected: choice.Name, reason: choice.Reason,
		target: targetOrigin(a.target), policy: a.scope.policy, rows: rows, round: a.round, total: a.total}
	if a.hasReport {
		report.previous = a.reports.Peek()[group]
	}
	if choice.Name != "" && choice.Name != a.current {
		if id, ok := a.data.Peek().find(group, choice.Name); ok {
			report.request = a.requestSwitch(id, "自动选择 · "+choice.Reason)
		}
		if report.request == nil {
			a.finish(scopeChanged)
			return
		}
	}
	a.recordRound(group, report)
	a.hasReport = true
	if report.request != nil {
		a.request = report.request
		a.stage.Set(awaitingCore)
		return
	}
	a.nextRound()
}

func (a *autoSession) nextRound() {
	if a.round == a.total {
		a.finish("")
		return
	}
	a.stage.Set(betweenRounds)
	a.cancel = a.window.After(repeatInterval, a.start)
}
