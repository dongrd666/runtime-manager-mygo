package main

import (
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows/registry"
)

// 设计令牌：与旧版 frontend/src/style.css 的 CSS 变量一一对应，保证 1:1 视觉。
//
// 主题体系：tokens 结构体是「一套配色」的唯一定义处，lightTokens / darkTokens
// 两份取值；下面那批全局变量（colBG / colCard / …）只是「当前生效的一套」，
// 视图代码始终读全局变量，切主题 = applyTokens 改写它们再触发一次整窗重建。
// 新增令牌时必须同时在两份配色里给出，TestTokensDarkComplete 会守住这条约束。

// tokens 一套完整的设计令牌。字段与后面的全局变量一一对应。
type tokens struct {
	// 表面与文字
	bg        ui.Color // --bg 窗口底
	bgTop     ui.Color // 顶部雾白/雾黑渐变起点
	card      ui.Color // --card 内容卡片
	hover     ui.Color // --hover 行悬停
	line      ui.Color // --line 发丝分隔线
	line2     ui.Color // --line-2 控件描边
	line3     ui.Color // 动作按钮悬停描边（比 line-2 更实）
	txt1      ui.Color // --txt-1 正文
	txt2      ui.Color // --txt-2
	txt3      ui.Color // --txt-3
	txtMute2  ui.Color // 「已安装」这类介于 txt2/txt3 之间的说明文字
	panelBG   ui.Color // 状态栏/标题栏渐变尾色
	fieldBG   ui.Color // 日志抽屉、环境变量条这类同层浅底
	softBG    ui.Color // 输入框悬停底
	badgeGray ui.Color // 「已安装」胶囊底

	// 主色与状态色
	accent   ui.Color // --accent 护眼森绿主色
	accHover ui.Color // --accent-hover
	onAccent ui.Color // 主色底上的文字
	onDanger ui.Color // 危险红底上的文字
	green    ui.Color // --green 成功文字
	okSoft   ui.Color // 成功胶囊底（半透明）
	orange   ui.Color // --orange 警示文字
	orangeBg ui.Color
	orangeLn ui.Color
	red      ui.Color
	redHover ui.Color // 危险红悬停/按下
	redBg    ui.Color // 红底警示胶囊（目录缺失/下载失败）
	teal     ui.Color
	tealBg   ui.Color
	amber    ui.Color
	amberBg  ui.Color
	warnSoft ui.Color // 琥珀半透明底（压缩包按钮悬停）
	warnLn   ui.Color // 琥珀描边
	tint     ui.Color // 主色浅底：徽标/选中态
	tint2    ui.Color // 更浅主色底：高亮背景

	// 语义化小块
	pillOK      ui.Color // .pill.ok 底色
	logOk       ui.Color // 日志成功文字
	delRed      ui.Color // 删除/危险文字
	logErrBg    ui.Color // err 行底/徽标底
	dangerSoft  ui.Color // 危险操作浅底（菜单项/按钮悬停）
	dangerHover ui.Color // 危险操作更深浅底（已按下/已选中）
	dangerLn    ui.Color // 危险操作描边
	dangerBadBg ui.Color // 接管失败横幅底
	dangerBadLn ui.Color // 接管失败横幅描边
	ghostBg     ui.Color // ghost 按钮底
	ghostBgH    ui.Color
	gearHover   ui.Color // 标题栏图标按钮悬停底
	segOn       ui.Color // 分段控件选中底（浅色白卡 / 深色灰阶；轨道直接用 bg）
	trackFill   ui.Color // 无百分比进度条的往复填充
	chipSoft    ui.Color // 键名/「手动」这类浅胶囊底（半透明）
	soft7       ui.Color // 计数徽标底、图标钮悬停底（半透明，比 chipSoft 重一档）
	hoverStrong ui.Color // 可按下小控件的强悬停底（半透明）

	// 语言品牌色（.lang.* / 页签 / 状态栏圆点）
	langJava   ui.Color
	langNode   ui.Color
	langGo     ui.Color
	langPython ui.Color
	langRust   ui.Color

	// 面板内在用行竖条的语言色（--lang，与页签略有差异：java 用橙）
	langBarJava   ui.Color
	langBarNode   ui.Color
	langBarGo     ui.Color
	langBarPython ui.Color
	langBarRust   ui.Color

	// 页签选中/计数徽标底色
	tabOnJava     ui.Color
	tabOnNode     ui.Color
	tabOnGo       ui.Color
	tabOnPython   ui.Color
	cntJava       ui.Color
	cntNode       ui.Color
	cntGo         ui.Color
	cntPython     ui.Color
	cntTextJava   ui.Color
	cntTextNode   ui.Color
	cntTextGo     ui.Color
	cntTextPython ui.Color

	// 半透明叠加与阴影（统一用 ui.RGBA，alpha 为不透明度）
	shadowBrand ui.Color // --glow-brand
	shadowHover ui.Color // --glow-hover
	logoShadow  ui.Color // 标题栏 logo 投影
	popShadow   ui.Color // 弹层阴影
	dlgTop      ui.Color // 对话框渐变起点
	dlgBot      ui.Color // 对话框渐变终点
	dlgLn       ui.Color // 对话框描边
	dlgShadow   ui.Color // 对话框阴影
	overlay     ui.Color // 对话框遮罩
	btnGhostDis ui.Color // 禁用按钮文字
	tbHover     ui.Color // 标题栏按钮悬停
	closeHover  ui.Color // 关闭钮悬停
	hoverSoft   ui.Color // 行悬停（日志/dl 行）
	badgeSoft   ui.Color // 计数徽标底
	track       ui.Color // 下载进度槽
	inputFocus  ui.Color // 输入聚焦光圈
	sel         ui.Color // ::selection
	scrollbar   ui.Color // ::-webkit-scrollbar-thumb

	// 窗口背景的氛围层（paintWindowBG）
	hazeTop   ui.Color // 顶部白雾/雾黑
	hazeRight ui.Color // 顶部右侧冷白
	glowLeft  ui.Color // 左下主色光斑
	glowRight ui.Color // 右下青绿光斑

	// 语言主题渐变（页签指示条/下载按钮/进度条填充）
	gradJava   [2]ui.Color
	gradNode   [2]ui.Color
	gradGo     [2]ui.Color
	gradPython [2]ui.Color
	gradRust   [2]ui.Color
	gradBrand  [2]ui.Color

	// 在用行悬停的横向渐变（旧版 .row.cur:hover 的三段主色淡出）
	curRow [3]ui.Color
}

