package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// panelCard 分区面板（1:1 对应旧版 PanelCard.vue）：
// 空态引导 / 环境变量条 / 目录配置 / 已安装列表 / 可下载列表。
// 由根视图直接以 Grow(1) 挂进内容区；长列表在卡片内部滚动。
func (a *App) panelCard(c *ui.Context, kind string) ui.Element {
	s := &a.st
	st := statusKind(s.scan, kind)
	if st == nil {
		return ui.Element{}
	}
	a.detectFlash(kind, st)
	m := kindMetas[kind]
	install := s.install[kind]

	col := ui.Column(c).Grow(1).Clip().Gap(12)
	col.Children(func() {
		// ---- 空态引导 / 识别中迷你卡 ----
		if len(st.Versions) == 0 && install == nil {
			switch {
			case s.addingKind == kind:
				a.addingMiniCard(c, kind) // 识别中：迷你已安装卡顶替引导，位置与最终入库一致
			case s.scanning:
				a.scanningCard(c, kind) // 首启发现/重扫进行中：先给加载态，别急着说「没有」
			default:
				a.emptyGuide(c, kind)
			}
		}
		// 无版本时也提供目录配置入口（与 hasVersions 分支互斥）
		if len(st.Versions) == 0 && len(m.dirsOnly) > 0 {
			a.toolDirsCard(c, kind)
		}

		if len(st.Versions) > 0 {
			// ---- 环境变量入口条 ----
			a.envLine(c, kind, st)
			// ---- 目录配置（紧跟环境变量条） ----
			if len(m.dirsOnly) > 0 {
				a.toolDirsCard(c, kind)
			}
			// ---- 已安装版本 ----
			a.installedCard(c, kind, st)
			if st.Notice != "" {
				ui.Row(c).FillWidth().Padding(9, 14).Radius(8).
					Background(colOrangeBg).Border(1, colOrangeLn).Children(func() {
					ui.Text(c, st.Notice).FontSize(13).TextColor(colOrange)
				})
			}
		}

		// ---- 可下载版本 ----
		a.remoteCard(c, kind)
	})
	return col
}

// detectFlash 切换生效 / 新版本入库的强调检测（对应旧版两个 watch）。
// 只在主线程构建时调用；触发后用一次性定时清掉高亮。
func (a *App) detectFlash(kind string, st *RuntimeStatus) {
	s := &a.st
	now := time.Now()
	if s.flashVer != "" && now.After(s.flashUntil) {
		s.flashVer, s.flashKind, s.flashBadge = "", "", false
	}
	prevActive, seen := s.prevActive[kind]
	vers := make([]string, 0, len(st.Versions))
	for _, v := range st.Versions {
		vers = append(vers, v.Version)
	}
	flash := ""
	badge := false
	if seen {
		if st.Active != "" && st.Active != prevActive {
			flash, badge = st.Active, false
		}
		if flash == "" {
			// 新装：版本列表出现新条目 → 该行扫光 + ✓ 就绪
			prev := s.prevVers[kind]
			for _, v := range vers {
				found := false
				for _, p := range prev {
					if p == v {
						found = true
						break
					}
				}
				if !found {
					flash, badge = v, true
				}
			}
		}
	}
	s.prevActive[kind] = st.Active
	s.prevVers[kind] = vers
	if flash != "" {
		s.flashVer, s.flashKind, s.flashBadge, s.flashUntil = flash, kind, badge, now.Add(1300*time.Millisecond)
	}
}

// ---- 空态引导 ----

// scanningCard 扫描进行中的空态加载卡：转圈 + 进度文案。
// 首启发现/重扫要逐个执行 exe 探测版本，可能要几秒；没有这张卡时用户看到的是
// 「尚无已安装版本」的误导引导，像程序坏了（对应旧版启动骨架屏的角色）。
func (a *App) scanningCard(c *ui.Context, kind string) {
	m := kindMetas[kind]
	ui.Column(c).FillWidth().Padding(48, 0, 42).Gap(14).AlignItems(ui.Center).
		Background(colCard).Border(1, colLine).Radius(12).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(9, 9).Radius(3).Background(m.bar).Shrink(0)
			ui.Text(c, "正在扫描本机已装的 "+m.title+" 运行时…").FontSize(15).FontWeight(600).TextColor(colTxt1)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			ui.Text(c, "逐个探测版本信息，首次启动可能需要几秒").FontSize(12.5).TextColor(colTxt3)
		})
	})
}

// pendingRow 已安装列表内的「正在识别…」占位行（尾行）：与 versionRow 同构（44px 行高、
// 220px 首列），转圈取代状态点，行底用「使用中」同款左侧主色淡出渐变，暗示这一行即将
// 成为版本行。识别完成后原位替换为真实版本行（detectFlash 扫光 + ✓ 接棒）。
// 尾部按钮位刻意留空：识别成功前不预告会有哪些操作。
func (a *App) pendingRow(c *ui.Context, dir string) {
	row := ui.Row(c).Key("pending-row").FillWidth().Height(44).Padding(0, 14).Gap(12).
		AlignItems(ui.Center).Transition(riseInTrans).
		LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
			{Color: colTint, At: 0},
			{Color: colTint2, At: 0.55},
			{Color: colCard, At: 1},
		}})
	row.Children(func() {
		ui.Row(c).Width(220).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Shrink(0)
			ui.Text(c, "正在识别 "+filepath.Base(dir)+" 的版本…").
				FontSize(13).FontWeight(500).TextColor(colTxt2)
		})
		ui.Text(c, dir).FontSize(11.5).Font(fontMono).TextColor(colTxt3).
			NoWrap().Ellipsis("…").Grow(1).Tooltip(dir)
	})
}

