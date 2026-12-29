package inspector

import (
	"cmp"
	"fmt"
	"net"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/diagnosis"
	"nelan/internal/profile"
	"nelan/internal/traffic"
	"nelan/internal/ui/kit"
)

func (m *Model) selectedRecord() *ui.Memo[traffic.Record] {
	return ui.NewMemoFunc(func() traffic.Record { return m.record(m.selected.Get()) }, nil)
}

func (m *Model) connectionDetail() {
	current := m.selectedRecord()
	ui.Row().Style(row).Children(func() {
		button("返回列表", "connection-back", kit.ButtonGhost, func() { m.connections.detail.Set(false) })
		ui.Box().Style(flex)
		button("规则推演", "connection-rules", kit.ButtonSoftAccent, func() { m.explain(current.Peek(), "") }, kit.WithDisabled(func() bool {
			_, err := recordQuery(current.Get())
			return err != nil || m.opts.Navigate == nil
		}))
		button("诊断", "connection-diagnose", kit.ButtonPrimary, func() {
			m.manual.Set(false)
			m.navigate("diagnostics")
		}, kit.WithDisabled(func() bool { return current.Get().ID == "" || m.opts.Navigate == nil }))
	})
	ui.DynamicOn(func() string { return current.Get().ID }, func(id string) {
		if id == "" {
			empty(kit.IconHistory, "记录已不在列表中", "请返回列表重新选择。不会自动关联同名目标或时间相近的记录。")
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.Text(func() string { return cmp.Or(current.Get().Target(), "目标未记录") }).Style(heading, line)
			ui.Text(func() string {
				r := current.Get()
				return join(string(r.State), strings.ToUpper(r.Network), cmp.Or(r.Device, "设备未记录"), shortVersion(r.Version))
			}).Style(note, line)
		})
		tabs(m.connections.tab, "连接详情", "路径", "协议", "时序", "回程")
		ui.DynamicOn(m.connections.tab.Get, func(tab string) {
			scroll("detail-"+tab, func() {
				switch tab {
				case "协议":
					m.protocol(current)
				case "时序":
					timeline(current)
				case "回程":
					returns(current)
				default:
					m.route(current)
				}
				ui.Divider()
				field("记录标识", func() string { return current.Get().ID })
				field("当时版本", func() string { return shortVersion(current.Get().Version) })
			})
		})
	})
}

func pathStep(icon *ui.SVG, name string, value func() string) {
	ui.Row().Style(row, s.Align(s.Start)).Children(func() {
		kit.Icon(icon, 18, kit.Tokens.AccentFg)
		ui.Text(name).Style(kit.TextMuted, s.Width(58), s.NoShrink(true))
		ui.Text(func() string { return cmp.Or(value(), "未记录") }).Style(body, flex, s.BreakAll(true))
	})
}

func (m *Model) route(current *ui.Memo[traffic.Record]) {
	report := ui.NewMemoFunc(func() diagnosis.Report { return reportFor(current.Get(), "") }, nil)
	ui.Show(func() bool { return current.Get().State == traffic.Failed }, func() {
		ui.Text(func() string { return "失败事件  ·  " + report.Get().FirstFailure }).Style(body, s.TextColor(kit.Tokens.Danger))
	})
	ui.Text("当时路径  ·  内核记录").Style(kit.TextSection)
	pathStep(kit.IconApps, "应用", func() string { return current.Get().App })
	pathStep(kit.IconDevices, "执行设备", func() string { return current.Get().Device })
	pathStep(kit.IconRoutes, "接管入口", func() string { return current.Get().Entry })
	pathStep(kit.IconRules, "实际命中", func() string { return report.Get().Route.Rule })
	ui.Show(func() bool { return current.Get().DialPolicy != "" }, func() {
		pathStep(kit.IconActivity, "拨号尝试", func() string { return current.Get().DialPolicy })
	})
	pathStep(kit.IconServer, "出口链", func() string { return report.Get().Route.Path })
	pathStep(kit.IconGlobe, "请求目标", func() string { return current.Get().Target() })
	if m.opts.Locate != nil {
		// A traffic sample can refresh counters many times per second.
		// Only re-scan the rules when the evidence or document changes.
		ref := ui.NewMemo(func() ruleRef { return observed(current.Get()) })
		doc := ui.NewMemo(m.opts.Current)
		location := ui.NewMemo(func() int {
			return ref.Get().line(doc.Get())
		})
		ui.DynamicOn(location.Get, func(n int) {
			if n == 0 {
				ui.Text("当时版本或命中位置无法唯一对应，保留原记录。").Style(note)
				return
			}
			button(fmt.Sprintf("定位命中规则 · 第 %d 行", n), "connection-locate", kit.ButtonSoftAccent, func() {
				m.locate(ref.Peek().version, n)
			}, kit.WithFullWidth())
		})
	}
	notice(func() string { return report.Get().Reachability })
}

