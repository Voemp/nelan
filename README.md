<p align="center">
  <img src="docs/banner.png" alt="nelan（匿连）" width="100%">
</p>

# nelan · 匿连

nelan 是面向 Windows 与 macOS 的多接入点 aTrust 与 EasyConnect 桌面客户端，使用纯 Go 与 [MyGo](https://github.com/egoist/mygo) 原生界面构建。它基于 [zju-connect](https://github.com/Mythologyli/zju-connect) 的公开协议接口同时维护多个接入点会话，并按网关下发的应用资源分流流量。

## 界面

[![nelan 界面截图](docs/ui.png)](docs/ui.png)

## 功能

- 在同一窗口保存并同时连接多个 aTrust 或 EasyConnect 接入点。支持启动自动登录、会话保活和断开后自动重连，断开通知与更新通知分别控制。
- 按网关下发的应用资源逐项启用或停用分流规则。多个接入点匹配同一目标时，首页会提示冲突并允许指定归属接入点。
- 接入点可配置可选的 SSH 跳板（出站）：先通过当前接入点的 VPN 隧道连接内网 SSH 主机，再由 SSH 主机访问指定网段、IP 或端口的 TCP 目标（如仅开放 22 端口时访问 Redis 6379），便于 Clash 等客户端按 CIDR 将整段目标交给 nelan。
- 统一入口 (SOCKS5) 默认监听 `127.0.0.1:1080`，可在设置中修改回环地址和端口。入口保留原始域名供规则匹配，未匹配目标直接拒绝。接入点可单独开启独立 SOCKS5 端口，默认关闭，新增时按顺序从 1081 起预填并可手动修改。独立 SOCKS5 端口只转发该接入点已启用的应用，便于同时访问地址重叠的内网。
- 系统代理接管 HTTP 与 HTTPS CONNECT。匹配启用应用的流量进入隧道，未匹配流量直连，已停用或离线应用不会改为直连。TUN 模式基于 `sing-tun` 与 gVisor 用户态协议栈转发 IPv4 TCP，MTU 为 1400，接口前缀为 `198.18.0.1/30`。两种模式互斥。
- 覆写页生成 Clash 与 Mihomo 的 JS 脚本、YAML 覆写片段和 Rule-Provider 规则集，并按接入点的独立 SOCKS5 端口开关生成 `nelan-<接入点名称>` 节点；接入点配置的 SSH 跳板目标也会纳入规则。路由诊断测试域名、IP 或端口的命中结果。规则集只包含匹配条件，不包含节点和端口。
- 日志页按级别和关键字筛选系统代理、SOCKS5 与 TUN 的转发、直连和拦截记录。Windows 托盘图标可切换为随任务栏深浅变色的单色图标。macOS 关闭窗口后驻留菜单栏。应用内更新由 `mygo.Updater` 校验 Ed25519 与 ML-DSA-65（FIPS 204）混合签名，并支持 bsdiff 增量更新。设置页可控制检查间隔、通知、托盘角标和自动下载。

## 各协议支持情况

目前支持 aTrust 与 EasyConnect。两种协议共用同一套多接入点、应用分流、SOCKS5、系统代理和 TUN 功能，登录和验证方式的差异如下。

### aTrust

| 功能 | 支持情况 | 使用说明 |
| :--- | :--- | :--- |
| 账号密码登录 | ✅ | 自动探测网关支持的主认证方式和认证域。网关要求修改初始密码、过期密码或同时修改账号名时，可在登录弹窗中完成。 |
| 短信登录 | ✅ | 主认证方式为手机号。11 位大陆手机号自动补 `86-` 前缀，已带区号的号码保持原样，其他地区按网关要求填写。 |
| 短信二次验证 | ✅ | 支持普通短信和自定义短信。网关允许时，可勾选「信任此设备，短时间内免二次验证」。 |
| 字符图片验证码 | ✅ | 登录弹窗显示图片，输入其中的字符。 |
| 图形点选验证码 | ✅ | 按网关要求的顺序点击图片中的目标位置，可撤销或重选。 |
| TOTP 动态口令 | ✅ | 按网关提示输入动态口令。 |
| RADIUS 与自定义令牌 | ✅ | 按网关提示输入令牌码或 RADIUS 口令。 |
| 受信任设备 | ✅ | 网关返回 `75500004` 时，按弹窗填写 5 至 512 个字符的[申请理由](https://bbs.sangfor.com.cn/atrustdeveloper/appsdk/android/android_sdk_primary_trust_device_auth.html)。提交后等待管理员审批，获批后用同一接入点重新登录。绑定名额已满时按提示选择要解绑的设备。跨重启保留设备身份需开启「记住登录信息」。 |
| 安全码（SPA） | ✅ | 网关开启服务隐身时，在接入点中填写安全码。安全码保存在系统凭据库，可在接入点设置中清除。 |
| 浏览器认证（CAS 与 OAuth2） | ✅ | 网关提供 CAS 或 OAuth2 入口时，在打开的浏览器页面完成认证，再粘贴回调地址。 |
| 断线自动重连 | ✅ | 由「连接断开时自动重连」控制。重新登录需要密码时，请先勾选「记住登录信息」；需要手动输入的验证码会在弹窗中提示。 |
| 手动选择二次验证方式 | ❌ | 不提供选择界面，按网关返回的顺序进入第一个可识别的验证方式。 |
| TOTP 首次绑定 | ❌ | 请先在网关或官方客户端完成绑定。 |
| 客户端证书与 U-Key 登录 | ❌ | 当前支持的主认证方式为密码、短信、CAS 和 OAuth2。 |
| 扫码登录、企业微信、钉钉、飞书等第三方登录 | ❌ | 只支持上表中的 CAS 与 OAuth2 浏览器认证。 |

### EasyConnect

| 功能 | 支持情况 | 使用说明 |
| :--- | :--- | :--- |
| 账号密码登录 | ✅ | 网关要求修改初始密码或过期密码时，可在登录弹窗中修改，也可前往网关门户处理。 |
| 字符图片验证码 | ✅ | 登录弹窗显示图片，输入其中的字符。 |
| 短信二次验证 | ✅ | 密码登录后按网关提示输入短信验证码。 |
| TOTP 动态口令 | ✅ | 输入已绑定账号的动态口令。 |
| 硬件特征码认证（auth/hid） | ✅ | 默认读取本机出口网卡的 MAC 地址与主机名，可在接入点的「硬件认证」折叠区自定义。设备未绑定时先弹窗确认再提交绑定申请，勾选「未绑定时自动提交绑定申请（需管理员审批）」后不再确认。 |
| TCP 隧道与 L3 协议栈 | ✅ | 网关支持 TCP 隧道时使用 TCP 隧道，否则使用内置 L3 协议栈。L3 协议栈转发 IPv4 TCP，DNS 查询支持 TCP 与 UDP。 |
| 断线自动重连 | ✅ | 由「连接断开时自动重连」控制。重新登录需要密码时，请先勾选「记住登录信息」；需要手动输入的验证码会在弹窗中提示。 |
| TOTP 首次绑定 | ❌ | 请先在网关或官方客户端完成绑定。 |
| 客户端证书认证 | ❌ | 网关要求证书认证时无法登录。 |
| 图片点选、手机号短信登录、扫码或第三方登录 | ❌ | 需要这些入口的网关无法使用。 |

## 操作系统兼容性

| 操作系统 | 支持版本 | 架构 |
| :--- | :--- | :--- |
| macOS | 13.0（Ventura）或更高版本 | Apple Silicon、Intel |
| Windows | Windows 10 或更高版本 | x64、ARM64 |

目前只提供 Windows 与 macOS 桌面版，不提供 Linux 版本。TUN 模式需要管理员权限。Windows 在启用时弹出管理员授权窗口，macOS 可在启用时单次授权或安装网络助手复用授权。SOCKS5、接入点管理和覆写功能不需要管理员权限。

## 安装

推荐从 [GitHub Releases](https://github.com/Voemp/nelan/releases/latest) 获取预构建安装包。

### Windows

从 Releases 下载 `nelan-setup-<version>-amd64.exe` 或 `nelan-setup-<version>-arm64.exe`。在「选择安装位置」页输入路径，或点击「浏览」选择文件夹。默认安装到 `%LOCALAPPDATA%\Programs\nelan`，重新安装时会预填上次的位置。

请选择当前用户可写的专用目录，无需管理员权限。选择已有文件的上级目录时，向导会显示实际使用的 `nelan` 子目录。卸载会移除整个安装目录，请勿在其中存放其他文件。应用内更新沿用原位置。

也可在 PowerShell 中运行以下命令。新版脚本按 CPU 架构下载安装程序，校验 `SHA256SUMS` 后打开同一向导。已发布的 v0.3.7 脚本仍为静默安装，该版本请直接运行 `.exe` 选择路径。

```powershell
irm https://github.com/Voemp/nelan/releases/latest/download/install.ps1 | iex
```

无人值守安装可先设置 `$env:NELAN_SILENT = '1'`，脚本会沿用原安装目录，首次安装使用默认位置。直接运行安装程序时，可用 `/S /D=D:\Apps\nelan` 指定静默安装路径。`/D=` 须放在最后，路径含空格也不加引号。

### macOS

在终端中运行安装脚本。脚本按架构下载更新归档，校验 Ed25519 签名，并安装到 `/Applications` 或 `~/Applications`。

```sh
curl -fsSL https://github.com/Voemp/nelan/releases/latest/download/install.sh | sh
```

也可从 Releases 手动下载 `nelan-<version>-arm64.dmg` 或 `nelan-<version>-amd64.dmg`。

如需自选位置，可将磁盘映像中的 `nelan.app` 拖到目标文件夹。使用脚本时可将上方命令末尾的 `| sh` 改为 `| NELAN_INSTALL_DIR="$HOME/Apps" sh`。再次用脚本安装时请指定同一文件夹。

## 快速上手

1. 打开 nelan，在首页点击「添加接入点」。
2. 选择 aTrust 或 EasyConnect，填写接入点名称和网关地址。网关地址只接受域名或 IPv4。aTrust 网关开启服务隐身时先填写安全码，离开网关地址行或点击「检测」后，选择网关返回的认证方式和认证域。EasyConnect 可按需展开「硬件认证（auth/hid）」自定义设备 MAC 和主机名。
3. 填写凭据并保存，点击接入点卡片上的「登录」，按弹窗完成二次验证、设备绑定或密码修改。
4. 在「应用」页核对网关下发的应用列表，按需开关单个应用的分流。
5. 回到首页选择流量入口。使用第三方代理客户端时，保持「统一入口 (SOCKS5)」开启，并在「覆写」页复制对应配置。需要接管本机流量时，开启「系统代理」或「TUN 模式」。

覆写页默认提供 JS 脚本。YAML 覆写包含完整的 `proxies` 与 `rules` 字段，适合作为独立配置或支持追加合并的客户端使用。部分客户端（例如 Clash Verge Rev）的 YAML 合并覆写会整体覆盖同名列表字段，直接粘贴会替换原订阅节点与规则并导致代理组校验失败，这种情况请改用 JS 脚本导入。JS 脚本会保留现有节点与规则，并追加 nelan 的节点和规则。

覆写会按接入点的独立 SOCKS5 端口开关生成节点。开启独立 SOCKS5 端口的接入点使用 `nelan-<接入点名称>` 节点和独立端口，未开启的走统一入口；所选接入点全部开启独立 SOCKS5 端口时不生成统一入口节点。使用规则集时，请把注释中的网关直连规则放在引用该规则集的规则之前。

## 登录与保活

- 启动自动登录。使用账号密码时，填写密码并勾选「记住登录信息」和「应用启动时自动登录」。仅勾选自动登录不会保存密码。macOS 保存凭据时会请求访问钥匙串；保存失败时先修复钥匙串权限再重试。更换网关、账号或认证域后需要重新输入密码。
- 认证域。aTrust 点击「检测」后读取网关支持的主认证方式和认证域。离线时可手动输入域标识，或保留「自动（网关默认）」。
- TCP 隧道兼容模式（仅 aTrust，默认关闭）。如果日志显示 `prefers L3 tunnel`，且网关也支持 TCP 隧道，可在编辑接入点时勾选此项，保存并重新连接。该选项对这个接入点中已启用且匹配的 L3 优先资源生效。仅支持 L3 的网关仍可能拒绝连接。连接失败时不会回退到直连。
- 空闲保活。aTrust 默认每 60 秒刷新一次会话，可在「设置」的「健康检查与重连」中调整为 15 至 3600 秒。续期成功时已有连接保持在线，新连接使用更新后的会话。EasyConnect 每 60 秒独立保活。保活仍受网关的会话期限、空闲策略和二次验证要求限制。开启「连接断开时自动重连」后，检测到会话过期会重新登录，需要手动验证的步骤会在弹窗中提示。

## 网络模式与安全约束

| 模式 | 范围 | 互斥关系 | 权限与限制 |
| :--- | :--- | :--- | :--- |
| 统一入口 (SOCKS5) | TCP，保留域名 | 独立运行 | 仅允许绑定回环地址，未匹配目标直接拒绝 |
| 系统代理 | HTTP 与 HTTPS CONNECT | 与 TUN 互斥 | 写入恢复日志；发现第三方代理或 PAC 脚本时拒绝接管 |
| TUN 模式 | IPv4 TCP | 与系统代理互斥 | 需要管理员权限；写入恢复日志；冲突路由拒绝接管 |

- 记住上次网络模式。在「设置」的「网络与代理」开启「记住上次网络模式」后，nelan 记录成功启用的系统代理或 TUN，并在下次启动连接接入点后恢复一次。手动关闭会记为关闭，取消授权后不会重复弹窗。该开关默认关闭，启动自动登录需要单独开启。
- 路由冲突。本地连接已占用 `10.10.254.0/24` 等目标网段时，nelan 保留原路由并暂停启用。可在首页选择「仅启用其余路由」，本次跳过冲突网段，下次启动不会自动扩大范围。全部网段冲突时请改用 SOCKS5 或系统代理。macOS 会跳过系统临时生成的克隆主机路由。
- 恢复与凭据。系统代理和 TUN 路由在修改前先写入预写式恢复日志（`system-proxy.json` 与 `tun-routes.json`），正常退出或异常崩溃重启后自动还原原有设置。`config.json` 通过同目录临时文件同步后原子重命名写入。密码与会话凭据存入系统凭据库；超过系统凭据库大小限制的会话数据使用 AES-256-GCM 加密后写入 `<appDir>/secrets`。
- 当前限制。TUN 只转发 IPv4 TCP，不接管系统 DNS、UDP 或 IPv6。路由范围在启用时确定。连接新接入点或更改应用范围后，需要关闭并重新启用 TUN 才会更新路由。

### 内网域名与覆写

在「覆写」页输入域名、URL 或 IP 和端口，点击「测试路由」。SOCKS5 和系统代理先按原始域名与端口匹配。未命中时，支持内网解析的接入点会查询网关下发的主机记录或 DNS，再用返回的 IPv4 和原端口匹配该接入点的资源。只有已启用域名规则覆盖的名称、网关下发的主机名，以及网关自身可注册域下的名称会参与补充解析。网关地址、公共后缀和 `.local` 不参与。

多个接入点都能转发同一域名时，可按域名和端口指定归属，或让代理客户端使用对应接入点的独立 SOCKS5 端口。独立 SOCKS5 端口只查询自己的接入点。代理客户端需要传递原始域名，例如使用 `socks5h`。nelan 不写入 macOS 的 `/etc/resolver`，也不修改第三方代理的绕过列表。

「整个域名后缀」默认关闭。开启后，`oa.example.com` 等资源可生成覆盖 `example.com` 的规则，同域的公网网站也会进入 nelan，未匹配资源的 SOCKS5 请求会被拒绝。不同代理端口共用同一后缀时保留各自的原始规则。JS 和 YAML 会为受影响的网关优先添加 `DIRECT` 规则。

### SSH 跳板（出站）

如果接入点只允许访问内网服务器的 SSH 端口，而目标服务（例如 Redis `6379`）未在网关资源中开放，可以在「编辑接入点」的「SSH 跳板（出站）」中配置一层 SSH 跳板：

- 填写 SSH 主机地址、端口（默认 `22`）、用户名与密码或私钥文件（`~/.ssh/id_ed25519` 等路径；加密私钥口令与密码共用输入框）。SSH 密码保存在系统凭据库，不写入 `config.json`。
- 在「允许的目标」中填写需要经跳板访问的目标，支持 `IP`、`CIDR` 和域名，可用 `:端口` 或 `:起始端口-结束端口` 限制端口；多个目标用逗号或换行分隔。例如仅开放 SSH 的服务器上访问 `192.168.1.123:6379` 时填写 `192.168.1.123:6379`，需要整段接管时填写 `192.168.1.0/24`。
- 这些目标会作为该接入点的额外 TCP 路由参与匹配、路由诊断、TUN 路由与覆写生成。SSH 主机本身必须位于同一接入点已启用的网关资源范围内。命中目标时，nelan 先通过当前 VPN 隧道连接 SSH 主机，再以 SSH `direct-tcpip` 通道连接目标，并复用已建立的 SSH 连接。
- 可在「主机指纹」中固定 `SHA256:...` 指纹；留空时首次连接会接受主机密钥并在日志中记录指纹。SSH 跳板仅转发 TCP。

### macOS 上启用 TUN

从启动台或 Dock 正常打开 nelan 并连接接入点，开启 TUN 时在系统弹窗中授权本次连接。界面、VPN 登录和钥匙串仍在当前用户下运行。辅助进程只创建虚拟网卡并管理本次路由，关闭 TUN 后退出。

如需重启后复用授权，先保持 VPN 已连接并关闭 TUN，在「设置」的「网络与代理」中找到「复用 TUN 授权」，点击「安装助手」并按系统提示授权。完成后回到首页开启 TUN。想在下次登录后自动启用，可同时开启「记住上次网络模式」。

授权只对当前用户、相同的应用签名代码和同一组路由生效。更新应用或改变路由范围后，可在设置中点击「更新授权」。旧授权不适用或助手不可用时仍可单次授权。未启用加固运行时的开发构建和过大的路由范围只支持单次授权。卸载应用前请先关闭 TUN 并点击「移除助手」。

## 从源码构建与验证

本地开发需要 Go 1.27.5 或更高版本。MyGo 工具链通过 `go.mod` 的 `tool` 指令固定版本，不需要额外安装全局命令行工具。

### 运行与构建

```sh
# 直接运行开发版
go run .

# 为当前平台构建可分发产物，输出到 build/
go tool mygo build

# 交叉构建 Windows 平台
go tool mygo build -platform windows/amd64,windows/arm64

# 为 MyGo 生成的 install.ps1 启用目录选择并同步 SHA256SUMS
pwsh -NoProfile -File scripts/windows/prepare-install.ps1
pwsh -NoProfile -File scripts/windows/test-install.ps1
```

在非 Windows 环境构建 Windows 安装程序需要安装 NSIS，例如 `brew install makensis` 或 `apt install nsis`。不需要安装程序时可加 `-skip-installer`。macOS 代码签名与 `.dmg` 打包需要在 macOS 环境中执行。

替换 `internal/assets/logo_hd.png` 后运行 `go generate ./internal/assets`，会同步生成带留白的 macOS Dock 图标和 `.icns` 文件。

### 测试与静态检查

项目使用 SagerNet 的 `sing-tun`。`zju-connect` 仍通过旧模块路径查询默认网卡，`go.mod` 将该路径映射到 `internal/network/tun/zjucompat`。这个兼容层是独立的 Go 模块，测试时需要显式指定。

提交改动前在仓库根目录运行：

```sh
CGO_ENABLED=0 go test -count=1 ./... github.com/mythologyli/sing-tun
go vet -tags e2e . ./internal/desktop ./internal/ui ./tests/...
go tool mygo vet .
go tool mygo vet ./internal/desktop
go tool mygo vet ./internal/ui
go tool mygo vet ./internal/ui/kit
```

真实窗口端到端测试需要启用 `e2e` 构建标签。设置 `NELAN_SCREENSHOT_DIR` 可导出测试截图。

```sh
go test -tags e2e -v ./tests/...
```

### 常用环境变量

| 变量 | 用途 |
| :--- | :--- |
| `NELAN_CONFIG_DIR` | 指定独立的配置与恢复日志目录，用于隔离真实用户配置 |
| `NELAN_DISABLE_AUTO_UPDATE` | 设为 `1` 时跳过启动、定时和事件触发的自动更新检查，手动检查仍可用 |
| `NELAN_SCREENSHOT_DIR` | 运行 `-tags e2e` 测试时导出窗口截图的目标目录 |
| `MYGO_UPDATER_PRIVATE_KEY` | 发布构建时签名更新归档与生成增量补丁的 Ed25519 私钥 |
| `MYGO_UPDATER_PRIVATE_KEY_ML_DSA_65` | 发布构建时附加 FIPS 204 混合后量子签名的 ML-DSA-65 私钥 |

## 项目结构

单元测试与实现放在同一目录，跨模块测试集中在 `tests/`。

```text
.
├── main.go                 # 进程入口，调用 desktop.Run()
├── mygo.json               # MyGo 应用元数据、许可证与签名更新配置
├── internal/
│   ├── app/                # 核心服务、多接入点会话、路由诊断、网络模式与日志
│   ├── assets/             # 图标、字标与图标生成器
│   ├── desktop/            # 窗口、托盘、TUN 启动与生命周期
│   │   └── updater/        # 基于 mygo.Updater 的应用内更新状态机
│   ├── network/            # 回环 SOCKS5 与 HTTP CONNECT 代理
│   │   ├── routing/        # 规则编译、目标匹配、冲突检测与覆写生成
│   │   └── tun/            # sing-tun 虚拟网卡与 gVisor IPv4 TCP 协议栈
│   ├── platform/           # Windows 与 macOS 系统代理和路由管理
│   ├── store/              # 原子配置持久化与系统凭据库封装
│   ├── ui/                 # MyGo 原生界面与 kit 组件库
│   └── vpn/                # aTrust 与 EasyConnect 协议适配、认证和保活
├── tests/
│   ├── e2e/                # 真窗口自动化测试
│   ├── integration/        # 跨模块集成测试与界面截图测试
│   └── testutil/           # 跨测试包共用的辅助函数
└── docs/
    ├── banner.png          # README 顶部横幅
    └── ui.png              # 界面拼图：首页、应用、覆写与设置
```

## 许可证与致谢

nelan 采用 [GNU Affero General Public License v3.0](LICENSE) 开源许可。

项目使用或参考了以下开源项目：

- [MyGo](https://github.com/egoist/mygo)，纯 Go 跨平台桌面图形界面框架与签名更新工具链。
- [zju-connect](https://github.com/Mythologyli/zju-connect)，aTrust 与 EasyConnect 协议及隧道底层实现。
- [sing-tun](https://github.com/SagerNet/sing-tun)，跨平台 TUN 虚拟网卡实现。
- [gVisor](https://github.com/google/gvisor)，用户态网络协议栈。
- [aTrustHub](https://github.com/weigram/aTrustHub)，多接入点管理与按应用分流的产品设计参考。
- [RipperTs/nelan](https://github.com/RipperTs/nelan/tree/8269fac59b09399c19750cb226c4f18d011a4516)，参考并调整了[按需授权助手](https://github.com/RipperTs/nelan/commit/9085dcd85840fc94cc0a041b899d2cb3e9e62ad4)、[网关 DNS 与资源匹配](https://github.com/RipperTs/nelan/commit/374c5b0ee3b87adb269e0e35f3ca82294d569e79)、[克隆路由识别](https://github.com/RipperTs/nelan/commit/d6386b9021ff84d561bf0aba305f054f79d217d3)和[域名后缀覆写](https://github.com/RipperTs/nelan/commit/d7734d49402b9ab714e6c4228c953f1207c7e90b)。

## 社区

欢迎在 [LINUX DO](https://linux.do/) 交流使用体验。提交前请先[搜索已有 Issue](https://github.com/Voemp/nelan/issues?q=is%3Aissue)，相同问题可在原帖补充新线索。

[新建 Issue](https://github.com/Voemp/nelan/issues/new/choose) 时请选择「故障报告」「功能建议」或「使用求助」，每条只讨论一个问题，标题写明场景和现象，例如「Windows 休眠恢复后接入点未自动重连」。

> Issue 公开可见。请检查标题、正文、日志和截图，移除账号、密码、验证码、SPA 安全码、Cookie、令牌和设备标识。用 `gateway.example.com`、接入点 A 等代称替换真实网关、内网地址和资源名称。请勿上传完整配置、抓包或凭据文件。