// addingMiniCard 空态下添加识别中的临时迷你已安装卡（卡头 + 占位行）：
// 顶替「尚无已安装」引导卡，识别完成后原地长成真实已安装卡，反馈位置与最终位置一致。
func (a *App) addingMiniCard(c *ui.Context, kind string) {
	s := &a.st
	ui.Column(c).Key("adding-mini-"+kind).Transition(riseInTrans).
		FillWidth().Clip().Background(colCard).Border(1, colLine).Radius(12).Shrink(0).
		Children(func() {
			ui.Row(c).FillWidth().Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
				Border(1, colLine).BorderWidth(0, 0, 1, 0).Children(func() {
				ui.Text(c, "已安装版本").FontSize(13).FontWeight(600).TextColor(colTxt1).Shrink(0)
				ui.Text(c, "0").FontSize(11).TextColor(colTxt2).Background(colBadgeSoft).
					Radius(9).Padding(0, 6).MinWidth(18).TextAlign(ui.Center).Shrink(0)
				ui.Spacer(c)
				a.miniButton(c, "添加已有版本", colTeal, true, "正在识别刚才选择的目录…", func() {})
				a.miniButton(c, "重新扫描", colTxt2, false, "重新扫描账本与入口状态",
					func() { a.refresh(false) })
			})
			a.pendingRow(c, s.addingDir)
		})
}

func (a *App) emptyGuide(c *ui.Context, kind string) {
	m := kindMetas[kind]
	ui.Column(c).FillWidth().Padding(48, 0, 42).Gap(0).AlignItems(ui.Center).
		Background(colCard).Border(1, colLine).Radius(12).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(9, 9).Radius(3).Background(m.bar).Shrink(0)
			ui.Text(c, "尚无已安装的 "+m.title+" 版本").FontSize(15).FontWeight(600).TextColor(colTxt1)
		})
		ui.Text(c, "可以「添加已有版本」登记电脑上现有的安装目录，或在下方远程列表直接下载。").
			FontSize(13).TextColor(colTxt2).Margin(6, 0, 18)
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			a.primaryButton(c, "添加已有版本", a.st.addingKind != "",
				boolText(a.st.addingKind != "", "正在识别刚才选择的目录…", ""),
				func() { a.onAddExisting(kind) })
			a.ghostButtonSized(c, boolText(a.st.scanning, "扫描中…", "重新扫描"),
				a.st.scanning, "", func() { a.refresh(false) })
		})
	})
}

// ---- 环境变量入口条 ----

func (a *App) envLine(c *ui.Context, kind string, st *RuntimeStatus) {
	s := &a.st
	allOK := true
	for _, ev := range st.EnvVars {
		if !ev.InEnv {
			allOK = false
		}
	}
	keyName := "PATH"
	switch kind {
	case "java":
		keyName = "JAVA_HOME"
	case "go":
		keyName = "GOROOT"
	}
	dotCol := colGreen
	pathCol := colAccent
	if !allOK {
		dotCol, pathCol = colAmber, colAmber
	}
	stText, stFG, stBG := "已生效", colGreen, colOkSoft
	stTip := ""
	if !allOK {
		if s.scan.Elevated {
			stText, stTip = "待自动接管", "环境未指向本程序入口时会自动接管（启动/安装后/切换时），无需手动操作"
		} else {
			stText, stTip = "待管理员接管", "当前非管理员运行：以管理员身份重新打开本程序即可自动接管环境变量"
		}
		stFG, stBG = colAmber, colAmberBg
	}
	pathTip := "在资源管理器中打开"
	if !allOK {
		pathTip = "存在未生效条目（未接管或已被改动），点击仍可打开"
	}
	ui.Row(c).FillWidth().Height(36).Padding(0, 14).Gap(8).AlignItems(ui.Center).
		Background(colFieldBG).Border(1, colLine).Radius(8).Shrink(0).Children(func() {
		ui.Box(c).Size(7, 7).Radius(4).Background(dotCol).Shrink(0).
			Shadow(0, 0, 5, 0, dotCol.Alpha(0.45))
		ui.Text(c, "环境变量").FontSize(12).TextColor(colTxt3).Shrink(0)
		ui.Text(c, keyName).FontSize(10.5).Font(fontMono).FontWeight(500).TextColor(colTxt2).
			Background(colChipSoft).Radius(5).Padding(1, 6).Shrink(0).
			Tooltip("本程序写入/指向的是 " + keyName)
		path := ui.Text(c, st.Link).FontSize(11.5).Font(fontMono).TextColor(pathCol).
			NoWrap().Ellipsis("…").Tooltip(pathTip).Cursor(ui.CursorPointer)
		if path.Hovered() {
			path.Underline()
		}
		path.OnClick(func() { a.openPathClick(st.Link, kind) })
		ui.Spacer(c)
		t := ui.Text(c, stText).FontSize(11).FontWeight(500).TextColor(stFG).Background(stBG).
			Radius(999).Padding(2, 9).Shrink(0)
		if stTip != "" {
			t.Tooltip(stTip)
		}
	})
}

// ---- 已安装版本卡 ----

func (a *App) installedCard(c *ui.Context, kind string, st *RuntimeStatus) {
	s := &a.st
	open := s.secOpen(kind, "list")
	install := s.install[kind]
	pending := s.addingKind == kind // 添加已有版本识别中：列表尾行插占位行
	// 首次从空列表变为有版本时整卡入场淡入上浮（riseInTrans 与接管横幅同款）；
	// 版本行级的高亮扫光由 detectFlash 负责，两者互补
	ui.Column(c).Key("installed-"+kind).Transition(riseInTrans).
		FillWidth().Background(colCard).Border(1, colLine).Radius(12).Clip().
		Shrink(0).Children(func() {
		// 卡头
		head := ui.Row(c).FillWidth().Height(42).Padding(0, 14).Gap(8).AlignItems(ui.Center).
			Border(1, colLine).BorderWidth(0, 0, 1, 0)
		head.Children(func() {
			ui.Text(c, "已安装版本").FontSize(13).FontWeight(600).TextColor(colTxt1).Shrink(0)
			ui.Text(c, fmt.Sprint(len(st.Versions))).FontSize(11).TextColor(colTxt2).
				Background(colBadgeSoft).Radius(9).Padding(0, 6).MinWidth(18).
				TextAlign(ui.Center).Shrink(0)
			// 折叠时列表里的占位行不可见，识别反馈上移到卡头（计数徽标旁小转圈）
			if pending && !open {
				ui.Spinner(c).FontSize(11).Shrink(0).Tooltip("正在识别刚才选择的目录…")
			}
			ui.Spacer(c)
			a.miniButton(c, "添加已有版本", colTeal, s.busy || install != nil,
				boolText(s.addingKind != "", "正在识别刚才选择的目录…",
					boolText(install != nil, "该分区下载任务进行中…", "登记电脑上已有的安装目录")),
				func() { a.onAddExisting(kind) })
			a.miniButton(c, boolText(s.scanning, "扫描中…", "重新扫描"), colTxt2,
				s.busy || install != nil || s.scanning,
				boolText(install != nil, "该分区下载任务进行中…", boolText(s.busy, "其他操作进行中…", "重新扫描账本与入口状态")),
				func() { a.refresh(false) })
			a.chevron(c, "已安装列表", open, func() { s.toggleSec(kind, "list") })
		})
		if open {
			// 超过 6 行在卡内滚动（44px/行）
			sc := ui.Scroll(c).FillWidth().MaxHeight(264)
			sc.Children(func() {
				for i, v := range st.Versions {
					a.versionRow(c, kind, st, v, i == len(st.Versions)-1 && !pending)
				}
				if pending {
					a.pendingRow(c, s.addingDir)
				}
			})
		}
	})
}

