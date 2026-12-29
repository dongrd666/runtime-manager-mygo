package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// 目录配置卡片（1:1 对应旧版 ToolDirsCard.vue）：
// 折叠卡 + 原地展开；每行「标签 + 当前路径」，主控为用户级环境变量（见 npmconfig.go）。

// dirEdit 输入框绑定值（TextInput 需要可寻址的 *string）。
type dirEdit struct{ v string }

// dirMeta 组 ID → 展示元数据（sub 为批量配置生成的子目录名）。
type dirMeta struct {
	label string
	ph    string
	sub   string
	note  string
}

var dirsMeta = map[string]dirMeta{
	"npm-prefix":  {label: "npm 全局目录（prefix）", ph: `如 D:\dev\npm-global`, sub: "npm-global"},
	"npm-cache":   {label: "npm 缓存目录（cache）", ph: `如 D:\dev\npm-cache`, sub: "npm-cache"},
	"pnpm-home":   {label: "pnpm 全局目录（PNPM_HOME）", ph: `如 D:\dev\pnpm`, sub: "pnpm-home"},
	"pnpm-store":  {label: "pnpm store 目录（store-dir）", ph: `如 D:\dev\pnpm-store`, sub: "pnpm-store"},
	"yarn-global": {label: "yarn 全局目录", ph: `如 D:\dev\yarn-global`, sub: "yarn-global", note: "仅 yarn 2+ 支持"},
	"yarn-cache":  {label: "yarn 缓存目录", ph: `如 D:\dev\yarn-cache`, sub: "yarn-cache"},
	"go-mod":      {label: "Go 模块目录（GOPATH）", ph: `如 D:\dev\go\gopath`, sub: "gopath"},
	"go-cache":    {label: "Go 构建缓存（GOCACHE）", ph: `如 D:\dev\go\gocache`, sub: "gocache"},
	"pip-cache":   {label: "pip 缓存目录（PIP_CACHE_DIR）", ph: `如 D:\dev\pip-cache`, sub: "pip-cache"},
	"uv-cache":    {label: "uv 缓存目录（UV_CACHE_DIR）", ph: `如 D:\dev\uv-cache`, sub: "uv-cache"},
	"uv-python":   {label: "uv Python 安装目录（UV_PYTHON_INSTALL_DIR）", ph: `如 D:\dev\uv-python`, sub: "uv-python"},
	"cargo-home":  {label: "Cargo 目录（CARGO_HOME）", ph: `如 D:\dev\cargo-home`, sub: "cargo-home"},
}

func metaOf(id string) dirMeta {
	if m, ok := dirsMeta[id]; ok {
		return m
	}
	return dirMeta{label: id, sub: id}
}

// normalizePath 路径清洗：去掉粘贴常见的首尾引号与尾斜杠（盘符根 D:\ 保持根目录语义）。
var (
	reQuoteD  = regexp.MustCompile(`^"+|"+$`)
	reQuoteS  = regexp.MustCompile(`^'+|'+$`)
	reTailSep = regexp.MustCompile(`[\\/]+$`)
	reDrive   = regexp.MustCompile(`^[A-Za-z]:$`)
	reAbsOK   = regexp.MustCompile(`^[A-Za-z]:([\\/].*)?$`)
)

