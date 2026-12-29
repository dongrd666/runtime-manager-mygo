# 版本切换器（Version Switcher）

[English](README.md)

基于 [MyGo](https://github.com/egoist/mygo) 框架（Go 编写）的 Windows 桌面 GUI 工具，统一管理并一键切换 JDK / Node / Go / Python / Rust 的多个已安装版本。当前版本 v1.0.18。

![版本切换器主界面](/assets/screenshot.png)

*Windows 桌面版截图*

## 功能特性

- 列出各运行时已安装的版本，当前使用中的版本高亮显示。
- 一键切换并联动系统环境变量：junction 重指 + Machine `PATH` / `JAVA_HOME` / `GOROOT` 直写（例 `JAVA_HOME=D:\dev\switch\current\java`，见 `switcher.go`）；支持撤销接管，还原接管前的原值。
- 从镜像/官方源搜索并下载新版本：npmmirror / nodejs.org、golang.google.cn / dl.google.com、rsproxy / static.rust-lang.org、gh-proxy / GitHub 多候选地址并发测速，选最快的一条（`mirror.go`）。
- 删除/卸载已纳管的版本（`switcher.go`「添加已有版本 / 卸载」）。
- 日志面板：级别筛选、清空、钉底显示最新行（`view_test.go`、`logging.go`）。
- 启动自我提权 UAC，界面显示管理员标识；拒绝 UAC 时降级运行并在界面上提示（`main.go`、`elevate.go`）。
- 深浅色主题与设置持久化。
- 单实例（重复启动唤起已有窗口）。
- `-selftest` 无界面自检模式。

## 仅支持 Windows

- 直接依赖 `golang.org/x/sys/windows` 与 `golang.org/x/sys/windows/registry`。
- 版本切换依赖 NTFS junction 与环境变量直写。
- 打包嵌入 `requireAdministrator` 应用清单（`build/app.manifest`），并以 GUI 子系统编译（`-H=windowsgui`，无控制台黑窗）。

## 构建

```powershell
powershell -ExecutionPolicy Bypass -File build.ps1
```

产出 `bin\runtime-manager.exe`。构建用 `tools\genres`（独立 Go module，基于 winres）生成嵌入清单/图标/版本信息的临时 `.syso`，编译后立即删除（避免 `go run` / `go test` 被 UAC 打断）；编译参数 `-trimpath -ldflags '-s -w -H=windowsgui'`。

可选参数：

| 参数 | 说明 |
| --- | --- |
| `-OutFile` | 自定义产物路径（默认 `bin\runtime-manager.exe`） |
| `-DeployTo <便携根目录>` | 编译成功后复制 exe 并校验 SHA256（只复制 exe，不动目标目录的 `runtimes\` / `current\` / `runtimes.json` 数据） |
| `-NoStop` | 不自动结束正在运行的旧实例（默认会先结束旧实例避免文件占用） |

开发调试可直接 `go run` / `go test`。GOARCH 仅支持 `amd64` / `arm64` / `386`。

## mygo.json 配置说明

| 字段 | 说明 |
| --- | --- |
| `name` | 应用显示名称（打包时写入 exe 文件属性） |
| `identifier` | 应用唯一标识（bundle identifier） |
| `version` | 版本号，需与 `main.go` 的 `appVersion` 常量同步修改：打包产物的文件属性读 `mygo.json`，`appVersion` 仅供启动日志与界面标题使用 |
| `out` | mygo 构建输出目录（当前为 `build`） |

## License

本项目采用 [MIT License](LICENSE)。
