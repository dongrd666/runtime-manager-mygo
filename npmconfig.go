package main

// 包管理目录自定义（npm / pnpm / yarn）：以用户级环境变量为主控手段。
// 理由：npm 配置优先级为 命令行 > 环境变量 > 用户 .npmrc > 默认。若用户此前已通过
// 环境变量或 npm config(.npmrc) 设置过，只写 .npmrc 会被环境变量遮蔽；直接管理
// 环境变量则天然覆盖两者，且不依赖工具已安装。
//
// 各组生效机制说明：
//   - npm：NPM_CONFIG_PREFIX / NPM_CONFIG_CACHE 为 npm 官方支持的环境变量。
//   - pnpm：PNPM_HOME 是官方全局 bin 目录变量；store 目录认 npm_config_store_dir。
//   - yarn：YARN_CACHE_FOLDER 对 1.x 与 Berry 均生效；YARN_GLOBAL_FOLDER 仅 Berry（2+）支持，
//     yarn 1.x 无法用环境变量控制全局目录（界面已标注）。

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PickDir 打开系统目录选择对话框（供包管理目录设置使用）。返回空串=取消或失败。
func (a *App) PickDir(title string) string {
	return pickDirectory(title)
}

// DefaultDirRoot 界面「一键设置目录」的默认根（供前端绑定的薄包装）。
func (a *App) DefaultDirRoot() string { return defaultDirRoot() }

// defaultDirRoot 「一键设置目录」的默认根：exe 所在盘下的 dev 目录。
// 便携根在 D 盘就返回 D:\dev，避免把包管理目录默认写进系统盘。
func defaultDirRoot() string {
	root := filepath.VolumeName(ExeDir) // 如 "D:"；取不到时退回 C 盘
	if root == "" {
		root = "C:"
	}
	return root + `\dev`
}

// dirGroup 一个目录配置组的静态定义。
type dirGroup struct {
	ID         string   // 组 ID（settings.json 的键，前端渲染键）
	EnvWrite   string   // 写入用的规范环境变量名
	EnvRead    []string // 读取来源时尝试的变量名（大小写变体）
	NpmrcKey   string   // 用户 .npmrc 中对应的配置键（空=无此来源）
	NeedsPath  bool     // 应用时是否需保证目录在 Machine PATH 中
	PathSuffix string   // NeedsPath 时实际入 PATH 的子目录（如 \bin；空=目录本身）
	Sub        string   // <根>\<子目录> 布局中的默认子目录名（配置体检重建目录用，与前端 ToolDirsCard META.sub 一致）
}

// dirGroups 全部目录配置组（顺序即前端渲染顺序）。
var dirGroups = []dirGroup{
	{ID: "npm-prefix", EnvWrite: "NPM_CONFIG_PREFIX", EnvRead: []string{"NPM_CONFIG_PREFIX", "npm_config_prefix"}, NpmrcKey: "prefix", NeedsPath: true, Sub: "npm-global"},
	{ID: "npm-cache", EnvWrite: "NPM_CONFIG_CACHE", EnvRead: []string{"NPM_CONFIG_CACHE", "npm_config_cache"}, NpmrcKey: "cache", Sub: "npm-cache"},
	{ID: "pnpm-home", EnvWrite: "PNPM_HOME", EnvRead: []string{"PNPM_HOME"}, NeedsPath: true, Sub: "pnpm-home"},
	{ID: "pnpm-store", EnvWrite: "NPM_CONFIG_STORE_DIR", EnvRead: []string{"NPM_CONFIG_STORE_DIR", "npm_config_store_dir"}, NpmrcKey: "store-dir", Sub: "pnpm-store"},
	{ID: "yarn-global", EnvWrite: "YARN_GLOBAL_FOLDER", EnvRead: []string{"YARN_GLOBAL_FOLDER"}, NeedsPath: true, Sub: "yarn-global"},
	{ID: "yarn-cache", EnvWrite: "YARN_CACHE_FOLDER", EnvRead: []string{"YARN_CACHE_FOLDER"}, NpmrcKey: "cache-folder", Sub: "yarn-cache"},
	{ID: "go-mod", EnvWrite: "GOPATH", EnvRead: []string{"GOPATH"}, NeedsPath: true, PathSuffix: `\bin`, Sub: "gopath"},
	{ID: "go-cache", EnvWrite: "GOCACHE", EnvRead: []string{"GOCACHE"}, Sub: "gocache"},
	{ID: "pip-cache", EnvWrite: "PIP_CACHE_DIR", EnvRead: []string{"PIP_CACHE_DIR"}, Sub: "pip-cache"},
	{ID: "uv-cache", EnvWrite: "UV_CACHE_DIR", EnvRead: []string{"UV_CACHE_DIR"}, Sub: "uv-cache"},
	{ID: "uv-python", EnvWrite: "UV_PYTHON_INSTALL_DIR", EnvRead: []string{"UV_PYTHON_INSTALL_DIR"}, Sub: "uv-python"},
	{ID: "cargo-home", EnvWrite: "CARGO_HOME", EnvRead: []string{"CARGO_HOME"}, NeedsPath: true, PathSuffix: `\bin`, Sub: "cargo-home"},
}

