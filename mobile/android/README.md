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
| `select` | 提供 `group`、`node`，界面同时传快照的 `base`（配置摘要）与 `selectionID`（本次运行的选择标识）。旧操作不能覆盖后来选择或新会话 |
| `snapshot` | 读取服务、运行摘要、策略组、规则、连接及流量。应用打开或恢复前台时重新查询 |
| `stop` | 可重复调用。先停止内核，再撤销保护回调、恢复自有规则、关闭原始描述符和前台服务 |

- `mode:"vpn"`（默认）和 `mode:"tun"` 都使用 Android 的 `VpnService`。后者明确显示 TUN 由系统 VPN 建立。两者均要求系统授权，取消返回 `permission_cancelled`。不申请常开 VPN，不在重启时静默恢复接管。
- `packageName` 留空时接管全部应用并排除本应用。单应用使用 Android 允许列表，其他应用包括 nelan 都不在列表中。包名无效、不可见、与本应用相同或共享 UID 时拒绝启动，不扩大范围。
- `mode:"root"` 另须用户明确确认并传 `rootConfirmed:true`。独立前台服务必须已拥有有效的 `CAP_NET_ADMIN`、可访问 TUN，并能运行支持 UID 路由的 `/system/bin/ip`。普通安装或仅设备存在 root 工具不足以满足条件。无权限明确失败，不调用 `su`，不回退到系统 VPN。
- root 模式只接管当前 Android 用户的普通应用 UID，排除本应用，或限定一个指定应用。独占非持久 `nelan0`，使用路由表 63991 和优先级 9991、9992。操作前写入私有恢复日志，退出和下次启动只清理与记录完全一致的规则，遇冲突保留现状。系统 DNS 不变，系统解析器及其他用户不在该模式的覆盖承诺内。
- 系统 VPN 使用 `198.18.0.1/30`、MTU 1400、IPv4 默认路由和内核 DNS `198.18.0.2`，每个内核出站套接字同步调用 `VpnService.protect(fd)`。root 模式靠 UID 排除避免回环，另行检查套接字归属。两种方式都不承诺 IPv6 覆盖。

主进程只加载 MyGo。独立 `:vpn` 进程用非导出、同 UID 的绑定服务接收控制请求，串行调用核心。Binder 只传递套接字描述符，32 MiB 封帧限制独立于内核的 YAML 大小限制。启动意图只传一次性标识。系统 VPN 授权撤销、通知断开和服务结束均按会话归属回收。通知关闭后仍可在应用中停止。

运行响应包含 `running`、`state`、`status`、`mode`、`packageName`，快照还提供 `notificationsEnabled`。出现 `interrupted` 时先检查实际状态。如果 `cleanupPending` 为真，先在首页重试断开，待系统资源回收成功后再使用本机或远程出口。确认恢复后使用 `recover` 重新提交已审阅的原文，不能复用旧描述符。

## 模拟验证

```sh
go test -count=1 ./internal/mobile/androidvpn ./mobile/android
go test -tags androidcheck -count=1 -timeout 18m ./mobile/android
go test -tags androidcheck -count=1 -timeout 18m ./mobile/android -args '-android.core=../core'
```

第一条在没有 Android SDK 的主机上也可执行，未安装 NDK 时跳过双架构 JNI 链接测试。第二条需要 Android 工具链，用 `testdata` 中的模拟 C 库和独立 MyGo 宿主构建 APK/AAB，检查合并后的权限、进程、服务和 R8 映射，再运行本地 JVM 测试与 Android Lint。第三条另外用真实核心对两种 ABI 做编译打包检查，`../core` 相对于 Go 测试包目录。测试宿主只有编译检查用途。

以上测试不运行真实 VPN、修改主机或设备网络、连接 ADB 或访问用户身份。物理设备上的后台存活、厂商策略、实际路由与 DNS、双进程交互及断开恢复仍需经授权的设备验证。

## 离线模拟器验证

只使用新建的空白 Android 模拟器，禁用移动网络和 Wi-Fi，启用飞行模式并在模拟器侧限制外部联网。不要使用日常设备、账号或真实订阅。下列构建命令不安装或运行应用。实测环境为 Windows、JDK 17、SDK 36、NDK 29 和 Android 16 x86_64 模拟器。

