//go:build windows

package tui

import (
	"fmt"
	"strings"

	"happy-agent/internal/tui/style"
)

// selectMenu 用 ↑↓ 在选项间移动、Enter 确认、Esc 取消，返回选中下标。
//
// 这是"像 /mode 一样上下选"的核心交互（里程碑 183）。
// 仅在逐键可用时由调用方启用；不可用时调用方退回数字输入。
//
// 返回 (idx, ok, canceled)：
//   - ok=true            → 选中 idx；
//   - ok=false,canceled=true  → **用户按了 Esc/Ctrl+C**，整条命令应当作罢；
//   - ok=false,canceled=false → 菜单不可用（非控制台/设置失败），调用方退回数字选择。
//
// 这个区分是必须的（里程碑 219）：原来 Esc 与"不可用"都返回 false，调用方于是
// 打印"输入编号"并继续读一行——用户按 Esc 后敲的 `/quit` 正好被那行读走，
// 表现为"要按两次 /quit 才退出"。
func (r *REPL) selectMenu(title string, options []string, def int) (int, bool, bool) {
	if len(options) == 0 {
		return 0, false, false
	}
	// 备用屏模式：用 modal 覆盖层 + 整屏重绘（里程碑 199）。
	// 与旧增量绘制彻底分道，避免两套渲染在备用屏里打架。
	if r.scr != nil {
		return r.selectMenuAlt(title, options, def)
	}
	hIn, _, _ := procGetStdHandle.Call(stdInputHandle)
	hOut, _, _ := procGetStdHandle.Call(stdOutputOut)
	oldIn, okIn := getConsoleModeW(hIn)
	if !okIn {
		fmt.Fprintln(r.out, style.FG(style.Warn,
			"[菜单] 取 stdin console 模式失败（stdin 非控制台句柄），退回数字选择"))
		r.out.Flush()
		return 0, false, false
	}
	oldOut, _ := getConsoleModeW(hOut)
	newIn := oldIn &^ (enableLineInput | enableEchoInput | enableProcessedInput)
	if !setConsoleModeW(hIn, newIn) {
		fmt.Fprintln(r.out, style.FG(style.Warn,
			"[菜单] SetConsoleMode 关闭行缓冲失败，退回数字选择"))
		r.out.Flush()
		return 0, false, false
	}
	defer func() {
		setConsoleModeW(hIn, oldIn)
		if oldOut != 0 {
			setConsoleModeW(hOut, oldOut)
		}
	}()
	if oldOut&enableVirtualTermKey == 0 {
		setConsoleModeW(hOut, oldOut|enableVirtualTermKey)
	}

	sel := def
	if sel < 0 || sel >= len(options) {
		sel = 0
	}
	// menuLines 记录上一次画了多少行，重画前先上移把旧内容清掉，
	// 否则每按一次键就会在下方再叠一份（用户实测的"累加"bug）。
	menuLines := 0
	draw := func() {
		menuLines = r.drawMenu(title, options, sel, menuLines)
	}
	draw()
	for {
		ke, ok := readConsoleOneKey(hIn)
		if !ok {
			return 0, false, false
		}
		if !ke.down {
			continue
		}
		switch ke.vk {
		case vkReturn:
			r.clearMenu(menuLines)
			// quietMenu：调用方会自己打更完整的结果，这里不再回显选项原文。
			if !r.quietMenu {
				fmt.Fprint(r.out, style.FG(style.User, "> ")+options[sel]+"\r\n")
			}
			r.out.Flush()
			return sel, true, false
		case vkUp:
			sel--
			if sel < 0 {
				sel = len(options) - 1
			}
			draw()
		case vkDown:
			sel++
			if sel >= len(options) {
				sel = 0
			}
			draw()
		case vkEscape:
			r.clearMenu(menuLines)
			r.out.Flush()
			return 0, false, true
		}
	}
}

