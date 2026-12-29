package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

// App 应用核心状态：扫描/接管/下载等操作的宿主对象。
// 原生 UI 直接调用其方法（旧 Wails 版通过前端绑定调用，方法签名保持不变）。
type App struct {
	win *mygo.Window // 主窗口（WhenReady 后创建；后端协程经它刷新界面）
	st  uiState      // 界面状态（仅主线程读写；工作协程一律经 win.Update 投递）

	sweepCount int // 启动清扫掉的下载残留数（界面挂载后查询展示）

	takeoverMu   sync.Mutex     // 保护 lastTakeover（接管协程与界面读取并发访问）
	lastTakeover TakeoverStatus // 最近一次接管/发现结果（界面挂载后补拉）
}

// TakeoverStatus 最近一次接管/发现的结果快照。
// takeover 结果回调可能早于界面挂载而丢失（与 SweepInfo 同一教训），
// 界面挂载后调 LastTakeover 补拉，用于横幅展示与失败重试入口。
type TakeoverStatus struct {
	Recorded bool   `json:"recorded"` // 是否已有结果（false=接管协程还没跑到）
	OK       bool   `json:"ok"`
	Detail   string `json:"detail"`
}

// NewApp creates a new App application struct
func NewApp() *App {
	return &App{}
}

// SweepInfo 返回本次启动清理的历史下载残留数。
func (a *App) SweepInfo() int { return a.sweepCount }

// LastTakeover 返回最近一次接管/发现结果（无则 Recorded=false）。
func (a *App) LastTakeover() TakeoverStatus {
	a.takeoverMu.Lock()
	defer a.takeoverMu.Unlock()
	return a.lastTakeover
}

// emitTakeover 记录接管结果并推送界面回调（记录与推送永不脱节）。
func (a *App) emitTakeover(ok bool, detail string) {
	a.takeoverMu.Lock()
	a.lastTakeover = TakeoverStatus{Recorded: true, OK: ok, Detail: detail}
	a.takeoverMu.Unlock()
	uiTakeoverDone(a.lastTakeover)
}

// appRef 供包级函数（如 ensureTakeover）回发界面事件与刷新通知用。
var appRef *App

// prepare 在窗口创建前执行：目录迁移、启动清扫，并拉起自动接管协程。
// （旧版的 startup 回调：彼时依赖 WebView 上下文，现在纯 Go 初始化即可。）
func (a *App) prepare() {
	appRef = a
	a.st.init()
	// 先把旧下载目录的官方缓存搬进约定的 archives\{语言}\，再做迁移与清扫
	if n := migrateDownloadsToArchives(); n > 0 {
		logf("启动迁移：%d 个下载缓存已归位 archives 目录", n)
	}
	// 先把历史 JDK 8 版本号迁移成官方写法，再做清扫：缓存包归属按新版本名/别名匹配才不会误删
	if n := migrateLegacyJava8Names(); n > 0 {
		logf("启动迁移：%d 个 JDK 8 条目已规范化为 1.8.0_x 写法", n)
	}
	// 此时必然无下载任务：先清掉历史遗留的 zip/.part/.tmp-* 缓存
	if n := sweepTempFiles(); n > 0 {
		a.sweepCount = n
		logf("启动清扫：清理了 %d 个下载残留文件/目录", n)
	}
	logf("prepare: 初始化完成，启动自动接管协程")
	go a.autoTakeover()
}

// OpenPath 在资源管理器中打开路径：目录直接打开，文件定位选中；不存在返回错误说明。
func (a *App) OpenPath(path string) string {
	p := filepath.Clean(path)
	fi, err := os.Stat(p)
	if err != nil {
		return "路径不存在: " + path
	}
	// 必须以正常 GUI 方式启动 explorer：不能加 HideWindow，
	// 否则 STARTUPINFO 的 SW_HIDE 会传染给资源管理器窗口，导致“点了没窗口出来”。
	// explorer 成功时也返回非零退出码，故只拉起不等待、忽略其退出错误。
	args := []string{p}
	if !fi.IsDir() {
		args = []string{"/select,", p}
	}
	cmd := exec.Command("explorer.exe", args...)
	if err := cmd.Start(); err != nil {
		return "打开资源管理器失败: " + err.Error()
	}
	return ""
}

