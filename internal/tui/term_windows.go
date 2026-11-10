//go:build windows

package tui

import (
	"syscall"
	"unsafe"
)

// Windows 控制台模式常量（wincon.h）。
const (
	enableVirtualTerminalProcessing = 0x0004
	enableProcessedOutput           = 0x0001
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
	procGetStdHandle   = kernel32.NewProc("GetStdHandle")
)

// stdOutputHandle 是 GetStdHandle 的 STD_OUTPUT_HANDLE 参数（(DWORD)-11）。
const stdOutputHandle = uintptr(0xFFFFFFF5) // = -11 as DWORD

// terminalSupportsANSI 报告当前 stdout 控制台是否能识别 ANSI 转义序列。
//
// 里程碑 178：在传统 Windows 控制台（conhost，非 Windows Terminal）里运行时，
// happy 输出 `\x1b[38;5;240m` 这类 256 色 SGR，conhost 不解析，屏幕上就显示
// 成字面量 `[38;5;240m` 加一堆 `[0m`——UI 全是乱码。根因是颜色判定只看了
// NO_COLOR / TERM=dumb，而在 conhost 里两者都不满足，却被误判为"支持颜色"。
//
// 修法：直接问控制台。尝试在 stdout 上开启 ENABLE_VIRTUAL_TERMINAL_PROCESSING：
//   - 成功：终端支持 ANSI（Windows Terminal / 较新 conhost），可彩色。
//   - 失败：不支持（旧 conhost），必须禁用颜色，退回纯文本。
//
// 已经开启过的终端（重复调用）也能成功返回，幂等。
// 若 stdout 被重定向到管道/文件（不是控制台），GetConsoleMode 失败，
// 此时也返回 false——重定向输出本就不该带颜色。
func terminalSupportsANSI() bool {
	h, _, _ := procGetStdHandle.Call(stdOutputHandle)
	if h == 0 || h == uintptr(syscall.InvalidHandle) {
		return false
	}
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(h, uintptr(unsafe.Pointer(&mode)))
	if r == 0 {
		return false // 不是控制台（重定向），或调用失败
	}
	if mode&enableVirtualTerminalProcessing != 0 {
		return true // 已开启
	}
	// 尝试开启。旧 conhost 会失败（返回 0）。
	newMode := mode | enableVirtualTerminalProcessing | enableProcessedOutput
	r, _, _ = procSetConsoleMode.Call(h, uintptr(newMode))
	return r != 0
}