// findDirGroup 按 ID 查组定义。
func findDirGroup(id string) *dirGroup {
	for i := range dirGroups {
		if dirGroups[i].ID == id {
			return &dirGroups[i]
		}
	}
	return nil
}

// DirGroupView 设置卡片一行的状态视图。
type DirGroupView struct {
	ID         string `json:"id"`         // 组 ID
	Configured string `json:"configured"` // 本程序已配置值（空=未配置）
	Effective  string `json:"effective"`  // 当前实际生效值（空=走工具默认）
	Source     string `json:"source"`     // 生效来源：用户环境变量 | 机器环境变量 | 用户 .npmrc | 默认
	NeedsPath  bool   `json:"needsPath"`  // 该目录是否需要位于 PATH 才有意义
	InPath     bool   `json:"inPath"`     // 其 PATH 条目当前是否真的存在于用户/机器 PATH
}

// DirSettingsView 设置卡片整体数据。
type DirSettingsView struct {
	Groups []DirGroupView `json:"groups"`
}

// lookupEnvRegAny 在指定范围按候选名依次查持久化环境变量。
func lookupEnvRegAny(scope string, names ...string) string {
	for _, n := range names {
		if v := getEnvReg(scope, n); v != "" {
			return v
		}
	}
	return ""
}

// npmrcValue 直接解析用户级 ~/.npmrc 中 key= 形式的值（不依赖 Node）。
func npmrcValue(key string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	f, err := os.Open(filepath.Join(home, ".npmrc"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), key) {
			return strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return ""
}

// validateNpmDir 校验目录：必须绝对路径、盘符存在、拒绝盘根与非法字符。
func validateNpmDir(dir string) error {
	dir = strings.TrimSpace(strings.Trim(dir, `"`))
	if dir == "" {
		return fmt.Errorf("目录不能为空")
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("必须是绝对路径: %s", dir)
	}
	if strings.ContainsAny(dir, `<>|?*`) {
		return fmt.Errorf("目录名含非法字符: %s", dir)
	}
	vol := filepath.VolumeName(dir)
	if vol == "" {
		return fmt.Errorf("无法识别盘符: %s", dir)
	}
	if _, err := os.Lstat(vol + `\`); err != nil {
		return fmt.Errorf("盘符不存在: %s", vol)
	}
	if filepath.Clean(dir) == filepath.Clean(vol+`\`) {
		return fmt.Errorf("不允许直接使用盘符根目录，请指定子目录（如 %s\\dev）", vol)
	}
	return nil
}

// pathListContains PATH 列表中是否含指定目录（大小写不敏感）。
func pathListContains(pathList, dir string) bool {
	want := strings.TrimRight(strings.TrimSpace(dir), `\`)
	for _, p := range strings.Split(pathList, ";") {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(p), `\`), want) {
			return true
		}
	}
	return false
}

// pathListRemove 从 PATH 列表移除指定目录。
func pathListRemove(pathList, dir string) string {
	want := strings.TrimRight(strings.TrimSpace(dir), `\`)
	var keep []string
	for _, p := range strings.Split(pathList, ";") {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(p), `\`), want) {
			continue
		}
		keep = append(keep, p)
	}
	return strings.Join(keep, ";")
}

// dirInPath 目录对应的 PATH 条目（含 \bin 后缀）是否存在于用户或机器 PATH。
// SetDirSetting 只写机器 PATH，但用户自己加到用户 PATH 同样算生效。
func dirInPath(g *dirGroup, dir string) bool {
	if dir == "" {
		return false
	}
	entry := strings.TrimRight(dir, `\`) + g.PathSuffix
	return pathListContains(getEnvReg("Machine", "Path"), entry) ||
		pathListContains(getEnvReg("User", "Path"), entry)
}

// dirViewOf 汇总某组的配置值与生效来源。
func dirViewOf(g *dirGroup, configured string) DirGroupView {
	v := DirGroupView{ID: g.ID, Configured: configured, NeedsPath: g.NeedsPath}
	if u := lookupEnvRegAny("User", g.EnvRead...); u != "" {
		v.Effective, v.Source = u, "用户环境变量"
		return v
	}
	if m := lookupEnvRegAny("Machine", g.EnvRead...); m != "" {
		v.Effective, v.Source = m, "机器环境变量"
		return v
	}
	if g.NpmrcKey != "" {
		if r := npmrcValue(g.NpmrcKey); r != "" {
			v.Effective, v.Source = r, "用户 .npmrc"
			return v
		}
	}
	v.Source = "未设置" // 界面上表示没有任何配置，走工具自带默认位置
	return v
}

// GetDirSettings 返回全部目录配置组的状态（供设置卡片展示）。
func (a *App) GetDirSettings() DirSettingsView {
	s := LoadSettings()
	view := DirSettingsView{Groups: make([]DirGroupView, 0, len(dirGroups))}
	for i := range dirGroups {
		g := &dirGroups[i]
		v := dirViewOf(g, s.dirValue(g.ID))
		// PATH 生效状态按「实际生效目录」判定：NeedsPath 组若目录不在 PATH，界面要提示
		v.InPath = v.NeedsPath && dirInPath(g, v.Effective)
		view.Groups = append(view.Groups, v)
	}
	return view
}

// SetDirSetting 应用某组目录配置（供前端绑定的薄包装）。返回空串=成功。
func (a *App) SetDirSetting(id, dir string) string {
	return applyDirSetting(id, dir)
}

// applyDirSetting 应用某组目录：校验 → 目录不存在则新建 → 记录旧值 → 写用户环境变量
// →（需要时）追加进 Machine PATH。只写环境变量，不改动 .npmrc 及任何已有文件
// （环境变量优先级高于 .npmrc，旧配置被覆盖但不删除）。返回空串=成功。
func applyDirSetting(id, dir string) string {
	g := findDirGroup(id)
	if g == nil {
		return "未知的配置项: " + id
	}
	dir = strings.TrimSpace(strings.Trim(dir, `"`))
	if err := validateNpmDir(dir); err != nil {
		return err.Error()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建目录失败: %w", err).Error()
	}
	s := LoadSettings()
	rec := s.dir(id)
	prevDir := rec.Value
	if prevDir == "" { // 首次由本程序写入才记录用户原值
		rec.PrevEnv = getEnvReg("User", g.EnvWrite)
	}
	if err := setEnvReg("User", g.EnvWrite, dir); err != nil {
		return err.Error()
	}
	rec.Value = dir
	if g.NeedsPath {
		// 需要进 PATH 的目录（npm 全局 bin / pnpm / GOPATH\bin / CARGO_HOME\bin）：
		// 改址时必须把旧条目摘掉再追加新条目，否则 PATH 会一直指向旧目录、新目录反而进不去。
		pathEntry := dir + g.PathSuffix
		// 读到的 PATH 为空时必须拒绝写回：否则 newPath 只剩这一条，等于把系统 PATH 覆没
		cur, pathErr := getEnvRegErr("Machine", "Path")
		switch {
		case pathErr != nil:
			logf("读取系统 PATH 失败，本次不改动 PATH（%s 需手动添加）: %v", pathEntry, pathErr)
		case len(splitPathList(cur)) == 0:
			logf("系统 PATH 读出来为空（异常），拒绝写回单条 PATH，%s 需手动添加", pathEntry)
		default:
			newPath := cur
			if rec.InPath && prevDir != "" && !samePath(prevDir, dir) {
				newPath = pathListRemove(newPath, prevDir+g.PathSuffix) // 只摘本程序追加过的那条
			}
			if !pathListContains(newPath, pathEntry) {
				newPath = strings.TrimRight(newPath, ";") + ";" + pathEntry
			}
			if newPath != cur {
				if err := setEnvReg("Machine", "Path", newPath); err != nil {
					logf("目录 %s 写入系统 PATH 失败（需管理员权限，可手动添加）: %v", pathEntry, err)
				} else {
					rec.InPath = true
				}
			} else {
				rec.InPath = true
			}
		}
	}
	if err := s.Save(); err != nil {
		return err.Error()
	}
	broadcastEnvChange()
	logf("%s 已设置为 %s（对之后打开的终端生效）", dirLabel(id), dir)
	return ""
}

// ResetDirSetting 恢复某组为工具默认：删除本程序写的环境变量（有原值则还原）、
// 移除自加的 PATH 条目、清理 settings 记录。机器级他人配置只提示不删除。返回空串=成功。
func (a *App) ResetDirSetting(id string) string {
	g := findDirGroup(id)
	if g == nil {
		return "未知的配置项: " + id
	}
	s := LoadSettings()
	rec := s.getDir(id)
	if rec == nil || rec.Value == "" {
		return "该配置项不由本程序设置，无需恢复"
	}
	if rec.PrevEnv != "" {
		if err := setEnvReg("User", g.EnvWrite, rec.PrevEnv); err != nil {
			return err.Error()
		}
	} else if err := delEnvReg("User", g.EnvWrite); err != nil {
		return err.Error()
	}
	if g.NeedsPath && rec.InPath {
		newPath := pathListRemove(getEnvReg("Machine", "Path"), rec.Value+g.PathSuffix)
		if err := setEnvReg("Machine", "Path", newPath); err != nil {
			logf("从 PATH 移除 %s 失败（请手动检查）: %v", rec.Value, err)
		}
	}
	delete(s.Dirs, id)
	hint := ""
	if m := lookupEnvRegAny("Machine", g.EnvRead...); m != "" {
		hint = "；注意：机器级环境变量仍指向 " + m
	}
	if err := s.Save(); err != nil {
		return err.Error()
	}
	broadcastEnvChange()
	logf("%s 已恢复默认%s", dirLabel(id), hint)
	return ""
}

// dirLabel 日志用的中文名。
func dirLabel(id string) string {
	switch id {
	case "npm-prefix":
		return "npm 全局目录"
	case "npm-cache":
		return "npm 缓存目录"
	case "pnpm-home":
		return "pnpm 全局目录"
	case "pnpm-store":
		return "pnpm store 目录"
	case "yarn-global":
		return "yarn 全局目录"
	case "yarn-cache":
		return "yarn 缓存目录"
	case "go-mod":
		return "Go 模块目录（GOPATH）"
	case "go-cache":
		return "Go 构建缓存（GOCACHE）"
	case "pip-cache":
		return "pip 缓存目录（PIP_CACHE_DIR）"
	case "uv-cache":
		return "uv 缓存目录（UV_CACHE_DIR）"
	case "uv-python":
		return "uv Python 安装目录（UV_PYTHON_INSTALL_DIR）"
	case "cargo-home":
		return "Cargo 目录（CARGO_HOME）"
	}
	return id
}
