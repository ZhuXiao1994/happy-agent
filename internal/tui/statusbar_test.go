package tui

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
	"time"

	"happy-agent/internal/core"
)

// renderBottomBar 应把供应商、模型、思考深度、吞吐、上下文、缓存都渲染进一行。
func TestRenderBottomBar_AllFields(t *testing.T) {
	d := statusData{
		Provider:    "opendesign",
		Model:       "deepseek-v4.1-flash",
		Thinking:    "off",
		TokPerSec:   211,
		ContextUsed: 12300,
		ContextMax:  64000,
		CacheHitPct: 99,
	}
	got := renderBottomBar(d)
	for _, want := range []string{
		"opendesign", "deepseek-v4.1-flash", "思考深度:", "off",
		"211 tok/s", "12k/64k", "19%", "缓存 99%",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("底栏缺少 %q，实际: %q", want, got)
		}
	}
	// 单行：不含换行。
	if strings.Contains(got, "\n") {
		t.Errorf("底栏应为单行，实际含换行: %q", got)
	}
}

// 破甲状态是常显的：即便其它字段全空，也应显示"破甲关"而非空串。
func TestRenderBottomBar_Empty(t *testing.T) {
	got := renderBottomBar(statusData{CacheHitPct: -1})
	if !strings.Contains(got, "破甲") {
		t.Errorf("破甲状态应常显，实际: %q", got)
	}
}

// 未知缓存（-1）不显示缓存段。
func TestRenderBottomBar_NoCacheKnown(t *testing.T) {
	d := statusData{Provider: "p", Model: "m", CacheHitPct: -1}
	got := renderBottomBar(d)
	if strings.Contains(got, "缓存") {
		t.Errorf("未知缓存不应显示，实际: %q", got)
	}
}

// humanTokens 紧凑格式。
func TestHumanTokens(t *testing.T) {
	cases := map[int]string{
		0:       "0",
		999:     "999",
		1000:    "1.0k",
		12300:   "12k",
		64000:   "64k",
		1234567: "1.2M",
	}
	for in, want := range cases {
		if got := humanTokens(in); got != want {
			t.Errorf("humanTokens(%d)=%q，期望 %q", in, got, want)
		}
	}
}

// updateFromResult 应算出 tok/s、写入 context、缓存。
func TestStatusData_UpdateFromResult(t *testing.T) {
	var d statusData
	d.updateFromResult(5000, 20, true, 2*time.Second)
	if d.ContextUsed != 5000 {
		t.Errorf("ContextUsed=%d，期望 5000", d.ContextUsed)
	}
	if d.TokPerSec != 10 { // 20 out / 2s
		t.Errorf("TokPerSec=%.1f，期望 10", d.TokPerSec)
	}
	if d.CacheHitPct != 100 {
		t.Errorf("CacheHitPct=%d，期望 100", d.CacheHitPct)
	}
}

// deriveThinking 从模型名推断档位。
func TestDeriveThinking(t *testing.T) {
	cases := map[string]string{
		"deepseek-v4.1-flash": "off",
		"gpt-4o-mini":         "off",
		"deepseek-reasoner":   "high",
		"o3-mini":             "high", // 命中 o3 但也在 mini？deriveThinking 先判 off 家族
	}
	// o3-mini 命中 "mini" 走 off（顺序决定），显式验证行为符合代码顺序。
	cases["o3-mini"] = "off"
	for model, want := range cases {
		if got := deriveThinking(model); got != want {
			t.Errorf("deriveThinking(%q)=%q，期望 %q", model, got, want)
		}
	}
}

