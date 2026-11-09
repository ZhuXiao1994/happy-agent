package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// 网络与 API 异常场景。
//
// 这些在真实使用中必然遇到：断网、服务端报错、模型返回空响应。
// 关注点不是"能不能成功"，而是**失败时说没说清楚、有没有丢内容**。

func runWithModel(m Model, guard Guard, prompt string) TurnResult {
	cfg := LoopConfig{Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}}, MaxTurns: 5}
	if guard != nil {
		cfg.Guard = guard
	}
	return NewSession(cfg).Run(context.Background(), prompt)
}

// 场景 1：模型返回空响应（无文本、无工具调用）
//
// 里程碑 87 修正了这里的既有假设：原本认为"空响应 = 完成"，
// 但实测里 12 次采样有 10 次是这个形态——用户看到"完成"却什么都没得到。
// 现在必须报 empty-response 并给出原因，不能混进 completed 里。
func TestAbnormal_EmptyResponse(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Stop: "stop"}} // 什么都不返回
	}}
	res := runWithModel(m, nil, "hi")
	t.Logf("reason=%s final=%q", res.Reason, res.Final)
	if res.Reason == "completed" {
		t.Fatal("空响应不应报 completed——那会把失败掩盖成任务成功")
	}
	if res.Reason != "empty-response" {
		t.Fatalf("应为 empty-response，实得 %s", res.Reason)
	}
	if !strings.Contains(res.Final, "空响应") {
		t.Errorf("应说明原因，实得 %q", res.Final)
	}
}

// 场景 2：流开始就出错
func TestAbnormal_ImmediateError(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Err: errors.New("connection reset by peer")}}
	}}
	res := runWithModel(m, nil, "hi")
	if res.Reason != "error" {
		t.Fatalf("应立即报错，实得 %s", res.Reason)
	}
	if res.Err == nil {
		t.Fatal("应带上原始错误")
	}
	t.Logf("错误信息: %v", res.Err)
}

// 场景 3：流中途出错，但已有部分内容 —— 内容必须保留
func TestAbnormal_MidStreamErrorKeepsText(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{
			{Text: "我已经写了一半的代码：\nfunc main() {"},
			{Err: errors.New("unexpected EOF")},
		}
	}}
	res := runWithModel(m, nil, "hi")
	if res.Reason != "error" {
		t.Fatalf("应报错，实得 %s", res.Reason)
	}
	if !strings.Contains(res.Final, "我已经写了一半的代码") {
		t.Fatalf("部分内容必须保留，实得 %q", res.Final)
	}
	t.Logf("保留了 %d 字符", len(res.Final))
}

// 场景 4：超时（ctx 到期）
//
// 注意：stubModel 在 goroutine 里调 onStream 且不感知 ctx，
// 直接在 onStream 里阻塞会让测试桩自己卡死——那是测试写法问题，不是产品缺陷。
// 这里改成"返回一个永不发送的 channel"来模拟真实的卡住。
func TestAbnormal_ContextDeadline(t *testing.T) {
	m := &stuckModel{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
	start := time.Now()
	res := s.Run(ctx, "hi")
	el := time.Since(start)

	if el > 5*time.Second {
		t.Fatalf("应在超时后立即返回，实际 %v", el)
	}
	t.Logf("耗时 %v，reason=%s", el, res.Reason)
	// canceled 或 turn-timeout 都算合理
	if res.Reason != "canceled" && res.Reason != "turn-timeout" && res.Reason != "error" {
		t.Fatalf("超时后 reason 应表示中断，实得 %s", res.Reason)
	}
}

// 场景 5：模型调了不存在的工具
func TestAbnormal_UnknownTool(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls == 1 {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "c1", ToolName: "NoSuchTool", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "好的，我换个方式"}, {Stop: "stop"}}
	}}
	res := runWithModel(m, nil, "hi")
	if res.Reason != "completed" {
		t.Fatalf("模型自己纠正后应完成，实得 %s", res.Reason)
	}
	if calls < 2 {
		t.Fatalf("应先失败再重试，实际只调用 %d 次", calls)
	}
}

// 场景 6：模型给出坏的 JSON 参数
func TestAbnormal_MalformedToolArgs(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls == 1 {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "c1", ToolName: "Read", ToolArgs: `{"path": `},
				{Stop: "tool_calls"},
			}
		}
		return []ModelDelta{{Text: "参数写错了，重来"}, {Stop: "stop"}}
	}}
	res := runWithModel(m, nil, "hi")
	t.Logf("reason=%s calls=%d", res.Reason, calls)
	// 坏 JSON 应作为"工具执行失败"反馈给模型，让模型自己重试，
	// 而不是让整个任务报错退出。
	if res.Reason == "completed" {
		if calls < 2 {
			t.Errorf("模型应被允许重试，实际只调用 %d 次", calls)
		}
		if !strings.Contains(res.Final, "参数") && !strings.Contains(res.Final, "重来") {
			t.Logf("最终输出: %q", res.Final)
		}
	} else {
		t.Errorf("坏参数不应中断任务，实得 reason=%s", res.Reason)
	}
}

// stuckModel 模拟"服务端连上了但一直不返回数据"。
// Stream 立即返回一个永不发送的 channel，关闭靠 ctx。
type stuckModel struct{}

func (m *stuckModel) Name() string { return "stuck" }

func (m *stuckModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	ch := make(chan ModelDelta)
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch, nil
}
