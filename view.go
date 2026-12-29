package main

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// logoSVG 标题栏 Logo：与旧版 App.vue 内嵌 SVG 完全一致（渐变圆角方块 + 双向换箭头）。
const logoSVG = `<svg width="100" height="100" viewBox="0 0 100 100" xmlns="http://www.w3.org/2000/svg">
  <defs>
    <linearGradient id="logoGrad" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0" stop-color="#34d399"/>
      <stop offset=".45" stop-color="#1f9d55"/>
      <stop offset="1" stop-color="#0d8577"/>
    </linearGradient>
  </defs>
  <rect x="2" y="2" width="96" height="96" rx="23" fill="url(#logoGrad)"/>
  <g fill="#fff">
    <rect x="22" y="29.5" width="38" height="11" rx="5.5"/>
    <path d="M56 23 L56 47 L80 35 Z"/>
    <rect x="40" y="59.5" width="38" height="11" rx="5.5"/>
    <path d="M44 53 L44 77 L20 65 Z"/>
  </g>
</svg>`

var logo = ui.MustParseSVG([]byte(logoSVG))

// openWindow 创建主窗口：无边框 + 自绘标题栏（1:1 复刻旧版 Frameless 外观）。
// TitleBarStyle 隐藏标题栏但保留阴影/圆角/调整边缘，HideWindowButtons 连系统
// 按钮一并隐藏，由界面自己画最小化/最大化/关闭（ui.Element.DragWindow 拖窗）。
func (a *App) openWindow() {
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "版本切换器",
		Width:             880,
		Height:            680,
		MinWidth:          760,
		MinHeight:         560,
		TitleBarStyle:     mygo.TitleBarHidden,
		HideWindowButtons: true,
		BackgroundColor:   windowBGHex(), // 与当前主题令牌同色（深色启动也不闪白）
		StateKey:          "main",
		Content:           ui.View(a.view),
	})
	a.win = win
	// 跟随系统：Windows 切深浅色会广播 ImmersiveColorSet → OnUpdated。
	// 固定档时回调同样会来，retheme 比对生效外观后自动空转。
	mygo.Theme.OnUpdated(func() {
		a.uiSet(func() { a.retheme() })
	})
	win.OnClose(func(e *mygo.CloseEvent) {
		// 关闭必须经过二次确认：先同步拦下本次关闭，确认后才置 quitting 再关。
		// （Prevent 必须在监听器返回前调用，不能投递到后续帧）
		if !a.st.quitting {
			e.PreventDefault()
			a.confirmQuit()
		}
	})
	// 后端事件 → 界面状态回调（可能来自任意工作协程，回调内部自行投递主线程）
	uiInstallProgressFn = a.onUIInstallProgress
	uiInstallDoneFn = a.onUIInstallDone
	uiChangedFn = a.onUIChanged
	uiTakeoverDoneFn = a.onUITakeoverDone

	// 挂载首屏数据（对应旧版 onMounted）：清扫结果与接管结果要主动补拉，
	// 它们产生于界面挂载之前，事件早已错过。
	a.uiSet(func() {
		a.uilog("程序已启动", "info", "")
		if n := a.SweepInfo(); n > 0 {
			a.uilog(fmt.Sprintf("启动清扫：已清理 %d 个历史下载残留", n), "info", "")
		}
		if t := a.LastTakeover(); t.Recorded {
			a.st.takeover = &struct {
				ok     bool
				detail string
			}{t.OK, t.Detail}
		}
	})
	a.refresh(true)
	a.fetchRemote(a.st.tab, false)
	// 静默体检一次失效卸载项：只在真发现残留时才在状态栏出现芯片
	a.checkStaleUninstallQuiet()
}

// view 根视图：标题栏 / 内容壳 / 日志面板 / 状态栏 + 全局弹层。
func (a *App) view(c *ui.Context) {
	s := &a.st
	a.initMotion(c)
	// Esc 分层收起：体检弹层 → 下载弹层 → 日志面板（确认对话框打开时让位给对话框）
	if s.confirm == nil {
		c.OnShortcut(ui.Modifiers(0), ui.KeyEscape, func() {
			switch {
			case s.cfOpen:
				s.cfOpen = false
			case s.dlOpen:
				s.dlOpen = false
			case s.logOpen:
				s.logOpen = false
			}
		})
	} else {
		// 确认对话框：Enter=确认（Esc 由 DialogBase 自身处理=取消）。
		// 对话框出现时会 AutoFocus 到确认按钮，正常路径由按钮上的快捷键负责；
		// 这里兜底焦点还留在主界面（例如键盘操作触发确认）的情况。
		req := s.confirm
		c.OnShortcut(ui.Modifiers(0), ui.KeyEnter, func() { a.answerConfirm(req, true) })
	}

	// 底层铺满窗口背景但不参与模糊：模糊层边缘会渐隐，露出这层同色底图，
	// 避免窗口四周因高斯模糊扩散而出现透明泛白。
	ui.Column(c).Fill().Draw(paintWindowBG).Children(func() {
		body := ui.Column(c).Fill().Children(func() {
			// 旧版窗口入场编排：标题栏 → 页签 → 内容 → 状态栏 错峰浮现
			a.enterAnim(a.titleBar(c), s.enterSeen, "titlebar", 0)
			ui.Column(c).Grow(1).Clip().Children(func() {
				if s.scan == nil {
					ui.Row(c).Grow(1).Center().Children(func() {
						ui.Text(c, "正在扫描…").FontSize(13).TextColor(colTxt3)
					})
				} else {
					ui.Column(c).Grow(1).Clip().Padding(14, 18, 12).Children(func() {
						a.takeoverBanner(c)
						a.enterAnim(a.tabRow(c), s.enterSeen, "tabs", 50*time.Millisecond)
						// 面板（及其内的卡片）整体入场；切页签时重播
						a.enterAnim(a.panelCard(c, s.tab), s.cardSeen, "panel", 100*time.Millisecond)
					})
				}
				a.logPanel(c)
				a.enterAnim(a.statusBar(c), s.enterSeen, "statusbar", 160*time.Millisecond)
			})
		})
		// 对应旧版 .overlay { backdrop-filter: blur(5px) }：确认框打开时模糊背后整层界面
		if s.confirm != nil {
			body.Blur(5)
		}
	})
	a.confirmDialog(c)
}

// initMotion 初始化入场动画记录、按页签重置卡片入场，并把滚动条配色对齐旧版。
// 只在视图构建开始时调用（主线程）。
func (a *App) initMotion(c *ui.Context) {
	s := &a.st
	if s.enterSeen == nil {
		s.enterSeen = map[string]bool{}
	}
	if s.cardSeen == nil || s.cardTab != s.tab {
		s.cardTab, s.cardSeen = s.tab, map[string]bool{}
	}
	// 旧版 ::-webkit-scrollbar-thumb { background: rgba(31,107,70,.22) }
	// 主题可能在首帧之后才就绪，因此按当前值判断，未生效就再设一次。
	scrollbar := colScrollbar
	if cur := c.Theme(); cur != nil && cur.Scrollbar != scrollbar {
		th := *cur
		th.Scrollbar = scrollbar
		c.SetTheme(&th)
	}
}

