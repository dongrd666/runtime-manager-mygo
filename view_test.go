package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// testApp 构造一个可离屏渲染的最小应用状态（Java 分区 1 个版本 + 远程列表）。
func testApp() *App {
	a := NewApp()
	a.st.init()
	a.st.tab = "java"
	a.st.scan = &ScanResult{
		Elevated:  true,
		Timestamp: "2026-11-04 12:00:00",
		Java: RuntimeStatus{
			Kind:       "java",
			Versions:   []VersionItem{{Version: "17.0.6", Path: `D:\x\java`, Origin: "path"}},
			Active:     "17.0.6",
			Link:       `D:\cur\java`,
			TakenOver:  true,
			Applicable: true,
		},
	}
	a.st.remote["java"] = &RemoteList{
		OK: true,
		Versions: []RemoteVersion{
			{Version: "21", Date: "2026-10-22", LTS: true},
			{Version: "20", Date: "2023-07-21"},
		},
	}
	return a
}

func mustClick(t *testing.T, test *ui.Tester, label string) {
	t.Helper()
	if err := test.Click(label); err != nil {
		t.Fatalf("点击 %q 失败: %v", label, err)
	}
	test.Frame()
}

// waitText 轮询渲染若干帧，直到界面出现指定文本（异步回填用）。
func waitText(t *testing.T, test *ui.Tester, want string) bool {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		test.Advance(50 * time.Millisecond)
		test.Frame()
		if test.HasText(want) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// TestRemoteCollapseToggle 回归：可下载列表收起后必须能再次展开。
func TestRemoteCollapseToggle(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if !test.HasText("21") {
		t.Fatal("初始应显示远程列表版本 21")
	}
	mustClick(t, test, "可下载列表：收起")
	if test.HasText("21") {
		t.Fatal("点击折叠后列表应收起")
	}
	mustClick(t, test, "可下载列表：展开")
	if !test.HasText("21") {
		t.Fatal("再次点击箭头后列表应重新展开")
	}
}

// TestInstalledCollapseToggle 同样回归已安装列表的折叠/展开。
func TestInstalledCollapseToggle(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if !test.HasText("17.0.6") {
		t.Fatal("初始应显示已安装版本 17.0.6")
	}
	mustClick(t, test, "已安装列表：收起")
	if test.HasText("17.0.6") {
		t.Fatal("点击折叠后已安装列表应收起")
	}
	mustClick(t, test, "已安装列表：展开")
	if !test.HasText("17.0.6") {
		t.Fatal("再次点击箭头后已安装列表应重新展开")
	}
}

// TestDirsCardToggle 回归目录配置卡展开（曾因 TextInput Key 用法 panic）。
func TestDirsCardToggle(t *testing.T) {
	a := testApp()
	a.st.scan.Go = RuntimeStatus{Kind: "go"}
	a.st.tab = "go"
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	mustClick(t, test, "目录配置：展开")
	// loadDirs 后台协程回填：轮询等待若干帧
	if !waitText(t, test, "Go 模块目录（GOPATH）") {
		t.Fatal("展开后应显示目录配置行")
	}
}

// TestGearMenuPopover ⚙ 菜单：点开出现菜单项，再点收起（PopoverBase 接管）。
func TestGearMenuPopover(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	const gearLabel = "系统环境变量（自动接管）"
	if test.HasText("系统环境自动接管") {
		t.Fatal("初始不应展开 ⚙ 菜单")
	}
	mustClick(t, test, gearLabel)
	if !test.HasText("系统环境自动接管") {
		t.Fatal("点击 ⚙ 后应展开菜单")
	}
	if !test.HasText("恢复原环境") {
		t.Fatal("菜单里应有「恢复原环境」项")
	}
	mustClick(t, test, gearLabel)
	if test.HasText("系统环境自动接管") {
		t.Fatal("再次点击 ⚙ 应收起菜单")
	}
}

// TestScanningCardVsEmptyGuide 空态切换：扫描进行中显示转圈加载卡，
// 扫描结束后才出现「尚无已安装」引导（防止首启探测阶段误导用户）。
func TestScanningCardVsEmptyGuide(t *testing.T) {
	a := testApp()
	a.st.scan.Java.Versions = nil // 构造「无版本」空态
	a.st.scan.Java.Active = ""
	a.st.scanning = true
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if !test.HasText("正在扫描本机已装的 JDK 运行时…") {
		t.Fatal("扫描进行中应显示加载态卡")
	}
	if test.HasText("尚无已安装的 JDK 版本") {
		t.Fatal("扫描中不应提前出现空态引导")
	}
	a.st.scanning = false
	test.Frame()
	if !test.HasText("尚无已安装的 JDK 版本") {
		t.Fatal("扫描结束应切回空态引导")
	}
	if test.HasText("正在扫描本机已装的 JDK 运行时…") {
		t.Fatal("扫描结束后加载态卡应消失")
	}
}

// TestAddingRowPlaceholder 添加已有版本：识别中占位行随 addingKind 出现/消失。
// 有版本时是已安装列表的尾行；空态时由迷你已安装卡承载（顶替引导卡）。
func TestAddingRowPlaceholder(t *testing.T) {
	a := testApp()
	a.st.addingKind, a.st.addingDir = "java", `D:\tools\jdk-17.0.6`
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if !test.HasText("正在识别 jdk-17.0.6 的版本…") {
		t.Fatal("有版本时识别中应显示列表尾行占位")
	}
	// 占位行只该有一份：此时不应再渲染空态/迷你卡
	if test.HasText("尚无已安装的 JDK 版本") {
		t.Fatal("有版本且识别中不应出现空态引导")
	}

	// 空态：改由迷你已安装卡承载占位行
	a.st.scan.Java.Versions = nil
	a.st.scan.Java.Active = ""
	a.st.scanning = true // 迷你卡优先级应高于扫描加载卡
	test.Frame()
	if !test.HasText("正在识别 jdk-17.0.6 的版本…") {
		t.Fatal("空态识别中应显示迷你已安装卡占位")
	}
	if test.HasText("正在扫描本机已装的 JDK 运行时…") {
		t.Fatal("识别中迷你卡应顶替扫描加载卡")
	}

	a.st.addingKind, a.st.addingDir = "", ""
	a.st.scanning = false
	test.Frame()
	if test.HasText("正在识别 jdk-17.0.6 的版本…") {
		t.Fatal("识别完成后占位行应消失")
	}
	if !test.HasText("尚无已安装的 JDK 版本") {
		t.Fatal("空态识别结束应回到空态引导")
	}
}

// TestRemoteFailCenteredBlock 远程列表失败态：居中聚合块渲染主文案、原因与
// Hint 小卡（不再有底部通栏），重试按钮可点击。
func TestRemoteFailCenteredBlock(t *testing.T) {
	a := testApp()
	a.st.remote["java"] = &RemoteList{OK: false, Error: "dial tcp: i/o timeout",
		Hint: "未检测到系统代理或环境变量代理"}
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()
	if !test.HasText("获取版本列表失败") {
		t.Fatal("失败态应渲染主文案「获取版本列表失败」")
	}
	if !test.HasText("网络不通或超时") {
		t.Fatal("网络类失败应在小字显示原因")
	}
	if !test.HasText("未检测到系统代理或环境变量代理") {
		t.Fatal("失败态应渲染 Hint 小卡")
	}
}

// TestRepoDualLinks 可下载卡头双外链：镜像/官方两个目录页入口都渲染。
func TestRepoDualLinks(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()
	if !test.HasText("镜像 ↗") {
		t.Fatal("卡头应渲染「镜像 ↗」外链")
	}
	if !test.HasText("官方 ↗") {
		t.Fatal("卡头应渲染「官方 ↗」外链")
	}
}

// TestActiveRowShowsDisabledSwitchButton 使用中行也渲染禁用态「切换」按钮
// （保留按钮外形、与其他行列对齐），点击不触发切换确认框。
func TestActiveRowShowsDisabledSwitchButton(t *testing.T) {
	a := testApp()
	a.st.scan.Java.Versions = []VersionItem{
		{Version: "17.0.6", Path: `D:\x\java`, Origin: "path", Active: true},
	}
	a.st.scan.Java.Active = "17.0.6"
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if err := test.Click("切换"); err != nil {
		t.Fatal("使用中行应渲染（禁用态）切换按钮，而不是留空或纯文字")
	}
	for i := 0; i < 10; i++ {
		test.Advance(50 * time.Millisecond)
		test.Frame()
	}
	if test.HasText("将重指切换入口") {
		t.Fatal("禁用态切换按钮不应触发切换确认框")
	}
}

// TestSwitchingRowInPlaceFeedback 切换版本：目标行就地显示「切换中…」药丸与
// 转圈按钮，完成后两者消失（「使用中」药丸由 detectFlash 接棒）。
func TestSwitchingRowInPlaceFeedback(t *testing.T) {
	a := testApp()
	// 只在本测试内构造「在用 + 待切换」两行（testApp 的共享夹具不动，其他测试依赖原样）
	a.st.scan.Java.Versions = []VersionItem{
		{Version: "17.0.6", Path: `D:\x\java`, Origin: "path", Active: true},
		{Version: "8u202", Path: `D:\x\java8`, Origin: "path"},
	}
	a.st.switchingKind, a.st.switchingVer = "java", "8u202"
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if !test.HasText("切换中…") {
		t.Fatal("切换中目标行应显示「切换中…」药丸")
	}
	// 「切换」钮已被转圈替身替换：点击（子串可能命中「切换中…」文本）不应触发切换确认框
	if err := test.Click("切换"); err == nil {
		for i := 0; i < 10; i++ {
			test.Advance(50 * time.Millisecond)
			test.Frame()
		}
		if test.HasText("将重指切换入口") {
			t.Fatal("切换中该行按钮应已变成转圈，不应再触发切换确认框")
		}
	}

	a.st.switchingKind, a.st.switchingVer = "", ""
	test.Frame()
	if test.HasText("切换中…") {
		t.Fatal("切换完成后药丸应消失")
	}
}

// TestConfirmDialogKeys 确认对话框：Enter=确认，Esc=取消。
func TestConfirmDialogKeys(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	ask := func() chan bool {
		got := make(chan bool, 1)
		go func() { got <- a.askConfirm("删除版本", "确定删除 17.0.6 吗？", "删除", true) }()
		if !waitText(t, test, "确定删除 17.0.6 吗？") {
			t.Fatal("确认对话框没有出现")
		}
		return got
	}

	got := ask()
	test.Key(ui.Modifiers(0), ui.KeyEnter)
	test.Frame()
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("Enter 应确认")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Enter 未结束确认请求")
	}
	if test.HasText("确定删除 17.0.6 吗？") {
		t.Fatal("确认后对话框应关闭")
	}

	got = ask()
	test.Key(ui.Modifiers(0), ui.KeyEscape)
	test.Frame()
	select {
	case ok := <-got:
		if ok {
			t.Fatal("Esc 应取消")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Esc 未结束确认请求")
	}
}

// TestEscLayering Esc 分层收起：先关体检弹层 → 下载弹层 → 日志面板。
func TestEscLayering(t *testing.T) {
	a := testApp()
	a.uilog("console.log 路径指向已删除目录", "err", "general")
	a.st.logOpen = true
	a.st.dlOpen = true
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if !test.HasText("console.log 路径指向已删除目录") {
		t.Fatal("日志面板应显示日志行")
	}
	test.Key(ui.Modifiers(0), ui.KeyEscape)
	test.Frame()
	if a.st.dlOpen {
		t.Fatal("第一次 Esc 应关掉下载弹层")
	}
	if !a.st.logOpen {
		t.Fatal("第一次 Esc 不应关日志面板")
	}

	a.st.logOpen = true
	a.st.cfOpen = true
	a.st.dlOpen = false
	test.Frame()
	test.Key(ui.Modifiers(0), ui.KeyEscape)
	test.Frame()
	if a.st.cfOpen {
		t.Fatal("体检弹层打开时，Esc 应先关弹层")
	}
	if !a.st.logOpen {
		t.Fatal("同一次 Esc 不应连带关掉日志面板")
	}
}

// TestLogPanelPinnedBottom 日志面板钉底：最新一行始终落在可视区域内。
func TestLogPanelPinnedBottom(t *testing.T) {
	a := testApp()
	for i := 1; i <= 60; i++ {
		a.uilog(fmt.Sprintf("第 %d 条日志", i), "info", "general")
	}
	a.st.logOpen = true
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	r, ok := test.Find("第 60 条日志")
	if !ok {
		t.Fatal("找不到最新一条日志")
	}
	if r.Y < 0 || r.Y+r.H > 680 {
		t.Fatalf("最新日志不在可视区域内（y=%.1f h=%.1f），说明面板没有钉底", r.Y, r.H)
	}
}

// TestDownloadCenterPopover 状态栏「下载」弹层：显示进度行，可收起。
func TestDownloadCenterPopover(t *testing.T) {
	a := testApp()
	a.st.install["java"] = &ProgressEvent{Kind: "java", Version: "21", Phase: "download", Percent: 40}
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if test.HasText("正在下载（1）") {
		t.Fatal("初始不应展开下载中心")
	}
	mustClick(t, test, "下载中心")
	if !test.HasText("正在下载（1）") {
		t.Fatal("点击「下载」后应展开下载中心")
	}
	if !test.HasText("JDK 21") {
		t.Fatal("下载中心应列出正在下载的版本")
	}
	if !test.HasText("下载中") || !test.HasText("40%") {
		t.Fatal("下载中心应显示阶段与进度")
	}
	mustClick(t, test, "收起")
	if test.HasText("正在下载（1）") {
		t.Fatal("点「收起」后下载中心应关闭")
	}
}

// TestRemoteRowInlineProgress 下载中的行：按钮就地显示百分比；悬停变「取消」，点击发出取消请求。
func TestRemoteRowInlineProgress(t *testing.T) {
	a := testApp()
	a.st.install["java"] = &ProgressEvent{Kind: "java", Version: "21", Phase: "download", Percent: 40}
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	if !test.HasText("40%") {
		t.Fatal("下载中的行应就地显示百分比")
	}
	r, ok := test.Find("40%")
	if !ok {
		t.Fatal("找不到行内进度胶囊")
	}
	test.Move(r.X+r.W/2, r.Y+r.H/2)
	test.Frame()
	if !test.HasText("取消") {
		t.Fatal("悬停进度胶囊应变成可取消")
	}
	test.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	test.Frame()
	mustClick(t, test, "日志面板")
	// 离屏环境没有真实下载任务，CancelInstall 会明确拒绝并写日志：说明取消入口已接通
	if !waitText(t, test, "当前没有进行中的下载任务") {
		t.Fatal("点击行内取消应发出取消请求")
	}
}

// TestRemoteRowDlFail 下载失败呈现：非取消失败在远程行驻留红底胶囊（Java 大版本
// 行要能匹配完整版本），取消不记录，失败记录清除后胶囊消失。
func TestRemoteRowDlFail(t *testing.T) {
	a := testApp()
	// 失败事件带完整版本 21.0.6，列表行是大版本 21 → 应匹配上
	a.onUIInstallDone("java", "21.0.6", false, "下载失败（所有源均已尝试）: dial tcp: 超时")
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()
	if !test.HasText("下载失败") {
		t.Fatal("失败版本所在行应就地显示红底失败胶囊")
	}
	// 清除记录（模拟点击重试）后胶囊消失
	a.uiSet(func() { delete(a.st.dlFail, "java") })
	test.Frame()
	if test.HasText("下载失败") {
		t.Fatal("清除失败记录后不应再显示失败胶囊")
	}
	// 取消不算失败，不驻留胶囊
	b := testApp()
	b.onUIInstallDone("java", "21.0.6", false, "已取消下载，临时文件已清理")
	if _, ok := b.st.dlFail["java"]; ok {
		t.Fatal("取消不应记录失败胶囊")
	}
}

// TestStatusBarDlFailChip 下载失败状态栏芯片：有失败分区时红芯片常驻，
// 点击跳到失败分区（当前已在该分区则无操作）；无失败时芯片不出现。
func TestStatusBarDlFailChip(t *testing.T) {
	a := testApp()
	// 预置 node 远程列表，避免切页签触发真实网络拉取
	a.st.remote["node"] = &RemoteList{OK: true, Versions: []RemoteVersion{{Version: "22.0.0", Date: "2026-01-01"}}}
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()
	if err := test.Click("下载失败分区"); err == nil {
		t.Fatal("无失败时不应出现失败芯片")
	}
	a.onUIInstallDone("node", "22.0.0", false, "下载失败: dial tcp: 连接超时")
	test.Frame()
	mustClick(t, test, "下载失败分区")
	if a.st.tab != "node" {
		t.Fatalf("点击失败芯片应跳到失败分区，当前 tab=%s", a.st.tab)
	}
	// 已在失败分区再点：无操作
	mustClick(t, test, "下载失败分区")
	if a.st.tab != "node" {
		t.Fatalf("只有一个失败分区时应停留原位，当前 tab=%s", a.st.tab)
	}
	// 清除记录后芯片消失
	a.uiSet(func() { delete(a.st.dlFail, "node") })
	test.Frame()
	if err := test.Click("下载失败分区"); err == nil {
		t.Fatal("清除失败记录后芯片应消失")
	}
}

// TestDlRowMatches 行内进度归属：等值外还要容忍 Java 的大版本行
// （列表行是 21，解析后事件携带 21.0.6），且不能让 21 误配 210.x。
func TestDlRowMatches(t *testing.T) {
	ev := func(v string) *ProgressEvent { return &ProgressEvent{Version: v} }
	cases := []struct {
		p, row string
		want   bool
	}{
		{"21.0.6", "21", true},       // Java：大版本行 ↔ 完整版本事件
		{"22.23.4", "22.23.4", true}, // 其余分区：全等
		{"v1.25.4", "1.25.4", true},  // v 前缀容忍
		{"21.0.6", "210", false},     // 前缀必须跟点号
		{"21.0.6", "22", false},      // 不同大版本
		{"21.0.6", "21.0.7", false},  // 不同小版本
	}
	for _, c := range cases {
		if got := dlRowMatches(ev(c.p), c.row); got != c.want {
			t.Errorf("dlRowMatches(%q, %q) = %v，期望 %v", c.p, c.row, got, c.want)
		}
	}
}

// TestPhaseTip 阶段提示：Python 的解压阶段要说明是静默跑官方安装器，下载阶段带上已下载量。
func TestPhaseTip(t *testing.T) {
	py := phaseTip(&ProgressEvent{Kind: "python", Version: "3.13.1", Phase: "extract", Percent: -1})
	if !strings.Contains(py, "静默运行官方安装器") {
		t.Fatalf("Python 安装阶段提示不明确: %s", py)
	}
	dl := phaseTip(&ProgressEvent{Kind: "node", Version: "26.13.0", Phase: "download",
		Percent: 42, Received: 42 << 20, Total: 100 << 20})
	if !strings.Contains(dl, "42%") || !strings.Contains(dl, "42.0 MB") || !strings.Contains(dl, "100.0 MB") {
		t.Fatalf("下载阶段提示应带百分比与已下载量: %s", dl)
	}
}

// waitUntil 轮询若干帧直到条件成立（后台协程回写状态用）。
func waitUntil(t *testing.T, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

// TestStaleUninstallFeedback 失效卸载项体检：静默轮不弹框，手动轮必须有可见回话，
// 免得「点了没反应」被当成没生效。
func TestStaleUninstallFeedback(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	a.checkStaleUninstallQuiet()
	if !waitUntil(t, func() bool { return a.st.staleChecked }) {
		t.Fatal("启动静默体检应完成")
	}
	if a.st.confirm != nil {
		t.Fatal("静默体检不应弹框打扰")
	}
	if len(a.st.staleUninstalls) > 0 {
		t.Skip("本机确有失效卸载项，跳过「无残留」分支断言")
	}

	a.onCleanStaleUninstall(true)
	if !waitText(t, test, "没有需要清理的残留") {
		t.Fatal("手动扫描无发现时也应弹信息框说明")
	}
	if !test.HasText("知道了") || test.HasText("取消") {
		t.Fatal("信息框应只有「知道了」一个按钮")
	}
	mustClick(t, test, "知道了")
	if a.st.confirm != nil {
		t.Fatal("点「知道了」应关闭信息框")
	}
}

// TestConfigAuditPopover 状态栏「配置体检」弹层：列出问题并可 Esc 收起。
func TestConfigAuditPopover(t *testing.T) {
	a := testApp()
	a.st.scan.ConfigIssues = []ConfigIssue{{
		ID: `C:\x\.npmrc|prefix`, Tool: "npm", File: `C:\x\.npmrc`, Key: "prefix",
		Current: `C:\old`, Expected: `D:\new`, Problem: "mismatch", Fix: "update",
	}}
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	mustClick(t, test, "配置体检")
	if !test.HasText("配置文件问题（1）") {
		t.Fatal("点击「配置体检」后应展开弹层")
	}
	if !test.HasText("prefix") || !test.HasText(`→ D:\new`) {
		t.Fatal("弹层应显示配置键与期望值")
	}
	test.Key(ui.Modifiers(0), ui.KeyEscape)
	test.Frame()
	if a.st.cfOpen {
		t.Fatal("Esc 应关闭配置体检弹层")
	}
}

// TestCloseAsksConfirmation 点右上角关闭：先弹确认框，取消后窗口不关。
func TestCloseAsksConfirmation(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	mustClick(t, test, "关闭窗口")
	if !waitText(t, test, "退出版本切换器") {
		t.Fatal("点关闭应弹出退出确认")
	}
	if test.HasText("下载任务进行中") {
		t.Fatal("没有下载任务时不应提示下载中")
	}
	mustClick(t, test, "取消")
	if test.HasText("退出版本切换器") {
		t.Fatal("取消后确认框应关闭")
	}
	if a.st.quitting {
		t.Fatal("取消后不应退出")
	}
}

// TestCloseWarnsDuringDownload 下载中退出：确认框额外提示会中断任务。
func TestCloseWarnsDuringDownload(t *testing.T) {
	a := testApp()
	a.st.install["java"] = &ProgressEvent{Kind: "java", Version: "21", Phase: "download", Percent: 10}
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	mustClick(t, test, "关闭窗口")
	if !waitText(t, test, "当前有下载任务进行中") {
		t.Fatal("下载中退出应额外提示")
	}
	test.Key(ui.Modifiers(0), ui.KeyEscape)
	test.Frame()
	if a.st.quitting {
		t.Fatal("Esc 取消后不应退出")
	}
}

// TestSwitchAsksConfirmation 点「切换」先弹确认，取消后不执行切换。
func TestSwitchAsksConfirmation(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	mustClick(t, test, "切换")
	if !waitText(t, test, "切换 JDK → 17.0.6") {
		t.Fatal("点「切换」应先弹确认框")
	}
	test.Key(ui.Modifiers(0), ui.KeyEscape)
	test.Frame()
	if a.st.busy {
		t.Fatal("取消后不应进入切换流程")
	}
}

// TestRemoveAsksConfirmation 点「删除」先弹确认：外部登记只解除登记。
func TestRemoveAsksConfirmation(t *testing.T) {
	a := testApp()
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()

	mustClick(t, test, "删除")
	if !waitText(t, test, "移除 JDK 17.0.6") {
		t.Fatal("点「删除」应先弹确认框")
	}
	if !test.HasText("仅解除登记，不会删除原目录。") {
		t.Fatal("外部登记的版本应提示只解除登记")
	}
	mustClick(t, test, "取消")
	if test.HasText("移除 JDK 17.0.6") {
		t.Fatal("取消后确认框应关闭")
	}
}

// TestFilterRemoteVersions 过滤纯函数：空条件原样、子串匹配（忽略大小写）、
// ltsOnly 只留 LTS、关键词与 ltsOnly 叠加（AND）、全不命中返回空。
func TestFilterRemoteVersions(t *testing.T) {
	vers := []RemoteVersion{
		{Version: "21", LTS: true},
		{Version: "20"},
		{Version: "17.0.6"},
		{Version: "8"},
	}
	if got := filterRemoteVersions(vers, "  ", false); len(got) != 4 {
		t.Fatalf("空条件应原样返回，得 %d 条", len(got))
	}
	if got := filterRemoteVersions(vers, "17", false); len(got) != 1 || got[0].Version != "17.0.6" {
		t.Fatalf("子串匹配失败: %+v", got)
	}
	if got := filterRemoteVersions(vers, "0", false); len(got) != 2 { // 20 与 17.0.6
		t.Fatalf("子串 0 应命中 20 与 17.0.6，得 %+v", got)
	}
	if got := filterRemoteVersions(vers, "", true); len(got) != 1 || !got[0].LTS {
		t.Fatalf("ltsOnly 应只命中 LTS 版，得 %+v", got)
	}
	if got := filterRemoteVersions(vers, "2", true); len(got) != 1 || got[0].Version != "21" {
		t.Fatalf("关键词+ltsOnly 应叠加为 AND，得 %+v", got)
	}
	if got := filterRemoteVersions(vers, "20", true); len(got) != 0 {
		t.Fatalf("20 非 LTS 应无命中，得 %+v", got)
	}
	if got := filterRemoteVersions(vers, "99", false); len(got) != 0 {
		t.Fatalf("无命中应返回空，得 %+v", got)
	}
}

// TestRemoteSearchFilterUI 版本较多时卡内出现搜索框；输入过滤词后仅显示
// 命中行；无命中显示空态与清除入口。
func TestRemoteSearchFilterUI(t *testing.T) {
	a := testApp()
	a.st.remote["java"] = &RemoteList{OK: true, Versions: []RemoteVersion{
		{Version: "27", Date: "2026-09-22"},
		{Version: "26", Date: "2026-03-17"},
		{Version: "25", Date: "2025-09-16"},
		{Version: "24", Date: "2025-03-18"},
		{Version: "23", Date: "2024-09-17"},
		{Version: "21", Date: "2026-10-22", LTS: true},
		{Version: "17", Date: "2021-09-14", LTS: true},
	}}
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()
	if _, ok := test.Find("搜索版本"); !ok {
		t.Fatal("版本较多时应显示搜索框")
	}
	// 直接写绑定值模拟输入（Tester 键入需先聚焦输入框，成本高收益低）
	a.uiSet(func() { a.st.remoteQE("java").v = "21" })
	test.Frame()
	if !test.HasText("21") {
		t.Fatal("命中版本应显示")
	}
	if test.HasText("27") {
		t.Fatal("未命中版本不应显示")
	}
	a.uiSet(func() { a.st.remoteQE("java").v = "99" })
	test.Frame()
	if !test.HasText("没有匹配「99」的版本") {
		t.Fatal("无命中应显示空态提示")
	}
	// 版本少时不显示搜索框
	b := testApp()
	tb := ui.NewTester(b.view, 880, 680)
	tb.Frame()
	if _, ok := tb.Find("搜索版本"); ok {
		t.Fatal("版本少时不应显示搜索框")
	}
}

// TestLogFilterAndClear 日志面板级别筛选与清空：只看错误过滤非 err 行、
// 空结果显示专属文案；清空后仅保留一条清除标记。
func TestLogFilterAndClear(t *testing.T) {
	a := testApp()
	a.st.logs = []logRow{
		{t: "12:00:01", msg: "扫描完成", level: "info", kind: "general"},
		{t: "12:00:02", msg: "日志错误行甲", level: "err", kind: "java"},
		{t: "12:00:03", msg: "日志信息行乙", level: "info", kind: "java"},
	}
	a.st.logOpen = true
	test := ui.NewTester(a.view, 880, 680)
	test.Frame()
	mustClick(t, test, "只看错误")
	if !test.HasText("日志错误行甲") {
		t.Fatal("只看错误应保留 err 行")
	}
	if test.HasText("日志信息行乙") {
		t.Fatal("只看错误应过滤 info 行")
	}
	a.uiSet(func() {
		a.st.logs = []logRow{{t: "12:00:01", msg: "扫描完成", level: "info", kind: "general"}}
	})
	test.Frame()
	if !test.HasText("没有错误级别日志") {
		t.Fatal("筛选后无命中应显示专属空态")
	}
	a.uiSet(func() { a.st.logFilter = "all" })
	mustClick(t, test, "清空")
	if len(a.st.logs) != 1 || a.st.logs[0].level != "info" {
		t.Fatalf("清空后应只剩一条清除标记，实际 %+v", a.st.logs)
	}
}