// lightTokens 浅色配色：与旧版 style.css 的 CSS 变量逐一对齐。
var lightTokens = tokens{
	bg:        ui.Hex("#f5f5f7"),
	bgTop:     ui.Hex("#fafbfb"),
	card:      ui.Hex("#ffffff"),
	hover:     ui.Hex("#f5f5f7"),
	line:      ui.Hex("#e8e8ed"),
	line2:     ui.Hex("#d2d2d7"),
	line3:     ui.Hex("#bdbdc2"),
	txt1:      ui.Hex("#1d1d1f"),
	txt2:      ui.Hex("#6e6e73"),
	txt3:      ui.Hex("#86868b"),
	txtMute2:  ui.Hex("#636368"),
	panelBG:   ui.Hex("#f7f7f9"),
	fieldBG:   ui.Hex("#fbfbfd"),
	softBG:    ui.Hex("#f6f6f8"),
	badgeGray: ui.Hex("#e6e6ea"),

	accent:   ui.Hex("#1f9d55"),
	accHover: ui.Hex("#22ad5f"),
	onAccent: ui.Hex("#ffffff"),
	onDanger: ui.Hex("#ffffff"),
	green:    ui.Hex("#248a3d"),
	okSoft:   ui.RGBA(36, 138, 61, 0.10),
	orange:   ui.Hex("#9a5b00"),
	orangeBg: ui.Hex("#fff6e6"),
	orangeLn: ui.Hex("#f2dfbd"),
	red:      ui.Hex("#d70015"),
	redHover: ui.Hex("#e3162b"),
	redBg:    ui.Hex("#fdecec"),
	teal:     ui.Hex("#0d8577"),
	tealBg:   ui.Hex("#ddf1ee"),
	amber:    ui.Hex("#b45309"),
	amberBg:  ui.Hex("#fbf0dd"),
	warnSoft: ui.RGBA(213, 160, 33, 0.10),
	warnLn:   ui.Hex("#ebd9a8"),
	tint:     ui.Hex("#e3f2e9"),
	tint2:    ui.Hex("#eef7f1"),

	pillOK:      ui.Hex("#e4f2e7"),
	logOk:       ui.Hex("#1a7f37"),
	delRed:      ui.Hex("#c2453a"),
	logErrBg:    ui.Hex("#ffecec"),
	dangerSoft:  ui.Hex("#fff5f5"),
	dangerHover: ui.Hex("#fbdfdf"),
	dangerLn:    ui.Hex("#e6b3ae"),
	dangerBadBg: ui.Hex("#fdf0f0"),
	dangerBadLn: ui.Hex("#f3d2d2"),
	ghostBg:     ui.Hex("#ebebee"),
	ghostBgH:    ui.Hex("#e2e2e6"),
	gearHover:   ui.Hex("#ececee"),
	segOn:       ui.Hex("#ffffff"),
	trackFill:   ui.Hex("#8fd6ae"),
	chipSoft:    ui.RGBA(0, 0, 0, 0.05),
	soft7:       ui.RGBA(0, 0, 0, 0.07),
	hoverStrong: ui.RGBA(0, 0, 0, 0.11),

	langJava:   ui.Hex("#f59e0b"),
	langNode:   ui.Hex("#42b883"),
	langGo:     ui.Hex("#14a08f"),
	langPython: ui.Hex("#d5a021"),
	langRust:   ui.Hex("#ce422b"),

	langBarJava:   ui.Hex("#e76f00"),
	langBarNode:   ui.Hex("#42b883"),
	langBarGo:     ui.Hex("#14a08f"),
	langBarPython: ui.Hex("#d5a021"),
	langBarRust:   ui.Hex("#ce422b"),

	tabOnJava:     ui.Hex("#fdf1dc"),
	tabOnNode:     ui.Hex("#e2f5ec"),
	tabOnGo:       ui.Hex("#e0f4f1"),
	tabOnPython:   ui.Hex("#faf1da"),
	cntJava:       ui.Hex("#fdeed8"),
	cntNode:       ui.Hex("#e3f6ee"),
	cntGo:         ui.Hex("#e1f4f1"),
	cntPython:     ui.Hex("#faf0d9"),
	cntTextJava:   ui.Hex("#b45309"),
	cntTextNode:   ui.Hex("#1d7a55"),
	cntTextGo:     ui.Hex("#0b6f63"),
	cntTextPython: ui.Hex("#946e12"),

	shadowBrand: ui.RGBA(31, 157, 85, 0.30),
	shadowHover: ui.RGBA(31, 157, 85, 0.38),
	logoShadow:  ui.RGBA(23, 138, 74, 0.40),
	popShadow:   ui.RGBA(0, 0, 0, 0.16),
	dlgTop:      ui.Hex("#ffffff"),
	dlgBot:      ui.Hex("#fbfdfb"),
	dlgLn:       ui.RGBA(31, 157, 85, 0.16),
	dlgShadow:   ui.RGBA(10, 30, 18, 0.26),
	overlay:     ui.RGBA(16, 34, 24, 0.30),
	btnGhostDis: ui.Hex("#b3b3b8"),
	tbHover:     ui.RGBA(0, 0, 0, 0.07),
	closeHover:  ui.Hex("#c42b1c"),
	hoverSoft:   ui.RGBA(0, 0, 0, 0.045),
	badgeSoft:   ui.RGBA(0, 0, 0, 0.06),
	track:       ui.RGBA(31, 157, 85, 0.15),
	inputFocus:  ui.RGBA(31, 157, 85, 0.15),
	sel:         ui.RGBA(31, 157, 85, 0.22),
	scrollbar:   ui.RGBA(31, 107, 70, 0.22),

	hazeTop:   ui.RGBA(255, 255, 255, 0.75),
	hazeRight: ui.RGBA(238, 243, 240, 0.55),
	glowLeft:  ui.RGBA(31, 157, 85, 0.07),
	glowRight: ui.RGBA(13, 133, 119, 0.06),

	gradJava:   [2]ui.Color{ui.Hex("#fbbf24"), ui.Hex("#f97316")},
	gradNode:   [2]ui.Color{ui.Hex("#42b883"), ui.Hex("#0ea371")},
	gradGo:     [2]ui.Color{ui.Hex("#3ecfba"), ui.Hex("#0d8577")},
	gradPython: [2]ui.Color{ui.Hex("#e8c14b"), ui.Hex("#a97b12")},
	gradRust:   [2]ui.Color{ui.Hex("#e0603f"), ui.Hex("#a73320")},
	gradBrand:  [2]ui.Color{ui.Hex("#4cc38a"), ui.Hex("#178a4a")},

	curRow: [3]ui.Color{ui.Hex("#ddefe4"), ui.Hex("#e9f5ee"), ui.Hex("#fbfefc")},
}