// enterAnim 应用旧版 riseIn 入场动画（opacity 0→1、下移 10px 归位，380ms）。
// seen 记录哪些元素已经起播：首帧先 Jump 到 0，后续帧才由 AnimateTo 平滑推到 1。
func (a *App) enterAnim(e ui.Element, seen map[string]bool, key string, delay time.Duration) ui.Element {
	if !seen[key] {
		seen[key] = true
		e.Jump(key, 0)
	}
	p := e.AnimateTo(key, 1, ui.Animation{
		Duration: 380 * time.Millisecond,
		Ease:     ui.EaseOut,
		Delay:    delay,
	})
	return e.Translate(0, (1-p)*10).Opacity(p)
}

// ---- 标题栏 ----

func (a *App) titleBar(c *ui.Context) ui.Element {
	s := &a.st
	tb := ui.Row(c).FillWidth().Height(40).Padding(0, 0, 0, 14).
		Gradient(colBGTop, colPanelBG, 180).
		Border(1, colLine).BorderWidth(0, 0, 1, 0).
		AlignItems(ui.Center).DragWindow()
	tb.Children(func() {
		// 左：logo + 标题 + 版本号
		ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Image(c, logo).Size(15, 15).Shrink(0).
				Shadow(0, 1, 5, 0, colLogoShadow)
			ui.Text(c, "版本切换器").FontSize(13).FontWeight(600).TextColor(colTxt1)
			ui.Text(c, "v"+appVersion).FontSize(10).TextColor(colTxt3)
		})
		ui.Spacer(c)
		// 右：扫描时间戳 + 权限 pill + 外观图标 + ⚙ 菜单 + 窗口按钮
		if s.scan != nil {
			meta := "扫描中…"
			if !s.scanning && s.scan.Timestamp != "" {
				meta = "扫描 " + s.scan.Timestamp[11:]
			}
			mc := colTxt3
			if time.Now().Before(s.metaFlashUntil) {
				mc = colAccent // 扫描完成脉冲：时间戳短暂变绿
			}
			ui.Text(c, meta).FontSize(11.5).TextColor(mc)
			pillText, pillFG, pillBG := "普通权限", colOrange, colOrangeBg
			if s.scan.Elevated {
				pillText, pillFG, pillBG = "管理员", colGreen, colPillOK
			}
			ui.Text(c, pillText).FontSize(11).FontWeight(500).TextColor(pillFG).
				Background(pillBG).Radius(10).Padding(2, 9)
		}
		a.appearanceMenu(c)
		if s.scan != nil {
			a.gearMenu(c)
		}
		a.windowButtons(c)
	})
	return tb
}

// ---- 外观主题（标题栏图标 + 三选一分段 Popover）----

// appearanceMenu 标题栏外观图标 + PopoverBase 三选一分段控件。
// 图标随设置值变：浅色=太阳、深色=月亮、跟随系统=显示器；Tooltip 展示生效状态。
func (a *App) appearanceMenu(c *ui.Context) {
	s := &a.st
	btn := ui.Box(c).Size(26, 26).Radius(7).Cursor(ui.CursorPointer).Margin(0, 5, 0, 8).
		Label("外观主题").
		Tooltip(themeTooltip())
	if btn.Hovered() || s.themeOpen {
		btn.Background(colGearHover)
	}
	fg := colTxt2
	if s.themeOpen {
		fg = colAccent
	}
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		switch themeSetting {
		case themeLight:
			drawSunIcon(p, cx, cy, fg)
		case themeDark:
			drawMoonIcon(p, cx, cy, fg)
		default:
			drawMonitorIcon(p, cx, cy, fg)
		}
	})
	btn.OnClick(func() { s.themeOpen = !s.themeOpen })

	if s.themeOpen && !s.themeWas {
		s.themeSeq++
		s.themeJust = true
	}
	s.themeWas = s.themeOpen
	ui.PopoverBase(c, btn, &s.themeOpen, func(panel ui.Element) {
		// 入场：与 ⚙ 菜单 gPop 同款——自上方 4px + 0.96 缩放弹出
		enterFxStart(panel, "enter", &s.themeJust, s.themeSeq)
		if p := enterFx(panel, "enter", s.themeSeq, 180*time.Millisecond); p < 1 {
			panel.Opacity(p).Translate(0, -(1-p)*4).Scale(1-0.04*(1-p), 1-0.04*(1-p))
		}
		panel.Width(250).Background(colCard).Border(1, colLine2).Radius(10).
			Shadow(0, 10, 32, 0, colPopShadow).
			Children(func() {
				ui.Column(c).Padding(10, 12).Gap(0).Children(func() {
					ui.Text(c, "外观主题").FontSize(12.5).FontWeight(600).TextColor(colTxt1)
					ui.Text(c, "浅色 · 深色 · 跟随系统（当前系统为"+
						map[bool]string{true: "深色", false: "浅色"}[systemPrefersDark()]+
						"），点选立即整窗生效，无需重启。").
						FontSize(11.5).LineHeight(1.55).TextColor(colTxt2).Margin(5, 0, 8)
					// 三选一分段控件：轨道是 bg 上的胶囊，选中项 segOn 底 + 主色字
					seg := ui.Row(c).FillWidth().Gap(2).Padding(2).Radius(999).
						Background(colBG).Border(1, colLine2)
					seg.Children(func() {
						a.themeSegItem(c, "浅色", themeLight)
						a.themeSegItem(c, "深色", themeDark)
						a.themeSegItem(c, "跟随系统", themeSystem)
					})
				})
			})
	})
}

// themeSegItem 分段控件里的一项：等宽胶囊；选中 = colSegOn 底 + 主色加粗。
func (a *App) themeSegItem(c *ui.Context, label, mode string) {
	item := ui.Text(c, label).FontSize(11.5).Grow(1).Cursor(ui.CursorPointer).
		TextAlign(ui.Center).Padding(5, 0).Radius(999)
	if themeSetting == mode {
		item.Background(colSegOn).TextColor(colAccent).FontWeight(600)
		if !curDark {
			item.Shadow(0, 1, 3, 0, colBadgeSoft) // 深色下选中项靠底色亮度分层，不打投影
		}
	} else {
		item.TextColor(colTxt2)
		if item.Hovered() {
			item.Background(colHoverSoft)
		}
	}
	item.OnClick(func() { a.setTheme(mode) }) // 点选不关弹层，便于连续对比试切
}

// themeTooltip 外观图标提示文案：设置值 +（跟随系统时）当前生效外观。
func themeTooltip() string {
	switch themeSetting {
	case themeLight:
		return "主题：浅色"
	case themeDark:
		return "主题：深色"
	}
	return "主题：跟随系统（当前" + map[bool]string{true: "深色", false: "浅色"}[systemPrefersDark()] + "）"
}

// drawSunIcon 太阳：中心圆环 + 8 道光芒（线宽与 ⚙ 齿轮一致）。
func drawSunIcon(p *ui.Painter, cx, cy float32, fg ui.Color) {
	p.Stroke(ui.Rect{X: cx - 3.1, Y: cy - 3.1, W: 6.2, H: 6.2}, fg, 3.1, 1.6)
	dirs := [8][2]float32{{1, 0}, {0.707, 0.707}, {0, 1}, {-0.707, 0.707}, {-1, 0}, {-0.707, -0.707}, {0, -1}, {0.707, -0.707}}
	for _, d := range dirs {
		p.Line(cx+4.4*d[0], cy+4.4*d[1], cx+6.5*d[0], cy+6.5*d[1], 1.6, fg)
	}
}