// autoTakeover 启动时若检测到尚未接管，自动完成一次接管（备份原值→替换旧入口→广播），
// 结果经界面回调写入界面日志，无需用户手动操作。
func (a *App) autoTakeover() {
	defer func() {
		if r := recover(); r != nil {
			logf("autoTakeover panic: %v\n%s", r, debug.Stack())
		}
	}()
	// 发现 + 首次扫描要逐个执行 node.exe -v / java -version 探测，可能持续数秒：
	// 全程置 scanning 态，空态区显示转圈加载卡、扫描按钮显示「扫描中…」，
	// 避免版本出现前的空白被当成程序卡死。
	a.uiSet(func() { a.st.scanning = true })
	defer a.uiSet(func() { a.st.scanning = false })
	// 全新使用者：账本为空时先从系统环境变量把已装运行时登记进来（不需要管理员权限）。
	// 没有这一步，「从 PATH 导入旧版本」的逻辑（只存在于接管流程内）永远不会执行，
	// 首启看到的就是五个空列表，像程序坏了。
	imported := discoverIfEmpty()
	if len(imported) > 0 {
		a.emitTakeover(true,
			fmt.Sprintf("发现 %d 个本机已装运行时（来自 PATH / JAVA_HOME），已列入列表：未改动任何环境变量", len(imported)))
		a.notifyChanged()
	}
	if !isElevated() {
		logf("自动接管跳过：非管理员运行")
		a.emitTakeover(false, "尚未接管环境变量：需要管理员权限（正常双击本程序即满足）")
		return
	}
	// 用户显式「恢复原环境」后不再自动接管，否则回滚等于白做
	if LoadSettings().TakeoverOff {
		logf("自动接管跳过：用户已选择恢复原环境")
		return
	}
	if !scanAll(true).NeedsTakeover {
		// 已接管：顺手清掉失效的自有 PATH 条目（入口 junction 被删、版本删光等残留）
		if n := pruneDeadOwnEntries(); n > 0 {
			a.emitTakeover(true, fmt.Sprintf("已清理 %d 条失效的 PATH 条目", n))
			a.notifyChanged()
		}
		// 入口链接丢失（异常状态）自动重建
		if repairLinks() {
			a.emitTakeover(true, "检测到切换入口缺失，已自动重建（详见运行日志）")
			a.notifyChanged()
		}
		return
	}
	// 本轮刚做完首启导入：先让用户在列表里看到东西，不在这一次动系统环境变量。
	// 接管交给界面上的「立即接管」或下次启动的自动接管（那时用户已经知道程序管的是哪些版本）。
	if len(imported) > 0 {
		logf("首启仅导入 %d 个版本，本轮不接管环境变量", len(imported))
		return
	}
	logf("启动自动接管环境变量…")
	res := takeoverCore()
	a.emitTakeover(res.OK, res.Detail)
	if res.OK {
		a.notifyChanged()
	}
}

// ScanAll 全量扫描账本 + junction + 系统环境变量状态，供界面渲染。
func (a *App) ScanAll() ScanResult {
	return scanAll(isElevated())
}

// ListRemoteJava 远程可下载 JDK 列表（Eclipse Temurin）。force=true 绕过会话缓存。
func (a *App) ListRemoteJava(force bool) RemoteList {
	return logRemoteFail(cachedRemote("java", force, ListRemoteJava))
}

// ListRemoteNode 远程可下载 Node 列表（npmmirror）。
func (a *App) ListRemoteNode(force bool) RemoteList {
	return logRemoteFail(cachedRemote("node", force, ListRemoteNode))
}

// ListRemoteGo 远程可下载 Go 列表（google.cn 镜像 / go.dev 官方）。
func (a *App) ListRemoteGo(force bool) RemoteList {
	return logRemoteFail(cachedRemote("go", force, ListRemoteGo))
}

// ListRemotePython 远程可下载 Python 列表（npmmirror / python.org ftp）。
func (a *App) ListRemotePython(force bool) RemoteList {
	return logRemoteFail(cachedRemote("python", force, ListRemotePython))
}

// ListRemoteRust 远程可下载 Rust 列表（rsproxy.cn 镜像 / static.rust-lang.org 官方）。
func (a *App) ListRemoteRust(force bool) RemoteList {
	return logRemoteFail(cachedRemote("rust", force, ListRemoteRust))
}

// logRemoteFail 列表失败时：完整原因（含 URL、超时细节、代理状况）写日志，
// 界面只留一句人话 + 可操作的排障提示（Hint）。
func logRemoteFail(l RemoteList) RemoteList {
	if !l.OK {
		l.Hint = proxyEnvHint()
		logf("远程列表获取失败: %s %s", l.Error, proxyEnvHint())
	}
	return l
}

// OpenExternal 在系统浏览器打开外部链接（仅放行 https，供界面「了解更多」用）。
func (a *App) OpenExternal(url string) {
	if strings.HasPrefix(url, "https://") {
		if err := mygo.Shell.OpenExternal(url); err != nil {
			logf("打开外部链接失败: %v", err)
		}
	}
}

// notifyChanged 操作完成后主动通知界面刷新（界面也可自行重扫）。
func (a *App) notifyChanged() {
	uiChanged()
}
