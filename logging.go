package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// logRotateBytes 单个日志文件上限：超过即归档为 .1（旧的 .1 覆盖）。
// 长期开着程序时日志只增不减，最终会拖慢打开、占满小容量便携盘。
const logRotateBytes = 2 << 20 // 2 MB

// logPath 日志文件的固定位置（exe 同目录）。启动失败弹窗需要把这个路径告诉用户。
func logPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "runtime-manager.log"
	}
	return filepath.Join(filepath.Dir(exe), "runtime-manager.log")
}

// logf 追加一行诊断日志到 exe 同目录的 runtime-manager.log。
// GUI 程序没有控制台，出问题全靠这份日志定位。
func logf(format string, args ...interface{}) {
	path := logPath()
	rotateLog(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	stamp := time.Now().Format("2006-01-02 15:04:05.000")
	fmt.Fprintf(f, "[%s] [pid %d] %s\n", stamp, os.Getpid(), fmt.Sprintf(format, args...))
}

// rotateLog 日志超过上限时归档为 .log.1，保证主日志始终可写且不会无限增长。
func rotateLog(path string) {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() < logRotateBytes {
		return
	}
	old := path + ".1"
	_ = os.Remove(old)
	_ = os.Rename(path, old)
}
