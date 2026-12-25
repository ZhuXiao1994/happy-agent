package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"happy-agent/internal/i18n"
)

// 里程碑 221：/clear 清空当前会话的对话内容（屏幕对话 + 内存历史 + 记录），
// 但保留欢迎页与会话设置。屏幕层面：旧对话消失、欢迎页还在、只留一行结果提示。
func TestClearCommandClearsDialogKeepsBanner(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: `C:\w\projA`,
		contextTokens: 321,
		recentDialog:  []ConversationLine{{Role: "user", Text: "旧的对话残留"}}}
	r, s, buf := altModeREPL(fs, 20, 80)
	s.appendLine("上一段对话的暗号 CLEAR-OLD")

	r.handleCommand("/clear")
	r.out.Flush()
	s.Render()

	got := stripANSI(buf.String())
	if strings.Contains(got, "CLEAR-OLD") || strings.Contains(got, "旧的对话残留") {
		t.Errorf("/clear 后对话区不应残留旧内容，实际:\n%s", got)
	}
	if !strings.Contains(got, "happy agent") || !strings.Contains(got, "工作区") {
		t.Errorf("/clear 应保留欢迎页，实际:\n%s", got)
	}
	if !strings.Contains(got, "已清空当前会话") {
		t.Errorf("应显示清空成功提示，实际:\n%s", got)
	}
	if !fs.cleared {
		t.Error("应调用 ClearSession")
	}
	for _, c := range fs.commands {
		if c == "NewSession" {
			t.Error("/clear 不应调用 NewSession（/new 才是另开新会话）")
		}
	}
	if r.bar.ContextUsed != 0 {
		t.Errorf("清空后底栏上下文用量应归零，实得 %d", r.bar.ContextUsed)
	}
}

// 管道/测试场景：不输出清屏控制字符，但提示与 ClearSession 调用仍在。
func TestClearCommandPiped(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/clear\n/quit\n")
	r.Loop(context.Background())

	got := out.String()
	if strings.Contains(got, "\x1b[2J") {
		t.Errorf("管道场景不应输出清屏序列，实际:\n%q", got)
	}
	if !strings.Contains(stripANSI(got), "已清空当前会话") {
		t.Errorf("管道场景仍应打印清空提示，实际:\n%s", stripANSI(got))
	}
	if !fs.cleared {
		t.Error("应调用 ClearSession")
	}
}

// 清空失败：报错，且不应假装成功（afterSessionLoad 不应执行）。
func TestClearCommandFailure(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", clearErr: errors.New("disk denied")}
	r, out := newTestREPL(fs, "/clear\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "清空失败") || !strings.Contains(got, "disk denied") {
		t.Errorf("应提示清空失败原因，实际:\n%s", got)
	}
	if strings.Contains(got, "已清空当前会话") {
		t.Errorf("失败时不应显示成功提示，实际:\n%s", got)
	}
}

// /clear 必须注册进命令注册表（联想与 /help 可见），HelpKey 有真实文案。
func TestClearRegistered(t *testing.T) {
	for _, c := range commandRegistry {
		if c.Name == "/clear" {
			help := i18n.T(c.HelpKey)
			if c.HelpKey == "" || help == c.HelpKey {
				t.Fatalf("/clear 缺少有效文案（HelpKey=%q）", c.HelpKey)
			}
			return
		}
	}
	t.Fatal("/clear 未注册进 commandRegistry")
}
