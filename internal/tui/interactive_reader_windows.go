//go:build windows

package tui

import (
	"fmt"
	"strings"
	"unsafe"

	"happy-agent/internal/tui/style"
)

// 逐键读行用到的额外 console 常量（GetConsoleMode/SetConsoleMode 的 proc
// 与 stdOutputHandle 复用 term_windows.go 里的定义，避免重复声明）。
const (
	enableLineInput      = 0x0002
	enableEchoInput      = 0x0004
	enableProcessedInput = 0x0001
	enableVirtualTermKey = 0x0004

	stdInputHandle = uintptr(0xFFFFFFF6) // (DWORD)-10
	stdOutputOut   = uintptr(0xFFFFFFF5) // (DWORD)-11

	keyEventType = 0x0001
	vkBack       = 0x08
	vkTab        = 0x09
	vkReturn     = 0x0D
	vkEscape     = 0x1B
	vkUp         = 0x26
	vkDown       = 0x28
)

var procReadConsoleInput = kernel32.NewProc("ReadConsoleInputW")

// getConsoleModeW/setConsoleModeW 是本文件内部的薄封装（避免与 term 层混淆）。
func getConsoleModeW(h uintptr) (uint32, bool) {
	var m uint32
	r, _, _ := procGetConsoleMode.Call(h, uintptr(unsafe.Pointer(&m)))
	return m, r != 0
}

func setConsoleModeW(h uintptr, m uint32) bool {
	r, _, _ := procSetConsoleMode.Call(h, uintptr(m))
	return r != 0
}

// INPUT_RECORD 的二进制布局（x64）：
//
//	offset 0: WORD EventType
//	offset 4: KEY_EVENT_RECORD {
//	            BOOL bKeyDown;       // +0 (4 bytes)
//	            WORD wRepeatCount;   // +4
//	            WORD wVirtualKeyCode;// +6
//	            WORD wVirtualScanCode;//+8
//	            WCHAR UnicodeChar;   // +10
//	            DWORD dwControlKeyState;//+12
//	          }  共 16 bytes
//	整条 INPUT_RECORD 20 字节，对齐到 4。
//
// 这里不解结构体（Go 的对齐规则容易踩坑），直接按偏移读原始字节。
type keyEvent struct {
	down bool
	vk   uint16
	char uint16
}

// readConsoleOneKey 读一个 INPUT_RECORD，返回关键字段；ok=false 表示读失败/EOF。
func readConsoleOneKey(h uintptr) (keyEvent, bool) {
	var raw [20]byte
	var n uint32
	r, _, _ := procReadConsoleInput.Call(
		h,
		uintptr(unsafe.Pointer(&raw[0])),
		1,
		uintptr(unsafe.Pointer(&n)),
	)
	if r == 0 || n == 0 {
		return keyEvent{}, false
	}
	evType := *(*uint16)(unsafe.Pointer(&raw[0]))
	if evType != keyEventType {
		return keyEvent{down: false}, true // 非键事件，down=false 让调用方跳过
	}
	// KEY_EVENT_RECORD 从 offset 4 开始。
	ke := raw[4:20]
	down := *(*int32)(unsafe.Pointer(&ke[0])) != 0
	vk := *(*uint16)(unsafe.Pointer(&ke[6]))
	ch := *(*uint16)(unsafe.Pointer(&ke[10]))
	return keyEvent{down: down, vk: vk, char: ch}, true
}