func (a *App) versionRow(c *ui.Context, kind string, st *RuntimeStatus, v VersionItem, last bool) {
	s := &a.st
	m := kindMetas[kind]
	install := s.install[kind]
	cur := v.Active
	// 切换进行中：目标行就地显示转圈与「切换中…」药丸（与识别占位行同一视觉语言）
	switching := s.switchingKind == kind && s.switchingVer == v.Version
	just := s.flashKind == kind && s.flashVer == v.Version && time.Now().Before(s.flashUntil)

	elevated := s.scan.Elevated
	canOperate := elevated && !s.busy && st.TakenOver
	switchTip := a.actingTip()
	if !elevated {
		switchTip = "需要管理员权限：以管理员身份重新打开本程序"
	} else if !st.TakenOver {
		switchTip = "环境变量尚未接管：稍后会自动完成，或点标题栏 ⚙「立即接管」"
	}
	removeTip := a.actingTip()
	if v.Active {
		removeTip = "当前使用中，请先切到其他版本再删除"
	}

	row := ui.Row(c).FillWidth().Height(44).Padding(0, 14).Gap(12).AlignItems(ui.Center).
		Transition(rowTransition)
	if !last {
		row = row.Border(1, colLine).BorderWidth(0, 0, 1, 0)
	}
	if switching {
		// 切换中：行底用琥珀淡出渐变。绿色=稳定态、琥珀=进行中，与「使用中」
		// 的绿色系彻底区分，目标行一眼可辨
		row.LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
			{Color: colAmber.Alpha(0.14), At: 0},
			{Color: colAmber.Alpha(0.05), At: 0.55},
			{Color: colCard, At: 1},
		}})
	} else if cur {
		// 旧版 .row.cur: linear-gradient(90deg, --tint 0%, --tint-2 55%, #fff 100%)
		row.LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
			{Color: colTint, At: 0},
			{Color: colTint2, At: 0.55},
			{Color: colCard, At: 1},
		}})
		if row.Hovered() {
			row.LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
				{Color: colCurRow[0], At: 0},
				{Color: colCurRow[1], At: 0.55},
				{Color: colCurRow[2], At: 1},
			}})
		}
		bar := m.bar
		row.Draw(func(p *ui.Painter, r ui.Rect) {
			// 在用行左侧主题色竖条（对应旧版 .row.cur::before）
			p.Fill(ui.Rect{X: r.X, Y: r.Y + 8, W: 3, H: r.H - 16}, bar, 0)
		})
	} else if row.Hovered() {
		row.Background(colHover)
	}
	if just {
		// 切换生效/新装入库的一次性扫光（用主题色淡底近似 CSS 渐变扫过）
		row.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, colAccent.Alpha(0.10), 0)
		})
	}

	row.Children(func() {
		// c1：状态点 + 版本号 + 徽标
		ui.Row(c).Width(220).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
			if cur {
				ui.Box(c).Size(7, 7).Radius(4).Background(colGreen).Shrink(0).
					Shadow(0, 0, 5, 0, colGreen.Alpha(0.5))
			} else {
				ui.Box(c).Size(7, 7).Shrink(0)
			}
			ui.Text(c, v.Version).FontSize(13).Font(fontMono).TextColor(colTxt1)
			if cur {
				pill(c, "使用中", colGreen, colPillOK)
			}
			if switching {
				pill(c, "切换中…", colAmber, colAmberBg)
			}
			if just && s.flashBadge {
				pill(c, "✓ 就绪", colGreen, colPillOK)
			}
			if v.Missing {
				pill(c, "目录缺失", colRed, colRedBg)
			}
		})
		// c2：来源
		ui.Text(c, fmtOrigin(v.Origin)).FontSize(12).TextColor(colTxt3).Width(76).Shrink(0)
		// c3：路径（点击在资源管理器打开）
		path := ui.Text(c, v.Path).FontSize(12).Font(fontMono).TextColor(colTxt2).
			Grow(1).NoWrap().Ellipsis("…").Tooltip("在资源管理器中打开").Cursor(ui.CursorPointer)
		if path.Hovered() {
			path.Underline()
		}
		path.OnClick(func() { a.openPathClick(v.Path, kind) })
		// c4：操作。每行都渲染「切换」「删除」两钮（在用行为禁用态），宽度一致
		// 天然左对齐成列，行尾不再用 Spacer 占位补差
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			switch {
			case switching:
				// 切换钮就地换成转圈胶囊：反馈出现在用户刚点的位置
				a.spinActButton(c, "正在切换 "+v.Version+" …")
			case v.Active:
				a.actButton(c, "切换", actNormal, true, "当前正在使用这个版本", func() {})
			default:
				a.actButton(c, "切换", actNormal, !canOperate || install != nil, switchTip,
					func() { a.onSwitch(kind, v.Version) })
			}
			a.actButton(c, "删除", actDanger, v.Active || s.busy || install != nil, removeTip,
				func() { a.onRemove(kind, v.Version) })
			if v.Archive != "" {
				a.arcButton(c, v.Archive, func() { a.openPathClick(v.Archive, kind) })
			} else {
				// 无压缩包的行补一个同尺寸（32×26）隐形占位：
				// 保证各行整体等宽，「切换」「删除」左缘跨行对齐
				ui.Box(c).Width(32).Height(26).Shrink(0)
			}
		})
	})
	hoverLift(row, row.Hovered())
}

