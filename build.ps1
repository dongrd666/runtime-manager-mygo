<#
.SYNOPSIS
    打包「版本切换器」：嵌入管理员清单 + 图标 + 版本信息，产出 bin\runtime-manager.exe。

.DESCRIPTION
    双击 exe 即以管理员启动依赖两点：
      1) 嵌入 requireAdministrator 应用清单（build\app.manifest）；
      2) 编译成 GUI 子系统（-H=windowsgui），否则会跟着弹一个黑色控制台窗口。
    两者分别由 tools\genres 生成的 .syso 与 -ldflags 提供。

    生成的 .syso 会在编译后立即删除：它常驻包目录时，go run / go test 产出的
    临时程序也会带上 requireAdministrator 清单，开发时会被 UAC 反复打断。

.PARAMETER OutFile
    产物路径，默认 bin\runtime-manager.exe。

.PARAMETER DeployTo
    编译成功后把 exe 复制到该便携根目录（如 D:\dev\switch），并校验哈希。
    只复制 exe，不会碰目标目录里的 runtimes\ / current\ / runtimes.json 等数据。

.PARAMETER NoStop
    不自动结束正在运行的旧实例（文件被占用时编译会失败）。

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File build.ps1

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File build.ps1 -DeployTo D:\dev\switch
#>
[CmdletBinding()]
param(
    [string]$OutFile = 'bin\runtime-manager.exe',
    [string]$DeployTo = '',
    [switch]$NoStop
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Split-Path -Parent $PSCommandPath
Set-Location $root

# ---- 1. 读取元信息 ----
$meta = Get-Content -LiteralPath 'mygo.json' -Raw -Encoding UTF8 | ConvertFrom-Json
$version = [string]$meta.version
$appName = [string]$meta.name
$exeName = Split-Path -Leaf $OutFile

$goarch = (& go env GOARCH).Trim()
if ($goarch -notin @('amd64', 'arm64', '386')) {
    throw "不支持的 GOARCH：$goarch（打包只面向 Windows）"
}

# ---- 2. 结束正在运行的旧实例（否则链接/复制阶段写文件失败）----
if (-not $NoStop) {
    $targets = @([System.IO.Path]::GetFullPath((Join-Path $root $OutFile)))
    if ($DeployTo) {
        $targets += [System.IO.Path]::GetFullPath((Join-Path $DeployTo $exeName))
    }
    $running = @(Get-Process -Name ([System.IO.Path]::GetFileNameWithoutExtension($exeName)) -ErrorAction SilentlyContinue)
    foreach ($proc in $running) {
        $procPath = $null
        try { $procPath = $proc.Path } catch { $procPath = $null }
        $match = $false
        if ($procPath) {
            foreach ($t in $targets) {
                if ([string]::Equals($procPath, $t, [StringComparison]::OrdinalIgnoreCase)) { $match = $true }
            }
        }
        if (-not $match) {
            continue
        }
        Write-Host "结束正在运行的实例 PID=$($proc.Id) …" -ForegroundColor Yellow
        try {
            $proc | Stop-Process -Force -ErrorAction Stop
            $proc.WaitForExit(5000)
        } catch {
            throw "无法结束 PID=$($proc.Id)：$($_.Exception.Message)。请手动关闭程序（它以管理员运行，普通权限的脚本结束不了）后重试。"
        }
    }
}

# ---- 3. 生成资源（临时 .syso，构建后删除）----
$syso = "rsrc_windows_$goarch.syso"
try {
    Write-Host "生成资源（清单 / 图标 / 版本信息）…" -ForegroundColor Cyan
    Push-Location (Join-Path $root 'tools\genres')
    try {
        & go run . `
            -manifest (Join-Path $root 'build\app.manifest') `
            -icon (Join-Path $root 'build\icon.ico') `
            -out (Join-Path $root $syso) `
            -exe $exeName `
            -name $appName `
            -version $version `
            -company 'drd' `
            -copyright '© 2026 drd' `
            -comments 'JDK / Node / Go / Python 版本一键切换与环境接管' `
            -arch $goarch
        if ($LASTEXITCODE -ne 0) {
            throw "资源生成失败（退出码 $LASTEXITCODE）"
        }
    } finally {
        Pop-Location
    }

    # ---- 4. 编译：GUI 子系统，无黑窗 ----
    Write-Host "编译 $OutFile （GUI 子系统）…" -ForegroundColor Cyan
    & go build -trimpath -ldflags '-s -w -H=windowsgui' -o $OutFile .
    if ($LASTEXITCODE -ne 0) {
        throw "编译失败（退出码 $LASTEXITCODE）"
    }
} finally {
    Remove-Item -LiteralPath (Join-Path $root $syso) -Force -ErrorAction SilentlyContinue
}

$info = Get-Item -LiteralPath $OutFile
Write-Host ("完成：{0}  {1:N1} MB  版本 {2}" -f $info.FullName, ($info.Length / 1MB), $version) -ForegroundColor Green

# ---- 5. 可选：部署到便携根（只复制 exe，不动该目录的数据文件）----
if ($DeployTo) {
    if (-not (Test-Path -LiteralPath $DeployTo -PathType Container)) {
        throw "部署目标不是已存在的目录：$DeployTo"
    }
    $dest = Join-Path ([System.IO.Path]::GetFullPath($DeployTo)) $exeName
    Copy-Item -LiteralPath $OutFile -Destination $dest -Force
    $srcHash = (Get-FileHash -LiteralPath $OutFile -Algorithm SHA256).Hash
    $dstHash = (Get-FileHash -LiteralPath $dest -Algorithm SHA256).Hash
    if ($srcHash -ne $dstHash) {
        throw "部署后哈希不一致：$dest"
    }
    Write-Host ("已部署：{0}" -f $dest) -ForegroundColor Green
}
