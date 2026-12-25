package tui

import (
	"bytes"
	"strings"
	"testing"
)

// 里程碑 206：输出区的长行必须折行，而不是被 truncateANSI 截断。
//
// 真实缺陷：用户第一句任务描述较长，transcript 里只显示到终端宽度就没了，
// 下一行直接是 assistant 的回答——看起来像"输入被吞了"。
func TestWrapDisplay(t *testing.T) {
	// 空行仍是一行（appendText 的空行语义依赖它）。
	if got := wrapDisplay("", 10); len(got) != 1 || got[0] != "" {
		t.Fatalf(`wrapDisplay("") = %v，期望 [""]`, got)
	}
	// 宽度未知时不折行。
	if got := wrapDisplay(strings.Repeat("x", 50), 0); len(got) != 1 {
		t.Fatalf("width<=0 不应折行，实得 %d 行", len(got))
	}
	// 12 个 CJK 字符（24 列）按 10 列折成 5/5/2。
	line := strings.Repeat("中", 12)
	rows := wrapDisplay(line, 10)
	if len(rows) != 3 {
		t.Fatalf("12 个中文字按 10 列应折成 3 行，实得 %d 行: %v", len(rows), rows)
	}
	for i, r := range rows {
		if w := displayWidth(r); w > 10 && i < len(rows)-1 {
			t.Errorf("第 %d 行超宽 %d: %q", i, w, r)
		}
	}
	if strings.Join(rows, "") != line {
		t.Errorf("折行不能丢字符：%q != %q", strings.Join(rows, ""), line)
	}
	// ASCII 20 列按 5 折成 4 行。
	rows = wrapDisplay("abcdefghijklmnopqrst", 5)
	if len(rows) != 4 || rows[0] != "abcde" || rows[3] != "pqrst" {
		t.Fatalf("ASCII 折行不对: %v", rows)
	}
}

// ANSI 颜色码不能计入宽度，也不能被折断。
func TestWrapDisplayANSI(t *testing.T) {
	line := "\x1b[38;5;48m" + "abcdef" + "\x1b[0m"
	rows := wrapDisplay(line, 3)
	if len(rows) != 2 {
		t.Fatalf("6 个字符按 3 列应折成 2 行，实得 %d: %q", len(rows), rows)
	}
	for i, r := range rows {
		if w := displayWidthANSI(r); w > 3 {
			t.Errorf("第 %d 行显示宽度 %d 超过 3: %q", i, w, r)
		}
	}
	if got := stripANSI(strings.Join(rows, "")); got != "abcdef" {
		t.Fatalf("折行后可见文本应为 abcdef，实得 %q", got)
	}
}

// 追加长行后，screen.lines 里每一行的显示宽度都不超过终端宽度；
// 原始逻辑行保留在 raw 里，resize 时能重新折行。
func TestScreenLongLineWrapsAndRewraps(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 10, 10)
	s.appendLine(strings.Repeat("a", 25))
	if len(s.raw) != 1 {
		t.Fatalf("raw 应保留 1 条逻辑行，实得 %d", len(s.raw))
	}
	if len(s.lines) != 3 {
		t.Fatalf("25 列按 10 列应折成 3 行，实得 %d: %v", len(s.lines), s.lines)
	}
	for i, l := range s.lines {
		if w := displayWidth(l); w > 10 {
			t.Errorf("第 %d 行超宽 %d: %q", i, w, l)
		}
	}
	// 变宽：重新折行后应只剩 1 行（25 <= 30）。
	s.setSize(10, 30)
	if len(s.lines) != 1 {
		t.Fatalf("加宽后应重新折成 1 行，实得 %d: %v", len(s.lines), s.lines)
	}
	// 变窄：继续重新折行。
	s.setSize(10, 6)
	if len(s.lines) != 5 {
		t.Fatalf("25 列按 6 列应折成 5 行，实得 %d: %v", len(s.lines), s.lines)
	}
}

