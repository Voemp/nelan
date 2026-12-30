# 移动端内嵌 Mihomo

本模块在获授权的 Android 服务或 iOS Packet Tunnel 扩展进程中运行一个 Mihomo 实例。原生端管理系统授权、接口、路径、路由、配置保管与恢复，Go 端处理 IP 报文、DNS、分流、出站和统计。手机端无需启动可执行文件、外部控制器或桌面监听器。

`go.mod` 独立锁定 Mihomo `v1.19.36`，通过本地模块引用复用 [profile](../../internal/profile) 的单文档解析、引用检查、行号与原文版本。请在完整仓库内执行以下命令。不要在根模块引入第二套 Mihomo 依赖。

## 编译

使用 Go 1.27.5 和对应平台工具链，在仓库根目录执行 `cd mobile/core`。下表中的输出相对该目录。每个产物旁还有公共头文件 `nelan.h` 与上游 `mihomo.LICENSE`。可用 `-out` 指定产物目录，各架构请使用独立目录。

| 平台 | 构建命令 | 产物 |
| --- | --- | --- |
| Android ARM64 | `go run ./cmd/build -target android -arch arm64` | `build/android/arm64-v8a/libnelan.so` |
| Android x86_64 | `go run ./cmd/build -target android -arch amd64` | `build/android/x86_64/libnelan.so` |
| iOS 真机 | `go run ./cmd/build -target ios -arch arm64` | `build/ios/arm64/libnelan.a` |
| iOS 模拟器 ARM64 | `go run ./cmd/build -target iossimulator -arch arm64` | `build/iossimulator/arm64/libnelan.a` |
| iOS 模拟器 x86_64 | `go run ./cmd/build -target iossimulator -arch amd64` | `build/iossimulator/amd64/libnelan.a` |