在仓库根目录通过 PowerShell 7.3 以上版本运行。先设置 `ANDROID_HOME`、`ANDROID_NDK_HOME` 和 `JAVA_HOME`。

```powershell
go run ./mobile/android -arch amd64
./mobile/android/testdata/scope/build.ps1
$env:GOOS = 'android'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '1'
$env:CC = Join-Path $env:ANDROID_NDK_HOME 'toolchains\llvm\prebuilt\windows-x86_64\bin\x86_64-linux-android26-clang.cmd'
go build -mod=readonly -o "$env:TEMP\nelan-loopback" ./mobile/android/testdata/loopback
```

在单独终端操作。ADB 每次显式指定隔离模拟器的序列号，先核对 AVD 名称、`ro.kernel.qemu=1` 与 `airplane_mode_on=1`。测试夹具与 APK 均不写入正式安装包。

1. 在此 AVD 安装调试 APK，把 [fixture.yaml](testdata/loopback/fixture.yaml) 放入下载目录。用系统选择器导入、检查变更、仅保存。该配置只为验证设计，只有测试域名与回环允许通过，其余流量拒绝。不要把它用于日常接管。
2. 依次检查取消系统授权、重新授权和拒绝通知。连接后确认 `tun0` 地址、MTU 和虚拟 DNS。将 `nelan-loopback` 放入该 AVD 的 `/data/local/tmp` 并赋予运行权限。在模拟器 shell 运行 `/data/local/tmp/nelan-loopback -hold 35s`，校验 UDP 与 TCP 查询 `echo.test` 返回同一虚拟 IPv4，两个协议都通过隧道收到回环回包。选项 `-mixed` 则只验证本机 SOCKS 入口。
3. 观察连接详情的入口、命中、代理链和版本。将 Lab 从 DIRECT 切换到 REJECT，新连接应失败。撤销后重测，回包应恢复。退至后台再运行测试。强制停止模拟器中的应用后检查网卡消失，再次打开须提示中断。通过版本历史预览和确认恢复，最后正常断开，检查网卡及混合端口释放。
4. [单应用测试](testdata/scope/Probe.java)的构建脚本输出临时签名的 `one.apk` 和 `two.apk`。使用 ADB 的 `install -t` 分别安装到同一临时 AVD。两者会获得不同的应用 UID。选择 TUN 并勾选「仅接管指定应用」，填写 `nelan.fixture.one`。依次冷启动两个测试应用，预期只有第一个显示 `VERIFIED DNS TCP UDP`。其他应用在此离线环境没有默认网络。断开后改选 `nelan.fixture.two`，再次冷启动，预期结果互换。两者不接收外部地址或流量参数。
5. 空包名不能提交。选择未安装或共享 UID 的应用时，检查接管保持关闭。普通安装包选择 root TUN 时，在确认前按钮禁用，确认后提示缺少权限，不创建接口或监听器。不要为测试申请特权。

该流程验证的是模拟器中的系统 VPN 和单应用隔离。不能据此推断物理设备表现、实际特权路由、公共互联网可达性或 IPv6 覆盖。

### 断线通知

在仓库根目录运行 `go tool mygo build -platform android/amd64 mobile/android/testdata/notice`。将 `mobile/android/testdata/notice/build/android/` 中的调试 APK 仅安装到上述离线模拟器。这个[独立测试应用](testdata/notice/main.go)使用客户端的通知组件，包名为 `top.voemp.nelan.noticecheck`，不加载 VPN 服务，也不会登录组网。

1. 点「模拟一次断线」，拒绝通知权限。应用显示「系统未投递 1」，回调计数为 0。
2. 再次模拟断线并允许通知。下拉系统通知栏，点「检查 A 状态」。确认显示 `收到 2 check`，回调计数为 1。
3. 分别模拟两次断线，依次点「切换到本地直连」和通知正文。确认显示 `收到 3 direct` 和 `收到 4 panel`，总计收到三次回调。
4. 再发一条通知，点「模拟恢复」。检查通知已撤回、回调计数未增加。验证后移除测试应用。

该测试只核对系统交付与动作。真实页面的二次确认、过期提示、保留审阅草稿和恢复前阻断由 `go test ./internal/mobile ./internal/mobile/peers` 验证。
