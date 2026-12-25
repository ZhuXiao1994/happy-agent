package tui

import (
	"bufio"
	"context"
	"strings"
	"testing"

	"happy-agent/internal/perm"
)

// 验证 ConsoleApprover 对各类输入的处理（不依赖真实终端）。
func TestConsoleApproverChoices(t *testing.T) {
	cases := []struct {
		input string
		want  perm.Choice
	}{
		{"y\n", perm.ChoiceYes},
		{"yes\n", perm.ChoiceYes},
		{"a\n", perm.ChoiceAlwaysDir},
		{"n\n", perm.ChoiceNo},
		{"x\n", perm.ChoiceStop},
		{"whatever\n", perm.ChoiceNo}, // 默认拒绝
		{"\n", perm.ChoiceNo},         // 空输入默认拒绝
	}
	for _, c := range cases {
		a := &ConsoleApprover{In: bufio.NewReader(strings.NewReader(c.input))}
		got := a.Approve(context.Background(), perm.ApprovalRequest{
			Tool: "Edit", Target: "/tmp/a.go", Reason: "测试", Preview: "- a\n+ b",
		})
		if got != c.want {
			t.Errorf("输入 %q => %v, 期望 %v", c.input, got, c.want)
		}
	}
}

// EOF（stdin 关闭）时应默认拒绝，不能 panic 或阻塞。
func TestConsoleApproverEOF(t *testing.T) {
	a := &ConsoleApprover{In: bufio.NewReader(strings.NewReader(""))}
	got := a.Approve(context.Background(), perm.ApprovalRequest{Tool: "Write", Target: "x"})
	if got != perm.ChoiceNo {
		t.Fatalf("EOF 应默认拒绝，实得 %v", got)
	}
}

// 高风险与 MustApprove 请求的审批器行为验证。
func TestAutoAndDenyApprovers(t *testing.T) {
	if got := (AutoApprover{}).Approve(context.Background(), perm.ApprovalRequest{}); got != perm.ChoiceYes {
		t.Fatal("AutoApprover 对可自动批准项应允许")
	}
	if got := (AutoApprover{}).Approve(context.Background(), perm.ApprovalRequest{
		Tool: "Bash", Target: "git reset --hard", MustApprove: true,
	}); got != perm.ChoiceNo {
		t.Fatal("R-01：AutoApprover 对 MustApprove 请求必须拒绝，不得静默放行")
	}
	if got := (DenyApprover{}).Approve(context.Background(), perm.ApprovalRequest{}); got != perm.ChoiceNo {
		t.Fatal("DenyApprover 应总是拒绝")
	}
}
