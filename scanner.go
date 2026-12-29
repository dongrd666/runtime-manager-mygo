package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// ---------- 数据结构（序列化后直接交给前端渲染） ----------

// VersionItem 账本中的一个运行时版本。
type VersionItem struct {
	Version string `json:"version"`
	Path    string `json:"path"`
	Origin  string `json:"origin"` // download=自下载 | manual=外部引用
	Active  bool   `json:"active"` // 是否当前生效（junction 指向它）
	Missing bool   `json:"missing"`
	Archive string `json:"archive,omitempty"` // 安装压缩包路径（便携根内探测，空=未找到）
}

// archiveExts 可识别的安装压缩包扩展名（.tar.gz 的末级扩展名为 .gz，已覆盖）。
var archiveExts = map[string]bool{
	".zip": true, ".7z": true, ".gz": true, ".tgz": true,
	".rar": true, ".xz": true, ".exe": true, ".msi": true,
}

// findArchive 在便携根内探测某版本的安装压缩包：
// 依次查 archives\{kind}\（下载缓存与用户自整理压缩包同处）→ runtimes\{kind}\ 同级文件；
// 文件名需包含版本号或其别名（如 JDK 8 的 1.8.0_504 ↔ 8u504，不区分大小写），
// 多个命中取修改时间最新的一个。
func findArchive(kind, version string) string {
	if version == "" {
		return ""
	}
	dirs := []string{
		archiveDir(kind),
		runtimesDir(kind),
	}
	aliases := versionZipAliases(strings.ToLower(version))
	var best string
	var bestMod time.Time
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, en := range entries {
			if en.IsDir() || !archiveExts[strings.ToLower(filepath.Ext(en.Name()))] {
				continue
			}
			ln := strings.ToLower(en.Name())
			hit := false
			for _, a := range aliases {
				if a != "" && strings.Contains(ln, a) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
			fi, err := en.Info()
			if err != nil {
				continue
			}
			if best == "" || fi.ModTime().After(bestMod) {
				best = filepath.Join(dir, en.Name())
				bestMod = fi.ModTime()
			}
		}
	}
	return best
}

// Evidence 一条环境变量证据。
type Evidence struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// EnvVar 本程序负责设置的环境变量地址（界面展示、可点击打开）。
type EnvVar struct {
	Name  string `json:"name"`  // JAVA_HOME / PATH
	Value string `json:"value"` // 指向的目录地址（本程序 current 入口）
	InEnv bool   `json:"inEnv"` // 系统变量现值是否确为该地址（PATH 是否含该条目）
}

// RuntimeStatus 单个语言分区的完整快照。
type RuntimeStatus struct {
	Kind       string        `json:"kind"`
	Versions   []VersionItem `json:"versions"`
	Active     string        `json:"active"`     // 当前生效版本号，空=无
	Link       string        `json:"link"`       // current\{java,node} 入口路径
	LinkTarget string        `json:"linkTarget"` // 入口 junction 指向
	TakenOver  bool          `json:"takenOver"`  // 环境变量是否已受本程序接管（且入口可用）
	Applicable bool          `json:"applicable"` // 账本中是否有版本（无版本的分区谈不上接管）
	Env        []Evidence    `json:"env"`        // JAVA_HOME / PATH 现状证据
	EnvVars    []EnvVar      `json:"envVars"`    // 本程序设置的环境变量地址（展示用）
	External   []string      `json:"external"`   // 检测到的外部旧入口（接管时要处理的）
	Notice     string        `json:"notice"`     // 需要用户注意的异常
}

