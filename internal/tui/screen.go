package tui

import (
	"fmt"
	"io"
	"strings"

	"happy-agent/internal/tui/style"
)

// enterAltScreen 切到备用屏（全屏独占）并清屏、隐藏光标。
// 退出时在 defer 里调 exitAltScreen 还原主屏，之前 shell 历史一字不少。
func enterAltScreen(w io.Writer) {
	fmt.Fprint(w, "\x1b[?1049h") // 进入备用屏
	fmt.Fprint(w, "\x1b[?25l")   // 隐藏光标
	fmt.Fprint(w, "\x1b[2J\x1b[H") // 清屏归位
	flushIfPossible(w)
}

// exitAltScreen 退出备用屏，还原主屏（?1049l 会让终端把备用屏内容丢弃、
// 恢复进入前的画面），并显示光标。
func exitAltScreen(w io.Writer) {
	fmt.Fprint(w, "\x1b[?25h")   // 恢复光标显示
	fmt.Fprint(w, "\x1b[?1049l") // 退出备用屏
	flushIfPossible(w)
}

// screen 是全屏 TUI 的渲染引擎（备用屏方案）。
//
// 里程碑 199：彻底改用"备用屏 + 整屏重绘"，替代之前在**主屏**上靠 DECSTBM
// 滚动区抢最底行、用绝对定位 + 光标保存恢复硬挤状态栏的做法——那条路在
// Windows Terminal 上反复翻车（-81 高度、底栏消失、与内容混排），本质是在
// 别人的地盘（shell 主屏）里抢空间，脆弱。
//
// 备用屏（alternate screen，`\x1b[?1049h`）是 vim/less/opencode 等全屏程序的
// 标准做法：进入后程序独占整屏，退出 `\x1b[?1049l` 后主屏历史一字不少地还原。
// 画面从下到上固定分三块（行号以 H 为总高）：
//
//	┌───────────────────────────┐
//	│ 输出区（行缓冲的可视段落）  │  lines 1 .. H-inputH-barH
//	├───────────────────────────┤
//	│ 输入区（> buf + 候选）      │  倒数第 barH+inputH .. barH+1 行
//	├───────────────────────────┤
//	│ 状态栏（1 行）             │  第 H 行
//	└───────────────────────────┘
//
// 每帧"整屏重绘"：光标归位 \x1b[H，从输出区首行画到状态栏末行，每行 \x1b[K 清行尾，
// 画完把光标定位回输入行。不做增量 diff（43 行全刷毫秒级，不值得为省这点引入残留 bug）。
type screen struct {
	w io.Writer // 渲染目标（通常是 REPL.out）

	height int // 终端总行数 H
	width  int // 终端列数 W

	// lines 是输出区的完整行缓冲（含历史）。渲染时只取当前视窗那段。
	lines []string
	// curLine 是"当前正在流式输出、尚未换行"的那一行（EvTextDelta 逐字追加）。
	curLine string
	// scroll 是视窗顶部相对缓冲顶部的行偏移：0=看最新；越大=往回翻越多。
	// 实际视窗起点 = len(lines) - outputRows - scroll（见 windowStart）。
	scroll int

	// input 是当前输入行内容（已含提示符由渲染时加）；candidates 是候选列表。
	input      []rune
	candidates []string
	candSel    int
	showCands  bool

	// status 是状态栏文本（已渲染好、含 ANSI 的一段）。
	status string

	// modal 非空时进入"模态菜单"态：显示标题 + 选项列表，不显示输入行。
	// 里程碑 199：/sessions、/provider、/mode 等的 ↑↓ 菜单统一用这个渲染，
	// 不再用增量绘制（两套渲染在备用屏里必冲突）。
	modal *modalMenu

	// prompt 非空时进入"输入弹窗"态：画面中间弹一个框，框里是字段提示 + 输入。
	// 里程碑 200：/provider 编辑、/clean 确认等"要输入一段文字"的交互，用弹窗
	// 把"提示"和"输入"装在一起，不再挤在底部输入行上（那会让提示和输入串味）。
	prompt *promptBox
	// promptRow/promptCol 是最近一帧弹窗输入光标的绝对位置（1 基），Render 记录、
	// 用于把终端光标定位到弹窗输入框内。
	promptRow int
	promptCol int
}

