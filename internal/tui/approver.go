package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"happy-agent/internal/perm"
)

// ConsoleApprover 在终端里交互式请求确认（docs/05 §5）。
type ConsoleApprover struct {
	In *bufio.Reader
}

// NewConsoleApprover 创建终端审批器。
func NewConsoleApprover() *ConsoleApprover {
	return &ConsoleApprover{In: bufio.NewReader(os.Stdin)}
}

// Approve 阻塞直到用户决定。
func (a *ConsoleApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	risk := ""
	if req.Risk == "high" {
		risk = "  ⚠ 高风险"
	}
	fmt.Printf("\n┌─ 需要确认: %s%s\n", req.Tool, risk)
	fmt.Printf("│  目标: %s\n", req.Target)
	if req.Reason != "" {
		fmt.Printf("│  原因: %s\n", req.Reason)
	}
	if req.Preview != "" {
		fmt.Printf("│  预览:\n")
		for _, l := range strings.Split(req.Preview, "\n") {
			fmt.Printf("│    %s\n", l)
		}
	}
	fmt.Printf("└─ [y] 允许  [a] 本目录允许  [n] 拒绝  [x] 拒绝并停止: ")

	line, err := a.In.ReadString('\n')
	if err != nil {
		return perm.ChoiceNo
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return perm.ChoiceYes
	case "a", "always":
		return perm.ChoiceAlwaysDir
	case "x", "stop":
		return perm.ChoiceStop
	default:
		// 无法识别的输入按"拒绝"处理（安全默认），但要明确告诉用户——
		// 否则他以为自己选了某个选项，实际什么都没发生。
		if strings.TrimSpace(line) != "" {
			fmt.Printf("│  （未识别 %q，按拒绝处理）\n", strings.TrimSpace(line))
		}
		return perm.ChoiceNo
	}
}

// AutoApprover 总是允许（--yolo）。
type AutoApprover struct{}

// Approve 总是允许。
func (AutoApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	return perm.ChoiceYes
}

// DenyApprover 总是拒绝（非交互场景的安全默认）。
type DenyApprover struct{}

// Approve 总是拒绝。
func (DenyApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	fmt.Printf("\n[拒绝] %s %s（非交互模式，默认拒绝写入）\n", req.Tool, req.Target)
	return perm.ChoiceNo
}
