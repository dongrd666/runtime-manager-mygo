package main

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// 本文件是旧版「全局微动效」（ripple.js / style.css 关键帧）的原生实现。
// 即时模式渲染没有可注入的常驻 DOM 节点：水波纹用 Pressed 上升沿计数，
// AnimateWith 每次按压播放一段 0→1 进度；绘制用 Painter.Clip 裁进元素圆角，
// 播完即停，静默态零开销。

// rippleDur 对齐旧版 .rm-rip：.5s ease-out。
const rippleDur = 500 * time.Millisecond

// rippleFx 给按钮叠加 Material 式按压波纹：按压起始帧记录按压点，
// 在胶囊形裁剪内以前景色 16% 透明度的圆从按压点扩散覆盖对角线并淡出。
// 重复按压会重新开始；播完（含静默/首帧）不绘制任何东西。
func rippleFx(e ui.Element, s *uiState, fg ui.Color) {
	id := e.ID()
	pressed := e.Pressed()
	if pressed && !s.ripDown[id] {
		// AnimateWith 对全新 key 会直接落在目标值（首轮不播）：首次按压前把进度
		// 拨到 0，保证第一次也从 0 播到 1；后续按压 key 已就绪，目标 +1 自然续播
		if s.ripSeq[id] == 0 {
			e.Jump("ripple", 0)
		}
		s.ripSeq[id]++
		if x, y, ok := e.PointerPosition(); ok {
			// PointerPosition 是元素内坐标；Draw 的 r 是窗口绝对矩形，
			// 存前先换算到同一坐标系
			wx, wy := e.LocalToWindow(x, y)
			s.ripOrg[id] = [2]float32{wx, wy}
		} else {
			s.ripOrg[id] = [2]float32{-1, -1} // 键盘触发等无按压点：从中心扩散
		}
	}
	s.ripDown[id] = pressed
	seq := float32(s.ripSeq[id])
	if seq == 0 {
		return
	}
	v := e.AnimateWith("ripple", seq, rippleDur, ui.EaseOut)
	p := v - seq + 1 // 每次按压内 0→1；静止时恒为 1，不绘制
	if p <= 0 || p >= 1 {
		return
	}
	org := s.ripOrg[id]
	e.Draw(func(pt *ui.Painter, r ui.Rect) {
		cx, cy := org[0], org[1]
		if cx < 0 {
			cx, cy = r.X+r.W/2, r.Y+r.H/2
		}
		rr := 1.1 * max(r.W, r.H) * p // 旧版 size=max(w,h)×2.2：保证盖满对角线
		pt.Clip(r, r.H/2, func() {
			pt.Fill(ui.Rect{X: cx - rr, Y: cy - rr, W: rr * 2, H: rr * 2}, fg.Alpha(0.16*(1-p)), rr)
		})
	})
}

// enterFx 弹层入场进度（返回 1=静默可见）：打开计数 seq 每 +1，进度从 0 走到 1。
// 弹层挂在 Overlay 层里，其父容器正是打开那一帧才创建的，ElementTransition
// 的 Enter（要求父在上一帧已显示）不保证触发，故用序号显式驱动，确保能播。
func enterFx(e ui.Element, key string, seq int, duration time.Duration) float32 {
	if seq <= 0 {
		return 1
	}
	v := e.AnimateWith(key, float32(seq), duration, ui.EaseOut)
	return min(max(v-float32(seq)+1, 0), 1)
}

// enterFxStart 在弹层打开的首帧把入场进度拨到起点：AnimateWith 对全新节点
// 首次观察会直接落在目标值（不播），先 Jump 才能保证从 0 起播。
func enterFxStart(e ui.Element, key string, just *bool, seq int) {
	if *just {
		e.Jump(key, float32(seq-1))
		*just = false
	}
}
