package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// ---------- 内置下载器：远程 zip → 校验 → 解压 → 登记账本 ----------

// installTask 下载任务的运行时状态（供取消与清理用）。
type installTask struct {
	ctx     context.Context
	cancel  context.CancelFunc
	kind    string
	zipPath string // 当前使用的 zip 缓存路径（下载开始后填充）
	workDir string // 解压临时目录 .tmp-*（解压开始后填充）
	dirBase string // 解析后的版本目录名（如 21.0.6），失败清缓存时精确归属用
	note    string // 取消时的额外说明（如卸载注册表项清理结果），随完成事件回传界面
}

// tasksMu 保护 tasks：按分区各一个进行中任务槽（java/node 最多各一个并发）。
var tasksMu sync.Mutex
var tasks = map[string]*installTask{}

// startTask 登记一个分区任务；该分区已有任务在跑则返回 false（原子检查+占位）。
func startTask(t *installTask) bool {
	tasksMu.Lock()
	defer tasksMu.Unlock()
	if _, busy := tasks[t.kind]; busy {
		return false
	}
	tasks[t.kind] = t
	return true
}

// getTask 取某分区进行中的任务，无则 nil。
func getTask(kind string) *installTask {
	tasksMu.Lock()
	defer tasksMu.Unlock()
	return tasks[kind]
}

// endTask 摘除某分区的任务槽。
func endTask(kind string) {
	tasksMu.Lock()
	defer tasksMu.Unlock()
	delete(tasks, kind)
}

// canceled 报告任务是否已被取消。
func (t *installTask) canceled() bool { return t.ctx.Err() != nil }

// cleanup 清理取消/失败残留：zip 缓存与解压临时目录（.part 由 downloadOnce 自行删除）。
func (t *installTask) cleanup() {
	if t.zipPath != "" {
		_ = os.Remove(t.zipPath)
	}
	if t.workDir != "" {
		_ = os.RemoveAll(t.workDir)
	}
}

// ProgressEvent 下载进度事件（事件名 install:progress）。
type ProgressEvent struct {
	Kind     string  `json:"kind"`     // "java" | "node" | "go" | "python" | "rust"
	Version  string  `json:"version"`  // 目标版本
	Phase    string  `json:"phase"`    // resolve | download | verify | extract | done
	Percent  float64 `json:"percent"`  // 0-100，未知总量时为 -1
	Received int64   `json:"received"` // 已下载字节
	Total    int64   `json:"total"`    // 总字节，0=未知
}

// StartInstall 启动一次后台下载安装。返回空串=已启动，否则=拒绝原因。
// kind=java 时 version 为大版本号（如 21）；kind=node/go/python/rust 时为完整版本（如 22.23.4）。
func (a *App) StartInstall(kind, version string) string {
	if !knownKind(kind) {
		return "未知的运行时类型: " + kind
	}
	if !safeVersion.MatchString(strings.TrimPrefix(version, "v")) {
		return "版本号不合法，已拒绝执行: " + version
	}
	// 先查磁盘空间：空间不足时立即返回，不用白等几十上百 MB 的下载
	if err := checkInstallSpace(kind); err != nil {
		return err.Error()
	}
	task := &installTask{kind: kind}
	task.ctx, task.cancel = context.WithCancel(context.Background())
	if !startTask(task) {
		task.cancel()
		return "该分区已有下载任务进行中，请等待完成"
	}
	go a.doInstall(kind, version)
	return ""
}

// installSpaceNeed 各分区安装所需空间的保守估算（下载 zip 与解压临时目录同时存在的峰值）。
var installSpaceNeed = map[string]uint64{
	"java":   700 << 20,
	"node":   250 << 20,
	"go":     600 << 20,
	"python": 250 << 20,
	"rust":   1500 << 20,
}

// checkInstallSpace 安装前检查目标卷剩余空间：不足直接报错，避免下载/解压到一半才失败。
// 读取失败时放行（不因权限/特殊卷阻止安装）。
func checkInstallSpace(kind string) error {
	need := installSpaceNeed[kind]
	if need == 0 {
		return nil
	}
	dir := runtimesDir(kind)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建安装目录失败: %w", err)
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		logf("读取磁盘剩余空间失败（跳过空间检查）: %v", err)
		return nil
	}
	if free < need {
		return fmt.Errorf("磁盘空间不足：%s 剩余 %.1f GB，安装约需 %.1f GB，请先清理磁盘",
			filepath.VolumeName(dir), float64(free)/(1<<30), float64(need)/(1<<30))
	}
	return nil
}

// CancelInstall 取消指定分区进行中的下载任务。返回空串=已发出取消，否则=拒绝原因。
// 取消后临时文件（.part / zip / .tmp 解压目录）会被清理。
func (a *App) CancelInstall(kind string) string {
	t := getTask(kind)
	if t == nil {
		return "当前没有进行中的下载任务"
	}
	t.cancel()
	return ""
}