// ---- 可下载版本卡 ----

// strEdit 字符串编辑态载体（TextInputBase 需要可寻址的 *string 绑定）；
// lts 为搜索条内「LTS」切换胶囊的开关态（与关键词叠加过滤）。
type strEdit struct {
	v   string
	lts bool
}

// remoteQE 取（或懒建）指定分区的远程列表过滤词编辑态。
func (s *uiState) remoteQE(kind string) *strEdit {
	if s.remoteQ[kind] == nil {
		s.remoteQ[kind] = &strEdit{}
	}
	return s.remoteQ[kind]
}

// remoteSearchMin 触发搜索框的版本数阈值：少于该数滚动即可找齐，不打扰。
const remoteSearchMin = 6

// filterRemoteVersions 按关键词与 LTS 开关过滤远程版本列表：关键词为版本号
// 子串匹配（忽略大小写）；ltsOnly=true 时只保留 LTS 版；两者叠加（AND）。
func filterRemoteVersions(vers []RemoteVersion, q string, ltsOnly bool) []RemoteVersion {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" && !ltsOnly {
		return vers
	}
	out := make([]RemoteVersion, 0, len(vers))
	for _, rv := range vers {
		if ltsOnly && !rv.LTS {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(rv.Version), q) {
			continue
		}
		out = append(out, rv)
	}
	return out
}

// remoteSearchBar 可下载版本卡内的搜索过滤条：圆角输入条（与目录配置输入条
// 同款质感）+ 搜索图标 + LTS 切换胶囊 + 有筛选时的清除钮。
func (a *App) remoteSearchBar(c *ui.Context, kind string, qe *strEdit) {
	ui.Row(c).FillWidth().Padding(8, 14, 2).Shrink(0).Children(func() {
		bar := ui.Row(c).FillWidth().Height(28).Radius(8).Gap(6).
			AlignItems(ui.Center).Padding(0, 4, 0, 9).Background(colSoftBG).
			Label("搜索版本")
		bar.Children(func() {
			ui.Box(c).Size(12, 12).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
				// 放大镜：圆环 + 柄
				d := r.W * 0.62
				p.Stroke(ui.Rect{X: r.X, Y: r.Y, W: d, H: d}, colTxt3, d/2, 1.3)
				poly(p, 1.3, colTxt3, false,
					[2]float32{r.X + d*0.75, r.Y + d*0.75},
					[2]float32{r.X + r.W - 0.5, r.Y + r.H - 0.5})
			})
			in := ui.TextInputBase(c.Key("rsrch:"+kind), &qe.v).
				Placeholder("搜索版本号…").
				Grow(1).MinWidth(0).Height(26).FontSize(12)
			if in.Focused() {
				bar.Background(colCard).Border(1, colAccent)
			} else if bar.Hovered() {
				bar.Background(colHover)
			}
			// LTS 切换胶囊：选中绿底常亮，与关键词叠加过滤
			lts := ui.Text(c, "LTS").FontSize(10.5).FontWeight(600).
				Shrink(0).Radius(999).Padding(1, 8).Cursor(ui.CursorPointer).
				Tooltip("只看 LTS 长期支持版")
			if qe.lts {
				lts.Background(colAccent).TextColor(colOnAccent)
			} else {
				lts.Background(colBadgeSoft).TextColor(colTxt2)
				if lts.Hovered() {
					lts.Background(colHoverStrong)
				}
			}
			lts.OnClick(func() { qe.lts = !qe.lts })
			if qe.v != "" || qe.lts {
				x := ui.Box(c).Size(20, 20).Radius(5).Shrink(0).Cursor(ui.CursorPointer).
					Label("清除搜索").Tooltip("清除搜索")
				x.Draw(func(p *ui.Painter, r ui.Rect) {
					m := r.W * 0.3
					cx, cy := r.X+r.W/2, r.Y+r.H/2
					poly(p, 1.3, colTxt3, false, [2]float32{cx - m, cy - m}, [2]float32{cx + m, cy + m})
					poly(p, 1.3, colTxt3, false, [2]float32{cx + m, cy - m}, [2]float32{cx - m, cy + m})
				})
				if x.Hovered() {
					x.Background(colHover)
				}
				x.OnClick(func() { qe.v, qe.lts = "", false })
			}
		})
	})
}

