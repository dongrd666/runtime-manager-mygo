package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// logRow 一条界面日志（对应旧版前端 logs 数组元素）。
type logRow struct {
	t     string // HH:MM:SS
	msg   string
	level string // info | ok | err
	kind  string // 分区或 "general"
}

// confirmReq 自定义二次确认对话框的请求与结果回传。
// 工作协程经 askConfirm 挂起等待，视图里的对话框按钮把结果写回 result。
type confirmReq struct {
	title       string
	message     string
	confirmText string
	danger      bool
	left        bool // 正文左对齐（清单类内容用，居中排版不适合多行列表）
	info        bool // 信息框：只有一个「知道了」按钮，不需要用户决策
	open        bool
	result      chan bool
}

func (r *confirmReq) resolve(ok bool) {
	if r.result != nil {
		select {
		case r.result <- ok:
		default:
		}
		r.result = nil
	}
}

// dirFB 目录配置行的瞬时反馈（4 秒自动消失）。
type dirFB struct {
	msg   string
	ok    bool
	until time.Time
}

// dlFailInfo 某分区最近一次下载失败记录：远程行就地显示红色「下载失败」胶囊，
// 点击重试；重试启动即清除，成功自然不再回来。取消不算失败。
type dlFailInfo struct {
	version string // 失败的目标版本（与远程行匹配，Java 为大版本行）
	detail  string // 完整报错（悬停提示用）
}

// matches 判断失败记录是否属于某远程列表行（与 dlRowMatches 同一匹配规则）。
func (f *dlFailInfo) matches(rowVersion string) bool {
	return dlRowMatches(&ProgressEvent{Version: f.version}, rowVersion)
}

// uiState 界面状态（原生 UI 即时模式：视图每帧从这里读，回调/协程经 win.Update 写）。
type uiState struct {
	tab  string
	scan *ScanResult // nil = 正在扫描…

	busy           bool      // 切换/移除/接管类操作进行中
	scanning       bool      // 重新扫描进行中（按钮转圈）
	metaFlashUntil time.Time // 扫描完成后标题栏时间戳脉冲提示

	// 添加已有版本：选好目录后执行 exe 探测版本号可能耗时数秒，
	// 期间在列表区显示「正在识别…」占位行，避免用户以为点击没生效
	addingKind string
	addingDir  string

	// 切换版本：重建入口 + 广播环境变量 + 静默扫描共约 1~3 秒，
	// 目标行就地显示转圈与「切换中…」药丸（与识别占位行同一视觉语言）
	switchingKind string
	switchingVer  string

	logs    []logRow
	logOpen bool

	remote        map[string]*RemoteList // nil 项=未拉取
	remoteLoading map[string]bool
	install       map[string]*ProgressEvent // 进行中的下载（按分区）
	cancelling    map[string]bool           // 取消下载防连点
	lastPhase     map[string]string         // 各分区已输出的下载阶段（避免并发日志串扰）
	dlFail        map[string]*dlFailInfo    // 各分区最近一次下载失败（红色胶囊驻留，重试成功才清除）

	takeover *struct {
		ok     bool
		detail string
	}

	// 折叠状态（旧版存 localStorage，这里进程内记忆，默认展开）
	sectionOpen map[string]bool // key: kind/section → list|remote

	gearOpen bool // 标题栏 ⚙ 菜单（接管逃生门）
	dlOpen   bool // 下载中心弹层
	cfOpen   bool // 配置体检弹层

	themeOpen bool // 标题栏外观主题 Popover（三选一分段控件）

	// 失效卸载项（取消 Python 安装时强杀官方安装器留下的死条目）。
	// 启动后台扫一次，⚙ 菜单可手动重扫；只在真的发现时才出现状态栏芯片。
	staleUninstalls []uninstallEntry
	staleScanned    int       // 本轮扫描到的卸载项总数（反馈「扫过了、确实没有」）
	staleScanning   bool      // 扫描进行中
	staleChecked    bool      // 至少完成过一次扫描
	staleCheckedAt  time.Time // 上次扫描完成时间（⚙ 菜单内联状态提示用）

	confirm *confirmReq // 非 nil = 确认对话框打开

	// 关键时刻强调：切换生效/新装入库时对应行高亮一次
	flashVer   string
	flashKind  string
	flashUntil time.Time
	flashBadge bool
	// 强调检测的上一帧快照（对应旧版 watch(status.active)/watch(versions)）
	prevActive map[string]string
	prevVers   map[string][]string

	// 入场动画（旧版 riseIn）：「已播放」记录；窗口级常驻，卡片级随页签重置
	enterSeen map[string]bool
	cardSeen  map[string]bool
	cardTab   string

	// 目录配置卡片状态（对应旧版 ToolDirsCard；全分区共享数据，按组前缀过滤展示）
	dirs      []DirGroupView // nil = 尚未加载
	dirsOpen  bool
	dirsBusy  bool
	dirInputs map[string]*dirEdit // id → 编辑中的值（指针供 TextInput 绑定）
	dirSaved  map[string]string   // id → 上次生效值（脏检测/取消回滚）
	dirFB     map[string]dirFB
	quickRoot string
	quickMsg  string
	quickErr  bool

	// 远程列表搜索过滤（kind → 过滤词；版本较多时在卡内显示搜索框）
	remoteQ map[string]*strEdit

	// 日志面板级别筛选："all"=全部（默认）| "err"=只看错误
	logFilter string

	quitting bool // 已通过退出确认，允许关闭窗口

	// 微动效状态（仅视图层，主线程读写；见 anim.go）
	ripSeq    map[uint64]int        // 按钮按压次数：每次按压驱动水波纹播放一轮
	ripOrg    map[uint64][2]float32 // 波纹原点（元素内坐标；负值=从中心扩散）
	ripDown   map[uint64]bool       // 上一帧按压态（检测按压上升沿）
	dlSeq     int                   // 下载中心打开计数（入场动画驱动）
	cfSeq     int                   // 配置体检弹层打开计数
	gearSeq   int                   // ⚙ 菜单打开计数
	themeSeq  int                   // 外观主题 Popover 打开计数（入场动画驱动）
	dlWas     bool                  // 上一帧打开态（上升沿检测）
	cfWas     bool
	gearWas   bool
	themeWas  bool
	dlJust    bool // 本次打开的首帧标记（弹层节点新建时 Jump 入场起点）
	cfJust    bool
	gearJust  bool
	themeJust bool
}

