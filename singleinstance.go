package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// 单实例保护：同时跑两份会互相踩踏——启动清扫会删掉对方正在下载的 .part 与解压临时目录，
// 接管、账本写入也会互相覆盖。这里用命名互斥体拦住第二个实例，并把已有窗口调到前台。
const instanceMutexName = `Local\LanguageRuntimeManager.SingleInstance`

// sameInstanceArg 提权重启时传给子进程的标记：父进程此刻尚未退出、仍持有互斥体，
// 子进程需要跳过「已在运行」判定，但依然要持有句柄（父进程退出后才由它继续占据）。
const sameInstanceArg = "-same-instance"

var (
	user32            = windows.NewLazySystemDLL("user32.dll")
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procCreateMutexW  = kernel32.NewProc("CreateMutexW")
	procFindWindowW   = user32.NewProc("FindWindowW")
	procShowWindow    = user32.NewProc("ShowWindow")
	procSetForeground = user32.NewProc("SetForegroundWindow")
	procMessageBoxW   = user32.NewProc("MessageBoxW")

	// instanceHandle 进程生命周期内持有互斥体；不主动 Close，退出时由系统回收。
	instanceHandle windows.Handle
)

// acquireInstance 创建/打开单实例互斥体。check=true 时若已有实例在运行则返回 false。
func acquireInstance(check bool) bool {
	name, err := windows.UTF16PtrFromString(instanceMutexName)
	if err != nil {
		return true
	}
	h, _, lastErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		logf("单实例互斥体创建失败（忽略，继续运行）: %v", lastErr)
		return true
	}
	instanceHandle = windows.Handle(h)
	if !check {
		return true
	}
	// 互斥体已存在时 CreateMutexW 仍返回有效句柄，但 LastError 为 ERROR_ALREADY_EXISTS
	if errno, ok := lastErr.(windows.Errno); ok && errno == windows.ERROR_ALREADY_EXISTS {
		return false
	}
	return true
}

// focusExistingInstance 把已在运行的窗口调到前台；找不到窗口就安静返回。
func focusExistingInstance() {
	title, err := windows.UTF16PtrFromString("版本切换器")
	if err != nil {
		return
	}
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		return
	}
	procShowWindow.Call(hwnd, 9) // SW_RESTORE
	procSetForeground.Call(hwnd)
}
