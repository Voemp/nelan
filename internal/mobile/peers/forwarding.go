package peers

import (
	"fmt"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

func latency(e device.Exit) string {
	if e.Latency <= 0 {
		return "往返时间未知"
	}
	if e.Latency < time.Millisecond {
		return "组网往返 < 1 ms"
	}
	return fmt.Sprintf("组网往返 %d ms", e.Latency.Round(time.Millisecond).Milliseconds())
}

func (p *page) pauseReason() string {
	st, local := p.state.Get(), p.entry.Get()
	switch {
	case local.background:
		return "已切到后台，返回前台并重新核验后才能转发。"
	case !st.Enabled:
		return "组网已关闭，入口保留。请重新开启组网或切回本地。"
	case !st.Self.Online:
		return "本机尚未连接组网。"
	case local.owner != st.Self.ID:
		return "组网身份已更改，请切回本地后重新选择出口。"
	case p.localBusy.Get():
		return errLocal.Error()
	case st.Blocked:
		switch st.Reason {
		case device.ErrDenied.Error():
			return "出口授权已失效，请联系主机重新授权。"
		case device.ErrIdentity.Error():
			return "无法验证出口身份。"
		case device.ErrOffline.Error():
			return "主机已离线，重新上线并通过核验后会自动恢复。"
		default:
			return "出口暂不可用，服务和授权恢复后会自动继续。"
		}
	case !local.active || !usable(st.Exit):
		return "等待核验，请检查出口和本机 VPN 状态。"
	default:
		return ""
	}
}

func (p *page) forwarding() {
	reason := ui.NewMemo(p.pauseReason)
	paused := func() bool { return reason.Get() != "" }
	ui.Column().Key("peers-terminal").Style(section).Children(func() {
		ui.Row().Style(row).Children(func() {
			kit.Icon(kit.IconRoutes, 22, kit.Tokens.AccentFg)
			ui.Text(func() string { return name(p.state.Get().Exit.Node) }).Style(kit.TextTitle, flex, line)
			kit.StatusBadgeDynamic(func() string {
				if paused() {
					return "转发暂停"
				}
				return "前台就绪"
			}, func() kit.StatusTone {
				if paused() {
					return kit.ToneWarning
				}
				return kit.ToneSuccess
			})
		})
		ui.Show(func() bool { return p.entry.Get().address != "" }, p.address)
		ui.Show(paused, func() {
			ui.Text(reason).Style(body, s.TextColor(kit.Tokens.Warning))
			ui.Text("经此入口的互联网和安全接入请求均已阻断，不会自动直连。").Style(body)
		}, func() {
			ui.Text(func() string {
				e := p.state.Get().Exit
				access := "安全接入未授权"
				if e.Permissions.Secure {
					access = "安全接入暂不可用"
					if e.SecureReady {
						access = "安全接入可用"
					}
				}
				return latency(e) + "  ·  " + access
			}).Style(body)
			ui.Show(func() bool { return p.state.Get().Recovered }, func() {
				ui.Text("出口已恢复，原有连接可能需要重新建立。").Style(body, s.TextColor(kit.Tokens.Success))
			})
		})
		ui.Row().Style(row).Children(func() {
			action("check", "检查出口", kit.ButtonSoftAccent, p.check).Style(flex).Disabled(func() bool {
				return !p.state.Get().Enabled || p.disabled()
			})
			action("direct", "切回本地", kit.ButtonSecondary, p.direct).Style(flex).Disabled(p.disabled)
		})
		ui.Show(func() bool { return !paused() }, p.sessions)
	})
}

func (p *page) address() {
	address := func() string { return p.entry.Get().address }
	copied := ui.NewSignal("")
	ui.Row().Style(row, s.Radius(12), s.Background(kit.Tokens.AccentSoft), s.Padding(12)).Children(func() {
		ui.Column().Style(flex, s.Gap(4)).Children(func() {
			ui.Text("SOCKS5  ·  仅限本机 TCP").Style(kit.TextMuted, s.TextColor(kit.Tokens.AccentFg))
			ui.Text(address).Style(kit.TextTitle, line)
		})
		kit.IconButton(kit.IconCopy, "复制代理地址", kit.WithKey("peers-copy"), kit.WithSize(kit.SizeLG),
			kit.WithOnClick(func() {
				addr := p.entry.Peek().address
				p.window.WriteClipboardThen(addr, func(err error) {
					if p.ctx.Err() != nil || p.entry.Peek().address != addr {
						return
					}
					if err != nil {
						p.alert("复制失败", "请在应用中手动填写上方地址。")
						return
					}
					copied.Set(addr)
				})
			}))
	})
	ui.Text(func() string {
		if copied.Get() == address() {
			return "地址已复制，请在目标应用中设置 SOCKS5。"
		}
		return "请在目标应用中填写此地址，并保持 nelan 在前台。"
	}).Style(body)
}

// A host can also be a terminal. Keep the two directions and other phones'
// records out of this view, and remove details when the grant changes.
func receipts(st device.Snapshot) []device.Evidence {
	peer, ok := st.Peer(st.Exit.ID)
	if !ok || !peer.Online || !st.Enabled || st.Mode != device.Remote || st.Blocked || !st.Self.Online ||
		st.Self.ID == "" || st.Exit.ID == "" || st.Self.ID == st.Exit.ID || !usable(st.Exit) || !st.Exit.Sessions {
		return nil
	}
	var rows []device.Evidence
	for _, e := range st.Forwarded {
		if e.SessionID == "" || e.Target == "" || e.Network != "tcp" || e.TerminalID != st.Self.ID || e.HostID != st.Exit.ID ||
			e.Outcome == device.HostSecure && !(st.Exit.Permissions.Secure && st.Exit.SecureReady) {
			continue
		}
		if !st.Exit.Details {
			e.Details = device.Details{}
		}
		rows = append(rows, e)
	}
	return rows
}

func decision(e device.Evidence) string {
	switch {
	case e.Outcome == device.HostSecure:
		return "经主机安全接入"
	case e.AcceptedAt.IsZero():
		return "等待主机返回会话记录"
	case !e.Matched:
		return "尚未确认规则命中"
	case e.Outcome == device.HostReject:
		return "主机已拒绝转发"
	case e.Outcome == device.Unknown:
		return "已命中规则，出口未确认"
	case !e.Verified():
		return "已命中规则，回程未确认"
	case e.Outcome == device.HostDirect:
		return "由主机分流  ·  主机直连"
	default:
		return "由主机分流  ·  代理出口"
	}
}

func (p *page) sessions() {
	rows := ui.NewMemoFunc(func() []device.Evidence { return receipts(p.state.Get()) }, slices.Equal)
	expanded := ui.NewSignal(false)
	divider()
	ui.ButtonBase().Label("查看会话结果").Expanded(expanded).Key("peers-results").
		Style(row, s.Direction(s.Horizontal), s.MinHeight(44), s.Radius(8), s.Pressed(s.Background(kit.Tokens.ControlPressed))).
		OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
		kit.Icon(kit.IconActivity, 20, kit.Tokens.AccentFg)
		ui.Text("会话结果").Style(kit.TextSection, flex)
		ui.Text(func() string { return fmt.Sprintf("%d 条", len(rows.Get())) }).Style(kit.TextMuted)
		kit.Icon(kit.IconChevronDown, 16, kit.Tokens.TextMuted).Style(s.When(expanded, s.Rotate(180)))
	})
	ui.Show(expanded, func() {
		ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
			ui.Text(func() string {
				if !p.state.Get().Exit.Sessions {
					return "主机不支持会话核验，无法确认规则命中和回程。"
				}
				return "暂无会话。请从已配置此入口的应用发起请求，再查看结果。"
			}).Style(body)
		}, func() {
			ui.Text("手机实收指从组网连接读取的数据，应用是否收到需另行确认。").Style(kit.TextMuted, s.Width(s.Fill))
			ui.For(rows.Get, func(e device.Evidence) string { return e.SessionID }, receipt)
		})
	})
}