func (s *uiState) init() {
	s.tab = "java"
	s.remote = map[string]*RemoteList{}
	s.remoteLoading = map[string]bool{}
	s.install = map[string]*ProgressEvent{}
	s.cancelling = map[string]bool{}
	s.lastPhase = map[string]string{}
	s.dlFail = map[string]*dlFailInfo{}
	s.sectionOpen = map[string]bool{}
	s.prevActive = map[string]string{}
	s.prevVers = map[string][]string{}
	s.dirInputs = map[string]*dirEdit{}
	s.dirSaved = map[string]string{}
	s.dirFB = map[string]dirFB{}
	s.remoteQ = map[string]*strEdit{}
	s.logFilter = "all"
	s.ripSeq = map[uint64]int{}
	s.ripOrg = map[uint64][2]float32{}
	s.ripDown = map[uint64]bool{}
}

// secOpen 读取分区卡片折叠状态（无记录=展开，与旧版 loadOpen 一致）。
func (s *uiState) secOpen(kind, sec string) bool {
	v, ok := s.sectionOpen[kind+"."+sec]
	return !ok || v
}

func (s *uiState) toggleSec(kind, sec string) {
	k := kind + "." + sec
	s.sectionOpen[k] = !s.secOpen(kind, sec)
}

// logsFor 取某页签应显示的日志（本分区 + 通用，按级别筛选）。
func (s *uiState) logsFor(kind string) []logRow {
	var out []logRow
	for _, l := range s.logs {
		if l.kind != kind && l.kind != "general" {
			continue
		}
		if s.logFilter == "err" && l.level != "err" {
			continue
		}
		out = append(out, l)
	}
	return out
}

// activeVer 取某运行时当前使用中（junction 指向）的版本。
func activeVer(st *RuntimeStatus) string {
	if st != nil {
		for _, v := range st.Versions {
			if v.Active {
				return v.Version
			}
		}
	}
	return "未启用"
}