// darkTokens 深色配色：中性阶走 Windows/Apple 深色灰阶，森绿主色与语言品牌色
// 整体提亮一档保住对比度；浅色里靠「深色文字 + 浅色底」表达语义的地方，
// 深色一律换成「提亮文字 + 同色低亮度底」，半透明叠加层从黑基换成白基。
var darkTokens = tokens{
	bg:        ui.Hex("#1c1c1e"),
	bgTop:     ui.Hex("#232325"),
	card:      ui.Hex("#2c2c2e"),
	hover:     ui.Hex("#3a3a3c"),
	line:      ui.Hex("#38383a"),
	line2:     ui.Hex("#48484a"),
	line3:     ui.Hex("#5f5f63"),
	txt1:      ui.Hex("#f2f2f5"),
	txt2:      ui.Hex("#a7a7ac"),
	txt3:      ui.Hex("#8e8e93"),
	txtMute2:  ui.Hex("#98989d"),
	panelBG:   ui.Hex("#232325"),
	fieldBG:   ui.Hex("#232325"),
	softBG:    ui.Hex("#343436"),
	badgeGray: ui.Hex("#3a3a3c"),

	accent:   ui.Hex("#30d158"),
	accHover: ui.Hex("#4ade80"),
	onAccent: ui.Hex("#05271a"),
	onDanger: ui.Hex("#ffffff"),
	green:    ui.Hex("#5ad489"),
	okSoft:   ui.RGBA(48, 209, 88, 0.16),
	orange:   ui.Hex("#f0a35f"),
	orangeBg: ui.Hex("#3a2c17"),
	orangeLn: ui.Hex("#5a4526"),
	red:      ui.Hex("#ff5f57"),
	redHover: ui.Hex("#ff7a72"),
	redBg:    ui.Hex("#3d2426"),
	teal:     ui.Hex("#40c8b4"),
	tealBg:   ui.Hex("#123531"),
	amber:    ui.Hex("#f5b544"),
	amberBg:  ui.Hex("#3a2d14"),
	warnSoft: ui.RGBA(245, 181, 68, 0.16),
	warnLn:   ui.Hex("#6a5326"),
	tint:     ui.Hex("#173a24"),
	tint2:    ui.Hex("#122e1d"),

	pillOK:      ui.Hex("#16321f"),
	logOk:       ui.Hex("#5ad489"),
	delRed:      ui.Hex("#ff6961"),
	logErrBg:    ui.Hex("#352424"),
	dangerSoft:  ui.Hex("#3a2426"),
	dangerHover: ui.Hex("#4a2b2d"),
	dangerLn:    ui.Hex("#6e4340"),
	dangerBadBg: ui.Hex("#38262a"),
	dangerBadLn: ui.Hex("#63434a"),
	ghostBg:     ui.Hex("#3a3a3c"),
	ghostBgH:    ui.Hex("#454547"),
	gearHover:   ui.Hex("#3a3a3c"),
	segOn:       ui.Hex("#3a3a3c"),
	trackFill:   ui.Hex("#6ee7a8"),
	chipSoft:    ui.RGBA(255, 255, 255, 0.08),
	soft7:       ui.RGBA(255, 255, 255, 0.11),
	hoverStrong: ui.RGBA(255, 255, 255, 0.16),

	langJava:   ui.Hex("#fbbf24"),
	langNode:   ui.Hex("#56d19c"),
	langGo:     ui.Hex("#2fd0bd"),
	langPython: ui.Hex("#e3b94a"),
	langRust:   ui.Hex("#f2704f"),

	langBarJava:   ui.Hex("#ff9f0a"),
	langBarNode:   ui.Hex("#56d19c"),
	langBarGo:     ui.Hex("#2fd0bd"),
	langBarPython: ui.Hex("#e3b94a"),
	langBarRust:   ui.Hex("#ff6b45"),

	tabOnJava:     ui.Hex("#3a2c10"),
	tabOnNode:     ui.Hex("#123324"),
	tabOnGo:       ui.Hex("#0f2f2c"),
	tabOnPython:   ui.Hex("#33290f"),
	cntJava:       ui.Hex("#4a3712"),
	cntNode:       ui.Hex("#14382a"),
	cntGo:         ui.Hex("#103330"),
	cntPython:     ui.Hex("#3d3210"),
	cntTextJava:   ui.Hex("#f0b45f"),
	cntTextNode:   ui.Hex("#6fdcae"),
	cntTextGo:     ui.Hex("#4fd8c6"),
	cntTextPython: ui.Hex("#e0bd5a"),

	shadowBrand: ui.RGBA(48, 209, 88, 0.35),
	shadowHover: ui.RGBA(48, 209, 88, 0.45),
	logoShadow:  ui.RGBA(48, 209, 88, 0.35),
	popShadow:   ui.RGBA(0, 0, 0, 0.55),
	dlgTop:      ui.Hex("#2c2c2e"),
	dlgBot:      ui.Hex("#232325"),
	dlgLn:       ui.RGBA(48, 209, 88, 0.22),
	dlgShadow:   ui.RGBA(0, 0, 0, 0.55),
	overlay:     ui.RGBA(0, 0, 0, 0.55),
	btnGhostDis: ui.Hex("#6e6e73"),
	tbHover:     ui.RGBA(255, 255, 255, 0.08),
	closeHover:  ui.Hex("#c42b1c"),
	hoverSoft:   ui.RGBA(255, 255, 255, 0.06),
	badgeSoft:   ui.RGBA(255, 255, 255, 0.10),
	track:       ui.RGBA(48, 209, 88, 0.18),
	inputFocus:  ui.RGBA(48, 209, 88, 0.25),
	sel:         ui.RGBA(48, 209, 88, 0.30),
	scrollbar:   ui.RGBA(255, 255, 255, 0.28),

	hazeTop:   ui.RGBA(255, 255, 255, 0.05),
	hazeRight: ui.RGBA(120, 132, 126, 0.14),
	glowLeft:  ui.RGBA(48, 209, 88, 0.10),
	glowRight: ui.RGBA(64, 200, 180, 0.09),

	gradJava:   [2]ui.Color{ui.Hex("#fcd34d"), ui.Hex("#fb923c")},
	gradNode:   [2]ui.Color{ui.Hex("#56d19c"), ui.Hex("#10b981")},
	gradGo:     [2]ui.Color{ui.Hex("#5eead4"), ui.Hex("#14a08f")},
	gradPython: [2]ui.Color{ui.Hex("#f0cd6a"), ui.Hex("#b8891a")},
	gradRust:   [2]ui.Color{ui.Hex("#f97c56"), ui.Hex("#c2410c")},
	gradBrand:  [2]ui.Color{ui.Hex("#5fe0a0"), ui.Hex("#22a558")},

	curRow: [3]ui.Color{ui.Hex("#1a3a26"), ui.Hex("#1e3128"), ui.Hex("#2c2c2e")},
}