// promptHeight 是输入弹窗占用的行数：顶边框(含标题) + label 行 + input 行 + 底边框 = 4。
// 必须与 renderPrompt 实际画的行数**严格一致**，否则输出区留白错位，
// 光标定位会整体偏移（里程碑 200 用户实测"光标停在灰色 label 行"就是这么来的）。
const promptHeight = 4

// modalMenu 是一个模态选择菜单（标题 + 选项 + 当前选中）。
type modalMenu struct {
	title string
	opts  []string
	sel   int
}

// promptBox 是一个输入弹窗（标题 + 字段提示 + 当前输入 + 是否密码）。
type promptBox struct {
	title   string
	label   string // 字段提示，如 "base_url [https://...]"
	input   []rune
	mask    bool // true 时输入显示为 *（api key 等）
}

// newScreen 创建渲染引擎。height/width<=0 时会在首次 Render 时按 0 处理（降级）。
func newScreen(w io.Writer, height, width int) *screen {
	return &screen{w: w, height: height, width: width}
}

// setSize 更新终端尺寸（初始探测或 resize 时调用）。
func (s *screen) setSize(h, w int) { s.height = h; s.width = w }

// appendLine 往输出区追加一行（模型输出、命令回显等）。追加后自动滚到底。
func (s *screen) appendLine(line string) {
	s.lines = append(s.lines, line)
	s.scroll = 0 // 有新输出就回到最新
}

// write 追加一段"流式文本"：遇到 \n 就断行入库，否则累加到 curLine。
// 模型 delta 逐字到达时用这个；命令回显也可用。
func (s *screen) write(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for _, r := range text {
		if r == '\n' {
			s.lines = append(s.lines, s.curLine)
			s.curLine = ""
			s.scroll = 0
		} else {
			s.curLine += string(r)
		}
	}
	// 有变化就回到最新视窗。
	s.scroll = 0
}

// flushCurLine 把未完成行也当作独立一行入库（一段输出结束时调用，避免悬挂）。
func (s *screen) flushCurLine() {
	if s.curLine != "" {
		s.lines = append(s.lines, s.curLine)
		s.curLine = ""
	}
}

// visibleLines 返回渲染时应显示的行（lines + 未完成 curLine）。
func (s *screen) visibleLines() []string {
	if s.curLine == "" {
		return s.lines
	}
	out := make([]string, len(s.lines)+1)
	copy(out, s.lines)
	out[len(s.lines)] = s.curLine
	return out
}

// appendText 把一段完整文本写进输出区（自动收尾当前行）。
// 末尾的单个换行不额外产生空行（"a\nb\n" 与 "a\nb" 都应是 2 行）。
func (s *screen) appendText(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" && s.curLine == "" {
		return
	}
	s.write(text)
	s.flushCurLine()
}

// pageUp / pageDown 翻页。
func (s *screen) pageUp() {
	max := len(s.lines) // 最多翻到只剩一屏
	step := s.outputRows() - 1
	if step < 1 {
		step = 1
	}
	s.scroll += step
	if s.scroll > max {
		s.scroll = max
	}
}

func (s *screen) pageDown() {
	step := s.outputRows() - 1
	if step < 1 {
		step = 1
	}
	s.scroll -= step
	if s.scroll < 0 {
		s.scroll = 0
	}
}

// statusLines 把 status 文本按换行拆成多行（支持 1~2 行状态栏）。
func (s *screen) statusLines() []string {
	if s.status == "" {
		return nil
	}
	return strings.Split(s.status, "\n")
}

// barHeight 返回状态栏占用的行数。
func (s *screen) barHeight() int {
	return len(s.statusLines())
}