func (a *App) doInstall(kind, version string) {
	task := getTask(kind)
	defer endTask(kind)
	// 协程内 panic 会带走整个进程（GUI 无控制台，用户只看到闪退），
	// 因此这里兜住异常：转成失败事件并清掉临时文件
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				logf("安装 %s %s 发生 panic: %v\n%s", kind, version, r, debug.Stack())
				if task != nil {
					task.cleanup()
				}
				err = fmt.Errorf("安装过程发生内部错误（详见运行日志）: %v", r)
			}
		}()
		switch kind {
		case "java":
			err = a.installJava(version)
		case "go":
			err = a.installGo(version)
		case "python":
			err = a.installPython(version)
		case "rust":
			err = a.installRust(version)
		default:
			err = a.installNode(version)
		}
	}()
	if errors.Is(err, context.Canceled) {
		if task != nil {
			task.cleanup()                                          // 取消即清光：zip 缓存 + .tmp-* 解压目录（.part 已由下载器自删）
			removeVersionZips(kind, taskCleanupBase(task, version)) // Rust 三件套等多包缓存一并清
		}
		logf("安装 %s %s 已取消", kind, version)
		msg := "已取消下载，临时文件已清理"
		if task != nil && task.note != "" {
			msg += "；" + task.note
		}
		a.emitDone(kind, version, false, msg)
		a.notifyChanged()
		return
	}
	if err != nil {
		// 失败零残留铁律：任何安装失败都当场清光本次中间文件
		// （zip 缓存、.tmp-* 解压目录；孤儿版本目录由 registerInstalled 回滚负责）
		if task != nil {
			task.cleanup()
			removeVersionZips(kind, taskCleanupBase(task, version))
		}
		logf("安装 %s %s 失败（中间文件已清理）: %v", kind, version, err)
		a.emitDone(kind, version, false, err.Error()+"（中间文件已清理）")
		return
	}
	msg := fmt.Sprintf("✔ %s 安装完成", runtimeLabel(kind))
	if activated, aerr := a.autoActivateAfterInstall(kind, version); aerr != nil {
		logf("安装后自动启用失败: %v", aerr)
	} else if activated != "" {
		logf("%s 安装后自动启用: %s", kind, activated)
		msg = fmt.Sprintf("✔ %s %s 安装完成，已自动启用", runtimeLabel(kind), activated)
	}
	a.emitDone(kind, version, true, msg)
	a.notifyChanged()
}

// autoActivateAfterInstall 分区当前没有生效版本时，自动启用刚装好的版本；
// 已有生效版本则不动，避免把用户切好的版本顶掉。返回被启用的版本号（未操作为空）。
func (a *App) autoActivateAfterInstall(kind, requested string) (string, error) {
	if linkUsable(kind, currentLink(kind)) {
		return "", nil
	}
	ledger, err := LoadLedger()
	if err != nil {
		return "", err
	}
	version := requested
	if _, ok := ledger.FindEntry(kind, version); !ok {
		// Java 下载传进来的是大版本（21），账本里登记的是 21.0.6；
		// JDK 8 登记为官方写法 1.8.0_504，前缀要按 1.8. 匹配
		version = ""
		for _, e := range *ledger.entries(kind) {
			if versionMatchesMajor(e.Version, requested) {
				version = e.Version
				break
			}
		}
		if version == "" {
			return "", fmt.Errorf("账本中未找到刚安装的 %s %s", runtimeLabel(kind), requested)
		}
	}
	res := switchTo(currentLink(kind), kind, version)
	if !res.OK {
		return "", errors.New(res.Detail)
	}
	return version, nil
}