func normalizePath(raw string) string {
	s := reQuoteD.ReplaceAllString(strings.TrimSpace(raw), "")
	s = reQuoteS.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	s = reTailSep.ReplaceAllString(s, "")
	if reDrive.MatchString(s) && strings.ContainsAny(raw, `\/`) {
		s += `\` // "D:\" 是根目录，不能变成 "D:"
	}
	return s
}

// subPath 批量生成的子目录路径（根为盘符时也不会拼出双分隔符）。
func subPath(root, sub string) string {
	return reTailSep.ReplaceAllString(normalizePath(root), "") + "\\" + sub
}

// dirsGroupsOf 取某分区可见的组（按 only 前缀过滤）。
func dirsGroupsOf(all []DirGroupView, only []string) []DirGroupView {
	if all == nil {
		return nil
	}
	var out []DirGroupView
	for _, g := range all {
		for _, p := range only {
			if strings.HasPrefix(g.ID, p) {
				out = append(out, g)
				break
			}
		}
	}
	return out
}

// dirDirty 该行是否处于编辑未保存状态。
func (s *uiState) dirDirty(g DirGroupView) bool {
	in := ""
	if e := s.dirInputs[g.ID]; e != nil {
		in = e.v
	}
	return strings.TrimSpace(in) != strings.TrimSpace(s.dirSaved[g.ID])
}

// dirInput 取（必要时创建）某行的编辑绑定。
func (s *uiState) dirInput(id string) *dirEdit {
	if s.dirInputs[id] == nil {
		s.dirInputs[id] = &dirEdit{}
	}
	return s.dirInputs[id]
}

// ---- 动作（对应旧版 load/apply/cancel/reset/browse/applyAll） ----

// loadDirs 读取全部目录配置；keepDirty=true 时保留各行未保存的编辑。
// 完成时顺带复位 dirsBusy（applyAllDirs/resetDir 等都把收尾交给它）。
func (a *App) loadDirs(keepDirty bool) {
	a.async(func() {
		dirty := map[string]string{}
		if keepDirty {
			// 同步取未保存编辑的快照：必须先于读取新值收集完整，避免竞态漏抄
			a.uiDo(func() {
				for id, e := range a.st.dirInputs {
					if strings.TrimSpace(e.v) != strings.TrimSpace(a.st.dirSaved[id]) {
						dirty[id] = e.v
					}
				}
			})
		}
		view := a.GetDirSettings()
		a.uiSet(func() {
			a.st.dirs = view.Groups
			a.st.dirsBusy = false
			for _, g := range view.Groups {
				a.st.dirSaved[g.ID] = g.Effective
				a.st.dirInput(g.ID).v = g.Effective
			}
			for id, v := range dirty {
				a.st.dirInput(id).v = v
			}
		})
	})
}

// initQuickRoot 批量根预填：已有编辑值不覆盖，否则用程序所在盘的 dev 目录。
func (a *App) initQuickRoot() {
	if a.st.quickRoot == "" {
		a.st.quickRoot = defaultDirRoot()
	}
}

// dirFlash 行内瞬时反馈（4 秒自动消失）。
func (a *App) dirFlash(id string, ok bool, msg string) {
	a.uiSet(func() {
		a.st.dirFB[id] = dirFB{msg: msg, ok: ok, until: time.Now().Add(4 * time.Second)}
	})
	a.async(func() {
		time.Sleep(4200 * time.Millisecond)
		a.uiSet(func() {
			if fb, has := a.st.dirFB[id]; has && time.Now().After(fb.until) {
				delete(a.st.dirFB, id)
			}
		})
	})
}

// applyDir 应用某一行的目录设置（主线程入口）：取输入快照并清洗后交后台执行。
func (a *App) applyDir(kind, id string) {
	e := a.st.dirInput(id)
	dir := normalizePath(e.v)
	e.v = dir // 回写清洗结果，界面所见即所存
	if dir == "" {
		a.dirFlash(id, false, "请先填写目录路径")
		return
	}
	a.st.dirsBusy = true
	a.async(func() {
		a.applyDirVal(kind, id, dir, false)
		a.uiSet(func() { a.st.dirsBusy = false })
	})
}

// applyDirVal 纯后台应用一行目录设置（仅供工作协程调用）。
// quiet=true 时不写全局日志（供批量收尾逐条自行写）。
func (a *App) applyDirVal(kind, id, dir string, quiet bool) bool {
	err := a.SetDirSetting(id, dir)
	if err != "" {
		a.dirFlash(id, false, err)
		if !quiet {
			a.uiSet(func() { a.uilog("设置失败: "+err, "err", kind) })
		}
		return false
	}
	// 本地同步生效值/自定义标记（不整表重载，避免清掉其他行未保存的编辑）
	a.uiSet(func() {
		for i := range a.st.dirs {
			if a.st.dirs[i].ID == id {
				a.st.dirs[i].Configured = dir
				a.st.dirs[i].Effective = dir
			}
		}
		a.st.dirSaved[id] = dir
	})
	// 静默回查本行 PATH 生效状态：非管理员时后端写 PATH 失败不报错，只能实测呈现
	view := a.GetDirSettings()
	a.uiSet(func() {
		for _, x := range view.Groups {
			if x.ID == id {
				for i := range a.st.dirs {
					if a.st.dirs[i].ID == id {
						a.st.dirs[i].InPath = x.InPath
						a.st.dirs[i].NeedsPath = x.NeedsPath
						a.st.dirs[i].Source = x.Source
					}
				}
			}
		}
	})
	a.dirFlash(id, true, "已应用，之后打开的终端生效")
	if !quiet {
		a.uiSet(func() { a.uilog(fmt.Sprintf("%s 已设为 %s", metaOf(id).label, dir), "ok", kind) })
	}
	return true
}

// resetDir 恢复某行默认（只回滚本程序写入的内容）。
func (a *App) resetDir(kind, id string) {
	a.st.dirsBusy = true
	a.async(func() {
		err := a.ResetDirSetting(id)
		if err != "" {
			a.dirFlash(id, false, err)
			a.uiSet(func() {
				a.uilog("恢复默认失败: "+err, "err", kind)
				a.st.dirsBusy = false
			})
			return
		}
		a.uiSet(func() { a.uilog(metaOf(id).label+" 已恢复默认", "ok", kind) })
		a.loadDirs(true) // 重载全表并在完成时复位 dirsBusy
	})
}

// browseDir 浏览按钮：系统目录选择对话框回填输入框。
func (a *App) browseDir(id string) {
	a.async(func() {
		dir := pickDirectory("选择" + metaOf(id).label + "目录")
		if dir != "" {
			a.uiSet(func() { a.st.dirInput(id).v = dir })
		}
	})
}

// applyAllDirs 批量：按 <根>\<子目录> 生成并依次应用所有未自定义的行（主线程入口）。
func (a *App) applyAllDirs(kind string, only []string) {
	a.st.quickMsg = ""
	root := normalizePath(a.st.quickRoot)
	a.st.quickRoot = root
	if !reAbsOK.MatchString(root) {
		a.st.quickMsg, a.st.quickErr = `请输入绝对路径根，如 D:\dev 或 D:\`, true
		return
	}
	var rows []DirGroupView
	for _, g := range dirsGroupsOf(a.st.dirs, only) {
		if g.Configured == "" {
			rows = append(rows, g)
		}
	}
	if len(rows) == 0 {
		return
	}
	a.st.dirsBusy = true
	a.async(func() {
		okCnt := 0
		for i, g := range rows {
			dir := subPath(root, metaOf(g.ID).sub)
			a.uiSet(func() {
				a.st.quickMsg = fmt.Sprintf("正在应用 %d/%d：%s", i+1, len(rows), metaOf(g.ID).label)
				a.st.dirInput(g.ID).v = dir
			})
			if a.applyDirVal(kind, g.ID, dir, true) {
				okCnt++
				a.uiSet(func() { a.uilog(fmt.Sprintf("%s 已设为 %s", metaOf(g.ID).label, dir), "ok", kind) })
			}
		}
		fail := len(rows) - okCnt
		msg := fmt.Sprintf("完成：成功 %d 项", okCnt)
		if fail > 0 {
			msg += fmt.Sprintf("，失败 %d 项（详见各行提示与日志）", fail)
		}
		a.uiSet(func() { a.st.quickMsg, a.st.quickErr = msg, fail > 0 })
		a.loadDirs(true) // 重载全表并在完成时复位 dirsBusy
	})
}

// ---- 视图 ----

// toolDirsCard 目录配置折叠卡。kind 用于日志归属；only 决定组过滤。
func (a *App) toolDirsCard(c *ui.Context, kind string) ui.Element {
	s := &a.st
	only := kindMetas[kind].dirsOnly
	if len(only) == 0 {
		return ui.Element{}
	}
	// 首次挂载：读配置 + 预填批量根（对应旧版 onMounted）
	if s.dirs == nil {
		a.loadDirs(false)
		a.initQuickRoot()
	}
	groups := dirsGroupsOf(s.dirs, only)
	configured := 0
	for _, g := range groups {
		if g.Configured != "" {
			configured++
		}
	}
	badge := "尚未自定义"
	badgeFG := colTxt3
	if configured > 0 {
		badge, badgeFG = fmt.Sprintf("已自定义 %d 项", configured), colAccent
	}

	card := ui.Column(c).FillWidth().Clip().Shrink(0).
		Background(colCard).Border(1, colLine).Radius(12)
	card.Children(func() {
		// ---- 标题行（整行可点展开/收起） ----
		head := ui.Row(c).FillWidth().Padding(9, 14).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).
			Label("目录配置" + boolText(s.dirsOpen, "：收起", "：展开"))
		if head.Hovered() {
			head.Background(colHover)
		}
		head.Children(func() {
			ui.Box(c).Size(13, 13).Shrink(0).Draw(folderIcon(colTxt3))
			ui.Text(c, "目录配置").FontSize(13).FontWeight(600).TextColor(colTxt1).Shrink(0)
			ui.Text(c, "包管理 · 构建缓存").FontSize(11.5).TextColor(colTxt3).Grow(1).NoWrap().Ellipsis("…")
			bd := ui.Text(c, badge).FontSize(11).TextColor(badgeFG).Shrink(0)
			if configured > 0 {
				bd.FontWeight(500)
			}
			chev := ui.Box(c).Size(22, 22).Radius(6).Shrink(0).Cursor(ui.CursorPointer).
				Tooltip(boolText(s.dirsOpen, "收起", "展开"))
			fg := colTxt3
			if chev.Hovered() {
				chev.Background(colHover)
				fg = colTxt1
			}
			chev.Draw(chevIcon(s.dirsOpen, fg))
			chev.OnClick(func() {
				s.dirsOpen = !s.dirsOpen
				if s.dirsOpen {
					a.loadDirs(true)
				}
			})
		})
		head.OnClick(func() {
			s.dirsOpen = !s.dirsOpen
			if s.dirsOpen {
				a.loadDirs(true)
			}
		})

		if !s.dirsOpen {
			return
		}
		body := ui.Column(c).FillWidth().Padding(2, 14, 12).
			Border(1, colLine).BorderWidth(1, 0, 0, 0)
		body.Children(func() {
			if groups == nil {
				ui.Text(c, "正在读取当前配置…").FontSize(11).TextColor(colTxt3).Margin(10, 0, 0)
				return
			}
			// 两列网格（各格独立高度）；单项分区回退单列
			twoCol := len(groups) > 1
			inner := ui.Column(c).FillWidth().Padding(10, 0, 12).Gap(14)
			inner.Children(func() {
				for i := 0; i < len(groups); i += 2 {
					ui.Row(c).FillWidth().Gap(22).AlignItems(ui.Start).Children(func() {
						a.dirRow(c, kind, groups[i])
						if twoCol && i+1 < len(groups) {
							a.dirRow(c, kind, groups[i+1])
						} else if twoCol {
							ui.Box(c).Grow(1) // 占位保持左列半宽
						}
					})
				}
			})
			// ---- 批量：一键放到 <根>\<子目录> ----
			var pending []DirGroupView
			for _, g := range groups {
				if g.Configured == "" {
					pending = append(pending, g)
				}
			}
			rootOK := reAbsOK.MatchString(normalizePath(s.quickRoot))
			if len(pending) > 0 {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Margin(10, 0, 0).Padding(8, 10).
					Radius(9).Background(colBG).Children(func() {
					ui.Text(c, "一键放到").FontSize(11.5).FontWeight(500).TextColor(colTxt2).Shrink(0)
					qi := ui.TextInput(c.Key("dirin:__quick__"), &s.quickRoot).Placeholder(`根目录，如 D:\dev`).
						Grow(1).Height(26).FontSize(11.5).Font(fontMono).
						Disabled(s.dirsBusy)
					qi.OnSubmit(func() { a.applyAllDirs(kind, only) })
					a.quickPill(c, fmt.Sprintf("应用 %d 项", len(pending)),
						s.dirsBusy || !rootOK, `按 <根>\<子目录> 应用所有未自定义项`,
						func() { a.applyAllDirs(kind, only) })
				})
			}
			if rootOK && len(pending) > 0 {
				var prev []string
				for _, g := range pending {
					if len(prev) >= 2 {
						break
					}
					prev = append(prev, subPath(s.quickRoot, metaOf(g.ID).sub))
				}
				txt := "将生成 " + strings.Join(prev, "、")
				if len(pending) > len(prev) {
					txt += fmt.Sprintf(" 等 %d 项", len(pending))
				}
				ui.Text(c, txt).FontSize(10.5).Font(fontMono).TextColor(colTxt3).Margin(5, 2, 0)
			}
			if s.quickMsg != "" {
				fg := colTxt2
				if s.quickErr {
					fg = colRed
				}
				ui.Text(c, s.quickMsg).FontSize(11).TextColor(fg).Margin(6, 2, 0)
			}
		})
	})
	return card
}

// dirRow 目录配置一个条目：标签行 + 输入行（两列网格里各占一半）。
func (a *App) dirRow(c *ui.Context, kind string, g DirGroupView) {
	s := &a.st
	m := metaOf(g.ID)
	dirty := s.dirDirty(g)
	e := s.dirInput(g.ID)

	// 行内间距由 .dmeta 的下外边距（3px）提供，与旧版一致
	ui.Column(c).Grow(1).MinWidth(0).Children(func() {
		// 标签行：徽标紧贴标签左侧排布（不顶到行尾）；来源/警示小徽标统一为
		// 细描边胶囊 + 彩字（iOS 风），比整块彩底轻盈、比色点灰字直观
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Baseline).Margin(0, 0, 3).Children(func() {
			ui.Text(c, m.label).FontSize(12.5).FontWeight(500).TextColor(colTxt1).NoWrap().Ellipsis("…")
			if m.note != "" {
				outlineTag(c, colOrange, m.note)
			}
			// 生效来源标签：环境变量→青绿、.npmrc→琥珀、其他→灰
			if g.Source != "" {
				col := colTxt3
				switch {
				case strings.Contains(g.Source, "环境变量"):
					col = colTeal
				case strings.Contains(g.Source, "npmrc"):
					col = colAmber
				}
				outlineTag(c, col, g.Source)
			}
			if g.NeedsPath && g.Effective != "" && !g.InPath {
				outlineTag(c, colOrange, "未加入 PATH").
					Tooltip("目录变量已生效，但系统 PATH 中没有该目录（或其 \\bin 子目录）：终端里仍找不到对应命令。" +
						"以管理员身份重新打开本程序再点一次「应用」通常可自动补上，也可手动把该目录加入系统 PATH")
			}
		})
		// 输入行：整合式输入条——路径输入框与图标钮收进同一个圆角容器，
		// 「恢复/取消」降级为容器外的弱文字钮，消除过去三个控件并排的碎片感。
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			bar := ui.Row(c).Grow(1).MinWidth(0).Height(30).Radius(8).Gap(2).
				AlignItems(ui.Center).Padding(0, 3, 0, 10).Background(colSoftBG)
			bar.Children(func() {
				// TextInputBase = TextInput 去掉主题底色/描边/圆角/内边距的裸输入框：
				// 完整版 TextInput 的 styleFn 会在悬停/聚焦时强制画回主题白底描边，
				// 构建期覆盖无效，只有裸版能在输入条里真正做到透明。
				in := ui.TextInputBase(c.Key("dirin:"+g.ID), &e.v).Placeholder(m.ph).
					Grow(1).Height(28).FontSize(12).Font(fontMono).Disabled(s.dirsBusy)
				if dirty {
					bar.Background(colTint2).Border(1, colAccent)
				} else if in.Focused() {
					bar.Background(colCard).Border(1, colAccent)
				} else {
					if bar.Hovered() {
						bar.Background(colHover)
					}
				}
				in.OnSubmit(func() { a.applyDir(kind, g.ID) })
				// 图标钮：打开目录 / 浏览，与输入框同容器（悬停才有圆角底）
				if strings.TrimSpace(s.dirSaved[g.ID]) != "" {
					pico := ui.Box(c).Size(26, 26).Radius(6).Shrink(0).Cursor(ui.CursorPointer).
						Tooltip("在资源管理器中打开该目录")
					icoFG := colTxt3
					if s.dirsBusy {
						pico.Opacity(0.4)
					} else if pico.Hovered() {
						pico.Background(colSoft7)
						icoFG = colTxt1
					}
					pico.Draw(folderIconIn(12, icoFG))
					pico.OnClick(func() {
						if !s.dirsBusy {
							a.openPathClick(normalizePath(s.dirSaved[g.ID]), kind)
						}
					})
				}
				// 旧版 .pick：26px 透明钮 + 15px 粗体「⋯」文字字形
				pickBtn := ui.Row(c).Size(26, 26).Radius(6).Shrink(0).Justify(ui.Center).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip("浏览选择目录")
				pickFG := colTxt3
				if s.dirsBusy {
					pickBtn.Opacity(0.4)
				} else if pickBtn.Hovered() {
					pickBtn.Background(colSoft7)
					pickFG = colTxt1
				}
				pickBtn.Children(func() {
					ui.Text(c, "⋯").FontSize(15).FontWeight(700).TextColor(pickFG)
				})
				pickBtn.OnClick(func() {
					if !s.dirsBusy {
						a.browseDir(g.ID)
					}
				})
			})
			// 条外操作（同行右侧）：脏态「应用」主钮 +「取消」文字钮；已配置「恢复」文字钮
			switch {
			case dirty:
				a.tinyPill(c, "应用", true, s.dirsBusy, func() { a.applyDir(kind, g.ID) })
				a.textBtn(c, "取消", func() {
					e.v = s.dirSaved[g.ID]
					delete(s.dirFB, g.ID)
				})
			case g.Configured != "":
				a.textBtn(c, "恢复", func() { a.resetDir(kind, g.ID) }).
					Tooltip("删除本程序写入的环境变量并还原 PATH 条目")
			}
		})
		// 行内瞬时反馈
		if fb, has := s.dirFB[g.ID]; has && time.Now().Before(fb.until) {
			fg := colGreen
			if !fb.ok {
				fg = colRed
			}
			ui.Text(c, fb.msg).FontSize(11).TextColor(fg).Margin(4, 0, 0, 2)
		}
	})
}

// tinyPill 行内 26px 高小胶囊钮（.btn.primary / .btn.ghost）。
func (a *App) tinyPill(c *ui.Context, label string, primary, disabled bool, onClick func()) ui.Element {
	btn := ui.Row(c).Height(26).Padding(0, 12).Radius(999).AlignItems(ui.Center).Shrink(0).
		Cursor(ui.CursorPointer)
	fg := colTxt1
	if primary {
		btn.Background(colAccent)
		fg = colOnAccent
		if btn.Hovered() {
			btn.Background(colAccHover)
		}
	} else {
		btn.Background(colGhostBg)
		if btn.Hovered() {
			btn.Background(colGhostBgH)
		}
	}
	if disabled {
		btn.Opacity(0.45)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg) })
	btn.OnClick(func() {
		if !disabled {
			onClick()
		}
	})
	if !disabled {
		rippleFx(btn, &a.st, fg)
	}
	return btn
}

// outlineTag 细描边胶囊徽标（iOS 风 outline）：透明底 + 彩色细描边 + 彩色文字，
// 色彩编码状态——青绿=环境变量来源、琥珀=.npmrc、橙=警示、灰=中性。
// 有轮廓分隔，多个标签并排时不会被误读成项目符号列表。
func outlineTag(c *ui.Context, col ui.Color, label string) ui.Element {
	return ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(col).
		Border(1, col.Alpha(0.38)).Radius(999).Padding(1, 7).Shrink(0).NoWrap()
}

// textBtn 弱文字钮：无边框无底色（灰字，悬停加深 + 浅圆底），
// 用于目录行等高频表单区的次级操作，降低视觉权重。
func (a *App) textBtn(c *ui.Context, label string, onClick func()) ui.Element {
	btn := ui.Row(c).Height(26).Padding(0, 8).Radius(6).AlignItems(ui.Center).Shrink(0).
		Cursor(ui.CursorPointer)
	fg := colTxt3
	if btn.Hovered() {
		fg = colTxt1
		btn.Background(colHover)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg) })
	btn.OnClick(onClick)
	return btn
}

// quickPill 批量区「应用 N 项」主钮。
func (a *App) quickPill(c *ui.Context, label string, disabled bool, tip string, onClick func()) {
	btn := a.tinyPill(c, label, true, disabled, onClick)
	if tip != "" {
		btn.Tooltip(tip)
	}
}

// ---- 图标 ----

// folderIconIn 在容器中心按固定边长绘制文件夹线稿（图标钮内为 12px）。
func folderIconIn(size float32, col ui.Color) func(p *ui.Painter, r ui.Rect) {
	folder := folderIcon(col)
	return func(p *ui.Painter, r ui.Rect) {
		folder(p, ui.Rect{
			X: r.X + (r.W-size)/2,
			Y: r.Y + (r.H-size)/2,
			W: size,
			H: size,
		})
	}
}

// folderIcon 文件夹线稿（13px 视口，尺寸随容器缩放）。
func folderIcon(col ui.Color) func(p *ui.Painter, r ui.Rect) {
	return func(p *ui.Painter, r ui.Rect) {
		k := r.W / 13
		// 轮廓点序对应旧版 SVG path（含折角），RoundJoin 圆化各转角
		pts := [][2]float32{
			{1.5, 9.5}, {1.5, 3.5}, {3, 2}, {5.2, 2}, {6.3, 3.4},
			{10, 3.4}, {11.5, 5}, {11.5, 9.5}, {10, 11}, {3, 11},
		}
		shifted := make([][2]float32, len(pts))
		for i, q := range pts {
			shifted[i] = [2]float32{r.X + q[0]*k, r.Y + q[1]*k}
		}
		poly(p, 1.2*k, col, true, shifted...)
	}
}

// chevIcon 折叠箭头（展开=V，收起=>）。
func chevIcon(open bool, col ui.Color) func(p *ui.Painter, r ui.Rect) {
	return func(p *ui.Painter, r ui.Rect) {
		x, y := r.X+r.W/2-5, r.Y+r.H/2-5
		if open {
			poly(p, 1.4, col, false,
				[2]float32{x + 1.5, y + 3.5}, [2]float32{x + 5, y + 7}, [2]float32{x + 8.5, y + 3.5})
		} else {
			poly(p, 1.4, col, false,
				[2]float32{x + 3.5, y + 1.5}, [2]float32{x + 7, y + 5}, [2]float32{x + 3.5, y + 8.5})
		}
	}
}