// 当前生效的令牌写入全局变量：视图代码只认这些变量，切主题不影响任何调用点。
var (
	colBG        = lightTokens.bg // --bg 窗口底
	colBGTop     = lightTokens.bgTop
	colCard      = lightTokens.card  // --card 内容卡片
	colHover     = lightTokens.hover // --hover 行悬停
	colLine      = lightTokens.line  // --line 发丝分隔线
	colLine2     = lightTokens.line2 // --line-2 控件描边
	colLine3     = lightTokens.line3
	colTxt1      = lightTokens.txt1 // --txt-1 正文
	colTxt2      = lightTokens.txt2
	colTxt3      = lightTokens.txt3
	colTxtMute2  = lightTokens.txtMute2
	colPanelBG   = lightTokens.panelBG   // 状态栏/标题栏渐变尾色
	colFieldBG   = lightTokens.fieldBG   // 日志抽屉、环境变量条这类同层浅底
	colSoftBG    = lightTokens.softBG    // 输入框悬停底
	colBadgeGray = lightTokens.badgeGray // 「已安装」胶囊底
	colAccent    = lightTokens.accent    // --accent 护眼森绿主色
	colAccHover  = lightTokens.accHover  // --accent-hover
	colOnAccent  = lightTokens.onAccent
	colOnDanger  = lightTokens.onDanger
	colGreen     = lightTokens.green // --green 成功文字
	colOkSoft    = lightTokens.okSoft
	colOrange    = lightTokens.orange // --orange 警示文字
	colOrangeBg  = lightTokens.orangeBg
	colOrangeLn  = lightTokens.orangeLn
	colRed       = lightTokens.red
	colRedHover  = lightTokens.redHover
	colRedBg     = lightTokens.redBg // 红底警示胶囊（目录缺失/下载失败）
	colTeal      = lightTokens.teal
	colTealBg    = lightTokens.tealBg
	colAmber     = lightTokens.amber
	colAmberBg   = lightTokens.amberBg
	colWarnSoft  = lightTokens.warnSoft
	colWarnLn    = lightTokens.warnLn
	colTint      = lightTokens.tint  // 主色浅底：徽标/选中态
	colTint2     = lightTokens.tint2 // 更浅主色底：高亮背景

	colPillOK      = lightTokens.pillOK // .pill.ok 底色
	colLogOk       = lightTokens.logOk  // 日志成功文字
	colDelRed      = lightTokens.delRed // 删除/危险文字
	colLogErrBg    = lightTokens.logErrBg
	colDangerSoft  = lightTokens.dangerSoft
	colDangerHover = lightTokens.dangerHover
	colDangerLn    = lightTokens.dangerLn
	colDangerBadBg = lightTokens.dangerBadBg
	colDangerBadLn = lightTokens.dangerBadLn
	colGhostBg     = lightTokens.ghostBg // ghost 按钮底
	colGhostBgH    = lightTokens.ghostBgH
	colGearHover   = lightTokens.gearHover
	colSegOn       = lightTokens.segOn
	colTrackFill   = lightTokens.trackFill
	colChipSoft    = lightTokens.chipSoft
	colSoft7       = lightTokens.soft7
	colHoverStrong = lightTokens.hoverStrong

	// 语言品牌色（.lang.* / 页签 / 状态栏圆点）
	langJava   = lightTokens.langJava
	langNode   = lightTokens.langNode
	langGo     = lightTokens.langGo
	langPython = lightTokens.langPython
	langRust   = lightTokens.langRust

	// 面板内在用行竖条的语言色（--lang，与页签略有差异：java 用橙）
	langBarJava   = lightTokens.langBarJava
	langBarNode   = lightTokens.langBarNode
	langBarGo     = lightTokens.langBarGo
	langBarPython = lightTokens.langBarPython
	langBarRust   = lightTokens.langBarRust

	// 页签选中/计数徽标底色
	tabOnJava     = lightTokens.tabOnJava
	tabOnNode     = lightTokens.tabOnNode
	tabOnGo       = lightTokens.tabOnGo
	tabOnPython   = lightTokens.tabOnPython
	cntJava       = lightTokens.cntJava
	cntNode       = lightTokens.cntNode
	cntGo         = lightTokens.cntGo
	cntPython     = lightTokens.cntPython
	cntTextJava   = lightTokens.cntTextJava
	cntTextNode   = lightTokens.cntTextNode
	cntTextGo     = lightTokens.cntTextGo
	cntTextPython = lightTokens.cntTextPython

	// 半透明色与阴影
	colShadowBrand = lightTokens.shadowBrand // --glow-brand
	colShadowHover = lightTokens.shadowHover // --glow-hover
	colLogoShadow  = lightTokens.logoShadow
	colPopShadow   = lightTokens.popShadow
	colDlgTop      = lightTokens.dlgTop
	colDlgBot      = lightTokens.dlgBot
	colDlgLn       = lightTokens.dlgLn
	colDlgShadow   = lightTokens.dlgShadow
	colOverlay     = lightTokens.overlay // 对话框遮罩
	colBtnGhostDis = lightTokens.btnGhostDis
	colTbHover     = lightTokens.tbHover // 标题栏按钮悬停
	colCloseHover  = lightTokens.closeHover
	colHoverSoft   = lightTokens.hoverSoft // 行悬停（日志/dl 行）
	colBadgeSoft   = lightTokens.badgeSoft
	colTrack       = lightTokens.track // 下载进度槽
	colInputFocus  = lightTokens.inputFocus
	colSel         = lightTokens.sel
	colScrollbar   = lightTokens.scrollbar

	// 窗口背景氛围层（paintWindowBG）
	colHazeTop   = lightTokens.hazeTop
	colHazeRight = lightTokens.hazeRight
	colGlowLeft  = lightTokens.glowLeft
	colGlowRight = lightTokens.glowRight

	// 语言主题渐变（页签指示条/下载按钮/进度条填充）
	gradJava   = lightTokens.gradJava
	gradNode   = lightTokens.gradNode
	gradGo     = lightTokens.gradGo
	gradPython = lightTokens.gradPython
	gradRust   = lightTokens.gradRust
	gradBrand  = lightTokens.gradBrand

	// 在用行悬停的横向渐变
	colCurRow = lightTokens.curRow
)