// drawMoonIcon 月牙：等径切割圆解析求交点，外圆大弧 + 内圆短弧围成填充多边形。
// 外弧取 P1→P2 的长路（月牙可见边缘，恒过半圆），内弧取 P2→P1 的短路（缺口）。
func drawMoonIcon(p *ui.Painter, cx, cy float32, fg ui.Color) {
	const (
		rad  = float32(6.4)   // 外圆/切割圆同径
		dist = float32(3.6)   // 切割圆圆心偏移距离
		cutX = float32(0.643) // 偏移方向单位向量（右上，cos/sin 50°）
		cutY = float32(-0.766)
	)
	c2x, c2y := cx+dist*cutX, cy+dist*cutY
	mx, my := (cx+c2x)/2, (cy+c2y)/2
	h := float32(math.Sqrt(float64(rad*rad - dist*dist/4)))
	nx, ny := -cutY, cutX // 垂直于连心线
	p1x, p1y := mx+h*nx, my+h*ny
	p2x, p2y := mx-h*nx, my-h*ny
	a1 := math.Atan2(float64(p1y-cy), float64(p1x-cx))
	a2 := math.Atan2(float64(p2y-cy), float64(p2x-cx))
	sweep := a2 - a1
	for sweep < 0 {
		sweep += 2 * math.Pi
	}
	if sweep < math.Pi { // 逆时针是短路：反向，保证走月牙边缘的长弧
		a1, sweep = a2, 2*math.Pi-sweep
		p1x, p1y, p2x, p2y = p2x, p2y, p1x, p1y
	}
	path := (&ui.Path{}).MoveTo(p1x, p1y)
	for i := 1; i < 24; i++ {
		ang := a1 + sweep*float64(i)/24
		path.LineTo(cx+rad*float32(math.Cos(ang)), cy+rad*float32(math.Sin(ang)))
	}
	path.LineTo(p2x, p2y)
	b1 := math.Atan2(float64(p1y-c2y), float64(p1x-c2x))
	b2 := math.Atan2(float64(p2y-c2y), float64(p2x-c2x))
	bs := b1 - b2
	for bs > math.Pi {
		bs -= 2 * math.Pi
	}
	for bs <= -math.Pi {
		bs += 2 * math.Pi
	}
	for i := 1; i < 16; i++ {
		ang := b2 + bs*float64(i)/16
		path.LineTo(c2x+rad*float32(math.Cos(ang)), c2y+rad*float32(math.Sin(ang)))
	}
	path.Close()
	p.FillPath(path, fg)
}

// drawMonitorIcon 显示器：屏幕框 + 支架（跟随系统档）。
func drawMonitorIcon(p *ui.Painter, cx, cy float32, fg ui.Color) {
	p.Stroke(ui.Rect{X: cx - 5.6, Y: cy - 4.6, W: 11.2, H: 7.6}, fg, 1.6, 1.4)
	p.Line(cx, cy+3.0, cx, cy+5.4, 1.4, fg)
	p.Line(cx-2.6, cy+5.8, cx+2.6, cy+5.8, 1.4, fg)
}

// gearMenu 标题栏 ⚙ 按钮 + PopoverBase 接管菜单（接管逃生门）。
func (a *App) gearMenu(c *ui.Context) {
	s := &a.st
	gear := ui.Box(c).Size(26, 26).Radius(7).Cursor(ui.CursorPointer).
		Label("系统环境变量（自动接管）").
		Tooltip("系统环境变量（自动接管）")
	if gear.Hovered() {
		gear.Background(colGearHover)
	}
	fg := colTxt2
	if s.scan != nil && s.scan.TakeoverOff {
		fg = colAmber
	}
	gear.Draw(func(p *ui.Painter, r ui.Rect) {
		// ⚙ 正统齿轮：8 个梯形齿与齿根连成一条闭合轮廓（齿顶 16°→斜坡 6°→
		// 齿根 16° 循环），描边后接中心圆孔；不再是悬浮短线齿
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		const toothR, rootR = float64(6.3), float64(4.7)
		// 每齿 4 点（45° 一周期）：齿顶 0°/16°、齿根 22°/38°，中间 6° 斜坡
		offs := [4]float64{0, 16, 22, 38}
		var pa ui.Path
		for i := range 8 {
			base := float64(i) * math.Pi / 4
			for j, off := range offs {
				rad := toothR
				if j >= 2 {
					rad = rootR
				}
				a := base + off*math.Pi/180
				x, y := cx+float32(rad*math.Cos(a)), cy+float32(rad*math.Sin(a))
				if i == 0 && j == 0 {
					pa.MoveTo(x, y)
				} else {
					pa.LineTo(x, y)
				}
			}
		}
		pa.Close()
		p.StrokePath(&pa, 1.3, fg)
		var hole ui.Path
		hole.Circle(cx, cy, 1.9)
		p.StrokePath(&hole, 1.3, fg)
	})
	gear.OnClick(func() { s.gearOpen = !s.gearOpen })

	if s.gearOpen && !s.gearWas {
		s.gearSeq++
		s.gearJust = true
	}
	s.gearWas = s.gearOpen
	ui.PopoverBase(c, gear, &s.gearOpen, func(panel ui.Element) {
		// 入场：旧版 gPop .18s——自上方 4px + 0.96 缩放弹出
		enterFxStart(panel, "enter", &s.gearJust, s.gearSeq)
		if p := enterFx(panel, "enter", s.gearSeq, 180*time.Millisecond); p < 1 {
			panel.Opacity(p).Translate(0, -(1-p)*4).Scale(1-0.04*(1-p), 1-0.04*(1-p))
		}
		panel.Width(250).Background(colCard).Border(1, colLine2).Radius(10).
			Shadow(0, 10, 32, 0, colPopShadow).
			Children(func() {
				ui.Column(c).Padding(10, 12).Gap(0).Children(func() {
					ui.Text(c, "系统环境自动接管").FontSize(12.5).FontWeight(600).TextColor(colTxt1)
					tip := "自动维护 PATH / JAVA_HOME / GOROOT 指向本程序入口，无需手动操作。"
					if s.scan != nil && s.scan.TakeoverOff {
						tip = "自动接管已停用，终端环境由其他工具管理。"
					}
					ui.Text(c, tip).FontSize(11.5).LineHeight(1.55).TextColor(colTxt2).
						Margin(5, 0, 8)
					off := s.scan != nil && s.scan.TakeoverOff
					if !off && s.scan != nil && s.scan.NeedsTakeover {
						a.gearItem(c, "立即接管", colTeal, colTealBg, ui.Color{}, func() {
							s.gearOpen = false
							a.onTakeover()
						})
					}
					if !off {
						a.gearItem(c, "恢复原环境", colDelRed, colDangerSoft, colDangerLn, func() {
							s.gearOpen = false
							a.onRestoreEnv()
						})
					} else {
						a.gearItem(c, "恢复自动接管", colTeal, colTealBg, ui.Color{}, func() {
							s.gearOpen = false
							a.onTakeover()
						})
					}
					// 残留清理：官方安装器被强杀后可能留下失效卸载项
					ui.Box(c).FillWidth().Height(1).Background(colLine2).Margin(9, 0, 9)
					ui.Text(c, "失效卸载项清理").FontSize(12.5).FontWeight(600).TextColor(colTxt1)
					ui.Text(c, "取消安装时官方安装器会被静默终止，可能留下指向已删除目录的卸载项与解释器注册键。").
						FontSize(11.5).LineHeight(1.55).TextColor(colTxt2).Margin(5, 0, 8)
					// 内联状态：扫描中 / 发现 N 条 / 已检查无残留，点了必须有回话
					itemLabel, itemFG, itemBG := "扫描并清理", colTxt2, colBG
					switch {
					case s.staleScanning:
						itemLabel, itemFG, itemBG = "扫描中…", colTxt3, ui.Color{}
					case len(s.staleUninstalls) > 0:
						itemLabel, itemFG, itemBG = fmt.Sprintf("发现 %d 条，立即清理", len(s.staleUninstalls)), colDelRed, colDangerSoft
					case s.staleChecked:
						itemLabel, itemFG, itemBG = "✓ 已检查，无残留", colGreen, colTealBg
					}
					a.gearItem(c, itemLabel, itemFG, itemBG, ui.Color{}, func() {
						if s.staleScanning {
							return
						}
						s.gearOpen = false
						a.onCleanStaleUninstall(true)
					})
					if s.staleChecked && !s.staleScanning {
						ui.Text(c, fmt.Sprintf("上次检查 %s，共扫描 %d 条注册项",
							s.staleCheckedAt.Format("15:04:05"), s.staleScanned)).
							FontSize(10.5).TextColor(colTxt3).Margin(6, 0, 0)
					}
				})
			})
	})
}

