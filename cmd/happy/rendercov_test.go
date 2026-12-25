package main

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"happy-agent/internal/core"
)

// 每个"必须被用户看到"的事件，renderEvent 都要有输出。
//
// 里程碑 133 的缺陷：EvCompacted 在两条渲染路径上都没有分支，
// 上下文压缩对用户完全静默。这类问题任何断言逻辑的测试都发现不了——
// 只能靠"事件清单 vs 渲染分支"的对照。
//
// 这里用**行为**验证（喂事件看输出），而不是 grep 代码里的 case 分支：
// 分支存在但输出为空同样算没渲染。
func TestRenderEventCoversUserVisibleEvents(t *testing.T) {
	cases := []struct {
		name  string
		event core.Event
		want  string // 输出里必须出现的片段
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
			Loop: &core.LoopProgressInfo{Phase: "pass", Round: 1, MaxRounds: 3, Verdict: "PASS", Summary: "完整"}}, "loop 审稿"},
		{"错误", core.Event{Kind: core.EvError, Err: errString("boom")}, "错误"},
		{"非正常结束", core.Event{Kind: core.EvTurnFinished,
			Finished: &core.TurnResult{Reason: "max-turns"}}, "轮次上限"},
	}

	for _, c := range cases {
		var buf bytes.Buffer
		w := bufio.NewWriter(&buf)
		renderEvent(w, c.event)
		w.Flush()
		if !strings.Contains(buf.String(), c.want) {
			t.Errorf("%s：输出里应有 %q，实际 %q", c.name, c.want, buf.String())
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }
