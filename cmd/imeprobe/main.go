//go:build windows

// imeprobe 是一个诊断小工具，用来验证「TUI 里中文输入法候选窗丢失」的
// 两种读键方式候选窗表现差异。它不是 happy 主程序的一部分，只是给你在
// 真实终端里对比用。
//
// 用法：
//
//	go run ./cmd/imeprobe mode1   # 现状：alt-screen + 纯 ReadConsoleInputW
//	go run ./cmd/imeprobe mode2   # 方案B：主屏 + 每帧 SetConsoleCursorPosition 钉光标
//
// 进去后直接切中文输入法打几个字，观察"候选字（拼音选字框）"是否出现。
// 按 Esc 退出。
package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32                    = syscall.NewLazyDLL("kernel32.dll")
	procGetStdHandle            = kernel32.NewProc("GetStdHandle")
	procGetConsoleMode          = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode          = kernel32.NewProc("SetConsoleMode")
	procReadConsoleInput        = kernel32.NewProc("ReadConsoleInputW")
	procGetConsoleScreenBufInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
	procSetConsoleCursorPos     = kernel32.NewProc("SetConsoleCursorPosition")
)

const (
	stdInputHandle  = uintptr(0xFFFFFFF6)
	stdOutputHandle = uintptr(0xFFFFFFF5)

	enableLineInput      = 0x0002
	enableEchoInput      = 0x0004
	enableProcessedInput = 0x0001
	enableVT             = 0x0004

	keyEventType = 0x0001
)

type coord struct {
	x, y int16
}

// cursorRow 返回当前控制台缓冲区光标所在行（用于把输入提示钉在哪一行下方）。
func cursorPos(hOut uintptr) (coord, bool) {
	var info [22]byte
	r, _, _ := procGetConsoleScreenBufInfo.Call(hOut, uintptr(unsafe.Pointer(&info[0])))
	if r == 0 {
		return coord{}, false
	}
	// dwCursorPosition 在 +4（COORD x=+4,y=+6）。
	x := *(*int16)(unsafe.Pointer(&info[4]))
	y := *(*int16)(unsafe.Pointer(&info[6]))
	return coord{x, y}, true
}

func setCursorPos(hOut uintptr, c coord) {
	var cc = c
	procSetConsoleCursorPos.Call(hOut, *(*uintptr)(unsafe.Pointer(&cc)))
}

type keyEvent struct {
	down bool
	vk   uint16
	char uint16
	ctrl bool
}

func readOneKey(hIn uintptr) (keyEvent, bool) {
	var raw [20]byte
	var n uint32
	r, _, _ := procReadConsoleInput.Call(hIn, uintptr(unsafe.Pointer(&raw[0])), 1, uintptr(unsafe.Pointer(&n)))
	if r == 0 || n == 0 {
		return keyEvent{}, false
	}
	evType := *(*uint16)(unsafe.Pointer(&raw[0]))
	if evType != keyEventType {
		return keyEvent{down: false}, true
	}
	ke := raw[4:20]
	down := *(*int32)(unsafe.Pointer(&ke[0])) != 0
	vk := *(*uint16)(unsafe.Pointer(&ke[6]))
	ch := *(*uint16)(unsafe.Pointer(&ke[10]))
	ctrlState := *(*uint32)(unsafe.Pointer(&ke[12]))
	return keyEvent{down: down, vk: vk, char: ch, ctrl: ctrlState&0x000C != 0}, true
}

func setupRaw() (hIn, hOut uintptr, oldIn uint32, oldOut uint32, ok bool) {
	hIn, _, _ = procGetStdHandle.Call(stdInputHandle)
	hOut, _, _ = procGetStdHandle.Call(stdOutputHandle)
	var m uint32
	if r, _, _ := procGetConsoleMode.Call(hIn, uintptr(unsafe.Pointer(&m))); r == 0 {
		return hIn, hOut, 0, 0, false
	}
	oldIn = m
	newIn := m &^ (enableLineInput | enableEchoInput)
	newIn |= enableProcessedInput // IME 上屏必需
	procSetConsoleMode.Call(hIn, uintptr(newIn))

	var om uint32
	if r, _, _ := procGetConsoleMode.Call(hOut, uintptr(unsafe.Pointer(&om))); r != 0 {
		oldOut = om
		procSetConsoleMode.Call(hOut, uintptr(om|enableVT))
	}
	return hIn, hOut, oldIn, oldOut, true
}