// gearItem 菜单里的一枚通栏胶囊按钮（对应旧版 .gitem）。
func (a *App) gearItem(c *ui.Context, label string, fg, hoverBG, hoverBorder ui.Color, onClick func()) {
	btn := ui.Row(c).FillWidth().Height(28).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
		Border(1, colLine2).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(hoverBG)
		if hoverBorder != (ui.Color{}) {
			btn.BorderColor(hoverBorder)
		}
	}
	btn.Children(func() { ui.Text(c, label).FontSize(12.5).TextColor(fg) })
	btn.OnClick(onClick)
}

// windowButtons 自绘最小化/最大化/关闭（对应旧版 .tb-btns，44px 宽、图标 10px）。
func (a *App) windowButtons(c *ui.Context) {
	ui.Row(c).Height(40).Margin(0, 0, 0, 4).Children(func() {
		// 最小化
		btnMin := ui.Box(c).Width(44).Height(40).Cursor(ui.CursorPointer).Label("最小化").Tooltip("最小化")
		if btnMin.Hovered() {
			btnMin.Background(colTbHover)
		}
		btnMin.Draw(func(p *ui.Painter, r ui.Rect) {
			cy := r.Y + r.H/2
			p.Line(r.X+r.W/2-4, cy, r.X+r.W/2+4, cy, 1, colTxt1)
		})
		btnMin.OnClick(func() { a.windowMinimise() })
		// 最大化/还原
		btnMax := ui.Box(c).Width(44).Height(40).Cursor(ui.CursorPointer).Label("最大化/还原").Tooltip("最大化/还原")
		if btnMax.Hovered() {
			btnMax.Background(colTbHover)
		}
		btnMax.Draw(func(p *ui.Painter, r ui.Rect) {
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			p.Stroke(ui.Rect{X: cx - 3.5, Y: cy - 3.5, W: 7, H: 7}, colTxt1, 0, 1)
		})
		btnMax.OnClick(func() { a.windowToggleMaximise() })
		// 关闭（悬停红底白勾）
		btnClose := ui.Box(c).Width(44).Height(40).Cursor(ui.CursorPointer).Label("关闭窗口").Tooltip("关闭")
		ic := colTxt1
		if btnClose.Hovered() {
			btnClose.Background(colCloseHover)
			ic = colOnDanger
		}
		btnClose.Draw(func(p *ui.Painter, r ui.Rect) {
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			poly(p, 1, ic, false, [2]float32{cx - 4, cy - 4}, [2]float32{cx + 4, cy + 4})
			poly(p, 1, ic, false, [2]float32{cx + 4, cy - 4}, [2]float32{cx - 4, cy + 4})
		})
		btnClose.OnClick(func() { a.confirmQuit() })
	})
}

// ---- 接管状态横幅 ----

func (a *App) takeoverBanner(c *ui.Context) {
	s := &a.st
	text, bad, show := s.takeoverBanner()
	if !show {
		return
	}
	fg, bg, ln := colOrange, colOrangeBg, colOrangeLn
	if bad {
		fg, bg, ln = colRed, colDangerBadBg, colDangerBadLn
	}
	ui.Row(c).Key("takeover-banner").Transition(riseInTrans).
		FillWidth().Gap(8).Padding(8, 12).Radius(10).Margin(0, 0, 10).
		AlignItems(ui.Center).Background(bg).Border(1, ln).Children(func() {
		ui.Box(c).Size(14, 14).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
			// 三角警示图标
			x, y := r.X, r.Y
			poly(p, 1.3, fg, true,
				[2]float32{x + 7, y + 1.5}, [2]float32{x + 13, y + 12}, [2]float32{x + 1, y + 12})
			p.Line(x+7, y+5.5, x+7, y+8.5, 1.3, fg)
			p.Fill(ui.Rect{X: x + 6.6, Y: y + 10, W: 0.8, H: 0.8}, fg, 0.4)
		})
		ui.Text(c, text).FontSize(12.5).LineHeight(1.5).TextColor(fg).Grow(1)
		disabled := !s.scan.Elevated || s.busy
		label := "立即接管"
		if bad {
			label = "重试接管"
		}
		tip := ""
		if !s.scan.Elevated {
			tip = "需要管理员权限：以管理员身份重新打开本程序"
		}
		a.pillButton(c, label, colAccent, colOnAccent, colAccHover, 0, 0, disabled, tip, func() { a.onTakeover() })
	})
}

// ---- 页签行 ----

func (a *App) tabRow(c *ui.Context) ui.Element {
	row := ui.Row(c).FillWidth().Gap(4).Border(1, colLine).BorderWidth(0, 0, 1, 0).Margin(0, 0, 12).
		AlignItems(ui.End)
	row.Children(func() {
		for _, k := range uiKinds {
			a.ptab(c, k)
		}
	})
	return row
}

func (a *App) ptab(c *ui.Context, kind string) {
	s := &a.st
	m := kindMetas[kind]
	on := s.tab == kind
	st := statusKind(s.scan, kind)
	cnt := 0
	if st != nil {
		cnt = len(st.Versions)
	}
	tab := ui.Column(c).Cursor(ui.CursorPointer).Children(func() {
		row := ui.Row(c).Gap(7).AlignItems(ui.Center).Padding(7, 14, 8).Radius(8, 8, 0, 0)
		if on {
			row.Background(m.onBg)
		} else if row.Hovered() {
			row.Background(colTint2)
		}
		row.Children(func() {
			ui.Box(c).Size(8, 8).Radius(4).Background(m.dot).Shrink(0).
				Shadow(0, 0, 6, 0, m.dot.Alpha(0.55))
			fg := colTxt2
			if on {
				fg = colTxt1
			} else if row.Hovered() {
				fg = colTxt1
			}
			tx := ui.Text(c, m.label).FontSize(13).TextColor(fg)
			if on {
				tx.FontWeight(600)
			}
			ui.Text(c, fmt.Sprint(cnt)).FontSize(10.5).TextColor(m.cntText).
				Background(m.cntBg).Radius(8).Padding(0, 6).MinWidth(16).TextAlign(ui.Center)
			if s.install[kind] != nil {
				ui.Box(c).Size(6, 6).Radius(3).Background(colAccent)
			}
		})
		// 选中下划线（语言渐变条；未选中占位保持行高一致）
		if on {
			ui.Box(c).Height(2).Radius(2).Gradient(m.grad[0], m.grad[1], 90).
				Margin(0, 12).Shadow(0, 2, 7, 0, colAccent.Alpha(0.45))
		} else {
			ui.Box(c).Height(2)
		}
	})
	tab.OnClick(func() { a.setTab(kind) })
}

