package main

import (
	"strings"
	"testing"
)

// mkRule 构造测试用登记项。
func mkRule(style, section, key string) auditRule {
	return auditRule{Tool: "t", Style: style, Section: section, Key: key}
}

func TestLookupKVStyles(t *testing.T) {
	cases := []struct {
		name string
		data string
		rule auditRule
		want string
	}{
		{"npmrc", "registry=https://x\r\ncache = D:\\npm-cache\r\nstrict=0\r\n", mkRule("npmrc", "", "cache"), `D:\npm-cache`},
		{"npmrc-comment", "; cache=old\n#cache=old2\ncache=D:\\a\n", mkRule("npmrc", "", "cache"), `D:\a`},
		{"npmrc-key-suffix", "//registry.npmjs.org/:_authToken=npm_x\ncache=D:\\b\n", mkRule("npmrc", "", "cache"), `D:\b`},
		{"ini-section", "[global]\ncache-dir = D:\\pip\n[other]\ncache-dir = D:\\bad\n", mkRule("ini", "global", "cache-dir"), `D:\pip`},
		{"toml-table", "x = 1\n[build]\ntarget-dir = \"D:\\tgt\"\n[other]\ntarget-dir = 2\n", mkRule("toml", "build", "target-dir"), `D:\tgt`},
		{"toml-top", "cache-dir = 'D:\\uv'\n[tables]\ncache-dir = 9\n", mkRule("toml", "", "cache-dir"), `D:\uv`},
		{"yarnrc", "# c\ncache-folder \"D:\\\\yarn\"\nversion \"1\"\n", mkRule("yarnrc", "", "cache-folder"), `D:\\yarn`}, // 文件原文是 JSON 转义的双反斜杠，解析保留原样
		{"yarnrc", "cache-folder 'D:\\yarn'\n", mkRule("yarnrc", "", "cache-folder"), `D:\yarn`},
		{"xml", "<settings>\n  <localRepository>D:\\m2</localRepository>\n</settings>\n", mkRule("xml", "", "localRepository"), `D:\m2`},
		{"miss", "a=1\nb=2\n", mkRule("npmrc", "", "cache"), ""},
	}
	for _, c := range cases {
		loc, ok := lookupKV([]byte(c.data), c.rule)
		if (c.want != "") != ok {
			t.Fatalf("%s: found=%v want=%q", c.name, ok, c.want)
		}
		if ok && loc.value != c.want {
			t.Fatalf("%s: value=%q want %q", c.name, loc.value, c.want)
		}
	}
}

// TestUpdateKeepsBytes 原位更新必须只动值片段：行尾、注释、其余行、引号风格全保留。
func TestUpdateKeepsBytes(t *testing.T) {
	data := []byte("# keep me\r\nregistry=https://x\r\n cache  =  \"D:\\old\"\r\nlast=1\r\n")
	r := mkRule("npmrc", "", "cache")
	loc, ok := lookupKV(data, r)
	if !ok || loc.value != `D:\old` {
		t.Fatalf("定位失败: %+v", loc)
	}
	out := string(replaceValue(data, r, loc, `D:\dev\npm-cache`))
	if !strings.Contains(out, `"D:\dev\npm-cache"`) {
		t.Fatalf("值未原位替换或引号丢失: %q", out)
	}
	if !strings.Contains(out, "# keep me\r\nregistry=https://x\r\n") || !strings.HasSuffix(out, "last=1\r\n") {
		t.Fatalf("其余字节被扰动: %q", out)
	}
}

// TestRemoveLine 删行必须连同行尾符一起删，不留空行差异。
func TestRemoveLine(t *testing.T) {
	data := []byte("a=1\ncache=D:\\x\nb=2\n")
	r := mkRule("npmrc", "", "cache")
	loc, ok := lookupKV(data, r)
	if !ok {
		t.Fatal("定位失败")
	}
	out := string(append(append([]byte{}, data[:loc.lineStart]...), data[loc.lineEnd:]...))
	if out != "a=1\nb=2\n" {
		t.Fatalf("删行结果异常: %q", out)
	}
}

// TestYarnrcEscape yarnrc 双引号值是 JSON 转义风格：写回必须转义反斜杠。
func TestYarnrcEscape(t *testing.T) {
	data := []byte("cache-folder \"D:\\\\old\"\nlastUpdateCheck 123\n") // 文件原文含双反斜杠
	r := mkRule("yarnrc", "", "cache-folder")
	loc, ok := lookupKV(data, r)
	if !ok {
		t.Fatal("定位失败")
	}
	out := string(replaceValue(data, r, loc, `D:\dev\yarn-cache`))
	if !strings.Contains(out, `"D:\\dev\\yarn-cache"`) {
		t.Fatalf("yarnrc 写回未转义: %q", out)
	}
	if !strings.Contains(out, "lastUpdateCheck 123\n") {
		t.Fatalf("其余行被扰动: %q", out)
	}
}

func TestExpandPercent(t *testing.T) {
	t.Setenv("TESTVAR_X", "C:\\Users\\me")
	if got := expandPercent("%TESTVAR_X%\\npm"); got != "C:\\Users\\me\\npm" {
		t.Fatalf("展开失败: %q", got)
	}
	if got := expandPercent("%NO_SUCH_VAR_X%\\a"); !strings.Contains(got, "%NO_SUCH_VAR_X%") {
		t.Fatalf("未知变量应原样保留: %q", got)
	}
}
