package diagnosis

import "fmt"

// Symptoms select questions to investigate. They are user reports, never
// evidence that a particular system component caused the problem.
const (
	Missing     = "没有连接记录"
	UWP         = "UWP 应用连不上"
	Accelerator = "游戏加速后异常"
	Loopback    = "疑似代理回送"
	DNS         = "域名解析异常"
	Timeout     = "连接超时"
	Remote      = "经另一台设备转发失败"
)

// AnalyzeApplication explains a selected instance without assuming that a
// process name, a similar timestamp or a shared target identifies a flow.
// A zero observation supports the entire manual path without granting access.
func AnalyzeApplication(scope Scope, symptom string, obs Observation) Report {
	p := Report{
		Source:        Source{Kind: "本机应用选择", Device: "本机"},
		Route:         Route{Verdict: RouteUnknown},
		Reachability:  ResponseUnknown,
		LastConfirmed: "尚未取得请求证据",
		Hypotheses:    []string{"可能未发起新请求、复用了连接、由其他进程代发，或短连接落在两次采样之间。"},
		Unknowns:      []string{"尚无关联的内核记录，系统交付、实际接管和代理出站均待确认。"},
		Experiment:    "保持应用实例和业务阶段不变，只对照同一目标的一次新连接与既有连接。无需修改 YAML。",
	}
	if scope.App.PID > 0 && scope.App.Created > 0 {
		p.Source.ID = fmt.Sprintf("PID %d · %d", scope.App.PID, scope.App.Created)
		p.Facts = append(p.Facts, "已选择本机进程实例，进程存在不代表发起了新请求。")
	}
	if obs.Phase != "" && obs.Scope == scope && scope.Validate() == nil {
		p.Source.Kind, p.Source.At = "本机 TCP 套接字采样", obs.Started
		switch {
		case obs.Hits > 0:
			p.Source.At = obs.LastHit
			p.LastConfirmed = "原进程与所选 TCP 对端之间存在套接字记录"
			p.Facts = append(p.Facts, p.LastConfirmed)
			p.Unknowns = append(p.Unknowns, "可能是现有连接。套接字状态不能证明业务请求、数据收发、转发路径或最终响应。")
			if scope.Target.Addr().IsLoopback() {
				p.Facts = append(p.Facts, "对端是本机环回地址，正常本机代理通信也会出现此记录。")
			}
		case obs.Samples > 0:
			p.Facts = append(p.Facts, "本次采样未发现匹配的 TCP 套接字。")
		}
		switch obs.Phase {
		case Unavailable:
			p.Unknowns = append(p.Unknowns, "权限或平台能力不足，增强观察已停止。请继续人工核对。")
		case InstanceChanged:
			p.Unknowns = append(p.Unknowns, "无法再核实原实例，观察已停止。请重新选择应用并授权。")
		}
	}
	switch symptom {
	case UWP:
		p.Unknowns = append(p.Unknowns, "仅有 UWP 身份或缺少日志，无法判断是否受到网络隔离。")
		p.Next = []string{"核对应用是否遵循系统代理、目标是否为本机入口，以及 IPv4 / IPv6 监听是否对应。", "只有关联到同一实例和请求的系统拒绝事件才能支持拦截判断。不添加豁免。"}
		p.Experiment = "固定同一入口端口，仅对照应用尝试的地址族与实际监听地址族。无需修改 YAML。"
	case Accelerator:
		p.Unknowns = append(p.Unknowns, "加速器运行、虚拟网卡并存或候选路由不同，均不能证明冲突或重复接管。")
		p.Next = []string{"分开核对启动器、子进程、登录 TCP、对局 UDP 和 DNS。", "对照相同目标和协议的接口、候选路由、收发与丢弃事件。重复接管需要同一流量的两次关联证据。"}
		p.Experiment = "只对照已有的加速前后记录，固定游戏阶段、目标与协议。没有可比记录时保留未知。无需修改 YAML。"
	case Loopback:
		p.Unknowns = append(p.Unknowns, "本机地址、应用重试和连接密集都不能证明回送，也无法识别重定向者。")
		p.Next = []string{"暂停主动重试。分别核对 DNS 与连接，将原入口、代理出站及再次回到原入口的事件逐一关联。", "即使能确认回送，未识别重定向者时仍保留来源未知。"}
		p.Experiment = "只对照已授权记录中一次出站的前后事件。未排除回送前不重复发起访问，无需修改 YAML。"
	case DNS:
		p.Unknowns = append(p.Unknowns, "套接字快照无法识别 DNS 缓存、解析器来源或地址重写。")
		p.Next = []string{"对照同一设备和域名的应用报错、缓存与内核解析记录，区分解析失败和后续建连失败。"}
		p.Experiment = "保持域名和设备不变，只核对两次操作的解析来源是否改变。无需修改 YAML。"
	case Timeout:
		p.Unknowns = append(p.Unknowns, "超时是用户报告的现象，尚不能定位到节点或目标。")
		p.Next = []string{"按时间核对同一操作的解析、接管、出口和回传记录，标出最后成功及首次失败的位置。"}
	case Remote:
		p.Unknowns = append(p.Unknowns, "未取得跨设备关联标识，无法从出口设备反推本机进程或真实回程。")
		p.Next = []string{"从应用所在设备开始，先看本地转发入口，再核对组网和授权。", "分开看出口设备的接收、执行与回传记录。时间相近不能证明属于同一次请求。"}
		p.Experiment = "保持原出口和同一操作不变，仅核对两端同一会话的交付证据。无需修改 YAML。"
	default:
		p.Hypotheses = append(p.Hypotheses, "应用也可能不遵循系统代理或使用了其他入口。")
		p.Next = []string{"检查本机接管范围和原应用的代理支持，回到原应用重试一次，再核对同一阶段的连接与报错。"}
	}
	return p
}
