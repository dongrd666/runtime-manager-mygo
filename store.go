package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ---------- 便携目录布局（exe 同目录） ----------
//
//	<exeDir>\runtimes.json      账本
//	<exeDir>\runtimes\java\     自下载 JDK
//	<exeDir>\runtimes\node\     自下载 Node
//	<exeDir>\runtimes\go\       自下载 Go
//	<exeDir>\runtimes\python\   自下载 Python
//	<exeDir>\runtimes\rust\     自下载 Rust
//	<exeDir>\runtimes\downloads\ zip 缓存
//	<exeDir>\current\java       junction → 选中 JDK（JAVA_HOME 指这）
//	<exeDir>\current\node       junction → 选中 Node（PATH 指这）
//	<exeDir>\current\go         junction → 选中 Go（GOROOT/PATH 指这）
//	<exeDir>\current\python     junction → 选中 Python（PATH/Scripts 指这）
//	<exeDir>\current\rust       junction → 选中 Rust（PATH\bin 指这）

// ExeDir 便携根目录（exe 所在目录）。
var ExeDir = mustExeDir()

func mustExeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func runtimesDir(sub string) string {
	return filepath.Join(ExeDir, "runtimes", sub)
}

// archiveDir 某语言的下载缓存目录（与用户自整理的安装压缩包同处一地）：
// <便携根>\archives\{kind}，下载的安装包成功或失败都只落在这里。
func archiveDir(kind string) string {
	return filepath.Join(ExeDir, "archives", kind)
}

func currentLink(kind string) string {
	return filepath.Join(ExeDir, "current", kind)
}

// ---------- 账本 ----------

// Entry 账本中的一个运行时版本。
type Entry struct {
	Version string `json:"version"`
	Path    string `json:"path"`
	Origin  string `json:"origin"` // "download" | "manual"
}

// Ledger runtimes.json 的结构。
type Ledger struct {
	Java           []Entry `json:"java"`
	Node           []Entry `json:"node"`
	Go             []Entry `json:"go"`
	Python         []Entry `json:"python"`
	Rust           []Entry `json:"rust"`
	EnvBackup      string  `json:"envBackupPathBefore"`     // 接管前的机器 PATH 备份
	JavaHomeBackup string  `json:"envBackupJavaHomeBefore"` // 接管前的机器 JAVA_HOME 备份
	GoRootBackup   string  `json:"envBackupGoRootBefore"`   // 接管前的机器 GOROOT 备份
	mu             sync.Mutex
}

func ledgerPath() string { return filepath.Join(ExeDir, "runtimes.json") }

// ledgerMu 串行化「读账本 → 改 → 写回」的完整过程：不同分区的下载/删除/接管可能
// 并发完成，若各自独立 load→save，后写的会把先写的条目覆盖掉（版本凭空消失）。
var ledgerMu sync.Mutex

// updateLedger 在写锁内读取账本、执行改动并原子写回。
func updateLedger(fn func(*Ledger) error) error {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	l, err := LoadLedger()
	if err != nil {
		return err
	}
	if err := fn(l); err != nil {
		return err
	}
	return l.Save()
}

// LoadLedger 读取账本，文件不存在时返回空账本。
func LoadLedger() (*Ledger, error) {
	l := &Ledger{}
	data, err := os.ReadFile(ledgerPath())
	if err != nil {
		if os.IsNotExist(err) {
			return l, nil
		}
		return l, err
	}
	if err := json.Unmarshal(stripBOM(data), l); err != nil {
		return l, fmt.Errorf("账本解析失败: %w", err)
	}
	return l, nil
}

// stripBOM 去掉 UTF-8 BOM：外部编辑器/PowerShell 可能在文件头写入 EF BB BF，
// Go 的 json 解析会因此直接失败（账本被误判为空导致版本列表全丢）。
func stripBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
}

// Save 原子写入账本（先写临时文件再替换）。
func (l *Ledger) Save() error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp := ledgerPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, ledgerPath())
}

// entries 取某语言的账本切片。
func (l *Ledger) entries(kind string) *[]Entry {
	switch kind {
	case "java":
		return &l.Java
	case "go":
		return &l.Go
	case "python":
		return &l.Python
	case "rust":
		return &l.Rust
	}
	return &l.Node
}

// AddEntry 登记一个版本（同版本号覆盖路径）。
func (l *Ledger) AddEntry(kind, version, path, origin string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	list := l.entries(kind)
	for i := range *list {
		if (*list)[i].Version == version {
			(*list)[i].Path = path
			(*list)[i].Origin = origin
			return
		}
	}
	*list = append(*list, Entry{Version: version, Path: path, Origin: origin})
	sort.Slice(*list, func(i, j int) bool { return versionLess((*list)[j].Version, (*list)[i].Version) })
}

// RemoveEntry 从账本移除一个版本，返回其路径。
func (l *Ledger) RemoveEntry(kind, version string) (Entry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	list := l.entries(kind)
	for i, e := range *list {
		if e.Version == version {
			*list = append((*list)[:i], (*list)[i+1:]...)
			return e, true
		}
	}
	return Entry{}, false
}

// FindEntry 按版本号查条目。
func (l *Ledger) FindEntry(kind, version string) (Entry, bool) {
	for _, e := range *l.entries(kind) {
		if e.Version == version {
			return e, true
		}
	}
	return Entry{}, false
}

// versionLess 语义化版本比较（按数字段降序排序用）。
func versionLess(a, b string) bool {
	pa, pb := strings.FieldsFunc(a, func(r rune) bool { return r == '.' || r == '_' || r == '-' }),
		strings.FieldsFunc(b, func(r rune) bool { return r == '.' || r == '_' || r == '-' })
	for i := 0; i < len(pa) && i < len(pb); i++ {
		var na, nb int
		fmt.Sscanf(pa[i], "%d", &na)
		fmt.Sscanf(pb[i], "%d", &nb)
		if na != nb {
			return na < nb
		}
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return len(pa) < len(pb)
}

// isUnder 判断 target 是否位于 base 目录内（忽略大小写，防止误删外部目录）。
func isUnder(base, target string) bool {
	b, t := strings.ToLower(filepath.Clean(base)), strings.ToLower(filepath.Clean(target))
	return strings.HasPrefix(t, b+string(os.PathSeparator))
}

// samePath 路径等值比较（Windows 忽略大小写与尾部分隔符）。
func samePath(a, b string) bool {
	na := strings.ToLower(strings.TrimRight(filepath.Clean(a), `\/`))
	nb := strings.ToLower(strings.TrimRight(filepath.Clean(b), `\/`))
	return na == nb
}
