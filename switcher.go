package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// ---------- 切换核心：junction 重指 + 环境变量直写 ----------

// runtimeMarker 各语言运行时根目录的校验文件（文件系统路径形式）。
func runtimeMarker(kind string) string {
	switch kind {
	case "java":
		return filepath.Join("bin", "java.exe")
	case "go":
		return filepath.Join("bin", "go.exe")
	case "python":
		return "python.exe"
	case "rust":
		return filepath.Join("bin", "rustc.exe")
	}
	return "node.exe"
}

// setJunction 把 link 重建为指向 target 的 junction。
// 允许替换「本来就存在的链接」或不存在的路径；实体目录仅在为空时视为误建残留自动清理，
// 非空实体目录一律拒绝（绝不动用户数据）。
// 注意：Windows junction 在 os.Lstat 里不带 ModeSymlink 标志，
// 必须用 Readlink（linkTarget）判断是否为 reparse point。
func setJunction(link, target string) error {
	if _, err := os.Stat(target); err != nil {
		return fmt.Errorf("目标目录不存在: %s", target)
	}
	if _, err := os.Lstat(link); err == nil {
		if linkTarget(link) != "" {
			// junction / 符号链接：删链接本身，不触及目标
			if err := os.Remove(link); err != nil {
				return fmt.Errorf("移除旧入口链接失败: %w", err)
			}
		} else {
			// 实体目录：资源管理器等操作可能在入口位置误建空目录，空则自愈替换
			names, eerr := os.ReadDir(link)
			if eerr != nil || len(names) > 0 {
				return fmt.Errorf("入口 %s 是非空实体目录，为安全拒绝覆盖，请确认内容后手动删除再重试", link)
			}
			if err := os.Remove(link); err != nil {
				return fmt.Errorf("移除空实体目录失败: %w", err)
			}
			logf("入口 %s 为空实体目录（疑似误建残留），已自动清除并重建为 junction", link)
		}
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	// mklink /J 无需管理员权限（与符号链接不同）
	out, err := runHidden("cmd", "/c", "mklink", "/J", link, target)
	if err != nil {
		return fmt.Errorf("创建 junction 失败: %v %s", err, strings.TrimSpace(out))
	}
	return nil
}

// SwitchRuntime 切换指定语言分区到账本中的某个版本。
func (a *App) SwitchRuntime(kind, version string) SwitchResult {
	if !isElevated() {
		return SwitchResult{OK: false, Detail: "需要管理员权限（正常双击本程序即满足）"}
	}
	st := scanKind(mustLedger(), kind, true)
	if !st.TakenOver {
		// V59 时机3：切换前发现未接管先静默自愈，接管概念不再需要用户理解
		ensureTakeover("切换 " + runtimeLabel(kind) + " 前")
		st = scanKind(mustLedger(), kind, true)
	}
	if !st.TakenOver {
		return SwitchResult{OK: false, Detail: "尚未接管系统环境变量（自动接管可能被禁用或失败，请查看操作日志）"}
	}
	return switchTo(st.Link, kind, version)
}

// SwitchJava / SwitchNode 保留分语言绑定，便于前端语义化调用。
func (a *App) SwitchJava(version string) SwitchResult {
	res := a.SwitchRuntime("java", version)
	a.notifyChanged()
	return res
}

func (a *App) SwitchNode(version string) SwitchResult {
	res := a.SwitchRuntime("node", version)
	if res.OK {
		tryFixNpmPrefix()
	}
	a.notifyChanged()
	return res
}

// SwitchGo 切换 Go 分区（与 JDK/Node 同一 junction 机制）。
func (a *App) SwitchGo(version string) SwitchResult {
	res := a.SwitchRuntime("go", version)
	a.notifyChanged()
	return res
}

// SwitchPython 切换 Python 分区（与 JDK/Node 同一 junction 机制）。
func (a *App) SwitchPython(version string) SwitchResult {
	res := a.SwitchRuntime("python", version)
	a.notifyChanged()
	return res
}

// SwitchRust 切换 Rust 分区（与 JDK/Node 同一 junction 机制）。
func (a *App) SwitchRust(version string) SwitchResult {
	res := a.SwitchRuntime("rust", version)
	a.notifyChanged()
	return res
}

func switchTo(link, kind, version string) SwitchResult {
	if !safeVersion.MatchString(version) {
		return SwitchResult{OK: false, Detail: "版本号不合法: " + version}
	}
	ledger := mustLedger()
	entry, ok := ledger.FindEntry(kind, version)
	if !ok {
		return SwitchResult{OK: false, Detail: "账本中不存在该版本: " + version}
	}
	if _, err := os.Stat(filepath.Join(entry.Path, runtimeMarker(kind))); err != nil {
		return SwitchResult{OK: false, Detail: "版本目录不完整（缺少 " + runtimeMarker(kind) + "）: " + entry.Path}
	}
	if err := setJunction(link, entry.Path); err != nil {
		return SwitchResult{OK: false, Detail: err.Error()}
	}
	logf("入口 %s 已重指 → %s", link, entry.Path)
	return SwitchResult{OK: true, Detail: fmt.Sprintf("%s 已切换到 %s（新开的终端立即生效）", runtimeLabel(kind), version)}
}

// ---------- 首次接管 ----------

// takeoverFlowMu 串行化 ensureTakeover 的「检查偏差→执行接管」全程：
// 下载完成与切换动作可能并发触发，避免同一偏差被执行两次（PATH 重复写两遍）。
var takeoverFlowMu sync.Mutex

// ensureTakeover 静默自愈入口（V59）：检测到接管状态有偏差时自动补做幂等接管。
// 触发时机：分区第一次可用（下载登记/添加已有）、点「切换」前；
// 启动时的兜底由 autoTakeover 负责。前提：管理员且用户未在 ⚙ 菜单显式「恢复原环境」
// （TakeoverOff）；无偏差时零成本直接返回。
func ensureTakeover(reason string) {
	if !isElevated() || LoadSettings().TakeoverOff {
		return
	}
	takeoverFlowMu.Lock()
	defer takeoverFlowMu.Unlock()
	if !scanAll(true).NeedsTakeover {
		return
	}
	logf("自动补位接管（%s）…", reason)
	res := takeoverCore()
	if appRef != nil {
		appRef.emitTakeover(res.OK, res.Detail)
		if res.OK {
			appRef.notifyChanged()
		}
	}
}

// Takeover 手动触发接管（保留绑定：⚙ 菜单「恢复自动接管」使用）。
// 手动接管意味着用户重新选择接管，需清掉「不再自动接管」开关。
func (a *App) Takeover() SwitchResult {
	if s := LoadSettings(); s.TakeoverOff {
		s.TakeoverOff = false
		if err := s.Save(); err != nil {
			logf("清除自动接管开关失败: %v", err)
		}
	}
	res := takeoverCore()
	a.notifyChanged()
	return res
}

// ---------- PATH 条目工具 ----------

// pathToken 重建 PATH 时标记「此处应插入某分区入口」的占位符：必须先扫一遍旧 PATH
// 才能保留各分区的相对位置，而入口是否可用要等 junction 建好才确定。
const pathToken = "\x00rtm-entry:"

// ourPathEntries 本程序在某分区 PATH 中应占用的条目（Python 是解释器目录 + Scripts 两个）。
func ourPathEntries(kind string) []string {
	switch kind {
	case "java":
		return []string{filepath.Join(currentLink("java"), "bin")}
	case "go":
		return []string{filepath.Join(currentLink("go"), "bin")}
	case "python":
		return []string{currentLink("python"), filepath.Join(currentLink("python"), "Scripts")}
	case "rust":
		return []string{filepath.Join(currentLink("rust"), "bin")}
	}
	return []string{currentLink("node")}
}

// isOursPath PATH 条目是否属于本程序管理的入口（任一运行时）。
func isOursPath(p string) bool {
	for _, k := range kinds {
		if isOurEntry(k, p) {
			return true
		}
	}
	return false
}

// kindOfOurPath 判断 PATH 条目精确对应哪个分区的入口（仅匹配本程序写入的条目）。
func kindOfOurPath(p string) string {
	for _, k := range kinds {
		for _, e := range ourPathEntries(k) {
			if samePath(p, e) {
				return k
			}
		}
	}
	return ""
}

// stripOurPathEntries 从 PATH 中剔掉本程序入口，得到「接管前」等价的列表（用于备份）。
func stripOurPathEntries(raw string) string {
	var keep []string
	for _, p := range splitPathList(raw) {
		if !isOursPath(p) {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, ";")
}

// ourEntryStyle 本程序 current 入口在 PATH 中的样式：<任意目录>\current\<语言>[\bin|\Scripts]。
// 用样式而非「当前 ExeDir 前缀」判断，才能识别便携目录搬家后遗留的旧路径条目。
var ourEntryStyle = regexp.MustCompile(`(?i)[\\/]current[\\/](java|node|go|python|rust)(?:[\\/](?:bin|scripts))?[\\/]?$`)

// ourEntryStyleKind 条目若符合本程序入口样式，返回其语言分区；否则返回空串。
func ourEntryStyleKind(p string) string {
	m := ourEntryStyle.FindStringSubmatch(strings.TrimRight(p, `\/`))
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1])
}