func restore(hIn, hOut uintptr, oldIn, oldOut uint32) {
	if oldIn != 0 {
		procSetConsoleMode.Call(hIn, uintptr(oldIn))
	}
	if oldOut != 0 {
		procSetConsoleMode.Call(hOut, uintptr(oldOut))
	}
}

func main() {
	mode := "mode1"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}

	if mode == "mode2" {
		runMode2()
		return
	}
	runMode1()
}

// runMode1 复现现状：alt-screen + 纯 ReadConsoleInputW。
func runMode1() {
	hIn, hOut, oldIn, oldOut, ok := setupRaw()
	if !ok {
		fmt.Println("stdin 不是控制台（管道/重定向），无法测试")
		return
	}
	defer restore(hIn, hOut, oldIn, oldOut)
	fmt.Fprint(os.Stdout, "\x1b[?1049h\x1b[2J\x1b[H") // 进 alt-screen
	defer fmt.Fprint(os.Stdout, "\x1b[?1049l")

	buf := []rune{}
	draw := func() {
		fmt.Fprint(os.Stdout, "\x1b[H\x1b[2J")
		fmt.Fprint(os.Stdout, "[mode1: alt-screen + 纯 ReadConsoleInputW]\r\n")
		fmt.Fprint(os.Stdout, "切中文输入法打字，看候选字有没有。Esc 退出。\r\n\r\n> "+string(buf))
	}
	draw()
	for {
		ke, ok := readOneKey(hIn)
		if !ok {
			return
		}
		if !ke.down {
			continue
		}
		if ke.vk == 0x1B { // Esc
			return
		}
		if ke.vk == 0x08 { // back
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
			draw()
			continue
		}
		if ke.char >= 32 || ke.char >= 0x80 {
			buf = append(buf, rune(ke.char))
			draw()
		}
	}
}

// runMode2 方案B：主屏 + 每帧把控制台光标钉在输入提示行末尾（IME 候选窗
// 依赖这个真实 caret 位置）。
func runMode2() {
	hIn, hOut, oldIn, oldOut, ok := setupRaw()
	if !ok {
		fmt.Println("stdin 不是控制台（管道/重定向），无法测试")
		return
	}
	defer restore(hIn, hOut, oldIn, oldOut)

	// 把提示固定打印在屏幕上方，之后每次按键用绝对光标定位把 caret 移到
	// 输入行末尾——关键是"用 SetConsoleCursorPosition 真的移动缓冲区光标"。
	fmt.Fprint(os.Stdout, "\x1b[2J\x1b[H")
	fmt.Fprint(os.Stdout, "[mode2: 主屏 + SetConsoleCursorPosition 钉光标]\r\n")
	fmt.Fprint(os.Stdout, "切中文输入法打字，看候选字有没有。Esc 退出。\r\n")
	// 输入锚点：第 3 行（0 基）。记下来。
	anchorRow := int16(2)

	buf := []rune{}
	redraw := func() {
		// 清掉输入行到其下若干行（候选窗会出现的地方），重画输入。
		setCursorPos(hOut, coord{0, anchorRow})
		fmt.Fprint(os.Stdout, "\x1b[K> "+string(buf))
		// 关键：把真实缓冲区光标钉到输入内容末尾，IME 候选窗就以它为锚。
		endX := int16(2 + displayWidth(buf))
		setCursorPos(hOut, coord{endX, anchorRow})
	}
	redraw()
	for {
		ke, ok := readOneKey(hIn)
		if !ok {
			fmt.Fprint(os.Stdout, "\r\n")
			return
		}
		if !ke.down {
			continue
		}
		if ke.vk == 0x1B {
			fmt.Fprint(os.Stdout, "\r\n")
			return
		}
		if ke.vk == 0x08 {
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
			redraw()
			continue
		}
		if ke.char >= 32 || ke.char >= 0x80 {
			buf = append(buf, rune(ke.char))
			redraw()
		}
	}
}

// displayWidth 粗略算宽字符占的列数（CJK 计 2）。
func displayWidth(rs []rune) int {
	w := 0
	for _, r := range rs {
		if r >= 0x1100 {
			w += 2
		} else {
			w++
		}
	}
	return w
}
