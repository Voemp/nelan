# Android 接入与本地构建

正式构建在仓库根目录执行，沿用根目录的 `main.go`、`mygo.json` 和固定版本的 MyGo。安装 JDK 17、Android SDK Platform 36、Build Tools 与 NDK（建议 r28 以上）。可用 `ANDROID_HOME`、`ANDROID_NDK_HOME`、`JAVA_HOME` 指定路径。首次 Gradle 构建需能获取依赖。

```sh
go run ./mobile/android -arch arm64
go run ./mobile/android -arch amd64
```

每次构建一个 ABI。产物在 `mobile/android/build/<arch>/android/`。没有配置发布签名时，MyGo 使用调试密钥，不能作为商店发行版。以上命令只编译和检查，不调用 ADB，不安装或启动应用。

## 构建如何连接

1. `mobile/core/cmd/build` 验证 Mihomo 源码，并向临时目录输出 `libnelan.so`、匹配的 `nelan.h` 和许可证。NDK clang 直接链接 JNI，检查 ELF 架构、16 KiB 页对齐、所需符号及动态依赖名。
2. 移动端 Go 入口导入 `nelan/internal/mobile/androidvpn`。MyGo 从依赖图发现 `//mygo:native` 模块，将其 Kotlin 库加入宿主 Gradle 工程，自动合并 Manifest 和 R8 保留规则。模块通过 `NELAN_ANDROID_LIBS` 和 `NELAN_ANDROID_ASSETS` 加入本次构建的库和许可证。无需修改生成的 Gradle 工程。单独运行 `mygo build` 缺少这些输入，请使用上述入口。
3. 打包后检查 APK 和 AAB 中的 `libmygoapp.so`、`libnelan.so`、`libnelan_jni.so`、ABI 和两份许可证。APK 内未压缩的动态库需按 16 KiB 对齐。
4. 修改 Go 的原生接口后，在根目录运行 `go tool mygo native check ./internal/mobile/androidvpn`，一并提交重新生成的 Go 与 Kotlin 绑定。桌面上的该检查不编译 Android Kotlin，仍需运行下方宿主测试。

## 调用与权限

在工作协程调用 `androidvpn.Call(ctx, request)`。每次收发一个 UTF-8 JSON 对象。Go 错误表示请求格式、上下文或桥接失败。JSON 中的 `ok:false`、`error` 和可选的 `code` 表示业务失败。原文由移动端唯一配置管理，服务不落盘另一份 YAML。

| 操作 | 字段及行为 |
| --- | --- |
| `review` | 提供 `yaml` 原文。只在私有服务中预览，返回 `revision`、`groups`、`rules` 等，不请求 VPN 授权 |
| `start`、`recover` | 提供已确认的 `yaml`、`revision`、`mode` 和可选的 `packageName`。核验 SHA-256 和内核预览，按模式取得新的非阻塞描述符 |
| `reload` | 提供 `base`（当前运行摘要）、`yaml`、`revision`。失败保留仍在运行的旧版本。切换接管模式或范围须先断开 |
| `select` | 提供 `group`、`node`，可附 `base` 防止旧界面误操作新版本 |
| `snapshot` | 读取服务、运行摘要、策略组、规则、连接及流量。应用打开或恢复前台时重新查询 |
| `stop` | 可重复调用。先停止内核，再撤销保护回调、恢复自有规则、关闭原始描述符和前台服务 |

- `mode:"vpn"`（默认）和 `mode:"tun"` 都使用 Android 的 `VpnService`。后者明确显示 TUN 由系统 VPN 建立。两者均要求系统授权，取消返回 `permission_cancelled`。不申请常开 VPN，不在重启时静默恢复接管。
- `packageName` 留空时接管全部应用并排除本应用。单应用使用 Android 允许列表，其他应用包括 nelan 都不在列表中。包名无效、不可见、与本应用相同或共享 UID 时拒绝启动，不扩大范围。
- `mode:"root"` 另须用户明确确认并传 `rootConfirmed:true`。独立前台服务必须已拥有有效的 `CAP_NET_ADMIN`、可访问 TUN，并能运行支持 UID 路由的 `/system/bin/ip`。普通安装或仅设备存在 root 工具不足以满足条件。无权限明确失败，不调用 `su`，不回退到系统 VPN。
- root 模式只接管当前 Android 用户的普通应用 UID，排除本应用，或限定一个指定应用。独占非持久 `nelan0`，使用路由表 63991 和优先级 9991、9992。操作前写入私有恢复日志，退出和下次启动只清理与记录完全一致的规则，遇冲突保留现状。系统 DNS 不变，系统解析器及其他用户不在该模式的覆盖承诺内。
- 系统 VPN 使用 `198.18.0.1/30`、MTU 1400、IPv4 默认路由和内核 DNS `198.18.0.2`，每个内核出站套接字同步调用 `VpnService.protect(fd)`。root 模式靠 UID 排除避免回环，另行检查套接字归属。两种方式都不承诺 IPv6 覆盖。

主进程只加载 MyGo。独立 `:vpn` 进程用非导出、同 UID 的绑定服务接收控制请求，串行调用核心。Binder 只传递套接字描述符，32 MiB 封帧限制独立于内核的 YAML 大小限制。启动意图只传一次性标识。系统 VPN 授权撤销、通知断开和服务结束均按会话归属回收。通知关闭后仍可在应用中停止。

运行响应包含 `running`、`state`、`status`、`mode`、`packageName`，快照还提供 `notificationsEnabled`。出现 `interrupted` 时先检查实际状态，清理未完成可重试 `stop`。确认恢复后使用 `recover` 重新提交已审阅的原文，不能复用旧描述符。

## 模拟验证

```sh
go test -count=1 ./internal/mobile/androidvpn ./mobile/android
go test -tags androidcheck -count=1 -timeout 18m ./mobile/android
go test -tags androidcheck -count=1 -timeout 18m ./mobile/android -args -android.core=../core
```

第一条在没有 Android SDK 的主机上也可执行，未安装 NDK 时跳过双架构 JNI 链接测试。第二条需要 Android 工具链，用 `testdata` 中的模拟 C 库和独立 MyGo 宿主构建 APK/AAB，检查合并后的权限、进程、服务和 R8 映射，再运行本地 JVM 测试与 Android Lint。第三条另外用真实核心对两种 ABI 做编译打包检查，`../core` 相对于 Go 测试包目录。测试宿主只有编译检查用途。

测试不运行真实 VPN、修改主机或设备网络、连接 ADB 或访问用户身份。系统授权界面、后台存活、设备厂商策略、实际路由与 DNS、物理设备上两进程交互及断开恢复仍需经授权的设备验证。
