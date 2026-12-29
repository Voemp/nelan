package topology

import (
	"cmp"
	"strings"

	"github.com/egoist/mygo/ui"

	"nelan/internal/ui/kit"
)

// These are protocol concepts, never handshake events. Service coordinates
// belong to the proxy. The requested host and port belong to the application.
func (d *diagram) protocol(p Path) {
	add := func(col, row int, role, field, title, sub string, icon *ui.SVG, color tone) int {
		return d.add(p, role, d.grid(4, col, row), field, title, sub, icon, color)
	}
	kind := p.kind()
	client := add(0, 1, "engine", "engine", cmp.Or(p.Engine, "分流端"), join(cmp.Or(p.Executor, p.Device), p.Entry), kit.IconApps, principle)
	title, sub, remote, remoteSub := "传输协议", cmp.Or(kind, "未记录"), "代理服务", p.Node
	extra, extraSub := "协议字段", cmp.Or(kind, "未记录")
	icon := kit.IconServer
	switch kind {
	case "SOCKS5":
		title, sub, remote = "方法协商", "SOCKS5", "SOCKS5 服务"
		extra, extraSub = "请求类型", "按传输选择"
		switch strings.ToUpper(p.Network) {
		case "UDP":
			extraSub = "UDP 关联"
		case "TCP":
			extraSub = "CONNECT"
		}
	case "TROJAN":
		title, sub, remote = "TLS 通道", "加密传输", "Trojan 服务"
		extra, extraSub = "节点认证", "凭据不展示"
	case "DIRECT":
		title, sub, remote, remoteSub, icon = "分流决策", "DIRECT", "直接出站", "由分流端执行", kit.IconExternalLink
	case "REJECT":
		title, sub, remote, remoteSub, icon = "分流决策", "REJECT", "拒绝请求", "不向目标转发", kit.IconAlert
	case "":
		title, sub, remote, remoteSub = "协议未记录", "原理不可用", "所选出口", p.exit()
	default:
		remote = kind + " 服务"
	}
	wire := add(1, 1, "type", "type", title, sub, kit.IconShield, principle)
	service := add(2, 1, "node", "node", remote, remoteSub, icon, principle)
	target := add(3, 1, "target", "target", cmp.Or(p.Host, "目标未记录"), join(p.Network, p.Port), nil, principle)
	d.link(client, wire, principle)
	d.link(wire, service, principle)
	if kind != "REJECT" {
		d.link(service, target, principle)
	}
	if kind == "DIRECT" || kind == "REJECT" || kind == "" {
		condition := add(1, 0, "condition", "rule", "匹配条件", cmp.Or(p.Condition, "未记录"), kit.IconSearch, reference)
		entry := add(1, 2, "entry", "entry", "接管入口", cmp.Or(p.Entry, "未记录"), kit.IconDownload, reference)
		rule := add(2, 0, "rule", "rule", "策略来源", cmp.Or(p.Rule, "未记录"), kit.IconLogs, reference)
		d.link(condition, wire, reference)
		d.link(entry, wire, reference)
		d.link(rule, service, reference)
	} else {
		server := add(1, 0, "server", "server", "节点地址", cmp.Or(p.Server, "未记录"), kit.IconGlobe, reference)
		port := add(1, 2, "port", "port", "服务端口", cmp.Or(p.ServerPort, "未记录"), kit.IconServer, reference)
		method := add(2, 0, "method", "type", extra, extraSub, kit.IconKey, principle)
		d.link(server, wire, reference)
		d.link(port, wire, reference)
		d.link(method, service, principle)
	}
	request := add(2, 2, "request", "target", "请求目标", cmp.Or(join(p.Host, p.Port), "未记录"), kit.IconGlobe, reference)
	d.link(request, service, reference)
}

// An outbound rule match, a successful dial, and even an observed download
// do not establish that a specific application received the response.
func (d *diagram) returns(p Path) {
	if p.Predicted {
		p.FirstByte, p.Received, p.Forwarded, p.Delivered = "", "", "", ""
	}
	add := func(col, row int, role, title, observation string, icon *ui.SVG) int {
		color := confirmed
		if observation == "" {
			color, observation = unknown, "无记录"
		}
		return d.add(p, role, d.grid(4, col, row), "return", title, observation, icon, color)
	}
	remote := d.add(p, "remote", d.grid(4, 0, 1), "return", "远端区间", "真实路径不可见", kit.IconEyeOff, unknown)
	receipt := p.Received
	if receipt == "" && p.FirstByte != "" {
		receipt = join("首字节", p.FirstByte)
	}
	received := add(1, 1, "return", cmp.Or(join(p.Executor, p.Engine), "分流端接收"), receipt, kit.IconDownload)
	forward := add(2, 1, "forwarded", "转交记录", p.Forwarded, kit.IconServer)
	app := add(3, 1, "delivered", cmp.Or(p.App, "应用接收"), p.Delivered, cmp.Or(p.SourceIcon, kit.IconApps))
	d.link(remote, received, unknown)
	d.link(received, forward, confirmed)
	d.link(forward, app, confirmed)
	if p.FirstByte != "" && p.Received != "" {
		first := add(1, 0, "first-byte", "首字节", p.FirstByte, kit.IconCheckCircle)
		d.link(received, first, reference)
	}
}