// readLineInteractive 以逐键方式读取一行，边输入边在下方显示命令候选。
//
// 仅在真 Windows 终端里用（Loop 已用 isInteractiveInput 判定）。
// 返回 (整行内容, 拿到的内容是否非空/有效)。
//
// 里程碑 181：这是真正的"边打边弹"。里程碑 180 的联想只在回车后处理，
// 用户敲 /mo 不打回车什么都不出现，体验上等于没有。
//
// 重绘策略（保守、稳）：每帧 `\r` + `\x1b[J`（清到屏幕底），
// 再重画 "> buf" 与候选列表。不依赖保存/恢复光标，也不依赖候选行数，
// 在各种终端高度下都不会错位。
//
// IME/非 ASCII：一旦读到非 ASCII 字符，立即还原 console 模式，把已有内容
// 连同后续整行交回，避免逐键层处理 IME 组字破坏中文输入。
func (r *REPL) readLineInteractive() (string, bool) {
	hIn, _, _ := procGetStdHandle.Call(stdInputHandle)
	hOut, _, _ := procGetStdHandle.Call(stdOutputOut)
	oldIn, okIn := getConsoleModeW(hIn)
	if !okIn {
		fmt.Fprintln(r.out, style.FG(style.Warn,
			"[逐键失败] 读取 stdin console 模式失败（句柄无效/非控制台），回退整行"))
		r.out.Flush()
		return "", false
	}
	oldOut, _ := getConsoleModeW(hOut)
	newIn := oldIn &^ (enableLineInput | enableEchoInput | enableProcessedInput)
	if !setConsoleModeW(hIn, newIn) {
		fmt.Fprintln(r.out, style.FG(style.Warn,
			"[逐键失败] SetConsoleMode 关闭行缓冲失败，回退整行"))
		r.out.Flush()
		return "", false
	}
	restoreOut := func() {
		setConsoleModeW(hIn, oldIn)
		if oldOut != 0 {
			setConsoleModeW(hOut, oldOut)
		}
	}
	defer restoreOut()
	if oldOut&enableVirtualTermKey == 0 {
		setConsoleModeW(hOut, oldOut|enableVirtualTermKey)
	}

	var buf []rune
	sel := 0           // 当前高亮的候选索引（0 起）
	selecting := false // 是否已进入"↑↓ 选择"模式（第一次回车后）
	r.renderFrameSel(buf, sel, selecting)
	for {
		ke, ok := readConsoleOneKey(hIn)
		if !ok {
			fmt.Fprint(r.out, "\r\n")
			r.out.Flush()
			return string(buf), len(buf) > 0
		}
		if !ke.down {
			continue // 非键事件或 keyup，跳过
		}
		cs := computeCompletion(string(buf))
		hasCands := len(cs.Candidates) > 0
		if sel >= len(cs.Candidates) && len(cs.Candidates) > 0 {
			sel = len(cs.Candidates) - 1
		}
		if sel < 0 {
			sel = 0
		}

		switch ke.vk {
		case vkReturn:
			// 第一次回车：若有多候选且还没进入选择 → 进入选择模式，不提交。
			// 已进入选择（或只有唯一/无候选）→ 提交 hightlight 项/原文。
			if !selecting && len(cs.Candidates) > 1 {
				selecting = true
				sel = 0
				r.renderFrameSel(buf, sel, selecting)
				continue
			}
			final := string(buf)
			if hasCands {
				final = cmdName(cs.Candidates[sel])
			}
			fmt.Fprint(r.out, "\r\x1b[J")
			fmt.Fprint(r.out, style.FG(style.User, "> ")+final+"\r\n")
			r.out.Flush()
			return final, true
		case vkUp:
			if hasCands {
				sel--
				if sel < 0 {
					sel = len(cs.Candidates) - 1 // 循环到末项
				}
				r.renderFrameSel(buf, sel, selecting)
			}
		case vkDown:
			if hasCands {
				sel++
				if sel >= len(cs.Candidates) {
					sel = 0 // 循环到首项
				}
				r.renderFrameSel(buf, sel, selecting)
			}
		case vkBack:
			if selecting {
				selecting = false // 退格退出选择，回到打字
			} else if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
			sel = 0
			r.renderFrameSel(buf, sel, selecting)
		case vkEscape:
			if selecting {
				selecting = false // Esc 退出选择模式
			} else {
				buf = buf[:0]
			}
			sel = 0
			r.renderFrameSel(buf, sel, selecting)
		case vkTab:
			if len(cs.Candidates) == 1 {
				buf = []rune(cmdName(cs.Candidates[0]))
				selecting = false
				sel = 0
			} else if pre := commonPrefix(cs.Candidates); pre != "" {
				buf = []rune(pre)
				selecting = false
				sel = 0
			}
			r.renderFrameSel(buf, sel, selecting)
		default:
			if ke.char == '\t' {
				continue
			}
			if ke.char >= 32 && ke.char < 0x7F {
				// 打字会退出选择模式并追加字符。
				selecting = false
				buf = append(buf, rune(ke.char))
				sel = 0
				r.renderFrameSel(buf, sel, selecting)
			} else if ke.char >= 0x80 {
				// IME/宽字符：交回整行。
				setConsoleModeW(hIn, oldIn)
				if oldOut != 0 {
					setConsoleModeW(hOut, oldOut)
				}
				rest, _ := r.in.ReadString('\n')
				rest = strings.TrimRight(rest, "\r\n")
				return string(buf) + string(rune(ke.char)) + rest, true
			}
		}
	}
}