// deadOurEntry 判断一条入口样式的 PATH 条目是否已失效：
// 目录不存在（含搬家后的旧路径），或是当前入口但 junction 目标不再完整。
func deadOurEntry(p string) bool {
	k := ourEntryStyleKind(p)
	if k == "" {
		return false
	}
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return true
	}
	if kindOfOurPath(p) != "" {
		return !linkUsable(k, currentLink(k))
	}
	return false
}

// deadOurEntries 列出 Machine PATH 中已失效的本程序入口条目（只读，供界面提示）。
func deadOurEntries() []string {
	var dead []string
	for _, p := range splitPathList(getEnvReg("Machine", "Path")) {
		if deadOurEntry(p) {
			dead = append(dead, p)
		}
	}
	return dead
}

// cleanDeadEntries 从 Machine PATH 摘掉失效的本程序入口条目，返回被摘掉的条目。
// 调用方需持有 ledgerMu。清理后 PATH 会变空时拒绝执行（绝不写空 PATH）。
func cleanDeadEntries() ([]string, error) {
	raw := getEnvReg("Machine", "Path")
	var keep, removed []string
	for _, p := range splitPathList(raw) {
		if deadOurEntry(p) {
			removed = append(removed, p)
			continue
		}
		keep = append(keep, p)
	}
	if len(removed) == 0 {
		return nil, nil
	}
	newPath := strings.Join(keep, ";")
	if newPath == "" {
		return nil, fmt.Errorf("清理后系统 PATH 会变空，已取消")
	}
	if err := setEnvReg("Machine", "Path", newPath); err != nil {
		return nil, err
	}
	broadcastEnvChange()
	return removed, nil
}

// CleanDeadPaths 手动清理系统 PATH 中失效的本程序入口条目（含便携目录搬家后的旧路径）。
func (a *App) CleanDeadPaths() SwitchResult {
	if !isElevated() {
		return SwitchResult{OK: false, Detail: "需要管理员权限（正常双击本程序即满足）"}
	}
	ledgerMu.Lock()
	removed, err := cleanDeadEntries()
	ledgerMu.Unlock()
	if err != nil {
		return SwitchResult{OK: false, Detail: "清理失败: " + err.Error()}
	}
	if len(removed) == 0 {
		return SwitchResult{OK: true, Detail: "没有发现失效的 PATH 条目"}
	}
	logf("手动清理失效 PATH 条目 %d 条: %s", len(removed), strings.Join(removed, "、"))
	a.notifyChanged()
	return SwitchResult{OK: true, Detail: fmt.Sprintf("已清理 %d 条失效的 PATH 条目（新开的终端生效）", len(removed))}
}

