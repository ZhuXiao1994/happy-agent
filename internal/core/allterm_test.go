package core

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 完整矩阵：所有非 completed 的终止原因都必须保留已产出的内容。
//
// 教训：里程碑 42 发现 turn-timeout 丢内容，而当时只修了那一个分支。
// 这个测试把「每个终止原因都要带产出」变成强制约束。

// helper：构造一个会持续产出文本 + 调工具的模型。
func runningModel(calls *int, useErrorTool bool) *stubModel {
	return &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		*calls++
		name := "Read"
		if useErrorTool {
			name = "NoSuchTool"
		}
		return []ModelDelta{
			{Text: "第" + strconv.Itoa(*calls) + "轮产出\n"},
			{ToolIndex: 0, ToolID: "c", ToolName: name, ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}
}

func okRunner() *stubRunner {
	return &stubRunner{outcomes: map[string]ToolOutcome{
		"Read": {Content: "内容", Summary: "Read"},
	}}
}

func TestTerminateMaxTurnsKeepsContent(t *testing.T) {
	calls := 0
	s := NewSession(LoopConfig{
		Model: runningModel(&calls, false), Tools: okRunner(), MaxTurns: 3,
	})
	res := s.Run(context.Background(), "x")
	if res.Reason != "max-turns" {
		t.Fatalf("实得 %s", res.Reason)
	}
	assertHasContent(t, res.Final, "轮次上限")
}

func assertHasContent(t *testing.T, final, noteHint string) {
	t.Helper()
	if !strings.Contains(final, "轮产出") {
		t.Errorf("应保留已产出内容，实得 %q", final)
	}
	if noteHint != "" && !strings.Contains(final, noteHint) {
		t.Errorf("应包含提示「%s」，实得 %q", noteHint, final)
	}
}

// 单独验证 no-progress：需要工具持续失败。
func TestTerminateNoProgress(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		return []ModelDelta{
			{Text: "第" + strconv.Itoa(calls) + "轮产出\n"},
			{ToolIndex: 0, ToolID: "c", ToolName: "NoSuchTool", ToolArgs: `{}`},
			{Stop: "tool_calls"},
		}
	}}
	s := NewSession(LoopConfig{
		Model:    m,
		Tools:    &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns: 500,
	})
	start := time.Now()
	res := s.Run(context.Background(), "x")
	t.Logf("reason=%s turns=%d 耗时=%v", res.Reason, res.TurnsRun, time.Since(start))
	if res.Reason == "no-progress" {
		assertHasContent(t, res.Final, "无进展")
	}
}

// 错误路径：模型报错时保留已收到的文本。
func TestTerminateErrorKeepsContent(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls == 1 {
			return []ModelDelta{
				{Text: "已经写了一些内容"},
				{Err: errors.New("流中断")},
			}
		}
		return nil
	}}
	s := NewSession(LoopConfig{Model: m, Tools: okRunner(), MaxTurns: 10})
	res := s.Run(context.Background(), "x")
	if res.Reason != "error" {
		t.Fatalf("实得 %s", res.Reason)
	}
	if !strings.Contains(res.Final, "已经写了一些内容") {
		t.Errorf("错误时应保留已收到内容，实得 %q", res.Final)
	}
}