func (a *App) remoteCard(c *ui.Context, kind string) {
	s := &a.st
	m := kindMetas[kind]
	remote := s.remote[kind]
	loading := s.remoteLoading[kind]
	install := s.install[kind]
	open := s.secOpen(kind, "remote")

	// 展开/收起是两棵不同的卡（Key 不同、整树重建）：同一节点上切换
	// Grow/MinHeight 会让 MyGo 布局 diff 出错（收起后卡头零尺寸、点不动）。
	head := func() {
		ui.Row(c).FillWidth().Padding(9, 14).Justify(ui.SpaceBetween).AlignItems(ui.Center).
			Border(1, colLine).BorderWidth(0, 0, 1, 0).Shrink(0).Children(func() {
			ui.Text(c, "可下载版本").FontSize(13).FontWeight(600).TextColor(colTxt1)
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				// 版本仓库双外链：镜像/官方各开各的目录页；后台测速有结果时，
				// 给当前吞吐更快的一方加绿色小圆点（与下载择优同源数据，无缓存不标）
				w := probeWinner(m.mirrorHost, m.officialHost)
				repoLink := func(label, u string, preferred bool) {
					ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
						lnk := ui.Text(c, label+" ↗").FontSize(12).TextColor(colAmber).
							Cursor(ui.CursorPointer).Tooltip("在浏览器中打开" + label + "版本仓库：" + u)
						if lnk.Hovered() {
							lnk.Underline()
						}
						lnk.OnClick(func() { a.OpenExternal(u) })
						if preferred {
							ui.Box(c).Size(6, 6).Radius(3).Background(colGreen).Shrink(0).
								Tooltip("测速更快：当前下载优先走这里")
						}
					})
				}
				repoLink("镜像", m.mirror, w == 1)
				repoLink("官方", m.official, w == 2)
				if remote != nil {
					a.refreshIbtn(c, loading, loading || install != nil, "刷新列表",
						func() { a.fetchRemote(kind, true) })
				}
				a.chevron(c, "可下载列表", open, func() { s.toggleSec(kind, "remote") })
			})
		})
	}

	if !open {
		ui.Column(c).Key("remote-closed").FillWidth().Clip().Shrink(0).
			Background(colCard).Border(1, colLine).Radius(12).
			Children(head)
		return
	}
	// 展开态：卡片像旧版 flex:1 一样占满面板剩余高度，列表在卡内滚动
	ui.Column(c).Key("remote-open").FillWidth().Clip().Grow(1).MinHeight(160).
		Background(colCard).Border(1, colLine).Radius(12).
		Children(func() {
			head()
			switch {
			case loading:
				// 请求进行中只显示加载态（旧版注释：失败旧文案与「正在重试」并排既吵又误导）
				label := "正在获取版本列表…"
				if remote != nil {
					label = "正在重试…"
				}
				ui.Row(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
					ui.Spinner(c)
					ui.Text(c, label).FontSize(12.5).TextColor(colTxt3)
				})
			case remote != nil && !remote.OK:
				// 失败态居中聚合块（与「尚无已安装」引导卡同一空态视觉语言）：
				// ⚠ 图标 + 主文案 + 原因小字 + 重试胶囊 + 自适应宽度的 Hint 琥珀小卡，
				// 整组居中；不再「文案孤悬 + 底部通栏橙条」两处割裂
				ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).
					Padding(0, 24).Children(func() {
					ui.Box(c).Size(26, 26).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
						warnIcon(p, r, colOrange)
					})
					ui.Text(c, "获取版本列表失败").FontSize(13).TextColor(colTxt2).Margin(10, 0, 0)
					ft := failText(remote.Error)
					if why := strings.TrimPrefix(ft, "获取失败："); why != ft {
						ft = why // 网络类失败：主文案已说「失败」，小字只留原因
					}
					ui.Text(c, ft).FontSize(11.5).TextColor(colTxt3).
						Tooltip(remote.Error).Margin(5, 0, 0)
					a.actButton(c, "重试", actNormal, false, "重新请求远程版本列表",
						func() { a.fetchRemote(kind, true) }).Margin(14, 0, 0)
					if remote.Hint != "" {
						// Hint 按内容自适应宽度（超 430px 才换行），不再通栏
						ui.Text(c, remote.Hint).FontSize(11.5).LineHeight(1.55).
							TextColor(colOrange).Background(colOrangeBg).
							Border(1, colOrangeLn).Radius(8).Padding(7, 12).
							TextAlign(ui.Center).MaxWidth(430).Margin(14, 0, 0)
					}
				})
			case remote != nil:
				if len(remote.Versions) == 0 {
					ui.Row(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Text(c, "无可用版本").FontSize(12.5).TextColor(colTxt3)
					})
				} else {
					// 搜索过滤：版本较多时提供搜索框，输入即筛（Java 27+ 个滚着找累）
					qe := s.remoteQE(kind)
					showSearch := len(remote.Versions) >= remoteSearchMin || qe.v != "" || qe.lts
					shown := filterRemoteVersions(remote.Versions, qe.v, qe.lts)
					ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
						if showSearch {
							a.remoteSearchBar(c, kind, qe)
						}
						if len(shown) == 0 {
							ui.Row(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(6).Children(func() {
								label := fmt.Sprintf("没有匹配「%s」的版本", strings.TrimSpace(qe.v))
								if strings.TrimSpace(qe.v) == "" {
									label = "没有 LTS 版本"
								}
								ui.Text(c, label).FontSize(12.5).TextColor(colTxt3)
								cl := ui.Text(c, "清除").FontSize(12.5).TextColor(colTeal).Cursor(ui.CursorPointer)
								if cl.Hovered() {
									cl.Underline()
								}
								cl.OnClick(func() { qe.v, qe.lts = "", false })
							})
							return
						}
						sc := ui.Scroll(c).FillWidth().Grow(1)
						sc.Children(func() {
							for i, rv := range shown {
								a.remoteRow(c, kind, rv, i == len(shown)-1)
							}
						})
					})
				}
			default:
				ui.Row(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					gl := ui.Text(c, "获取列表").FontSize(12.5).TextColor(colTeal).Cursor(ui.CursorPointer)
					if gl.Hovered() {
						gl.Underline()
					}
					gl.OnClick(func() { a.fetchRemote(kind, false) })
				})
			}
		})
}

func (a *App) remoteRow(c *ui.Context, kind string, rv RemoteVersion, last bool) {
	s := &a.st
	row := ui.Row(c).FillWidth().Height(38).Padding(0, 14, 0, 29).Gap(0).AlignItems(ui.Center).
		Transition(rowTransition)
	if !last {
		row = row.Border(1, colLine).BorderWidth(0, 0, 1, 0)
	}
	if row.Hovered() {
		row.Background(colHover)
	}
	row.Children(func() {
		// 版本列定宽 76（与旧版 grid 列宽一致），但长版本名（如 27.0.0-alpha.x）
		// 不折行也不省略：旧版 white-space: nowrap 会溢出列宽完整显示。
		ui.Text(c, rv.Version).FontSize(13).Font(fontMono).TextColor(colTxt1).
			Width(76).Shrink(0).NoWrap()
		// LTS 徽标紧贴日期左侧：整簇右对齐，日期右边界与各行保持一致
		ui.Row(c).Grow(1).Justify(ui.End).AlignItems(ui.Center).Gap(8).
			Margin(0, 16, 0, 0).Children(func() {
			if rv.LTS {
				ui.Text(c, "LTS").FontSize(10).FontWeight(600).TextColor(colTeal).
					Background(colTealBg).Radius(999).Padding(1, 6)
			}
			ui.Text(c, rv.Date).FontSize(11.5).TextColor(colTxt3).SingleLine()
		})
		ui.Row(c).Width(92).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			if rv.Installed {
				// 已安装：灰色实心胶囊（不可点）
				ui.Row(c).Width(80).Height(24).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
					Gap(4).Background(colBadgeGray).Children(func() {
					ui.Box(c).Size(10, 10).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
						col := colTxtMute2
						poly(p, 1.6, col, false,
							[2]float32{r.X + 2.2, r.Y + 5.4}, [2]float32{r.X + 4.4, r.Y + 8.2}, [2]float32{r.X + 8.6, r.Y + 2.2})
					})
					ui.Text(c, "已安装").FontSize(12).FontWeight(500).TextColor(colTxtMute2)
				})
			} else if p := s.install[kind]; p != nil && dlRowMatches(p, rv.Version) {
				// 该行正在下载：按钮就地变进度，点击可打开底部下载中心
				a.dlProgress(c, p)
			} else if f := s.dlFail[kind]; f != nil && f.matches(rv.Version) {
				// 该行最近一次下载失败：就地驻留红底胶囊，点击重试
				a.dlFailPill(c, kind, rv.Version, f.detail)
			} else {
				a.dlButton(c, s.busy || s.install[kind] != nil, a.actingTip(),
					func() { a.onInstall(kind, rv.Version) })
			}
		})
	})
	hoverLift(row, row.Hovered())
}

