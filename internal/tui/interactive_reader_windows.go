//go:build windows

package tui

import (
	"context"
	"fmt"
	"io"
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
var procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")

const (
	waitObject0 = 0
	waitTimeout = 0x102
	waitFailed  = 0xFFFFFFFF
	waitPollMS  = 100
)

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
	ctrl bool // 是否按住 Ctrl（dwControlKeyState 的 LEFT/RIGHT_CTRL_PRESSED）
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
	// dwControlKeyState 在 KEY_EVENT_RECORD 的 +12（ke 内偏移 12）。
	ctrlState := *(*uint32)(unsafe.Pointer(&ke[12]))
	const leftCtrl, rightCtrl = 0x0008, 0x0004
	ctrl := ctrlState&(leftCtrl|rightCtrl) != 0
	return keyEvent{down: down, vk: vk, char: ch, ctrl: ctrl}, true
}

// readConsoleOneKeyWait 等待按键，同时允许 context 取消。
//
// 权限确认框原来直接阻塞在 ReadConsoleInputW 上：Ctrl+C 被控制台
// 处理成 SIGINT（enableProcessedInput），确认框收不到按键，于是
// "第一次 Ctrl+C 取消 turn" 之后确认框仍挂着，REPL 永远回不到输入。
// 控制台输入句柄是 waitable 的，所以每 100ms 检查一次 ctx。
func readConsoleOneKeyWait(ctx context.Context, h uintptr) (keyEvent, bool) {
	for {
		if ctx.Err() != nil {
			return keyEvent{}, false
		}
		r, _, _ := procWaitForSingleObject.Call(h, waitPollMS)
		switch r {
		case waitObject0:
			return readConsoleOneKey(h)
		case waitTimeout:
			continue
		case waitFailed:
			// 某些被重定向/非控制台句柄不可等待：退回阻塞读，
			// 至少保持原有行为，不在这里伪装成已取消。
			return readConsoleOneKey(h)
		default:
			return readConsoleOneKey(h)
		}
	}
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
	// 保留 enableProcessedInput：这一位置位时，IME 组合上屏后的完整字符才会以
	// KEY_EVENTW 的 UnicodeChar 送达；清掉它中文输入法组字阶段完全收不到事件。
	// 只关行缓冲和回显，让 ReadConsoleInputW 逐键拿到字符。
	newIn := oldIn &^ (enableLineInput | enableEchoInput)
	newIn |= enableProcessedInput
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
			// 已知缺陷（里程碑 189）：/mode 是 /model 的前缀，敲完整 "/mode"
			// 后候选里仍有 [/mode /model] 两项，旧逻辑见候选>1 就进"选择"，
			// 导致用户按回车被迫在 /mode、/model 之间选，而不是执行 /mode。
			// 修法：输入已精确等于某个完整命令时，直接提交，不进候选选择。
			if isExactCommand(strings.TrimSpace(string(buf))) {
				final := strings.TrimSpace(string(buf))
				fmt.Fprint(r.out, "\r\x1b[J")
				fmt.Fprint(r.out, style.FG(style.User, "> ")+final+"\r\n")
				r.out.Flush()
				return final, true
			}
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
			// 里程碑 214：Tab 只做"能唯一确定"的补全；补不动就保持原样，
			// 候选列表照旧展示，用户继续 ↑↓ 选（不再把公共前缀当成唯一手段，
			// 否则 "/ex" 这种旧逻辑下候选里混进别名 /quit 的场景会变成空操作）。
			if name := tabComplete(cs); name != "" {
				buf = []rune(name)
			}
			selecting = false
			sel = 0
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
				// 宽字符（CJK 等）：IME 上屏后 UnicodeChar 直接送达，正常 append。
				// 保留 enableProcessedInput 后，组合阶段的拼音由 IME 内部消化，
				// 这里只会收到已上屏的完整汉字，直接进 buf 即可，无需切回行模式。
				selecting = false
				buf = append(buf, rune(ke.char))
				sel = 0
				r.renderFrameSel(buf, sel, selecting)
			}
		}
	}
}

