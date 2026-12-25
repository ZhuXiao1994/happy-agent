package tui

import (
	"context"
	"strings"

	"happy-agent/internal/i18n"
	"happy-agent/internal/perm"
)

// Approve 实现 perm.Approver（里程碑 207）。
//
// 为什么 REPL 要接管审批：
// 备用屏模式下整个画面由 screen.Render 重绘，而原来的 ConsoleApprover 直接
// 往 os.Stdout 打确认框——它盖在最后一帧上、会被终端滚动带走，答完之后也
// 没有任何东西负责擦掉它。用户实测：选 "x 拒绝并停止" 后，确认框仍留在屏幕上，
// 还和底部状态栏糊在一起。
//
// 现在：备用屏里把确认框画成 promptBox（原因/预览/选项进 detail 行），
// 由 screen.Render 统一绘制；答完立即清掉并重绘。非备用屏（整行主屏 / 管道）
// 没有整屏重绘能力，回退到原来的终端直写实现。
func (r *REPL) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	if ctx.Err() != nil {
		return perm.ChoiceNo
	}
	if r.scr == nil {
		// 非备用屏：沿用 ConsoleApprover 的直写框，但答完要把被压住的底栏
		// 重新钉回去（drawBar 在备用屏模式下是空操作）。
		r.out.Flush()
		ch := r.consoleApprover().Approve(ctx, req)
		r.out.Flush()
		r.drawBar()
		return ch
	}
	ans, ok := r.readPromptBox(ctx, r.approvalBox(req))
	if !ok {
		return perm.ChoiceNo
	}
	return approvalChoice(ans)
}

// consoleApprover 返回非备用屏使用的直写审批器（惰性创建，共用 REPL 的输入流）。
func (r *REPL) consoleApprover() *ConsoleApprover {
	if r.consoleApproverImpl == nil {
		r.consoleApproverImpl = &ConsoleApprover{In: r.in}
	}
	return r.consoleApproverImpl
}

// approvalBox 把一次权限请求装进弹窗。
func (r *REPL) approvalBox(req perm.ApprovalRequest) *promptBox {
	title := i18n.Tf("approve.title", req.Tool)
	if req.Risk == "high" {
		title += i18n.T("approve.risk")
	}
	return &promptBox{
		title:  title,
		label:  i18n.Tf("approve.target", req.Target),
		detail: r.approvalDetail(req),
	}
}

// approvalDetail 生成弹窗里 label 与输入行之间的说明行：
// 原因、预览、最后一行选项提示。行数按终端高度截断（弹窗不能把输出区挤没）。
func (r *REPL) approvalDetail(req perm.ApprovalRequest) []string {
	var body []string
	if req.Reason != "" {
		body = append(body, i18n.Tf("approve.reason", req.Reason))
	}
	if req.Preview != "" {
		body = append(body, i18n.T("approve.preview"))
		for _, l := range strings.Split(strings.ReplaceAll(req.Preview, "\r\n", "\n"), "\n") {
			if strings.TrimSpace(l) == "" {
				continue
			}
			body = append(body, "  "+l)
		}
	}
	max := r.approvalDetailLimit()
	choices := i18n.T("approve.choices")
	if max < 1 {
		return nil
	}
	if len(body)+1 > max {
		keep := max - 1
		switch {
		case keep <= 0:
			body = nil
		case len(body) > keep:
			body = append(body[:keep-1], i18n.T("approve.truncated"))
		}
	}
	return append(body, choices)
}

// approvalDetailLimit 返回弹窗最多能放几行 detail：
// 总高 - 状态栏 - 4 行固定（上下边框/label/输入）- 至少 1 行输出区。
// 同时设 12 行硬上限：确认框是用来"看一眼做决定"的，铺满整屏反而没法读。
func (r *REPL) approvalDetailLimit() int {
	max := 12
	if r.scr != nil && r.scr.height > 0 {
		if fit := r.scr.height - r.scr.barHeight() - 5; fit < max {
			max = fit
		}
	}
	if max < 0 {
		max = 0
	}
	return max
}

// approvalChoice 把用户在输入行敲的内容映射成权限决定。
// 空输入 / 无法识别 一律按拒绝处理（安全默认，与 ConsoleApprover 一致）。
func approvalChoice(s string) perm.Choice {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "y", "yes":
		return perm.ChoiceYes
	case "a", "always":
		return perm.ChoiceAlwaysDir
	case "x", "stop":
		return perm.ChoiceStop
	default:
		return perm.ChoiceNo
	}
}
