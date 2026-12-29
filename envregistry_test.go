package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// nvm-windows 往 PATH 里写的是 %NVM_SYMLINK% 变量字面量（注册表 REG_EXPAND_SZ，
// GetStringValue 读到的是未展开原文）。这组测试锁定「识别侧展开、判定成功」的回归，
// 以及展开器的边界行为（未知变量保留、嵌套、防环）。

func TestExpandOnceNvmStyleEntry(t *testing.T) {
	// 假 nvm symlink 目录：里面放 node.exe，模拟 %NVM_SYMLINK% 指向的位置
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "node.exe"), []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"NVM_SYMLINK": dir}

	e, changed := expandOnce(`%NVM_SYMLINK%`, vars)
	if !changed {
		t.Fatal("已知变量应被展开")
	}
	if e != dir {
		t.Fatalf("展开结果 = %q, 期望 %q", e, dir)
	}
	if !looksLikeNodeDir(e) {
		t.Fatalf("展开后的条目应能被 looksLikeNodeDir 识别: %q", e)
	}
	// 原文不认：确认修复前确实扫不到（回归的根因侧）
	if looksLikeNodeDir(`%NVM_SYMLINK%`) {
		t.Fatal("未展开的字面量不应被识别")
	}
}

func TestExpandOnceEdgeCases(t *testing.T) {
	vars := map[string]string{
		"FOO":  `C:\foo`,
		"NEST": `%FOO%\nest`,
		"LOOP": `%LOOP%`,
	}
	tests := []struct {
		name, in, want string
		changed        bool
	}{
		{"普通展开", `%FOO%\bin`, `C:\foo\bin`, true},
		{"变量名大小写不敏感", `%foo%\bin`, `C:\foo\bin`, true},
		{"条目中后段变量", `C:\x;%FOO%`, `C:\x;C:\foo`, true},
		{"未知变量保留", `%UNKNOWN_VAR_XY%`, `%UNKNOWN_VAR_XY%`, false},
		{"嵌套变量单轮只展开外层", `%NEST%`, `%FOO%\nest`, true},
		{"非法变量名保留", `%USER-NAME%`, `%USER-NAME%`, false},
		{"空变量名保留", `100%%`, `100%%`, false},
		{"不成对的百分号保留", `50%`, `50%`, false},
		{"无变量原样返回", `C:\plain\bin`, `C:\plain\bin`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed := expandOnce(tt.in, vars)
			if got != tt.want || changed != tt.changed {
				t.Fatalf("expandOnce(%q) = (%q, %v), 期望 (%q, %v)", tt.in, got, changed, tt.want, tt.changed)
			}
		})
	}
}

func TestExpanderMultiRound(t *testing.T) {
	// 嵌套引用要靠多轮收敛；环形引用必须被轮数上限截断而不是死循环
	e := &envExpander{vars: map[string]string{
		"FOO":  `C:\foo`,
		"NEST": `%FOO%\nest`,
		"LOOP": `%LOOP%`,
	}}
	if got, want := e.expand(`%NEST%\bin`), `C:\foo\nest\bin`; got != want {
		t.Fatalf("嵌套展开 = %q, 期望 %q", got, want)
	}
	if got := e.expand(`%LOOP%`); !strings.Contains(got, `%LOOP%`) {
		t.Fatalf("环形引用应在上限处截断并保留字面量, got %q", got)
	}
}

func TestNewEnvExpanderReadsProcessEnv(t *testing.T) {
	// 冒烟：真实环境里注册表 Windir 存的是 %SystemRoot% 嵌套引用，
	// 展开器必须多轮收敛到真实目录（注册表层覆盖进程快照层也在此体现）。
	if os.Getenv("SystemRoot") == "" {
		t.Skip("环境里没有 SystemRoot，跳过")
	}
	e := newEnvExpander()
	got := e.expand(`%windir%`)
	if strings.Contains(got, "%") || !strings.EqualFold(got, os.Getenv("Windir")) {
		t.Fatalf("展开 %%windir%% = %q, 期望 %q", got, os.Getenv("Windir"))
	}
}
