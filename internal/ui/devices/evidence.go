package devices

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/device"
	"nelan/internal/ui/kit"
)

// Keep the host's records and the terminal's receipts separate even if the
// same two machines happen to be sharing in both directions.
func visibleSessions(st device.Snapshot, peer device.Peer, hosting bool) []device.Evidence {
	if !st.Self.Online || !peer.Online || st.Self.ID == "" || peer.ID == "" {
		return nil
	}
	rows, a, b := st.Forwarded, peer.ID, st.Self.ID
	secure := st.Exit.SecureReady && st.Exit.Permissions.Secure
	if hosting {
		if !st.Sharing || !st.HostReady || !peer.Permissions.Exit {
			return nil
		}
		rows, a, b = st.Hosted, st.Self.ID, peer.ID
		secure = st.SecureReady && peer.Permissions.Secure
	} else if st.Mode != device.Remote || st.Blocked || st.Exit.ID != a || !st.Exit.Ready || !st.Exit.Permissions.Exit {
		return nil
	}
	var visible []device.Evidence
	for _, e := range rows {
		if e.HostID != a || e.TerminalID != b || e.SessionID == "" || e.Network != "tcp" ||
			e.Outcome == device.HostSecure && !secure {
			continue
		}
		if !hosting && !st.Exit.Details {
			e.Details = device.Details{}
		}
		visible = append(visible, e)
	}
	return visible
}

func (p *page) sessionEvidence(hosting bool) {
	rows := ui.NewMemoFunc(func() []device.Evidence {
		return visibleSessions(p.state.Get(), p.chosen.Get(), hosting)
	}, slices.Equal)
	ui.Show(func() bool { return len(rows.Get()) > 0 }, func() {
		selected := ui.NewSignal("latest")
		current := ui.NewMemo(func() device.Evidence {
			id, list := selected.Get(), rows.Get()
			for _, e := range list {
				if e.SessionID == id {
					return e
				}
			}
			if len(list) > 0 {
				return list[0]
			}
			return device.Evidence{}
		})
		ui.Box().Style(hairline)
		ui.Column().Key("devices-session").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8),
			s.When(hosting, s.PaddingY(14))).Children(func() {
			sessionHeader(rows.Get, selected, current.Get)
			ui.Row().Style(row, s.Wrap(true)).Children(func() {
				ui.Text(func() string { return current.Get().Target }).Style(kit.TextSection, s.MaxWidth(s.Fill), oneLine)
				ui.Text(func() string {
					e := current.Get()
					label := "TCP"
					if !e.AcceptedAt.IsZero() {
						label += "  ·  受理于 " + e.AcceptedAt.Local().Format("15:04:05")
					}
					if e.Closed {
						label += "  ·  已结束"
					}
					return label
				}).Style(kit.TextCaption)
			})
			ui.Text(func() string { return decision(current.Get(), hosting) }).Style(kit.TextBody, s.Width(s.Fill))
			sessionReturn(current.Get, hosting)
			sessionMetadata(current.Get)
			if !hosting {
				ui.Text("B 实收为终端从隧道读取的字节，应用是否收到仍需单独确认。").Style(kit.TextCaption, s.Width(s.Fill))
				ui.Show(func() bool {
					return !p.state.Get().Exit.Details && current.Get().Outcome != device.HostSecure
				}, func() { ui.Text("查看规则类型和端口需要 A 授予诊断权限。").Style(kit.TextCaption) })
			}
		})
	}, func() {
		if !hosting {
			ui.Show(func() bool {
				st := p.state.Get()
				return st.Mode == device.Remote && !st.Blocked && st.Exit.ID == p.chosen.Get().ID
			}, func() {
				ui.Text("尚未取得会话证据，无法确认 A 的规则命中和回程。").Style(kit.TextCaption, s.Width(s.Fill))
			})
		}
	})
}

func sessionHeader(rows func() []device.Evidence, selected *ui.Signal[string], current func() device.Evidence) {
	ui.Row().Style(row, s.Wrap(true), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text("会话证据").Style(kit.TextSection)
			ui.DynamicOn(func() device.Outcome { return current().Outcome }, func(outcome device.Outcome) {
				label, tone := outcomeLabel(outcome)
				kit.StatusBadge(label, tone)
			})
		})
		ui.Show(func() bool { return len(rows()) > 1 }, func() {
			kit.SelectDynamic(selected, func() []string {
				keys := []string{"latest"}
				for _, e := range rows() {
					keys = append(keys, e.SessionID)
				}
				return keys
			}, kit.WithSelectFormat(func(id string) (string, string) {
				list := rows()
				for _, e := range list {
					if id == e.SessionID {
						return e.Target, e.SessionID[:min(8, len(e.SessionID))]
					}
				}
				return "跟随最新会话", fmt.Sprintf("共 %d 条", len(list))
			}), kit.WithAriaLabel("选择转发会话"), kit.WithSelectSize(kit.SizeSM)).
				Style(s.Width(260), s.MaxWidth(s.Fill))
		})
	})
}