// outputRows 返回输出区可用的行数（总高 - 输入区 - 状态栏）。
func (s *screen) outputRows() int {
	h := s.height
	if h <= 0 {
		return 0
	}
	inputH := 1
	if s.showCands {
		inputH += len(s.candidates)
	}
	// 模态菜单占：标题 1 行 + 选项行 + 空行 1 行。
	if s.modal != nil {
		inputH = 1 + len(s.modal.opts) + 1
	}
	// 输入弹窗占：上下边框各 1 + 提示 1 + 输入 1 + 间距 1 = 5 行（覆盖在下方）。
	if s.prompt != nil {
		inputH = promptHeight
	}
	barH := s.barHeight()
	rows := h - inputH - barH
	if rows < 1 {
		rows = 1
	}
	return rows
}

// windowStart 返回当前视窗顶部在可见行里的下标。
func (s *screen) windowStart() int {
	rows := s.outputRows()
	start := len(s.visibleLines()) - rows - s.scroll
	if start < 0 {
		start = 0
	}
	return start
}

// Render 整屏重绘一帧。
//
// 顺序（关键）：
//  1. \x1b[H 光标归位到左上角
//  2. 逐行画输出区视窗（每行 \x1b[K 清行尾，不足补空行）
//  3. 画输入区（"> buf" + 候选）
//  4. 画状态栏（最后一行）
//  5. 把光标定位回输入行、显示光标
//
// 全程隐藏光标期间绘制，避免闪烁跳字。
func (s *screen) Render() {
	if s.w == nil || s.height <= 0 {
		return
	}
	var b strings.Builder
	b.WriteString("\x1b[?25l") // 隐藏光标，避免重绘时闪
	b.WriteString("\x1b[H")    // 归位

	rows := s.outputRows()
	start := s.windowStart()
	vis := s.visibleLines()
	// 输出区：从 start 起取 rows 行；不足补空行。
	for i := 0; i < rows; i++ {
		idx := start + i
		line := ""
		if idx >= 0 && idx < len(vis) {
			line = vis[idx]
		}
		b.WriteString(truncateANSI(line, s.width)) // 超宽截断防折行
		b.WriteString("\x1b[K\r\n")                // 清行尾 + 换行
	}

	// 输入行（普通态）/ 模态菜单 / 输入弹窗。
	if s.prompt != nil {
		// 输入弹窗：边框 + 标题 + 字段提示 + 输入行。
		s.renderPrompt(&b)
	} else if s.modal != nil {
		// 模态态：标题行 + 选项列表。
		b.WriteString(style.FG(style.Muted, s.modal.title))
		b.WriteString("\x1b[K\r\n")
		for i, o := range s.modal.opts {
			if i == s.modal.sel {
				b.WriteString(style.FG(style.Accent, "▶ "+o))
			} else {
				b.WriteString("  " + o)
			}
			b.WriteString("\x1b[K\r\n")
		}
		// 提示行（↑↓ 选择 · Enter 确认 · Esc 返回）。
		b.WriteString(style.FG(style.Muted, "  ↑↓ 选择 · Enter 确认 · Esc 返回"))
		b.WriteString("\x1b[K")
	} else {
		// 普通态：提示符 + 输入内容。
		b.WriteString(style.FG(style.User, "> ") + string(s.input))
		b.WriteString("\x1b[K")
		// 候选列表（若有）。
		if s.showCands && len(s.candidates) > 0 {
			for i, c := range s.candidates {
				b.WriteString("\r\n")
				if i == s.candSel {
					b.WriteString(style.FG(style.Accent, "▶ "+c))
				} else {
					b.WriteString("  " + c)
				}
				b.WriteString("\x1b[K")
			}
		}
	}

	// 状态栏：占最底部若干行（1~2 行），逐行绘制。
	barLines := s.statusLines()
	for _, sl := range barLines {
		b.WriteString("\r\n")
		b.WriteString(sl)
		b.WriteString("\x1b[K")
	}

	// 定位光标：
	//   输入弹窗态 → 绝对定位到弹窗输入行（renderPrompt 记录了行号/列）。
	//   普通态     → 上移 候选数+状态栏 行到输入行。
	//   模态菜单态 → 不显示光标。
	barH := len(barLines)
	if s.prompt != nil {
		// 弹窗输入行绝对位置（1 基）。col 是输入内容末尾列。
		fmt.Fprintf(&b, "\x1b[%d;%dH", s.promptRow, s.promptCol)
		b.WriteString("\x1b[?25h")
	} else if s.modal == nil {
		candLines := 0
		if s.showCands {
			candLines = len(s.candidates)
		}
		up := candLines + barH
		if up > 0 {
			fmt.Fprintf(&b, "\x1b[%dA", up)
		}
		col := 2 + displayWidth(string(s.input))
		fmt.Fprintf(&b, "\x1b[%dG", col+1)
		b.WriteString("\x1b[?25h") // 显示光标
	}

	fmt.Fprint(s.w, b.String())
	flushIfPossible(s.w)
}