// takeoverBanner 接管状态横幅文案（未接管/接管失败时始终可见）。
// 返回 nil = 不显示。
func (s *uiState) takeoverBanner() (text string, bad bool, show bool) {
	sc := s.scan
	if sc == nil || sc.TakeoverOff || !sc.NeedsTakeover {
		return "", false, false
	}
	if s.takeover != nil && !s.takeover.ok {
		return "接管失败：" + s.takeover.detail, true, true
	}
	if !sc.Elevated {
		return "当前非管理员运行：无法写入系统环境变量，切换版本暂不可用（以管理员身份重新打开本程序即可）", false, true
	}
	return "环境变量尚未接管：把 PATH / JAVA_HOME / GOROOT 指向本程序入口后即可切换版本", false, true
}

// ---- 主线程/工作协程桥接 ----

// uiSet 在主线程更新界面状态并请求重绘（任意协程可调；不等待执行完成）。
func (a *App) uiSet(fn func()) {
	if a.win != nil {
		a.win.Update(fn)
		return
	}
	fn() // 窗口未创建（启动早期/离屏测试）：直接执行，否则更新会被静默丢弃
}

// uiDo 在主线程同步执行 fn 并等待其完成（仅供工作协程调用；
// 需要立刻读回界面状态或保证与后续操作的先后次序时使用。主线程勿用，会自锁）。
func (a *App) uiDo(fn func()) {
	if a.win == nil {
		fn() // 窗口未创建（prepare 阶段）：本就在主线程，直接执行
		return
	}
	done := make(chan struct{})
	a.win.Update(func() {
		defer close(done)
		fn()
	})
	<-done
}

// async 在工作协程执行阻塞操作（扫描/网络/切换），panic 落日志不炸进程。
func (a *App) async(fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logf("界面动作异常: %v", r)
			}
		}()
		fn()
	}()
}

// askConfirm 弹出确认对话框并阻塞等待用户选择（仅供工作协程调用）。
func (a *App) askConfirm(title, message, confirmText string, danger bool) bool {
	return a.askConfirmAligned(title, message, confirmText, danger, false)
}

// askConfirmAligned 同 askConfirm，left=true 时正文左对齐：用于清单类内容
// （多条注册表项/路径居中排版难以核对）。
func (a *App) askConfirmAligned(title, message, confirmText string, danger, left bool) bool {
	req := &confirmReq{title: title, message: message, confirmText: confirmText, danger: danger,
		left: left, open: true, result: make(chan bool, 1)}
	a.uiSet(func() { a.st.confirm = req })
	return <-req.result
}

// uilog 追加一条界面日志（旧版前端 log() 的等价物，主线程调用）。
func (a *App) uilog(msg, level, kind string) {
	if level == "" {
		level = "info"
	}
	if kind == "" {
		kind = "general"
	}
	t := time.Now().Format("15:04:05")
	a.st.logs = append(a.st.logs, logRow{t: t, msg: msg, level: level, kind: kind})
	if len(a.st.logs) > 400 {
		a.st.logs = a.st.logs[1:]
	}
}

// exportLogs 导出当前分区（含当前级别筛选）的界面日志到用户选择的 txt。
// 带 UTF-8 BOM，方便记事本直接打开不乱码。
func (a *App) exportLogs() {
	rows := a.st.logsFor(a.st.tab)
	if len(rows) == 0 {
		a.uilog("当前没有可导出的日志", "info", a.st.tab)
		return
	}
	kind := a.st.tab
	// 工作协程里弹保存框（与目录浏览同模式），回填与写文件不阻塞渲染
	a.async(func() {
		def := fmt.Sprintf("版本切换器日志-%s.txt", time.Now().Format("20060102-150405"))
		path := pickSavePath("导出日志", def)
		if path == "" {
			return // 用户取消
		}
		var sb strings.Builder
		sb.WriteString("\uFEFF版本切换器界面日志（分区：" + kind + "，共 " + fmt.Sprint(len(rows)) + " 条）\n")
		for _, l := range rows {
			sb.WriteString(fmt.Sprintf("%s [%s] %s\n", l.t, strings.ToUpper(l.level), l.msg))
		}
		if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
			a.uiSet(func() { a.uilog("导出日志失败: "+err.Error(), "err", kind) })
			logf("导出日志失败: %v", err)
			return
		}
		a.uiSet(func() { a.uilog(fmt.Sprintf("已导出 %d 条日志到 %s", len(rows), path), "ok", kind) })
	})
}

// clearLogs 清空界面日志环形缓冲（磁盘运行日志不动），并留一条清除标记。
func (a *App) clearLogs() {
	a.st.logs = nil
	a.uilog("界面日志已清空（磁盘运行日志不受影响）", "info", "general")
}

