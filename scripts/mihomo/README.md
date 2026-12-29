# 构建桌面 Mihomo

在 nelan 仓库根目录用本项目的 Go 工具链执行。默认构建当前平台，输出到已忽略的 `build/mihomo`，Windows 加 `.exe`。

```sh
go run ./scripts/mihomo
go run ./scripts/mihomo -bundle
go run ./scripts/mihomo -os windows -arch amd64 -o build/windows/mihomo.exe
go run ./scripts/mihomo -os darwin -arch arm64 -o build/macos/mihomo
go run ./scripts/mihomo -os linux -arch amd64 -o build/linux/mihomo
```

以 Go 模块方式获取 [MetaCubeX/mihomo v1.19.36](https://github.com/MetaCubeX/mihomo/tree/v1.19.36)。固定版本和源码 ZIP 的 SHA-256 位于 `main.go`。构建前重新检查压缩包，校验失败直接停止。使用独立临时目录、上游自己的 `go.mod` 与 `go.sum`、`CGO_ENABLED=0` 和 `with_gvisor` 构建。首次构建需要能下载 Go 模块。镜像若重打包导致 ZIP 摘要不同，请使用提供原始模块归档的 Go 代理。

开发或构建桌面包前使用 `-bundle`，将内核与许可证放到 MyGo 的 `resources/<os>-<arch>`。可用 `-os`、`-arch` 分别准备多个目标。应用在资源目录中的 `bin` 查找内核。普通 Go 构建也可将 `mihomo` 或 `mihomo.exe` 放在应用旁。分发时一并提供相应源代码和声明。请勿把二进制提交到仓库。

在目标平台上令环境变量 `NELAN_MIHOMO_TEST_BINARY` 指向已构建的可执行文件绝对路径，再运行 `go test -count=1 -v ./internal/mihomo` 即可执行真实内核测试。测试只使用临时目录与回环地址，未设置该变量时跳过真实内核用例。