// mergeRestorePath 生成「撤销接管」后的 PATH：以接管前备份为骨架剔除本程序入口，
// 再把接管后用户新加的条目追加到末尾——既不丢用户后来添加的，也还原被替换掉的旧入口。
func mergeRestorePath(backup, cur string) string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || ourEntryStyleKind(p) != "" {
			return
		}
		key := strings.ToLower(strings.TrimRight(filepath.Clean(p), `\/`))
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, p)
	}
	for _, p := range splitPathList(backup) {
		add(p)
	}
	for _, p := range splitPathList(cur) {
		add(p)
	}
	return strings.Join(out, ";")
}

// RestoreEnv 撤销接管：把 Machine PATH / JAVA_HOME / GOROOT 还原为接管前的值，
// 并落盘「不再自动接管」，避免下次启动又被改回去（手动「立即接管」会清除该开关）。
func (a *App) RestoreEnv() SwitchResult {
	if !isElevated() {
		return SwitchResult{OK: false, Detail: "需要管理员权限（正常双击本程序即满足）"}
	}
	ledgerMu.Lock()
	ledger := mustLedger()

	curPath := getEnvReg("Machine", "Path")
	restored := mergeRestorePath(ledger.EnvBackup, curPath)
	if restored == "" {
		ledgerMu.Unlock()
		return SwitchResult{OK: false, Detail: "账本未记录接管前的 PATH，恢复后会变成空值，已取消"}
	}
	// 先落「不再自动接管」再动手还原：还原是分步的，中途失败时若开关还没落盘，
	// 下次启动的自动接管会把还原到一半的环境又改回去，用户看到的就是「还原了又变回来」
	s := LoadSettings()
	s.TakeoverOff = true
	settingsWarn := ""
	if err := s.Save(); err != nil {
		settingsWarn = "（注意：「不再自动接管」设置保存失败，下次启动可能重新接管: " + err.Error() + "）"
		logf("保存「不再自动接管」设置失败: %v", err)
	}
	if !strings.EqualFold(restored, curPath) {
		if err := setEnvReg("Machine", "Path", restored); err != nil {
			ledgerMu.Unlock()
			return SwitchResult{OK: false, Detail: err.Error()}
		}
	}
	done := []string{"PATH"}
	// JAVA_HOME：有备份就还原；没备份且现值是本程序入口则删除（不留下指向 current 的变量）
	if ledger.JavaHomeBackup != "" {
		if err := setEnvReg("Machine", "JAVA_HOME", ledger.JavaHomeBackup); err != nil {
			ledgerMu.Unlock()
			return SwitchResult{OK: false, Detail: err.Error()}
		}
		done = append(done, "JAVA_HOME")
	} else if jh := getEnvReg("Machine", "JAVA_HOME"); jh != "" && isOursPath(jh) {
		if err := delEnvReg("Machine", "JAVA_HOME"); err != nil {
			ledgerMu.Unlock()
			return SwitchResult{OK: false, Detail: err.Error()}
		}
		done = append(done, "JAVA_HOME（已删除）")
	}
	// GOROOT 同上
	if ledger.GoRootBackup != "" {
		if err := setEnvReg("Machine", "GOROOT", ledger.GoRootBackup); err != nil {
			ledgerMu.Unlock()
			return SwitchResult{OK: false, Detail: err.Error()}
		}
		done = append(done, "GOROOT")
	} else if gr := getEnvReg("Machine", "GOROOT"); gr != "" && isOursPath(gr) {
		if err := delEnvReg("Machine", "GOROOT"); err != nil {
			ledgerMu.Unlock()
			return SwitchResult{OK: false, Detail: err.Error()}
		}
		done = append(done, "GOROOT（已删除）")
	}
	ledgerMu.Unlock()

	broadcastEnvChange()
	logf("已撤销接管，还原 %s", strings.Join(done, "、"))
	a.notifyChanged()
	return SwitchResult{OK: true, Detail: "已还原 " + strings.Join(done, "、") + "；已关闭自动接管，需要时点「立即接管」" + settingsWarn}
}

// pruneDeadOwnEntries 启动时顺手清理失效条目，返回清理条数（无变化返回 0）。
func pruneDeadOwnEntries() int {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	removed, err := cleanDeadEntries()
	if err != nil {
		logf("清理失效 PATH 条目失败: %v", err)
		return 0
	}
	if len(removed) > 0 {
		logf("已清理 %d 条失效的入口 PATH 条目: %s", len(removed), strings.Join(removed, "、"))
	}
	return len(removed)
}

// envSnapshot 接管前读到的环境变量原值，并标记哪些已被本次接管改写，供失败时回滚。
type envSnapshot struct {
	path      string
	javaHome  string
	goRoot    string
	pathDirty bool
	javaDirty bool
	goDirty   bool
}

// rollback 把本次已改写过的环境变量恢复成接管前读到的原值。
// 只回滚真正改过的项；原值为空说明接管前根本没有这个变量，删除而不是写空串。
func (s *envSnapshot) rollback() string {
	var done, failed []string
	restore := func(name, value string) {
		var err error
		if value == "" {
			err = delEnvReg("Machine", name)
		} else {
			err = setEnvReg("Machine", name, value)
		}
		if err != nil {
			failed = append(failed, name)
			logf("回滚 %s 失败，需要手动检查: %v", name, err)
			return
		}
		done = append(done, name)
	}
	if s.pathDirty {
		restore("Path", s.path)
	}
	if s.javaDirty {
		restore("JAVA_HOME", s.javaHome)
	}
	if s.goDirty {
		restore("GOROOT", s.goRoot)
	}
	if len(done) > 0 {
		broadcastEnvChange()
	}
	switch {
	case len(failed) > 0:
		return "已回滚 " + strings.Join(done, "、") + "，但 " + strings.Join(failed, "、") + " 回滚失败，请手动检查系统环境变量"
	case len(done) > 0:
		return "已回滚 " + strings.Join(done, "、")
	}
	return "未改动环境变量"
}