// 流式输出（未换行的 curLine）也要按宽度折行后再参与视窗计算。
func TestScreenStreamingLineWraps(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 10, 8)
	s.write(strings.Repeat("字", 9)) // 18 列，未换行
	vis := s.visibleLines()
	if len(vis) != 3 {
		t.Fatalf("流式长行应折成 3 行，实得 %d: %v", len(vis), vis)
	}
	s.write("\n")
	if len(s.lines) != 3 || len(s.raw) != 1 {
		t.Fatalf("换行后应入库 3 行/1 条逻辑行，实得 lines=%d raw=%d", len(s.lines), len(s.raw))
	}
}

// 输入行超宽时横向滚动：显示尾部 + 前置省略号，且不折行挤掉状态栏。
func TestScreenInputScrollsHorizontally(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, 6, 20)
	s.status = "BAR"
	s.input = []rune(strings.Repeat("a", 30))
	s.Render()

	out := buf.String()
	grid, _, _ := playANSI(out, 6, 20)
	// 6 行：输出区 4 行、输入行第 5 行、状态栏第 6 行。
	if !rowContains(grid, 5, "> ") {
		t.Fatalf("第 5 行应是输入行，实际:\n%s", dumpGrid(grid))
	}
	// 直接看渲染串（playANSI 按字节演示，不能可靠比较中文/省略号）：
	// 输入行 = "> " + 显示串 + \x1b[K。
	idx := strings.LastIndex(out, "> ")
	if idx < 0 {
		t.Fatalf("渲染输出里找不到输入提示符: %q", out)
	}
	seg := out[idx:]
	if end := strings.Index(seg, "\x1b[K"); end >= 0 {
		seg = seg[:end]
	}
	if !strings.Contains(seg, "…") {
		t.Errorf("超宽输入应显示省略号，实际: %q", seg)
	}
	if !strings.Contains(seg, strings.Repeat("a", 10)) {
		t.Errorf("应显示输入尾部，实际: %q", seg)
	}
	if !rowContains(grid, 6, "BAR") {
		t.Errorf("状态栏不能被输入行挤走，实际:\n%s", dumpGrid(grid))
	}
}

// 输入弹窗内的长标题/标签/输入也不能把右边框挤到下一行。
func TestRenderPromptWidthBudget(t *testing.T) {
	const W = 40
	s := newScreen(&bytes.Buffer{}, 20, W)
	s.status = "BAR"
	s.prompt = &promptBox{
		title: strings.Repeat("标", 30),
		label: strings.Repeat("l", 80),
		input: []rune(strings.Repeat("x", 80)),
	}
	var b strings.Builder
	s.renderPrompt(&b)
	lines := strings.Split(b.String(), "\r\n")
	if len(lines) != 4 {
		t.Fatalf("弹窗应为 4 行，实得 %d", len(lines))
	}
	for i, l := range lines {
		if w := displayWidthANSI(l); w > W {
			t.Errorf("弹窗第 %d 行宽 %d 超过屏幕 %d: %q", i, w, W, l)
		}
	}
	if s.promptCol > W {
		t.Errorf("promptCol=%d 超出屏幕宽度 %d", s.promptCol, W)
	}
}

func TestFitInput(t *testing.T) {
	if got, cut := fitInput([]rune("abc"), 10); cut || got != "abc" {
		t.Fatalf("不超宽时不应裁剪: %q cut=%v", got, cut)
	}
	got, cut := fitInput([]rune(strings.Repeat("a", 30)), 10)
	if !cut {
		t.Fatal("超宽应报告裁剪")
	}
	if displayWidth(got) > 10 {
		t.Fatalf("裁剪后宽度 %d 超过 10: %q", displayWidth(got), got)
	}
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, strings.Repeat("a", 9)) {
		t.Fatalf("应保留尾部 9 个字符 + 省略号，实得 %q", got)
	}
}

func dumpGrid(grid [][]rune) string {
	var b strings.Builder
	for i, row := range grid {
		b.WriteString(strings.TrimRight(string(row), " "))
		if i != len(grid)-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}
