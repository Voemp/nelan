<p align="center">
  <img src="docs/banner.png" alt="nelan（匿连）" width="100%">
</p>

# nelan · 匿连

nelan 用 Go 和 [MyGo](https://github.com/egoist/mygo) 原生界面管理 Mihomo 配置、检查实际连接和分流结果，也能通过已授权的另一台设备访问网络。桌面端保留了基于 [zju-connect](https://github.com/Mythologyli/zju-connect) 的 aTrust 与 EasyConnect 安全接入，可以独立使用。

本文介绍开发分支。已发布安装包的功能以对应版本说明为准。各平台已验证的范围和仍需实机核对的项目见[验收清单](docs/acceptance.md)。

## 第一次使用

| 入口 | 操作 | 确认前请核对 |
| --- | --- | --- |
| 粘贴机场订阅 | 选择使用完整配置或只取节点。纯节点可从新手模板开始。后续更新先生成候选 | 混合端口、默认分流、可选线路、重名和手工改动。保留原有组成员顺序 |
| 导入已有 YAML | 选择本机文件，查看原文差异、引用、监听与系统影响，通过校验后应用 | 外部依赖、内核自主更新的资源、TUN 和可能对局域网开放的入口 |
| 使用另一台设备 | 在「设备」登录 Tailscale。主机开启共享并授权该终端，终端选择主机和确认接管范围 | 终端可不持有主机配置。共享出口、安全接入、诊断详情、下载配置分别授权 |

只使用 aTrust 或 EasyConnect 时，点首次启动页的「安全接入」，或在「设置 → 扩展与隐私」启用。原有接入点仍可直接登录。网关资源要加入 Mihomo 分流时，在安全接入页单独预览和确认。

## 桌面工作区

| 页面 | 可以做什么 |
| --- | --- |
| 首页 | 查看内核与实际接管状态、最近 60 秒速率、拓扑和最近连接。内核运行时可以同时关闭系统代理和 TUN |
| 代理 | 按文件顺序浏览、搜索和切换线路，查看定义、组内引用和依赖图。手动组可按核实过的属地、运营商和中转条件授权测量与自动选择 |
| 连接 | 筛选活跃、已结束和失败记录，查看命中、时序、进程、协议示意与可确认的回程，按需导出 |
| 规则 | 推演当前配置、比较收藏目标、定位原文。通过「上游差异」比较本地、私有 GitHub 仓库或已授权的设备配置 |
| 订阅 | 管理多源输入、过滤、脚本、重命名、去重和组分配。节点更新保留无关手改，规则与 DNS 等模块单独合并 |
| 设备 | 管理组网、共享、逐台授权和终端出口。离线时暂停已接管的转发，恢复前检查服务与授权，切回本机直连需确认 |
| 诊断 | 从连接或「应用连不上」开始排查。区分实际记录、配置推演和缺失信息。用户发起复测后分别核对规则命中与目标响应 |

在桌面工作区用 `Ctrl + B` 收放侧栏，`Ctrl + K` 全局搜索，`Ctrl + .` 放大或还原编辑器，`Ctrl + ,` 打开设置。编辑器中用 `Ctrl + F` 查找，`Ctrl + S` 进入变更预览。macOS 将 Ctrl 换成 Command。

### 使用另一台设备的出口

先在主机 A 确认内核运行正常，再到「设备」开启共享，单独授予终端 B 出口权限。B 加入同一组网，选择并检查 A，确认启用。B 无需下载 A 的配置。需要访问已批准的安全接入资源时，A 还要为 B 单独授权。

- 桌面终端通过系统代理接管遵循该设置的应用。手机终端在前台提供本机 SOCKS5 端口，需要在目标应用中填写地址。两种终端入口都只转发 TCP，不接管系统 DNS 或 UDP。手机的本地 VPN 与设备出口不能同时开启。
- A 断线后，B 暂停已经接管的转发。每次断线只提醒一次。允许通知后可从系统通知检查状态或打开直连确认框。拒绝通知时可到「设备」处理。原出口恢复并重新通过授权检查后会自动继续，旧连接可能需要重新建立。
- 确认切回本地直连后，A 的规则不再生效，A 恢复时也不会自动切回。手机还需在原应用中移除本机代理地址。完整配置下载和主机诊断需要各自的授权。

### 配置、隐私和恢复

- 桌面端以配置目录下的 `mihomo/config.yaml` 为生效原文，外部文件放在相邻的 `resources` 目录。编辑、更新、合并和诊断修正都先预览。历史版本回退也需要确认。首次使用外部配置请核对来源与自主更新行为。
- 系统代理仅覆盖遵循它的应用。勾选系统代理时使用本机混合端口，切换 TUN 时更新 `tun.enable`。两个入口互斥，可撤销最后一次成功操作。接管失败时查看首页提示，按「重试恢复」处理未完成的操作。远程出口安装失败时，在「设备」核对阻断状态和解除接管的后果。保留恢复日志，避免手动删除。
- 节点凭据和订阅地址可能存在于 YAML、历史版本和导出的原文中。请限制本机文件权限。上传、拉取、应用独立操作，私有仓库也会保存历史，可选择加密备份。应用登录凭据、仓库授权和组网身份单独管理。
- 本机排障无需 AI。要向助手分享时，先选择证据、检查脱敏结果并限时授权。七个 MCP 工具和三个 Skill 的使用、权限、审计与撤销见[诊断共享说明](docs/mcp.md)。

## 独立安全接入

### 安全接入界面

[![nelan 界面截图](docs/ui.png)](docs/ui.png)

### 安全接入功能

- 在同一窗口保存并同时连接多个 aTrust 或 EasyConnect 接入点。支持启动自动登录、会话保活和断开后自动重连，断开通知与更新通知分别控制。
- 按网关下发的应用资源逐项启用或停用分流规则。多个接入点匹配同一目标时，首页会提示冲突并允许指定归属接入点。
- 接入点可配置可选的 SSH 跳板（出站）：先通过当前接入点的 VPN 隧道连接内网 SSH 主机，再由 SSH 主机访问指定网段、IP 或端口的 TCP 目标（如仅开放 22 端口时访问 Redis 6379），便于 Clash 等客户端按 CIDR 将整段目标交给 nelan。
- 统一入口 (SOCKS5) 默认监听 `127.0.0.1:1080`，可在设置中修改回环地址和端口。入口保留原始域名供规则匹配，未匹配目标直接拒绝。接入点可单独开启独立 SOCKS5 端口，默认关闭，新增时按顺序从 1081 起预填并可手动修改。独立 SOCKS5 端口只转发该接入点已启用的应用，便于同时访问地址重叠的内网。
- 系统代理接管 HTTP 与 HTTPS CONNECT。匹配启用应用的流量进入隧道，未匹配流量直连，已停用或离线应用不会改为直连。TUN 模式基于 `sing-tun` 与 gVisor 用户态协议栈转发 IPv4 TCP，MTU 为 1400，接口前缀为 `198.18.0.1/30`。两种模式互斥。
- 覆写页生成 Clash 与 Mihomo 的 JS 脚本、YAML 覆写片段和 Rule-Provider 规则集，并按接入点的独立 SOCKS5 端口开关生成 `nelan-<接入点名称>` 节点；接入点配置的 SSH 跳板目标也会纳入规则。路由诊断测试域名、IP 或端口的命中结果。规则集只包含匹配条件，不包含节点和端口。
- 日志页按级别和关键字筛选系统代理、SOCKS5 与 TUN 的转发、直连和拦截记录。Windows 托盘图标可切换为随任务栏深浅变色的单色图标。macOS 关闭窗口后驻留菜单栏。应用内更新由 `mygo.Updater` 校验 Ed25519 与 ML-DSA-65（FIPS 204）混合签名，并支持 bsdiff 增量更新。设置页可控制检查间隔、通知、托盘角标和自动下载。

## 安全接入协议支持情况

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
| Linux | 原生桌面，系统代理适配 GNOME 和 KDE Plasma | x64、ARM64 |
| Android | 系统 VPN、TUN 和具备相应权限的独立 root TUN | arm64、x86_64 |
| iOS | 17.0 起，需 Packet Tunnel 扩展及相应授权，待签名实测 | 真机与模拟器构建见下方说明 |

桌面 TUN 需要系统网络权限。独立安全接入的专用 TUN 在 Windows 可申请管理员授权，macOS 可单次授权或安装网络助手。Mihomo 的 TUN 另行检查权限、路由和恢复记录。SOCKS5、接入点管理和覆写功能不需要管理员权限。

Linux 上若内核意外退出，请先保留客户端和恢复日志。客户端会检查本次接管期间实际收到的策略变更，遇到冲突会暂停清理。确认冲突已解除后可点「重试恢复」。重启客户端后只核对释放结果，详见 [Linux TUN 释放条件](internal/mihomo/README.md#linux-tun-释放)。

移动端优先使用可自包含的配置，连接前需明确 DNS 上游并确认系统接管范围。Android 的系统 VPN 与 TUN 都经系统授权，普通安装缺少独立 root TUN 所需的权限时会明确拒绝。移动端作为远程终端时，仅为手动指定本机 SOCKS5 的应用转发 TCP，离开前台暂停。移动内核兼容范围与限制见[移动端配置](mobile/core/README.md#配置边界)。

## 已发布桌面版本安装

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

## 安全接入快速上手

1. 打开「安全接入」，启用后点击「添加接入点」。
2. 选择 aTrust 或 EasyConnect，填写接入点名称和网关地址。网关地址只接受域名或 IPv4。aTrust 网关开启服务隐身时先填写安全码，离开网关地址行或点击「检测」后，选择网关返回的认证方式和认证域。EasyConnect 可按需展开「硬件认证（auth/hid）」自定义设备 MAC 和主机名。
3. 填写凭据并保存，点击接入点卡片上的「登录」，按弹窗完成二次验证、设备绑定或密码修改。
4. 在「应用」页核对网关下发的应用列表，按需开关单个应用的分流。
5. 回到首页选择流量入口。使用第三方代理客户端时，保持「统一入口 (SOCKS5)」开启，并在「覆写」页复制对应配置。需要接管本机流量时，开启「系统代理」或「TUN 模式」。

覆写页默认提供 JS 脚本。YAML 覆写包含完整的 `proxies` 与 `rules` 字段，适合作为独立配置或支持追加合并的客户端使用。部分客户端（例如 Clash Verge Rev）的 YAML 合并覆写会整体覆盖同名列表字段，直接粘贴会替换原订阅节点与规则并导致代理组校验失败，这种情况请改用 JS 脚本导入。JS 脚本会保留现有节点与规则，并追加 nelan 的节点和规则。

覆写会按接入点的独立 SOCKS5 端口开关生成节点。开启独立 SOCKS5 端口的接入点使用 `nelan-<接入点名称>` 节点和独立端口，未开启的走统一入口；所选接入点全部开启独立 SOCKS5 端口时不生成统一入口节点。使用规则集时，请把注释中的网关直连规则放在引用该规则集的规则之前。

## 登录与保活

- 启动自动登录。使用账号密码时，填写密码并勾选「记住登录信息」和「应用启动时自动登录」。仅勾选自动登录不会保存密码。macOS 保存凭据时会请求访问钥匙串；保存失败时先修复钥匙串权限再重试。更换网关、账号或认证域后需要重新输入密码。
- 认证域。aTrust 点击「检测」后读取网关支持的主认证方式和认证域。离线时可手动输入域标识，或保留「自动（网关默认）」。
- 空闲保活。aTrust 默认每 60 秒刷新一次会话，可在「设置」的「健康检查与重连」中调整为 15 至 3600 秒。续期成功时已有连接保持在线，新连接使用更新后的会话。EasyConnect 每 60 秒独立保活。保活仍受网关的会话期限、空闲策略和二次验证要求限制。开启「连接断开时自动重连」后，检测到会话过期会重新登录，需要手动验证的步骤会在弹窗中提示。

## 独立安全接入的网络模式与安全约束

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
# 在根目录准备当前平台的内核、诊断助手、许可和 Skill
go run ./scripts/mihomo -bundle

# 运行桌面开发版
go run .

# 为当前平台构建可分发产物，输出到 build/
go tool mygo build

# 交叉构建 Windows 平台
go run ./scripts/mihomo -bundle -os windows -arch amd64
go run ./scripts/mihomo -bundle -os windows -arch arm64
go tool mygo build -platform windows/amd64,windows/arm64

# 为 MyGo 生成的 install.ps1 启用目录选择并同步 SHA256SUMS
pwsh -NoProfile -File scripts/windows/prepare-install.ps1
pwsh -NoProfile -File scripts/windows/test-install.ps1
```

在非 Windows 环境构建 Windows 安装程序需要安装 NSIS，例如 `brew install makensis` 或 `apt install nsis`。不需要安装程序时可加 `-skip-installer`。macOS 代码签名与 `.dmg` 打包需要在 macOS 环境中执行。

桌面端锁定 Mihomo v1.19.36。资源位置、Unix 执行权限和签名要求见[桌面打包](scripts/mihomo/README.md)。移动端用独立模块构建内嵌核心，分别按 [Android 构建与验证](mobile/android/README.md) 和 [iOS 构建与验证](mobile/ios/README.md) 操作。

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

真实窗口测试需要启用 `e2e` 构建标签。先将 `NELAN_MIHOMO_TEST_BINARY` 设为当前平台包内内核的绝对路径，未设置时真实内核用例会跳过。设置 `NELAN_SCREENSHOT_DIR` 可导出测试截图。测试只使用临时配置和受控回环服务。

```sh
go test -tags e2e -v ./tests/...
```

### 常用环境变量

| 变量 | 用途 |
| :--- | :--- |
| `NELAN_CONFIG_DIR` | 指定独立的配置与恢复日志目录，用于隔离真实用户配置 |
| `NELAN_DISABLE_AUTO_UPDATE` | 设为 `1` 时跳过启动、定时和事件触发的自动更新检查，手动检查仍可用 |
| `NELAN_MIHOMO_TEST_BINARY` | 指定测试用 Mihomo 的绝对路径，如仓库下的 `resources/windows-amd64/bin/mihomo.exe` |
| `NELAN_SCREENSHOT_DIR` | 运行 `-tags e2e` 测试时导出窗口截图的目标目录 |
| `MYGO_UPDATER_PRIVATE_KEY` | 发布构建时签名更新归档与生成增量补丁的 Ed25519 私钥 |
| `MYGO_UPDATER_PRIVATE_KEY_ML_DSA_65` | 发布构建时附加 FIPS 204 混合后量子签名的 ML-DSA-65 私钥 |

## 项目结构

单元测试与实现放在同一目录，跨模块测试集中在 `tests/`。

```text
.
├── main.go                 # 进程入口，调用 desktop.Run()
├── mygo.json               # MyGo 应用元数据、许可证与签名更新配置
├── cmd/nelan-mcp/          # 本机只读诊断助手
├── scripts/mihomo/         # 桌面资源构建与检查
├── mobile/                 # 移动端内核、Android 与 iOS 构建
├── internal/
│   ├── access/             # 安全接入资源、授权与退出阻断
│   ├── app/                # 核心服务、多接入点会话、路由诊断、网络模式与日志
│   ├── assets/             # 图标、字标与图标生成器
│   ├── assist/             # 证据脱敏、会话授权和审计
│   ├── client/             # 桌面配置事务、运行快照与接管恢复
│   ├── configsync/         # 上游比较、合并与加密备份
│   ├── desktop/            # 窗口、托盘、TUN 启动与生命周期
│   │   └── updater/        # 基于 mygo.Updater 的应用内更新状态机
│   ├── device/             # 设备、组网、转发与会话证据
│   ├── diagnosis/          # 本机诊断与复测
│   ├── mihomo/             # 桌面内核进程和控制接口
│   ├── mobile/             # 触摸工作区和原生模块
│   ├── network/            # 回环 SOCKS5 与 HTTP CONNECT 代理
│   │   ├── routing/        # 规则编译、目标匹配、冲突检测与覆写生成
│   │   └── tun/            # sing-tun 虚拟网卡与 gVisor IPv4 TCP 协议栈
│   ├── platform/           # 桌面系统代理、路由管理和恢复日志
│   ├── policy/             # 规则推演与收藏目标
│   ├── profile/            # YAML 原文、差异与版本历史
│   ├── store/              # 原子配置持久化与系统凭据库封装
│   ├── subscription/       # 订阅输入、候选生成与选路
│   ├── traffic/            # 连接记录、证据与速率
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
- [Mihomo](https://github.com/MetaCubeX/mihomo)，代理和分流内核。
- [Tailscale](https://github.com/tailscale/tailscale)，应用内组网。
- [zju-connect](https://github.com/Mythologyli/zju-connect)，aTrust 与 EasyConnect 协议及隧道底层实现。
- [sing-tun](https://github.com/SagerNet/sing-tun)，跨平台 TUN 虚拟网卡实现。
- [gVisor](https://github.com/google/gvisor)，用户态网络协议栈。
- [aTrustHub](https://github.com/weigram/aTrustHub)，多接入点管理与按应用分流的产品设计参考。
- [RipperTs/nelan](https://github.com/RipperTs/nelan/tree/8269fac59b09399c19750cb226c4f18d011a4516)，参考并调整了[按需授权助手](https://github.com/RipperTs/nelan/commit/9085dcd85840fc94cc0a041b899d2cb3e9e62ad4)、[网关 DNS 与资源匹配](https://github.com/RipperTs/nelan/commit/374c5b0ee3b87adb269e0e35f3ca82294d569e79)、[克隆路由识别](https://github.com/RipperTs/nelan/commit/d6386b9021ff84d561bf0aba305f054f79d217d3)和[域名后缀覆写](https://github.com/RipperTs/nelan/commit/d7734d49402b9ab714e6c4228c953f1207c7e90b)。

## 社区

欢迎在 [LINUX DO](https://linux.do/) 交流使用体验。提交前请先[搜索已有 Issue](https://github.com/Voemp/nelan/issues?q=is%3Aissue)，相同问题可在原帖补充新线索。

[新建 Issue](https://github.com/Voemp/nelan/issues/new/choose) 时请选择「故障报告」「功能建议」或「使用求助」，每条只讨论一个问题，标题写明场景和现象，例如「Windows 休眠恢复后接入点未自动重连」。

> Issue 公开可见。请检查标题、正文、日志和截图，移除账号、密码、验证码、SPA 安全码、Cookie、令牌和设备标识。用 `gateway.example.com`、接入点 A 等代称替换真实网关、内网地址和资源名称。请勿上传完整配置、抓包或凭据文件。