// setTab 切换分区页签；切到没拉过列表的分区时自动拉一次（与旧版 watch(tab) 一致）。
func (a *App) setTab(kind string) {
	s := &a.st
	if s.tab == kind {
		return
	}
	s.tab = kind
	if s.remote[kind] == nil && !s.remoteLoading[kind] {
		a.fetchRemote(kind, false)
	}
}

// ---- 日志面板 ----

func (a *App) logPanel(c *ui.Context) {
	s := &a.st
	if !s.logOpen {
		return
	}
	rows := s.logsFor(s.tab)
	// 高度收放过渡（旧版 .log-drawer 的 max-height transition）：
	// Collapse 动效让父容器在展开/收起两端把本面板压到零高，内容布局保持并被裁切
	ui.Column(c).Key("log-panel").Transition(collapseTrans).
		FillWidth().MaxHeightPercent(40).Background(colFieldBG).
		Border(1, colLine).BorderWidth(1, 0, 0, 0).Clip().Children(func() {
		a.logToolbar(c)
		if len(rows) == 0 {
			ui.Row(c).FillWidth().Padding(18, 0).Justify(ui.Center).Children(func() {
				emptyMsg := "暂无日志"
				if s.logFilter == "err" {
					emptyMsg = "没有错误级别日志"
				}
				ui.Text(c, emptyMsg).FontSize(12).TextColor(colTxt3)
			})
			return
		}
		sc := ui.Scroll(c).Grow(1).Padding(6, 8, 8)
		var last ui.Element
		sc.Children(func() {
			for _, l := range rows {
				row := ui.Row(c).FillWidth().Gap(10).Padding(3, 8).Radius(6).AlignItems(ui.Start)
				switch l.level {
				case "err":
					row.Background(colLogErrBg)
				default:
					if row.Hovered() {
						row.Background(colHoverSoft)
					}
				}
				msgCol := colTxt2
				switch l.level {
				case "ok":
					msgCol = colLogOk
				case "err":
					msgCol = colRed
				}
				row.Children(func() {
					ui.Text(c, l.t).FontSize(10.5).Font(fontMono).TextColor(colTxt3).
						Width(58).Shrink(0).TextAlign(ui.End)
					ui.Text(c, l.msg).FontSize(11.5).Font(fontMono).LineHeight(1.6).
						TextColor(msgCol).Grow(1).NoWrap().Ellipsis("…")
				})
				last = row
			}
		})
		// 打开期间始终钉在底部（与旧版 scrollDrawerToBottom 等效）
		if len(rows) > 0 {
			last.ScrollIntoView()
		}
	})
}

// logToolbar 日志面板工具条：级别筛选分段钮 + 导出/清空。
func (a *App) logToolbar(c *ui.Context) {
	s := &a.st
	ui.Row(c).FillWidth().Gap(4).Padding(5, 8, 0).AlignItems(ui.Center).Shrink(0).Children(func() {
		// 分段筛选：全部 | 只看错误
		seg := func(label, val string) {
			on := s.logFilter == val
			weight := 400
			if on {
				weight = 600
			}
			b := ui.Row(c).Height(20).Padding(0, 9).Radius(5).AlignItems(ui.Center).
				Cursor(ui.CursorPointer)
			fg := colTxt3
			if on {
				b.Background(colTint)
				fg = colAccent
			} else if b.Hovered() {
				b.Background(colHover)
				fg = colTxt1
			}
			b.Children(func() { ui.Text(c, label).FontSize(11).FontWeight(weight).TextColor(fg) })
			b.OnClick(func() { s.logFilter = val })
		}
		seg("全部", "all")
		seg("只看错误", "err")
		ui.Spacer(c).Grow(1)
		a.textBtn(c, "导出", func() { a.exportLogs() })
		a.textBtn(c, "清空", func() { a.clearLogs() })
	})
}

// ---- 状态栏 ----

func (a *App) statusBar(c *ui.Context) ui.Element {
	s := &a.st
	dead, cfCount := 0, 0
	if s.scan != nil {
		dead = len(s.scan.DeadEntries)
		cfCount = len(s.scan.ConfigIssues)
	}
	var active []string
	for _, k := range uiKinds {
		if s.install[k] != nil {
			active = append(active, k)
		}
	}
	drawLogs := len(s.logsFor(s.tab))

	var dlChip, cfChip ui.Element
	bar := ui.Row(c).FillWidth().Height(30).Background(colPanelBG).
		Border(1, colLine).BorderWidth(1, 0, 0, 0).Padding(0, 10).Gap(10).AlignItems(ui.Center)
	bar.Children(func() {
		// 日志开关
		a.sbChip(c, "日志", "日志面板", drawLogs, s.logOpen, colTxt2, colTint, colAccent,
			logIcon, "日志面板（Esc 关闭）", func() { s.logOpen = !s.logOpen })
		// 下载中心
		if len(active) > 0 {
			dlChip = a.sbChip(c, "下载", "下载中心", len(active), s.dlOpen, colTxt2, colTint, colAccent,
				dlIcon, "下载中心（点击展开/收起）", func() {
					s.dlOpen = !s.dlOpen
					s.cfOpen = false
				})
		}
		// 下载失败（UI 可见分区）：红底芯片常驻最醒目，点击轮跳失败分区定位红胶囊
		var failKinds []string
		for _, k := range uiKinds {
			if s.dlFail[k] != nil {
				failKinds = append(failKinds, k)
			}
		}
		if len(failKinds) > 0 {
			a.sbChip(c, "下载失败", "下载失败分区", len(failKinds), true, colRed, colRedBg, colRed,
				warnIcon, "存在下载失败的分区（点击跳转，多个时循环切换；到对应分区行内点重试）",
				func() {
					i := 0
					for j, k := range failKinds {
						if k == s.tab {
							i = (j + 1) % len(failKinds)
							break
						}
					}
					a.setTab(failKinds[i])
				})
		}
		// PATH 失效
		if dead > 0 {
			a.sbChip(c, "PATH 失效", "PATH 失效", dead, false, colOrange, colOrangeBg, colOrange,
				warnIcon, "系统 PATH 中存在失效的本程序入口条目，点击清理",
				func() { a.onCleanDeadPaths() })
		}
		// 失效卸载项（取消安装强杀安装器留下的死条目）：只在真发现时才出现
		if n := len(s.staleUninstalls); n > 0 {
			a.sbChip(c, "卸载残留", "卸载残留", n, false, colOrange, colOrangeBg, colOrange,
				warnIcon, "存在指向本程序已删除目录的卸载注册项（多因取消安装时强杀安装器），点击处理",
				func() { a.onCleanStaleUninstall(true) })
		}
		// 配置体检
		if cfCount > 0 {
			cfChip = a.sbChip(c, "配置体检", "配置体检", cfCount, s.cfOpen, colAmber, colAmberBg, colAmber,
				cfIcon, "工具配置文件中发现路径与环境变量不一致或指向已删除目录，点击处理",
				func() {
					s.cfOpen = !s.cfOpen
					s.dlOpen = false
				})
		}
		ui.Spacer(c)
		if s.scan != nil && s.scan.TakeoverOff {
			ui.Text(c, "自动接管已停用").FontSize(11).TextColor(colAmber).
				Background(colAmberBg).Radius(999).Padding(1, 9).
				Tooltip("可在标题栏 ⚙ 菜单中「恢复自动接管」")
		}
		if s.scan != nil {
			m := kindMetas[s.tab]
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Radius(4).Background(m.dot).Shadow(0, 0, 5, 0, m.dot.Alpha(0.5))
				ui.Text(c, fmt.Sprintf("%s 使用中：%s", m.label, activeVer(statusKind(s.scan, s.tab)))).
					FontSize(11.5).TextColor(colTxt2)
			})
		}
	})

	// 底部向上展开的弹层（PopoverBase 在下方放不下时自动翻到上方）；
	// 打开计数驱动入场动画（Overlay 的父容器是打开当帧才建的，Enter 转场不可靠）
	if len(active) > 0 {
		if s.dlOpen && !s.dlWas {
			s.dlSeq++
			s.dlJust = true
		}
		s.dlWas = s.dlOpen
		ui.PopoverBase(c, dlChip, &s.dlOpen, func(panel ui.Element) {
			a.dlPanel(c, panel, active)
		})
	}
	if cfCount > 0 {
		if s.cfOpen && !s.cfWas {
			s.cfSeq++
			s.cfJust = true
		}
		s.cfWas = s.cfOpen
		ui.PopoverBase(c, cfChip, &s.cfOpen, func(panel ui.Element) {
			a.cfPanel(c, panel)
		})
	}
	return bar
}

