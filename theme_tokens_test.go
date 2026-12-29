package main

// 令牌完整性测试：lightTokens 里每一个非零颜色字段，darkTokens 对应字段必须也是非零值。
// 防止新增令牌时只配了浅色漏了深色（深色下会渲染成透明/黑色漏项）。

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTokensDarkComplete(t *testing.T) {
	lt, dt := reflect.ValueOf(lightTokens), reflect.ValueOf(darkTokens)
	typ := lt.Type()
	colType := reflect.TypeOf(ui.Color{})
	for i := 0; i < typ.NumField(); i++ {
		lf, df := lt.Field(i), dt.Field(i)
		if lf.IsZero() {
			continue // 浅色本就是零值（透明占位）的字段不作要求
		}
		if lf.Type() == colType && df.IsZero() {
			t.Errorf("令牌 %s 深色缺失（浅色非零而深色为零值）", typ.Field(i).Name)
		}
		if lf.Kind() == reflect.Array && df.IsZero() {
			t.Errorf("令牌 %s 深色缺失（数组整体为零值）", typ.Field(i).Name)
		}
	}
}

func TestApplyTokensRoundTrip(t *testing.T) {
	// 切深色再切回浅色后，全局变量必须逐字节还原，保证来回切换不漂移。
	type snapshot struct {
		bg, txt1, accent, onAccent ui.Color
		grad                       [2]ui.Color
	}
	snap := func() snapshot {
		return snapshot{colBG, colTxt1, colAccent, colOnAccent, gradBrand}
	}
	before := snap()
	applyTokens(darkTokens)
	if colBG == before.bg {
		t.Fatal("applyTokens(darkTokens) 后 colBG 未变化")
	}
	applyTokens(lightTokens)
	if snap() != before {
		t.Errorf("切回浅色后全局变量与初始值不一致: %+v != %+v", snap(), before)
	}
}
