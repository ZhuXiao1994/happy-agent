//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// openBrowser 在 Windows 上通过桌面外壳 explorer.exe 在新标签页打开链接，
// 并显式脱离当前控制台/进程组：避免浏览器继承 happy 的控制台或 Job Object，
// 防止 Ctrl+C 或关闭终端时误把用户的浏览器一并关掉。
func openBrowser(url string) error {
	cmd := exec.Command("explorer.exe", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		// CREATE_NEW_PROCESS_GROUP (0x200) | DETACHED_PROCESS (0x8)
		CreationFlags: 0x00000200 | 0x00000008,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
