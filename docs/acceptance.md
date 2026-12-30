# 客户端验收清单

范围以[产品预期](client.md)为准。勾选代表列明的场景通过，实机条件单列。验证使用临时用户目录、回环服务、注入后端、独立桌面会话和隔离的离线模拟器，未修改开发机代理、路由、身份或真实订阅。

## 桌面入口与基础

- [x] A1 首次启动仅有粘贴订阅、导入 YAML、使用另一台设备三条主路径。老接入点可直接使用，新用户可单独启用安全接入。
- [x] A2 首页、代理、连接、规则、订阅、设备、诊断依次可达，扁平设备图标。侧栏调宽、复位、折叠、搜索、快捷键、主题、设置与窗口尺寸恢复。
- [x] A3 首页显示真实状态、接管范围、60 秒速率、时间点读数、拓扑、最近连接。无数据时不展示虚构活动。
- [x] A4 桌面包包含可校验的内核。配置预检、启动、应用、异常退出、重启、清理、控制通道和实际本地请求可验证。
- [x] A5 系统代理与 TUN 互斥，允许全关。开关定位、无关草稿保留、冲突拦截、撤销、部分失败恢复。托盘、旧安全接入与新入口使用同一状态。
- [x] A6 各平台接管前先记录恢复状态，拒绝 PAC、第三方代理与冲突路由。保留既有回环 SOCKS5 和安全接入专用 TUN 的约束。

## 配置和代理

- [x] B1 唯一 YAML 原文、注释、未知字段、规则及组顺序、外部依赖与端口预检。区分自主更新与受控资源，明确风险。
- [x] B2 紧凑和放大共用草稿、光标、选择、撤销。行号、着色、折叠、查找、跳区段、编辑、导出和变更标记。
- [x] B3 来源、行号、旧值新值、敏感值遮蔽、顺序、影响、部分采纳，基于版本复核，验证失败回退，历史预览。
- [x] B4 双向定位、历史版本与删除歧义处理。解释字段作用、来源、适用版本、默认行为、依赖、示例及验证。
- [x] B5 按文件顺序分组和列表、搜索、当前选择、引用/定义、测试依据、关联连接。手动切换与撤销不改顺序。
- [x] B6 订阅首次导入区分完整配置和纯节点。更新仅生成候选，保留手改和无关内容。多源处理、受限脚本、过滤、去重、重名、删除和组引用冲突。
- [x] B7 自动选择、地区、运营商、指定线路、中转约束，标记未知和候选依据，防抖，记录实际切换。报告、组内操作与工作区共用最后一次撤销。

## 连接与排障

- [x] C1 活跃、结束、失败绑定当时配置、设备、命中和节点。搜索、筛选、排序、导出、键盘、详情和拓扑返回恢复。
- [x] C2 简图、详图、协议和回程。选择、拖动、平移、缩放、适应、放大、复位、证据定位。区分不可见、示意与实测。
- [x] C3 规则推演、遮挡、未满足条件、收藏预期、顺序编辑、影响比较与最小修正。历史不因新配置改写。
- [x] C4 诊断给出确定事实、假设、未知、下一步。用户明确发起复测，分开验证命中和目标响应。
- [x] C5 应用无记录可选运行中的实例，按范围、授权及期限增强观察、停止和删除。验证 UWP、加速器、回送、短连接等反例。
- [x] C6 脱敏预览、授权、撤销、调用日志。同一证据供离线界面、七项 MCP 工具、三项 Skill 使用。工具不直接修改配置或发起访问。

## 协作、设备与插件