const (
	fontMono  = "Consolas"
	fontUI    = ""  // 空=沿用 MyGo 默认界面字体（Windows 即 Segoe UI/微软雅黑回退）
	gradAngle = 135 // CSS linear-gradient(135deg, …)
)

// applyTokens 把一套令牌写回全局变量并重建派生表。只在主线程调用
// （视图构建与主题切换都投递到主线程，不存在与工作协程的竞争）。
func applyTokens(t tokens) {
	colBG = t.bg
	colBGTop = t.bgTop
	colCard = t.card
	colHover = t.hover
	colLine = t.line
	colLine2 = t.line2
	colLine3 = t.line3
	colTxt1 = t.txt1
	colTxt2 = t.txt2
	colTxt3 = t.txt3
	colTxtMute2 = t.txtMute2
	colPanelBG = t.panelBG
	colFieldBG = t.fieldBG
	colSoftBG = t.softBG
	colBadgeGray = t.badgeGray
	colAccent = t.accent
	colAccHover = t.accHover
	colOnAccent = t.onAccent
	colOnDanger = t.onDanger
	colGreen = t.green
	colOkSoft = t.okSoft
	colOrange = t.orange
	colOrangeBg = t.orangeBg
	colOrangeLn = t.orangeLn
	colRed = t.red
	colRedHover = t.redHover
	colRedBg = t.redBg
	colTeal = t.teal
	colTealBg = t.tealBg
	colAmber = t.amber
	colAmberBg = t.amberBg
	colWarnSoft = t.warnSoft
	colWarnLn = t.warnLn
	colTint = t.tint
	colTint2 = t.tint2

	colPillOK = t.pillOK
	colLogOk = t.logOk
	colDelRed = t.delRed
	colLogErrBg = t.logErrBg
	colDangerSoft = t.dangerSoft
	colDangerHover = t.dangerHover
	colDangerLn = t.dangerLn
	colDangerBadBg = t.dangerBadBg
	colDangerBadLn = t.dangerBadLn
	colGhostBg = t.ghostBg
	colGhostBgH = t.ghostBgH
	colGearHover = t.gearHover
	colSegOn = t.segOn
	colTrackFill = t.trackFill
	colChipSoft = t.chipSoft
	colSoft7 = t.soft7
	colHoverStrong = t.hoverStrong

	langJava = t.langJava
	langNode = t.langNode
	langGo = t.langGo
	langPython = t.langPython
	langRust = t.langRust

	langBarJava = t.langBarJava
	langBarNode = t.langBarNode
	langBarGo = t.langBarGo
	langBarPython = t.langBarPython
	langBarRust = t.langBarRust

	tabOnJava = t.tabOnJava
	tabOnNode = t.tabOnNode
	tabOnGo = t.tabOnGo
	tabOnPython = t.tabOnPython
	cntJava = t.cntJava
	cntNode = t.cntNode
	cntGo = t.cntGo
	cntPython = t.cntPython
	cntTextJava = t.cntTextJava
	cntTextNode = t.cntTextNode
	cntTextGo = t.cntTextGo
	cntTextPython = t.cntTextPython

	colShadowBrand = t.shadowBrand
	colShadowHover = t.shadowHover
	colLogoShadow = t.logoShadow
	colPopShadow = t.popShadow
	colDlgTop = t.dlgTop
	colDlgBot = t.dlgBot
	colDlgLn = t.dlgLn
	colDlgShadow = t.dlgShadow
	colOverlay = t.overlay
	colBtnGhostDis = t.btnGhostDis
	colTbHover = t.tbHover
	colCloseHover = t.closeHover
	colHoverSoft = t.hoverSoft
	colBadgeSoft = t.badgeSoft
	colTrack = t.track
	colInputFocus = t.inputFocus
	colSel = t.sel
	colScrollbar = t.scrollbar

	colHazeTop = t.hazeTop
	colHazeRight = t.hazeRight
	colGlowLeft = t.glowLeft
	colGlowRight = t.glowRight

	gradJava = t.gradJava
	gradNode = t.gradNode
	gradGo = t.gradGo
	gradPython = t.gradPython
	gradRust = t.gradRust
	gradBrand = t.gradBrand

	colCurRow = t.curRow

	kindMetas = buildKindMetas()
}

