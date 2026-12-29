package main

// 主题切换回归：外观 Popover 点选即时换肤（Popover 保持打开）、
// 启动按存档生效、settings.json 持久化往返、包级主题状态测后还原。

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// pushThemeState 快照主题全局状态，返回还原函数（themeSetting/curDark 是包级）。
// 顺带 stub 框架 SetSource：离屏测试没有事件循环，真调用会死等（见 theme.go）。
func pushThemeState() func() {
	snapSetting, snapDark := themeSetting, curDark
	snapSet := themeSetSource
	themeSetSource = func(mygo.ThemeSource) {}
	return func() {
		themeSetSource = snapSet
		themeSetting, curDark = snapSetting, snapDark
		applyTokens(tokensForDark(snapDark))
	}
}

func TestThemeStartupApply(t *testing.T) {
	defer pushThemeState()()
	for _, tc := range []struct {
		setting string
		want    string
		dark    bool
	}{
		{"dark", themeDark, true},
		{"light", themeLight, false},
		{"", themeSystem, systemPrefersDark()}, // 无存档=跟随系统
		{"bogus", themeSystem, systemPrefersDark()},
	} {
		initThemeStartup(tc.setting)
		if themeSetting != tc.want {
			t.Errorf("initThemeStartup(%q): 设置=%s, 期望 %s", tc.setting, themeSetting, tc.want)
		}
		if curDark != tc.dark {
			t.Errorf("initThemeStartup(%q): 深色=%v, 期望 %v", tc.setting, curDark, tc.dark)
		}
		if got := colBG; got != tokensForDark(tc.dark).bg {
			t.Errorf("initThemeStartup(%q): 令牌未切换（colBG 不是目标配色）", tc.setting)
		}
	}
}

func TestThemeSettingsRoundTrip(t *testing.T) {
	st := LoadSettings()
	st.Theme = themeDark
	if err := st.Save(); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if got := LoadSettings().Theme; got != themeDark {
		t.Fatalf("读回 theme=%q, 期望 %q", got, themeDark)
	}
}

// TestThemePopoverSwitch 外观图标 → Popover 三选一 → 点选深色立即换肤且不关弹层。
func TestThemePopoverSwitch(t *testing.T) {
	defer pushThemeState()()
	themeSetting, curDark = themeSystem, false
	applyTokens(lightTokens)

	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if test.HasText("点选立即整窗生效") {
		t.Fatal("初始不应展开外观 Popover")
	}
	mustClick(t, test, "外观主题")
	if !test.HasText("点选立即整窗生效") {
		t.Fatal("点击外观图标后应展开 Popover")
	}

	mustClick(t, test, "深色")
	if themeSetting != themeDark || !curDark {
		t.Fatalf("点选深色后: 设置=%s 深色=%v", themeSetting, curDark)
	}
	if colBG != darkTokens.bg {
		t.Fatal("深色令牌未生效（colBG 仍是浅色底）")
	}
	test.Advance(200 * time.Millisecond)
	test.Frame()
	if !test.HasText("点选立即整窗生效") {
		t.Fatal("点选后 Popover 应保持打开（便于连点）")
	}

	mustClick(t, test, "跟随系统")
	if themeSetting != themeSystem {
		t.Fatalf("点选跟随系统后设置=%s", themeSetting)
	}
	test.Advance(200 * time.Millisecond)
	test.Frame()

	// 外观图标收起后再打开：入场动画序号路径（gearJust 同款首帧 Jump）不 panic
	mustClick(t, test, "外观主题")
	test.Advance(200 * time.Millisecond)
	test.Frame()
}
