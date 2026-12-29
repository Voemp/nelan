# nelan 本机诊断共享

`nelan-mcp` 是独立的 stdio 命令。桌面工作区保存本次授权，命令只能读取用户预览并逐项开启的脱敏结果。关闭共享时仍能使用本机诊断。命令不读取配置目录、YAML、密钥库或原始日志。

## 找到助手与 Skill

使用包含诊断助手的桌面包时，在下表对应的资源目录中找到 `bin/nelan-mcp`（Windows 为 `bin\nelan-mcp.exe`）。三份 Skill 位于同一资源目录的 `skills/<名称>/SKILL.md`。将需要的 Skill 目录提供给宿主即可，打包不会替你注册 MCP 服务、安装 Skill 或开启共享。

| 桌面包 | 资源目录 |
| --- | --- |
| Windows | `nelan.exe` 所在目录，默认是 `%LOCALAPPDATA%\Programs\nelan` |
| macOS | `nelan.app/Contents/Resources` |
| Linux | `nelan` 可执行文件所在目录。解压包使用解压目录，MyGo 安装脚本默认使用 `~/.local/nelan.app`，Debian 和 RPM 包使用 `/opt/nelan` |
| 开发副本 | 在仓库根目录运行 `go run ./scripts/mihomo -bundle` 后的 `resources/<os>-<arch>`，例如 `resources/windows-amd64` |

只调试助手时，在仓库根目录运行 `go build -o ./build/nelan-mcp.exe ./cmd/nelan-mcp`，macOS 和 Linux 去掉 `.exe`。此时使用仓库的 [skills 目录](../skills)，无需先构建内核。完整构建及跨平台限制见[打包说明](../scripts/mihomo/README.md)。

## 使用

1. 把上述助手的绝对路径设为 MCP 宿主的 stdio 命令，参数留空。先展开路径中的环境变量或 `~`。助手可以独立启动并列出工具。读取证据还需要同机桌面版本已接入「MCP 诊断共享」页面并完成授权。
2. 在桌面选择要分析的连接、字段、修改候选或已有验证记录。打开「MCP 诊断共享」，点击「预览所选证据」。在各项下查看完整脱敏 JSON，逐项开启，初始全部未选。
3. 点击「确认授权 15 分钟」。只在本机信任的 MCP 宿主中使用「复制临时凭据」。宿主以 stdio 方式启动上述可执行文件，不传参数，通过私密输入把凭据放入该子进程的 `NELAN_MCP_SESSION` 环境变量。不要把凭据写入配置、命令行、聊天或仓库。请及时覆盖剪贴板内容，第三方剪贴板工具未必遵守保密标记。
4. 客户端和桌面须使用同一台机器、同一系统账号及相同的本机临时目录。已启动的子进程不会自动取得新凭据，重新授权后请用新凭据重启子进程。工具可被任意持有本次凭据且能访问套接字的同账号进程调用，不能据此识别客户端应用的身份。
5. 在「调用记录」检查到达桌面并通过会话认证的最近 128 次工具调用，包括允许、未授权、代号不符及参数无效。只保留时间、工具和结果，不保留参数、正文和凭据。无凭据、连接失败和被 stdio 协议层拒绝的请求不会出现在桌面日志里。
6. 「撤销授权」会关闭当前通道。新记录和其他选择不会自动进入旧快照。切换页面后授权仍有效，到期或退出工作区后失效。撤销无法收回宿主已取得的内容，第三方宿主可能另行保存或转发结果。

更新或卸载前，先在宿主中停止助手，避免旧进程占用文件。更新后请从新包启动助手。若宿主保存的是 Skill 副本，需要重新导入才能同步新版内容。

## 可调用的工具