// readLineRaw 以逐键方式读取一行朴素输入（无候选补全），用于 /sessions、
// /provider 等的"yes 确认 / 编号输入"这类二次交互。
//
// 里程碑 195：这些确认原来走 r.in.ReadString('\n')（bufio 行读取）。在真终端
// 里主输入用 ReadConsoleInputW 逐键、确认却用 bufio，两者抢占同一 stdin，且
// 中文输入法组合态下回车被 IME 消费、bufio 永远等不到 '\n' → 卡死且 Ctrl+C 无效。
// 改为与主输入相同的逐键通道，IME 上屏字符正常送达，Ctrl+C 也能被检测退出。
//
// 返回 (line, ok)：ok=false 表示 Esc/Ctrl+C/读取失败/EOF，调用方应视为取消。
func (r *REPL) readLineRaw() (string, bool) {
	return readLineKeys(r.out)
}

// readLineKeys 是逐键读一行的包级实现（不含候选补全），供 REPL.readLineRaw
// 与 ConsoleApprover 等所有"要用户输入一行"的地方共用。
//
// 里程碑 197：把这段逻辑从 REPL 方法抽成包级函数，让权限确认（ConsoleApprover）
// 也能复用——它原来用 bufio.ReadString，在中文输入法下同样会卡死。
//
// 参数 w 是回显目标（REPL 传自己的 bufio.Writer，审批器传 os.Stdout）。
// 返回 (line, ok)：ok=false 表示 Esc/Ctrl+C/读取失败/EOF，调用方视为取消。
func readLineKeys(w io.Writer) (string, bool) {
	return readLineKeysCtx(context.Background(), w)
}

// readLineKeysCtx 是 readLineKeys 的 ctx 版本：确认框在等待用户输入时
// 也能被 Ctrl+C 取消（ConsoleApprover 走这条路径）。
func readLineKeysCtx(ctx context.Context, w io.Writer) (string, bool) {
	hIn, _, _ := procGetStdHandle.Call(stdInputHandle)
	hOut, _, _ := procGetStdHandle.Call(stdOutputOut)
	oldIn, okIn := getConsoleModeW(hIn)
	if !okIn {
		return "", false // 非真控制台（管道/重定向）：调用方应回退 bufio
	}
	oldOut, _ := getConsoleModeW(hOut)
	newIn := oldIn &^ (enableLineInput | enableEchoInput)
	newIn |= enableProcessedInput
	if !setConsoleModeW(hIn, newIn) {
		return "", false
	}
	restore := func() {
		setConsoleModeW(hIn, oldIn)
		if oldOut != 0 {
			setConsoleModeW(hOut, oldOut)
		}
	}
	defer restore()

	var buf []rune
	// 不擦整行（提示行是调用方在同一行打印的），只做"追加字符 / 退格消字"。
	// 逐字符追加回显：新字符直接打；退格用 "\b \b" 擦掉上一个字符。
	for {
		ke, ok := readConsoleOneKeyWait(ctx, hIn)
		if !ok {
			fmt.Fprint(w, "\r\n")
			flushWriter(w)
			if ctx.Err() != nil {
				return "", false // 取消优先于"已经输入了半行"
			}
			return string(buf), len(buf) > 0
		}
		if !ke.down {
			continue
		}
		switch ke.vk {
		case vkReturn:
			fmt.Fprint(w, "\r\n")
			flushWriter(w)
			return string(buf), true
		case vkEscape:
			fmt.Fprint(w, "\r\n")
			flushWriter(w)
			return "", false
		case vkBack:
			if len(buf) > 0 {
				last := buf[len(buf)-1]
				buf = buf[:len(buf)-1]
				// 宽字符（中文）占 2 列，退格两次擦净。
				if isWide(last) {
					fmt.Fprint(w, "\b\b  \b\b")
				} else {
					fmt.Fprint(w, "\b \b")
				}
				flushWriter(w)
			}
		default:
			if ke.vk == 0x43 && ke.ctrl { // Ctrl+C
				fmt.Fprint(w, "\r\n")
				flushWriter(w)
				return "", false
			}
			if ke.char == '\r' {
				fmt.Fprint(w, "\r\n")
				flushWriter(w)
				return string(buf), true
			}
			if ke.char == 3 { // ETX = Ctrl+C
				fmt.Fprint(w, "\r\n")
				flushWriter(w)
				return "", false
			}
			if ke.char >= 32 || ke.char >= 0x80 { // 可打印 ASCII 与宽字符（中文）
				buf = append(buf, rune(ke.char))
				fmt.Fprint(w, string(rune(ke.char))) // 直接回显该字符
				flushWriter(w)
			}
		}
	}
}

