# 构建桌面内核和 MCP 助手

在 nelan 仓库根目录用本项目的 Go 工具链执行。默认构建当前平台，输出到已忽略的 `build/mihomo`，Windows 加 `.exe`。

```sh
go run ./scripts/mihomo
go run ./scripts/mihomo -os windows -arch amd64 -o build/windows/mihomo.exe
go run ./scripts/mihomo -os darwin -arch arm64 -o build/macos/mihomo
go run ./scripts/mihomo -os linux -arch amd64 -o build/linux/mihomo
```

以 Go 模块方式获取 [MetaCubeX/mihomo v1.19.36](https://github.com/MetaCubeX/mihomo/tree/v1.19.36)。固定版本和源码 ZIP 的 SHA-256 位于 `main.go`。构建前重新检查压缩包，校验失败直接停止。使用独立临时目录、上游自己的 `go.mod` 与 `go.sum`、`CGO_ENABLED=0` 和 `with_gvisor` 构建。首次构建需要能下载 Go 模块。镜像若重打包导致 ZIP 摘要不同，请使用提供原始模块归档的 Go 代理。

### Linux 策略路由

Linux 桌面构建还会校验并解压 `sing-tun v0.4.30` 和对应的 `sagernet/netlink`。上游清理函数会遍历整个优先级区间，这会影响后加入的策略。[Linux 构建适配](linux_rules.go)在独立临时目录内修改这两份依赖的 Linux 实现，并仅在本次构建的模块中替换相同版本。不会修改 Go 缓存、用户 YAML、移动内核或其他桌面平台。

客户端为子进程传入本次运行的策略协议号。TUN 逐条记录添加成功的策略，关闭时按原选择条件、动作和协议号请求删除。直接运行这个 Linux 内核且没有客户端分配的协议号时，TUN 策略添加会失败。协议号公开可见，不能仅凭协议号或优先级清理系统策略。分发和复现 Linux 内核时应一并提供本仓库的构建适配和对应的依赖源码。

## 准备 MyGo 桌面包

在仓库根目录先运行 `-bundle`，再用 MyGo 构建相同的目标。不带平台参数时两条命令都使用当前平台。

```sh
go run ./scripts/mihomo -bundle
go tool mygo build
```

跨平台构建时，为每个目标单独准备资源。以下示例在 Linux 上生成并检查两个架构的归档。

```sh
go run ./scripts/mihomo -bundle -os linux -arch amd64
go run ./scripts/mihomo -bundle -os linux -arch arm64
go tool mygo build -platform linux/amd64,linux/arm64
bash scripts/mihomo/check-packages.sh linux/amd64,linux/arm64
```

`-bundle` 支持 `windows`、`darwin`、`linux` 的 `amd64` 和 `arm64`，不能与 `-o` 同用。普通构建只生成内核。每次打包会更新 `resources/<os>-<arch>/` 下的六个文件，MyGo 将它们合并到对应平台的资源目录。

- `bin/mihomo` 和 `bin/nelan-mcp`，Windows 文件名带 `.exe`。
- `mihomo.LICENSE`，取自已校验的上游源码包。
- `skills/{nelan-explain-route,nelan-diagnose-connection,nelan-review-change}/SKILL.md`，仅复制这三份文档。[助手位置与使用方法](../../docs/mcp.md)。

助手由 nelan 模块中的 `./cmd/nelan-mcp` 单独构建，保留 Windows 控制台子系统和标准输入输出。两个程序分别使用各自的模块依赖，禁用工作区、CGO 和 VCS 信息，使用只读模块、`-trimpath` 与空 build ID。请固定工具链、源码和目标平台进行内容比对。签名和归档时间可能改变最终包的字节。

用干净的源码副本验证打包。MyGo 也会收录资源目录里的其他文件。生成的程序、许可证副本和 Skill 副本均无需提交。分发时一并提供相应源代码和声明。

### 平台限制

- Windows 安装包由 NSIS 生成。CI 用 7-Zip 解包检查，不运行安装程序。若仅检查构建目录，可用 MyGo 的 `-skip-installer`，此时没有可供检查脚本读取的安装包。
- macOS 和 Linux 的两个程序在 Unix 构建机上使用 `0755`。Windows 文件系统上的 MyGo 构建无法保留这两个资源的 Unix 执行位。请在 Linux 或 macOS 上生成 Unix 分发包。
- CI 在 Linux 上交叉构建并归档 macOS 的 `.app`，不作 macOS 签名验证。发版流程在 macOS 上构建，默认先对两个程序做临时签名和校验，再签署启用了强化运行时的应用，最后由 MyGo 生成更新归档。临时签名不提供 Developer ID 或公证。显式指定的签名身份或自定义签名命令优先，自定义命令需覆盖内置程序。签名后不要再替换包内文件。

## 开发验证

`go test -count=1 ./scripts/mihomo ./cmd/nelan-mcp` 在临时目录验证助手、Skill 和 stdio 通信，无需下载内核。完整包检查脚本使用 CI 的产物布局，逐个核对目标架构、执行权限、许可证和三份文档，并检查 Windows 与 Linux 的 MyGo 更新文件清单。

在目标平台上令环境变量 `NELAN_MIHOMO_TEST_BINARY` 指向已构建的可执行文件绝对路径，再运行 `go test -count=1 -v ./internal/mihomo` 即可执行真实内核测试。测试只使用临时目录与回环地址，未设置该变量时跳过真实内核用例。
