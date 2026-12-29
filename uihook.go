package main

import "github.com/egoist/mygo"

// 本文件是「后端逻辑 → 原生界面」的桥接层。
//
// 旧版（Wails）通过 wailsrt.EventsEmit 向前端推事件；原生 UI 没有 IPC，
// 改为注册回调：界面初始化时把处理函数挂到下面的 uiXxxFn 变量上，
// 后端协程调用 uiXxx 时直接更新界面状态并触发重绘（Window.Update）。
// 所有回调必须自行保证并发安全（后端来自任意工作协程）。

var (
	uiInstallProgressFn func(ev ProgressEvent)
	uiInstallDoneFn     func(kind, version string, ok bool, detail string)
	uiChangedFn         func()
	uiTakeoverDoneFn    func(status TakeoverStatus)
)

// uiInstallProgress 推送下载/解压进度（原 install:progress 事件）。
func uiInstallProgress(ev ProgressEvent) {
	if fn := uiInstallProgressFn; fn != nil {
		fn(ev)
	}
}

// uiInstallDone 推送安装完成通知（原 install:done 事件）。
func uiInstallDone(kind, version string, ok bool, detail string) {
	if fn := uiInstallDoneFn; fn != nil {
		fn(kind, version, ok, detail)
	}
}

// uiChanged 通知界面运行时列表已变化（原 runtime:changed 事件）。
func uiChanged() {
	if fn := uiChangedFn; fn != nil {
		fn()
	}
}

// uiTakeoverDone 推送接管/发现结果（原 takeover:done 事件）。
func uiTakeoverDone(status TakeoverStatus) {
	if fn := uiTakeoverDoneFn; fn != nil {
		fn(status)
	}
}

// pickDirectory 打开系统目录选择对话框。返回空串=取消或失败。
func pickDirectory(title string) string {
	dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, Directory: true})
	if err != nil {
		logf("目录选择对话框失败: %v", err)
		return ""
	}
	if len(dirs) == 0 {
		return "" // 用户取消
	}
	return dirs[0]
}

// pickSavePath 打开系统保存文件对话框。返回空串=取消或失败。
func pickSavePath(title, defaultName string) string {
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Title:       title,
		DefaultPath: defaultName,
		Filters:     []mygo.FileFilter{{Name: "文本文件 (*.txt)", Extensions: []string{"txt"}}},
	})
	if err != nil {
		logf("保存文件对话框失败: %v", err)
		return ""
	}
	return path
}
