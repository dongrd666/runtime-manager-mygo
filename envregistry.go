package main

import (
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// getEnvRegErr 从注册表读取指定范围（"User"/"Machine"）持久化环境变量的值，
// 并把「读取失败」与「值为空」区分开：PATH 之类的值一旦被读失败当成空值整串写回，
// 就会把用户系统 PATH 清掉且无法还原，调用方必须能识别这种异常。
func getEnvRegErr(scope, name string) (string, error) {
	root, path := registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	if scope == "User" {
		root, path = registry.CURRENT_USER, `Environment`
	}
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("读取注册表 %s 失败: %w", scope, err)
	}
	defer key.Close()
	val, _, err := key.GetStringValue(name)
	if err == registry.ErrNotExist {
		return "", nil // 值确实没设过，与「读不到」是两回事
	}
	if err != nil {
		return "", fmt.Errorf("读取 %s\\%s 失败: %w", scope, name, err)
	}
	return val, nil
}

// getEnvReg 读取持久化环境变量的值；读取失败按空串返回（用于只展示、不回写的场景）。
// GUI 进程自身的环境变量是启动时的快照，读注册表才能反映最新持久化状态。
func getEnvReg(scope, name string) string {
	v, _ := getEnvRegErr(scope, name)
	return v
}

// ---------- PATH 条目的 %VAR% 展开（仅供扫描识别，禁止用于写回） ----------
//
// 注册表 PATH 是 REG_EXPAND_SZ，GetStringValue 返回未经展开的原文：
// nvm-windows 写进 PATH 的正是 %NVM_SYMLINK% 这类变量引用，直接 Stat 必然失败，
// 导致「nvm 装的 node 第一次接管时扫不到」。识别侧必须用展开后的真实路径；
// 写回侧仍要用原文，否则会把用户的变量引用硬编码污染进 PATH。

// envExpander 一次性的 %VAR% 展开器：先合并变量表，再对条目逐个展开。
// 一次扫描只建一次（避免每个 PATH 条目都开一遍注册表）。
type envExpander struct {
	vars map[string]string // 大写变量名 → 原始值（值本身可能再含 %VAR%）
}

// newEnvExpander 汇总进程环境变量与 Machine/User 注册表持久化变量。
// 注册表层覆盖进程快照层：GUI 进程的 env 是启动时的快照，刚装完 nvm 立刻打开
// 程序时只有注册表里有新变量；User 覆盖 Machine 与 Windows 合成 PATH 的顺序一致。
func newEnvExpander() *envExpander {
	e := &envExpander{vars: make(map[string]string)}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			e.vars[strings.ToUpper(k)] = v
		}
	}
	for _, scope := range []string{"Machine", "User"} {
		root, path := registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
		if scope == "User" {
			root, path = registry.CURRENT_USER, `Environment`
		}
		key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if names, err := key.ReadValueNames(0); err == nil {
			for _, name := range names {
				if v, _, err := key.GetStringValue(name); err == nil {
					e.vars[strings.ToUpper(name)] = v
				}
			}
		}
		key.Close()
	}
	return e
}

// expand 把 s 中的 %VAR% 换成值：未知变量或非法变量名保留字面量原样返回；
// 嵌套引用逐轮展开，最多 maxExpandRounds 轮，防止 A=%B%、B=%A% 这类环转圈。
func (e *envExpander) expand(s string) string {
	const maxExpandRounds = 8
	for i := 0; i < maxExpandRounds; i++ {
		out, changed := expandOnce(s, e.vars)
		s = out
		if !changed {
			break
		}
	}
	return s
}

// expandOnce 单轮扫描替换：命中已知变量返回 changed=true，供上层决定是否再来一轮。
func expandOnce(s string, vars map[string]string) (string, bool) {
	var b strings.Builder
	changed := false
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		end := strings.IndexByte(s[i+1:], '%')
		if end < 0 { // 后面没有成对的 %，剩下原样输出
			b.WriteString(s[i:])
			break
		}
		name := s[i+1 : i+1+end]
		if isEnvName(name) {
			if v, ok := vars[strings.ToUpper(name)]; ok {
				b.WriteString(v)
				changed = true
				i += 2 + end
				continue
			}
		}
		b.WriteString(s[i : i+2+end]) // 未知/非法变量：保留 %NAME% 字面量
		i += 2 + end
	}
	return b.String(), changed
}

// setEnvReg 写入指定范围（"User"/"Machine"）的持久化环境变量。
// 用 SetExpandStringValue 保持 REG_EXPAND_SZ 类型（PATH 里常含 %SystemRoot% 之类引用，
// 若降级成 REG_SZ 这些引用会失效）。Machine 范围需要管理员权限。
func setEnvReg(scope, name, value string) error {
	root, path := registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	if scope == "User" {
		root, path = registry.CURRENT_USER, `Environment`
	}
	key, err := registry.OpenKey(root, path, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表 %s 失败: %w", scope, err)
	}
	defer key.Close()
	if err := key.SetExpandStringValue(name, value); err != nil {
		return fmt.Errorf("写入 %s\\%s 失败: %w", scope, name, err)
	}
	return nil
}

// delEnvReg 删除指定范围的持久化环境变量；值不存在视为成功。
func delEnvReg(scope, name string) error {
	root, path := registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	if scope == "User" {
		root, path = registry.CURRENT_USER, `Environment`
	}
	key, err := registry.OpenKey(root, path, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表 %s 失败: %w", scope, err)
	}
	defer key.Close()
	if err := key.DeleteValue(name); err != nil && err != registry.ErrNotExist {
		return fmt.Errorf("删除 %s\\%s 失败: %w", scope, name, err)
	}
	return nil
}

// broadcastEnvChange 广播 WM_SETTINGCHANGE("Environment")，
// 让资源管理器及其派生的新进程（新的 cmd/VSCode 等）感知环境变量变化。
// 已运行的进程不受影响——这是 Windows 的固有行为。
func broadcastEnvChange() {
	param, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	// HWND_BROADCAST=0xFFFF, WM_SETTINGCHANGE=0x1A, SMTO_ABORTIFHUNG|SMTO_BLOCK
	_, _, _ = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW").Call(
		0xFFFF, 0x1A, 0, uintptr(unsafe.Pointer(param)),
		0x1|0x2, 5000, uintptr(unsafe.Pointer(&result)))
}