// takeoverCore 一次性把系统环境变量交接到本程序管理的 current\ 入口：
// 备份原值并**先落盘到账本** → 替换 PATH 中的旧 JDK/Node/Go 条目 → JAVA_HOME/GOROOT 指向对应入口。
// 两道硬保险：系统 PATH 读失败或读成空值时直接中止（否则等于清空系统 PATH）；
// 写入过程中任一步失败则把已改写的项回滚成原值。
func takeoverCore() SwitchResult {
	if !isElevated() {
		return SwitchResult{OK: false, Detail: "需要管理员权限（正常双击本程序即满足）"}
	}
	// 接管会读改写账本（导入旧版本、记录备份），与并发下载共用同一把写锁
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	ledger := mustLedger()

	// 读失败与「真的没设」必须区分：拿读失败得到的空串去重建 PATH，等于把系统 PATH 清空
	rawPath, pathErr := getEnvRegErr("Machine", "Path")
	rawJava, javaErr := getEnvRegErr("Machine", "JAVA_HOME")
	rawGo, goErr := getEnvRegErr("Machine", "GOROOT")
	if pathErr != nil {
		return SwitchResult{OK: false, Detail: "读取系统 PATH 失败，已中止接管（避免覆写系统 PATH）: " + pathErr.Error()}
	}
	if len(splitPathList(rawPath)) == 0 {
		return SwitchResult{OK: false, Detail: "系统 PATH 读出来是空的（异常状态），已中止接管，避免把系统 PATH 覆写成空值"}
	}
	if javaErr != nil {
		logf("读取 JAVA_HOME 失败，本次不会改写该变量: %v", javaErr)
	}
	if goErr != nil {
		logf("读取 GOROOT 失败，本次不会改写该变量: %v", goErr)
	}
	// 备份必须记录"接管前"的真实值：PATH 先剔掉自有条目；JAVA_HOME/GOROOT
	// 若本身就是本程序入口，说明没有可还原的原值，宁可不留假备份
	if ledger.EnvBackup == "" {
		ledger.EnvBackup = stripOurPathEntries(rawPath)
	}
	if ledger.JavaHomeBackup == "" && rawJava != "" && !isOursPath(rawJava) {
		ledger.JavaHomeBackup = rawJava
	}
	if ledger.GoRootBackup == "" && rawGo != "" && !isOursPath(rawGo) {
		ledger.GoRootBackup = rawGo
	}
	// 早期版本把自有入口误记成"原值"，这里纠正（否则回滚会把变量还原成自己的入口）
	if samePath(ledger.JavaHomeBackup, currentLink("java")) {
		ledger.JavaHomeBackup = ""
	}
	if samePath(ledger.GoRootBackup, currentLink("go")) {
		ledger.GoRootBackup = ""
	}
	// 备份必须先落盘再动注册表：原先是改完环境变量才 Save，中途写账本失败/进程被杀
	// 会让原值永久丢失，「恢复原环境」直接失效。保存失败就什么都不改。
	snap := envSnapshot{path: rawPath, javaHome: rawJava, goRoot: rawGo}
	if err := ledger.Save(); err != nil {
		return SwitchResult{OK: false, Detail: "接管备份写入账本失败，已中止（未改动任何环境变量）: " + err.Error()}
	}

	var imported []string
	out := make([]string, 0, 32)
	seen := map[string]bool{}
	var preferJava, preferNode, preferGo, preferPy, preferRust string // 接管前实际生效的运行时目录，用于创建入口 junction
	ex := newEnvExpander()
	for _, p := range splitPathList(rawPath) {
		// e 只用于识别运行时目录：nvm 往 PATH 写的是 %NVM_SYMLINK% 这类变量字面量，
		// 不展开 Stat 必然失败。写回注册表的条目一律用原文 p，绝不把用户的变量引用展开污染进 PATH。
		e := ex.expand(p)
		if isOursPath(p) || (e != p && isOursPath(e)) {
			continue // 旧的自有条目统一重排，避免重复
		}
		if looksLikeJDKBin(e) {
			if !seen["java"] {
				out = append(out, pathToken+"java")
				seen["java"] = true
			}
			if label, _ := importLegacy(ledger, "java", e); label != "" {
				imported = append(imported, label)
			}
			if preferJava == "" {
				preferJava = legacyResolve("java", e)
			}
			continue
		}
		if isOracleJavapath(e) {
			continue // Oracle 的 java.exe 桩，走注册表定位 JRE，属于要清理的遗留入口
		}
		if looksLikeGoBin(e) {
			if !seen["go"] {
				out = append(out, pathToken+"go")
				seen["go"] = true
			}
			if label, _ := importLegacy(ledger, "go", e); label != "" {
				imported = append(imported, label)
			}
			if preferGo == "" {
				preferGo = legacyResolve("go", e)
			}
			continue
		}
		if looksLikeRustBin(e) {
			if !seen["rust"] {
				out = append(out, pathToken+"rust")
				seen["rust"] = true
			}
			if label, _ := importLegacy(ledger, "rust", e); label != "" {
				imported = append(imported, label)
			}
			if preferRust == "" {
				preferRust = legacyResolve("rust", e)
			}
			continue
		}
		if looksLikePythonDir(e) {
			if !seen["python"] {
				out = append(out, pathToken+"python") // Python 双入口：解释器目录 + pip 全局命令目录
				seen["python"] = true
			}
			if label, _ := importLegacy(ledger, "python", e); label != "" {
				imported = append(imported, label)
			}
			if preferPy == "" {
				preferPy = legacyResolve("python", e)
			}
			continue
		}
		if looksLikePythonScripts(e) {
			if !seen["python"] {
				out = append(out, pathToken+"python")
				seen["python"] = true
			}
			// PATH 只有 Scripts 没有根目录时，也从父目录导入版本并建入口
			if label, _ := importLegacy(ledger, "python", filepath.Dir(e)); label != "" {
				imported = append(imported, label)
			}
			if preferPy == "" {
				preferPy = legacyResolve("python", filepath.Dir(e))
			}
			continue
		}
		if looksLikeNodeDir(e) {
			if !seen["node"] {
				out = append(out, pathToken+"node")
				seen["node"] = true
			}
			if label, _ := importLegacy(ledger, "node", e); label != "" {
				imported = append(imported, label)
			}
			if preferNode == "" {
				preferNode = legacyResolve("node", e)
			}
			continue
		}
		out = append(out, p)
	}
	// JAVA_HOME/GOROOT 备份目标也尝试导入（PATH 里没有但变量单独存在的运行时）
	// 同样只展开用于识别导入，备份与写回（snap/JavaHomeBackup）仍是注册表原文。
	javaHomeEff, goRootEff := ex.expand(rawJava), ex.expand(rawGo)
	if javaHomeEff != "" && !isOurEntry("java", javaHomeEff) {
		if label, _ := importLegacy(ledger, "java", filepath.Join(javaHomeEff, "bin")); label != "" {
			imported = append(imported, label)
		}
		if preferJava == "" {
			preferJava = legacyResolve("java", filepath.Join(javaHomeEff, "bin"))
		}
	}
	if goRootEff != "" && !isOurEntry("go", goRootEff) {
		if label, _ := importLegacy(ledger, "go", filepath.Join(goRootEff, "bin")); label != "" {
			imported = append(imported, label)
		}
		if preferGo == "" {
			preferGo = legacyResolve("go", filepath.Join(goRootEff, "bin"))
		}
	}
	// 先把入口 junction 建好，再决定哪些 PATH 条目值得写入：
	// 没有可用入口的分区不能往 PATH 里塞死链（否则 current\rust\bin 这类空目录会长期留在系统 PATH）
	linkMsg := ensureLink(ledger, "java", preferJava) + ensureLink(ledger, "node", preferNode) + ensureLink(ledger, "go", preferGo) + ensureLink(ledger, "python", preferPy) + ensureLink(ledger, "rust", preferRust)

	final := make([]string, 0, len(out)+len(kinds))
	present := map[string]bool{}
	var missing []string
	for _, p := range out {
		if !strings.HasPrefix(p, pathToken) {
			final = append(final, p)
			continue
		}
		k := strings.TrimPrefix(p, pathToken)
		if !linkUsable(k, currentLink(k)) {
			continue
		}
		final = append(final, ourPathEntries(k)...)
		present[k] = true
	}
	for _, k := range kinds {
		if present[k] {
			continue
		}
		if !linkUsable(k, currentLink(k)) {
			missing = append(missing, runtimeLabel(k))
			continue
		}
		final = append(final, ourPathEntries(k)...)
	}

	newPath := strings.Join(final, ";")
	if err := setEnvReg("Machine", "Path", newPath); err != nil {
		return SwitchResult{OK: false, Detail: "写入系统 PATH 失败，已中止接管: " + err.Error()}
	}
	snap.pathDirty = true
	// JAVA_HOME / GOROOT 只在入口真的可用、且原值确实读到时才改写：
	// 前者避免指向空壳 junction，后者避免覆盖一个没能备份的值
	if javaErr == nil && linkUsable("java", currentLink("java")) {
		if err := setEnvReg("Machine", "JAVA_HOME", currentLink("java")); err != nil {
			return SwitchResult{OK: false, Detail: "写入 JAVA_HOME 失败: " + err.Error() + "；" + snap.rollback()}
		}
		snap.javaDirty = true
	}
	if goErr == nil && linkUsable("go", currentLink("go")) {
		if err := setEnvReg("Machine", "GOROOT", currentLink("go")); err != nil {
			return SwitchResult{OK: false, Detail: "写入 GOROOT 失败: " + err.Error() + "；" + snap.rollback()}
		}
		snap.goDirty = true
	}
	if err := ledger.Save(); err != nil {
		// 备份已在此之前落盘成功，这里丢的只是「自动导入的版本记录」，环境变量无需回滚
		logf("接管后保存账本（导入记录）失败: %v", err)
	}
	broadcastEnvChange()
	logf("接管完成：PATH 原值已备份（%d 字符），导入旧版本 %d 个", len(rawPath), len(imported))

	detail := "环境变量已接管：PATH、JAVA_HOME 与 GOROOT 现指向本程序 current 入口"
	if len(imported) > 0 {
		detail += "；自动导入旧版本: " + strings.Join(imported, "、")
	}
	if linkMsg != "" {
		detail += "；" + strings.TrimSuffix(linkMsg, "；")
	}
	if len(missing) > 0 {
		detail += "；尚未安装版本，暂不写入 PATH: " + strings.Join(missing, "、")
	}
	detail += "；原值已备份到 runtimes.json"
	return SwitchResult{OK: true, Detail: detail}
}