func receipt(e device.Evidence) {
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.PaddingY(6), s.Gap(6)).Children(func() {
		divider()
		ui.Text(e.Target).Style(kit.TextSection, s.Width(s.Fill))
		status := "TCP"
		if !e.AcceptedAt.IsZero() {
			status += "  ·  " + e.AcceptedAt.Local().Format("15:04:05")
		}
		if e.Closed {
			status += "  ·  已结束"
		}
		ui.Text(status+"  ·  "+e.SessionID[:min(8, len(e.SessionID))]).Style(kit.TextMuted, line)
		ui.Text(decision(e)).Style(body, s.TextColor(kit.Tokens.AccentFg))
		host := "主机待确认"
		if !e.AcceptedAt.IsZero() {
			host = fmt.Sprintf("主机收到 %d 字节", e.HostBytes)
		}
		ui.Text(fmt.Sprintf("%s  ·  手机实收 %d 字节", host, e.TerminalBytes)).Style(kit.TextMuted, s.Width(s.Fill))
		if d := e.Details; e.Matched && d.Rule != "" {
			rule := "命中 " + d.Rule
			if d.ExitRef != "" {
				rule += "  ·  出口代号 " + d.ExitRef
			}
			ui.Text(rule).Style(kit.TextMuted, s.Width(s.Fill))
		}
	})
}
