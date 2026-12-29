# 桌面 Mihomo 进程

使用 [构建脚本](../../scripts/mihomo/README.md) 准备固定版本的内核。`New(dir, executable)` 接受内核资源与缓存目录、可信可执行文件路径。`executable` 为空时查找与应用同目录的 `mihomo` 或 `mihomo.exe`。每个运行实例使用独立的 `dir`。

## 生命周期

- 调用方负责配置来源、外部资源授权、文件保存、历史、系统代理和 TUN 接管审批。内核解析配置时可能读取依赖，授权应在 `Check` 前完成。
- `Check(ctx, raw)` 检查单文档 YAML、运行 `-t` 并尝试短暂绑定新增的回环端口。`Apply(ctx, raw)` 自带相同预检。两者共用一个操作槽，重叠调用返回 `ErrBusy`。
- 首次 `Apply` 通过标准输入交付原文，后续通过 `PUT /configs?force=true` 交付同一份原文。运行时仅在内存中保留最后一次成功应用的内容，供热加载失败时恢复。内核按 YAML 自身语义管理资源和缓存。
- 应用后读取主入站端口和 TUN 开关，额外验证回环混合端口能否建立 TCP 连接。该检查不证明外部依赖可用、系统路由正确或公网可达。恢复失败时停止内核并返回 `ErrRollback`。
- 成功应用后通过 `Status()` 获取 PID、版本与开始时间。每次启动后获取 `Done()`，关闭时查看 `Status().LastError` 判断是否意外退出。停止状态下 `Done()` 返回 `nil`。`Version(ctx)` 也支持在启动前查询。
- 在应用退出流程中调用 `Stop(ctx)`。它会取消预检或热加载，并等待内核回收。系统代理还原等外层工作由调用方处理。

## 控制与观测

私有 HTTP 和 WebSocket 仅通过受限临时目录内的 AF_UNIX 套接字传输。Windows 要求支持 AF_UNIX，并使用仅授权当前用户的目录 DACL。进程环境不继承 `CLASH_*` 设置、启动脚本或系统代理。YAML 中非空的 `external-controller`、`external-controller-tls`、`external-controller-unix`、`external-controller-pipe` 会触发 `ErrControllerConflict`，由调用方提供明确的修改预览。

`Snapshot(ctx)` 提供当前连接、累计字节、最近一秒速率、策略及拨号警告。`RateAt` 为零表示尚无速率样本。组顺序由调用方按 YAML 展示，`Proxy.All` 保留内核返回的成员顺序。`Select` 切换运行时选择，`Delay` 和 `GroupDelay` 仅使用显式传入的测试目标。`Disconnect` 接受单个连接 ID，`DisconnectAll` 为独立操作。

`Failures` 保存当前进程最近 128 条可识别的 TCP/UDP 拨号警告。`ID` 是本地观察标识，跨快照使用它去重。`At` 是收到警告的时间。一次请求重试可能产生多条记录，单次拨号失败无法证明整个请求失败。缺少警告也无法证明连接成功。保留的地址、进程名和节点名仅供本地界面使用，导出或共享前仍需按用途脱敏。