// renderFrameSel 重画输入行与候选区，高亮第 sel 项；
// selecting=true 时提示"↑↓ 选择，Enter 确认，Esc 返回"。
//
// 重绘铁律（里程碑 183）：必须先清到屏幕底再从锚点重画，且画完要把光标移回
// 输入行末尾。若改成"画完不管光标"，下次 `\r`+`ESC[J` 只清最后一行，上面会累加。
// 详见 docs/15-acceptance.md「TUI 终端重绘的铁律」。
func (r *REPL) renderFrameSel(buf []rune, sel int, selecting bool) {
	var b strings.Builder
	b.WriteString("\r\x1b[J") // 回行首、清到屏幕底
	b.WriteString(style.FG(style.User, "> ") + string(buf))
	cs := computeCompletion(string(buf))
	if cs.Active && len(cs.Candidates) > 0 {
		if sel < 0 {
			sel = 0
		}
		if sel >= len(cs.Candidates) {
			sel = len(cs.Candidates) - 1
		}
		for i, c := range cs.Candidates {
			if i == sel {
				// 高亮当前项：前导 ▶ + 加重色，让"能选"一目了然。
				b.WriteString("\r\n  " + style.FG(style.Accent, "▶ "+c))
			} else {
				b.WriteString("\r\n    " + style.FG(style.Muted, c))
			}
		}
		if selecting {
			b.WriteString("\r\n  " + style.FG(style.Muted, "↑↓ 选择 · Enter 确认 · Esc 返回"))
		}
		// 回到输入行末尾：上移 (候选数 + 提示行) 行。
		up := len(cs.Candidates)
		if selecting {
			up++
		}
		for i := 0; i < up; i++ {
			b.WriteString("\x1b[A")
		}
		b.WriteString("\r")
		b.WriteString(style.FG(style.User, "> ") + string(buf))
	}
	fmt.Fprint(r.out, b.String())
	r.out.Flush()
}

// KeystrokeDiagnostic 返回逐键读取能力的诊断字符串（供 --doctor 用）。
//
// 里程碑 181 的逐键联想在真终端的可用性无法在本机沙箱自测（stdin 是管道），
// 这个函数让用户跑 `happy --doctor` 就能看出到底走的是逐键还是整行回退。
func KeystrokeDiagnostic() string {
	if !isInteractiveInput() {
		return "stdin 不是交互终端（管道/重定向）→ 使用整行读取，无逐键联想"
	}
	hIn, _, _ := procGetStdHandle.Call(stdInputHandle)
	mode, ok := getConsoleModeW(hIn)
	if !ok {
		return "无法读取 console 模式（GetConsoleMode 失败）→ 逐键联想不可用，回退整行"
	}
	return fmt.Sprintf("交互终端，console 模式 0x%x → 逐键联想可用", mode)
}

// cmdName 从 "命令  说明" 里取出命令名。
func cmdName(cand string) string {
	if idx := strings.Index(cand, "  "); idx >= 0 {
		return cand[:idx]
	}
	if idx := strings.Index(cand, " "); idx >= 0 {
		return cand[:idx]
	}
	return cand
}