// kindMeta 各语言分区的展示元数据（页签、状态栏、面板标题、镜像源）。
type kindMeta struct {
	label        string // 页签/日志短名：JDK/Node/Go/Python
	title        string // 面板标题：Node.js 等
	dot          ui.Color
	bar          ui.Color // 在用行竖条语言色
	grad         [2]ui.Color
	onBg         ui.Color // 页签选中底
	cntBg        ui.Color // 计数徽标底
	cntText      ui.Color
	mirror       string   // 版本仓库·镜像目录页外链
	official     string   // 版本仓库·官方页外链
	mirrorHost   string   // 镜像下载 host（测速缓存键，标记当前优先源用）
	officialHost string   // 官方下载 host（同上）
	dirsOnly     []string // 目录配置卡片组前缀过滤（nil=不显示该卡片）
}

// buildKindMetas 按当前生效令牌重建分区元数据：切主题后页签圆点、
// 竖条、选中底、计数徽标才会跟着换色。
func buildKindMetas() map[string]kindMeta {
	return map[string]kindMeta{
		"java": {label: "JDK", title: "JDK", dot: langJava, bar: langBarJava, grad: gradJava, onBg: tabOnJava, cntBg: cntJava, cntText: cntTextJava,
			// 下载资产实际在 GitHub 各 temurinXX-binaries 仓库（gh-proxy 代理加速），
			// 镜像落点用 org 的 binaries 仓库检索页；官方落点用 Temurin 发布浏览页
			mirror: "https://github.com/orgs/adoptium/repositories?q=temurin+binaries", official: "https://adoptium.net/temurin/releases/",
			mirrorHost: "https://gh-proxy.com", officialHost: "https://github.com"},
		"node": {label: "Node", title: "Node.js", dot: langNode, bar: langBarNode, grad: gradNode, onBg: tabOnNode, cntBg: cntNode, cntText: cntTextNode,
			mirror: "https://npmmirror.com/mirrors/node/", official: "https://nodejs.org/dist/",
			mirrorHost: "https://registry.npmmirror.com", officialHost: "https://nodejs.org", dirsOnly: []string{"npm", "pnpm", "yarn"}},
		"go": {label: "Go", title: "Go", dot: langGo, bar: langBarGo, grad: gradGo, onBg: tabOnGo, cntBg: cntGo, cntText: cntTextGo,
			mirror: "https://golang.google.cn/dl/", official: "https://go.dev/dl/",
			mirrorHost: "https://golang.google.cn", officialHost: "https://dl.google.com", dirsOnly: []string{"go"}},
		"python": {label: "Python", title: "Python", dot: langPython, bar: langBarPython, grad: gradPython, onBg: tabOnPython, cntBg: cntPython, cntText: cntTextPython,
			mirror: "https://registry.npmmirror.com/-/binary/python/", official: "https://www.python.org/downloads/windows/",
			mirrorHost: "https://registry.npmmirror.com", officialHost: "https://www.python.org", dirsOnly: []string{"pip", "uv"}},
	}
}

