package tui

import (
	"bytes"
	"strings"
	"testing"
)

// windowStart / outputRows / pageUp / pageDown 的纯逻辑测试（不依赖终端）。
func TestScreenWindow(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 10, 80)
	s.status = "bar" // 占 1 行状态栏
	// 总高 10，输入 1 行，状态栏 1 行 → 输出区 8 行。
	if got := s.outputRows(); got != 8 {
		t.Fatalf("outputRows=%d，期望 8", got)
	}
	// 无内容时 windowStart=0。
	if got := s.windowStart(); got != 0 {
		t.Fatalf("空缓冲 windowStart=%d，期望 0", got)
	}
	// 加 20 行，视窗应显示最后 8 行（start=12），scroll=0。
	for i := 0; i < 20; i++ {
		s.appendLine("line")
	}
	if got := s.windowStart(); got != 12 {
		t.Fatalf("20 行 scroll=0 时 windowStart=%d，期望 12", got)
	}
}

func TestScreenPageUpDown(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 10, 80)
	s.status = "bar"
	for i := 0; i < 30; i++ {
		s.appendLine("l")
	}
	base := s.windowStart() // 应为 30-8=22
	if base != 22 {
		t.Fatalf("初始 windowStart=%d，期望 22", base)
	}
	s.pageUp() // 往回翻 outputRows-1=7 行 → scroll=7
	if s.scroll != 7 {
		t.Fatalf("pageUp 后 scroll=%d，期望 7", s.scroll)
	}
	if got := s.windowStart(); got != 15 {
		t.Fatalf("pageUp 后 windowStart=%d，期望 15", got)
	}
	s.pageDown()
	if s.scroll != 0 {
		t.Fatalf("pageDown 后 scroll=%d，期望 0", s.scroll)
	}
	// 加到顶也不过界。
	for i := 0; i < 100; i++ {
		s.pageUp()
	}
	if s.windowStart() != 0 {
		t.Fatalf("一直 pageUp 后 windowStart 应贴 0，实得 %d", s.windowStart())
	}
}

// 有候选时输出区行数减少。
func TestScreenOutputRowsWithCandidates(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 12, 80)
	s.status = "bar"
	s.showCands = true
	s.candidates = []string{"a", "b", "c"}
	// 12 - input(1+3) - bar(1) = 7
	if got := s.outputRows(); got != 7 {
		t.Fatalf("候选3个时 outputRows=%d，期望 7", got)
	}
}

// 整屏重绘必须：先隐藏光标、归位、含输入行与状态栏、最后显示光标。
func TestScreenRenderStructure(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, 6, 40)
	s.status = "STATUSBAR"
	s.input = []rune("hello")
	s.appendLine("OUT1")
	s.Render()

	out := buf.String()
	// 隐藏 + 归位。
	if !strings.HasPrefix(out, "\x1b[?25l\x1b[H") {
		t.Errorf("应以隐藏光标+归位开头，实得前缀: %q", out[:min(20, len(out))])
	}
	for _, want := range []string{"OUT1", "hello", "STATUSBAR"} {
		if !strings.Contains(out, want) {
			t.Errorf("重绘应含 %q，实际:\n%q", want, out)
		}
	}
	if !strings.HasSuffix(out, "\x1b[?25h") {
		t.Errorf("应以显示光标结尾，实得: %q", out[max(0, len(out)-20):])
	}
}

// appendText 按行拆分，末尾换行不产生多余空行。
func TestScreenAppendText(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 10, 80)
	s.appendText("a\nb\nc\n")
	if len(s.lines) != 3 {
		t.Fatalf("应有 3 行，实际 %d: %v", len(s.lines), s.lines)
	}
	s2 := newScreen(&bytes.Buffer{}, 10, 80)
	s2.appendText("a\n\nb")
	if len(s2.lines) != 3 || s2.lines[1] != "" {
		t.Fatalf("a\\n\\nb 应为 3 行含一个空行，实际 %v", s2.lines)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// 模态菜单态渲染：标题、选项、选中标记、隐藏光标。
func TestScreenRenderModal(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, 10, 40)
	s.status = "BAR"
	s.modal = &modalMenu{title: "选择模式:", opts: []string{"a", "b", "c"}, sel: 1}
	s.Render()
	out := buf.String()
	for _, want := range []string{"选择模式:", "a", "b", "c", "▶ b", "BAR"} {
		if !strings.Contains(out, want) {
			t.Errorf("模态渲染应含 %q，实际:\n%q", want, out)
		}
	}
	// 模态态不显示输入光标（不以 ?25h 结尾）。
	if strings.HasSuffix(out, "\x1b[?25h") {
		t.Errorf("模态态不应显示光标")
	}
}

