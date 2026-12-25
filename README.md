<p align="center">
  <img src="docs/banner.png" alt="nelan（匿连）" width="100%">
</p>

# nelan · 匿连

nelan 是一个面向 Windows 与 macOS 的多接入点 aTrust 与 EasyConnect 桌面客户端，使用纯 Go 与 [MyGo](https://github.com/egoist/mygo) 原生界面构建。它基于 [zju-connect](https://github.com/Mythologyli/zju-connect) 的公开协议接口同时维护多个接入点会话，并按网关下发的应用资源执行分流。

## 核心能力

nelan 将多接入点连接、分流控制、覆写导出和运行观测集中在同一桌面窗口内，提供以下能力。

- **双协议多接入点并发管理**。在同一窗口保存并同时连接多个 aTrust 或 EasyConnect 接入点，支持启动自动登录、会话保活、断线自动重连与独立通知开关；登录失败时解析并透传脱敏后的网关具体错误原因与错误码。
- **完整的认证与安全能力**。aTrust 支持网关认证方式自动探测、可选「安全码（SPA）」服务隐身接入、图形点选、图形验证码、短信、TOTP、RADIUS、信任设备与外部浏览器认证；EasyConnect 支持 TCP 隧道与自建 L3 协议栈（含 TCP/UDP DNS）两种模式，内置图形验证码、短信、TOTP 与 `auth/hid` 硬件特征码认证（默认读取本机出口网卡 MAC 与主机名，未绑定时按需弹窗确认申请，也支持折叠区自定义）。
- **按应用资源分流**。按网关下发的应用列表逐项启用或停用分流规则，检测多接入点之间的路由归属冲突并在首页指定目标接入点。
- **统一 SOCKS5 入口与接入点独立端口**。默认监听回环地址 `127.0.0.1:1080`（可在 **设置** 中修改回环地址与端口），保留原始域名用于域名规则匹配，未匹配目标默认拒绝。可在接入点编辑弹窗按需启用该接入点的独立 SOCKS5 端口（默认关闭）：添加接入点时会按接入点顺序从 `1081` 起自动预填端口（避开统一入口端口与已占用端口），也可手动修改；独立端口仅转发该接入点已启用应用资源，便于同时访问内网地址重叠的多个接入点。
- **系统代理接管**。在 Windows 与 macOS 上按需接管系统 HTTP 与 HTTPS CONNECT 代理，命中启用应用的流量进入对应隧道，未命中流量直连，已停用或离线应用不静默回退直连。
- **IPv4 TCP TUN 模式**。基于 `sing-tun` 与 gVisor 用户态协议栈为已启用应用安装 IPv4 路由并转发 TCP 流量，默认 `MTU=1400`，虚拟接口前缀为 `198.18.0.1/30`。
- **Clash 与 Mihomo 覆写生成**。在 **覆写** 页默认生成 JS 覆写脚本，同时提供 YAML 覆写片段与 Mihomo Rule-Provider 规则集，并内置 **路由诊断** 测试任意域名、IP 或端口的命中结果。覆写会按接入点的独立 SOCKS5 端口开关自动生成对应节点：开启独立端口的接入点生成 `nelan-<接入点名称>` 节点并使用其独立端口，未开启的继续走统一入口；当所选接入点全部开启独立端口时，不再生成统一入口节点。规则集只包含匹配条件、不包含出口节点与端口，无法表达多端口分流。
- **分流日志与托盘驻留**。在 **日志** 页记录系统代理、SOCKS5 与 TUN 的 `[分流]` 转发、直连与拦截结果，支持按级别和关键字筛选。Windows 默认使用彩色托盘图标，可在「设置 → 外观」开启「单色托盘图标」，随任务栏深浅自动切换黑白。macOS 关闭主窗口后，nelan 驻留菜单栏并隐藏 Dock 图标，点击菜单栏图标可重新打开窗口。
- **签名自动更新**。使用 MyGo 官方 `mygo.Updater` 执行 Ed25519 + ML-DSA-65（FIPS 204）混合后量子签名校验与 bsdiff 增量更新（混合后量子签名校验适用于通过 `mygo.Updater` 触发的应用内更新），在标题栏与 **设置** 页展示进度并在重启后生效。应用常驻后台时按可配置间隔自动检查更新（失败自动退避重试），可在 **设置** 中独立控制系统通知、托盘新版角标与自动下载更新，并支持稍后提醒或跳过此版本。

## 安装

推荐从 [GitHub Releases](https://github.com/Voemp/nelan/releases/latest) 获取官方预构建安装包，或运行对应平台的一键安装脚本。

### Windows

在 PowerShell 中运行安装脚本，脚本会按 CPU 架构下载安装程序、校验 `SHA256SUMS` 并完成当前用户安装。

```powershell
irm https://github.com/Voemp/nelan/releases/latest/download/install.ps1 | iex
```

你也可以从 Releases 页面手动下载 `nelan-setup-<version>-amd64.exe` 或 `nelan-setup-<version>-arm64.exe`。安装程序默认写入 `%LOCALAPPDATA%\Programs\nelan`，不需要管理员权限，支持后续应用内自动更新。

### macOS

在终端运行安装脚本，脚本会按架构下载更新归档、使用内置公钥校验 Ed25519 签名并安装到 `/Applications` 或 `~/Applications`。

```sh
curl -fsSL https://github.com/Voemp/nelan/releases/latest/download/install.sh | sh
```

你也可以从 Releases 页面手动下载对应架构的 `nelan-<version>-arm64.dmg` 或 `nelan-<version>-amd64.dmg`。

## 快速上手

完成安装后，按以下步骤连接第一个接入点并启用分流。

1. 打开 nelan，在 **首页** 点击 **添加接入点**。
2. 选择协议类型（**aTrust** 或 **EasyConnect**），填写接入点名称与网关地址（支持域名或 IPv4）。
   - **aTrust** 若网关开启服务隐身，请填写网关提供的 **安全码（SPA）**。离开网关地址和安全码所在行、按回车或点击 **检测**，即可读取网关支持的主认证方式和认证域。切换认证方式后，按认证源名称选择对应的域。离线时可以手动输入域标识，或保留 **自动（网关默认）**。自动选择时优先使用该方式下的网关默认域，若不匹配，则使用该方式下第一个非空域。
   - **EasyConnect** 可按需展开 **硬件认证（auth/hid）** 自定义身份信息。
3. 填写凭据并保存，点击该接入点卡片上的 **登录**，按提示完成二次验证或设备绑定确认。
4. 切换到 **应用** 页，核对已下发的应用列表，按需开关单个应用的分流状态。
5. 返回 **首页** 选择流量接入方式。若使用第三方代理客户端（如 Mihomo），保持 **统一入口 (SOCKS5)** 开启，并前往 **覆写** 页复制对应配置。YAML 覆写包含完整的 `proxies` / `rules` 字段，适合作为独立配置或支持追加合并的客户端使用；若客户端（如 Clash Verge Rev）的 YAML 合并覆写会整体覆盖同名列表字段，直接粘贴会替换原订阅节点与规则并导致代理组校验失败，请改用 **JS 脚本**（扩展脚本）导入，它会保留现有节点与规则并追加 nelan 的节点与规则。若需要直接接管本机流量，打开 **系统代理** 或 **TUN 模式**。

## 登录与保活

- **启动时自动登录**。使用账号密码时，请输入密码并勾选「记住登录信息」和「应用启动时自动登录」。macOS 请允许 nelan 访问钥匙串。若保存失败，修复凭据库权限后重新保存。仅勾选自动登录不会保存密码。更换网关、账号或认证域后需要重新输入密码。
- **aTrust 认证方式检测**。填写网关的 HTTPS 主机名和端口，勿粘贴带路径或登录参数的门户链接。如果网关要求 SPA，请先填写安全码。检测失败时按提示核对域名解析、端口、访问权限和 SPA 设置。
- **aTrust 短信**。大陆手机号可直接填写 11 位数字，发送和验证短信时会自动补上 `86-`。已带区号的号码保持原样。其他地区请按网关要求填写。
- **受信任设备**。aTrust 返回 `75500004` 时，按提示填写 5 至 512 个字符的[设备绑定申请理由](https://bbs.sangfor.com.cn/atrustdeveloper/appsdk/android/android_sdk_primary_trust_device_auth.html)。提交后若提示等待审批，请在获批后使用同一接入点重新登录。需要跨重启保留本机身份时，请开启「记住登录信息」。绑定名额已满时，核对并明确选择要解绑的设备，或联系管理员。
- **空闲保活**。aTrust 在没有业务流量时也会定期刷新会话，默认每 60 秒一次，可在「设置 → 健康检查与重连」中调整为 15 至 3600 秒。网关正常更新会话时，已有连接会保持在线，新连接使用更新后的凭据。EasyConnect 每 60 秒独立请求保活，网关返回 404 时停止该请求。保活仍受网关的会话期限、空闲策略和二次验证要求限制。开启「连接断开时自动重连」后，检测到会话过期会尝试重新登录。

## 网络模式与安全约束

使用网络接管功能前，需要了解以下运行约束。

| 模式 | 承载范围 | 互斥关系 | 权限与边界 |
| :--- | :--- | :--- | :--- |
| 统一入口 (SOCKS5) | TCP（保留域名） | 独立运行 | 仅允许绑定回环地址，未匹配目标直接拒绝 |
| 系统代理 | HTTP 与 HTTPS CONNECT | 与 TUN 互斥 | 修改前写入 `system-proxy.json`，发现第三方代理或 PAC 脚本时拒绝接管 |
| TUN 模式 | IPv4 TCP | 与系统代理互斥 | 需要管理员权限，修改前写入 `tun-routes.json`，冲突路由拒绝接管 |

- **记住网络模式**。在「设置 → 网络与代理」开启「记住上次网络模式」后，nelan 会记录成功启用的系统代理或 TUN。下次启动并连上接入点后尝试恢复一次。手动关闭会记为关闭，取消授权后不会反复弹窗。默认不恢复，自动登录需单独开启。
- **同网段冲突**。macOS 会跳过系统临时生成的克隆主机路由。如果本地连接已占用 `10.10.254.0/24` 等目标网段，nelan 会保留原路由并暂停启用。可选择「仅启用其余路由」，本次跳过冲突网段，下次启动不会自动扩大范围。需要访问重叠地址时，可让应用使用对应接入点的 SOCKS5 端口。全部网段冲突时可改用 SOCKS5 或系统代理。
- **非破坏性恢复**。系统代理与 TUN 路由在修改系统配置前会先写入预写式恢复日志，正常退出或异常崩溃重启后自动还原原有系统设置。
- **凭据隔离存储**。配置文件 `config.json` 采用同目录临时文件同步后原子重命名写入，密码与会话凭据统一存入系统凭据库（`mygo.Secrets`）；超过系统凭据库大小限制的会话数据使用主密钥以 AES-256-GCM 加密写入 `<appDir>/secrets`，不写入明文配置。
- **当前限制**。TUN 仅转发 IPv4 TCP，不接管系统 DNS、UDP 或 IPv6。路由范围在启用时确定。连接新接入点或更改应用范围后，如需更新系统路由，请关闭再启用 TUN。网关地址仅接受域名或 IPv4。

### macOS 上启用 TUN

从启动台或 Dock 正常打开 nelan 并连接接入点。开启 TUN 时可在系统弹窗中授权本次连接，无需退出应用或在终端执行 `sudo`。界面、VPN 登录和钥匙串仍在当前用户下运行。只有辅助进程负责创建虚拟网卡和管理本次路由，关闭 TUN 后退出。

如需在重启后复用授权，可按以下步骤操作。

1. 保持 VPN 已连接，选好要启用的应用，关闭 TUN。
2. 打开「设置 → 网络与代理 → 复用 TUN 授权」，点击「安装助手」并按系统提示授权。系统会为当前用户注册按需启动的网络助手。
3. 回到首页开启 TUN。想在下次登录后自动启用，可同时打开「记住上次网络模式」。

授权只对当前用户、相同的应用签名代码和同一组路由生效。更新应用或改变路由范围后，可在设置中点击「更新授权」。旧授权不适用或助手不可用时，仍可单次授权。未启用加固运行时的开发构建和过大的路由范围仅支持单次授权。卸载应用前，请先关闭 TUN 并点击「移除助手」。

### 内网域名与覆写

在「覆写」页输入域名、URL 或 IP 和端口，点击「测试路由」。SOCKS5 和系统代理先按原始域名与端口匹配。未命中时，支持内网解析的接入点会查询其下发的主机记录或 DNS，再用返回的 IPv4 和原端口匹配该接入点的资源。只有已启用的域名规则覆盖的名称、下发的主机名，以及网关自身可注册域下的名称会尝试这一步。网关地址本身、公共后缀和 `.local` 不参与补充解析。

多个接入点都能转发同一域名时，可以按域名和端口指定归属，或使用独立 SOCKS5 端口。独立端口只查询自己的接入点。要使用这项能力，请让代理客户端传递原始域名，例如使用 `socks5h`。nelan 不写入 macOS 的 `/etc/resolver`，也不更改第三方代理的绕过列表。

「整个域名后缀」默认关闭。开启后，`oa.example.com` 等资源可生成覆盖 `example.com` 的规则。同域的公网网站也会进入 nelan，未匹配资源的 SOCKS5 请求会被拒绝。不同代理端口共用同一后缀时，保留各自的原始规则。JS 和 YAML 会优先为受影响的网关添加 `DIRECT` 规则。使用规则集时，请把注释中的网关直连规则放在引用该规则集的规则之前。

## 从源码构建与验证

本地开发需要 Go 1.27.4 或更高版本，MyGo 工具链通过 `go.mod` 中的 `tool` 指令固定版本，不需要额外安装全局 CLI。

### 运行与构建

克隆仓库后，在根目录执行以下命令。

```sh
# 直接运行开发版
go run .

# 为当前平台构建可分发产物（输出至 build/）
go tool mygo build

# 交叉构建指定目标平台
go tool mygo build -platform windows/amd64,windows/arm64
```

在非 Windows 环境构建 Windows 安装程序需要安装 NSIS（例如 `brew install makensis` 或 `apt install nsis`）。无需安装程序时可附加 `-skip-installer`。macOS 代码签名与 `.dmg` 打包需要在 macOS 环境下执行。

替换 Windows 打包图标 `internal/assets/logo_hd.png` 后，执行 `go generate ./internal/assets` 同步生成带留白的 macOS Dock 图标和 `.icns` 文件。

### 测试与静态检查

提交改动前，在仓库根目录运行单元测试、集成测试和静态检查。

```sh
CGO_ENABLED=0 go test -count=1 ./...
go vet -tags e2e . ./internal/desktop ./internal/ui ./tests/...
go tool mygo vet .
go tool mygo vet ./internal/desktop
go tool mygo vet ./internal/ui
go tool mygo vet ./internal/ui/kit
```

运行真实窗口端到端自动化测试时，启用 `e2e` 构建标签。设置 `NELAN_SCREENSHOT_DIR` 可导出测试截图。

```sh
go test -tags e2e -v ./tests/...
```

### 常用环境变量

以下环境变量用于本地调试、测试隔离和发布签名。

| 变量 | 用途 |
| :--- | :--- |
| `NELAN_CONFIG_DIR` | 指定独立的配置与恢复日志目录，用于隔离真实用户配置 |
| `NELAN_DISABLE_AUTO_UPDATE` | 设为 `1` 时跳过自动更新检查（启动、定时与事件触发；手动检查仍可用） |
| `NELAN_SCREENSHOT_DIR` | 运行 `-tags e2e` 测试时导出窗口截图的目标目录 |
| `MYGO_UPDATER_PRIVATE_KEY` | 发布构建时用于签名更新归档与生成增量补丁的 Ed25519 私钥 |
| `MYGO_UPDATER_PRIVATE_KEY_ML_DSA_65` | 发布构建时用于附加 FIPS 204 混合后量子签名的 ML-DSA-65 私钥 |

## 项目结构

单元测试与实现放在同一目录，跨模块测试集中在 `tests/`。

```text
.
├── main.go                 # 进程入口，调用 desktop.Run()
├── mygo.json               # MyGo 应用元数据、许可证与签名更新配置
├── internal/
│   ├── app/                # 核心服务、多接入点会话、路由诊断、网络模式与日志存储
│   ├── assets/             # 图标、字标与图标生成器
│   ├── desktop/            # 窗口配置、托盘、TUN 启动与生命周期
│   │   └── updater/        # 基于官方 mygo.Updater 的应用内更新状态机
│   ├── network/            # 回环 SOCKS5 与 HTTP CONNECT 代理监听
│   │   ├── routing/        # 应用规则编译、目标匹配与多接入点冲突检测
│   │   └── tun/            # sing-tun 虚拟网卡与 gVisor IPv4 TCP 协议栈
│   ├── platform/           # Windows 与 macOS 系统代理及路由管理（含预写恢复日志）
│   ├── store/              # 原子配置持久化与系统密钥库封装
│   ├── ui/                 # MyGo 原生界面与 kit 组件库
│   └── vpn/                # aTrust / EasyConnect 协议适配、认证探测、二次验证、auth/hid 与会话保活
├── tests/
│   ├── e2e/                # 真窗口自动化测试
│   ├── integration/        # 跨模块集成测试与界面截图测试
│   └── testutil/           # 跨测试包共用的辅助函数
└── docs/banner.png         # README 顶部横幅
```

## 许可证与致谢

nelan 采用 [GNU Affero General Public License v3.0](LICENSE) 开源许可。

项目的实现依托或参考了以下开源项目。

- [MyGo](https://github.com/egoist/mygo)，纯 Go 跨平台桌面 GUI 框架与签名更新工具链。
- [zju-connect](https://github.com/Mythologyli/zju-connect)，aTrust / EasyConnect 协议与隧道底层实现。
- [sing-tun](https://github.com/SagerNet/sing-tun)，跨平台 TUN 虚拟网卡实现。
- [gVisor](https://github.com/google/gvisor)，用户态网络协议栈（netstack）。
- [aTrustHub](https://github.com/weigram/aTrustHub)，多接入点管理与按应用分流的产品设计参考。
- [RipperTs/nelan](https://github.com/RipperTs/nelan/tree/8269fac59b09399c19750cb226c4f18d011a4516)，参考并调整了[按需授权助手](https://github.com/RipperTs/nelan/commit/9085dcd85840fc94cc0a041b899d2cb3e9e62ad4)、[网关 DNS 与资源匹配](https://github.com/RipperTs/nelan/commit/374c5b0ee3b87adb269e0e35f3ca82294d569e79)、[克隆路由识别](https://github.com/RipperTs/nelan/commit/d6386b9021ff84d561bf0aba305f054f79d217d3)和[域名后缀覆写](https://github.com/RipperTs/nelan/commit/d7734d49402b9ab714e6c4228c953f1207c7e90b)。

## 社区

欢迎在 [LINUX DO](https://linux.do/) 交流使用体验。提交前请先[搜索已有 Issue](https://github.com/Voemp/nelan/issues?q=is%3Aissue)，相同问题可在原帖补充新线索。

[新建 Issue](https://github.com/Voemp/nelan/issues/new/choose) 时请选择「故障报告」「功能建议」或「使用求助」。每条只讨论一个问题，标题写明场景和现象，例如「Windows 休眠恢复后接入点未自动重连」。

**Issue 公开可见。** 请检查标题、正文、日志和截图，移除账号、密码、验证码、SPA 安全码、Cookie、令牌和设备标识。用 `gateway.example.com`、接入点 A 等代称替换真实网关、内网地址和资源名称。请勿上传完整配置、抓包或凭据文件。
