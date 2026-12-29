package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// 官方 Python 安装器（bundle）会往两处写注册表：卸载项（Uninstall 子键）与解释器
// 位置键（PythonCore\<maj.min>\InstallPath）。取消安装时我们强杀安装器并删掉
// TargetDir，这两处都可能留下指向不存在目录的死条目：前者让「设置-应用」里多出一项
// 灰色 Python，后者会被 py 启动器一类工具读到。本文件负责发现并精确清理它们。
const uninstallKeyPath = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`

// wowUninstallPath 64 位系统上 32 位安装器写入的视图。
const wowUninstallPath = `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`

// pythonCoreBase 官方安装器记录解释器安装位置的键根（下挂 3.13、3.13-32 等版本键）。
const pythonCoreBase = `Software\Python\PythonCore`

// uninstallEntry 一条卸载注册项（Path 为 Uninstall 下的完整子键路径）。
type uninstallEntry struct {
	HKCU            bool
	Path            string
	DisplayName     string
	InstallLocation string
}

// Label 面向用户的简述：显示名 + 指向的安装目录 + 所在根键。
// 完整注册表路径太长，留给日志，弹窗里只呈现一眼能核对的信息。
func (e uninstallEntry) Label() string {
	name := e.DisplayName
	if name == "" {
		name = e.Path[strings.LastIndex(e.Path, `\`)+1:]
	}
	loc := e.InstallLocation
	if loc == "" {
		loc = "未记录安装目录"
	}
	return fmt.Sprintf("%s\n指向 %s（%s）", name, loc, e.Hive())
}

// Hive 注册表根键显示名。
func (e uninstallEntry) Hive() string {
	if e.HKCU {
		return "HKCU"
	}
	return "HKLM"
}

// eachUninstallKey 遍历 HKCU 与 HKLM（含 WOW6432Node 视图）下的全部 Uninstall 子键。
func eachUninstallKey(fn func(root registry.Key, hkcu bool, sub string)) {
	for _, hkcu := range []bool{true, false} {
		root := registry.CURRENT_USER
		if !hkcu {
			root = registry.LOCAL_MACHINE
		}
		bases := []string{uninstallKeyPath}
		if !hkcu {
			bases = append(bases, wowUninstallPath)
		}
		for _, base := range bases {
			key, err := registry.OpenKey(root, base, registry.READ)
			if err != nil {
				continue // 键不存在或无读取权限：跳过该视图
			}
			subs, err := key.ReadSubKeyNames(-1)
			key.Close()
			if err != nil {
				continue
			}
			for _, sub := range subs {
				fn(root, hkcu, base+`\`+sub)
			}
		}
	}
}

// readUninstallEntry 读取一条卸载项的关键字段；读不到 DisplayName 的键视为无关项。
func readUninstallEntry(root registry.Key, hkcu bool, sub string) (uninstallEntry, bool) {
	key, err := registry.OpenKey(root, sub, registry.QUERY_VALUE)
	if err != nil {
		return uninstallEntry{}, false
	}
	defer key.Close()
	name, _, errName := key.GetStringValue("DisplayName")
	if errors.Is(errName, registry.ErrNotExist) {
		return uninstallEntry{}, false
	}
	loc, _, _ := key.GetStringValue("InstallLocation")
	return uninstallEntry{HKCU: hkcu, Path: sub, DisplayName: name, InstallLocation: loc}, true
}

// scanPythonCoreKeys 遍历 HKCU / HKLM 下 PythonCore 的版本键（如 3.13、3.13-32），
// 回读其 InstallPath 默认值（= 解释器安装目录）。回调收到的 entry.Path 是版本键本身，
// 删掉它即同时清掉 InstallPath / PythonPath 两个子键。
func scanPythonCoreKeys(fn func(root registry.Key, e uninstallEntry)) {
	for _, hkcu := range []bool{true, false} {
		root := registry.CURRENT_USER
		if !hkcu {
			root = registry.LOCAL_MACHINE
		}
		key, err := registry.OpenKey(root, pythonCoreBase, registry.READ)
		if err != nil {
			continue // 从没装过官方 Python：键不存在
		}
		vers, err := key.ReadSubKeyNames(-1)
		key.Close()
		if err != nil {
			continue
		}
		for _, v := range vers {
			verPath := pythonCoreBase + `\` + v
			installPath, err := regDefaultValue(root, verPath+`\InstallPath`)
			if err != nil {
				continue
			}
			installPath = unquote(installPath)
			if installPath == "" {
				continue
			}
			fn(root, uninstallEntry{
				HKCU:            hkcu,
				Path:            verPath,
				DisplayName:     fmt.Sprintf("解释器注册键 %s", v),
				InstallLocation: installPath,
			})
		}
	}
}

// regDefaultValue 读某键的默认值（未命名值）。
func regDefaultValue(root registry.Key, sub string) (string, error) {
	key, err := registry.OpenKey(root, sub, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer key.Close()
	v, _, err := key.GetStringValue("")
	return v, err
}

// unquote 去掉注册表值里可能包裹的成对引号。
func unquote(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && strings.HasPrefix(v, `"`) && strings.HasSuffix(v, `"`) {
		return v[1 : len(v)-1]
	}
	return v
}

// sameDir 路径归一化后比较（大小写与结尾分隔符不敏感）。
func sameDir(a, b string) bool {
	clean := func(p string) string {
		return strings.TrimRight(strings.ToLower(filepath.Clean(p)), `\`)
	}
	return a != "" && b != "" && clean(a) == clean(b)
}

// deleteEntry 删除一条注册项（卸载项或 PythonCore 版本键）。
func (e uninstallEntry) delete() error {
	root := registry.CURRENT_USER
	if !e.HKCU {
		root = registry.LOCAL_MACHINE
	}
	if err := registry.DeleteKey(root, e.Path); err != nil {
		return fmt.Errorf("删除 %s\\%s 失败: %w", e.Hive(), e.Path, err)
	}
	logf("已清理失效注册项：%s（%s\\%s）", e.DisplayName, e.Hive(), e.Path)
	return nil
}

// purgeUninstallForDir 精确删除安装目录指向 dir 的卸载项与 PythonCore 注册键。
// 只按「完全等值」匹配，绝不碰指向其他目录（尤其仍存在目录）的条目。
// 返回删除条数与首个错误。
func purgeUninstallForDir(dir string) (int, error) {
	if strings.TrimSpace(dir) == "" {
		return 0, nil
	}
	var found []uninstallEntry
	eachUninstallKey(func(root registry.Key, hkcu bool, sub string) {
		e, ok := readUninstallEntry(root, hkcu, sub)
		if ok && sameDir(e.InstallLocation, dir) {
			found = append(found, e)
		}
	})
	scanPythonCoreKeys(func(_ registry.Key, e uninstallEntry) {
		if sameDir(e.InstallLocation, dir) {
			found = append(found, e)
		}
	})
	return removeUninstallEntries(found)
}

// stalePythonUninstallEntries 列出指向本程序 Python 安装目录、但目录已不存在的卸载项
// 与 PythonCore 注册键，同时返回实际读取过的注册项总数（用于「扫过了、确实没有」的反馈）。
func stalePythonUninstallEntries() ([]uninstallEntry, int) {
	base := filepath.Clean(runtimesDir("python"))
	var out []uninstallEntry
	var scanned int
	staleUnder := func(loc string) bool {
		loc = filepath.Clean(loc)
		if !strings.EqualFold(loc, base) &&
			!strings.HasPrefix(strings.ToLower(loc), strings.ToLower(base)+`\`) {
			return false // 不是本程序管的目录
		}
		_, err := os.Stat(loc)
		return err != nil // 目录没了才算失效
	}
	eachUninstallKey(func(root registry.Key, hkcu bool, sub string) {
		e, ok := readUninstallEntry(root, hkcu, sub)
		if !ok {
			return
		}
		scanned++
		if e.InstallLocation != "" && staleUnder(e.InstallLocation) {
			out = append(out, e)
		}
	})
	scanPythonCoreKeys(func(_ registry.Key, e uninstallEntry) {
		scanned++
		if staleUnder(e.InstallLocation) {
			out = append(out, e)
		}
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].DisplayName != out[j].DisplayName {
			return out[i].DisplayName < out[j].DisplayName
		}
		return out[i].Path < out[j].Path
	})
	return out, scanned
}

// removeUninstallEntries 逐条删除，返回成功条数与首个错误。
func removeUninstallEntries(list []uninstallEntry) (int, error) {
	var done int
	var firstErr error
	for _, e := range list {
		if err := e.delete(); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		done++
	}
	return done, firstErr
}
