package main

import (
	"fmt"
	"os"
	"runtime/debug"
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

// appVersion 程序版本号：升级时与 mygo.json 的 version 同步修改
// （打包产物的文件属性读 mygo.json，这里仅供启动日志与界面标题使用）。
const appVersion = "1.0.18"

func main() {
	// panic 兜底：GUI 程序没有控制台，崩溃栈必须落到日志文件
	defer func() {
		if r := recover(); r != nil {
			logf("panic: %v\n%s", r, debug.Stack())
		}
	}()

	logf("=== 版本切换器 v%s 启动 args=%v ===", appVersion, os.Args)

	// 无界面自检：验证账本读取/扫描/远程索引逻辑（go run 即可跑，不弹窗口）
	if hasFlag("-selftest") {
		runSelftest()
		return
	}

	// 启动即确保管理员权限：切换 JDK/Node 需要重建符号链接。
	// 用户拒绝 UAC 时不退出，降级运行并在界面上给出提示。
	if hasFlag("-no-elevate") || isDevMode() {
		logf("跳过自我提权（调试参数或 dev 模式）")
	} else if isElevated() {
		logf("已是管理员令牌，直接开窗口")
	} else {
		logf("普通权限运行，尝试 runas 重启自身…")
		if err := relaunchElevated(sameInstanceArg); err == nil {
			logf("runas 拉起成功，本实例退出")
			os.Exit(0)
		} else {
			logf("runas 失败/被拒绝: %v，降级继续运行", err)
		}
	}

	// 单实例：第二个实例的启动清扫会删掉第一个实例正在下载的临时文件，必须拦住。
	// 拦住后把已有窗口恢复并切到前台，然后静默退出，不弹「已在运行」提示框
	// （VS Code/微信同款行为；提权在前正是为了有资格唤醒管理员权限的窗口）。
	if !acquireInstance(!hasFlag(sameInstanceArg)) {
		logf("检测到另一个实例已在运行，唤起已有窗口后静默退出")
		focusExistingInstance()
		return
	}

	app := NewApp()
	app.prepare()
	// 主题在 Run 前生效：先按存档定好令牌与外观来源，启动不会「先浅色后变深」闪白。
	initThemeStartup(LoadSettings().Theme)
	logf("进入 mygo.App.Run …")

	mygo.App.WhenReady(func() {
		app.openWindow()
	})
	if err := mygo.App.Run(); err != nil {
		logf("mygo.App.Run 返回错误: %v", err)
		showStartupFailure(err)
		return
	}
	logf("mygo.App.Run 正常结束（窗口已关闭）")
}

// showStartupFailure 启动失败时给一个看得见的中文弹窗。
// 本程序是 GUI 子系统（无控制台），只写日志的话，新电脑上的表现就是
// 「双击没反应、什么窗口都没有」，最常见的成因是缺少 WebView2 运行时。
func showStartupFailure(err error) {
	text := "版本切换器无法启动：\n" + err.Error() + "\n\n" +
		"运行日志：" + logPath()
	box, _ := windows.UTF16PtrFromString(text)
	caption, _ := windows.UTF16PtrFromString("版本切换器 启动失败")
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(box)), uintptr(unsafe.Pointer(caption)), 0x10) // MB_ICONERROR
}

// hasFlag 判断命令行是否带了指定标记。
func hasFlag(flag string) bool {
	for _, a := range os.Args {
		if a == flag {
			return true
		}
	}
	return false
}

// runSelftest 无界面自检：扫描状态 + 远程索引连通性，结果打到标准输出。
func runSelftest() {
	fmt.Println("== 便携根目录 ==", ExeDir)
	fmt.Println("== 首启发现候选（只读环境变量，不写账本）==")
	for _, c := range discoveryCandidates() {
		fmt.Printf("   %-7s %s\n", c.kind, c.path)
	}
	res := scanAll(isElevated())
	fmt.Printf("管理员: %v  需接管: %v\n", res.Elevated, res.NeedsTakeover)
	for _, st := range []RuntimeStatus{res.Java, res.Node, res.Go, res.Python, res.Rust} {
		fmt.Printf("-- %s -- 入口=%s 指向=%s 接管=%v\n", st.Kind, st.Link, st.LinkTarget, st.TakenOver)
		for _, v := range st.Versions {
			fmt.Printf("   %s [%s] %s%s\n", v.Version, v.Origin, v.Path, map[bool]string{true: " (缺失)", false: ""}[v.Missing])
		}
		for _, x := range st.External {
			fmt.Printf("   外部: %s\n", x)
		}
		if st.Notice != "" {
			fmt.Printf("   注意: %s\n", st.Notice)
		}
	}
	rj := ListRemoteJava()
	fmt.Printf("Temurin 远程列表: ok=%v 数量=%d %s\n", rj.OK, len(rj.Versions), rj.Error)
	if len(rj.Versions) > 0 {
		fmt.Printf("  首条: %s lts=%v date=%q\n", rj.Versions[0].Version, rj.Versions[0].LTS, rj.Versions[0].Date)
	}
	rn := ListRemoteNode()
	fmt.Printf("Node 远程列表: ok=%v 数量=%d %s\n", rn.OK, len(rn.Versions), rn.Error)
	if len(rn.Versions) > 0 {
		fmt.Printf("  首条: %s lts=%v date=%q\n", rn.Versions[0].Version, rn.Versions[0].LTS, rn.Versions[0].Date)
	}
	rg := ListRemoteGo()
	fmt.Printf("Go 远程列表: ok=%v 数量=%d %s\n", rg.OK, len(rg.Versions), rg.Error)
	if len(rg.Versions) > 0 {
		fmt.Printf("  首条: %s date=%q\n", rg.Versions[0].Version, rg.Versions[0].Date)
	}
	rp := ListRemotePython()
	fmt.Printf("Python 远程列表: ok=%v 数量=%d %s\n", rp.OK, len(rp.Versions), rp.Error)
	if len(rp.Versions) > 0 {
		fmt.Printf("  首条: %s date=%q\n", rp.Versions[0].Version, rp.Versions[0].Date)
	}
	rr := ListRemoteRust()
	fmt.Printf("Rust 远程列表: ok=%v 数量=%d %s\n", rr.OK, len(rr.Versions), rr.Error)
	if len(rr.Versions) > 0 {
		fmt.Printf("  首条: %s date=%q\n", rr.Versions[0].Version, rr.Versions[0].Date)
	}
}
