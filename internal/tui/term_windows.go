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
	kernel32                    = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode          = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode          = kernel32.NewProc("SetConsoleMode")
	procGetStdHandle            = kernel32.NewProc("GetStdHandle")
	procGetConsoleScreenBufInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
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

// consoleWindowHeight 返回控制台窗口可见行数（终端高度 H）。失败返回 0。
//
// CONSOLE_SCREEN_BUFFER_INFO 布局（x64，2 字节对齐）：
//
//	COORD dwSize;            // +0  (4)
//	COORD dwCursorPosition;  // +4  (4)
//	WORD  wAttributes;       // +8  (2)
//	SMALL_RECT srWindow;     // +10 { Left+10, Top+12, Right+14, Bottom+16 }  各 SHORT
//
// 里程碑 194：之前把 srWindow 各字段偏移写成 +12/+14/+18，整体偏了 2 字节，
// 读到的 Top/Bottom 是相邻字段的碎片，算出 -81 行这种负数高度——于是底栏
// 定位到乱七八糟的行、和内容混排。修正为 Left+10/Top+12/Right+14/Bottom+16。
func consoleWindowHeight() int {
	h, _, _ := procGetStdHandle.Call(stdOutputHandle)
	if h == 0 || h == uintptr(syscall.InvalidHandle) {
		return 0
	}
	var info [22]byte // 足够容纳 CONSOLE_SCREEN_BUFFER_INFO
	r, _, _ := procGetConsoleScreenBufInfo.Call(h, uintptr(unsafe.Pointer(&info[0])))
	if r == 0 {
		return 0
	}
	top := int16(*(*uint16)(unsafe.Pointer(&info[12])))
	bottom := int16(*(*uint16)(unsafe.Pointer(&info[16])))
	height := int(bottom-top) + 1
	if height <= 0 {
		return 0
	}
	return height
}

// consoleWindowWidth 返回控制台窗口可见列数（终端宽度 W）。失败返回 0。
// srWindow.Left 在 +10，srWindow.Right 在 +14。
func consoleWindowWidth() int {
	h, _, _ := procGetStdHandle.Call(stdOutputHandle)
	if h == 0 || h == uintptr(syscall.InvalidHandle) {
		return 0
	}
	var info [22]byte
	r, _, _ := procGetConsoleScreenBufInfo.Call(h, uintptr(unsafe.Pointer(&info[0])))
	if r == 0 {
		return 0
	}
	left := int16(*(*uint16)(unsafe.Pointer(&info[10])))
	right := int16(*(*uint16)(unsafe.Pointer(&info[14])))
	width := int(right-left) + 1
	if width <= 0 {
		return 0
	}
	return width
}

// ConsoleSizeDiag 供 --doctor 显示：返回 (高度, 宽度, 是否拿到原始信息)。
func ConsoleSizeDiag() (int, int, bool) {
	h, _, _ := procGetStdHandle.Call(stdOutputHandle)
	var info [22]byte
	r, _, _ := procGetConsoleScreenBufInfo.Call(h, uintptr(unsafe.Pointer(&info[0])))
	if r == 0 {
		return 0, 0, false
	}
	top := int16(*(*uint16)(unsafe.Pointer(&info[12])))
	bottom := int16(*(*uint16)(unsafe.Pointer(&info[16])))
	left := int16(*(*uint16)(unsafe.Pointer(&info[10])))
	right := int16(*(*uint16)(unsafe.Pointer(&info[14])))
	return int(bottom-top) + 1, int(right-left) + 1, true
}

// restoreConsoleForExit 把 stdin 恢复成普通行输入模式。
//
// 强制退出（第二次 Ctrl+C）走 os.Exit，逐键读取函数里的
// defer SetConsoleMode(old) 不会执行；如果不还原，回到 shell 后
// 行缓冲/回显仍是关的，用户会以为终端坏了。
func restoreConsoleForExit() {
	h, _, _ := procGetStdHandle.Call(stdInputHandle)
	if h == 0 || h == uintptr(syscall.InvalidHandle) {
		return
	}
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(h, uintptr(unsafe.Pointer(&mode)))
	if r == 0 {
		return // stdin 不是控制台（管道/重定向）
	}
	mode |= enableLineInput | enableEchoInput | enableProcessedInput
	_, _, _ = procSetConsoleMode.Call(h, uintptr(mode))
}