// ---- 界面动作（对应旧版 App.vue 的 on* 函数，交互逻辑一比一保留） ----

// refresh 全量扫描刷新。silent=false 时带视觉反馈：按钮转圈（最短 500ms）+ 时间戳脉冲。
func (a *App) refresh(silent bool) {
	a.async(func() {
		t0 := time.Now()
		if !silent {
			a.uiSet(func() { a.st.scanning = true })
		}
		res := a.ScanAll()
		ok := true
		a.uiSet(func() {
			a.st.scan = &res
			if !silent {
				a.uilog("扫描完成 @ "+res.Timestamp, "info", "")
			}
		})
		if !silent {
			if rest := 500*time.Millisecond - time.Since(t0); rest > 0 {
				time.Sleep(rest)
			}
			a.uiSet(func() {
				a.st.scanning = false
				if ok {
					a.st.metaFlashUntil = time.Now().Add(900 * time.Millisecond)
				}
			})
		}
	})
}

// fetchRemote 拉取远程可下载版本列表（force=true 绕过后端 10 分钟缓存）。
func (a *App) fetchRemote(kind string, force bool) {
	if a.st.remoteLoading[kind] {
		return
	}
	a.uiSet(func() { a.st.remoteLoading[kind] = true })
	a.async(func() {
		var list RemoteList
		switch kind {
		case "java":
			list = a.ListRemoteJava(force)
		case "node":
			list = a.ListRemoteNode(force)
		case "go":
			list = a.ListRemoteGo(force)
		case "python":
			list = a.ListRemotePython(force)
		case "rust":
			list = a.ListRemoteRust(force)
		}
		a.uiSet(func() {
			l := list
			a.st.remote[kind] = &l
			a.st.remoteLoading[kind] = false
			if l.OK {
				a.uilog(fmt.Sprintf("获取到 %d 个可下载版本", len(l.Versions)), "info", kind)
			} else {
				a.uilog("获取版本列表失败: "+l.Error, "err", kind)
			}
		})
	})
}

// syncInstalledFlags 以最新账本为准重算缓存远程列表的「已安装」标记。
func (a *App) syncInstalledFlags(kind string) {
	list := a.st.remote[kind]
	st := statusKind(a.st.scan, kind)
	if list == nil || !list.OK || st == nil {
		return
	}
	have := make([]string, 0, len(st.Versions))
	for _, v := range st.Versions {
		have = append(have, v.Version)
	}
	for i := range list.Versions {
		rv := &list.Versions[i]
		if kind == "java" {
			// java 远程列表按大版本聚合（如 "21" → 账本 "21.0.6"，JDK 8 → "1.8.0_504"）
			for _, v := range have {
				if strings.HasPrefix(v, rv.Version+".") || strings.HasPrefix(v, "1."+rv.Version+".") {
					rv.Installed = true
					break
				}
			}
		} else {
			for _, v := range have {
				if v == rv.Version {
					rv.Installed = true
					break
				}
			}
		}
	}
}

// onSwitch 切换版本（确认 → 切换 → 日志 → 静默刷新）。
func (a *App) onSwitch(kind, version string) {
	if a.st.busy {
		return
	}
	label := kindMetas[kind].label
	a.async(func() {
		if !a.askConfirm(fmt.Sprintf("切换 %s → %s", label, version),
			"将重指切换入口（current），之后新开的终端立即使用新版本；已打开的终端不受影响。", "切换", false) {
			return
		}
		a.uiSet(func() {
			a.st.busy = true
			a.st.switchingKind, a.st.switchingVer = kind, version
		})
		a.uilog(fmt.Sprintf("开始切换 %s → %s …", label, version), "info", kind)
		var res SwitchResult
		switch kind {
		case "java":
			res = a.SwitchJava(version)
		case "node":
			res = a.SwitchNode(version)
		case "go":
			res = a.SwitchGo(version)
		case "python":
			res = a.SwitchPython(version)
		case "rust":
			res = a.SwitchRust(version)
		}
		a.uiSet(func() {
			a.st.busy = false
			a.st.switchingKind, a.st.switchingVer = "", ""
			if res.OK {
				a.uilog("✅ "+res.Detail, "ok", kind)
			} else {
				a.uilog("❌ 切换失败: "+res.Detail, "err", kind)
			}
		})
		a.refresh(true)
	})
}