// kindMetas 分区清单与展示名。Rust 已移交 rustup 管理：UI 不露出
// （与旧版一致：后端能力保留，恢复只需把 rust 加回 kinds 与页签渲染）。
var kindMetas = buildKindMetas()

// uiKinds 页签顺序（与旧版 KINDS 常量一致；后端 kinds 另含 rust，仅 UI 隐藏）。
var uiKinds = []string{"java", "node", "go", "python"}

// paintWindowBG 绘制旧版 body 的多层背景：顶部雾面 + 320px 内过渡到窗口底色，
// 再叠两团极淡的主色氛围光斑（旧版 body::before/::after，这里取静态近似）。
// MyGo 的径向渐变是正圆，旧版是椭圆，半径取两者的折中值，肉眼几乎无差。
// 各层的雾白/光斑强度都是令牌，深色下换成极淡的白雾与更亮的主色光斑。
func paintWindowBG(p *ui.Painter, r ui.Rect) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	// 底色：linear-gradient(180deg, bgTop 0%, bg 320px)
	end := float32(320) / r.H
	if end > 1 {
		end = 1
	}
	p.FillGradient(r, ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: colBGTop, At: 0},
		{Color: colBG, At: end},
	}}, 0)
	// 顶部白雾：radial-gradient(920px 300px at 15% -80px, hazeTop, transparent 70%)
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 0.15, Y: -80 / r.H},
		Radius: 460,
		Stops: []ui.GradientStop{
			{Color: colHazeTop, At: 0},
			{Color: ui.RGBA(255, 255, 255, 0), At: 0.70},
		},
	}, 0)
	// 顶部右侧冷白：at 88% -100px
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 0.88, Y: -100 / r.H},
		Radius: 520,
		Stops: []ui.GradientStop{
			{Color: colHazeRight, At: 0},
			{Color: ui.RGBA(255, 255, 255, 0), At: 0.70},
		},
	}, 0)
	// 左下主色光斑：560×420 at left -150px / top 26%
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 130 / r.W, Y: 0.26 + 210/r.H},
		Radius: 280,
		Stops: []ui.GradientStop{
			{Color: colGlowLeft, At: 0},
			{Color: ui.RGBA(31, 157, 85, 0), At: 1},
		},
	}, 0)
	// 右下青绿光斑：640×480 at right -170px / bottom -90px
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 1 - 150/r.W, Y: 1 - 150/r.H},
		Radius: 320,
		Stops: []ui.GradientStop{
			{Color: colGlowRight, At: 0},
			{Color: ui.RGBA(13, 133, 119, 0), At: 1},
		},
	}, 0)
}