// legacyResolve 解析 PATH 旧条目背后的真实运行时根目录（junction → 目标）。
func legacyResolve(kind, pathInPath string) string {
	root := runtimeRoot(kind, pathInPath)
	if t := linkTarget(root); t != "" {
		root = t
	}
	if _, err := os.Stat(filepath.Join(root, runtimeMarker(kind))); err != nil {
		return ""
	}
	return root
}

// runtimeRoot 把 PATH 条目规整为运行时根目录：JDK/Go/Rust 去 bin 层，Python 去 Scripts 层。
func runtimeRoot(kind, pathInPath string) string {
	base := strings.ToLower(filepath.Base(pathInPath))
	if (kind == "java" || kind == "go" || kind == "rust") && base == "bin" {
		return filepath.Dir(pathInPath)
	}
	if kind == "python" && base == "scripts" {
		return filepath.Dir(pathInPath)
	}
	return pathInPath
}

// isOracleJavapath 判断是否为 Oracle JDK 安装器留下的 javapath 桩目录
// （内部 java.exe 通过注册表找 JRE，注册表失效时报 jvm.cfg 打不开之类的错）。
func isOracleJavapath(p string) bool {
	if !strings.EqualFold(filepath.Base(filepath.Clean(p)), "javapath") {
		return false
	}
	_, err := os.Stat(filepath.Join(p, "java.exe"))
	return err == nil
}

