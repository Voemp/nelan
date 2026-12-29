package diagnostics

import (
	"cmp"
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"nelan/internal/diagnosis"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

const checkLimit = 15 * time.Second

// Bind the user's decision to the visible request, including the live
// configuration. A new traffic sample may update counters without invalidating
// a confirmation, but switching the destination or exit does invalidate it.
type checkPlan struct {
	id, target, network, from, version, expected, status string
}

func checkRestriction(r traffic.Record) string {
	if !strings.EqualFold(r.Network, "tcp") {
		return "仅支持对明确的 TCP 目标发起单次复测。"
	}
	switch strings.ToLower(strings.TrimSpace(r.Reason)) {
	case "安全接入会话失效", "access session expired":
		return "请先在原设备重新认证，保留受保护目标的访问限制。"
	case "loop", "loopback", "疑似回送", "代理回送":
		return "疑似回送，请先核对路径，暂停主动重试。"
	}
	const invalid = "未取得可复测的单个目标地址和端口。"
	port, err := strconv.ParseUint(r.Port, 10, 16)
	if err != nil || port == 0 || r.ID == "" {
		return invalid
	}
	host := cmp.Or(r.Host, r.IP)
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
			return invalid
		}
		return ""
	}
	if r.Host == "" || len(host) > 254 {
		return invalid
	}
	for _, part := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if part == "" || len(part) > 63 || strings.HasPrefix(part, "-") || strings.HasSuffix(part, "-") {
			return invalid
		}
		for _, c := range part {
			if c != '-' && !unicode.IsLetter(c) && !unicode.IsDigit(c) {
				return invalid
			}
		}
	}
	return ""
}

func checkPanel(o Options, current *ui.Memo[traffic.Record], expected *ui.Memo[string]) {
	if o.Check == nil {
		ui.Text("此处未接入主动复测。可在原应用核对同一操作。").Style(kit.TextMuted, s.Width(s.Fill))
		return
	}
	c := ui.Current()
	plan := ui.NewMemo(func() checkPlan {
		r := current.Get()
		from := "本机"
		if o.CheckFrom != nil {
			from = strings.TrimSpace(o.CheckFrom())
		}
		return checkPlan{
			id: r.ID, target: r.Target(), network: r.Network, from: from,
			version: read(o.Version, "版本未知"), expected: expected.Get(), status: read(o.Status, ""),
		}
	})
	restriction := ui.NewMemo(func() string {
		if plan.Get().from == "" {
			return "复测发起位置未知，无法确认访问范围。"
		}
		return checkRestriction(current.Get())
	})
	review := ui.NewSignal(checkPlan{})
	running := ui.NewSignal(false)
	message := ui.NewSignal("")
	verified := ui.NewSignal(diagnosis.Verification{})
	var active context.Context
	var cancel context.CancelFunc
	var cancelTimer func()
	stop := func() {
		if active != nil {
			active = nil
			cancelTimer()
			cancel()
		}
	}
	ui.OnCleanup(stop)
	start := func() {
		request := review.Peek()
		if active != nil || request.id == "" || request != plan.Peek() || restriction.Peek() != "" {
			return
		}
		review.Set(checkPlan{})
		message.Set("")
		running.Set(true)
		verified.Set(diagnosis.Verification{})
		r := current.Peek()
		r.Chain = slices.Clone(r.Chain)
		ctx, abort := context.WithTimeout(context.Background(), checkLimit)
		active, cancel = ctx, abort
		cancelTimer = c.After(checkLimit, func() {
			if active == ctx {
				stop()
				running.Set(false)
				message.Set("本次复测超时，未证实目标响应。")
			}
		})
		go func() {
			result, err := o.Check(ctx, r)
			c.Post(func() {
				if active != ctx {
					return
				}
				late := ctx.Err() != nil
				stop()
				running.Set(false)
				if late {
					message.Set("本次复测超时，未证实目标响应。")
					return
				}
				if request != plan.Peek() {
					message.Set("复测期间条件已变化，已丢弃本次结果。")
					return
				}
				if err != nil {
					// Do not display raw network or adapter errors with credentials.
					message.Set("复测未能完成，请核对入口和目标。")
				}
				v := diagnosis.Verify(r, request.expected, result)
				v.From, v.At = request.from, c.Now()
				verified.Set(v)
				if o.OnVerified != nil {
					o.OnVerified(r, v)
				}
			})
		}()
	}
	ui.Show(func() bool { return restriction.Get() != "" }, func() {
		ui.Text(restriction).Style(kit.TextMuted, s.Width(s.Fill))
	}, func() {
		ui.Row().Style(line).Children(func() {
			ui.Show(func() bool { return review.Get().id == "" && !running.Get() }, func() {
				button("复测目标", "diagnostics-check", kit.ButtonSoftAccent, func() {
					review.Set(plan.Peek())
					message.Set("")
				})
				ui.Text("需确认后才会发起一次访问").Style(kit.TextCaption)
			})
			ui.Show(running, func() {
				kit.StatusBadge("正在复测", kit.ToneAccent)
				button("取消复测", "diagnostics-abort", kit.ButtonSecondary, func() {
					stop()
					running.Set(false)
					message.Set("复测已取消。")
				})
			})
		})
		ui.Show(func() bool { return review.Get().id != "" }, func() {
			kit.Card(func() {
				ui.Text("确认单次复测").Style(kit.TextSection)
				ui.Text(func() string {
					p := review.Get()
					return fmt.Sprintf("从 %s 向 %s 发起一次 TCP 访问，最多 15 秒。当前配置 %s。不会重放原请求正文。", p.from, p.target, p.version)
				}).Style(kit.TextBody, s.Width(s.Fill))
				changed := func() bool { return review.Get() != plan.Get() }
				ui.Show(changed, func() {
					ui.Text("复测条件已变化，请取消后重新核对。").Style(kit.TextMuted, s.TextColor(kit.Tokens.Warning))
				})
				ui.Row().Style(line).Children(func() {
					button("取消", "diagnostics-dismiss", kit.ButtonSecondary, func() { review.Set(checkPlan{}) })
					button("确认复测一次", "diagnostics-confirm", kit.ButtonPrimary, start, kit.WithDisabled(changed))
				})
			}, s.Width(s.Fill), s.Gap(9))
		})
	})
	ui.Show(func() bool { return message.Get() != "" }, func() {
		ui.Text(message).Style(kit.TextMuted, s.Width(s.Fill))
	})
	ui.Show(func() bool { return !verified.Get().At.IsZero() }, func() {
		ui.Text(func() string {
			v := verified.Get()
			return "本次复测  ·  " + v.From + "  ·  " + stamp(v.At)
		}).Style(kit.TextSection)
		field("复测命中", func() string {
			v := verified.Get()
			if v.Source.ID == "" {
				return "没有关联到本次新连接，实际命中未知"
			}
			label := v.Route.Verdict
			if v.Route.Expected != "" {
				label = "当时预期 " + v.Route.Expected + "  ·  " + label
			}
			return path(v.Route) + "  ·  " + label + "\n" + provenance(v.Source)
		})
		field("复测响应", func() string { return verified.Get().Reachability })
	})
}
