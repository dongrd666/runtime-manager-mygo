package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDiscoveryCandidatesSkipOurs 首启发现绝不能把本程序自己的 current\ 入口当成
// 「电脑上已有的第三方安装」登记进来，否则账本会出现指向自己 junction 的条目。
func TestDiscoveryCandidatesSkipOurs(t *testing.T) {
	for _, c := range discoveryCandidates() {
		if c.path == "" {
			t.Fatalf("出现空候选路径: kind=%s", c.kind)
		}
		if isOursPath(c.path) || isUnder(ExeDir, c.path) {
			t.Errorf("候选路径不应落在本程序便携根内: kind=%s path=%s (ExeDir=%s)", c.kind, c.path, ExeDir)
		}
		if !knownKind(c.kind) {
			t.Errorf("候选分区非法: %s", c.kind)
		}
	}
}

// TestDiscoveryCandidatesNoDuplicate 同一分区同一目录只应出现一次：
// 机器级与用户级 PATH 常含同一条目，重复导入会反复探测子进程。
func TestDiscoveryCandidatesNoDuplicate(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range discoveryCandidates() {
		key := c.kind + "|" + strings.ToLower(filepath.Clean(c.path))
		if seen[key] {
			t.Errorf("候选重复: %s", key)
		}
		seen[key] = true
	}
}

// TestImportLegacyRejectsFakeDir 登记前必须校验运行时标志文件，
// 避免把一个只是名字像的目录（甚至空目录）记进账本。
func TestImportLegacyRejectsFakeDir(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(fake, 0o755); err != nil {
		t.Fatalf("建临时目录失败: %v", err)
	}
	ledger := &Ledger{}
	label, root := importLegacy(ledger, "java", fake)
	if label != "" {
		t.Errorf("空目录不该被导入，得到 label=%q", label)
	}
	if root != "" {
		t.Errorf("标志文件缺失时应整体判定为不可用，root 应为空，得到 %q", root)
	}
	if len(ledger.Java) != 0 {
		t.Errorf("账本不应出现条目，实际 %d 条", len(ledger.Java))
	}
}
