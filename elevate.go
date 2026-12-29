package main

import (
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tokenElevationInfo 对应 Win32 TOKEN_ELEVATION 结构体。
type tokenElevationInfo struct {
	TokenIsElevated uint32
}

// isElevated 返回当前进程是否以提升（管理员）令牌运行。
func isElevated() bool {
	var h windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &h); err != nil {
		return false
	}
	defer h.Close()
	var info tokenElevationInfo
	var size uint32
	err := windows.GetTokenInformation(h, windows.TokenElevation,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), &size)
	if err != nil {
		return false
	}
	return info.TokenIsElevated != 0
}

// shell32 手动声明（x/sys 未封装 ShellExecuteEx）
var (
	shell32             = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = shell32.NewProc("ShellExecuteExW")
)

// shellExecuteInfo 对应 Win32 SHELLEXECUTEINFOW（x64 布局，字段顺序与对齐必须严格一致；
// u.DwHotKey/hMonitor 联合体按 8 字节占位）。
type shellExecuteInfo struct {
	CbSize        uint32
	FMask         uint32
	Hwnd          windows.Handle
	Verb          *uint16
	File          *uint16
	Parameters    *uint16
	Directory     *uint16
	NShow         int32
	HkeyClass     windows.Handle
	DwHotKey      uint64 // union { DWORD dwHotKey; HANDLE hMonitor; }
	HIcon         windows.Handle
	ProcessHandle windows.Handle
}

// relaunchElevated 以 runas 动词重新启动自身，会弹出一次 UAC 确认框。
// extraArgs 原样传给子进程（用于告知子进程跳过单实例检查）。
// 成功拉起返回 nil（调用方应立即退出）；用户拒绝或失败返回 error。
func relaunchElevated(extraArgs ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	var params *uint16
	if len(extraArgs) > 0 {
		p, perr := windows.UTF16PtrFromString(strings.Join(extraArgs, " "))
		if perr != nil {
			return perr
		}
		params = p
	}
	// 用 ShellExecuteExW 而非 ShellExecute：前者通过返回值+GetLastError 精确报错，
	// 后者会把用户取消 UAC(1223) 误判为成功，导致本进程退出但新进程没起来。
	sei := shellExecuteInfo{
		Verb:       verb,
		File:       path,
		Parameters: params,
		NShow:      windows.SW_SHOWNORMAL,
	}
	sei.CbSize = uint32(unsafe.Sizeof(sei))
	ret, _, lastErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if ret == 0 {
		return lastErr
	}
	return nil
}

// isDevMode 判断是否处于 mygo dev 开发模式（跳过自我提权，
// 避免开发构建时反复弹 UAC 或产生无意义提权失败）。
// 开发版由 `mygo dev` 从项目 .mygo 目录拉起，exe 路径带 .mygo 即视为开发模式。
func isDevMode() bool {
	if strings.Contains(strings.ToLower(os.Args[0]), ".mygo") {
		return true
	}
	for _, a := range os.Args {
		if a == "-mygo-dev" {
			return true
		}
	}
	return false
}