// clearMenu 把光标上移 n 行回到菜单起点并清到屏幕底。
func (r *REPL) clearMenu(n int) {
	var b strings.Builder
	b.WriteString("\r")
	for i := 0; i < n; i++ {
		b.WriteString("\x1b[A\r") // 上移一行、回行首
	}
	b.WriteString("\x1b[J") // 清到屏幕底
	fmt.Fprint(r.out, b.String())
	r.out.Flush()
}

// drawMenu 画标题 + 选项列表，高亮 sel；先清掉 prev 行旧内容。
// 返回本次画出的行数（供下次清除）。
//
// 为什么必须传 prev 并先上移：`\r` 只回当前行行首、`ESC[J` 只清当前行到屏幕底，
// 画完多行后光标停在最后一行，若不先上移 prev 行，上面的旧行清不掉，每按一次键
// 就多叠一份（里程碑 183 用户实测三层菜单）。详见 docs/15-acceptance.md
// 「TUI 终端重绘的铁律」。改这里务必保留 prev 上移，并跑 TestDrawMenuClearsPreviousLines。
func (r *REPL) drawMenu(title string, options []string, sel int, prev int) int {
	var b strings.Builder
	// 先回到菜单起点并清屏。
	b.WriteString("\r")
	for i := 0; i < prev; i++ {
		b.WriteString("\x1b[A\r")
	}
	b.WriteString("\x1b[J")

	lines := 0
	if title != "" {
		b.WriteString(style.FG(style.Accent, title) + "\r\n")
		lines++
	}
	for i, o := range options {
		if i == sel {
			b.WriteString(style.FG(style.Accent, "  ▶ "+o) + "\r\n")
		} else {
			b.WriteString(style.FG(style.Muted, "    "+o) + "\r\n")
		}
		lines++
	}
	b.WriteString(style.FG(style.Muted, "  ↑↓ 选择 · Enter 确认 · Esc 取消") + "\r\n")
	lines++
	fmt.Fprint(r.out, b.String())
	r.out.Flush()
	return lines
}

// selectMenuAlt 是备用屏模式的 ↑↓ 菜单：设置 scr.modal 后整屏重绘，
// 逐键改选中项、Enter 确认、Esc 取消。返回 (idx, ok)。
func (r *REPL) selectMenuAlt(title string, options []string, def int) (int, bool, bool) {
	hIn, _, _ := procGetStdHandle.Call(stdInputHandle)
	oldIn, okIn := getConsoleModeW(hIn)
	if !okIn {
		return 0, false, false
	}
	newIn := oldIn &^ (enableLineInput | enableEchoInput)
	newIn |= enableProcessedInput
	if !setConsoleModeW(hIn, newIn) {
		return 0, false, false
	}
	defer setConsoleModeW(hIn, oldIn)

	sel := def
	if sel < 0 || sel >= len(options) {
		sel = 0
	}
	r.scr.modal = &modalMenu{title: title, opts: options, sel: sel}
	defer func() { r.scr.modal = nil }()
	r.scr.Render()

	for {
		ke, ok := readConsoleOneKey(hIn)
		if !ok {
			return 0, false, false
		}
		if !ke.down {
			continue
		}
		switch ke.vk {
		case vkReturn:
			r.scr.modal = nil
			// 回显选择结果到输出区（quietMenu 时由调用方自己打结果）。
			if !r.quietMenu {
				r.scr.write(style.FG(style.User, "> "+options[sel]) + "\n")
			}
			r.scr.Render()
			return sel, true, false
		case vkUp:
			sel--
			if sel < 0 {
				sel = len(options) - 1
			}
			r.scr.modal.sel = sel
			r.scr.Render()
		case vkDown:
			sel++
			if sel >= len(options) {
				sel = 0
			}
			r.scr.modal.sel = sel
			r.scr.Render()
		case vkEscape:
			r.scr.modal = nil
			r.scr.Render()
			return 0, false, true
		case 0x43: // Ctrl+C
			if ke.ctrl {
				r.scr.modal = nil
				r.scr.Render()
				return 0, false, true
			}
		}
	}
}