// sbChip 状态栏胶囊芯片：图标 + 文本 + 计数徽标（对应旧版 .sb-toggle）。
// a11y 是给读屏与自动化用的短名（日志面板 / 下载中心 / …），与可见文字无关。
func (a *App) sbChip(c *ui.Context, label, a11y string, cnt int, on bool, fg, bgOn, fgOn ui.Color,
	ico func(p *ui.Painter, r ui.Rect, col ui.Color), tip string, onClick func()) ui.Element {
	chip := ui.Row(c).Height(19).Padding(0, 8).Radius(5).Gap(5).AlignItems(ui.Center).Cursor(ui.CursorPointer).
		Label(a11y)
	if tip != "" {
		chip = chip.Tooltip(tip)
	}
	col := fg
	switch {
	case on:
		chip.Background(bgOn)
		col = fgOn
	case chip.Hovered():
		chip.Background(colBadgeSoft)
		col = colTxt1
	}
	chip.Children(func() {
		ui.Box(c).Size(12, 12).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) { ico(p, r, col) })
		ui.Text(c, label).FontSize(11.5).TextColor(col)
		ui.Text(c, fmt.Sprint(cnt)).FontSize(10).TextColor(col).
			Background(colSoft7).Radius(7).Padding(0, 4).MinWidth(16).
			TextAlign(ui.Center)
	})
	chip.OnClick(onClick)
	rippleFx(chip, &a.st, col)
	return chip
}

// dlPanel 下载中心弹层（对应旧版 .dl-panel：400px、向上展开）。
func (a *App) dlPanel(c *ui.Context, panel ui.Element, active []string) {
	s := &a.st
	// 入场：旧版 dlUp .2s——自下方 6px 上浮淡入
	enterFxStart(panel, "enter", &s.dlJust, s.dlSeq)
	if p := enterFx(panel, "enter", s.dlSeq, 200*time.Millisecond); p < 1 {
		panel.Opacity(p).Translate(0, (1-p)*6)
	}
	panel.Width(400).Background(colCard).Border(1, colLine).Radius(12).
		Shadow(0, 10, 32, 0, colPopShadow).
		Children(func() {
			ui.Column(c).FillWidth().Padding(4, 6, 6).Children(func() {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(2, 6, 4).
					Children(func() {
						ui.Text(c, fmt.Sprintf("正在下载（%d）", len(active))).FontSize(11.5).FontWeight(600).TextColor(colTxt2)
						a.sbX(c, "收起", func() { s.dlOpen = false })
					})
				for _, k := range active {
					a.dlRow(c, k)
				}
			})
		})
}

func (a *App) dlRow(c *ui.Context, kind string) {
	s := &a.st
	p := s.install[kind]
	if p == nil {
		return
	}
	m := kindMetas[kind]
	phase := phaseCN[p.Phase]
	if phase == "" {
		phase = p.Phase
	}
	pct := p.Percent
	pctText := "···"
	if pct >= 0 {
		pctText = fmt.Sprintf("%.0f%%", pct)
	}
	row := ui.Row(c).FillWidth().Gap(8).Padding(5, 6).Radius(7).AlignItems(ui.Center).
		Transition(rowTransition).Tooltip(phaseTip(p))
	if row.Hovered() {
		row.Background(colHoverSoft)
	}
	row.Children(func() {
		ui.Box(c).Size(8, 8).Radius(4).Background(m.dot).Shrink(0)
		ui.Text(c, fmt.Sprintf("%s %s", m.label, p.Version)).FontSize(11.5).TextColor(colTxt2).
			Width(130).Shrink(0).NoWrap().Ellipsis("…")
		ui.Text(c, phase).FontSize(10.5).TextColor(colTxt3).Width(44).Shrink(0)
		// 进度槽：有百分比按比例填充；无百分比（解析/校验/安装）用往复流动的短条
		// （Bounce 0→1→0 平滑往返）。子盒自带胶囊圆角、不依赖 Clip——
		// Clip 裁切层在 125% 缩放与悬停位移下会错位，探出一层直角矩形。
		slot := ui.Box(c).Height(4).Grow(1).MinWidth(60).Radius(999).Background(colTrack)
		if pct >= 0 {
			slot.Children(func() {
				// 下限 7%（≈60 DIP 最窄轨道下的一个整圆）：过窄的填充会退化出
				// 直角边，1%~2% 时探出轨道左端的半圆弧外。
				pw := float32(pct)
				if pw < 7 {
					pw = 7
				}
				ui.Box(c).Height(4).WidthPercent(pw).Radius(999).Shrink(0).
					Gradient(gradBrand[0], gradBrand[1], 90)
			})
		} else {
			flow := slot.Loop("flow", flowPeriod, ui.Bounce(ui.EaseInOut))
			slot.Children(func() {
				ui.Box(c).Absolute().Top(0).Height(4).WidthPercent(indeterminateSpan).
					StartPercent(float32(100-indeterminateSpan) * flow).Radius(999).
					Background(colTrackFill)
			})
		}
		ui.Text(c, pctText).FontSize(11.5).TextColor(colTxt2).Width(34).Shrink(0).TextAlign(ui.End)
		canCancel := !s.cancelling[kind]
		tip := "取消下载"
		if !canCancel {
			tip = "正在取消…"
		}
		a.sbX(c, tip, func() {
			if canCancel {
				a.onCancelInstall(kind)
			}
		})
	})
	hoverLift(row, row.Hovered())
}