// ---- 分区内小控件 ----

type actKind8 int

const (
	actNormal actKind8 = iota
	actDanger
)

// pill 小号胶囊徽标（.pill.ok / .pill.err）。
func pill(c *ui.Context, text string, fg, bg ui.Color) {
	ui.Text(c, text).FontSize(11).FontWeight(500).TextColor(fg).Background(bg).
		Radius(999).Padding(1, 8).Shrink(0)
}

// actButton 胶囊描边动作按钮（.act / .act.del）。禁用态保留描边按钮外形（浅描边+
// 灰字+普通光标）：一眼可辨识「是按钮只是不可点」，而不是像一行普通文字。
func (a *App) actButton(c *ui.Context, label string, k actKind8, disabled bool, tip string, onClick func()) ui.Element {
	fg := colAccent
	hoverFG, hoverBG, hoverBD := colAccent, colBG, colLine3
	if k == actDanger {
		fg = colDelRed
		hoverFG, hoverBG, hoverBD = colRed, colDangerSoft, colDangerLn
	}
	btn := ui.Row(c).Height(26).Padding(0, 14).Radius(999).AlignItems(ui.Center)
	hover := false
	if disabled {
		btn = btn.Cursor(ui.CursorDefault).Background(colCard).Border(1, colLine)
	} else {
		btn = btn.Cursor(ui.CursorPointer).Background(colCard).Border(1, colLine2).TextColor(fg)
		hover = btn.Hovered()
		if hover {
			btn.Background(hoverBG).BorderColor(hoverBD)
		}
	}
	if tip != "" {
		btn = btn.Tooltip(tip)
	}
	txCol := fg
	switch {
	case disabled:
		txCol = colBtnGhostDis
	case hover:
		txCol = hoverFG
	}
	btn.Children(func() { ui.Text(c, label).FontSize(12.5).TextColor(txCol) })
	btn.OnClick(func() {
		if !disabled {
			onClick()
		}
	})
	if disabled {
		return btn // 禁用态不播按压缩放：按下不许有「可点」的反馈
	}
	return pressScale(btn, btn.Pressed())
}

// spinActButton 动作按钮的「进行中」替身：与 actButton 同几何（26px 描边胶囊），
// 内容换成居中的琥珀色小转圈。用于切换等就地反馈，宽度和原按钮基本一致不跳版。
func (a *App) spinActButton(c *ui.Context, tip string) ui.Element {
	btn := ui.Row(c).Height(26).MinWidth(54).Radius(999).Border(1, colWarnLn).
		Background(colCard).Justify(ui.Center).AlignItems(ui.Center).
		Tooltip(tip).Label(tip)
	btn.Children(func() { ui.Spinner(c).FontSize(11).TextColor(colAmber) })
	return btn
}

// arcButton 安装压缩包定位按钮（.act.arc，32px 图标钮）。
func (a *App) arcButton(c *ui.Context, archive string, onClick func()) ui.Element {
	btn := ui.Box(c).Width(32).Height(26).Radius(999).Border(1, colLine2).
		Cursor(ui.CursorPointer).Tooltip("定位安装压缩包：" + archive)
	fg := colTxt3
	bd := colLine2
	bg := ui.Color{}
	if btn.Hovered() {
		fg = colAmber
		bd = colWarnLn
		bg = colWarnSoft
		btn.Background(bg)
	}
	btn.BorderColor(bd)
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		x, y := r.X+r.W/2-6, r.Y+r.H/2-6
		p.Stroke(ui.Rect{X: x + 2.5, Y: y + 1.4, W: 6.9, H: 8.7}, fg, 1.2, 1.1)
		poly(p, 1.1, fg, false,
			[2]float32{x + 6.6, y + 1.4}, [2]float32{x + 9.4, y + 4.1}, [2]float32{x + 6.6, y + 4.1})
		p.Line(x+5.3, y+5.1, x+6.7, y+5.1, 1.1, fg)
		p.Line(x+5.3, y+6.6, x+6.7, y+6.6, 1.1, fg)
		p.Line(x+5.3, y+8.1, x+6.7, y+8.1, 1.1, fg)
	})
	btn.OnClick(onClick)
	return btn
}

// dlButton 远程列表「下载」钮：浅绿描边胶囊 + 箭头；禁用去按钮化。
func (a *App) dlButton(c *ui.Context, disabled bool, tip string, onClick func()) ui.Element {
	btn := ui.Row(c).Width(80).Height(24).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
		Gap(4).Cursor(ui.CursorPointer)
	fg := colGreen
	if disabled {
		btn = btn.Tooltip(boolText(tip != "", tip, "下载"))
		btn.Children(func() {
			a.dlIconSmall(c, colBtnGhostDis)
			ui.Text(c, "下载").FontSize(12).TextColor(colBtnGhostDis)
		})
		btn.OnClick(func() {})
		return pressScale(btn, btn.Pressed())
	}
	btn.Background(colTint).Border(1, colAccent.Alpha(0.38))
	if btn.Hovered() {
		btn.Gradient(gradBrand[0], gradBrand[1], 135).BorderColor(ui.Color{})
		btn.Shadow(0, 3, 10, 0, colShadowBrand)
		fg = colOnAccent
	}
	if tip != "" {
		btn = btn.Tooltip(tip)
	}
	fgD := fg
	btn.Children(func() {
		a.dlIconSmall(c, fgD)
		ui.Text(c, "下载").FontSize(12).FontWeight(500).TextColor(fgD)
	})
	btn.OnClick(onClick)
	rippleFx(btn, &a.st, fgD)
	return pressScale(btn, btn.Pressed())
}

