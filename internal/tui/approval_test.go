package tui

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"happy-agent/internal/perm"
)

// 用户输入到权限决定的映射（安全默认：空/无法识别一律拒绝）。
func TestApprovalChoice(t *testing.T) {
	cases := map[string]perm.Choice{
		"y": perm.ChoiceYes, "yes": perm.ChoiceYes, "Y": perm.ChoiceYes,
		"a": perm.ChoiceAlwaysDir, "always": perm.ChoiceAlwaysDir,
		"x": perm.ChoiceStop, "stop": perm.ChoiceStop,
		"n": perm.ChoiceNo, "": perm.ChoiceNo, "maybe": perm.ChoiceNo,
		"  x  ": perm.ChoiceStop,
	}
	for in, want := range cases {
		if got := approvalChoice(in); got != want {
			t.Errorf("approvalChoice(%q) = %v，期望 %v", in, got, want)
		}
	}
}

// 备用屏里的确认弹窗：标题/目标/原因/预览/选项都要进 box，且行数受终端高度限制。
func TestApprovalBoxContent(t *testing.T) {
	r := &REPL{scr: newScreen(io.Discard, 24, 80)}
	r.scr.status = "BAR"

	box := r.approvalBox(perm.ApprovalRequest{
		Tool:    "Bash",
		Target:  `C:\Users\u\Documents`,
		Reason:  "命令含环境变量路径，真实落点无法静态确认",
		Preview: "Set-Content x y\nGet-Acl z",
		Risk:    "medium",
	})
	if !strings.Contains(box.title, "Bash") {
		t.Errorf("标题应含工具名，实得 %q", box.title)
	}
	if !strings.Contains(box.label, `C:\Users\u\Documents`) {
		t.Errorf("label 应含目标，实得 %q", box.label)
	}
	joined := strings.Join(box.detail, "\n")
	for _, want := range []string{"原因", "预览", "Set-Content x y", "Get-Acl z", "[y] 允许", "[x] 拒绝并停止"} {
		if !strings.Contains(joined, want) {
			t.Errorf("detail 应含 %q，实得:\n%s", want, joined)
		}
	}

	// 弹窗总高（4 + detail）不能挤掉输出区/状态栏。
	h := 4 + len(box.detail)
	if avail := r.scr.height - r.scr.barHeight(); h > avail-1 {
		t.Fatalf("弹窗 %d 行 + 状态栏 1 行超过屏幕 %d 行（输出区会被挤没）", h, r.scr.height)
	}
	if got := r.scr.promptHeight(); got != 4 {
		t.Fatalf("未设置 prompt 时 promptHeight=%d，期望 4", got)
	}
	r.scr.prompt = box
	if got := r.scr.promptHeight(); got != 4+len(box.detail) {
		t.Fatalf("promptHeight=%d，期望 %d", got, 4+len(box.detail))
	}
}

func TestApprovalBoxHighRisk(t *testing.T) {
	r := &REPL{scr: newScreen(io.Discard, 24, 80)}
	box := r.approvalBox(perm.ApprovalRequest{Tool: "Write", Target: "a.txt", Risk: "high"})
	if !strings.Contains(box.title, "高风险") {
		t.Errorf("high risk 标题应带警示，实得 %q", box.title)
	}
}

// 小终端下 detail 行数要被截断，但选项提示必须保留在最后一行。
func TestApprovalDetailTruncatedOnShortScreen(t *testing.T) {
	r := &REPL{scr: newScreen(io.Discard, 10, 80)}
	r.scr.status = "BAR"
	var preview strings.Builder
	for i := 0; i < 20; i++ {
		preview.WriteString("line\n")
	}
	box := r.approvalBox(perm.ApprovalRequest{
		Tool: "Bash", Target: "x", Reason: "why", Preview: preview.String(),
	})
	// 10 行屏幕 - 1 行状态栏 - 5 = 最多 4 行 detail（含固定行）。
	if got := len(box.detail); got > 4 {
		t.Fatalf("detail 行数 %d 超过上限 4: %v", got, box.detail)
	}
	if len(box.detail) == 0 || !strings.Contains(box.detail[len(box.detail)-1], "[x] 拒绝并停止") {
		t.Fatalf("最后一行必须是选项提示，实得 %v", box.detail)
	}
	if 4+len(box.detail) > r.scr.height-1 {
		t.Fatalf("弹窗 %d 行仍超过屏幕（留 1 行状态栏）", 4+len(box.detail))
	}
}

// 非备用屏回退：走 ConsoleApprover 的输入流（测试里用脚本化输入），
// 结果映射必须和弹窗路径一致。
func TestApproveFallbackUsesConsoleApprover(t *testing.T) {
	r, _ := newTestREPL(&fakeSession{mode: "default", boundary: "workspace"}, "")
	r.interactive = false
	r.scr = nil
	r.in = bufio.NewReader(strings.NewReader("x\n"))

	ch := r.Approve(context.Background(), perm.ApprovalRequest{Tool: "Bash", Target: "x"})
	if ch != perm.ChoiceStop {
		t.Fatalf("输入 x 应得到 ChoiceStop，实得 %v", ch)
	}
}

// ctx 已取消时不得再问用户（直接拒绝）。
func TestApproveCtxCanceled(t *testing.T) {
	r, _ := newTestREPL(&fakeSession{mode: "default", boundary: "workspace"}, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ch := r.Approve(ctx, perm.ApprovalRequest{Tool: "Bash"}); ch != perm.ChoiceNo {
		t.Fatalf("ctx 取消应返回 No，实得 %v", ch)
	}
}

// 确认框清掉后，同一屏幕的下一帧不能再出现框里的内容（"答完还留着"的回归）。
func TestScreenPromptClearedOnNextFrame(t *testing.T) {
	var buf bytes.Buffer
	s := newScreen(&buf, 20, 60)
	s.status = "BAR"
	s.prompt = &promptBox{
		title:  "需要确认: Bash",
		label:  "目标: x",
		detail: []string{"原因: why", "[y] 允许  [x] 拒绝并停止"},
	}
	s.Render()
	first := buf.String()
	if !strings.Contains(first, "需要确认") {
		t.Fatalf("弹窗帧应含标题，实际:\n%q", first)
	}

	buf.Reset()
	s.prompt = nil
	s.Render()
	second := buf.String()
	if strings.Contains(second, "需要确认") || strings.Contains(second, "原因: why") {
		t.Fatalf("清掉 prompt 后的新帧不应残留确认框内容，实际:\n%q", second)
	}
}