// cfPanel 配置体检弹层（对应旧版 .cf-panel：470px、可滚动）。
func (a *App) cfPanel(c *ui.Context, panel ui.Element) {
	s := &a.st
	enterFxStart(panel, "enter", &s.cfJust, s.cfSeq)
	if p := enterFx(panel, "enter", s.cfSeq, 200*time.Millisecond); p < 1 {
		panel.Opacity(p).Translate(0, (1-p)*6)
	}
	var issues []ConfigIssue
	fixable := 0
	if s.scan != nil {
		for _, it := range s.scan.ConfigIssues {
			if it.Fix != "" {
				fixable++
			}
		}
		issues = s.scan.ConfigIssues
	}
	panel.Width(470).MaxHeight(320).Background(colCard).Border(1, colLine).Radius(12).
		Shadow(0, 10, 32, 0, colPopShadow).Clip().
		Children(func() {
			ui.Column(c).FillWidth().Padding(4, 6, 6).Children(func() {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(2, 6, 4).
					Children(func() {
						ui.Text(c, fmt.Sprintf("配置文件问题（%d）", len(issues))).FontSize(11.5).FontWeight(600).TextColor(colTxt2)
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if fixable > 1 {
								a.pillButton(c, "全部修正", colAmber, colOnAccent, colAmber, 11, 600, false, "",
									func() { a.onFixAllConfig() })
							}
							a.sbX(c, "收起", func() { s.cfOpen = false })
						})
					})
				sc := ui.Scroll(c).Grow(1)
				sc.Children(func() {
					for _, it := range issues {
						a.cfRow(c, it)
					}
				})
			})
		})
}

func (a *App) cfRow(c *ui.Context, it ConfigIssue) {
	row := ui.Column(c).FillWidth().Gap(2).Padding(6).Radius(7).Transition(rowTransition)
	row.Children(func() {
		top := ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center)
		if top.Hovered() {
			top.Background(colHoverSoft)
		}
		top.Children(func() {
			ui.Text(c, it.Tool).FontSize(10.5).Bold().TextColor(colAmber).
				Background(colAmberBg).Radius(5).Padding(0, 6).Shrink(0)
			ui.Text(c, it.Key).FontSize(11).Font(fontMono).TextColor(colTxt1).Shrink(0)
			why := problemCN[it.Problem]
			if why == "" {
				why = it.Problem
			}
			whyCol := colTxt3
			if it.Problem == "dead" {
				whyCol = colOrange
			}
			ui.Text(c, why).FontSize(10.5).TextColor(whyCol).Grow(1).NoWrap().Ellipsis("…")
			if it.Fix != "" {
				fg := colOnAccent
				a.pillButton(c, fixCN[it.Fix], colAccent, fg, colAccHover, 10.5, 600, false, fixDesc(&it),
					func() { a.onFixConfig(it) })
			} else {
				ui.Text(c, "手动").FontSize(10.5).TextColor(colTxt3).
					Background(colChipSoft).Radius(999).Padding(1, 8).Shrink(0).
					Tooltip("不支持自动修正，请手动编辑该文件")
			}
			a.sbX(c, "在资源管理器中定位该文件", func() { a.openPathClick(it.File, "") })
		})
		ui.Text(c, it.Current).FontSize(10.5).Font(fontMono).TextColor(colTxt3).
			FillWidth().NoWrap().Ellipsis("…").Tooltip("文件：" + it.File)
		if it.Problem == "mismatch" && it.Expected != "" {
			ui.Text(c, "→ "+it.Expected).FontSize(10.5).Font(fontMono).TextColor(colAccent).
				FillWidth().NoWrap().Ellipsis("…").Tooltip("环境变量当前生效值（修正目标）")
		}
	})
	hoverLift(row, row.Hovered())
}

// ---- 全局确认对话框（对应旧版 ConfirmDialog.vue）----

// answerConfirm 结束一次确认请求（幂等：重复回答被忽略）。
func (a *App) answerConfirm(req *confirmReq, ok bool) {
	if a.st.confirm == req {
		a.st.confirm = nil
		req.resolve(ok)
	}
}

func (a *App) confirmDialog(c *ui.Context) {
	s := &a.st
	req := s.confirm
	if req == nil {
		return
	}
	panel := ui.DialogBase(c, &req.open, func(backdrop, p ui.Element) {
		backdrop.Background(colOverlay)
		// 与旧版 ConfirmDialog.vue 对齐：320px 宽、白→浅绿渐变面、淡绿描边、居中排版。
		// 清单类内容（左对齐正文）放宽一点，路径才不会折成一堆短行。
		dlgW := float32(320)
		if req.left {
			dlgW = 400
		}
		p.Width(dlgW).Gradient(colDlgTop, colDlgBot, 180).Radius(14).
			Border(1, colDlgLn).
			Shadow(0, 20, 56, 0, colDlgShadow).
			Children(func() {
				ui.Column(c).FillWidth().Padding(22, 22, 18).Children(func() {
					ui.Text(c, req.title).FontSize(15).FontWeight(700).TextColor(colTxt1).
						FillWidth().TextAlign(ui.Center)
					if req.message != "" {
						msg := ui.Text(c, req.message).FontSize(12.5).LineHeight(1.6).TextColor(colTxt2).
							FillWidth().Margin(6, 0, 4)
						if req.left {
							msg.TextAlign(ui.Start)
						} else {
							msg.TextAlign(ui.Center)
						}
					}
					// 两个等宽胶囊钮撑满一行（.a-btns button { flex: 1 }）；信息框只有一个「知道了」
					btns := ui.Row(c).FillWidth().Gap(10).Margin(18, 0, 0)
					if req.info {
						btns.Children(func() {
							a.dialogButton(c, "知道了", colAccent, colOnAccent, colAccHover,
								func() { a.answerConfirm(req, true) }).
								AutoFocus().FocusRing(false).
								OnShortcut(ui.Modifiers(0), ui.KeyEnter, func() { a.answerConfirm(req, true) })
						})
						return
					}
					btns.Children(func() {
						// 取消（ghost 胶囊，Esc 由 DialogBase 自身处理）
						a.dialogButton(c, "取消", colGhostBg, colTxt1, colGhostBgH,
							func() { a.answerConfirm(req, false) })
						// 确认（主色/危险红胶囊）：AutoFocus 让对话框一出现就持有焦点，
						// Enter 快捷键才落在焦点链上（否则按 Enter 无反应，只能点按钮）。
						a.dialogButton(c, req.confirmText, boolColor(req.danger), onColor(req.danger),
							boolHover(req.danger), func() { a.answerConfirm(req, true) }).
							AutoFocus().FocusRing(false).
							OnShortcut(ui.Modifiers(0), ui.KeyEnter, func() { a.answerConfirm(req, true) })
					})
				})
			})
	})
	if panel.Dismissed() {
		a.answerConfirm(req, false)
	}
}

func boolColor(danger bool) ui.Color {
	if danger {
		return colRed
	}
	return colAccent
}

// onColor 主色/危险红底上该用的文字色（深色主题下亮绿底压白字对比度不够）。
func onColor(danger bool) ui.Color {
	if danger {
		return colOnDanger
	}
	return colOnAccent
}

func boolHover(danger bool) ui.Color {
	if danger {
		return colRedHover
	}
	return colAccHover
}