// installJava 下载 Temurin 指定大版本最新 GA 并安装。
func (a *App) installJava(feature string) error {
	task := getTask("java")
	if task == nil {
		return errors.New("任务未启动")
	}
	a.emitPhase("java", feature, "resolve", -1)
	asset, err := fetchJavaAsset(feature)
	if err != nil {
		return err
	}
	// 与「添加已有版本」保持一致：去掉构建号后缀（21.0.6+7 → 21.0.6），
	// 否则同一个 JDK 会以两个版本号重复出现在列表里。
	ver := strings.SplitN(asset.Version, "+", 2)[0]
	if ver == "" {
		ver = asset.Version
	}
	task.dirBase = sanitizeName(ver)
	dest, err := selfHostDir("java", ver)
	if err != nil {
		return err
	}
	zipPath := filepath.Join(archiveDir("java"), asset.FileName)
	task.zipPath = zipPath
	if err := a.downloadFile(task, asset.URL, zipPath, "java", ver); err != nil {
		return err
	}
	if asset.SHA256 != "" {
		if err := a.verifyFile(task, zipPath, asset.SHA256, "java", ver); err != nil {
			task.cleanup() // 校验失败的文件没有保留价值
			return err
		}
	}
	root, err := a.extractRuntime(task, zipPath, "java", ver, "bin\\java.exe")
	if err != nil {
		if task.canceled() {
			task.cleanup()
		}
		return err
	}
	if task.canceled() {
		task.cleanup()
		return context.Canceled
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := os.Rename(root, dest); err != nil {
		return fmt.Errorf("移动到目标目录失败: %w", err)
	}
	task.zipPath = "" // 安装成功，zip 完成使命（保留缓存策略：随 cleanup 语义不清理）
	_ = os.RemoveAll(task.workDir)
	task.workDir = "" // 解压内容已改名走，只剩空壳骨架
	return registerInstalled("java", ver, dest, zipPath)
}

// installNode 下载 npmmirror 指定版本 Node 并安装。
func (a *App) installNode(version string) error {
	task := getTask("node")
	if task == nil {
		return errors.New("任务未启动")
	}
	ver := strings.TrimPrefix(version, "v")
	if !strings.Contains(ver, ".") {
		return fmt.Errorf("Node 版本号需要完整三段（如 22.23.4），收到: %s", version)
	}
	urls := nodeDownloadURL(ver)
	name := fmt.Sprintf("node-v%s-win-x64.zip", ver)
	task.dirBase = sanitizeName(ver)
	a.emitPhase("node", ver, "resolve", -1)
	sum := nodeSHA256(urls, ver)
	if task.canceled() {
		return context.Canceled
	}

	zipPath := filepath.Join(archiveDir("node"), name)
	task.zipPath = zipPath
	var lastErr error
	for _, u := range rankCandidates(urls) {
		lastErr = a.downloadFile(task, u, zipPath, "node", ver)
		if lastErr == nil {
			break
		}
		if task.canceled() {
			return context.Canceled
		}
		logf("Node 下载失败(%s): %v，尝试下一个源", u, lastErr)
	}
	if lastErr != nil {
		return fmt.Errorf("下载失败（所有源均已尝试）: %w", lastErr)
	}
	if sum != "" {
		if err := a.verifyFile(task, zipPath, sum, "node", ver); err != nil {
			task.cleanup()
			return err
		}
	}
	root, err := a.extractRuntime(task, zipPath, "node", ver, "node.exe")
	if err != nil {
		if task.canceled() {
			task.cleanup()
		}
		return err
	}
	if task.canceled() {
		task.cleanup()
		return context.Canceled
	}
	dest, err := selfHostDirName("node", "v"+ver)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := os.Rename(root, dest); err != nil {
		return fmt.Errorf("移动到目标目录失败: %w", err)
	}
	task.zipPath = ""
	_ = os.RemoveAll(task.workDir)
	task.workDir = "" // 解压内容已改名走，只剩空壳骨架
	return registerInstalled("node", ver, dest, zipPath)
}

// installGo 下载官方 go zip 发行版并安装（镜像优先，SHA256 强校验）。
func (a *App) installGo(version string) error {
	task := getTask("go")
	if task == nil {
		return errors.New("任务未启动")
	}
	ver := strings.TrimPrefix(version, "go")
	if !strings.Contains(ver, ".") {
		return fmt.Errorf("Go 版本号需要完整版本（如 1.23.4），收到: %s", version)
	}
	a.emitPhase("go", ver, "resolve", -1)
	sum := goSHA256(ver)
	task.dirBase = sanitizeName(ver)
	if task.canceled() {
		return context.Canceled
	}
	dest, err := selfHostDir("go", ver)
	if err != nil {
		return err
	}
	urls := goDownloadURLs(ver)
	name := fmt.Sprintf("go%s.windows-amd64.zip", ver)
	zipPath := filepath.Join(archiveDir("go"), name)
	task.zipPath = zipPath
	var lastErr error
	for _, u := range rankCandidates(urls) {
		lastErr = a.downloadFile(task, u, zipPath, "go", ver)
		if lastErr == nil {
			break
		}
		if task.canceled() {
			return context.Canceled
		}
		logf("Go 下载失败(%s): %v，尝试下一个源", u, lastErr)
	}
	if lastErr != nil {
		return fmt.Errorf("下载失败（所有源均已尝试）: %w", lastErr)
	}
	if sum != "" {
		if err := a.verifyFile(task, zipPath, sum, "go", ver); err != nil {
			task.cleanup()
			return err
		}
	}
	root, err := a.extractRuntime(task, zipPath, "go", ver, "bin\\go.exe")
	if err != nil {
		if task.canceled() {
			task.cleanup()
		}
		return err
	}
	if task.canceled() {
		task.cleanup()
		return context.Canceled
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := os.Rename(root, dest); err != nil {
		return fmt.Errorf("移动到目标目录失败: %w", err)
	}
	task.zipPath = ""
	_ = os.RemoveAll(task.workDir)
	task.workDir = "" // 解压内容已改名走，只剩空壳骨架
	return registerInstalled("go", ver, dest, zipPath)
}

// installPython 下载官方 Windows 发行物并安装（镜像优先，SHA256 强校验）。
// 3.16+ 官方发行物是可携带 amd64.zip（直接解压）；更早版本是图形安装器，
// 走「/quiet 静默直装到目标目录」（会产生一条用户级卸载注册表项，不动系统 PATH）。
func (a *App) installPython(version string) error {
	task := getTask("python")
	if task == nil {
		return errors.New("任务未启动")
	}
	ver := strings.TrimPrefix(version, "v")
	if !pyRelease.MatchString(ver) {
		return fmt.Errorf("Python 版本号需要完整三段（如 3.12.7），收到: %s", version)
	}
	a.emitPhase("python", ver, "resolve", -1)
	task.dirBase = sanitizeName(ver)
	art, ok := probePythonArtifact(ver)
	if !ok {
		return fmt.Errorf("该版本没有 Windows x64 发行物（或索引站暂时不可达）: %s", ver)
	}
	sum := pythonSHA256(ver, art.Name)
	if task.canceled() {
		return context.Canceled
	}
	dest, err := selfHostDir("python", ver)
	if err != nil {
		return err
	}
	pkgPath := filepath.Join(archiveDir("python"), art.Name)
	task.zipPath = pkgPath
	var lastErr error
	for _, u := range rankCandidates(pythonDownloadURLs(ver, art.Name)) {
		lastErr = a.downloadFile(task, u, pkgPath, "python", ver)
		if lastErr == nil {
			break
		}
		if task.canceled() {
			return context.Canceled
		}
		logf("Python 发行物下载失败(%s): %v，尝试下一个源", u, lastErr)
	}
	if lastErr != nil {
		return fmt.Errorf("下载失败（所有源均已尝试）: %w", lastErr)
	}
	if sum != "" {
		if err := a.verifyFile(task, pkgPath, sum, "python", ver); err != nil {
			task.cleanup()
			return err
		}
	}
	if task.canceled() {
		task.cleanup()
		return context.Canceled
	}
	if art.Kind == "zip" { // 可携带 zip：与 Go 同流程解压改名
		root, err := a.extractRuntime(task, pkgPath, "python", ver, "python.exe")
		if err != nil {
			if task.canceled() {
				task.cleanup()
			}
			return err
		}
		if task.canceled() {
			task.cleanup()
			return context.Canceled
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.Rename(root, dest); err != nil {
			return fmt.Errorf("移动到目标目录失败: %w", err)
		}
		task.zipPath = ""
		_ = os.RemoveAll(task.workDir)
		task.workDir = "" // 解压内容已改名走，只剩空壳骨架
		return registerInstalled("python", ver, dest, pkgPath)
	}
	// 旧版 exe 安装器：静默直装到目标目录
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	task.workDir = dest // 安装中途取消/失败时整个删掉重装目录
	a.emitPhase("python", ver, "extract", -1)
	if err := runPythonInstaller(task, pkgPath, dest); err != nil {
		_ = os.RemoveAll(dest)
		task.workDir = ""
		if task.canceled() {
			return context.Canceled
		}
		return err
	}
	if task.canceled() { // 装完瞬间取消：同样清掉，保持「取消即无残留」语义
		task.cleanup()
		return context.Canceled
	}
	if _, err := os.Stat(filepath.Join(dest, "python.exe")); err != nil {
		_ = os.RemoveAll(dest)
		task.workDir = ""
		return errors.New("安装器正常退出但未产出 python.exe，安装疑似未生效")
	}
	task.workDir = ""
	task.zipPath = ""
	return registerInstalled("python", ver, dest, pkgPath)
}

// runPythonInstaller 静默执行官方安装器；task.ctx 取消时终止其进程树。
func runPythonInstaller(task *installTask, exe, target string) error {
	cmd := exec.Command(exe,
		"/quiet",
		"InstallAllUsers=0",  // 用户级安装：无需额外提权，卸载项只进 HKCU
		"Include_launcher=0", // 不装全局 py.exe 启动器（保持便携、不碰系统目录）
		"PrependPath=0",      // PATH 由本程序统一管理
		"AssociateFiles=0",   // 文件关联交给用户自己决定
		"Shortcuts=0",
		"TargetDir="+filepath.Clean(target),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动安装器失败: %w", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	select {
	case <-task.ctx.Done():
		killTree(cmd.Process.Pid)
		<-waitCh
		// 安装器可能已写好卸载项而 TargetDir 随后被我们删掉：按 InstallLocation
		// 精确匹配本次目标目录清掉那条死条目，免得「设置-应用」里留下幽灵 Python。
		n, err := purgeUninstallForDir(target)
		switch {
		case err != nil:
			logf("Python 安装器已按取消请求终止，但清理卸载注册表项失败: %v", err)
			task.note = "已终止安装器，但卸载注册表项清理失败，可在「设置-应用」中手动清理"
		case n > 0:
			logf("Python 安装器已按取消请求终止，并清理了 %d 条卸载注册表项", n)
			task.note = fmt.Sprintf("已同时清理 %d 条卸载注册表项", n)
		default:
			logf("Python 安装器已按取消请求终止（尚未写入卸载注册表项，无需清理）")
		}
		return context.Canceled
	case err := <-waitCh:
		if err != nil {
			return fmt.Errorf("官方安装器返回失败: %w（详细原因见 %s 安装日志，或尝试稍后重试）", err, filepath.Base(exe))
		}
		return nil
	}
}

// killTree 强杀进程及其全部子进程（官方安装器是 bundle，会派生引擎子进程）。
func killTree(pid int) {
	if _, err := runHidden("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)); err != nil {
		logf("终止进程树 %d 失败（可能已自行退出）: %v", pid, err)
	}
}

// installRust 下载并安装官方 Rust 工具链三件套（rustc/cargo/rust-std）。
// 官方 dist 按组件分 tar.gz 发行，各自剥掉顶层包裹目录解压到同一目录合并为
// 标准工具链布局；SHA256 取自官方清单强校验，rsproxy.cn 镜像优先。
func (a *App) installRust(version string) error {
	task := getTask("rust")
	if task == nil {
		return errors.New("任务未启动")
	}
	ver := strings.TrimPrefix(version, "v")
	if !rustVersion.MatchString(ver) {
		return fmt.Errorf("Rust 版本号需要 semver 三段（如 1.88.0），收到: %s", version)
	}
	a.emitPhase("rust", ver, "resolve", -1)
	task.dirBase = sanitizeName(ver)
	files, err := rustFetchBundle(ver)
	if err != nil {
		return err
	}
	if task.canceled() {
		return context.Canceled
	}
	dest, err := selfHostDir("rust", ver)
	if err != nil {
		return err
	}
	workDir := filepath.Join(runtimesDir("rust"), ".tmp-"+sanitizeName(ver))
	task.workDir = workDir
	_ = os.RemoveAll(workDir)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		pkgPath := filepath.Join(archiveDir("rust"), f.Name)
		task.zipPath = pkgPath
		var lastErr error
		for _, u := range rankCandidates(rustURLCandidates(f.URL)) {
			lastErr = a.downloadFile(task, u, pkgPath, "rust", ver)
			if lastErr == nil {
				break
			}
			if task.canceled() {
				return context.Canceled
			}
			logf("Rust 组件下载失败(%s): %v，尝试下一个源", u, lastErr)
		}
		if lastErr != nil {
			return fmt.Errorf("%s 下载失败（所有源均已尝试）: %w", f.Name, lastErr)
		}
		if f.SHA256 != "" {
			if err := a.verifyFile(task, pkgPath, f.SHA256, "rust", ver); err != nil {
				task.cleanup()
				return err
			}
		}
		a.emitProgressFile("rust", ver, -1)
		if err := extractTarGz(task.ctx, pkgPath, workDir); err != nil {
			if task.canceled() {
				task.cleanup()
				return context.Canceled
			}
			return fmt.Errorf("解压 %s 失败: %w", f.Name, err)
		}
	}
	// 三件套合并完整性校验：rust-std 缺失最隐蔽（rustc 能跑但一编译就报找不到 std）
	for _, rel := range []string{
		filepath.Join("bin", "rustc.exe"),
		filepath.Join("bin", "cargo.exe"),
		filepath.Join("lib", "rustlib", rustTarget, "lib"),
	} {
		if _, err := os.Stat(filepath.Join(workDir, rel)); err != nil {
			task.cleanup()
			return fmt.Errorf("解压完成但缺少 %s，工具链不完整", rel)
		}
	}
	if task.canceled() {
		task.cleanup()
		return context.Canceled
	}
	if err := os.Rename(workDir, dest); err != nil {
		return fmt.Errorf("移动到目标目录失败: %w", err)
	}
	task.workDir = ""
	task.zipPath = ""
	return registerInstalled("rust", ver, dest, "")
}

// extractTarGz 解压 .tar.gz 到 dest，剥掉包内单层包裹目录（如 rustc-1.99.1-<triple>/），
// 以便多个组件包合并进同一工具链目录。防路径穿越、拒绝绝对路径，ctx 取消在条目边界中断。
func extractTarGz(ctx context.Context, archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(dest)
	for {
		if ctx.Err() != nil {
			return context.Canceled
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(filepath.ToSlash(hdr.Name))
		if strings.HasPrefix(name, "/") || name == "." || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("压缩包包含非法路径条目: %s", hdr.Name)
		}
		i := strings.Index(name, "/")
		if i < 0 {
			continue // 顶层包裹目录/文件本身，剥层后无内容
		}
		name = name[i+1:]
		if name == "" || name == "." {
			continue
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(name))
		if target != cleanDest && !isUnder(cleanDest, target) {
			return fmt.Errorf("压缩包包含非法路径条目: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := extractOneFile(tr, target); err != nil {
				return err
			}
		default: // 官方包不含符号链接/设备条目，保守跳过
			logf("跳过 Rust 压缩包中的非常规条目: %s", hdr.Name)
		}
	}
}

// extractOneFile 把 tar 条目当前内容写到目标文件（extractTarGz 在条目边界检查取消）。
func extractOneFile(r io.Reader, target string) error {
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	buf := make([]byte, 256*1024)
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// taskCleanupBase 失败/取消清理缓存包时的版本归属名：优先用安装流程解析出的
// 真实版本目录名（如 Java 大版本请求 21 → 实际 21.0.6），避免短版本串误删其它版本缓存。
func taskCleanupBase(task *installTask, requested string) string {
	if task != nil && task.dirBase != "" {
		return task.dirBase
	}
	return sanitizeName(requested)
}

// selfHostDir 计算自下载版本的安装目录（目录名 = 版本号安全化）。
func selfHostDir(kind, version string) (string, error) {
	return selfHostDirName(kind, sanitizeName(version))
}

// selfHostDirName 计算自下载版本的安装目录（dirName 为最终目录名）。
// 目录已存在时查账本：账本引用它 → 按重复安装拒绝；账本没引用 → 视为上次
// 「解压成功但账本保存失败」留下的孤儿目录，记日志删除后继续全新安装，
// 否则该目录会永久挡住这个版本的重装。
func selfHostDirName(kind, dirName string) (string, error) {
	dest := filepath.Join(runtimesDir(kind), dirName)
	if _, err := os.Stat(dest); err == nil {
		if ledgerRefsPath(dest) {
			return "", fmt.Errorf("目录已存在，疑似版本已安装: %s", dest)
		}
		logf("发现账本未登记的孤儿目录（疑似上次安装登记失败残留），清除后重装: %s", dest)
		if err := os.RemoveAll(dest); err != nil {
			return "", fmt.Errorf("清理孤儿目录失败: %w", err)
		}
	}
	return dest, nil
}

// ledgerRefsPath 报告账本中是否有版本条目引用 dir（Windows 路径不区分大小写）。
// 账本读取失败时保守返回 true，宁可拒绝清理也不误删。
func ledgerRefsPath(dir string) bool {
	l, err := LoadLedger()
	if err != nil {
		return true
	}
	if l == nil {
		return false
	}
	all := append(append(append(append(append([]Entry{}, l.Java...), l.Node...), l.Go...), l.Python...), l.Rust...)
	want := filepath.Clean(dir)
	for _, e := range all {
		if strings.EqualFold(filepath.Clean(e.Path), want) {
			return true
		}
	}
	return false
}

// sanitizeName 版本号转安全目录名。
func sanitizeName(s string) string {
	repl := map[string]string{"/": "_", "\\": "_", ":": "_", "*": "_", "?": "_", `"`: "_", "<": "_", ">": "_", "|": "_", "+": "_"}
	var b strings.Builder
	for _, r := range s {
		if r < 32 {
			b.WriteByte('_')
			continue
		}
		if rep, bad := repl[string(r)]; bad {
			b.WriteString(rep)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// registerInstalled 安装成功后登记账本（zip 缓存保留在 downloads，供离线重装）。
// 账本保存失败按「失败零残留」铁律当场回滚：删除已解压版本目录与本次缓存包，
// 不留孤儿目录（selfHostDirName 的孤儿自愈保留作断电/强杀场景的最后防线）。
func registerInstalled(kind, version, dest, zipPath string) error {
	if err := updateLedger(func(l *Ledger) error {
		l.AddEntry(kind, version, dest, "download")
		return nil
	}); err != nil {
		logf("账本保存失败，回滚安装产物（%s %s）: %v", kind, version, err)
		if rerr := os.RemoveAll(dest); rerr != nil {
			logf("回滚删除版本目录 %s 失败（启动清扫兜底）: %v", dest, rerr)
		}
		if zipPath != "" {
			if rerr := os.Remove(zipPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				logf("回滚删除缓存包 %s 失败（启动清扫兜底）: %v", zipPath, rerr)
			}
		} else {
			removeVersionZips(kind, filepath.Base(dest)) // Rust 三件套等多包缓存按版本目录名清除
		}
		return fmt.Errorf("账本保存失败，本次安装已回滚: %w", err)
	}
	// V59 时机2：该分区第一次可用（PATH 还没有入口条目）时静默补位接管，
	// 无需等下次重启程序才生效
	ensureTakeover("安装完成 " + runtimeLabel(kind) + " " + version)
	return nil
}

// archiveKindForName 按官方包文件名判定所属语言分区（下载缓存迁移用）；认不出返回空串。
func archiveKindForName(name string) string {
	n := strings.ToLower(strings.TrimSuffix(name, ".part"))
	switch {
	case strings.HasPrefix(n, "openjdk"):
		return "java"
	case strings.HasPrefix(n, "node-"):
		return "node"
	case strings.HasPrefix(n, "go") && strings.Contains(n, ".windows-"):
		return "go"
	case strings.HasPrefix(n, "python-"):
		return "python"
	case rustCacheName(n):
		return "rust"
	}
	return ""
}

// migrateDownloadsToArchives 一次性迁移：把旧下载目录 runtimes\downloads 里的
// 官方缓存文件按语言搬进约定的 archives\{语言}\。认不出归属的文件留在原地并记日志；
// 目标已存在同名文件时保留新位置版本、删除旧位置副本；源目录清空后删除目录。
// 仅应在启动阶段（无下载任务）调用。返回迁移文件数。
func migrateDownloadsToArchives() int {
	old := runtimesDir("downloads")
	entries, err := os.ReadDir(old)
	if err != nil {
		return 0
	}
	var n int
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		kind := archiveKindForName(e.Name())
		if kind == "" {
			logf("下载目录迁移：无法识别归属，留在原地 %s", e.Name())
			continue
		}
		dst := archiveDir(kind)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			logf("下载目录迁移：创建 %s 失败（保留原位置）: %v", dst, err)
			continue
		}
		src := filepath.Join(old, e.Name())
		target := filepath.Join(dst, e.Name())
		if _, err := os.Stat(target); err == nil {
			if os.Remove(src) == nil {
				logf("下载目录迁移：新位置已有同名文件，删除旧位置副本 %s", e.Name())
			}
			continue
		}
		if err := os.Rename(src, target); err != nil {
			logf("下载目录迁移失败（保留原位置）%s: %v", e.Name(), err)
			continue
		}
		logf("下载目录迁移: %s → %s", e.Name(), dst)
		n++
	}
	if rest, err := os.ReadDir(old); err == nil && len(rest) == 0 {
		if os.Remove(old) == nil {
			logf("旧下载目录已清空并删除: %s", old)
		}
	}
	return n
}

// sweepTempFiles 清扫历史任务残留：archives\{语言}\ 与新/旧下载目录里的 .part 半截文件、
// 账本中已不存在版本的孤儿官方包、runtimes\{kind} 顶层的 .tmp-* 解压目录。
// 成功安装的官方包保留在 archives\{语言}\ 作离线重装缓存。只碰顶层，
// 不触碰已安装版本目录内部（如 JDK 自带的 lib\src.zip），也绝不删除用户
// 自行整理的非官方命名压缩包（如纯版本号命名的 17.0.6.zip）。
// 仅应在没有下载任务运行时（启动阶段）调用。返回清理条目数。
func sweepTempFiles() int {
	var n int
	// 已安装版本的目录名集合：官方包文件名含其一（或其别名）即视为有效缓存，予以保留
	keep := map[string]bool{}
	if l, err := LoadLedger(); err == nil {
		for _, e := range append(append(append(append(append([]Entry{}, l.Java...), l.Node...), l.Go...), l.Python...), l.Rust...) {
			if base := strings.ToLower(filepath.Base(e.Path)); base != "" && base != "." {
				keep[base] = true
			}
		}
	}
	dirs := []string{}
	for _, k := range kinds {
		dirs = append(dirs, archiveDir(k))
	}
	dirs = append(dirs, runtimesDir("downloads")) // 旧下载位置：迁移完成后的过渡期继续清扫
	for _, dl := range dirs {
		entries, err := os.ReadDir(dl)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := strings.ToLower(e.Name())
			del := strings.HasSuffix(name, ".part") // 半截文件永远无价值（仅程序自己产生）
			if !del && officialCacheName(name) {
				del = !zipBelongsInstalled(name, keep) // 官方命名的孤儿包才删（含 Python 安装器）
			}
			if del && os.Remove(filepath.Join(dl, e.Name())) == nil {
				n++
			}
		}
	}
	for _, kind := range kinds {
		entries, err := os.ReadDir(runtimesDir(kind))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), ".tmp-") {
				if os.RemoveAll(filepath.Join(runtimesDir(kind), e.Name())) == nil {
					n++
				}
			}
		}
	}
	return n
}

