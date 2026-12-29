package fields

const (
	docs    = "https://wiki.metacubex.one/config/"
	boolean = "true 或 false"
	port    = "端口号 1–65535"
)

type topic struct {
	scope, page, verify string
}

func (t topic) field(title, summary, values, impact, example string) Field {
	return Field{
		Title: title, Summary: summary, Values: values, Impact: impact, Example: example,
		Scope: t.scope, Source: docs + t.page + "/", Verify: t.verify,
	}
}

func (t topic) private(title, summary, values, impact string) Field {
	f := t.field(title, summary, values, impact, "")
	f.Sensitive = true
	return f
}

var (
	general = topic{"内核全局设置", "general", "核对运行中的内核配置，再用原应用新建连接并检查记录。"}
	inbound = topic{"本机代理入口", "inbound/port", "核对本机监听地址、端口占用和应用选择的代理入口。"}
	tun     = topic{"虚拟网卡接管的流量", "inbound/tun", "核对网卡、路由和实际出站接口，分别复测原应用的 TCP、UDP 和 DNS。"}
	dns     = topic{"交给内核的域名查询", "dns", "检查原应用的查询是否到达内核、采用哪个解析器及返回的地址类型。"}
	node    = topic{"单个出站节点", "proxies", "核对节点定义和引用，确认新连接实际使用的节点及建连结果。"}
	tls     = topic{"节点的 TLS 连接", "proxies/tls", "核对协议支持、服务器名称和证书，检查该节点的新握手结果。"}
	group   = topic{"策略组及其引用", "proxy-groups", "核对组内顺序、运行时选中项和新连接实际经过的代理链。"}
	rules   = topic{"规则模式下的新连接", "rules", "比较原目标和相邻条件的第一条适用规则，再核对新连接的实际出口。"}
	nodes   = topic{"外部节点集合", "proxy-providers", "检查来源、上次更新结果、可用节点及引用该集合的组。"}
	sets    = topic{"外部规则集合", "rule-providers", "核对规则集格式、加载结果和引用它的 RULE-SET 规则顺序。"}
	sniff   = topic{"已接管连接中的域名识别", "sniff", "比较识别出的域名、原目标与最终命中的规则。"}
	listen  = topic{"自定义入站监听器", "inbound/listeners", "核对监听器类型、本机监听地址和应用实际到达的入口。"}
)