// ensureLink 入口 junction 缺失时重建：优先指向接管前生效的版本，
// 否则选账本中第一个可用的。返回给界面展示的描述（无需重建/失败返回空串）。
func ensureLink(ledger *Ledger, kind, preferred string) string {
	link := currentLink(kind)
	// 悬空 junction（目标已删）同样按「入口缺失」处理：setJunction 会先摘旧链接再重建
	if linkUsable(kind, link) {
		return "" // 入口健在
	}
	target := ""
	if preferred != "" {
		if _, err := os.Stat(filepath.Join(preferred, runtimeMarker(kind))); err == nil {
			target = preferred
		}
	}
	if target == "" {
		for _, e := range *ledger.entries(kind) {
			if _, err := os.Stat(filepath.Join(e.Path, runtimeMarker(kind))); err == nil {
				target = e.Path
				break
			}
		}
	}
	if target == "" {
		logf("入口 %s 缺失且账本无可用版本，未能重建", link)
		return ""
	}
	if err := setJunction(link, target); err != nil {
		logf("重建入口 %s 失败: %v", link, err)
		return ""
	}
	logf("切换入口已建立: %s → %s", link, target)
	label := map[string]string{"java": "JAVA_HOME 入口", "go": "GOROOT 入口", "python": "Python 入口", "rust": "Rust 入口"}[kind]
	if label == "" {
		label = "node"
	}
	return label + "已指向 " + filepath.Base(target) + "；"
}

// importLegacy 把 PATH 里的旧入口（可能是 junction）解析成真实运行时目录并登记到传入的账本。
// 返回导入描述（"JDK 17.0.6"，失败为空串）与解析后的真实目录（供建入口 junction 用）。
func importLegacy(ledger *Ledger, kind, pathInPath string) (string, string) {
	root := runtimeRoot(kind, pathInPath)
	if t := linkTarget(root); t != "" {
		root = t // junction → 真实目录
	}
	if _, err := os.Stat(filepath.Join(root, runtimeMarker(kind))); err != nil {
		return "", ""
	}
	var ver string
	switch kind {
	case "java":
		ver = probeJavaVersion(filepath.Join(root, "bin", "java.exe"))
	case "go":
		ver = probeGoVersion(root)
	case "python":
		ver = probePythonVersion(root)
	case "rust":
		ver = probeRustVersion(root)
	default:
		ver = probeNodeVersion(filepath.Join(root, "node.exe"))
	}
	if ver == "" {
		return "", root
	}
	if _, exists := ledger.FindEntry(kind, ver); exists {
		return "", root
	}
	// origin=path：来自系统 PATH / JAVA_HOME 的既有安装，与用户手动「添加已有版本」区分
	ledger.AddEntry(kind, ver, root, "path")
	label := runtimeLabel(kind) + " " + ver
	logf("自动导入: %s → %s", label, root)
	return label, root
}

// runtimeLabel 各分区的展示名。
func runtimeLabel(kind string) string {
	switch kind {
	case "java":
		return "JDK"
	case "go":
		return "Go"
	case "python":
		return "Python"
	case "rust":
		return "Rust"
	}
	return "Node"
}

// probeRustVersion 执行 bin\rustc.exe -V 提取版本号（输出形如 "rustc 1.99.1 (58cf8f9c3 2026-10-13)"）。
func probeRustVersion(root string) string {
	out, _ := runHidden(filepath.Join(root, "bin", "rustc.exe"), "-V")
	return extractVersion(out)
}

// probePythonVersion 执行 python.exe -V 提取版本号（输出形如 "Python 3.12.7"）。
func probePythonVersion(root string) string {
	out, _ := runHidden(filepath.Join(root, "python.exe"), "-V")
	return extractVersion(out)
}

// probeGoVersion 读取 Go 安装根目录的版本号：优先根内 VERSION 文件（如 "go1.23.4"），
// 失败再执行 bin\go.exe version 兜底。
func probeGoVersion(root string) string {
	if b, err := os.ReadFile(filepath.Join(root, "VERSION")); err == nil {
		if v := strings.TrimPrefix(strings.TrimSpace(strings.Split(string(b), "\n")[0]), "go"); v != "" {
			return v
		}
	}
	out, _ := runHidden(filepath.Join(root, "bin", "go.exe"), "version")
	if i := strings.Index(out, "go"); i >= 0 {
		return extractVersion(strings.TrimPrefix(out[i:], "go"))
	}
	return ""
}

// probeJavaVersion 执行 java -version 提取版本号（引号内原文优先，如 1.8.0_151）。
func probeJavaVersion(exe string) string {
	out, _ := runHidden(exe, "-version")
	if i := strings.IndexByte(out, '"'); i >= 0 {
		if j := strings.IndexByte(out[i+1:], '"'); j >= 0 {
			return strings.Trim(out[i+1:i+1+j], " ")
		}
	}
	return extractVersion(out)
}

// probeNodeVersion 执行 node --version 提取版本号（去 v 前缀）。
func probeNodeVersion(exe string) string {
	out, _ := runHidden(exe, "--version")
	return strings.TrimPrefix(strings.TrimSpace(strings.Split(out, "\n")[0]), "v")
}