// statusKind 从 ScanResult 取某分区状态。
func statusKind(s *ScanResult, kind string) *RuntimeStatus {
	if s == nil {
		return nil
	}
	switch kind {
	case "java":
		return &s.Java
	case "node":
		return &s.Node
	case "go":
		return &s.Go
	case "python":
		return &s.Python
	case "rust":
		return &s.Rust
	}
	return nil
}

// ---- 主题切换状态机（设置持久化 / 跟随系统 / 整窗换肤）----

// 主题设置值：与 settings.json 的 theme 字段、mygo.ThemeSource 取值一致。
const (
	themeSystem = "system" // 跟随系统（无存档时的默认）
	themeLight  = "light"
	themeDark   = "dark"
)

// themeSetting 当前主题设置值。包级变量：窗口创建前的启动路径就要用它定色。
var themeSetting = themeSystem

// curDark 当前生效外观是否深色（与最近一次 applyTokens 的那套保持一致）。
var curDark bool

// normalizeTheme 归一化任意设置值；空值/未知值回落跟随系统。
func normalizeTheme(v string) string {
	switch v {
	case themeLight, themeDark:
		return v
	}
	return themeSystem
}

// tokensForDark 深色标志选令牌套。
func tokensForDark(dark bool) tokens {
	if dark {
		return darkTokens
	}
	return lightTokens
}

// systemPrefersDark 直读注册表判断 Windows 当前是否深色应用模式。
// 与框架内部读同一键（AppsUseLightTheme）：mygo.Theme.IsDark 在 App.Run 前
// 不可调用，而首帧令牌必须在 Run 之前定下来，否则深色系统上会闪一下白。
func systemPrefersDark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	light, _, err := k.GetIntegerValue("AppsUseLightTheme")
	if err != nil {
		return false
	}
	return light == 0
}

// effectiveDark 按当前设置值解析生效外观：固定档直接定色，跟随系统查系统。
func effectiveDark() bool {
	switch themeSetting {
	case themeLight:
		return false
	case themeDark:
		return true
	}
	return systemPrefersDark()
}

// themeSetSource 指向框架的外观来源 API。单独设变量是为可测：离屏测试没有
// 事件循环，mygo 的 onMain 会投递后死等（真实 main 协程 Run 前调用则同步执行）。
var themeSetSource = func(s mygo.ThemeSource) { mygo.Theme.SetSource(s) }

// initThemeStartup 启动（App.Run 之前）按存档生效主题：定 themeSetting、
// 通知框架外观来源（SetSource 明确支持 Run 前调用，Run 时自动应用）、
// 写好首帧令牌。窗口 BackgroundColor 随后从 windowBGHex 取同色，无闪白。
func initThemeStartup(setting string) {
	themeSetting = normalizeTheme(setting)
	themeSetSource(mygo.ThemeSource(themeSetting))
	curDark = effectiveDark()
	applyTokens(tokensForDark(curDark))
	logf("主题生效: 设置=%s 外观=%s", themeSetting, map[bool]string{true: "深色", false: "浅色"}[curDark])
}

// setTheme 界面切主题（主线程）：更新状态机并写 settings.json 持久化，
// 再按生效外观整窗换肤。Popover 保持打开由调用方的状态字段天然保证。
func (a *App) setTheme(mode string) {
	mode = normalizeTheme(mode)
	if mode == themeSetting {
		return
	}
	themeSetting = mode
	st := LoadSettings()
	if mode == themeSystem {
		mode = "" // 跟随系统是默认值：不落盘，保持文件干净
	}
	st.Theme = mode
	if err := st.Save(); err != nil {
		logf("主题设置写入 settings.json 失败: %v", err)
	}
	themeSetSource(mygo.ThemeSource(themeSetting))
	a.retheme()
}

// retheme 按当前设置重解生效外观；外观没变就原样返回（OnUpdated 在强调色、
// 对比度设置变化时也会触发，必须自己过滤）。变了则换令牌、改窗口底色，
// 并借 uiSet 让 Content 重建一帧——视图每帧都重新读全局令牌，整窗自动换肤。
func (a *App) retheme() {
	dark := effectiveDark()
	if dark == curDark {
		return
	}
	curDark = dark
	applyTokens(tokensForDark(dark))
	if a.win != nil {
		if err := a.win.SetBackgroundColor(windowBGHex()); err != nil {
			logf("更新窗口底色失败: %v", err)
		}
	}
	a.uiSet(func() {})
}

// windowBGHex 窗口底色的十六进制串（WindowOptions.BackgroundColor /
// SetBackgroundColor 接受 CSS 颜色语法）。
func windowBGHex() string {
	return fmt.Sprintf("#%02x%02x%02x", colBG.R, colBG.G, colBG.B)
}