// onAddExisting 弹目录选择器登记外部版本。
// 成功日志由 AddExisting 在识别完成后输出（含版本号）；这里只兜底失败提示，
// 且取消选择（返回空串但没添加）不再误报「已添加」。
func (a *App) onAddExisting(kind string) {
	a.async(func() {
		err := a.AddExisting(kind)
		a.uiSet(func() {
			if err != "" {
				a.uilog("❌ "+err, "err", kind)
			}
		})
		a.refresh(true)
	})
}

// onRemove 移除版本（自下载=真删；外部登记=仅解除）。
func (a *App) onRemove(kind, version string) {
	label := kindMetas[kind].label
	st := statusKind(a.st.scan, kind)
	message := "仅解除登记，不会删除原目录。"
	if st != nil {
		for _, v := range st.Versions {
			if v.Version == version && v.Origin == "download" {
				message = "将删除其目录及缓存 zip，不可恢复。"
			}
		}
	}
	a.async(func() {
		if !a.askConfirm(fmt.Sprintf("移除 %s %s", label, version), message, "移除", true) {
			return
		}
		res := a.RemoveRuntime(kind, version)
		removed := res.OK
		a.uiSet(func() {
			if res.OK {
				a.uilog(fmt.Sprintf("✅ %s %s：%s", label, version, res.Detail), "ok", kind)
			} else {
				a.uilog("❌ 移除失败: "+res.Detail, "err", kind)
			}
		})
		a.refresh(true)
		if removed {
			a.uiSet(func() { a.syncInstalledFlags(kind) })
		}
	})
}

// onInstall 启动下载（进度经 uiInstallProgress、结果经 uiInstallDone 回流）。
func (a *App) onInstall(kind, version string) {
	a.uiSet(func() { delete(a.st.dlFail, kind) }) // 重试即刻收走红失败胶囊
	a.async(func() {
		err := a.StartInstall(kind, version)
		a.uiSet(func() {
			if err != "" {
				a.uilog("❌ "+err, "err", kind)
			} else {
				a.st.cancelling[kind] = false // 新任务开始，确保 ✕ 可用
			}
		})
	})
}

// onCancelInstall 取消下载（发出请求后禁用 ✕，任务真正结束才复位）。
func (a *App) onCancelInstall(kind string) {
	a.uiSet(func() { a.st.cancelling[kind] = true })
	a.async(func() {
		err := a.CancelInstall(kind)
		a.uiSet(func() {
			if err != "" {
				a.uilog("❌ "+err, "err", kind)
				a.st.cancelling[kind] = false // 取消未生效则恢复按钮可再次点击
			} else {
				a.uilog("已发出取消请求，正在中断并清理…", "info", kind)
			}
		})
	})
}

// onTakeover 手动接管系统环境变量（同时恢复自动接管）。
func (a *App) onTakeover() {
	a.async(func() {
		if !a.askConfirm("接管系统环境变量",
			"把 PATH / JAVA_HOME / GOROOT 指向本程序入口，此后切换版本即刻生效。接管前会自动备份原值，可随时「恢复原环境」。", "接管", false) {
			return
		}
		res := a.Takeover()
		a.uiSet(func() {
			a.st.takeover = &struct {
				ok     bool
				detail string
			}{res.OK, res.Detail}
			if res.OK {
				a.uilog("✅ "+res.Detail, "ok", "")
			} else {
				a.uilog("❌ 接管失败: "+res.Detail, "err", "")
			}
		})
		a.refresh(true)
	})
}

// onRestoreEnv 恢复接管前的系统环境变量（并关闭自动接管）。
func (a *App) onRestoreEnv() {
	a.async(func() {
		if !a.askConfirm("恢复原环境",
			"把 PATH / JAVA_HOME / GOROOT 还原为接管前的值，并停用自动接管。", "恢复", true) {
			return
		}
		res := a.RestoreEnv()
		a.uiSet(func() {
			if res.OK {
				a.uilog("✅ "+res.Detail, "ok", "")
			} else {
				a.uilog("❌ 恢复失败: "+res.Detail, "err", "")
			}
		})
		a.refresh(true)
	})
}