// dialogButton 对话框底部整宽胶囊钮（对应旧版 .a-btns button：flex:1 / 34px 高 / 13px 字号）。
func (a *App) dialogButton(c *ui.Context, label string, bg, fg, hover ui.Color, onClick func()) ui.Element {
	btn := ui.Row(c).Grow(1).Height(34).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
		Background(bg).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(hover)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(fg) })
	btn.OnClick(onClick)
	return pressScale(btn, btn.Pressed())
}

// ---- 通用小控件 ----

// rowTransition 列表行的底色/描边过渡（旧版 .row/.remote-row 等 transition: background .12s）。
var rowTransition = ui.ElementTransition{Duration: 120 * time.Millisecond, Colors: true}

// riseInTrans 接管横幅入场（旧版 riseIn .38s：自下方 10px 淡入）。
var riseInTrans = ui.ElementTransition{
	Duration: 380 * time.Millisecond, Ease: ui.EaseOut,
	Enter: &ui.Motion{Y: 10},
}

// collapseTrans 日志抽屉高度收放（旧版 .log-drawer 的 max-height transition）：
// 展开/收起都沿父轴向把本面板压到零高，内容布局保持并被裁切。
var collapseTrans = ui.ElementTransition{
	Duration: 220 * time.Millisecond, Ease: ui.EaseOut,
	Enter: &ui.Motion{Collapse: true},
	Exit:  &ui.Motion{Collapse: true},
}

// hoverLift 行悬停上浮 1px（旧版 .row:hover / .remote-row:hover 的 translateY(-1px)）。
func hoverLift(e ui.Element, hovered bool) ui.Element {
	y := float32(0)
	if hovered {
		y = -1
	}
	return e.AnimatePose(ui.Pose{Y: y}, ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut})
}

// pressScale 按住时轻微回弹（旧版 button:active 的 scale(.96~.97)）。
func pressScale(e ui.Element, pressed bool) ui.Element {
	if pressed {
		return e.Scale(0.96, 0.96)
	}
	return e
}

// poly 沿给定点画折线（Painter.Line 只画水平/垂直线，斜线必须走 Path 描边）。
// closed=true 时闭合；线帽/拐角取默认圆角。
func poly(p *ui.Painter, width float32, c ui.Color, closed bool, pts ...[2]float32) {
	if len(pts) < 2 {
		return
	}
	var pa ui.Path
	pa.MoveTo(pts[0][0], pts[0][1])
	for _, q := range pts[1:] {
		pa.LineTo(q[0], q[1])
	}
	if closed {
		pa.Close()
	}
	p.StrokePath(&pa, width, c)
}

// pillButton 实心胶囊按钮（对应旧版 .bn-btn / .cf-fix / .dl-go 等）。
// fontSize<=0 时取默认 12.5；weight<=0 时取 500（.bn-btn）。
func (a *App) pillButton(c *ui.Context, label string, bg, fg, hover ui.Color, fontSize float32, weight int, disabled bool, tip string, onClick func()) ui.Element {
	if fontSize <= 0 {
		fontSize = 12.5
	}
	if weight <= 0 {
		weight = 500
	}
	btn := ui.Row(c).Radius(999).Padding(4, 12).AlignItems(ui.Center).Shrink(0).
		Background(bg).TextColor(fg).Cursor(ui.CursorPointer).Disabled(disabled)
	if btn.Hovered() && !disabled {
		btn.Background(hover)
	}
	if tip != "" {
		btn = btn.Tooltip(tip)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(fontSize).FontWeight(weight).TextColor(fg) })
	btn.OnClick(func() {
		if !disabled {
			onClick()
		}
	})
	if !disabled {
		rippleFx(btn, &a.st, fg) // 旧版全局按钮按压波纹（ripple.js）
	}
	return pressScale(btn, btn.Pressed())
}

// ghostButton 描边/浅底胶囊按钮（对话框「取消」等次级动作）。
func (a *App) ghostButton(c *ui.Context, label string, onClick func()) ui.Element {
	btn := ui.Row(c).Radius(999).Padding(4, 14).AlignItems(ui.Center).
		Background(colCard).Border(1, colLine2).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(colSoftBG)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(12.5).TextColor(colTxt1) })
	btn.OnClick(onClick)
	rippleFx(btn, &a.st, colTxt1)
	return pressScale(btn, btn.Pressed())
}

// sbX 弹层行尾的小圆 ✕（对应旧版 .sb-x：悬停浅红底红字）。
func (a *App) sbX(c *ui.Context, tip string, onClick func()) ui.Element {
	btn := ui.Box(c).Size(16, 16).Radius(8).Shrink(0).Cursor(ui.CursorPointer)
	if tip != "" {
		btn = btn.Label(tip).Tooltip(tip)
	}
	fg := colAccent
	if btn.Hovered() {
		btn.Background(colRedBg)
		fg = colRed
	}
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		poly(p, 1.4, fg, false, [2]float32{cx - 3, cy - 3}, [2]float32{cx + 3, cy + 3})
		poly(p, 1.4, fg, false, [2]float32{cx + 3, cy - 3}, [2]float32{cx - 3, cy + 3})
	})
	btn.OnClick(onClick)
	return btn
}

// ---- 状态栏图标（12px 线稿，对应旧版内嵌 SVG）----

func logIcon(p *ui.Painter, r ui.Rect, col ui.Color) {
	x, y := r.X, r.Y
	p.Line(x+1.5, y+2.5, x+11.5, y+2.5, 1.3, col)
	p.Line(x+1.5, y+5.5, x+8.5, y+5.5, 1.3, col)
	p.Line(x+1.5, y+8.5, x+11.5, y+8.5, 1.3, col)
	p.Line(x+1.5, y+11.5, x+7, y+11.5, 1.3, col)
}

func dlIcon(p *ui.Painter, r ui.Rect, col ui.Color) {
	x, y := r.X, r.Y
	p.Line(x+6, y+1, x+6, y+8.5, 1.3, col)
	poly(p, 1.3, col, false,
		[2]float32{x + 3, y + 5.5}, [2]float32{x + 6, y + 8.5}, [2]float32{x + 9, y + 5.5})
	p.Line(x+2, y+10.5, x+10, y+10.5, 1.3, col)
}

func warnIcon(p *ui.Painter, r ui.Rect, col ui.Color) {
	x, y := r.X, r.Y
	poly(p, 1.2, col, true,
		[2]float32{x + 6, y + 1.4}, [2]float32{x + 11.2, y + 10.6}, [2]float32{x + 0.8, y + 10.6})
	p.Line(x+6, y+4.6, x+6, y+7.2, 1.2, col)
	p.Fill(ui.Rect{X: x + 5.4, Y: y + 8.6, W: 1.2, H: 1.2}, col, 0.6)
}

func cfIcon(p *ui.Painter, r ui.Rect, col ui.Color) {
	// 扳手（简化线稿）：斜向手柄 + 右上圆形螺母 + 开口短齿
	x, y := r.X, r.Y
	poly(p, 1.4, col, false, [2]float32{x + 3, y + 10.4}, [2]float32{x + 7.4, y + 6})
	p.Stroke(ui.Rect{X: x + 6.6, Y: y + 1.4, W: 4, H: 4}, col, 2, 1.2)
	poly(p, 1.2, col, false, [2]float32{x + 7.2, y + 2.2}, [2]float32{x + 6.2, y + 3.4})
}
