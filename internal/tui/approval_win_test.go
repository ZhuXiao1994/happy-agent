//go:build windows

package tui

import (
	"context"
	"strings"
	"testing"
)

// frameSink 把每次 Render 的输出分帧保存，便于断言"最后一帧干净"。
type frameSink struct{ frames []string }

func (f *frameSink) Write(p []byte) (int, error) {
	f.frames = append(f.frames, string(p))
	return len(p), nil
}

func (f *frameSink) last() string {
	if len(f.frames) == 0 {
		return ""
	}
	return stripANSI(f.frames[len(f.frames)-1])
}

// 里程碑 207 的核心回归：确认框答完（Enter）后，**最后一帧必须干净**——
// 之前确认框直写终端，选 x 之后还留在屏幕上和状态栏糊在一起。
func TestPromptLoopClearsBoxAfterEnter(t *testing.T) {
	fs := &frameSink{}
	s := newScreen(fs, 20, 60)
	s.status = "BAR"
	r := &REPL{scr: s}
	box := &promptBox{
		title:  "需要确认: Bash",
		label:  "目标: C:\\x",
		detail: []string{"原因: why", "[y] 允许  [x] 拒绝并停止"},
	}
	keys := []keyEvent{{down: true, char: 'x'}, {down: true, vk: vkReturn}}
	i := 0
	next := func() (keyEvent, bool) {
		if i >= len(keys) {
			return keyEvent{}, false
		}
		k := keys[i]
		i++
		return k, true
	}

	got, ok := r.promptLoop(context.Background(), box, next)
	if !ok || got != "x" {
		t.Fatalf("promptLoop = (%q,%v)，期望 (\"x\",true)", got, ok)
	}
	if s.prompt != nil {
		t.Fatal("返回后 scr.prompt 必须清空")
	}
	if len(fs.frames) < 3 {
		t.Fatalf("应有 初始帧/回显帧/清除帧 至少 3 帧，实得 %d", len(fs.frames))
	}
	first := stripANSI(fs.frames[0])
	if !strings.Contains(first, "需要确认") || !strings.Contains(first, "原因: why") {
		t.Fatalf("首帧应含确认框内容，实际:\n%s", first)
	}
	echo := stripANSI(fs.frames[1])
	if !strings.Contains(echo, "> x") {
		t.Errorf("输入回显帧应含 \"> x\"，实际:\n%s", echo)
	}
	last := fs.last()
	if strings.Contains(last, "需要确认") || strings.Contains(last, "原因: why") ||
		strings.Contains(last, "拒绝并停止") {
		t.Fatalf("答完后最后一帧不应残留确认框内容，实际:\n%s", last)
	}
}

// Esc（取消）同样要清框，并且返回 ok=false（按拒绝处理）。
func TestPromptLoopClearsBoxAfterEsc(t *testing.T) {
	fs := &frameSink{}
	s := newScreen(fs, 20, 60)
	s.status = "BAR"
	r := &REPL{scr: s}
	box := &promptBox{title: "需要确认: Write", label: "目标: a.txt", detail: []string{"[y] 允许"}}

	i := 0
	keys := []keyEvent{{down: true, vk: vkEscape}}
	next := func() (keyEvent, bool) {
		if i >= len(keys) {
			return keyEvent{}, false
		}
		k := keys[i]
		i++
		return k, true
	}
	got, ok := r.promptLoop(context.Background(), box, next)
	if ok || got != "" {
		t.Fatalf("Esc 应返回 (\"\",false)，实得 (%q,%v)", got, ok)
	}
	if s.prompt != nil {
		t.Fatal("返回后 scr.prompt 必须清空")
	}
	if last := fs.last(); strings.Contains(last, "需要确认") {
		t.Fatalf("Esc 后最后一帧不应残留确认框，实际:\n%s", last)
	}
}

// 输入超过框宽时只显示尾部，且弹窗行数固定（detail 存在时也一样）。
func TestPromptLoopDetailHeight(t *testing.T) {
	fs := &frameSink{}
	s := newScreen(fs, 20, 30)
	s.status = "BAR"
	r := &REPL{scr: s}
	box := &promptBox{
		title:  "需要确认: Bash",
		label:  "目标: " + strings.Repeat("x", 100),
		detail: []string{strings.Repeat("d", 100), strings.Repeat("e", 100)},
	}
	keys := []keyEvent{{down: true, vk: vkReturn}}
	i := 0
	during := -1
	next := func() (keyEvent, bool) {
		if i == 0 {
			during = s.outputRows() // 弹窗显示期间
		}
		if i >= len(keys) {
			return keyEvent{}, false
		}
		i++
		return keys[0], true
	}
	if _, ok := r.promptLoop(context.Background(), box, next); !ok {
		t.Fatal("Enter 应正常返回")
	}
	// 弹窗显示期间输出区行数 = 20 - (4+2) - 1 = 13。
	if during != 13 {
		t.Fatalf("带 2 行 detail 时 outputRows=%d，期望 13", during)
	}
}

// 权限确认框必须能被 context 取消：Ctrl+C 被控制台转成 SIGINT，
// 确认框收不到按键；promptLoop 要在下一轮循环检查 ctx 并退出。
func TestPromptLoopStopsOnCtxCancel(t *testing.T) {
	fs := &frameSink{}
	s := newScreen(fs, 20, 60)
	r := &REPL{scr: s}
	box := &promptBox{title: "需要确认: Bash"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	called := false
	next := func() (keyEvent, bool) {
		called = true
		return keyEvent{}, false
	}
	if _, ok := r.promptLoop(ctx, box, next); ok {
		t.Fatal("ctx 已取消时确认框应返回 ok=false")
	}
	if called {
		t.Fatal("ctx 已取消时不应再阻塞读按键")
	}
	if s.prompt != nil {
		t.Fatal("取消后 scr.prompt 必须清空")
	}
}