- Android 使用 NDK Clang，优先读取 `ANDROID_NDK_HOME` 或 `ANDROID_NDK_ROOT`，也可从本机 Android SDK 查找 NDK。默认 `-api 26`，使用 NDK 29 验证了两个架构。构建器检查 ELF 架构、SONAME、16 KiB 段对齐和五个 C 符号。APK/AAB 本身的打包与对齐仍由 Android 工程验证。
- iOS 需要 macOS、Xcode、`xcrun` 和匹配的 SDK。脚本按 iOS 15.0、`-fapplication-extension`、`c-archive` 构建，用 [C 测试程序](cmd/nelan/testdata/smoke.c) 和同一 SDK 试链接静态库。扩展目标按 SDK 和架构选择对应归档，导入 [nelan.h](include/nelan.h)，链接 NetworkExtension、CoreFoundation、Security 和 libresolv。构建器不安装、签名或启动应用。Windows 能验证 iOS 的 Go 包和依赖图，不能验证 Apple 链接、签名或实际设备行为。
- 内层 Go 构建固定 `GOWORK=off`、`-mod=readonly`、`-tags=with_gvisor`，按 [scripts/mihomo](../../scripts/mihomo) 的版本及归档 SHA-256 核对源包，同时检查所选模块和解压源码的 Go 校验值。产物目录被 Git 忽略。
- 上游随附 [GNU GPLv3](https://www.gnu.org/licenses/gpl-3.0.en.html)。分发前请核对组合程序的许可、完整对应源码、构建说明、第三方声明和目标商店条款。随库复制的许可文件只能覆盖其中一项。

## 原生端调用

公共 ABI 以 [include/nelan.h](include/nelan.h) 为准。`NelanCall` 接受以 NUL 结束的 UTF-8 JSON，返回的字符串由调用方用 `NelanFree` 释放一次。请使用标准 UTF-8 处理非 BMP 字符，尤其注意 JNI Modified UTF-8 的差异。控制调用会串行执行，启动、重载和停止应放在后台线程。收发报文可并行执行。

| `op` | 请求字段 | 成功语义 |
| --- | --- | --- |
| `review` | `yaml` | 静态审阅，返回原文字节的 SHA-256 十六进制 `revision`、有序组和规则。不会拨号、绑定端口、申请 VPN 或替换当前配置。返回的是候选视图，查询运行状态请用 `snapshot` |
| `start` | `mode, home, yaml, revision`，Android 另传 `fd` | 检查已确认版本和平台资源，完成上游编译后启用。单进程最多一个会话 |
| `reload` | `base, yaml, revision` | `base` 必须匹配当前版本。保持平台接口，切换版本，手动选择按新配置初始化。相同版本不重载 |
| `select` | `group, node`，界面同时传 `base, selectionID` | 仅切换 YAML 声明的手动组，新连接使用新选择，已建立的连接保留原链路。不会重写 YAML |
| `snapshot` | 无 | 返回当前会话统计。Android 数据通道意外关闭后返回错误和 `running=false` |
| `stop` | 无 | 幂等停止，关闭内核持有的描述符副本、监听、流和活动拨号，唤醒阻塞读操作 |
| `recover` | 同 `start` | 宿主重新提供最近确认的可用原文、版本和有效系统授权资源。不会复用旧 fd 或恢复未经确认的草稿 |

应先检查 `ok`，失败时读取 `error` 和 `running`。例如手动选择可发送 `{"op":"select","group":"出口","node":"备用","base":"当前版本摘要","selectionID":"当前选择标识"}`。从同一份运行快照读取 `revision` 和 `selectionID`。每次启动、切换手动组或换用另一份配置时，内核更新选择标识。即使 YAML 和选中项恢复原样，旧操作也不能再次执行。撤销应当使用刚才切换成功时返回的新标识，过期后由用户重新选择。完整字段定义见 [model.go](model.go)。

### 唯一 YAML 与恢复

1. 原生端保留导入文档的 UTF-8 原文，包含注释、换行、未知字段和顺序。调用 `review` 后展示差异、系统接管范围、DNS、健康检查和本机监听的影响，待用户确认后将同一原文和 `revision` 传入启动或重载。摘要仅核对字节一致性，无法代替用户确认。
2. `home` 必须来自可信的应用专用目录，传入规范化绝对路径，避免尾部分隔符、符号链接和根目录。不要从 YAML 或未经验证的 IPC 获取路径、模式或文件描述符。核心在内存中读取原文，不生成第二份运行 YAML，也不把代理口令、原始日志或配置原文放入 JSON 回应。
3. 由宿主将唯一生效版本及其确认信息原子保存到私有存储，使用平台密钥保护敏感内容，保留可恢复的最近可用版本。不要把原文落入日志、公共目录或 `config.json`。重载前保留旧版本，失败时不得将候选标为生效。进程崩溃后重新取得授权并调用 `recover`。
4. 静态校验和新端口预绑定失败会保留现有流。Mihomo v1.19.36 的完整解析会暂时更改进程全局配置，所以深层编译前会暂停入口并排空旧流。若编译失败，恢复旧策略、选择、DNS 映射和监听，客户端连接可能需要重连。重载成功时，仅在 DNS 模式和地址池一致时继承既有映射。更改地址池或模式后，客户端需要重新查询 DNS。切换 `mode`、`home` 或 `fd` 必须先停止。

### 观测含义

`groups` 的 `name/type/line/all`、`rules` 的 `line/text` 按原文顺序投影。运行中的 `now` 来自策略组，`hits` 来自该条 Mihomo 规则包装器的命中计数，表示条件匹配，不能证明握手成功。查看 `connections` 的 `rule/rulePayload/chains/revision` 可核对活动连接的实际选择，链路顺序从出口节点到外层组。连接列表最多 256 条，超出时 `truncated=true`，排除内部连接，不合成结束记录和失败拓扑。

`uploadTotal/downloadTotal` 和 `uploadRate/downloadRate` 分别为 Mihomo 当前会话累计字节与最近一秒采样值。新启动清零，重载保留流量累计值，新规则从零计数。`blockedSockets` 统计套接字保护或回送检查拒绝次数。快照会包含访问主机、地址和流量信息，按敏感运行数据管理。

## 系统接入与防回送

原生端配置 IPv4 `198.18.0.1/30`、MTU `1400`、隧道 DNS `198.18.0.2`。仅在取得授权且已确认接管范围时配置相应 IPv4 路由，全 IPv4 入口为 `0.0.0.0/0`。报文只处理 IPv4 TCP/UDP，支持 UDP 分片重组及 TCP/UDP DNS。未承载 IPv6、ICMP 或以太网帧，请在产品中明确未覆盖流量和系统行为，不能宣称全协议保护。上游服务器连接和 DNS 查询必须使用物理网络，禁止回送到该接口。

### Android

- 通过 MyGo 官方 Kotlin 模块接入 [VpnService](https://developer.android.com/develop/connectivity/vpn)，建议将 JNI 和 Go 库放在独立 `:vpn` 服务进程，避免和 UI 的 Go 运行时同时装入同一进程。声明 `INTERNET`，在服务声明上设置 `android.permission.BIND_VPN_SERVICE` 与 `android.net.VpnService` intent filter，按目标 SDK 完成前台服务权限、类型、通知和生命周期配置。
- 通过 `VpnService.prepare` 请求用户授权，再使用 [Builder](https://developer.android.com/reference/android/net/VpnService.Builder) 设置上述地址、DNS、路由、`setBlocking(false)` 和 `addDisallowedApplication(packageName)`。建立失败或用户撤销时停止，不尝试自动切换权限路径。
- 启动前调用 `NelanSetProtect`。普通 VPN/TUN 的回调必须同步执行 `VpnService.protect(fd)`，仅成功时返回 1。独立授权的 root TUN 只有在外层已验证生效的 UID 规则排除了应用，并确认当前套接字属于同一个被排除的应用 UID 时，才可返回 1。任一检查失败或无法确认时返回 0。核心不请求提权、不创建 root TUN、不管理 UID 规则。回调可能来自多个 Go 工作线程，JNI 需按线程取得环境，回调内不得重入控制接口。
- `mode="android"`，`fd` 是当前服务进程中已授权的原始描述符。核心通过 `F_DUPFD_CLOEXEC` 复制，检查非阻塞和 `TUNGETIFF` 的 `IFF_TUN | IFF_NO_PI` 标记。服务保留原 `ParcelFileDescriptor`。停止或 `onRevoke` 时先调用 `stop`，等待回调退出后 `NelanSetProtect(NULL)` 并释放原始 fd 和 JNI 引用。启动失败也要释放宿主资源。

### iOS

- 通过公开的 [NEPacketTunnelProvider](https://developer.apple.com/documentation/networkextension/nepackettunnelprovider) 和 [packetFlow](https://developer.apple.com/documentation/networkextension/nepackettunnelprovider/packetflow) 读写。配置 Network Extension 能力、`com.apple.developer.networking.networkextension` 中的 `packet-tunnel-provider`、对应 App ID 和签名描述文件。应用与扩展共享私有配置时另配置一致的 App Group。VPN 配置和启用必须经系统授权。
- 扩展中用 `setTunnelNetworkSettings` 配置已确认的接管范围，确保远程隧道服务和底层连接有独立出站路径。依据 [Apple 路由说明](https://developer.apple.com/documentation/networkextension/routing-your-vpn-network-traffic) 验证包含和排除路由，网络切换时重新验证。无法保证底层连接不会回送时停止。只在扩展中启用 `mode="packet"`，不传 fd，不读私有属性。
- `NelanWritePacket` 每次接收一帧无地址族前缀的原始 IPv4 数据，入口源地址必须为 `198.18.0.1`。正数表示提交长度，0 表示策略丢弃或暂时暂停，-1 表示已停止，-2 表示参数、帧结构或源地址错误。丢包时继续读取后续报文。
- 后台调用 `NelanReadPacket`，容量至少 1400，超时 0 至 60000 毫秒，0 为轮询。正数表示有效报文长度，传给 `packetFlow.writePackets` 并使用 `AF_INET`。返回 0 为超时，-1 为停止，-2 为参数错误。停止时取消宿主收包循环，调用 `stop` 唤醒读端，等待旧循环退出后再恢复。
- [Apple TN3120](https://developer.apple.com/documentation/technotes/tn3120-expected-use-cases-for-network-extension-packet-tunnel-providers) 规定 Packet Tunnel 面向连接远程隧道服务的 VPN。单纯本机过滤、DNS 代理或本地转发不属于其预期用途。发布前需独立核对实际出站方案、签名、真机路由和扩展内存预算。桌面回环测试无法证明满足这些条件。

## 配置边界

移动 VPN 两种接入模式均要求明确设置 `dns.enable: true` 和 `dns.nameserver`。建议显式设置 `ipv6: false`，并在 DNS 上游使用域名时审阅 `dns.default-nameserver` 的引导解析配置。若省略引导服务器，Mihomo 会使用锁定版本内置的引导地址。`mode="loopback"` 供宿主测试使用，需指定可用的 `mixed-port`。Android 只接受 `android` 模式。控制请求 `mode` 与 YAML 中 Mihomo 的 `mode` 相互独立。

| 范围 | 已接入的能力 |
| --- | --- |
| 单份 UTF-8 文档 | 最多 2 MiB、1024 个节点、128 个策略组、每组 1024 个成员、10000 条规则。未知字段保留在原文中，未支持的行为不能据此视为生效 |
| 节点 | `direct`、`reject`、`ss`、`socks5`、`http`、`trojan`、`vmess`、`vless` 的内联配置，受 [review.go](review.go) 的出站与资源选项限制。各协议完整选项仍需分别实测 |
| 组 | `select`、`url-test`、`fallback`、`load-balance`，必须显式列出成员。自动组需明确 HTTP(S) 健康检查地址，默认间隔 300 秒，非零间隔 30 至 86400 秒，探测超时上限 30000 毫秒。启动后会产生真实探测流量 |
| 规则 | 域名、IP 网段或后缀、端口、网络、入站、DSCP 及 `MATCH` 等自包含条件。完整白名单见 [review.go](review.go) |
| DNS | UDP、TCP、TLS、HTTPS、QUIC、`rcode`，支持内存 fake-IP 和显式 IP 的 `hosts`。禁用系统 DNS 上游、`respect-rules`、外部过滤和回退策略 |
| 本机入口 | 可选 `mixed-port` 只绑定 `127.0.0.1` 的 TCP，接收 SOCKS4/5、HTTP 和 CONNECT。与其他应用共享本机网络时须告知本地监听范围，不需要该能力时请省略 |

平台 TUN、路由、接口、UID、外部控制器、附加监听、外部 provider、Geo 数据、证书文件、插件、持久化缓存和自动更新均不由 YAML 接管。可省略 `tun`，或使用 `tun: {enable: false}`。审阅失败时保留原文，让用户决定如何调整。内核不会擅自删除、转换或保存候选字段。

下方内容只用于离线接口验证。`rcode://refused` 不发起公共 DNS 请求，`MATCH,REJECT` 拒绝业务流量。

```yaml
mode: rule
ipv6: false
dns:
  enable: true
  use-system-hosts: false
  enhanced-mode: fake-ip
  nameserver: [rcode://refused]
rules:
  - MATCH,REJECT
```

## 隔离验证

测试只使用临时目录、回环服务器和进程内 gVisor 网络栈。覆盖 SOCKS5 上游保留域名、手动选择、自动回退、连接和命中统计、失败重载、回调撤销、模拟设备 EOF、恢复、双向 TCP/UDP 与 DNS。`net.Pipe` 仅验证描述符收发循环，不会打开实际系统 TUN。真机授权、默认路由、网络切换和 Android ioctl 仍须在相应平台另行验证。

在已准备好 Go 模块缓存、C 编译器和竞态检测器的主机上，从 `mobile/core` 启动独立 shell。以下为 POSIX 示例。

```sh
export GOPATH="$(go env GOPATH)" GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)"
test_home="$(mktemp -d)"
export HOME="$test_home" XDG_CONFIG_HOME="$test_home" NELAN_CONFIG_DIR="$test_home"
export GOWORK=off GOPROXY=off
CGO_ENABLED=0 go test -mod=readonly -tags with_gvisor ./...
CGO_ENABLED=1 go test -race -mod=readonly -tags with_gvisor ./...
CGO_ENABLED=1 go vet -mod=readonly -tags with_gvisor ./...
go mod tidy -diff
```

Windows 使用 PowerShell 设置同名环境变量，同时将 `USERPROFILE` 指向临时目录。Go 1.27.5 单独执行 `go mod verify` 会尝试为本地替换的 `nelan v0.0.0` 查找不存在的 ziphash。若本机已缓存仓库全部依赖，可将两个模块同时列为临时工作区的主模块进行校验，正式构建继续使用 `GOWORK=off`。

```sh
repo="$(cd ../.. && pwd)"
(cd "$test_home" && go work init "$repo" "$repo/mobile/core")
GOWORK="$test_home/go.work" go mod verify
```

Linux 主机可独立编译 C 消费端，实际调用五个导出函数。临时路径作为 JSON 字符串内容传入，须使用不含引号或反斜杠的绝对路径，或先完成 JSON 转义。Windows 主机的 `c-shared` 验证使用 MinGW 目标工具链。

```sh
CGO_ENABLED=1 go build -mod=readonly -tags with_gvisor -buildmode=c-shared -o "$test_home/libnelan.so" ./cmd/nelan
cc -std=c11 -Wall -Werror -Iinclude cmd/nelan/testdata/smoke.c -L"$test_home" -lnelan -o "$test_home/smoke"
LD_LIBRARY_PATH="$test_home" "$test_home/smoke" "$test_home"
```