func sessionReturn(current func() device.Evidence, hosting bool) {
	ui.Row().Style(row, s.Wrap(true), s.Gap(12), s.Padding(9, 10), s.Radius(8),
		s.Background(kit.Tokens.SubCardBg)).Children(func() {
		ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
			kit.Icon(kit.IconDownload, 15, kit.Tokens.AccentFg)
			ui.Text("回程").Style(kit.TextBody, s.TextColor(kit.Tokens.AccentFg))
		})
		ui.Text(func() string {
			e := current()
			if e.AcceptedAt.IsZero() {
				return "A 待确认"
			}
			return fmt.Sprintf("A 收到 %d 字节", e.HostBytes)
		}).Style(kit.TextBody)
		if hosting {
			ui.Text("B 实收量仅在终端可见").Style(kit.TextCaption)
		} else {
			ui.Text(func() string {
				return fmt.Sprintf("B 实收 %d 字节", current().TerminalBytes)
			}).Style(kit.TextBody)
		}
	})
}

func sessionMetadata(current func() device.Evidence) {
	ui.Row().Style(row, s.Wrap(true), s.Gap(12)).Children(func() {
		ui.Text(func() string {
			e := current()
			return "终端 " + e.TerminalID + "  →  主机 " + e.HostID
		}).Style(kit.TextCaption, s.MaxWidth(s.Fill))
		ui.Text(func() string { return "会话 " + current().SessionID }).Style(kit.TextCaption, s.MaxWidth(s.Fill))
		ui.Show(func() bool { return current().Details.ExitRef != "" }, func() {
			ui.Text(func() string { return "出口代号 " + current().Details.ExitRef }).Style(kit.TextCaption, s.MaxWidth(s.Fill))
		})
	})
	ui.Show(func() bool { return current().Details.InboundPort != 0 }, func() {
		ui.Row().Style(row, s.Wrap(true), s.Gap(12)).Children(func() {
			ui.Text(func() string {
				d := current().Details
				return fmt.Sprintf("SOCKS5  ·  源端口 %d  →  入站端口 %d", d.SourcePort, d.InboundPort)
			}).Style(kit.TextCaption, s.MaxWidth(s.Fill))
			ui.Show(func() bool { return current().Details.TrackerID != "" }, func() {
				ui.Text(func() string { return "内核连接 " + current().Details.TrackerID }).Style(kit.TextCaption, s.MaxWidth(s.Fill))
			})
		})
	})
}

func outcomeLabel(outcome device.Outcome) (string, kit.StatusTone) {
	switch outcome {
	case device.HostDirect:
		return "由 A 直连", kit.ToneAccent
	case device.HostProxy:
		return "经 A 的代理出口", kit.ToneAccent
	case device.HostReject:
		return "A 拒绝连接", kit.ToneWarning
	case device.HostSecure:
		return "经 A 安全接入", kit.ToneAccent
	}
	return "出口未确认", kit.ToneNeutral
}

func decision(e device.Evidence, hosting bool) string {
	if e.Outcome == device.HostSecure {
		return "此会话使用主机已授权的安全接入资源。"
	}
	if e.AcceptedAt.IsZero() {
		return "正在读取 A 的会话记录。"
	}
	if !e.Matched {
		return "证据不足，未确认 A 的规则命中。"
	}
	hit := "规则已命中"
	if e.Details.Rule != "" {
		hit = "命中 " + e.Details.Rule
	}
	switch {
	case e.Outcome == device.Unknown:
		return hit + "，出口证据不足。"
	case e.Outcome == device.HostReject:
		return hit + "，A 已拒绝转发。"
	case hosting:
		return "本机" + hit + "。"
	case e.Verified() && e.TerminalBytes < e.HostBytes:
		return "由 A 分流  ·  " + hit + "，B 已收到部分回程数据。"
	case e.Verified():
		return "由 A 分流  ·  " + hit + "，已确认回程。"
	case e.HostBytes > 0:
		return hit + "，A 已收到回程数据，B 尚未确认收到。"
	default:
		return hit + "，尚未取得 A 的回程记录。"
	}
}
