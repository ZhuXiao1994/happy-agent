package mcp

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"time"
)

func lookupEnv(k string) (string, bool) { return os.LookupEnv(k) }

// killTree 杀掉 server 整棵进程树（Windows 用 taskkill，Unix 用 Kill）。
//
// **taskkill 必须带超时**（里程碑 122）。
//
// 这是里程碑 117 在 `tools/bash.go` 里修过的同一个问题——
// 当时只修了 tools，没意识到 mcp 这里还有一份独立的实现。
//
// 实测：对"已经退出的 pid"跑 `taskkill /T /F` 会白等 **5.7–28 秒**。
// 而 Connect 的失败路径正好是 `initialize 失败 → c.Close() → killTree`，
// 所以"server 一启动就崩"这个场景，用户会看到 happy 卡 18–58 秒——
// 看起来像"启动很慢"，其实是在等一个早就死透的 taskkill。
//
// 2 秒足够走完正常路径；超时就放弃，残余进程会随父进程被系统回收。
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("taskkill"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = exec.CommandContext(ctx, p, "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
			return
		}
	}
	_ = cmd.Process.Kill()
}