// ScanResult 一次全量扫描的结果。
type ScanResult struct {
	Java          RuntimeStatus `json:"java"`
	Node          RuntimeStatus `json:"node"`
	Go            RuntimeStatus `json:"go"`
	Python        RuntimeStatus `json:"python"`
	Rust          RuntimeStatus `json:"rust"`
	Elevated      bool          `json:"elevated"`
	NeedsTakeover bool          `json:"needsTakeover"` // 任一侧尚未接管
	TakeoverOff   bool          `json:"takeoverOff"`   // 用户已选择不再自动接管
	DeadEntries   []string      `json:"deadEntries"`   // 系统 PATH 中已失效的本程序入口条目
	ConfigIssues  []ConfigIssue `json:"configIssues"`  // 工具配置文件体检发现的路径问题（详见 configaudit.go）
	Timestamp     string        `json:"timestamp"`
}

// SwitchResult 一次切换/卸载/接管操作的结果。
type SwitchResult struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// ---------- 通用工具 ----------

// hiddenCmdTimeout 静默命令的执行上限：探测损坏的 java.exe/node.exe 可能永久挂起，
// 而首次启动一定会跑探测，没有上限就会把接管协程钉死。
const hiddenCmdTimeout = 5 * time.Second

// runHidden 静默执行命令（不弹控制台窗口），返回合并输出；超时后强制结束进程。
func runHidden(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), hiddenCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return buf.String(), fmt.Errorf("命令超时（%s）: %s", hiddenCmdTimeout, name)
	}
	return buf.String(), err
}