// officialCacheName 是否官方下载产物的命名形态（Temurin/Node/Go/Python/Rust 组件），
// 含程序自产 .part 半截文件。只有这些命名才参与孤儿清理，
// 用户放进 archives\{语言}\ 的自命名压缩包（如 17.0.6.zip）永不受影响。
func officialCacheName(name string) bool {
	base := strings.TrimSuffix(name, ".part")
	return strings.HasPrefix(base, "openjdk") || strings.HasPrefix(base, "node-") ||
		strings.HasPrefix(base, "go") && strings.Contains(base, ".windows-") ||
		strings.HasPrefix(base, "python-") || rustCacheName(base)
}

// rustCacheName 是否 Rust 组件下载缓存文件名（工具链三件套 + 可选组件的 tar.gz）。
func rustCacheName(name string) bool {
	for _, p := range []string{"rustc-", "cargo-", "rust-std-", "clippy-", "rustfmt-", "rust-src-"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// versionMatchesMajor 账本登记版本 ver 是否属于大版本 major：
// 常规 21 → 21.0.4；JDK 8 官方写法 1.8.0_504 → 也属于大版本 8。
func versionMatchesMajor(ver, major string) bool {
	return strings.HasPrefix(ver, major+".") || strings.HasPrefix(ver, "1."+major+".")
}

// jdk8VerRe JDK 8 登记版本号（1.8.0_504），用于取 zip 文件名里的 8u504 别名。
var jdk8VerRe = regexp.MustCompile(`^1\.8\.0_(\d+)$`)

// versionZipAliases 返回版本目录名在官方包文件名里可能出现的全部写法
// （不区分大小写），供缓存包归属匹配。JDK 8 特例：目录名 1.8.0_504，
// 但 Temurin zip 名写作 ...hotspot_8u504b01.zip，不含点号形式必须加别名，
// 否则离线缓存会被启动清扫当成孤儿误删。
func versionZipAliases(base string) []string {
	alias := []string{base, strings.ReplaceAll(base, ".", "-")}
	if m := jdk8VerRe.FindStringSubmatch(base); m != nil {
		alias = append(alias, "8u"+m[1])
	}
	return alias
}

// zipBelongsInstalled 判断 zip 文件名是否属于某个已登记版本：
// Temurin 名含版本目录名（如 25.0.5_8），Node 名含 v+版本（如 v22.20.0）。
func zipBelongsInstalled(zipName string, keep map[string]bool) bool {
	for base := range keep {
		for _, a := range versionZipAliases(base) {
			if a != "" && strings.Contains(zipName, a) {
				return true
			}
		}
	}
	return false
}

// removeVersionZips 删除指定语言下载缓存目录（archives\{kind}\，含旧 downloads 位置）
// 中属于某版本（目录名）的离线缓存包。归属判定与 zipBelongsInstalled 同规则：
// 文件名含版本目录名或其别名（不区分大小写），且必须是官方命名形态——
// 用户自整理的压缩包永不受影响。返回成功删除的数量；单文件失败仅记日志。
func removeVersionZips(kind, dirBase string) int {
	if dirBase == "" || dirBase == "." || dirBase == string(filepath.Separator) {
		return 0
	}
	base := strings.ToLower(dirBase)
	aliases := versionZipAliases(base)
	dirs := []string{archiveDir(kind), runtimesDir("downloads")} // 后者为旧下载位置（迁移过渡期）
	var n int
	for _, dl := range dirs {
		entries, err := os.ReadDir(dl)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := strings.ToLower(e.Name())
			hit := false
			if officialCacheName(name) {
				for _, a := range aliases {
					if a != "" && strings.Contains(name, a) {
						hit = true
						break
					}
				}
			}
			if !hit {
				continue
			}
			if err := os.Remove(filepath.Join(dl, e.Name())); err != nil {
				logf("删除离线缓存包失败（忽略）: %s %v", e.Name(), err)
				continue
			}
			n++
		}
	}
	return n
}

// downloadFile 下载 url 到 dest，实时推送进度，支持取消；GitHub 链接自动镜像优先。
func (a *App) downloadFile(task *installTask, url, dest, kind, version string) error {
	a.emitPhase(kind, version, "download", -1)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	var lastErr error
	// 测速重排：Java 的 Temurin 资产地址在 GitHub，mirrorCandidates 给的是
	// 「gh-proxy 前置 + 原始地址」，实际速度差异很大，交给 rankCandidates 择优。
	for _, candidate := range rankCandidates(mirrorCandidates(url)) {
		lastErr = downloadOnce(task.ctx, candidate, dest, func(recv, total int64) {
			a.emitProgress(kind, version, recv, total)
		})
		if lastErr == nil {
			return nil
		}
		if task.canceled() {
			return context.Canceled
		}
		logf("下载失败(%s): %v", candidate, lastErr)
	}
	return fmt.Errorf("下载失败: %w", lastErr)
}

// downloadOnce 单次下载到临时文件后原子改名，避免半截文件污染缓存。
// ctx 取消时立即中断传输并删除 .part。
func downloadOnce(ctx context.Context, url, dest string, onProgress func(recv, total int64)) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: sharedTransport()}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("下载超时（超过 30 分钟未完成），请检查网络或稍后重试")
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp := dest + ".part"
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer f.Close()

	var received int64
	lastEmit := time.Now()
	buf := make([]byte, 256*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = os.Remove(tmp)
				return werr
			}
			received += int64(n)
			if time.Since(lastEmit) > 250*time.Millisecond {
				lastEmit = time.Now()
				onProgress(received, resp.ContentLength)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = os.Remove(tmp)
			// 区分「30 分钟墙钟超时」与「用户取消」：超时必须报真实错误，
			// 否则 doInstall 会误走取消分支清掉 zip 缓存并提示"已取消下载"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return errors.New("下载超时（超过 30 分钟未完成），请检查网络或稍后重试")
			}
			if ctx.Err() != nil {
				return context.Canceled
			}
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	onProgress(received, resp.ContentLength)
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// verifyFile 校验文件 SHA256。
func (a *App) verifyFile(task *installTask, path, want, kind, version string) error {
	if task.canceled() {
		return context.Canceled
	}
	a.emitPhase(kind, version, "verify", -1)
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("SHA256 校验失败（下载包可能损坏或被劫持）\n期望 %s\n实际 %s", want, got)
	}
	return nil
}

