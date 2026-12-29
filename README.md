# Version Switcher (版本切换器)

[简体中文](README.zh-CN.md)

A Windows desktop GUI tool built on the [MyGo](https://github.com/egoist/mygo) framework (Go). It manages multiple installed versions of JDK / Node / Go / Python / Rust and switches between them in one click. Current version: v1.0.18.

![Version Switcher main window](/assets/screenshot.png)

*Screenshot on Windows*

## Features

- Lists installed versions per runtime, with the currently active version highlighted.
- One-click switching with system environment takeover: junction retargeting plus direct writes to Machine `PATH` / `JAVA_HOME` / `GOROOT` (e.g. `JAVA_HOME=D:\dev\switch\current\java`, see `switcher.go`); takeover can be revoked to restore the original values.
- Search and download new versions from mirrors/official sources: npmmirror / nodejs.org, golang.google.cn / dl.google.com, rsproxy / static.rust-lang.org, gh-proxy / GitHub — multiple candidate URLs are probed concurrently for throughput and the fastest is picked (`mirror.go`).
- Delete / uninstall managed versions (`switcher.go`, "add existing version / uninstall").
- Log panel: level filtering, clear, pinned to bottom so the latest line is always visible (`view_test.go`, `logging.go`).
- Elevates itself via UAC at startup and shows an admin badge in the UI; if UAC is declined, it runs in a degraded mode with an in-app notice (`main.go`, `elevate.go`).
- Light/dark theme with settings persistence.
- Single instance (re-launching focuses the existing window).
- `-selftest` headless self-check mode.

## Windows only

- Direct dependencies on `golang.org/x/sys/windows` and `golang.org/x/sys/windows/registry`.
- Version switching relies on NTFS junctions and direct environment-variable writes.
- Packaging embeds a `requireAdministrator` application manifest (`build/app.manifest`) and builds as a GUI subsystem binary (`-H=windowsgui`, no console window).

## Build

```powershell
powershell -ExecutionPolicy Bypass -File build.ps1
```

Produces `bin\runtime-manager.exe`. The build uses `tools\genres` (a separate Go module based on winres) to generate a temporary `.syso` embedding the manifest/icon/version info, which is deleted immediately after compilation (so `go run` / `go test` are not interrupted by UAC). Compile flags: `-trimpath -ldflags '-s -w -H=windowsgui'`.

Optional parameters:

| Parameter | Description |
| --- | --- |
| `-OutFile` | Custom output path (default `bin\runtime-manager.exe`) |
| `-DeployTo <portable root>` | After a successful build, copy the exe there and verify SHA256 (copies the exe only; leaves `runtimes\` / `current\` / `runtimes.json` in the target directory untouched) |
| `-NoStop` | Do not automatically stop running old instances (by default they are stopped first to avoid file locks) |

For development, `go run` / `go test` work directly. GOARCH supports only `amd64` / `arm64` / `386`.

## mygo.json

| Field | Description |
| --- | --- |
| `name` | Application display name (written into exe file properties when packaging) |
| `identifier` | Application unique identifier (bundle identifier) |
| `version` | Version number, must be kept in sync with the `appVersion` constant in `main.go`: packaged file properties read `mygo.json`, while `appVersion` is only used for the startup log and the UI title |
| `out` | mygo build output directory (currently `build`) |

## License

[MIT License](LICENSE)