// ---------- 添加已有版本 / 卸载 ----------

// AddExisting 弹目录选择器，登记一个用户自选路径的 JDK/Node/Go/Python/Rust 目录。返回空串=成功。
func (a *App) AddExisting(kind string) string {
	if !knownKind(kind) {
		return "未知的运行时类型: " + kind
	}
	titles := map[string]string{
		"java":   "选择 JDK 根目录（含 bin\\java.exe）",
		"node":   "选择 Node.js 安装目录（含 node.exe）",
		"go":     "选择 Go 安装根目录（含 bin\\go.exe）",
		"python": "选择 Python 安装根目录（含 python.exe）",
		"rust":   "选择 Rust 工具链根目录（含 bin\\rustc.exe）",
	}
	dir := pickDirectory(titles[kind])
	if dir == "" {
		return "" // 用户取消或对话框失败（失败原因已写日志）
	}
	// 从选完目录到入库要执行 exe 探测版本号（可能 1~3 秒）：置识别中态让列表区显示
	// 占位行并进入 busy（全局操作钮禁用，防并发写账本），完成即恢复
	a.uiSet(func() {
		a.st.busy = true
		a.st.addingKind, a.st.addingDir = kind, dir
	})
	defer a.uiSet(func() {
		a.st.busy = false
		a.st.addingKind, a.st.addingDir = "", ""
	})
	a.uilog(fmt.Sprintf("正在识别 %s 目录：%s …", runtimeLabel(kind), dir), "info", kind)
	// 允许用户直接选到 java/go/rust 的 bin 或 python 的 Scripts 目录
	root := runtimeRoot(kind, dir)
	if _, err := os.Stat(filepath.Join(root, runtimeMarker(kind))); err != nil {
		root = dir
	}
	if _, err := os.Stat(filepath.Join(root, runtimeMarker(kind))); err != nil {
		return fmt.Sprintf("所选目录下未找到 %s，请选 %s 根目录", runtimeMarker(kind), runtimeLabel(kind))
	}

	var ver string
	switch kind {
	case "java":
		ver = probeJavaVersion(filepath.Join(root, "bin", "java.exe"))
	case "go":
		ver = probeGoVersion(root)
	case "python":
		ver = probePythonVersion(root)
	case "rust":
		ver = probeRustVersion(root)
	default:
		ver = probeNodeVersion(filepath.Join(root, "node.exe"))
	}
	if ver == "" {
		return "无法从可执行文件读取版本号，请确认目录完整"
	}
	if err := updateLedger(func(l *Ledger) error {
		l.AddEntry(kind, ver, filepath.Clean(root), "manual")
		return nil
	}); err != nil {
		return "账本保存失败: " + err.Error()
	}
	logf("已添加已有版本: %s %s → %s", runtimeLabel(kind), ver, root)
	a.uilog(fmt.Sprintf("✅ 已添加 %s %s", runtimeLabel(kind), ver), "ok", kind)
	// V59 时机2：该分区若因此第一次可用（PATH 还没有入口条目），静默补位接管
	ensureTakeover("添加已有 " + runtimeLabel(kind))
	a.notifyChanged()
	return ""
}

// RemoveRuntime 移除一个版本：自下载目录物理删除；外部引用仅解除登记。
// 当前使用中的版本与非法路径一律拒绝。
func (a *App) RemoveRuntime(kind, version string) SwitchResult {
	var detail string
	err := updateLedger(func(l *Ledger) error {
		st := scanKind(l, kind, true)
		entry, ok := l.FindEntry(kind, version)
		if !ok {
			return fmt.Errorf("账本中不存在该版本: %s", version)
		}
		if st.Active == version {
			return errors.New("该版本正在使用中，请先切换到其他版本再删除")
		}
		physical := false
		zips := 0
		if entry.Origin == "download" && isUnder(runtimesDir(kind), entry.Path) {
			if linkTarget(entry.Path) != "" {
				return errors.New("该目录本身是链接，为防穿透拒绝删除")
			}
			if err := os.RemoveAll(entry.Path); err != nil {
				return fmt.Errorf("删除目录失败: %w", err)
			}
			physical = true
			// 连带的离线缓存 zip 一并清除（版本目录名与 downloads 中 zip 文件名匹配）
			zips = removeVersionZips(kind, filepath.Base(entry.Path))
		}
		l.RemoveEntry(kind, version)
		detail = "已从账本移除（外部目录未动）"
		if physical {
			detail = "已删除自下载目录并解除登记"
			if zips > 0 {
				detail += fmt.Sprintf("（含 %d 个缓存 zip）", zips)
			}
		}
		return nil
	})
	if err != nil {
		return SwitchResult{OK: false, Detail: err.Error()}
	}
	a.notifyChanged()
	return SwitchResult{OK: true, Detail: detail}
}

// ---------- npm 全局目录尽力跟随 ----------