// extractRuntime 解压 zip 到临时目录并定位包含 marker 的运行时根目录。
// marker 为运行时根内的相对路径（文件系统形式）。
func (a *App) extractRuntime(task *installTask, zipPath, kind, version, marker string) (string, error) {
	a.emitPhase(kind, version, "extract", -1)
	workDir := filepath.Join(runtimesDir(kind), ".tmp-"+sanitizeName(version))
	task.workDir = workDir // 登记给取消清理用
	_ = os.RemoveAll(workDir)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return "", err
	}
	if err := extractZip(task.ctx, zipPath, workDir, func(done, total int64) {
		pct := -1.0
		if total > 0 {
			pct = float64(done) / float64(total) * 100
		}
		a.emitProgressFile(kind, version, pct)
	}); err != nil {
		_ = os.RemoveAll(workDir)
		if task.canceled() {
			return "", context.Canceled
		}
		return "", fmt.Errorf("解压失败: %w", err)
	}
	root, err := findRuntimeRoot(workDir, marker)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return "", err
	}
	return root, nil
}

// extractZip 解压 zip 到 dest，带 zip-slip 防护（拒绝穿越目标目录的条目），
// ctx 取消时在下一个条目边界中断。
func extractZip(ctx context.Context, zipPath, dest string, onProgress func(done, total int64)) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	var total int64
	for _, f := range r.File {
		total += int64(f.UncompressedSize64)
	}
	var done int64
	cleanDest := filepath.Clean(dest)
	for _, f := range r.File {
		if ctx.Err() != nil {
			return context.Canceled
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(f.Name))
		// zip-slip 防护：解压目标必须仍在 dest 之内
		if target != cleanDest && !isUnder(cleanDest, target) {
			return fmt.Errorf("压缩包包含非法路径条目: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := extractOne(f, target, &done); err != nil {
			return err
		}
	}
	onProgress(total, total)
	return nil
}

