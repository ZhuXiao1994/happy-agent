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

	// 里程碑 197：优先用逐键读取（和 REPL 主输入同一通道），避免中文输入法组合态
	// 下回车被 IME 吃掉、bufio 永远等不到 '\n' 而卡死且 Ctrl+C 无效。
	// 逐键不可用（非 Windows / 非真控制台）时回退 bufio。
	var line string
	if l, ok := readLineKeysCtx(ctx, os.Stdout); ok {
		line = l + "\n"
	} else {
		// ctx 已取消：不能再回退到 bufio 阻塞读，否则 Ctrl+C 后确认框
		// 又挂住了（readLineKeysCtx 在非控制台/读取失败时也会返回 false）。
		if ctx.Err() != nil {
			return perm.ChoiceNo
		}
		l, err := a.In.ReadString('\n')
		if err != nil && l == "" {
			return perm.ChoiceNo
		}
		line = l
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

// AutoApprover 仅自动允许可自动批准项；任何 MustApprove 请求（破坏性命令、
// 环境变量写路径、外部 MCP 工具等）必须拒绝，绝不静默绕过（R-01）。
type AutoApprover struct{}

// Approve 对普通请求返回允许；对 MustApprove 请求返回拒绝。
func (AutoApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	if req.MustApprove {
		return perm.ChoiceNo
	}
	return perm.ChoiceYes
}

// DenyApprover 总是拒绝（非交互场景的安全默认）。
type DenyApprover struct{}

// Approve 总是拒绝。
func (DenyApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	// 措辞要准：不是所有需要确认的工具都"写入"——
	// MCP 工具（如 ping）既不读也不写文件，说"默认拒绝写入"会误导。
	// Target 与 Tool 相同时不重复打印（MCP 工具的 target 就是工具名）。
	what := req.Target
	if what == req.Tool || what == "" {
		what = ""
	}
	if what != "" {
		fmt.Printf("\n[拒绝] %s %s（非交互模式，默认拒绝）\n", req.Tool, what)
	} else {
		fmt.Printf("\n[拒绝] %s（非交互模式，默认拒绝）\n", req.Tool)
	}
	return perm.ChoiceNo
}