// tryFixNpmPrefix 保证 npm 全局 prefix 指向与版本切换无关的固定目录。
// 历史版本把 prefix 写进 current\node junction，导致切换 Node 版本后按该
// prefix 安装的全局包随旧版本目录「消失」。处理策略：
//   - 用户已在设置卡片自定义 → 跳过；
//   - 外部（环境变量 / .npmrc）已有 prefix 且不是历史 junction → 尊重用户配置跳过；
//   - prefix 是历史 junction 或从未设置 → 改指固定目录 <exe盘>:\dev\npm-global，
//     走 applyDirSetting 标准链路（用户环境变量 + Machine PATH + settings 记录；
//     环境变量优先于 .npmrc，旧值被覆盖但不删除，设置卡片可见可恢复）。
//
// 失败仅记日志。
func tryFixNpmPrefix() {
	if LoadSettings().dirValue("npm-prefix") != "" {
		return // 已由设置卡片配置，或本修复此前已完成
	}
	effective := lookupEnvRegAny("User", "NPM_CONFIG_PREFIX", "npm_config_prefix")
	if effective == "" {
		effective = lookupEnvRegAny("Machine", "NPM_CONFIG_PREFIX", "npm_config_prefix")
	}
	if effective == "" {
		// .npmrc 里路径以 \\ 转义存储，比对前还原
		effective = strings.ReplaceAll(npmrcValue("prefix"), `\\`, `\`)
	}
	if effective != "" && !samePath(effective, currentLink("node")) {
		return // 用户自设的真实目录，尊重
	}
	dir := filepath.Join(defaultDirRoot(), "npm-global")
	if msg := applyDirSetting("npm-prefix", dir); msg != "" {
		logf("npm 全局 prefix 改指固定目录失败（忽略）: %s", msg)
		return
	}
	if effective != "" {
		logf("npm 全局 prefix 原指向版本入口 %s（切换版本会丢全局包），已改指固定目录 %s", effective, dir)
	} else {
		logf("npm 全局目录已指向固定目录 %s（与版本切换解耦）", dir)
	}
}

// mustLedger 读账本，失败返回空账本（只读场景容错）。
func mustLedger() *Ledger {
	l, err := LoadLedger()
	if err != nil {
		logf("账本读取失败: %v", err)
		if l == nil {
			return &Ledger{}
		}
	}
	return l
}

// jdk8LegacyVerRe 历史 JDK 8 登记版本号/目录名：沿用了 Temurin 发布名（jdk8u504-b01）。
var jdk8LegacyVerRe = regexp.MustCompile(`^jdk8u(\d+)(?:-b\d+)?$`)

// migrateLegacyJava8Names 启动迁移：把历史 JDK 8 自下载条目从 Temurin 发布名
// （jdk8u504-b01）规范化为官方写法 1.8.0_504——版本目录改名、账本条目同步更新，
// 切换入口 junction 若指向旧路径则重指。目录已缺失的条目只改写文本。
// 返回迁移条目数；任一步失败则整体放弃（账本保持原样，下次启动自动重试）。
func migrateLegacyJava8Names() int {
	n := 0
	err := updateLedger(func(l *Ledger) error {
		for i := range l.Java {
			e := &l.Java[i]
			m := jdk8LegacyVerRe.FindStringSubmatch(e.Version)
			if m == nil || e.Origin != "download" {
				continue
			}
			nv := "1.8.0_" + m[1]
			conflict := false
			for j, o := range l.Java {
				if j != i && strings.EqualFold(o.Version, nv) {
					conflict = true
				}
			}
			if conflict {
				logf("JDK 8 迁移跳过：账本已存在 %s", nv)
				continue
			}
			nd := filepath.Join(filepath.Dir(e.Path), nv)
			if _, err := os.Stat(e.Path); err == nil {
				if _, err := os.Stat(nd); err == nil {
					logf("JDK 8 迁移跳过：目标目录已存在 %s", nd)
					continue
				}
				if err := os.Rename(e.Path, nd); err != nil {
					return fmt.Errorf("重命名 %s → %s 失败: %w", e.Path, nd, err)
				}
				link := currentLink("java")
				if t := linkTarget(link); t != "" && strings.EqualFold(filepath.Clean(t), filepath.Clean(e.Path)) {
					if err := setJunction(link, nd); err != nil {
						return fmt.Errorf("重指入口 %s 失败: %w", link, err)
					}
				}
			}
			logf("JDK 8 条目规范化: %s → %s", e.Version, nv)
			e.Version, e.Path = nv, nd
			n++
		}
		return nil
	})
	if err != nil {
		logf("JDK 8 版本号迁移未完成（下次启动自动重试）: %v", err)
	}
	return n
}

// repairLinks 环境变量已接管但 current\ 入口链接丢失时重建。
// 账本为空时先从接管备份里的旧入口重新导入。返回是否做了修复。
func repairLinks() bool {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	ledger := mustLedger()
	fixed, needSave := false, false
	for _, kind := range kinds {
		// 用 linkUsable 而非 linkTarget：悬空 junction（目标被删）也必须重建
		if linkUsable(kind, currentLink(kind)) {
			continue
		}
		if len(*ledger.entries(kind)) == 0 && reimportFromBackup(ledger, kind) {
			needSave = true
		}
		if len(*ledger.entries(kind)) == 0 {
			continue // 没有版本可指，不建空入口（等安装版本后接管流程再建）
		}
		if ensureLink(ledger, kind, "") != "" {
			fixed = true
		}
	}
	if needSave {
		if err := ledger.Save(); err != nil {
			logf("修复导入后账本保存失败: %v", err)
		}
	}
	return fixed
}

// reimportFromBackup 从账本备份的旧 PATH/JAVA_HOME 里找回旧运行时并导入。
func reimportFromBackup(ledger *Ledger, kind string) bool {
	var sources []string
	if kind == "java" && ledger.JavaHomeBackup != "" {
		sources = append(sources, filepath.Join(ledger.JavaHomeBackup, "bin"))
	}
	if kind == "go" && ledger.GoRootBackup != "" {
		sources = append(sources, filepath.Join(ledger.GoRootBackup, "bin"))
	}
	for _, p := range splitPathList(ledger.EnvBackup) {
		if kind == "java" && (looksLikeJDKBin(p) || isOracleJavapath(p)) {
			sources = append(sources, p)
		}
		if kind == "node" && looksLikeNodeDir(p) {
			sources = append(sources, p)
		}
		if kind == "go" && looksLikeGoBin(p) {
			sources = append(sources, p)
		}
		if kind == "python" && (looksLikePythonDir(p) || looksLikePythonScripts(p)) {
			sources = append(sources, p)
		}
		if kind == "rust" && looksLikeRustBin(p) {
			sources = append(sources, p)
		}
	}
	added := false
	for _, s := range sources {
		if label, _ := importLegacy(ledger, kind, s); label != "" {
			added = true
		}
	}
	return added
}
