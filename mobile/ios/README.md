# nelan 的 iOS 系统隧道

宿主通过 `nelan/internal/mobile/iosvpn` 注册 MyGo 插件。系统许可由 `NETunnelProviderManager` 管理。只有 `PacketTunnel.appex` 链接 `libnelan.a`，并且只在 iOS 调用 `startTunnel` 时启动内核。扩展使用公开的 [Packet Tunnel API](https://developer.apple.com/documentation/networkextension/nepackettunnelprovider) 读写 IPv4 包。

## 构建和签名

在装有 Xcode、Go 和本项目依赖的 Mac 上，从仓库根目录执行。脚本只构建并检查本地产物，不会安装应用或发布。

```sh
mobile/ios/tests/run.sh
mobile/ios/build.sh --simulator
mobile/ios/build.sh
```

根目录 `mygo.json` 的 `ios.extensions` 需包含 `{"path":"build/PacketTunnel.appex"}`。构建参数来自同一文件，包含宿主标识、版本、`ios.buildNumber`（默认取版本号）和 `ios.minimumSystemVersion`（默认 17.0）。在真机上，两份签名必须来自同一团队，使用同一张证书和各自的描述文件。两个 App ID 都要开启 [Network Extensions 的 Packet Tunnel 能力](https://developer.apple.com/documentation/xcode/configuring-network-extensions)，并加入相同的 [App Group](https://developer.apple.com/documentation/xcode/configuring-app-groups)。

| 项目 | 正式标识 |
| --- | --- |
| 宿主 | `top.voemp.nelan` |
| 扩展 | `top.voemp.nelan.PacketTunnel` |
| App Group | `group.top.voemp.nelan` |

1. 脚本选择真机 arm64 或与 MyGo 一致的模拟器架构，调用 `mobile/core` 的构建命令，然后用 Xcode 生成未签名的扩展，并放入内核许可证。加 `--extension-only` 可只完成这一步。
2. MyGo 从宿主导入的 Go 包发现插件，将扩展嵌入 `PlugIns/`，先签扩展再签宿主。用 `ios.distribution` 选择分发方式。若需指定本机已安装的描述文件，可分别设置 `ios.provisioningProfile` 与对应的 `ios.extensions[].provisioningProfile`。不要提交证书、密钥或描述文件。
3. 脚本重新检查产物的标识、版本、入口类及架构。真机签名包还会检查两份签名均含 `packet-tunnel-provider` 和对应的 App Group。[描述文件与签名中的权限](https://developer.apple.com/documentation/technotes/tn3125-inside-code-signing-provisioning-profiles) 可能不同。模拟器和 `ios.distribution: "unsigned"` 只能用于构建检查。

使用 `mygo dev` 前先按目标设备构建扩展。MyGo 开发宿主会加 `.dev`，扩展标识随之变为 `top.voemp.nelan.dev.PacketTunnel`，两份开发描述文件也要加入 `group.top.voemp.nelan.dev`。切换模拟器和真机后应重新构建扩展，两者共用暂存路径。

## 调用约定

在工作协程中调用 `iosvpn.Call(ctx, request) (string, error)`。传输失败或取消等待返回 Go 错误。业务失败返回 JSON，`ok` 为 `false`，`error` 为可显示的原因。首次授权应留足时间。主界面回到前台或调用结果不确定时，先取一次 `snapshot`。

| op | 输入 | 行为 |
| --- | --- | --- |
| `review` | `yaml` | 不触发授权。已有授权时通过 [provider 消息](https://developer.apple.com/documentation/networkextension/netunnelprovidersession/sendprovidermessage(_:responsehandler:)) 预检。若返回 `review_unavailable`，由宿主用 `profile.Parse` 做本地预览并提示连接前仍需内核校验。 |
| `start` | `yaml`、`revision` | 用户确认后创建或启用本应用的 VPN 配置。扩展补入 `mode=packet` 和私有缓存目录。内核校验通过、系统完成设置且版本匹配后才报告连接成功。 |
| `reload` | `yaml`、`revision`、`base` | 仅从当前版本切换。内核拒绝时检查旧版本仍旧在运行。回执丢失时查询实际状态，避免重复应用。 |
| `select` | `group`、`node`，可选 `base`、`selectionID` | 切换手动策略组。界面同时传入运行版本和选择标识，防止过期操作。 |
| `snapshot` | 无 | 重新读取系统配置。已连接时再查询内核的 `revision`、`selectionID`、分组、规则、连接和计数。 |
| `stop` | 无 | 请求系统停用当前隧道并等待断开，保留授权。 |
| `revoke` | 无 | 停止后移除本应用拥有的 VPN 配置。遇到归属不明或重复的配置会拒绝操作。 |

`revision` 是原始 UTF-8 YAML 的小写十六进制 SHA-256。换行、空白、Unicode 编码均不能改变。单份上限为 2 MiB。`base` 指向操作前的运行版本。连接成功后透传内核的 `groups`、`rules`、`connections`、`uploadTotal`、`downloadTotal` 等字段，额外提供 `state`、`status` 与 `mode`。

切换节点时，从同一份运行快照取 `revision` 作为 `base`，并原样传入 `selectionID`。撤销时使用切换成功后返回的新标识。即使 YAML 和选中节点都已恢复原样，内核仍会拒绝旧标识，保留当前选择。遇到过期操作应刷新快照，让用户重新选择。为兼容旧调用方，`select` 允许省略任一字段。传入时两者都必须是非空字符串，宿主和扩展都会校验。

## 安全边界与验证

- 每次请求单独生成随机密钥，通过系统 IPC 传递短期票据。App Group 缓存只含阶段标记和使用 AES-GCM 保护的临时消息。消息受[完整文件保护](https://developer.apple.com/documentation/foundation/nsdata/writingoptions/completefileprotection)，读取后删除。请求和响应使用不同的认证数据。系统 VPN 偏好中仅记录扩展归属。没有本次票据时，从系统设置直接启动或自动重启会失败，需要回到应用重新确认。
- IPv4 接口为 `198.18.0.1/30`，MTU 为 1400，包含默认 IPv4 路由。进程内隧道端点标记为回环地址，虚拟 DNS 单独使用 `198.18.0.2`。内核处理 TCP 和 UDP。IPv6 不在本次范围内，更具体的系统路由和绑定到特定接口的流量仍可能[绕过默认路由](https://developer.apple.com/documentation/networkextension/routing-your-vpn-network-traffic)。内核策略丢包、非法帧和重载暂停不会让后续包停止转发。系统停止、撤权、数据通道关闭或无法确认运行版本时，扩展结束会话。
- `tests/run.sh` 使用 iPhoneOS SDK 分别检查锁定的 MyGo 宿主与扩展源码。随后在本机运行临时文件、协议、回退与收发测试，最后链接真正的本机 Go 静态库，验证节点切换、撤销和旧请求被拒绝，使用内存 DNS 查询验证双向收发和停止。测试不写系统路由、不安装 VPN 配置、不连接外部 DNS。
- 仍需在有授权的 iPhone 或 iPad 上验证拒绝与接受授权、系统设置撤权、锁屏、切换网络、扩展被系统终止、两端签名权限以及真实流量范围。验证前不要把编译成功或模拟器结果视作真机接管成功。