// onCleanDeadPaths 清理系统 PATH 中指向已失效入口的条目。
func (a *App) onCleanDeadPaths() {
	n := 0
	if a.st.scan != nil {
		n = len(a.st.scan.DeadEntries)
	}
	if n == 0 {
		return
	}
	a.async(func() {
		if !a.askConfirm(fmt.Sprintf("清理 %d 条失效的 PATH 条目", n),
			"这些条目指向已被删除或不可用的切换入口（含便携目录搬家前的旧路径），清理不会影响其他 PATH 条目。", "清理", false) {
			return
		}
		res := a.CleanDeadPaths()
		a.uiSet(func() {
			if res.OK {
				a.uilog("✅ "+res.Detail, "ok", "")
			} else {
				a.uilog("❌ 清理失败: "+res.Detail, "err", "")
			}
		})
		a.refresh(true)
	})
}

// onCleanStaleUninstall 扫描并清理指向本程序已删除运行时目录的失效注册项
// （卸载项 + 解释器注册键）。
// 来源：取消安装时强杀官方安装器、或用户手动删掉版本目录。
// manual=true（⚙ 菜单点进来）时无论有没有发现都给出弹框反馈，避免「点了没反应」。
func (a *App) onCleanStaleUninstall(manual bool) {
	if a.st.staleScanning {
		return
	}
	a.uiSet(func() { a.st.staleScanning = true })
	a.async(func() {
		list, scanned := stalePythonUninstallEntries()
		a.uiSet(func() {
			s := &a.st
			s.staleScanning, s.staleChecked, s.staleCheckedAt = false, true, time.Now()
			s.staleUninstalls, s.staleScanned = list, scanned
			if len(list) == 0 {
				a.uilog(fmt.Sprintf("未发现失效的注册残留（已扫描 %d 条注册项）", scanned), "ok", "general")
			}
		})
		if len(list) == 0 {
			if manual {
				a.showInfo("没有需要清理的残留",
					fmt.Sprintf("已扫描 %d 条注册项（卸载项与解释器注册键），没有指向本程序已删除目录的残留。", scanned))
			}
			return
		}
		const maxShow = 4
		lines := make([]string, 0, maxShow+1)
		for i, e := range list {
			if i == maxShow {
				lines = append(lines, fmt.Sprintf("… 等共 %d 条", len(list)))
				break
			}
			lines = append(lines, "· "+e.Label())
		}
		msg := "这些都是指向本程序已删除目录的死条目（取消安装被强杀或手动删目录留下），删除只影响「设置-应用」列表与解释器候选列表，不会碰仍存在的安装：\n\n" +
			strings.Join(lines, "\n")
		if !a.askConfirmAligned(fmt.Sprintf("清理 %d 条失效注册项", len(list)), msg, "清理", true, true) {
			a.uiSet(func() { a.uilog("已取消清理失效注册项，未做任何改动", "info", "general") })
			return
		}
		done, err := removeUninstallEntries(list)
		a.uiSet(func() {
			s := &a.st
			s.staleUninstalls, s.staleCheckedAt = nil, time.Now()
			if err != nil {
				a.uilog(fmt.Sprintf("❌ 已清理 %d 条，但有失败: %v", done, err), "err", "general")
				a.showInfo("部分清理失败", fmt.Sprintf("已清理 %d 条，剩余条目需要管理员权限或手动处理：\n%s", done, err))
				return
			}
			a.uilog(fmt.Sprintf("✅ 已清理 %d 条失效注册项", done), "ok", "general")
			a.showInfo("清理完成", fmt.Sprintf("已删除 %d 条指向本程序已删除目录的注册项（卸载项 / 解释器注册键）。", done))
		})
	})
}

// showInfo 弹一个只有「知道了」按钮的信息框（工作协程可直接调用，不阻塞等待）。
func (a *App) showInfo(title, message string) {
	req := &confirmReq{title: title, message: message, confirmText: "知道了",
		left: true, info: true, open: true}
	a.uiSet(func() {
		if a.st.confirm == nil {
			a.st.confirm = req
		}
	})
}

// checkStaleUninstallQuiet 启动时的静默体检：只在真发现残留时才提示。
func (a *App) checkStaleUninstallQuiet() {
	a.onCleanStaleUninstall(false)
}

