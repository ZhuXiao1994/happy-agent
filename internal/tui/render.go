package tui

import (
	"fmt"
	"os"
	"strings"

	"happy-agent/internal/tui/style"
)

// WelcomeInfo 是欢迎页要显示的信息（docs/07 §4.5）。
type WelcomeInfo struct {
	Workspace string
	Branch    string
	Changes   string
	Model     string
	LastInfo  string // 上次会话摘要，可空
	Mode      string
	Pojia     bool
}

// RenderWelcome 渲染欢迎页。
func RenderWelcome(w WelcomeInfo) string {
	var b strings.Builder
	b.WriteString(style.FG(style.Accent, style.Bold("  happy agent")) + "\n")
	b.WriteString(style.FG(style.Muted, "  ────────────────────────────────────────") + "\n")

	row := func(label, value string) {
		if value == "" {
			return
		}
		b.WriteString(fmt.Sprintf("  %s  %s\n",
			style.FG(style.ToolDone, padRight(label, 6)),
			style.FG(style.Assistant, value)))
	}
	row("工作区", w.Workspace)
	// 里程碑 161：非 git 目录下 Branch 和 Changes 都是空的，
	// `"" + "  " + ""` 得到两个空格——row() 只判断整个 value 是否为空，
	// 于是终端上出现一行只有"分支"两个字、后面空空的。
	// 这种情况应该显式说明"不是 git 仓库"，而不是留白。
	if w.Branch == "" && w.Changes == "" {
		row("分支", "（不是 git 仓库）")
	} else {
		row("分支", strings.TrimSpace(w.Branch+"  "+w.Changes))
	}
	row("模型", w.Model)
	row("上次", w.LastInfo)

	b.WriteString("\n")
	b.WriteString(style.FG(style.Muted, "  输入任务开始 · /help 命令 · /quit 退出"))
	if w.Mode != "" && w.Mode != "default" {
		b.WriteString(style.FG(style.Plan, " · 模式 "+w.Mode))
	}
	if w.Pojia {
		b.WriteString(style.FG(style.Accent, " · 🔓破甲"))
	}
	b.WriteString("\n")
	return b.String()
}

// padRight 按显示宽度右侧补空格（用 rune 计数近似，中文按 2 宽）。
func padRight(s string, w int) string {
	cur := displayWidth(s)
	if cur >= w {
		return s
	}
	return s + strings.Repeat(" ", w-cur)
}

// displayWidth 估算终端显示宽度：CJK 与全角算 2，其余算 1。
func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		if isWide(r) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

func isWide(r rune) bool {
	// CJK 统一表意文字、假名、全角符号
	return (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6)
}

// RenderStatus 渲染状态栏（docs/07 §4.4）。
// 默认态（default / workspace / read_write / 破甲关）全部省略。
func RenderStatus(mode, boundary, pojia, model string, turn, maxTurn int) string {
	var segs []string

	switch mode {
	case "plan":
		segs = append(segs, style.FG(style.Plan, "📝plan"))
	case "yolo":
		segs = append(segs, style.BG(style.Yolo, " yolo "))
	case "goal":
		segs = append(segs, style.FG(style.Goal, fmt.Sprintf("🎯%d/%d", turn, maxTurn)))
	case "loop":
		segs = append(segs, style.FG(style.Plan, "🔁loop"))
	}
	if boundary == "global" {
		segs = append(segs, style.FG(style.Warn, "·global"))
	}
	if pojia != "" && pojia != "off" {
		segs = append(segs, style.FG(style.Accent, "🔓破甲"))
	}
	if model != "" {
		segs = append(segs, style.FG(style.Muted, model))
	}
	if len(segs) == 0 {
		return ""
	}
	return "  " + strings.Join(segs, style.FG(style.Muted, " │ ")) + "\n"
}

// ansiCapable 探测终端是否支持 ANSI，默认走平台实现。
//
// 抽成变量是为了可测：go test 时 stdout 是管道，真探测会返回 false，
// 测试需要能替换成"支持"来验证 NO_COLOR/TERM 分支，或替换成"不支持"
// 来验证降级分支。
var ansiCapable = terminalSupportsANSI

// ColorEnabled 报告当前终端是否启用颜色。
//
// 判定顺序：
//  1. NO_COLOR 非空 / TERM=dumb → 禁用（no-color.org 标准）。
//  2. Windows 传统控制台不支持 ANSI → 禁用（里程碑 178：否则输出原始
//     `\x1b[38;5;Nm` 序列，屏幕上显示成 `[38;5;240m` 之类的乱码）。
//  3. 其余 → 启用。
func ColorEnabled() bool {
	if noColorEnv() {
		return false
	}
	return ansiCapable()
}

func noColorEnv() bool {
	if os.Getenv("NO_COLOR") != "" {
		return true
	}
	return os.Getenv("TERM") == "dumb"
}
