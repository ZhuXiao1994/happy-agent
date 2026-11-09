package tui

import (
	"bufio"
	"context"
	"strings"
	"testing"

	"happy-agent/internal/perm"
)

// 非法输入的默认行为必须是"拒绝"（安全默认），
// 且不能让用户误以为选了什么。
func TestConsoleApproverInvalidInput(t *testing.T) {
	cases := []struct {
		input string
		want  perm.Choice
		desc  string
	}{
		{"maybe\n", perm.ChoiceNo, "无法识别的词"},
		{"\n", perm.ChoiceNo, "空行"},
		{"   \n", perm.ChoiceNo, "只有空格"},
		{"1\n", perm.ChoiceNo, "数字"},
		{"Y\n", perm.ChoiceYes, "大写 Y 应接受"},
		{"  y  \n", perm.ChoiceYes, "带空格的 y 应接受"},
		{"ALWAYS\n", perm.ChoiceAlwaysDir, "大写 ALWAYS"},
		{"STOP\n", perm.ChoiceStop, "大写 STOP"},
	}
	for _, c := range cases {
		a := &ConsoleApprover{In: bufio.NewReader(strings.NewReader(c.input))}
		got := a.Approve(context.Background(), perm.ApprovalRequest{
			Tool: "Write", Target: "a.txt",
		})
		if got != c.want {
			t.Errorf("%s（输入 %q）: 应为 %v，实得 %v", c.desc, c.input, c.want, got)
		}
	}
}

// 非法输入之后必须还能继续读取下一行（不能把 reader 搞坏）。
func TestConsoleApproverRecoversAfterInvalidInput(t *testing.T) {
	a := &ConsoleApprover{In: bufio.NewReader(strings.NewReader("maybe\ny\n"))}
	ctx := context.Background()
	req := perm.ApprovalRequest{Tool: "Write", Target: "a.txt"}

	if got := a.Approve(ctx, req); got != perm.ChoiceNo {
		t.Fatalf("第一次应为 No，实得 %v", got)
	}
	if got := a.Approve(ctx, req); got != perm.ChoiceYes {
		t.Fatalf("第二次应为 Yes（reader 应可继续用），实得 %v", got)
	}
}