// flushWriter 若 w 带 Flush 方法就刷一下（bufio.Writer 需要，os.Stdout 不需要）。
func flushWriter(w io.Writer) {
	if f, ok := w.(interface{ Flush() error }); ok {
		_ = f.Flush()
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
	// 里程碑 190：\x1b[J 会清到屏幕底，把最底行状态栏一起擦掉。
	// 重绘完立刻补画底栏，保证打字时底栏也在（否则一敲键就消失）。
	r.drawBar()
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

// 备用屏读行额外的虚拟键码（PgUp/PgDn）。
const (
	vkPageUp   = 0x21
	vkPageDown = 0x22
)

// readLineAlt 是备用屏全屏模式下的逐键读行。
//
// 里程碑 199：与旧 readLineInteractive 的区别——旧的直接往主屏增量画提示符/候选；
// 这里把输入内容、候选同步到 r.scr，然后 r.scr.Render() 整屏重绘，输入区由渲染器画。
// PgUp/PgDn 翻看输出区历史（不改变输入内容）。
//
// console 模式：关行缓冲+回显，**保留 enableProcessedInput**（IME 上屏必需）。
// 返回 (line, ok)：ok=false 表示 Ctrl+C/读取失败/EOF（退出本轮循环）。
func (r *REPL) readLineAlt(ctx context.Context) (string, bool) {
	hIn, _, _ := procGetStdHandle.Call(stdInputHandle)
	oldIn, okIn := getConsoleModeW(hIn)
	if !okIn {
		return "", false
	}
	newIn := oldIn &^ (enableLineInput | enableEchoInput)
	newIn |= enableProcessedInput
	if !setConsoleModeW(hIn, newIn) {
		return "", false
	}
	defer setConsoleModeW(hIn, oldIn)

	return r.lineAltLoop(ctx, func() (keyEvent, bool) { return readConsoleOneKey(hIn) })
}

// lineAltLoop 是 readLineAlt 的"按键 → 屏幕"循环；按键来源由参数注入。
//
// 里程碑 214：把循环抽出来，才能在沙箱里用假按键序列复现用户报的场景
// （"/ex 按 Tab 补不出来"），断言补全后输入行真的变成 /export——
// 纯函数单测只能证明 tabComplete 算对了，证明不了逐键路径里"接上了"。
func (r *REPL) lineAltLoop(ctx context.Context, next func() (keyEvent, bool)) (string, bool) {
	var buf []rune
	sel := 0
	selecting := false
	syncInput := func() {
		r.scr.input = buf
		cs := computeCompletion(string(buf))
		r.scr.showCands = cs.Active && len(cs.Candidates) > 0
		if r.scr.showCands {
			if sel >= len(cs.Candidates) {
				sel = len(cs.Candidates) - 1
			}
			if sel < 0 {
				sel = 0
			}
			r.scr.candidates = cs.Candidates
			r.scr.candSel = sel
		}
	}
	syncInput()
	r.scr.Render()

	for {
		ke, ok := next()
		if !ok {
			return "", false
		}
		if !ke.down {
			continue
		}
		if ctx.Err() != nil {
			return "", false
		}
		cs := computeCompletion(string(buf))
		hasCands := cs.Active && len(cs.Candidates) > 0

		switch ke.vk {
		case vkReturn:
			// 精确命令直接提交（规避 /mode 是 /model 前缀的问题）。
			if isExactCommand(strings.TrimSpace(string(buf))) {
				r.scr.input = nil
				r.scr.showCands = false
				return strings.TrimSpace(string(buf)), true
			}
			if !selecting && hasCands && len(cs.Candidates) > 1 {
				selecting = true
				sel = 0
				syncInput()
				r.scr.Render()
				continue
			}
			final := string(buf)
			if hasCands {
				final = cmdName(cs.Candidates[sel])
			}
			r.scr.input = nil
			r.scr.showCands = false
			return final, true
		case vkUp:
			if hasCands {
				sel--
				if sel < 0 {
					sel = len(cs.Candidates) - 1
				}
				syncInput()
				r.scr.Render()
			}
		case vkDown:
			if hasCands {
				sel++
				if sel >= len(cs.Candidates) {
					sel = 0
				}
				syncInput()
				r.scr.Render()
			}
		case vkPageUp:
			r.scr.pageUp()
			r.scr.Render()
		case vkPageDown:
			r.scr.pageDown()
			r.scr.Render()
		case vkBack:
			if selecting {
				selecting = false
			} else if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
			sel = 0
			syncInput()
			r.scr.Render()
		case vkEscape:
			if selecting {
				selecting = false
			} else {
				buf = buf[:0]
			}
			sel = 0
			syncInput()
			r.scr.Render()
		case vkTab:
			// 同旧读行器：只做能唯一确定的补全（见 tabComplete 注释）。
			if name := tabComplete(cs); name != "" {
				buf = []rune(name)
			}
			selecting = false
			sel = 0
			syncInput()
			r.scr.Render()
		default:
			if ke.vk == 0x43 && ke.ctrl { // Ctrl+C
				r.scr.input = nil
				r.scr.showCands = false
				return "", false
			}
			if ke.char >= 32 || ke.char >= 0x80 { // 可打印 + 宽字符（中文）
				selecting = false
				buf = append(buf, rune(ke.char))
				sel = 0
				syncInput()
				r.scr.Render()
			}
		}
	}
}

// readPrompt 是备用屏模式下的"输入弹窗"逐键读取。
func (r *REPL) readPrompt(title, label, def string, mask bool) (string, bool) {
	return r.readPromptBox(context.Background(), &promptBox{title: title, label: label, input: []rune(def), mask: mask})
}

// readPromptBox 是弹窗读取的通用实现（里程碑 200/207）。
//
// 里程碑 200：把字段提示(label)和输入装进屏幕里的弹窗（scr.prompt），
// 逐键输入只更新弹窗内 input，主输入行不动——解决"提示与输入挤在同一输入行、
// 逻辑串味"的问题。Enter 返回输入内容；Esc/Ctrl+C 返回 ok=false（取消）。
//
// 里程碑 207：accept 也用同一套弹窗（detail 行放原因/预览/选项）。返回前
// **立即把弹窗从屏幕清掉并重绘**——之前权限确认框直写终端，答完（尤其是选
// "拒绝并停止"）后框还留在屏幕上，和状态栏糊在一起。
func (r *REPL) readPromptBox(ctx context.Context, box *promptBox) (string, bool) {
	hIn, _, _ := procGetStdHandle.Call(stdInputHandle)
	oldIn, okIn := getConsoleModeW(hIn)
	if !okIn {
		return "", false
	}
	newIn := oldIn &^ (enableLineInput | enableEchoInput)
	newIn |= enableProcessedInput
	if !setConsoleModeW(hIn, newIn) {
		return "", false
	}
	defer setConsoleModeW(hIn, oldIn)

	return r.promptLoop(ctx, box, func() (keyEvent, bool) { return readConsoleOneKeyWait(ctx, hIn) })
}

// promptLoop 是弹窗的"渲染 + 按键"循环。按键来源用参数注入，
// 便于测试验证"答完立即擦掉弹窗"（里程碑 207），不必依赖真终端。
func (r *REPL) promptLoop(ctx context.Context, box *promptBox, next func() (keyEvent, bool)) (string, bool) {
	r.scr.prompt = box
	defer func() {
		r.scr.prompt = nil
		r.scr.Render() // 立即擦掉弹窗，不等下一个事件
	}()
	r.scr.Render()

	for {
		if ctx.Err() != nil {
			return "", false
		}
		ke, ok := next()
		if !ok {
			return "", false
		}
		if !ke.down {
			continue
		}
		switch ke.vk {
		case vkReturn:
			return string(box.input), true
		case vkEscape:
			return "", false
		case vkBack:
			if len(box.input) > 0 {
				box.input = box.input[:len(box.input)-1]
				r.scr.Render()
			}
		default:
			if ke.vk == 0x43 && ke.ctrl { // Ctrl+C
				return "", false
			}
			if ke.char >= 32 || ke.char >= 0x80 { // 可打印 + 宽字符（中文）
				box.input = append(box.input, rune(ke.char))
				r.scr.Render()
			}
		}
	}
}