- [x] D1 GitHub 私有仓库分支文件，拉取、预览、应用、上传独立。加密备份与敏感值提示，凭据不随同步。
- [x] D2 整份或指定模块三方合并，手建基线，保留本地独有、重复与顺序，逐项采纳、冲突、兼容性和影响。
- [x] D3 Tailscale 登录、开关、身份及设备状态。出口、安全接入、诊断和下载分别授权，默认拒绝，撤销联动。
- [x] D4 B 无 YAML 使用 A 的出口，保留目标，A 执行分流并返回证据。断线保持阻断，单次通知、检查、自动恢复和确认本地直连。
- [x] D5 aTrust、EasyConnect 可独立使用。停用不登录，资源变化走候选，过期/禁用/授权撤销不退回普通出口。
- [x] D6 旧版接入点、登录挑战、应用与冲突处理、覆写、日志、更新、启动及托盘回归。

## 平台验证

- [x] E1 Windows 与 Linux 原生窗口通过首次订阅、导入、审阅、运行、连接、历史回退、旧接入点、取消登录、静默启动和退出。主流程覆盖 1360 × 860、1080 × 700、840 × 560 及明暗主题。Linux 使用独立 Wayland 合成器和 D-Bus。
- [x] E2a 用注入后端验证系统接管冲突、写入中断、退出、恢复与过期确认。Linux 在独立 GNOME、KDE 5 和 KDE 6 配置库检查系统代理，在隔离网络命名空间验证真实双栈 TUN、分段和默认路由、局域网例外、DNS、TCP/UDP、强制结束内核与策略恢复。通过首页控件核对 GNOME 系统代理与 TUN 的切换、冲突、撤销及同时关闭。
- [ ] E2b Windows、macOS、Linux 分别在获授权的实机上核对系统代理、TUN、DNS、TCP/UDP、IPv4/IPv6、局域网例外、组网自身、休眠和恢复。macOS 还需原生窗口与签名实测。
- [x] E3a 在隔离网络中启动两台 tsnet 用户态设备、本地测试控制端、DERP 中继和 STUN。B 无 YAML，通过 HTTP CONNECT 由 A 的真实 Mihomo 分流。检查双向数据、实际规则、连接 ID、出口、撤销、暂停、恢复和本机解除失败重试。另在私有 D-Bus 会话中验证 Linux 通知派发。
- [ ] E3b 两台真实设备验证 Tailscale 登录和授权、实际回程、离线通知、唤醒、组网连通性及安全接入隔离。桌面终端仅覆盖系统代理，移动终端仅供显式配置本机 SOCKS5 的应用使用。
- [x] E4a Android 与 iOS 的 MyGo 触摸界面复用配置、规则、诊断和设备模型。系统授权、保存、应用、重载、切换与撤销、退后台和恢复分别验证。移动端只接收[内核支持的自包含配置](../mobile/core/README.md#配置边界)。
- [x] E4b Android 两个 ABI 的 APK/AAB 构建与 JNI 校验。离线 x86_64 模拟器验证系统 VPN 和 TUN，应用范围、DNS、IPv4 TCP/UDP、规则与回包、退出释放、历史恢复及缺少权限时拒绝独立 root TUN。另用[独立通知应用](../mobile/android/README.md#断线通知)验证拒绝与允许通知、两个按钮、正文和撤回。
- [ ] E4c Android 物理设备待核对不同系统的后台行为、通知和长时间运行。在服务进程已有授权的设备上验证 root TUN 规则的建立、转发与清理。未承诺 IPv6 接管。
- [x] E5a iOS 宿主、单次加密交接、Packet Tunnel 扩展和构建脚本已接入。Linux 使用 Swift、系统接口替身及真实 Go 静态库核对双进程消息、授权拒绝、DNS 收发、回执丢失、撤销和重连。
- [ ] E5b 需要 macOS、Xcode、对应 App ID、App Group、Network Extension 权限和签名，核验系统授权、实际路由、回程、内存与中断恢复。发布前还需核对隧道用途，详见 [iOS 接入说明](../mobile/ios/README.md)。

## 本地验证依据

| 项目 | 已验证的路径 | 实测边界 |
| --- | --- | --- |
| A1–A3、D6、E1 | `tests/e2e` 的 `TestE2EClientWorkspace` 在 Windows 和 Linux 的 1360 × 860、1080 × 700、840 × 560 窗口中从首次导入到显示实际流量，检查快捷搜索、侧栏、七页、明暗和停止。大窗再检查编辑与历史回退。旧用户用 `TestE2EAutomationLiveWindow`、登录取消及退出用例。设置页检查稍后提醒、跳过版本和立即重查 | 窗口测试使用临时用户目录和内存凭据。禁用系统设置写入，用测试选择器代替文件对话框。版本检查使用本地测试后端 |
| A4–A6 | `go run ./scripts/mihomo -bundle` 生成核对过源码版本的内核、许可、助手和三个 Skill。`tests/integration` 的 `TestClientThroughMihomo` 通过真实 v1.19.36 和回环服务验证收发、切换、回退、退出和重启。`internal/client`、`internal/platform`、`internal/platform/tunguard` 测试接管补偿、权限、第三方冲突与恢复记录 | 实机没有接管系统代理或虚拟网卡。受控后端结果不能代替 E2 |
| B1–B6 | `internal/profile`、`internal/fields`、`internal/subscription` 和相应界面测试。真窗口 `TestE2EFirstSubscription` 覆盖只取节点、模板混合端口、首次撤销、手改与更新、从依赖图反查组引用、代理定义与规则。另测注释与换行、重复项、过期预览、外部同内容替换和无效引用 | 字段解释按支持的内核版本和字段目录查询，未收录、未能确定的默认值保留未知。内核自主更新的依赖单独提示 |
| B7 | `TestClientAutoLiveSelectionAndUndo` 使用两条回环 SOCKS5 线路和指定验证地址，核对分数、卡片顺序、实际选路与新连接出口。取消及四类约束无候选时验证零请求。另测未知属性、稳定性、逐轮回看、组成员变化及迟到回执 | 手动组可明确批准一轮或三轮，每轮每个候选测三次，并发上限四个，单次十秒、每轮三分钟。自动组由 Mihomo 执行。不根据名称猜测地区或运营商 |
| C1–C6 | `internal/traffic`、`internal/policy`、`internal/diagnosis`、`internal/assist` 和各页面测试。真实回环流经连接详情、拓扑、返回和诊断。助手通过调用范围、授权失效、输出过滤及审计测试 | 进程和授权观察以本机可读到的实例、TCP 端点为限。缺失的系统丢包事件、第三方组件归因、远端协议与回程不推定为已观测。工具用法见[诊断助手](mcp.md) |
| D1–D2 | `internal/configsync` 和 `internal/ui/syncview` 检查私库请求、分支文件、加密备份、基线选择、三方比较、冲突和顺序、授权分离 | 测试用受控服务器，不读取用户 GitHub 凭据或写入远程仓库 |
| D3–D5 | `TestIsolatedTSNetExit`、`TestIsolatedTSNetApproval`、`TestIsolatedTSNetRenewal` 验证本地登录与审批、设备身份、实际收发、逐项授权与撤销。关网后保留阻断，重新组网后自动核实原身份、服务与授权，旧直连确认失效。单独撤销安全接入时普通连接仍可收发 | 使用临时身份和受控模拟网关，未连接公开登录服务。桌面 B 的系统代理只覆盖遵循它的应用。实机组网见 E3b |
| 恢复和授权 | `TestRetryNetworkRecovery*`、`TestClientLocalNetworkRetry*`、`TestRealMihomoDeviceExitHTTPConnect` 和 `TestMCPStdioReviewedScopes` 覆盖未导入 YAML 的恢复入口、双端阻断、诊断助手独立进程中的七个只读工具及重新授权。桌面通知操作用 MyGo 模拟宿主验证过期事件、手动检查、直连二次确认和取消 | 恢复只重试未完成的操作，旧确认不会释放后来的入口。旧版独立系统恢复日志损坏时保留日志并报告 |
| Linux TUN | `TestMihomoIsolatedLinuxTUN` 验证 TCP 与 UDP DNS 解析、IPv4 和 IPv6 各 800 字节实际收发、内核命中、正常停止、SIGTERM、SIGKILL 后逐条回收与冲突解除后重试。另测日志被改、控制器重建、同内容策略删除再添加时不清理 | 使用虚拟局域网和回环目标，关闭系统 DNS 写入。实际桌面、物理网络、休眠和组网联动仍待 E2b |
| Linux 首页与通知 | `TestIsolatedHomeSwitches` 逐步对照开关状态、代理地址、网卡、路由策略、两份恢复记录和 YAML 字节。路由冲突时保留现有 TCP 流和上次撤销，拒绝覆盖或显示 PAC 地址。`TestLinuxDeviceNotifications` 验证通知内容、两个按钮、正文点击、乱序与取消 | 首页用 MyGo 测试器驱动真实内核和临时设置库。通知经真实 MyGo、GTK、GIO 和 D-Bus 到达临时服务，未操作用户的通知中心 |
| 移动端 | `TestPhoneTouchWorkflow`、`TestPhoneWithNativeMihomo`、`internal/mobile/peers` 和 `internal/mobile/inspector`。移动内核测试实际收发数据包，Android 另做[离线模拟器验证](../mobile/android/README.md#离线模拟器验证) | 特定应用的验证使用两个独立测试 APK。移动终端离开前台暂停，恢复前重新核实本机 VPN 和远程授权 |
| 设备断线提醒 | `TestNotificationBoundToOneOutage`、`TestPresenter*`、`TestOutage*`、`TestRecoveryActionsUseCurrentOutageAndRequireConsent` 检查同一台主机多次掉线、授权等待、界面回收和旧消息迟到。恢复、改选出口或成功切回直连后撤回对应通知。系统操作不会自动解除接管或丢弃配置候选 | 手机设备页使用隔离服务和真实回环 SOCKS5 测试。Android 通知栏验证使用独立宿主。iOS 的系统通知仍待签名实测 |

在仓库根目录运行 `CGO_ENABLED=0 go test -mod=readonly -count=1 ./...`。真实内核用例须先构建包内资源，再将 `NELAN_MIHOMO_TEST_BINARY` 设为该平台内核的绝对路径。真窗口另运行 `go test -tags e2e -count=1 ./tests/...`。可将 `NELAN_SCREENSHOT_DIR` 指向空的临时目录保存验证图。默认不提交生成图片、二进制或临时账号信息。

### Linux 隔离验证

以普通用户运行，先把 `NELAN_MIHOMO_TEST_BINARY` 设为本仓库构建的 Linux 内核绝对路径。网络用例需要用户和网络命名空间、`unshare`、`ip` 与 `/dev/net/tun`。入口会核对单用户映射、独立命名空间以及初始只有一张未启用的回环网卡。条件不满足时在配置网络前退出。

```sh
go test -tags linuxnetcheck -count=1 -v -run '^Test(IsolatedTSNet|IsolatedHomeSwitches|MihomoIsolatedLinuxTUN)' ./internal/device ./internal/ui ./tests/integration
go test -tags desktopcheck -count=1 -v -run '^TestDesktopProxyPrivateSession$' ./internal/platform
go test -tags notification_e2e -count=1 -v -run '^TestLinuxDeviceNotifications$' ./internal/desktop
```

首页测试需要 GNOME 的 `gsettings`、代理设置架构、dconf 和 `dbus-daemon`。独立桌面代理测试还会调用对应版本的 `kreadconfig`、`kwriteconfig` 与 `dbus-send`，缺少工具时跳过相应桌面。通知测试使用 GTK 4、`dbus-run-session` 和 Weston 14 或更高版本。运行后逐项确认用例没有跳过。

移动内核使用独立的 Go 模块。仓库根目录的常规检查不包含其测试，另按[内核验证说明](../mobile/core/README.md#隔离验证)运行。跨进程移动界面用例执行 `go test -tags mobilecheck -count=1 -run TestPhoneWithNativeMihomo ./internal/mobile`。Android 与 iOS 分别按各自的构建说明核验。