// onFixConfig 修正单条体检问题（后端写前自动备份 .bak-switch）。
func (a *App) onFixConfig(it ConfigIssue) {
	a.async(func() {
		if !a.askConfirm(fmt.Sprintf("修正 %s 配置", it.Tool),
			fmt.Sprintf("%s：%s\n改为：%s\n\n修改前会自动备份原文件。", it.Key, it.Current, fixTo(&it)), "修正", false) {
			return
		}
		res := a.FixConfigIssue(it.ID)
		a.uiSet(func() {
			if res.OK {
				a.uilog("✅ 配置体检："+res.Detail, "ok", "")
			} else {
				a.uilog("❌ 配置修正失败: "+res.Detail, "err", "")
			}
		})
		a.refresh(true)
	})
}

// onFixAllConfig 一键修正全部可修项（逐条串行执行，失败不阻断后续）。
func (a *App) onFixAllConfig() {
	var items []ConfigIssue
	if a.st.scan != nil {
		for _, it := range a.st.scan.ConfigIssues {
			if it.Fix != "" {
				items = append(items, it)
			}
		}
	}
	if len(items) == 0 {
		return
	}
	a.async(func() {
		var lines []string
		for _, it := range items {
			it2 := it
			lines = append(lines, fmt.Sprintf("· %s %s → %s", it.Tool, it.Key, fixTo(&it2)))
		}
		msg := strings.Join(lines, "\n") + "\n\n修改前会自动备份原文件。"
		if !a.askConfirm(fmt.Sprintf("一键修正 %d 项配置", len(items)), msg, "全部修正", false) {
			return
		}
		done := 0
		for _, it := range items {
			res := a.FixConfigIssue(it.ID)
			if res.OK {
				done++
			} else {
				a.uiSet(func() {
					a.uilog(fmt.Sprintf("❌ %s [%s] 修正失败: %s", it.Tool, it.Key, res.Detail), "err", "")
				})
			}
		}
		level := "err"
		if done == len(items) {
			level = "ok"
		}
		a.uiSet(func() {
			a.uilog(fmt.Sprintf("✅ 配置体检批量修正完成：%d/%d 项", done, len(items)), level, "")
		})
		a.refresh(true)
	})
}

// fixCN 修正方式中文标签；fixTo 修正目标的展示文案。
var fixCN = map[string]string{"update": "修正", "relocate": "重建", "remove": "删行"}

func fixTo(i *ConfigIssue) string {
	if i.Expected != "" {
		return i.Expected
	}
	if i.Fix == "relocate" {
		return "规范目录"
	}
	return "删除该行"
}

// problemCN 体检问题类型中文描述（与旧版 problemCN 一致）。
var problemCN = map[string]string{
	"mismatch": "与环境变量不一致（环境变量生效中，此行是被遮蔽的旧值）",
	"dead":     "指向已不存在的目录",
}

// fixDesc 单条修正按钮的悬停说明。
func fixDesc(i *ConfigIssue) string {
	switch i.Fix {
	case "update":
		return "更新为环境变量生效值：" + i.Expected
	case "relocate":
		return "重建到规范目录并保持该配置指向它"
	case "remove":
		return "删除该配置行（工具将回退自己的默认位置）"
	}
	return ""
}

// failText 远程列表失败的极简文案（完整报错放悬停提示与日志）。
var netErrRe = regexp.MustCompile(`deadline|timeout|dial|EOF|reset|refused|proxy|网络`)

func failText(err string) string {
	if netErrRe.MatchString(err) {
		return "获取失败：网络不通或超时"
	}
	return "获取失败"
}

// phaseCN 进度事件 phase → 面板行内中文标签。
var phaseCN = map[string]string{"resolve": "解析中", "download": "下载中", "verify": "校验中", "extract": "安装中", "done": "收尾中"}

// phaseLogCN install:progress 阶段变化时写入日志的文案。
var phaseLogCN = map[string]string{"resolve": "解析版本信息", "download": "开始下载", "verify": "校验 SHA256", "extract": "解压/安装"}

// 无百分比阶段（解析/校验/安装）的流动动画参数：周期与短条占进度槽的百分比。
const (
	flowPeriod        = 1100 * time.Millisecond
	indeterminateSpan = 34
)

// fmtMB 字节数转 MB 文本（一位小数）。
func fmtMB(b int64) string {
	return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
}