采用 [MCP 初始化流程](https://modelcontextprotocol.io/specification/2025-11-25/basic/lifecycle)和[工具约定](https://modelcontextprotocol.io/specification/2025-11-25/server/tools)。支持 `2025-11-25` 和 `2025-06-18`，以 UTF-8 每行一条 JSON-RPC 消息通信。完成 `initialize` 和 `notifications/initialized` 后可用 `tools/list` 与 `tools/call`。支持 `ping`，关闭 stdin 结束子进程。单行输入上限 128 KiB。工具成功时 `structuredContent` 与 `content[0].text` 的 JSON 内容相同。未获授权和证据不符返回 `isError`，未知工具或无效协议消息返回 JSON-RPC 错误。

每个工具对应一个已选对象。`arguments` 可省略或使用 `{}`。表中的可选参数仅核对当前快照内的代号或字段，不能检索其他对象。禁止传入原始标识、任意路径、配置内容、目标地址、脚本、写入或复测指令。

| 工具 | 可选核对参数 | 范围 |
| --- | --- | --- |
| `get_network_status` | 无 | 本机角色、接管范围、内核状态、内核和配置版本 |
| `inspect_connection` | `connection_id` | 单条连接的设备、目标、时序、计数、规则、节点链和缺口 |
| `explain_route` | `connection_id` | `historical` 是当时记录，`simulation` 是有版本依据的离线推演，含来源、顺序和未满足条件 |
| `explain_field` | `field` | 所选字段的说明、有效值、适用版本、来源、协议和影响 |
| `diagnose_connection` | `connection_id` | 事实、假设、未知和仅供用户参考的复测建议 |
| `preview_config_change` | `base_version` | 从已选的本地提案生成绑定原版本的内存候选，展示局部差异与预测，不保存或应用 |
| `verify_change` | `config_version` | 已获准的验证记录，`rule_matched` 和 `reachable` 各自可为真、假或未知 |

连接只代表控制器观察到的证据。记录起点、采样时间和结束时间可能不同，首次回传采样不能证明已交付应用。空代号、时间、零行号或零顺序表示没有对应依据，`null` 表示未知，`truncated` 或 `chain_truncated` 表示范围有限。历史版本不能用当前配置代替。节点链按最终节点到外层组排列。不要将未授权或无记录解释为失败。

## 三份独立 Skill

将需要的目录作为独立 Skill 提供给支持 `SKILL.md` 的宿主。只需连接本机 MCP，不需要把任何凭据写进 Skill。文件里的 JSONL 每行对应一次调用的参数，使用时按需逐条发送。

- [为什么走这条路](../skills/nelan-explain-route/SKILL.md)核对历史命中、当前推演和用户预期。
- [为什么连不上](../skills/nelan-diagnose-connection/SKILL.md)区分已知事件、可能原因和缺失证据。
- [这份配置改了什么](../skills/nelan-review-change/SKILL.md)审阅原版本、局部变动、预测与已获准的实际验证。

## 桌面接入

在工作区根视图创建 `controller := new(assist.Controller)` 并注册 `ui.OnCleanup(controller.Revoke)`。把同一个实例传给有界内容区中的 `assistview.Page(controller, selection)`。避免在临时页面的清理函数中撤销工作区级授权。`selection` 的签名为 `func() assist.Selection`，只在用户点击预览时于 UI 线程调用。它应读取已选的只读快照，不执行慢查询、文件写入、系统操作或新网络访问。

`assist.Selection` 使用指针区分已选和缺失。结构定义见 [evidence.go](../internal/assist/evidence.go)，字段和诊断词表见 [analysis.go](../internal/assist/analysis.go)。集成方应按所选对象和版本建立关联，无法确认时传 `nil`。不要传入全部连接、无关设备、订阅内容、注释或任意诊断文本。

- `Status` 使用角色 `local/client/exit/both`、接管范围 `off/system-proxy/tun/socks/socks5/partial` 和内核状态 `running/stopped/starting/error/unavailable`。配置版本使用与连接和候选相同的本地标识。
- `Connection` 是单条带 `ID` 的 `traffic.Record`。它提供连接证据、历史命中和基本诊断。`Route` 与 `Diagnosis` 仅能补充这条记录。`Route.Current` 按规则评估顺序给出，`Matched` 为可空布尔值。未满足条件只接受 `domain/ip/process/network/port/source/protocol/inbound/rule-set/dns/order/shadowed/missing/unsupported`。
- `Diagnosis.Facts` 接受 `request_observed/entry_observed/dns_failed/exit_selected/route_mismatch/response_observed/delivery_confirmed/loop_observed/system_rejected/session_expired`。`Hypotheses` 接受 `bypass/reuse/forwarding/dns/exit/target/return_path/delivery`。`Unknowns` 接受 `entry/dns/route/expectation/exit/target/return_path/delivery/cause`。`Next` 接受 `check_scope/check_dns/check_exit/compare_rules/check_delivery/check_authorization/ask_user_to_retest`。其他文字不外发。
- `Field` 使用规范字段名与标量。只有本地目录已验证适用的具体内核版本时，才提供 `Supported` 与 `Default`。未知字段只显示代号，值不外发。保留合法语义版本号，其他内核标识标为未知。
- `Change` 必须含 `BaseVersion`，支持白名单字段标量差异，或 `Field: "rules"` 与从 1 开始的 `From`、`To` 位置。`Impacts` 仅传入获准比较的目标。缺少基线、未知字段、非法值或无变化时不提供候选。真实应用和版本复核仍由桌面审阅流程执行。
- `Verification` 只传入用户选择并已完成的验证结果，保留设备、目标、版本和时间，两个结果可分别为 `nil`。

不使用页面时可调用 `p := assist.Prepare(selection())`，用 `p.Sections()` 展示完整预览，经用户确认再调用 `controller.Authorize(p, names)`。`controller.State()` 只返回共享项、到期时间和调用记录。`controller.Credential()` 仅供用户明确请求的私密复制操作。`assist.Serve(reader, writer, credential)` 是 stdio 服务入口。

## 隔离与验证

每份预览用随机密钥按类别生成稳定代号，便于关联设备、域名、地址、进程、版本和出口。重新预览会更换代号。内存中的共享内容只保留筛选后的 JSON。临时目录仅包含本机 Unix 域套接字，Unix 使用 `0700`，Windows 在创建时应用当前账号专用的受保护 DACL 并拒绝网络登录。请求和响应分别用一次性随机挑战与 HMAC 验证。临时目录不可用、路径过长或系统不支持 AF_UNIX 时拒绝共享，不改用 TCP。进程异常退出时可能留下不可用的套接字路径，其中没有凭据或证据文件。

在仓库根目录运行以下检查。集成测试会在临时目录构建真实命令，使用模拟证据，不需要登录、系统代理、TUN 或外部模型。

```sh
go test -count=1 ./internal/assist ./internal/ui/assistview ./cmd/nelan-mcp
go vet ./internal/assist ./internal/ui/assistview ./cmd/nelan-mcp
go tool mygo vet ./internal/ui/assistview
```