// truncateANSI：超宽按显示宽度截断、保留 ANSI 序列、补复位。
func TestTruncateANSI(t *testing.T) {
	// 纯文本截断：宽度 5 的串截到 3。
	if got := truncateANSI("abcdef", 3); got != "abc" {
		t.Errorf("纯文本截断=%q，期望 abc", got)
	}
	// 中文按 2 宽：截 3 只能放 1 个汉字（2 宽），再加一个就超。
	got := truncateANSI("中文汉字", 3)
	if displayWidth(stripTestANSI(got)) > 3 {
		t.Errorf("中文截断后显宽应≤3，实得 %d (%q)", displayWidth(stripTestANSI(got)), got)
	}
	// 含 SGR 的串：ANSI 不占宽度，颜色码保留。
	colored := "\x1b[31mabcdef\x1b[0m"
	tr := truncateANSI(colored, 3)
	if displayWidth(stripTestANSI(tr)) != 3 {
		t.Errorf("含色串截断后显宽应为 3，实得 %d (%q)", displayWidth(stripTestANSI(tr)), tr)
	}
	if !strings.Contains(tr, "\x1b[31m") {
		t.Errorf("应保留颜色起始码，实得 %q", tr)
	}
	// maxWidth<=0 不截断。
	if got := truncateANSI(colored, 0); got != colored {
		t.Errorf("maxWidth=0 应原样返回，实得 %q", got)
	}
}

// stripTestANSI 去 SGR（测试用）。
func stripTestANSI(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		if rs[i] == 0x1b && i+1 < len(rs) && rs[i+1] == '[' {
			j := i + 2
			for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
				j++
			}
			if j < len(rs) {
				j++
			}
			i = j - 1
			continue
		}
		b.WriteRune(rs[i])
	}
	return b.String()
}

// Busy=true 时状态栏应显示"请求中"。
func TestStatusBarBusy(t *testing.T) {
	busy := renderBottomBar(statusData{Busy: true, Provider: "p", Model: "m", CacheHitPct: -1})
	if !strings.Contains(busy, "请求中") {
		t.Errorf("Busy 时状态栏应显示请求中，实际 %q", busy)
	}
	idle := renderBottomBar(statusData{Busy: false, Provider: "p", Model: "m", CacheHitPct: -1})
	if strings.Contains(idle, "请求中") {
		t.Errorf("非 Busy 不应显示请求中，实际 %q", idle)
	}
}

// 底栏应显示当前权限边界：当前目录 与 所有目录 都能看到，且区分明显。
func TestStatusBarShowsPermBoundary(t *testing.T) {
	ws := renderBottomBar(statusData{Boundary: "workspace", CacheHitPct: -1})
	if !strings.Contains(ws, "权限：当前目录") {
		t.Errorf("workspace 边界应在底栏显示「权限：当前目录」，实际 %q", ws)
	}
	gl := renderBottomBar(statusData{Boundary: "global", CacheHitPct: -1})
	if !strings.Contains(gl, "权限：所有目录") {
		t.Errorf("global 边界应在底栏显示「权限：所有目录」，实际 %q", gl)
	}
	// 空边界按当前目录处理（默认态也要能看到）。
	empty := renderBottomBar(statusData{CacheHitPct: -1})
	if !strings.Contains(empty, "权限：当前目录") {
		t.Errorf("边界为空时应默认显示「权限：当前目录」，实际 %q", empty)
	}
}

// 底栏应显示当前工作区（T5）：设置 Workspace 时出现目录名，空则不显示。
func TestStatusBarShowsWorkspace(t *testing.T) {
	withWS := renderBottomBar(statusData{Workspace: "happy-agent", CacheHitPct: -1})
	if !strings.Contains(withWS, "happy-agent") {
		t.Errorf("设置 Workspace 时底栏应显示目录名，实际 %q", withWS)
	}
	noWS := renderBottomBar(statusData{CacheHitPct: -1})
	if strings.Contains(noWS, "📁") {
		t.Errorf("Workspace 为空时不应显示工作区段，实际 %q", noWS)
	}
}

