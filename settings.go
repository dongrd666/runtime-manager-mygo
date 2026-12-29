package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// settingsPath settings.json 与 exe 同目录（runtimes.json 旁），存用户自定义配置。
func settingsPath() string { return filepath.Join(ExeDir, "settings.json") }

// DirRec 单个目录配置组的记录：只记本程序改过什么（含覆盖前的旧值），
// 便于「恢复默认」时精确回滚，绝不误删用户自己配置的条目。
type DirRec struct {
	Value   string `json:"value,omitempty"`   // 本程序写入的目录（空=未配置）
	PrevEnv string `json:"prevEnv,omitempty"` // 首次写入前用户环境变量的旧值（还原用）
	InPath  bool   `json:"inPath,omitempty"`  // 该目录的 PATH 条目是否由本程序追加
}

// Settings 用户自定义设置。Dirs 以配置组 ID（如 npm-prefix）为键。
type Settings struct {
	Dirs map[string]*DirRec `json:"dirs,omitempty"`

	// TakeoverOff 用户已在 ⚙ 菜单显式选择「恢复原环境」：一切自动接管
	// （启动/安装后/切换前）均不再介入，直到点「恢复自动接管」。
	TakeoverOff bool `json:"takeoverOff,omitempty"`

	// Theme 外观主题设置：空=跟随系统（默认）| "light" | "dark"。
	// 启动在 App.Run 前生效（见 initThemeStartup），运行期即点即换。
	Theme string `json:"theme,omitempty"`

	// V59Auto 一次性迁移标记：V59 起接管全面自动化，旧版「恢复原环境」
	// 留下的 TakeoverOff 复位一次（此后该开关仅由 ⚙ 菜单控制）。
	V59Auto bool `json:"v59AutoTakeover,omitempty"`

	// 旧版（V34 前）npm 专用字段：仅用于读取与迁移，保存后消失。
	NpmPrefix       string `json:"npmPrefix,omitempty"`
	NpmPrefixPrev   string `json:"npmPrefixPrevEnv,omitempty"`
	NpmPrefixInPath bool   `json:"npmPrefixInPath,omitempty"`
	NpmCache        string `json:"npmCache,omitempty"`
	NpmCachePrev    string `json:"npmCachePrevEnv,omitempty"`
}

// migrate 旧字段升级（幂等；调用方持有独占使用）：npm 旧字段迁入 Dirs；
// V59 起复位一次旧版遗留的 TakeoverOff。
func (s *Settings) migrate() {
	if s.Dirs == nil {
		s.Dirs = map[string]*DirRec{}
	}
	if !s.V59Auto {
		if s.TakeoverOff {
			logf("V59 迁移：接管已全面自动化，复位旧版遗留的「不再自动接管」开关")
		}
		s.TakeoverOff, s.V59Auto = false, true
	}
	if s.NpmPrefix != "" {
		if _, ok := s.Dirs["npm-prefix"]; !ok {
			s.Dirs["npm-prefix"] = &DirRec{Value: s.NpmPrefix, PrevEnv: s.NpmPrefixPrev, InPath: s.NpmPrefixInPath}
		}
		s.NpmPrefix, s.NpmPrefixPrev, s.NpmPrefixInPath = "", "", false
	}
	if s.NpmCache != "" {
		if _, ok := s.Dirs["npm-cache"]; !ok {
			s.Dirs["npm-cache"] = &DirRec{Value: s.NpmCache, PrevEnv: s.NpmCachePrev}
		}
		s.NpmCache, s.NpmCachePrev = "", ""
	}
}

// LoadSettings 读 settings.json；文件不存在或损坏时返回空设置（只读场景容错）。
func LoadSettings() *Settings {
	s := &Settings{}
	b, err := os.ReadFile(settingsPath())
	if err != nil {
		if !os.IsNotExist(err) {
			logf("settings.json 读取失败: %v", err)
		}
		return s
	}
	if err := json.Unmarshal(stripBOM(b), s); err != nil {
		logf("settings.json 解析失败: %v", err)
		return &Settings{}
	}
	s.migrate()
	return s
}

// dir 取某组的记录，不存在则新建（用于写入路径）。
func (s *Settings) dir(id string) *DirRec {
	if s.Dirs == nil {
		s.Dirs = map[string]*DirRec{}
	}
	r, ok := s.Dirs[id]
	if !ok {
		r = &DirRec{}
		s.Dirs[id] = r
	}
	return r
}

// getDir 取某组的记录；未配置过返回 nil（只读场景）。
func (s *Settings) getDir(id string) *DirRec { return s.Dirs[id] }

// dirValue 某组当前配置的目录，未配置返回空串。
func (s *Settings) dirValue(id string) string {
	if r := s.getDir(id); r != nil {
		return r.Value
	}
	return ""
}

// Save 原子写回 settings.json（先写临时文件再改名，避免半截配置）。
func (s *Settings) Save() error {
	s.migrate()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := settingsPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", tmp, err)
	}
	if err := os.Rename(tmp, settingsPath()); err != nil {
		return fmt.Errorf("替换 settings.json 失败: %w", err)
	}
	return nil
}
