package tui

import (
	"strings"
	"testing"

	"happy-agent/internal/core"
)

// REPL 的 sink 是**独立的一套渲染逻辑**，必须单独验证。
//
// 里程碑 133 的教训：EvCompacted 在 renderEvent（cmd/happy）和
// EventSink（internal/tui）两处都漏了——修一处不等于修全部。
func TestREPLSinkCoversUserVisibleEvents(t *testing.T) {
	cases := []struct {
		name  string
		event core.Event
		want  string
	}{
		{"正文增量", core.Event{Kind: core.EvTextDelta,
			Text: &core.TextDelta{Delta: "你好"}}, "你好"},
		{"工具开始", core.Event{Kind: core.EvToolStart,
			ToolStart: &core.ToolStartInfo{Name: "Read"}}, "Read"},
		{"工具结束", core.Event{Kind: core.EvToolEnd,
			ToolEnd: &core.ToolEndInfo{Summary: "读完了"}}, "读完了"},
		{"破甲注入", core.Event{Kind: core.EvPojiaInjected,
			Text: &core.TextDelta{Delta: "继续执行"}}, "破甲注入"},
		{"上下文压缩", core.Event{Kind: core.EvCompacted,
			Text: &core.TextDelta{Delta: "摘要"}}, "上下文已压缩"},
		{"goal 进度", core.Event{Kind: core.EvGoalProgress,
			Text: &core.TextDelta{Delta: "🎯 goal 进度"}}, "goal 进度"},
		{"loop 进度", core.Event{Kind: core.EvLoopProgress,
			Loop: &core.LoopProgressInfo{Phase: "revise", Round: 1, MaxRounds: 3, Verdict: "REVISE", Summary: "缺边界", Issues: []string{"补边界"}}}, "loop 审稿"},
		{"内容过滤结束", core.Event{Kind: core.EvTurnFinished,
			Finished: &core.TurnResult{Reason: "content-filter", Final: "部分"}}, "内容过滤"},
		{"未知结束原因", core.Event{Kind: core.EvTurnFinished,
			Finished: &core.TurnResult{Reason: "incomplete-stop", Final: "部分"}}, "结束原因"},
		{"错误", core.Event{Kind: core.EvError, Err: sinkErr("boom")}, "boom"},
	}

	for _, c := range cases {
		fs := &fakeSession{mode: "default", boundary: "workspace"}
		r, out := newTestREPL(fs, "")
		sink := r.EventSink()
		sink(c.event)
		r.out.Flush()
		if !strings.Contains(out.String(), c.want) {
			t.Errorf("%s：输出里应有 %q，实际 %q", c.name, c.want, out.String())
		}
	}
}

// 压缩提示要在流式输出之后**换行**，不能接在正文同一行。
func TestREPLSinkCompactedStartsNewLine(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "")
	sink := r.EventSink()
	sink(core.Event{Kind: core.EvTextDelta, Text: &core.TextDelta{Delta: "正在分析"}})
	sink(core.Event{Kind: core.EvCompacted, Text: &core.TextDelta{Delta: "摘要"}})
	r.out.Flush()

	// 输出含 ANSI 颜色码，"正在分析\n" 里夹着复位序列，
	// 所以先剥掉转义再判断。
	got := stripANSI(out.String())
	if !strings.Contains(got, "正在分析\n") {
		t.Errorf("压缩提示应在新的一行，实际 %q", got)
	}
}

type sinkErr string

func (e sinkErr) Error() string { return string(e) }
func stripANSI(s string) string {
	var b strings.Builder
	inEsc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inEsc {
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				inEsc = false
			}
			continue
		}
		if c == 0x1b {
			inEsc = true
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