// phaseTip 进度事件的完整人类可读说明：行内进度胶囊与下载中心共用同一份文案，
// 让「没有百分比」的阶段也能说清在做什么（Python 走官方安装器时尤其需要）。
func phaseTip(p *ProgressEvent) string {
	label := kindMetas[p.Kind].label
	if label == "" {
		label = p.Kind
	}
	head := fmt.Sprintf("%s %s", label, p.Version)
	switch p.Phase {
	case "resolve":
		return head + "：正在解析版本信息与镜像源"
	case "download":
		if p.Total > 0 {
			return fmt.Sprintf("%s：下载中 %.0f%%（已下载 %s / %s）",
				head, p.Percent, fmtMB(p.Received), fmtMB(p.Total))
		}
		return fmt.Sprintf("%s：下载中（已下载 %s，总量未知）", head, fmtMB(p.Received))
	case "verify":
		return head + "：正在校验 SHA256（大文件需十几秒）"
	case "extract":
		if p.Kind == "python" {
			return head + "：正在静默运行官方安装器（全程无窗口，视磁盘速度可能需要几十秒）"
		}
		return head + "：正在解压安装"
	case "done":
		return head + "：正在登记账本并准备启用"
	default:
		return head + "：" + boolText(p.Phase != "", p.Phase, "准备中")
	}
}

// ---- uihook 回调实现（后端事件 → 界面状态；回调来自任意工作协程，
// 状态变更一律经 uiSet 投递到主线程执行） ----

func (a *App) onUIInstallProgress(ev ProgressEvent) {
	a.uiSet(func() {
		e := ev
		a.st.install[ev.Kind] = &e
		if a.st.lastPhase[ev.Kind] != ev.Phase {
			a.st.lastPhase[ev.Kind] = ev.Phase
			label := kindMetas[ev.Kind].label
			if label == "" {
				label = ev.Kind
			}
			phase := phaseLogCN[ev.Phase]
			if phase == "" {
				phase = ev.Phase
			}
			a.uilog(fmt.Sprintf("%s %s：%s…", label, ev.Version, phase), "info", ev.Kind)
		}
	})
}

func (a *App) onUIInstallDone(kind, version string, ok bool, detail string) {
	a.uiSet(func() {
		a.st.install[kind] = nil
		a.st.lastPhase[kind] = ""
		level := "err"
		switch {
		case ok:
			level = "ok"
			delete(a.st.dlFail, kind)
		case strings.Contains(detail, "取消"):
			level = "info"
		default:
			// 真实失败（网络/校验/解压等）：远程行就地驻留红色胶囊，点击可重试
			a.st.dlFail[kind] = &dlFailInfo{version: version, detail: detail}
		}
		a.uilog(detail, level, kind)
	})
	if ok {
		a.refresh(true)
		// refresh 的静默扫描完成后同步远程列表的已安装标记
		a.async(func() {
			time.Sleep(50 * time.Millisecond)
			a.uiSet(func() { a.syncInstalledFlags(kind) })
		})
	}
}

func (a *App) onUIChanged() { a.refresh(true) }

func (a *App) onUITakeoverDone(status TakeoverStatus) {
	a.uiSet(func() {
		a.st.takeover = &struct {
			ok     bool
			detail string
		}{status.OK, status.Detail}
		a.uilog("自动接管："+status.Detail, boolLevel(status.OK), "")
	})
	if status.OK {
		a.refresh(true)
	}
}

func boolLevel(ok bool) string {
	if ok {
		return "ok"
	}
	return "err"
}

// confirmQuit 关闭需二次确认；下载中退出额外提醒。
func (a *App) confirmQuit() {
	a.uiSet(func() {
		installing := false
		for _, k := range kinds {
			if a.st.install[k] != nil {
				installing = true
			}
		}
		msg := ""
		if installing {
			msg = "当前有下载任务进行中，退出将中断并清理临时文件。"
		}
		a.async(func() {
			if a.askConfirm("退出版本切换器", msg, "退出", false) {
				a.uiSet(func() { a.st.quitting = true })
				a.win.Close()
			}
		})
	})
}

// windowMinimise / windowToggleMaximise 标题栏窗口控制。
func (a *App) windowMinimise()       { a.win.Minimize() }
func (a *App) windowToggleMaximise() { a.win.ToggleMaximize() }

// openPathClick 点击路径 → 资源管理器打开；失败回流到日志。
func (a *App) openPathClick(path, kind string) {
	err := a.OpenPath(path)
	if err != "" {
		a.uiSet(func() { a.uilog(err, "err", kind) })
	}
}