// flushIfPossible 若 w 带 Flush 方法就刷一下。
func flushIfPossible(w io.Writer) {
	if f, ok := w.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
}

// renderPrompt 在当前光标位置画输入弹窗（5 行）。
//
// 布局（宽 W，框内去左右边框）：
//
//	┌─ {title} ─────────────────┐
//	│ {label}                    │
//	│ > {input}                  │
//	└────────────────────────────┘
//
// 记录输入行绝对行号到 promptRow、输入末尾列到 promptCol，供光标定位。
func (s *screen) renderPrompt(b *strings.Builder) {
	W := s.width
	if W <= 0 {
		W = 40
	}
	inner := W - 2 // 去掉左右边框
	if inner < 10 {
		inner = 10
	}
	// 记录输出区已画到第几行（光标当前所在行 = outputRows()+1，1 基）。
	top := s.outputRows() + 1 // 弹窗顶边所在行

	titleLine := "─ " + s.prompt.title + " "
	b.WriteString(style.FG(style.Accent, "┌"+titleLine))
	// 补齐到筐宽。
	fill := inner + 2 - displayWidth(titleLine) - 1
	if fill > 0 {
		b.WriteString(style.FG(style.Accent, strings.Repeat("─", fill)))
	}
	b.WriteString(style.FG(style.Accent, "┐"))
	b.WriteString("\x1b[K\r\n")

	// 标签行。
	b.WriteString(style.FG(style.Accent, "│ "))
	b.WriteString(style.FG(style.Muted, padRight(s.prompt.label, inner-2)))
	b.WriteString(style.FG(style.Accent, " │"))
	b.WriteString("\x1b[K\r\n")

	// 输入行："> " + 输入（密码掩码）。
	shown := string(s.prompt.input)
	if s.prompt.mask {
		shown = strings.Repeat("*", len(s.prompt.input))
	}
	inLine := "> " + shown
	b.WriteString(style.FG(style.Accent, "│ "))
	b.WriteString(style.FG(style.User, padRight(inLine, inner-2)))
	b.WriteString(style.FG(style.Accent, " │"))
	b.WriteString("\x1b[K\r\n")

	// 底边。
	b.WriteString(style.FG(style.Accent, "└"+strings.Repeat("─", inner)+"┘"))
	b.WriteString("\x1b[K")

	// 记录输入行（第 3 行）的绝对位置：top+2。列 = 边框1 +空格1 +"> "2 + 输入宽。
	s.promptRow = top + 2
	s.promptCol = 3 + 2 + displayWidth(shown) // 左"│ "+"> "
	if s.promptCol < 1 {
		s.promptCol = 1
	}
}

// screenWriter 把 io.Writer 的写入转发到 screen 的行缓冲。
//
// 里程碑 199：让 REPL 在备用屏模式下把 r.out（*bufio.Writer）的底层换成这个，
// 于是全项目 150+ 处 `fmt.Fprint(r.out, ...)` 一行都不用改，命令/菜单/错误输出
// 自动进备用屏行缓冲，再由 Render 统一整屏绘制。
type screenWriter struct{ s *screen }

func (sw screenWriter) Write(p []byte) (int, error) {
	sw.s.write(string(p))
	return len(p), nil
}