// Keep text independent of any particular configuration. Sensitive entries
// omit examples entirely. Sequence entries can have their own semantics.
var catalog = map[string]Field{
	"mixed-port":             inbound.field("混合代理端口", "同一个本机端口可接收 HTTP 和 SOCKS5 代理请求。", port+"，0 表示停用", "改动后需同步检查系统代理和手动配置的应用。", "mixed-port: 7890"),
	"port":                   inbound.field("HTTP 代理端口", "应用通过此端口向本机发送 HTTP 代理请求。", port+"，0 表示停用", "与节点远端端口和目标服务端口用途不同。", "port: 7890"),
	"socks-port":             inbound.field("SOCKS 代理端口", "应用通过此本机入口使用 SOCKS 代理。", port+"，0 表示停用", "检查应用使用的 SOCKS 版本及域名解析方式。", "socks-port: 7891"),
	"mode":                   general.field("分流模式", "rule 按规则选择出口，global 使用全局策略，direct 直连。", "rule、global、direct", "切换模式会影响后续请求，已有连接可能继续使用原路径。", "mode: rule"),
	"log-level":              general.field("日志级别", "控制内核输出的日志详尽程度。", "silent、error、warning、info、debug", "排查问题时可临时提高详细度。分享记录前检查隐私信息。", "log-level: info"),
	"allow-lan":              general.field("局域网访问", "决定其他设备能否通过本机的代理端口接入。", boolean, "开放前检查绑定地址、来源范围和身份验证。", "allow-lan: false"),
	"bind-address":           general.field("代理绑定地址", "指定允许局域网接入时代理入口监听的地址。", "本机地址或 *", "与 allow-lan 和访问控制共同决定可访问范围。", "bind-address: 127.0.0.1"),
	"ipv6":                   general.field("IPv6 支持", "控制内核是否使用 IPv6 地址。", boolean, "系统网络、DNS 返回和所选节点也需要支持 IPv6。", "ipv6: true"),
	"tcp-concurrent":         general.field("并发建立 TCP 连接", "对同一域名解析出的多个地址并发尝试建连。", boolean, "可能缩短等待时间，也会增加连接尝试次数。", "tcp-concurrent: false"),
	"find-process-mode":      general.field("进程识别模式", "决定内核何时尝试识别连接所属进程。", "always、strict、off", "进程规则依赖系统支持和可用权限，识别失败时归属未知。", "find-process-mode: strict"),
	"interface-name":         general.field("出站接口", "指定出站连接使用的本机网络接口。", "系统接口名", "多网卡或 VPN 共存时核对接口是否存在及可达。", ""),
	"external-controller":    general.field("控制接口", "设置管理 API 所监听的地址和端口。", "地址与端口", "检查访问范围与认证设置，避免开放无保护的控制接口。", "external-controller: 127.0.0.1:9090"),
	"secret":                 general.private("控制接口认证", "管理客户端访问控制接口时使用的认证信息。", "认证字符串", "仅在可信环境中核对客户端与内核的认证设置。"),
	"authentication":         general.private("入口身份验证", "限制可使用 HTTP、SOCKS 和混合入口的用户。", "账户凭据列表", "更改后需同步检查获准接入的客户端。"),
	"authentication[]":       general.private("入口账户", "此项是一个代理入口账户的认证材料。", "账户凭据", "请勿把认证内容放入诊断记录或外部请求。"),
	"profile":                general.field("运行状态保存", "配置内核需要保留的运行时选择与缓存。", "映射", "运行中的选择和文件中的列表顺序分开维护。", "profile: {store-selected: true}"),
	"profile.store-selected": general.field("保存策略选择", "决定是否记录策略组的选择供后续启动使用。", boolean, "更换或重命名组成员后检查原选择是否仍有效。", "store-selected: true"),
	"sniffer":                sniff.field("域名嗅探", "从可识别的协议元数据中获取目标域名。", "映射", "识别能力受协议与加密方式限制，无法保证还原所有目标。", "sniffer: {enable: false}"),
	"sniffer.enable":         sniff.field("启用域名嗅探", "控制是否使用协议元数据补充域名信息。", boolean, "需结合具体协议范围及目标覆写选项判断分流影响。", "enable: false"),

	"tun":                       tun.field("虚拟网卡", "通过虚拟网络接口接收路由到它的流量。", "映射", "实际接管范围取决于平台、系统授权和路由。", "tun: {enable: false}"),
	"tun.enable":                tun.field("启用 TUN", "请求内核启用虚拟网卡，接收路由到它的流量。", boolean, "可能需要系统授权。nelan 的系统代理与 TUN 互斥。", "enable: false"),
	"tun.stack":                 tun.field("TUN 协议栈", "选择处理虚拟网卡流量的协议栈。", "如 system、gvisor、mixed、mips，支持情况依版本而定", "系统网络、应用兼容性或性能异常时，可分别对照 TCP 和 UDP。", "stack: mixed"),
	"tun.auto-route":            tun.field("自动配置路由", "决定启用 TUN 时是否由内核配置路由。", boolean, "与其他 VPN 或加速器共存时，检查目标实际使用的路径。", "auto-route: true"),
	"tun.auto-detect-interface": tun.field("自动选择接口", "为出站连接检测本机网络接口。", boolean, "有多张网卡或显式指定出口时，检查最终选中的接口。", "auto-detect-interface: true"),
	"tun.dns-hijack":            tun.field("DNS 接管目标", "指定哪些经过 TUN 的 DNS 请求转交给内核解析。", "协议、地址与端口组成的列表", "应用自己的加密 DNS 或未经过网卡的查询可能不在其中。", "dns-hijack: [any:53]"),
	"tun.strict-route":          tun.field("严格路由", "要求在平台支持的范围内更严格地执行自动路由。", boolean, "与 auto-route 及系统网络策略有关，检查局域网和其他 VPN。", "strict-route: false"),
	"tun.mtu":                   tun.field("虚拟网卡 MTU", "网卡一次传输的数据包大小上限，单位为字节。", "正整数，受平台限制", "大包传输异常时比较实际链路可承载的大小。", "mtu: 1400"),

	"dns":                         dns.field("域名解析", "设置内核将域名解析为地址的方式。", "映射", "应用可能使用自己的解析器，需确认请求实际经过的入口。", "dns: {enable: false}"),
	"dns.enable":                  dns.field("内核 DNS", "决定是否启用内核的 DNS 解析功能。", boolean, "启用时核对上游解析器、监听设置及查询接管路径。", "enable: true"),
	"dns.ipv6":                    dns.field("DNS IPv6 应答", "决定内核 DNS 是否向客户端提供 IPv6 地址。", boolean, "还需检查全局 ipv6 及出口的 IPv6 能力。", "ipv6: false"),
	"dns.enhanced-mode":           dns.field("DNS 增强模式", "fake-ip 用虚拟地址保留域名关联，redir-host 使用解析出的真实地址。", "如 fake-ip、redir-host", "切换时检查缓存、依赖真实地址的应用和 fake-ip 例外。", "enhanced-mode: fake-ip"),
	"dns.nameserver":              dns.field("上游解析器", "设置通常用于域名查询的解析服务器。", "解析服务器列表", "检查优先匹配的解析策略、备用解析器和服务器自身的解析路径。", "nameserver: [https://dns.example/dns-query]"),
	"dns.nameserver[]":            dns.private("解析服务器", "此项指定一个上游 DNS 服务器。", "地址或受支持的解析服务 URL", "解析服务地址可能带有专用标识。核对协议和可达性。"),
	"dns.listen":                  dns.field("DNS 监听地址", "指定内核 DNS 接收查询的本地地址及端口。", "地址与端口", "检查端口是否已占用，以及哪些设备能够访问。", "listen: 127.0.0.1:1053"),
	"dns.fake-ip-range":           dns.field("虚拟地址池", "为 fake-ip 模式提供临时地址范围。", "IPv4 CIDR", "检查是否与局域网、其他 VPN 或虚拟接口网段重叠。", "fake-ip-range: 198.18.0.1/16"),
	"dns.fake-ip-filter":          dns.field("虚拟地址筛选", "按配置的筛选模式决定哪些目标使用虚拟地址。", "域名模式或规则列表", "核对 fake-ip-filter-mode，检查依赖真实地址的应用。", ""),
	"dns.default-nameserver":      dns.field("引导解析器", "用于解析上游 DNS 服务器自身的域名。", "以 IP 地址指定的解析器列表", "检查解析服务器的寻址是否依赖了自身。", ""),
	"dns.proxy-server-nameserver": dns.field("节点域名解析器", "指定解析代理节点服务器域名时使用的上游。", "解析器列表", "检查节点建连前能否完成解析，避免依赖尚未建立的代理。", ""),
	"dns.nameserver-policy":       dns.field("按域名选择解析器", "为匹配特定条件的域名指定解析服务器。", "条件到解析器的映射", "优先于普通 nameserver，检查目标域名匹配的条件。", ""),

	"proxies":                node.field("代理节点", "按文件顺序列出可用于出站的节点定义。", "节点映射列表", "改名或移除节点前检查组成员、规则和中转引用。", ""),
	"proxies[]":              node.field("节点定义", "此项描述一个出站节点及其协议参数。", "节点映射", "所需字段由协议和传输方式决定。", ""),
	"proxies[].name":         node.field("节点名称", "策略组和规则可使用此名称引用节点。", "唯一名称", "重命名时需检查所有引用和已记住的选择。", "name: 示例节点"),
	"proxies[].type":         node.field("代理协议", "决定客户端如何连接和使用该节点。", "如 trojan、socks5、ss、vmess", "认证、传输和 TLS 参数随协议变化。", "type: socks5"),
	"proxies[].server":       node.field("代理服务器地址", "出站连接先联系的代理服务器地址，与最终访问目标不同。", "主机名或 IP 地址", "使用域名时先检查节点自身的解析路径和端口。", "server: node.example"),
	"proxies[].port":         node.field("代理服务器端口", "代理服务器接受连接的远端端口，与应用访问的目标端口不同。", port, "需和服务器的协议及监听端口一致。", "port: 443"),
	"proxies[].udp":          node.field("节点 UDP 支持", "决定是否允许该节点转发 UDP 流量。", boolean, "接管方式、协议和服务端均需支持，TCP 成功不能证明 UDP 可用。", "udp: true"),
	"proxies[].dialer-proxy": node.field("节点中转", "指定连接此节点时先使用的代理。", "已有代理或策略名称", "检查中转目标的依赖关系，避免出现循环引用。", ""),
	"proxies[].username": topic{"节点认证", "proxies/socks", "在本机核对账户和认证结果。"}.
		private("认证用户名", "代理服务器识别账户时使用的名称。", "由协议规定的用户名", "与对应服务器的认证设置配套使用。"),
	"proxies[].password": topic{"节点认证", "proxies/trojan", "仅在本机核对协议要求及认证是否成功。"}.
		private("认证口令", "代理协议使用的认证材料。", "由协议规定的口令", "更换时同步核对服务端，避免在解释或日志中显示口令。"),
	"proxies[].uuid": topic{"节点认证", "proxies/vmess", "仅在本机核对协议要求及认证是否成功。"}.
		private("用户标识", "某些代理协议使用的身份凭据。", "由协议规定的标识", "切换协议时需重新核对所需的认证字段。"),
	"proxies[].tls":              tls.field("节点 TLS", "按协议要求启用到代理服务器的加密传输。", boolean, "仅适用于支持此开关的协议，部分协议始终使用 TLS。", "tls: true"),
	"proxies[].sni":              tls.field("TLS 服务器名称", "握手时告知代理服务器希望访问的服务名称。", "服务器名称", "检查协议采用 sni 还是 servername，并核对证书。", "sni: node.example"),
	"proxies[].servername":       tls.field("TLS 服务器名称", "部分代理协议通过此项指定握手中的服务器名称。", "服务器名称", "核对协议支持和证书中的名称。", "servername: node.example"),
	"proxies[].skip-cert-verify": tls.field("跳过证书校验", "开启会跳过对服务端证书的常规校验。", boolean, "跳过校验会降低身份验证保障。证书报错时先核对名称和信任链。", "skip-cert-verify: false"),
	"proxies[].private-key":      tls.private("节点私钥", "用于协议身份验证的私密材料。", "由协议规定的密钥或文件路径", "仅在受信任的本地环境中核对。"),

	"proxy-groups":             group.field("策略组", "把可选出口组织为供路由规则引用的策略。", "策略组列表", "保留各组及成员的顺序，检查同名对象和循环引用。", ""),
	"proxy-groups[]":           group.field("策略组定义", "此项声明一个策略组及其成员来源。", "策略组映射", "配置中的顺序和运行中的选择分别记录。", ""),
	"proxy-groups[].name":      group.field("策略组名称", "规则及其他策略组通过名称引用本组。", "唯一名称", "更名时需核对规则和其他组中的引用。", "name: 开发"),
	"proxy-groups[].type":      group.field("选择方式", "决定组内成员由用户选择还是由内核按策略选择。", "如 select、url-test、fallback、load-balance", "自动选择需检查探测目标、间隔和可用成员。", "type: select"),
	"proxy-groups[].proxies":   group.field("组内成员", "列出本组可使用的节点、其他组或内置策略。", "有序的名称列表", "更改顺序可能影响初始选择和故障切换。", "proxies: [DIRECT]"),
	"proxy-groups[].proxies[]": group.field("组内引用", "此处引用已有出口，节点的连接参数由它的定义提供。", "节点、策略组或内置策略名称", "删除引用前检查本组还有哪些可用成员以及当前选择。", "- DIRECT"),
	"proxy-groups[].use":       group.field("引入节点集合", "将指定提供方的节点引入本组。", "proxy-providers 中的名称列表", "集合变化或筛选条件变化可能改变可选成员。", ""),
	"proxy-groups[].use[]":     group.field("节点集合引用", "此项引用一个提供节点的集合。", "节点集合名称", "核对集合是否存在及是否成功加载。", ""),
	"proxy-groups[].url":       group.private("探测目标", "健康检查使用此地址判断节点可用性。", "HTTP 或 HTTPS URL", "探测会产生请求，结果仅适用于所测目标。"),
	"proxy-groups[].interval":  group.field("探测间隔", "控制组内健康检查的时间间隔。", "秒数", "结合组类型和按需探测设置判断实际频率。", "interval: 300"),

	"rules":                      rules.field("分流规则", "按文件顺序匹配，靠前且适用的规则优先决定出口。", "有序规则列表", "精确规则不会因条件更具体而自动提前。", "rules: [\"MATCH,DIRECT\"]"),
	"rules[]":                    rules.field("分流规则条目", "当条件和协议适用时，此项把连接交给指定策略。", "规则类型、匹配条件及策略，部分类型可省略条件", "检查更早的规则是否已命中，以及策略是否存在。", "- DOMAIN,docs.example.org,DIRECT"),
	"proxy-providers":            nodes.field("节点提供方", "声明为策略组提供节点的外部或内嵌集合。", "名称到集合的映射", "更新集合可能改变策略组成员。", ""),
	"proxy-providers.*":          nodes.field("节点集合", "此项定义一个可被策略组引用的节点来源。", "提供方映射", "改名后需核对组内 use 引用。", ""),
	"proxy-providers.*.type":     nodes.field("节点来源类型", "指定从网络、本地文件或内嵌列表加载节点。", "http、file、inline", "分别核对 url、path 或 payload。", "type: file"),
	"proxy-providers.*.url":      nodes.private("节点订阅地址", "内核按来源设置从此处获取节点。", "HTTP 或 HTTPS URL", "订阅地址可能含认证材料，导出或分享前核对范围。"),
	"proxy-providers.*.header":   nodes.private("订阅请求头", "请求订阅时附带的 HTTP 请求头。", "名称到请求头值的映射", "可能包含认证材料，请勿分享原值。"),
	"proxy-providers.*.interval": nodes.field("节点更新间隔", "设置集合更新的时间间隔。", "秒数", "更频繁的更新可能带来额外网络请求。", "interval: 86400"),
	"proxy-providers.*.path":     nodes.private("节点集合路径", "指定本地节点文件或缓存位置。", "文件路径", "迁移时核对路径、文件权限和引用范围。"),
	"rule-providers":             sets.field("规则提供方", "声明供 RULE-SET 匹配的规则集合。", "名称到集合的映射", "集合更新可能改变命中范围，引用顺序由 rules 决定。", ""),
	"rule-providers.*":           sets.field("规则集合", "此项描述规则集来源和解析方式。", "提供方映射", "改名时核对引用它的规则。", ""),
	"rule-providers.*.type":      sets.field("规则来源类型", "指定从网络、本地文件或内嵌列表加载规则。", "http、file、inline", "分别核对 url、path 或 payload。", "type: file"),
	"rule-providers.*.behavior":  sets.field("规则集合行为", "决定按域名、地址段还是完整规则解释集合内容。", "domain、ipcidr、classical", "需与文件内容和 format 一致。", "behavior: domain"),
	"rule-providers.*.format":    sets.field("规则集合格式", "决定使用哪种格式读取规则集。", "yaml、text、mrs", "核对格式与 behavior 及内核版本是否兼容。", "format: yaml"),
	"rule-providers.*.url":       sets.private("规则集合地址", "指定下载规则集的位置。", "HTTP 或 HTTPS URL", "地址可能带有认证信息，核对更新来源和请求范围。"),
	"rule-providers.*.path":      sets.private("规则集合路径", "指定本地规则文件或缓存位置。", "文件路径", "迁移时核对文件和访问权限。"),
	"rule-providers.*.interval":  sets.field("规则更新间隔", "控制规则集合的更新周期。", "秒数", "更新后检查是否改变了目标的命中结果。", "interval: 86400"),
	"listeners":                  listen.field("入站监听器", "按协议和地址定义独立的接入入口。", "监听器列表", "检查监听地址是否与其他服务冲突。", ""),
	"listeners[]":                listen.field("监听器定义", "此项声明一个接收连接的入口。", "监听器映射", "配置方式由入口协议决定。", ""),
	"listeners[].type":           listen.field("入口协议", "决定监听器接收哪一类请求。", "如 http、socks、mixed", "核对应用使用的代理协议。", "type: mixed"),
	"listeners[].port":           listen.field("监听器端口", "此入口接收连接时使用的本地端口。", "协议支持的端口或端口范围", "检查端口占用和访问权限。", "port: 7890"),
	"listeners[].listen":         listen.field("监听器地址", "限定入口绑定的本地地址。", "本机地址", "核对允许访问的设备和网络范围。", "listen: 127.0.0.1"),
}

