//go:build windows

package tools

import (
	"os/exec"
	"testing"
	"time"
	"unsafe"
)

// 结构体布局必须与 Windows SDK 的 JOBOBJECT_EXTENDED_LIMIT_INFORMATION 一致；
// 布局错了 SetInformationJobObject 会失败，整条 Job 路径静默回退 taskkill。
func TestJobStructLayout(t *testing.T) {
	if got := unsafe.Sizeof(jobExtendedLimitInformation{}); got != 144 {
		t.Fatalf("jobExtendedLimitInformation 大小 %d，期望 144", got)
	}
	if got := unsafe.Sizeof(jobBasicLimitInformation{}); got != 64 {
		t.Fatalf("jobBasicLimitInformation 大小 %d，期望 64", got)
	}
}

// Job 必须能整组终止：父 shell 被终止后，孙进程（ping）不能残留。
func TestAssignJobKillsGrandchildren(t *testing.T) {
	// 清掉可能存在的 PING.EXE，保证基线干净。
	exec.Command("cmd.exe", "/c", "taskkill /F /IM PING.EXE").Run()
	time.Sleep(300 * time.Millisecond)
	if base := countPing(t); base > 0 {
		t.Skipf("测前清理后仍有 %d 个 PING.EXE，跳过", base)
	}

	exe, flags := shellFor()
	c := exec.Command(exe, append(flags, "ping -n 200 127.0.0.1")...)
	if err := c.Start(); err != nil {
		t.Fatalf("启动子进程: %v", err)
	}
	pid := c.Process.Pid
	job := assignJob(pid)
	if job == nil {
		_ = c.Process.Kill()
		t.Skip("assignJob 返回 nil（当前环境不允许嵌套 Job），回退 taskkill 路径")
	}
	defer job.Close()

	// 等 ping 真正被 shell 拉起来，再整组终止。
	time.Sleep(900 * time.Millisecond)
	start := time.Now()
	job.Kill()
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("TerminateJobObject 耗时 %v，应为毫秒级（不依赖进程枚举）", d)
	}
	_ = c.Process.Kill() // 兜底（正常已随 Job 终止）
	time.Sleep(1 * time.Second)

	if n := countPing(t); n > 0 {
		exec.Command("cmd.exe", "/c", "taskkill /F /IM PING.EXE").Run()
		t.Fatalf("Job 终止后仍残留 %d 个 PING 进程", n)
	}
}

// assignJob 对非法 pid 必须安全返回 nil（调用方据此回退）。
func TestAssignJobInvalidPid(t *testing.T) {
	if j := assignJob(0); j != nil {
		j.Close()
		t.Fatal("pid=0 应返回 nil")
	}
	var nilJob *jobObject
	nilJob.Kill()  // 不能 panic
	nilJob.Close() // 不能 panic
}
