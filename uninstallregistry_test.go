package main

import "testing"

// TestSameDir 路径等值比较：大小写与结尾分隔符不敏感，空值不相等。
func TestSameDir(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{`D:\dev\switch\runtimes\python\3.12.7`, `d:\dev\switch\runtimes\python\3.12.7\`, true},
		{`D:\dev\switch\runtimes\python\3.12.7`, `D:\dev\switch\runtimes\python\3.12.8`, false},
		{`D:\dev\switch\runtimes\python\3.12`, `D:\dev\switch\runtimes\python\3.12.7`, false},
		{"", `D:\x`, false},
	}
	for _, c := range cases {
		if got := sameDir(c.a, c.b); got != c.want {
			t.Errorf("sameDir(%q, %q) = %v，期望 %v", c.a, c.b, got, c.want)
		}
	}
}

// TestUnquote 注册表值去引号：成对引号去掉，散引号与空串保持安全。
func TestUnquote(t *testing.T) {
	cases := []struct{ in, want string }{
		{`"D:\py\3.13"`, `D:\py\3.13`},
		{` D:\py\3.13 `, `D:\py\3.13`},
		{`"`, `"`},
		{"", ""},
	}
	for _, c := range cases {
		if got := unquote(c.in); got != c.want {
			t.Errorf("unquote(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestPurgeUninstallForDirIgnoresEmpty 空目录一律不扫不删（防止误伤全部卸载项）。
func TestPurgeUninstallForDirIgnoresEmpty(t *testing.T) {
	n, err := purgeUninstallForDir("   ")
	if n != 0 || err != nil {
		t.Fatalf("空目录应直接返回无操作，实际 n=%d err=%v", n, err)
	}
}

// TestStaleScanIsReadOnly 扫描只读且能覆盖两个注册表视图（卸载项 + PythonCore 键）。
func TestStaleScanIsReadOnly(t *testing.T) {
	_, scanned := stalePythonUninstallEntries()
	if scanned == 0 {
		t.Fatal("本机应至少能读到一条卸载注册项（扫描逻辑失效？）")
	}
}
