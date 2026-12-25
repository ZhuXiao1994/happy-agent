package tui

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"
)

// altModeREPL 造一个"备用屏"模式的 REPL：整屏内容都能从 buf 里断言。
//
// banner 参数模拟可重画的欢迎页（测试里用固定文本，但每次调用都会重新读一次
// fs 的状态，用来验证"重画时拿的是当前信息"）。
func altModeREPL(fs *fakeSession, h, w int) (*REPL, *screen, *bytes.Buffer) {
	var buf bytes.Buffer
	s := newScreen(&buf, h, w)
	s.status = "BAR"
	r := New(fs, "")
	r.scr = s
	r.out = bufio.NewWriter(screenWriter{s})
	r.BannerFn = func() string {
		return "  happy agent\n  工作区  BANNER@" + fs.wsRoot + "\n  模型    mock\n"
	}
	s.Render()
	buf.Reset()
	return r, s, &buf
}

// /new 要清掉**上一段对话**，但欢迎页（工作区/分支/模型）必须留着。
//
// 用户实测原话："清屏是清理对话，不是什么都清理掉"——第一版把欢迎页也清了。
func TestNewClearsDialogButKeepsBanner(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, s, buf := altModeREPL(fs, 20, 60)
	s.appendLine("上一段对话的暗号 ALPHA")
	s.appendLine("助手回答")

	r.handleCommand("/new")
	r.out.Flush()
	s.Render()

	got := stripANSI(buf.String())
	if strings.Contains(got, "ALPHA") || strings.Contains(got, "助手回答") {
		t.Errorf("/new 后对话区不应残留上一段对话，实际:\n%s", got)
	}
	if !strings.Contains(got, "happy agent") || !strings.Contains(got, "工作区") {
		t.Errorf("/new 后应保留欢迎页，实际:\n%s", got)
	}
	if !strings.Contains(got, "已开始新对话") {
		t.Errorf("/new 后应显示新对话提示，实际:\n%s", got)
	}
	if !strings.Contains(got, "BAR") {
		t.Errorf("/new 不该清掉状态栏，实际:\n%s", got)
	}
}

// /last 切换后：清对话、欢迎页按**新工作区**重画，然后才是切换提示与回放。
func TestLastClearsDialogAndRefreshesBanner(t *testing.T) {
	list := lastList()
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list, wsRoot: `C:\w\projA`,
		recentDialog: []ConversationLine{{Role: "user", Text: "会话里的第一句暗号 BETA"}}}
	r, s, buf := altModeREPL(fs, 20, 80)
	s.appendLine("旧工作区里的旧输出 OLD-MARK")

	r.handleCommand("/last 2")
	r.out.Flush()
	s.Render()

	got := stripANSI(buf.String())
	if strings.Contains(got, "OLD-MARK") {
		t.Errorf("/last 切换后不应残留上一个会话的输出，实际:\n%s", got)
	}
	if !strings.Contains(got, "BANNER@"+list[1].Workspace) {
		t.Errorf("欢迎页应按新工作区重画，实际:\n%s", got)
	}
	iSwitch := strings.Index(got, "工作区已切换")
	iDialog := strings.Index(got, "BETA")
	if iSwitch < 0 || iDialog < 0 {
		t.Fatalf("应同时有切换提示与回放内容，实际:\n%s", got)
	}
	if iSwitch > iDialog {
		t.Errorf("顺序应为 切换提示(%d) → 回放(%d)，实际:\n%s", iSwitch, iDialog, got)
	}
	// 欢迎页在最前，顺序：欢迎页 → 切换提示 → 回放。
	if iBanner := strings.Index(got, "BANNER@"); iBanner > iSwitch {
		t.Errorf("欢迎页应在切换提示之前（%d < %d），实际:\n%s", iBanner, iSwitch, got)
	}
}

// /resume 也是"换了一条会话"：同样清对话、保留欢迎页、回放内容。
func TestResumeClearsDialogKeepsBanner(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: `C:\w\projA`,
		recentDialog: []ConversationLine{{Role: "assistant", Text: "恢复后的回答 GAMMA"}}}
	r, s, buf := altModeREPL(fs, 20, 80)
	s.appendLine("旧会话的输出 OLD-MARK")

	r.handleCommand("/resume 20261201-101727")
	r.out.Flush()
	s.Render()

	got := stripANSI(buf.String())
	if strings.Contains(got, "OLD-MARK") {
		t.Errorf("/resume 后不应残留旧会话输出，实际:\n%s", got)
	}
	if !strings.Contains(got, "happy agent") {
		t.Errorf("/resume 后应保留欢迎页，实际:\n%s", got)
	}
	if !strings.Contains(got, "已恢复会话") || !strings.Contains(got, "GAMMA") {
		t.Errorf("/resume 后应显示恢复结果与回放，实际:\n%s", got)
	}
}

// 管道/测试场景不能往输出里灌清屏控制字符（否则 e2e 输出全是转义序列）。
func TestNewDoesNotClearWhenPiped(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/new\n/quit\n")
	r.Loop(context.Background())

	got := out.String()
	if strings.Contains(got, "\x1b[2J") {
		t.Errorf("管道场景不应输出清屏序列，实际:\n%q", got)
	}
	if !strings.Contains(stripANSI(got), "已开始新对话") {
		t.Errorf("管道场景仍应打印新对话提示，实际:\n%s", stripANSI(got))
	}
}

// BannerFn 返回空时退回启动时那份 Banner（不能把横幅弄没）。
func TestBannerTextFallsBack(t *testing.T) {
	r := New(&fakeSession{}, "")
	r.Banner = "FALLBACK-BANNER"
	r.BannerFn = func() string { return "   " }
	if got := r.bannerText(); got != "FALLBACK-BANNER" {
		t.Errorf("BannerFn 为空应退回 Banner，实得 %q", got)
	}
}