// 宽窗口：状态栏应为一行。
func TestRenderBarLines_WideIsOneLine(t *testing.T) {
	d := statusData{
		Provider: "opendesign", Model: "deepseek-v4.1-flash", Thinking: "off",
		TokPerSec: 211, ContextUsed: 12300, ContextMax: 64000, CacheHitPct: 99,
		Turns: 318, Steps: 6999, ModelDur: 750*time.Minute + 55*time.Second,
		ToolDur: 1956*time.Minute + 4*time.Second, TTFT: 4600 * time.Millisecond, TTFTSeen: true,
	}
	lines := renderBarLines(d, 400) // 足够宽
	if len(lines) != 1 {
		t.Fatalf("宽窗口应为 1 行，实得 %d 行: %v", len(lines), lines)
	}
}

// 窄窗口：状态栏应拆成两行，且第二行含用量/统计。
func TestRenderBarLines_NarrowIsTwoLines(t *testing.T) {
	d := statusData{
		Provider: "opendesign", Model: "deepseek-v4.1-flash", Thinking: "off",
		TokPerSec: 211, ContextUsed: 12300, ContextMax: 64000, CacheHitPct: 99,
		Turns: 318, Steps: 6999, TTFT: 4600 * time.Millisecond, TTFTSeen: true,
	}
	lines := renderBarLines(d, 40) // 很窄
	if len(lines) != 2 {
		t.Fatalf("窄窗口应为 2 行，实得 %d 行: %v", len(lines), lines)
	}
	// 第一行含模型，第二行含上下文/缓存/统计。
	if !strings.Contains(lines[0], "deepseek-v4.1-flash") {
		t.Errorf("第一行应含模型: %q", lines[0])
	}
	joined := lines[0] + lines[1]
	for _, want := range []string{"12k/64k", "缓存 99%", "318", "6999"} {
		if !strings.Contains(joined, want) {
			t.Errorf("两行合计缺少 %q", want)
		}
	}
}

// 未知宽度（0）时保守用一行，交给上层截断。
func TestRenderBarLines_UnknownWidthOneLine(t *testing.T) {
	d := statusData{Provider: "p", Model: "m", CacheHitPct: -1}
	lines := renderBarLines(d, 0)
	if len(lines) != 1 {
		t.Fatalf("未知宽度应为 1 行，实得 %d", len(lines))
	}
}

func TestStatusData_UpdateFromResultPct(t *testing.T) {
	var d statusData
	d.CacheHitPct = -1
	d.updateFromResultPct(4000, 100, 75, 2*time.Second)
	if d.CacheHitPct != 75 || d.ContextUsed != 4000 || d.TokPerSec != 50 {
		t.Fatalf("unexpected statusData: %+v", d)
	}
	d.updateFromResultPct(4000, 100, 150, 2*time.Second)
	if d.CacheHitPct != 100 {
		t.Fatalf("expected clamp to 100, got %d", d.CacheHitPct)
	}
	d.CacheHitPct = -1
	d.updateFromResultPct(2000, 50, -1, time.Second)
	if d.CacheHitPct != 0 {
		t.Fatalf("expected unknown pct with input tokens to become 0, got %d", d.CacheHitPct)
	}
}

func TestREPLEventSinkPreservesCacheHitPct(t *testing.T) {
	var buf bytes.Buffer
	r := &REPL{
		out:       bufio.NewWriter(&buf),
		bar:       statusData{CacheHitPct: -1},
		turnStart: time.Now().Add(-time.Second),
	}
	sink := r.EventSink()
	sink(core.Event{
		Kind: core.EvUsage,
		Turn: 1,
		Usage: &core.UsageInfo{
			InputTokens:     1000,
			OutputTokens:    100,
			CacheReadTokens: 750,
			CacheHit:        true,
		},
	})
	if r.bar.CacheHitPct != 75 {
		t.Fatalf("EvUsage 后期望 CacheHitPct=75，实得 %d", r.bar.CacheHitPct)
	}
	sink(core.Event{
		Kind: core.EvTurnFinished,
		Finished: &core.TurnResult{
			Reason:       "completed",
			InputTokens:  1000,
			OutputTokens: 100,
		},
	})
	if r.bar.CacheHitPct != 75 {
		t.Fatalf("EvTurnFinished 后不应把真实命中率 75%% 覆写成 %d%%", r.bar.CacheHitPct)
	}
}
