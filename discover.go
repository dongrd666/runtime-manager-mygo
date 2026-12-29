package main

import (
	"path/filepath"
	"strings"
)

// ---------- 首次启动：发现本机已装的运行时 ----------
//
// 接管流程（takeoverCore）里有「从 PATH 导入旧版本」的能力，但它只在账本已有版本、
// 需要接管时才会执行；全新用户账本为空 → NeedsTakeover=false → 永远不会导入，
// 结果就是「电脑明明装着 JDK，打开程序五个页签全空」。这里把发现动作单独提前：
// **只读环境变量、只登记目录，绝不改写任何环境变量或用户文件**。

// kindPath 一个「某分区的候选安装目录」候选项。
type kindPath struct {
	kind string
	path string
}

// discoverIfEmpty 账本为空时执行一次系统发现，返回导入的版本描述列表。
// 账本非空说明用户已经用过本程序（或已手动添加过），不再自动导入，避免反复扫描。
func discoverIfEmpty() []string {
	if !ledgerIsEmpty() {
		return nil
	}
	return discoverFromSystem()
}

// ledgerIsEmpty 账本里是否一个版本都没有（全新使用者的状态）。
// 读失败也当作非空：那种情况下应把错误交给扫描流程显示，不该擅自导入。
func ledgerIsEmpty() bool {
	ledger, err := LoadLedger()
	if err != nil {
		return false
	}
	total := len(ledger.Java) + len(ledger.Node) + len(ledger.Go) + len(ledger.Python) + len(ledger.Rust)
	return total == 0
}

// discoverFromSystem 扫描机器级与用户级 PATH、JAVA_HOME/GOROOT，
// 把能识别的运行时目录登记进账本（origin=path）。返回如 "JDK 17.0.6" 的导入列表。
func discoverFromSystem() []string {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	ledger, err := LoadLedger()
	if err != nil {
		logf("系统发现跳过：账本读取失败: %v", err)
		return nil
	}
	var imported []string
	for _, c := range discoveryCandidates() {
		if label, _ := importLegacy(ledger, c.kind, c.path); label != "" {
			imported = append(imported, label)
		}
	}
	if len(imported) == 0 {
		return nil // 什么都没发现就不写文件：只读目录下不会因此白报一次写失败
	}
	if err := ledger.Save(); err != nil {
		logf("系统发现导入保存账本失败: %v", err)
		return nil
	}
	logf("已从系统环境变量导入 %d 个已装运行时: %s", len(imported), strings.Join(imported, "、"))
	return imported
}

// discoveryCandidates 从环境变量里挑出「看起来是运行时安装位置」的候选目录（含 JAVA_HOME/GOROOT）。
// 判定顺序与 takeoverCore 保持一致，避免同一目录在两条路径下被归到不同分区。
func discoveryCandidates() []kindPath {
	var out []kindPath
	seen := map[string]bool{}
	add := func(kind, p string) {
		if p == "" || isOursPath(p) {
			return // 本程序自己的 current\ 入口不需要再导入
		}
		key := kind + "|" + strings.ToLower(filepath.Clean(p))
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, kindPath{kind: kind, path: p})
	}
	// nvm 等工具往 PATH 里写的是 %NVM_SYMLINK% 这类变量引用，识别前先展开；
	// 本函数只读、从不写回环境变量，展开值不会污染任何持久化数据。
	ex := newEnvExpander()
	for _, scope := range []string{"Machine", "User"} {
		for _, p := range splitPathList(getEnvReg(scope, "Path")) {
			p = ex.expand(p)
			switch {
			case looksLikeJDKBin(p):
				add("java", p)
			case isOracleJavapath(p):
				continue // Oracle 的 java.exe 桩，指向注册表里的 JRE，不是安装目录
			case looksLikeGoBin(p):
				add("go", p)
			case looksLikeRustBin(p):
				add("rust", p)
			case looksLikePythonDir(p):
				add("python", p)
			case looksLikePythonScripts(p):
				add("python", filepath.Dir(p)) // Scripts 的父目录才是 Python 根
			case looksLikeNodeDir(p):
				add("node", p)
			}
		}
	}
	// 变量单独设置、没进 PATH 的安装位置
	for _, scope := range []string{"Machine", "User"} {
		if jh := ex.expand(getEnvReg(scope, "JAVA_HOME")); jh != "" {
			add("java", filepath.Join(jh, "bin"))
		}
		if gr := ex.expand(getEnvReg(scope, "GOROOT")); gr != "" {
			add("go", filepath.Join(gr, "bin"))
		}
	}
	return out
}