func extractOne(f *zip.File, target string, done *int64) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	buf := make([]byte, 256*1024)
	for {
		n, rerr := rc.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			*done += int64(n)
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// findRuntimeRoot 在解压目录内找包含 marker（如 bin\java.exe）的目录，
// Temurin / Node 的 zip 都是单层包裹目录（jdk-xx / node-vxx-win-x64）。
func findRuntimeRoot(dir, marker string) (string, error) {
	if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
		return dir, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		if _, err := os.Stat(filepath.Join(sub, marker)); err == nil {
			return sub, nil
		}
	}
	mk := strings.ReplaceAll(marker, `\`, "/")
	return "", fmt.Errorf("解压后未找到 %s，压缩包结构不符合预期", mk)
}

// ---------- 事件推送 ----------

func (a *App) emitPhase(kind, version, phase string, pct float64) {
	a.emitProgressEvt(ProgressEvent{Kind: kind, Version: version, Phase: phase, Percent: pct})
}

func (a *App) emitProgress(kind, version string, recv, total int64) {
	pct := -1.0
	if total > 0 {
		pct = float64(recv) / float64(total) * 100
	}
	a.emitProgressEvt(ProgressEvent{Kind: kind, Version: version, Phase: "download",
		Percent: pct, Received: recv, Total: total})
}

func (a *App) emitProgressFile(kind, version string, pct float64) {
	a.emitProgressEvt(ProgressEvent{Kind: kind, Version: version, Phase: "extract", Percent: pct})
}

func (a *App) emitProgressEvt(ev ProgressEvent) {
	uiInstallProgress(ev)
}

func (a *App) emitDone(kind, version string, ok bool, detail string) {
	uiInstallDone(kind, version, ok, detail)
}