func (a *App) dlIconSmall(c *ui.Context, col ui.Color) {
	ui.Box(c).Size(10, 10).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		x, y := r.X, r.Y
		p.Line(x+5, y+1, x+5, y+7, 1.4, col)
		poly(p, 1.4, col, false,
			[2]float32{x + 2.6, y + 4.6}, [2]float32{x + 5, y + 7}, [2]float32{x + 7.4, y + 4.6})
		p.Line(x+1.5, y+9.5, x+9.5, y+9.5, 1.4, col)
	})
}

// dlProgress 行内下载进度胶囊：与「下载」钮同尺寸，按百分比填充并显示进度/阶段；
// 悬停时整颗变成「✕ 取消」，点击直接中断任务并清理临时文件（与下载中心 ✕ 同一入口）。
func (a *App) dlProgress(c *ui.Context, p *ProgressEvent) ui.Element {
	s := &a.st
	kind := p.Kind
	pct := p.Percent
	if pct < 0 {
		pct = 0
	}
	phase := phaseCN[p.Phase]
	if phase == "" {
		phase = p.Phase
	}
	if phase == "" {
		phase = "···"
	}
	// 下载阶段显示百分比（等宽数字，跳动时不抖宽）；其余阶段显示阶段名，避免 100% 看着像卡死
	down := p.Phase == "download" && p.Percent >= 0
	if down {
		phase = fmt.Sprintf("%.0f%%", p.Percent)
	}

	cancelling := s.cancelling[kind]
	btn := ui.Row(c).Width(80).Height(24).Radius(999).Gap(4).Justify(ui.Center).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).
		Tooltip(phaseTip(p) + boolText(cancelling, "：正在取消…", "（悬停可取消下载）"))
	hover := btn.Hovered() && !cancelling
	switch {
	case cancelling:
		btn.Background(colTint).Border(1, colAccent.Alpha(0.28))
		btn.Children(func() {
			ui.Text(c, "取消中…").FontSize(11.5).FontWeight(500).TextColor(colAccent)
		})
	case hover:
		btn.Background(colDangerSoft).Border(1, colDangerLn)
		btn.Children(func() {
			xIconSmall(c, colRed)
			ui.Text(c, "取消").FontSize(12).FontWeight(500).TextColor(colRed)
		})
	default:
		btn.Background(colTint).Border(1, colAccent.Alpha(0.38))
		// 填充用 Draw 直接画在按钮自身的矩形上（回调收到的 r 与背景/描边同源，
		// 任何缩放级别都严格重合）；绝对定位子盒的固定 Height 在系统 DPI 缩放下
		// 会与父元素对不齐，探出胶囊外，故弃用。圆角取高度一半 = 胶囊形。
		flow := float32(0)
		if !down {
			flow = btn.Loop("flow", flowPeriod, ui.Bounce(ui.EaseInOut))
		}
		btn.Draw(func(pt *ui.Painter, r ui.Rect) {
			round := r.H / 2
			if down {
				// 最小填充宽度 = 一个整圆（胶囊高度）：更窄的圆角矩形会退化出
				// 直角边，1%~2% 时上下两角探出胶囊左端的半圆弧外。
				w := r.W * float32(pct) / 100
				if w < r.H {
					w = r.H
				}
				pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, colAccent.Alpha(0.26), round)
				return
			}
			band := r.W / 3
			pt.Fill(ui.Rect{X: r.X + (r.W-band)*flow, Y: r.Y, W: band, H: r.H},
				colAccent.Alpha(0.18), round)
		})
		btn.Children(func() {
			tx := ui.Text(c, phase).FontSize(12).FontWeight(500).TextColor(colAccent)
			if down {
				tx.Font(fontMono)
			}
		})
	}
	btn.OnClick(func() {
		if cancelling {
			return
		}
		if hover {
			a.onCancelInstall(kind)
			return
		}
		// 键盘等无悬停的触发路径：退回展开下载中心
		s.dlOpen, s.cfOpen = true, false
	})
	return pressScale(btn, btn.Pressed())
}

// dlFailPill 行内下载失败胶囊：与「下载」钮同尺寸，红底红字（与「目录缺失」同
// 一警示色系），悬停看完整报错，点击立即重试该版本下载。
func (a *App) dlFailPill(c *ui.Context, kind, version, detail string) ui.Element {
	btn := ui.Row(c).Width(80).Height(24).Radius(999).Gap(4).Justify(ui.Center).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Background(colRedBg).
		Tooltip("下载失败：" + detail + "\n点击重试")
	if btn.Hovered() {
		btn.Background(colDangerHover)
	}
	btn.Children(func() {
		xIconSmall(c, colRed)
		ui.Text(c, "下载失败").FontSize(11).FontWeight(500).TextColor(colRed)
	})
	btn.OnClick(func() { a.onInstall(kind, version) })
	return pressScale(btn, btn.Pressed())
}

// xIconSmall 10px 的 ✕（行内取消前缀图标）。
func xIconSmall(c *ui.Context, col ui.Color) {
	ui.Box(c).Size(9, 9).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		poly(p, 1.4, col, false, [2]float32{r.X + 1.2, r.Y + 1.2}, [2]float32{r.X + 7.8, r.Y + 7.8})
		poly(p, 1.4, col, false, [2]float32{r.X + 7.8, r.Y + 1.2}, [2]float32{r.X + 1.2, r.Y + 7.8})
	})
}

// normVersion 版本号归一化（容忍 v 前缀、首尾空白与大小写差异）。
func normVersion(v string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(v)), "v")
}

// sameVersion 比较下载目标版本与列表行版本（容忍 v 前缀与大小写差异）。
func sameVersion(a, b string) bool {
	return normVersion(a) == normVersion(b)
}

// dlRowMatches 判断下载事件是否属于某远程列表行。除等值外还容忍 Java 的
// 「大版本行」：列表行是 21，解析完成后的事件携带完整版本 21.0.6，
// 仅当事件版本以「行版本 + .」开头才认（避免 21 误配 210.x）。
func dlRowMatches(p *ProgressEvent, rowVersion string) bool {
	a, b := normVersion(p.Version), normVersion(rowVersion)
	return a == b || strings.HasPrefix(a, b+".")
}