func (m *Model) protocol(current *ui.Memo[traffic.Record]) {
	field("传输协议", func() string { return strings.ToUpper(current.Get().Network) })
	field("来源地址", func() string {
		r := current.Get()
		if r.SourceIP != "" && r.SourcePort != "" {
			return net.JoinHostPort(r.SourceIP, r.SourcePort)
		}
		return r.SourceIP
	})
	field("请求目标", func() string { return current.Get().Target() })
	field("目标 IP", func() string { return current.Get().IP })
	field("目标端口", func() string { return current.Get().Port })
	field("所选出口", func() string { return current.Get().Node() })
	ui.Divider()
	ui.Text("协议说明  ·  非握手记录").Style(kit.TextSection)
	ui.DynamicOn(func() profile.Proxy { return nodeFor(m.opts.Current(), current.Get()) }, func(p profile.Proxy) {
		if p.Name == "" {
			ui.Text(func() string {
				switch current.Get().Node() {
				case "DIRECT":
					return "直连由执行设备向目标建连。未提供公网中间跳或握手事件。"
				case "REJECT", "REJECT-DROP":
					return "命中拒绝策略，不能由此推断系统丢包或目标状态。"
				default:
					return "缺少与当时版本对应的节点定义，无法确认代理协议。"
				}
			}).Style(note)
			return
		}
		field("节点协议", func() string { return strings.ToUpper(p.Type) })
		field("节点地址", func() string { return p.Server })
		if p.Port > 0 {
			field("代理端口", func() string { return strconv.Itoa(p.Port) })
		}
		switch strings.ToLower(p.Type) {
		case "trojan":
			ui.Text("通常先与代理建立加密通道，再由代理访问请求目标。").Style(note)
		case "socks5":
			ui.Text("客户端向代理协商转发目标，代理端口与目标端口分别使用。").Style(note)
		}
		if m.opts.Locate != nil && p.Line > 0 {
			button("定位节点定义", "connection-proxy", kit.ButtonSoftAccent, func() { m.locate(p.Version, p.Line) })
		}
	})
}

func timeline(current *ui.Memo[traffic.Record]) {
	ui.Text("内核与采样时间").Style(kit.TextSection)
	field("内核开始", func() string { return clock(current.Get().Started) })
	field("首次采样", func() string { return clock(current.Get().Seen) })
	field("采到下行", func() string { return clock(current.Get().FirstReturn) })
	field("最近采样", func() string { return clock(current.Get().Last) })
	field("结束或移出", func() string { return clock(current.Get().Ended) })
	ui.Show(func() bool { return current.Get().State == traffic.Failed }, func() {
		field("首个失败", func() string { return reportFor(current.Get(), "").FirstFailure })
	})
	ui.Text("采样时间仅表示内核记录可见的时刻，不能据此计算真实握手或首字节延迟。").Style(note)
}

func returns(current *ui.Memo[traffic.Record]) {
	notice(func() string { return reportFor(current.Get(), "").Reachability })
	field("内核上行", func() string { return amount(current.Get().Up) })
	field("内核下行", func() string { return amount(current.Get().Down) })
	field("采到下行", func() string { return clock(current.Get().FirstReturn) })
	field("原应用接收", func() string { return "未取得证据" })
	ui.Text("上行计数无法证明对端已收到。实际回程路由、中间跳和远端处理过程不可见。").Style(note)
}
