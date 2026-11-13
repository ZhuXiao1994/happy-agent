//go:build windows

// imeprobe 是一个诊断小工具，用来验证「TUI 里中文输入法候选窗丢失」的
// 两种读键方式候选窗表现差异。它不是 happy 主程序的一部分，只是给你在
// 真实终端里对比用。
//
// 用法：
//
//	go run ./cmd/imeprobe mode1   # 现状：alt-screen + 纯 ReadConsoleInputW
//	go run ./cmd/imeprobe mode2   # 方案B：主屏 + 每帧 SetConsoleCursorPosition 钉光标
//	go run ./cmd/imeprobe mode3   # 诊断：查控制台窗口的 IMM 上下文 + 能否取到候选列表
//
// 进去后直接切中文输入法打几个字，观察"候选字（拼音选字框）"是否出现。
// mode3 额外在按每键后打印 ImmGetCandidateList 的结果（候选数/候选字），
// 用来判定"自绘候选窗"方案 C 是否可行。按 Esc 退出。
package main

import (
	"fmt"
	"os"
	"syscall"
	"unicode/utf16"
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
	procGetConsoleWindow        = kernel32.NewProc("GetConsoleWindow")

	imm32                     = syscall.NewLazyDLL("imm32.dll")
	procImmGetContext         = imm32.NewProc("ImmGetContext")
	procImmReleaseContext     = imm32.NewProc("ImmReleaseContext")
	procImmGetCandidateListW  = imm32.NewProc("ImmGetCandidateListW")
	procImmSetCandidateWindow = imm32.NewProc("ImmSetCandidateWindow")
	procImmGetConversionStatus = imm32.NewProc("ImmGetConversionStatus")
	procImmGetCompositionStringW = imm32.NewProc("ImmGetCompositionStringW")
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
	if mode == "mode3" {
		runMode3()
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

// runMode3 只做诊断：拿到控制台窗口 HWND，检查 IMM 输入上下文能不能挂上、
// 以及在你敲拼音时 ImmGetCandidateList 能否取到候选字。
//
// 判定：
//   - "HWND=0"       → 当前不是控制台窗口（管道/重定向），无法测
//   - "IMM context = nil" → ConHost 不把 IME 上下文暴露给控制台窗口，
//                            方案 C 自绘候选窗也走不通，只能上 TSF
//   - "cands=N"      → 能取到候选字，方案 C 可行（自己画候选条 + 选字回填）
func runMode3() {
	hwnd, _, _ := procGetConsoleWindow.Call()
	fmt.Printf("[mode3: IMM 上下文 / 候选列表诊断]\r\n")
	fmt.Printf("GetConsoleWindow HWND = 0x%X\r\n", hwnd)
	if hwnd == 0 {
		fmt.Println("HWND=0：不是控制台窗口，无法测试（请在真实 cmd / Windows Terminal 里跑）")
		return
	}
	hIn, hOut, oldIn, oldOut, ok := setupRaw()
	if !ok {
		fmt.Println("stdin 不是控制台（管道/重定向），无法测试")
		return
	}
	defer restore(hIn, hOut, oldIn, oldOut)

	himc, _, _ := procImmGetContext.Call(hwnd)
	fmt.Printf("ImmGetContext(HWND) = 0x%X %s\r\n", himc, contextState(himc))
	if himc != 0 {
		defer procImmReleaseContext.Call(hwnd, himc)
	}

	fmt.Printf("\r\n切中文输入法，打几个拼音（如 'nihao'），每按一键会打印候选情况。Esc 退出。\r\n")
	fmt.Printf("------------------------------------------------------------\r\n")

	buf := []rune{}
	for {
		ke, ok := readOneKey(hIn)
		if !ok {
			fmt.Print("\r\n")
			return
		}
		if !ke.down {
			continue
		}
		if ke.vk == 0x1B {
			fmt.Print("\r\n")
			return
		}
		if ke.vk == 0x08 {
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
		} else if ke.char >= 32 || ke.char >= 0x80 {
			buf = append(buf, rune(ke.char))
		}

		// 重新取一次上下文（IME 可能中途换输入法重建 himc）。
		h, _, _ := procImmGetContext.Call(hwnd)
		composing := dumpComposition(h)
		cands := dumpCandidates(h)
		if h != 0 {
			procImmReleaseContext.Call(hwnd, h)
		}
		fmt.Printf("key vk=0x%02X char=0x%04X | buf=%q | %s | %s\r\n",
			ke.vk, ke.char, string(buf), composing, cands)
	}
}

// contextState 给 ImmGetContext 的返回值一个可读标签。
func contextState(himc uintptr) string {
	if himc == 0 {
		return "→ nil (ConHost 未向控制台窗口暴露 IME 上下文；方案C(自绘候选窗)不可行，需上 TSF)"
	}
	return "→ OK (IME 上下文可挂，候选窗可自绘)"
}

// dumpComposition 取组合串状态，看 IME 是否正在组字。
func dumpComposition(himc uintptr) string {
	if himc == 0 {
		return "comp=<no context>"
	}
	const gcsCompStr = 0x0008
	n, _, _ := procImmGetCompositionStringW.Call(himc, gcsCompStr, 0, 0)
	if int32(n) < 0 {
		return "comp=<err>"
	}
	if n == 0 {
		return "comp=<empty>"
	}
	buf := make([]uint16, (n+1)/2)
	procImmGetCompositionStringW.Call(himc, gcsCompStr, uintptr(unsafe.Pointer(&buf[0])), n)
	return "comp=" + string(utf16ToString(buf))
}

// dumpCandidates 调 ImmGetCandidateList 两次（先取长度再取数据），打印候选。
func dumpCandidates(himc uintptr) string {
	if himc == 0 {
		return "cands=<no context>"
	}
	// 先取需要的字节数。
	n, _, _ := procImmGetCandidateListW.Call(himc, 0, 0, 0)
	if n == 0 {
		return "cands=0 (无候选列表)"
	}
	buf := make([]byte, n)
	r, _, _ := procImmGetCandidateListW.Call(himc, 0, uintptr(unsafe.Pointer(&buf[0])), n)
	if r == 0 {
		return "cands=<get failed>"
	}
	// CANDIDATELIST: dwSize(0) dwStyle(4) dwCount(8) dwSelection(12)
	//   dwPageStart(16) dwPageSize(20) dwOffset[0..]（+24 起，每 4 字节一个）
	count := *(*uint32)(unsafe.Pointer(&buf[8]))
	sel := *(*uint32)(unsafe.Pointer(&buf[12]))
	if count == 0 {
		return "cands=0"
	}
	var sb []string
	for i := uint32(0); i < count && i < 10; i++ {
		off := *(*uint32)(unsafe.Pointer(&buf[24+i*4]))
		if int(off) >= len(buf) {
			break
		}
		sb = append(sb, readWCharPtr(buf[off:]))
	}
	return fmt.Sprintf("cands=%d sel=%d %v", count, sel, sb)
}

// readWCharPtr 从 UTF-16LE 字节切片中读一个以 0 结尾的字符串。
func readWCharPtr(b []byte) string {
	var u []uint16
	for i := 0; i+1 < len(b); i += 2 {
		c := *(*uint16)(unsafe.Pointer(&b[i]))
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return utf16ToString(u)
}

func utf16ToString(u []uint16) string {
	return string(utf16.Decode(u))
}