var ruleKinds = map[string]struct{ title, summary, example string }{
	"DOMAIN":         {"精确域名", "只匹配指定域名，前面已命中的后缀规则仍然优先。", "- DOMAIN,docs.example.org,DIRECT"},
	"DOMAIN-SUFFIX":  {"域名后缀", "同时匹配指定域名及其子域，排在后面的精确规则可能无法命中。", "- DOMAIN-SUFFIX,example.org,DIRECT"},
	"DOMAIN-KEYWORD": {"域名关键词", "匹配域名中包含指定关键词的连接，范围可能比后缀更广。", "- DOMAIN-KEYWORD,example,DIRECT"},
	"IP-CIDR":        {"目标地址段", "匹配目标 IPv4 地址所在网段。是否触发解析还取决于 no-resolve。", "- IP-CIDR,192.0.2.0/24,DIRECT"},
	"NETWORK":        {"传输协议", "按 TCP 或 UDP 匹配，核对出站策略是否支持相应协议。", "- NETWORK,udp,DIRECT"},
	"PROCESS-NAME":   {"应用进程", "按进程名匹配，需要系统能够提供该连接的进程归属。", "- PROCESS-NAME,example.exe,DIRECT"},
	"DST-PORT":       {"目标端口", "按应用要访问的目标服务端口匹配，与代理入口端口不同。", "- DST-PORT,443,DIRECT"},
	"RULE-SET":       {"引用规则集", "按指定规则集合匹配，集合的来源和格式见 rule-providers。", "- RULE-SET,示例集合,DIRECT"},
	"MATCH":          {"兜底规则", "接住执行到此处的剩余连接，通常放在更具体的规则之后。", "- MATCH,DIRECT"},
}