// 模态态输出区行数 = H - (标题+选项+空行) - 状态栏。
func TestScreenOutputRowsModal(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 12, 80)
	s.status = "bar"
	s.modal = &modalMenu{title: "t", opts: []string{"1", "2", "3"}}
	// 12 - (1+3+1) - 1 = 6
	if got := s.outputRows(); got != 6 {
		t.Fatalf("模态 outputRows=%d，期望 6", got)
	}
}

// screenWriter 写入应进 screen 行缓冲（命令输出走 r.out→screenWriter 验证）。
func TestScreenWriterFeedsBuffer(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 10, 80)
	sw := screenWriter{s}
	n, err := sw.Write([]byte("hello\nworld\n"))
	if err != nil || n != 12 {
		t.Fatalf("Write 返回 (%d,%v)", n, err)
	}
	if len(s.lines) != 2 || s.lines[0] != "hello" || s.lines[1] != "world" {
		t.Fatalf("行缓冲=%v，期望 [hello world]", s.lines)
	}
}

// 输入弹窗渲染：包含标题、字段提示、输入、边框，且记录输入光标位置。
func TestScreenRenderPrompt(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, 20, 60)
	s.status = "BAR"
	s.prompt = &promptBox{title: "编辑字段", label: "base_url [当前: https://x]", input: []rune("abc")}
	s.Render()
	out := buf.String()
	for _, want := range []string{"编辑字段", "base_url", "abc", "┌", "└", "BAR"} {
		if !strings.Contains(out, want) {
			t.Errorf("弹窗渲染应含 %q，实际:\n%q", want, out)
		}
	}
	if s.promptRow <= 0 {
		t.Errorf("promptRow 应被记录，实得 %d", s.promptRow)
	}
	// 弹窗态显示光标。
	if !strings.HasSuffix(out, "\x1b[?25h") {
		t.Errorf("弹窗态应显示光标")
	}
}

// 密码字段掩码显示。
func TestScreenPromptMask(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, 20, 60)
	s.prompt = &promptBox{title: "key", label: "api_key", input: []rune("secret"), mask: true}
	s.Render()
	if strings.Contains(buf.String(), "secret") {
		t.Errorf("掩码字段不应显示明文")
	}
	if !strings.Contains(buf.String(), "******") {
		t.Errorf("掩码字段应显示为 ******")
	}
}

// 弹窗态输出区行数 = H - promptHeight - 状态栏。
func TestScreenOutputRowsPrompt(t *testing.T) {
	s := newScreen(&bytes.Buffer{}, 20, 80)
	s.status = "bar"
	s.prompt = &promptBox{title: "t", label: "l"}
	// 20 - 4(弹窗) - 1(状态栏) = 15
	if got := s.outputRows(); got != 15 {
		t.Fatalf("弹窗 outputRows=%d，期望 15", got)
	}
}

// promptRow 必须精确指向弹窗输入行：= 输出区行数 + 3（1基：边框+1, label+2, input+3）。
// 这是里程碑 200 光标错位的核心断言：promptHeight 必须与 renderPrompt 实画行数一致。
func TestScreenPromptRowAlignment(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, 20, 60)
	s.status = "BAR"
	s.prompt = &promptBox{title: "编辑", label: "x", input: []rune("v")}
	s.Render()
	outRows := s.outputRows() // 20-4-1=15
	wantRow := outRows + 3    // 15+3=18
	if s.promptRow != wantRow {
		t.Fatalf("promptRow=%d，期望 %d（输出区 %d 行 + 3）", s.promptRow, wantRow, outRows)
	}
	// promptRow 必须落在屏幕范围内（不超出 height）。
	if s.promptRow > s.height {
		t.Fatalf("promptRow=%d 超出屏幕高度 %d", s.promptRow, s.height)
	}
	// 渲染输出里，光标定位序列 \x1b[18;..H 应出现（指向输入行）。
	out := buf.String()
	loc := strings.Index(out, "\x1b[18;")
	if loc < 0 {
		t.Fatalf("应含光标定位到第 18 行的序列，实际输出:\n%q", out)
	}
}