// linkTarget 读取符号链接/junction 的指向目标；不是链接或读取失败返回空串。
// Windows 下 reparse point 可能带 \??\ 设备前缀，需要剥掉。
func linkTarget(path string) string {
	t, err := os.Readlink(path)
	if err != nil {
		return ""
	}
	t = strings.TrimPrefix(t, `\\?\`)
	t = strings.TrimPrefix(t, `\??\`)
	return t
}

var versionRe = regexp.MustCompile(`v?\d+\.\d+(\.\d+)?([._+][\w.-]+)?`)

// extractVersion 从命令输出里抓版本号。
func extractVersion(out string) string {
	m := versionRe.FindString(strings.TrimSpace(out))
	return strings.TrimPrefix(m, "v")
}

// safeVersion 白名单校验：字母数字点下划线加号连字符（防参数注入）。
var safeVersion = regexp.MustCompile(`^[\w.+\-]+$`)

// ---------- 扫描 ----------

// kinds 本程序管理的全部运行时分区。
var kinds = []string{"java", "node", "go", "python", "rust"}

// knownKind 分区名是否受支持（下载、添加已有版本等入口都用它做参数校验）。
func knownKind(kind string) bool {
	for _, k := range kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// scanAll 基于账本 + junction 全量扫描各语言运行时状态。
func scanAll(elevated bool) ScanResult {
	ledger, err := LoadLedger()
	notice := ""
	if err != nil {
		notice = "账本读取失败（本次按空账本显示）: " + err.Error()
	}
	if ledger == nil {
		ledger = &Ledger{}
	}
	res := ScanResult{
		Java:      scanKind(ledger, "java", elevated),
		Node:      scanKind(ledger, "node", elevated),
		Go:        scanKind(ledger, "go", elevated),
		Python:    scanKind(ledger, "python", elevated),
		Rust:      scanKind(ledger, "rust", elevated),
		Elevated:  elevated,
		Timestamp: nowStamp(),
	}
	if notice != "" {
		res.Java.Notice = notice
		res.Node.Notice = notice
		res.Go.Notice = notice
		res.Python.Notice = notice
		res.Rust.Notice = notice
	}
	// 只有「账本里确实有版本」的分区才要求接管：没有版本时入口无法建立，
	// 不该因此每次启动都判定未接管并重写一遍系统环境变量。
	res.NeedsTakeover = false
	for _, st := range []RuntimeStatus{res.Java, res.Node, res.Go, res.Python, res.Rust} {
		if st.Applicable && !st.TakenOver {
			res.NeedsTakeover = true
			break
		}
	}
	// 用户已显式「恢复原环境」：不再提示接管，但失效条目仍要展示以便清理
	res.TakeoverOff = LoadSettings().TakeoverOff
	if res.TakeoverOff {
		res.NeedsTakeover = false
	}
	res.DeadEntries = deadOurEntries()
	res.ConfigIssues = auditConfigFiles() // 工具 rc 文件路径体检（第②层覆盖）
	return res
}

// linkUsable 入口 junction 是否真的可用：本身是链接、目标存在，且目标内含该运行时的校验文件。
// 只比对环境变量文本会把「PATH 里还留着旧条目但入口已被删」误判成已接管。
func linkUsable(kind, link string) bool {
	t := linkTarget(link)
	if t == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(t, runtimeMarker(kind)))
	return err == nil
}

// scanKind 扫描单个语言分区。
func scanKind(ledger *Ledger, kind string, elevated bool) RuntimeStatus {
	st := RuntimeStatus{Kind: kind, Link: currentLink(kind)}

	// 入口 junction 现状
	if t := linkTarget(st.Link); t != "" {
		st.LinkTarget = t
	} else if _, err := os.Lstat(st.Link); err == nil && linkTarget(st.Link) == "" {
		st.Notice = fmt.Sprintf("入口 %s 是实体目录而非链接（切换或重启时将自动清理误建的空目录；非空需手动处理）", st.Link)
	}

	// 账本版本列表
	for _, e := range *ledger.entries(kind) {
		item := VersionItem{Version: e.Version, Path: e.Path, Origin: e.Origin}
		item.Archive = findArchive(kind, e.Version)
		if _, err := os.Stat(e.Path); err != nil {
			item.Missing = true
		}
		if st.LinkTarget != "" && samePath(st.LinkTarget, e.Path) {
			item.Active = true
			st.Active = e.Version
		}
		st.Versions = append(st.Versions, item)
	}
	if st.LinkTarget != "" && st.Active == "" {
		st.Notice = "入口链接指向的版本不在账本中: " + st.LinkTarget
	}
	st.Applicable = len(st.Versions) > 0
	// 入口必须真的能解析出可执行文件；只有环境变量文本对得上不算接管成功
	linkOK := linkUsable(kind, st.Link)
	if !linkOK && st.Notice == "" {
		st.Notice = "切换入口缺失或目标不完整（安装版本后会自动重建）"
	}

	// 环境变量接管状态与证据
	machinePath := splitPathList(getEnvReg("Machine", "Path"))
	switch kind {
	case "java":
		jh := getEnvReg("Machine", "JAVA_HOME")
		ours := samePath(jh, st.Link)
		inPath := containsPathEntry(machinePath, filepath.Join(st.Link, "bin"))
		st.TakenOver = ours && jh != "" && inPath && linkOK
		st.EnvVars = []EnvVar{
			{Name: "JAVA_HOME", Value: st.Link, InEnv: ours && jh != "" && linkOK},
			{Name: "PATH", Value: filepath.Join(st.Link, "bin"), InEnv: inPath && linkOK},
		}
		st.Env = append(st.Env,
			Evidence{Label: "JAVA_HOME（系统）", Value: orPlaceholder(jh)},
			Evidence{Label: "PATH 含入口 bin", Value: boolCN(inPath)},
			Evidence{Label: "切换入口", Value: linkStateText(linkOK, st.Link)})
		if jh != "" && !ours {
			st.External = append(st.External, "JAVA_HOME → "+jh)
		}
	case "go":
		// Go 双证据：GOROOT 指入口 + PATH 含入口 bin（IDE 与命令行各有依赖）
		gr := getEnvReg("Machine", "GOROOT")
		ours := samePath(gr, st.Link)
		inPath := containsPathEntry(machinePath, filepath.Join(st.Link, "bin"))
		st.TakenOver = inPath && gr != "" && ours && linkOK
		st.EnvVars = []EnvVar{
			{Name: "GOROOT", Value: st.Link, InEnv: ours && gr != "" && linkOK},
			{Name: "PATH", Value: filepath.Join(st.Link, "bin"), InEnv: inPath && linkOK},
		}
		st.Env = append(st.Env,
			Evidence{Label: "GOROOT（系统）", Value: orPlaceholder(gr)},
			Evidence{Label: "PATH 含入口 bin", Value: boolCN(inPath)},
			Evidence{Label: "切换入口", Value: linkStateText(linkOK, st.Link)})
		if gr != "" && !ours {
			st.External = append(st.External, "GOROOT → "+gr)
		}
	case "python":
		// Python 不写 PYTHONHOME（会破坏可移植性），接管证据 = PATH 含入口目录与 Scripts
		inPath := containsPathEntry(machinePath, st.Link)
		inScripts := containsPathEntry(machinePath, filepath.Join(st.Link, "Scripts"))
		st.TakenOver = inPath && inScripts && linkOK
		st.EnvVars = []EnvVar{
			{Name: "PATH", Value: st.Link, InEnv: inPath && linkOK},
			{Name: "PATH", Value: filepath.Join(st.Link, "Scripts"), InEnv: inScripts && linkOK},
		}
		st.Env = append(st.Env,
			Evidence{Label: "PATH 含入口目录", Value: boolCN(inPath)},
			Evidence{Label: "PATH 含入口 Scripts", Value: boolCN(inScripts)},
			Evidence{Label: "切换入口", Value: linkStateText(linkOK, st.Link)})
	case "rust":
		// Rust 接管证据 = PATH 含入口 bin（rustc/cargo 都在这）；无 RUSTROOT 类变量
		inBin := containsPathEntry(machinePath, filepath.Join(st.Link, "bin"))
		st.TakenOver = inBin && linkOK
		st.EnvVars = []EnvVar{
			{Name: "PATH", Value: filepath.Join(st.Link, "bin"), InEnv: inBin && linkOK},
		}
		st.Env = append(st.Env,
			Evidence{Label: "PATH 含入口 bin", Value: boolCN(inBin)},
			Evidence{Label: "切换入口", Value: linkStateText(linkOK, st.Link)})
	default: // node
		inPath := containsPathEntry(machinePath, st.Link)
		st.TakenOver = inPath && linkOK
		st.EnvVars = []EnvVar{
			{Name: "PATH", Value: st.Link, InEnv: inPath && linkOK},
		}
		st.Env = append(st.Env,
			Evidence{Label: "PATH 含入口目录", Value: boolCN(inPath)},
			Evidence{Label: "切换入口", Value: linkStateText(linkOK, st.Link)})
	}
	// 外部旧入口探测：PATH 里疑似同类但非本程序管理的条目。
	// nvm 等工具的条目是 %VAR% 字面量，判定用展开值，展示仍用 PATH 原文（附展开值便于核对）。
	ex := newEnvExpander()
	for _, p := range machinePath {
		if isOurEntry(kind, p) {
			continue
		}
		ext := p
		if q := ex.expand(p); q != p {
			ext = p + "（" + q + "）"
			p = q
		}
		switch kind {
		case "java":
			if looksLikeJDKBin(p) {
				st.External = append(st.External, "PATH → "+ext)
			}
		case "go":
			if looksLikeGoBin(p) {
				st.External = append(st.External, "PATH → "+ext)
			}
		case "python":
			if looksLikePythonDir(p) || looksLikePythonScripts(p) {
				st.External = append(st.External, "PATH → "+ext)
			}
		case "rust":
			if looksLikeRustBin(p) {
				st.External = append(st.External, "PATH → "+ext)
			}
		default:
			if looksLikeNodeDir(p) {
				st.External = append(st.External, "PATH → "+ext)
			}
		}
	}
	if !elevated {
		st.Notice = firstNonEmpty(st.Notice, "当前非管理员运行，切换环境变量将被系统拒绝")
	}
	return st
}

// isOurEntry PATH 条目是否属于本程序管理。
func isOurEntry(kind, p string) bool {
	return isUnder(ExeDir, p) || samePath(p, currentLink("java")) || samePath(p, currentLink("node")) ||
		samePath(p, currentLink("go")) || samePath(p, currentLink("python")) ||
		samePath(p, filepath.Join(currentLink("python"), "Scripts")) ||
		samePath(p, currentLink("rust")) || samePath(p, filepath.Join(currentLink("rust"), "bin"))
}

// looksLikeJDKBin PATH 条目疑似 JDK bin（旧的 jvms 入口等）。
func looksLikeJDKBin(p string) bool {
	l := strings.ToLower(filepath.Clean(p))
	if filepath.Base(l) != "bin" {
		return false
	}
	_, err := os.Stat(filepath.Join(p, "java.exe"))
	return err == nil
}

// looksLikeNodeDir PATH 条目疑似 Node 安装目录（旧的 nvm 入口等）。
func looksLikeNodeDir(p string) bool {
	_, err := os.Stat(filepath.Join(p, "node.exe"))
	return err == nil
}

// looksLikeGoBin PATH 条目疑似 Go 的 bin 目录（旧手动安装/goenv 入口等）。
func looksLikeGoBin(p string) bool {
	l := strings.ToLower(filepath.Clean(p))
	if filepath.Base(l) != "bin" {
		return false
	}
	_, err := os.Stat(filepath.Join(p, "go.exe"))
	return err == nil
}

// looksLikePythonDir PATH 条目疑似 Python 安装根目录。
// 必须同时有 python.exe 与 Lib\os.py：排除 Windows 商店 0 字节别名桩和项目 venv（venv 无标准库副本）。
func looksLikePythonDir(p string) bool {
	if fi, err := os.Stat(filepath.Join(p, "python.exe")); err != nil || fi.Size() < 100<<10 {
		return false
	}
	_, err := os.Stat(filepath.Join(p, "Lib", "os.py"))
	return err == nil
}

// looksLikePythonScripts PATH 条目疑似 Python 安装根目录下的 Scripts 目录。
func looksLikePythonScripts(p string) bool {
	if !strings.EqualFold(filepath.Base(filepath.Clean(p)), "scripts") {
		return false
	}
	return looksLikePythonDir(filepath.Dir(p))
}

// looksLikeRustBin PATH 条目疑似 Rust 二进制目录：官方工具链 bin、
// rustup 的 .rustup\toolchains\<tc>\bin 或 .cargo\bin（shim 目录）都命中。
func looksLikeRustBin(p string) bool {
	if !strings.EqualFold(filepath.Base(filepath.Clean(p)), "bin") {
		return false
	}
	if _, err := os.Stat(filepath.Join(p, "rustc.exe")); err == nil {
		return true
	}
	_, err := os.Stat(filepath.Join(p, "cargo.exe"))
	return err == nil
}

// splitPathList 拆分 PATH 为条目列表（去空白条目）。
func splitPathList(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// containsPathEntry 判断 PATH 是否已含指定条目（忽略大小写与尾部分隔符）。
func containsPathEntry(list []string, entry string) bool {
	for _, p := range list {
		if samePath(p, entry) || strings.EqualFold(p, entry) {
			return true
		}
	}
	return false
}

func orPlaceholder(s string) string {
	if s == "" {
		return "（未设置）"
	}
	return s
}

func boolCN(b bool) string {
	if b {
		return "是"
	}
	return "否"
}

// linkStateText 切换入口的证据文案：入口不可用时明确指出，避免"PATH 有条目"被误读为已生效。
func linkStateText(ok bool, link string) string {
	if ok {
		return link
	}
	return link + "（失效）"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nowStamp() string {
	return time.Now().Format("2006-01-02 15:04:05")
}