// miniButton 卡头小胶囊钮（.mini：添加=青绿 扫描=中性灰），禁用半透明。
func (a *App) miniButton(c *ui.Context, label string, fg ui.Color, disabled bool, tip string, onClick func()) ui.Element {
	btn := ui.Row(c).Height(24).Padding(0, 12).Radius(999).AlignItems(ui.Center).
		Background(colCard).Border(1, colLine2).Cursor(ui.CursorPointer)
	if disabled {
		btn.Opacity(0.5)
	} else if btn.Hovered() {
		btn.Background(colBG)
	}
	if tip != "" {
		btn = btn.Tooltip(tip)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(12).TextColor(fg) })
	btn.OnClick(func() {
		if !disabled {
			onClick()
		}
	})
	if !disabled {
		rippleFx(btn, &a.st, fg)
	}
	return pressScale(btn, btn.Pressed())
}

// chevron 折叠箭头钮（收起时指向右）；name 作无障碍标签前缀。
func (a *App) chevron(c *ui.Context, name string, open bool, onToggle func()) {
	btn := ui.Box(c).Size(22, 22).Radius(6).Cursor(ui.CursorPointer).
		Label(name + boolText(open, "：收起", "：展开")).
		Tooltip(boolText(open, "收起", "展开"))
	fg := colTxt3
	if btn.Hovered() {
		btn.Background(colHover)
		fg = colTxt1
	}
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		x, y := r.X+r.W/2-5, r.Y+r.H/2-5
		if open {
			poly(p, 1.4, fg, false,
				[2]float32{x + 1.5, y + 3.5}, [2]float32{x + 5, y + 7}, [2]float32{x + 8.5, y + 3.5})
		} else {
			poly(p, 1.4, fg, false,
				[2]float32{x + 3.5, y + 1.5}, [2]float32{x + 7, y + 5}, [2]float32{x + 3.5, y + 8.5})
		}
	})
	btn.OnClick(onToggle)
}

// refreshIbtn 刷新图标钮（.ibtn 24px），加载中图标保持常亮提示忙。
func (a *App) refreshIbtn(c *ui.Context, spin, disabled bool, tip string, onClick func()) {
	btn := ui.Box(c).Size(24, 24).Radius(6).Cursor(ui.CursorPointer)
	if disabled {
		btn.Opacity(0.35)
	} else if btn.Hovered() {
		btn.Background(colHover)
	}
	if tip != "" {
		btn = btn.Tooltip(tip)
	}
	fg := colTxt2
	if btn.Hovered() {
		fg = colTxt1
	}
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		// 顺时针单箭头循环 ⟳（Material refresh 语义）：约 288° 开口圆弧 +
		// 端点切向填充三角箭头；缺口朝右上，箭头指向缺口即「重新拉取」
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		const arcR = float32(5)
		const arcTo = 0.8 // 圆弧保留的比例（float64，供 math 函数使用）
		var pa ui.Path
		pa.Circle(cx, cy, arcR).Trim(0, float32(arcTo))
		p.StrokePath(&pa, 1.4, fg)
		a := arcTo * 2 * math.Pi
		ex, ey := cx+arcR*float32(math.Cos(a)), cy+arcR*float32(math.Sin(a))
		dx, dy := -float32(math.Sin(a)), float32(math.Cos(a)) // 顺时针切向
		var tri ui.Path
		tri.MoveTo(ex+dx*3.4, ey+dy*3.4).
			LineTo(ex-dx*0.6-dy*2.3, ey-dy*0.6+dx*2.3).
			LineTo(ex-dx*0.6+dy*2.3, ey-dy*0.6-dx*2.3).
			Close()
		p.FillPath(&tri, fg)
	})
	btn.OnClick(func() {
		if !disabled {
			onClick()
		}
	})
}

// primaryButton 森绿渐变主按钮（.primary）。
func (a *App) primaryButton(c *ui.Context, label string, disabled bool, tip string, onClick func()) ui.Element {
	btn := ui.Row(c).Height(34).Padding(0, 22).Radius(999).AlignItems(ui.Center).
		Gradient(gradBrand[0], gradBrand[1], 135).
		Shadow(0, 3, 10, 0, colShadowBrand).Cursor(ui.CursorPointer)
	if disabled {
		btn.Opacity(0.5)
	}
	if btn.Hovered() && !disabled {
		btn.Shadow(0, 6, 18, 0, colShadowHover)
	}
	if tip != "" {
		btn = btn.Tooltip(tip)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(13).TextColor(colOnAccent) })
	btn.OnClick(func() {
		if !disabled {
			onClick()
		}
	})
	return pressScale(btn, btn.Pressed())
}

// ghostButtonSized 30px 高的 ghost 按钮（空态「重新扫描」等）。
func (a *App) ghostButtonSized(c *ui.Context, label string, disabled bool, tip string, onClick func()) ui.Element {
	btn := ui.Row(c).Height(30).Padding(0, 16).Radius(999).AlignItems(ui.Center).
		Background(colCard).Border(1, colLine2).Cursor(ui.CursorPointer)
	if disabled {
		btn.Opacity(0.5)
	} else if btn.Hovered() {
		btn.Background(colHover)
	}
	if tip != "" {
		btn = btn.Tooltip(tip)
	}
	fg := colTxt1
	if disabled {
		fg = colBtnGhostDis
	}
	btn.Children(func() { ui.Text(c, label).FontSize(13).TextColor(fg) })
	btn.OnClick(func() {
		if !disabled {
			onClick()
		}
	})
	return pressScale(btn, btn.Pressed())
}

// ---- 共用小工具 ----

// actingTip 按钮禁用原因提示（对应旧版 actingTip）。
func (a *App) actingTip() string {
	for _, k := range kinds {
		if a.st.install[k] != nil {
			return "该分区下载任务进行中…"
		}
	}
	if a.st.busy {
		return "其他操作进行中…"
	}
	return ""
}

func boolText(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

func fmtOrigin(o string) string {
	switch o {
	case "download":
		return "自下载"
	case "path":
		return "来自 PATH"
	}
	return "外部引用"
}
