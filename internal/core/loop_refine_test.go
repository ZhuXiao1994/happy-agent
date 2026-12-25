package core

import (
	"context"
	"strings"
	"sync"
	"testing"
)

type scriptedReply struct {
	text      string
	toolCalls []ToolCall
	inTok     int
	outTok    int
	onCall    func()
	waitCtx   bool
}

type scriptedModel struct {
	mu      sync.Mutex
	replies []scriptedReply
	idx     int
	reqs    []ModelRequest
}

func (m *scriptedModel) Name() string { return "scripted-test" }

func (m *scriptedModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	var rep scriptedReply
	if m.idx < len(m.replies) {
		rep = m.replies[m.idx]
		m.idx++
	}
	m.mu.Unlock()

	if rep.onCall != nil {
		rep.onCall()
	}

	ch := make(chan ModelDelta, 8)
	go func() {
		defer close(ch)
		if rep.waitCtx {
			<-ctx.Done()
			ch <- ModelDelta{Err: ctx.Err()}
			return
		}
		if rep.text != "" {
			ch <- ModelDelta{Text: rep.text}
		}
		for i, tc := range rep.toolCalls {
			ch <- ModelDelta{
				ToolIndex: i,
				ToolID:    tc.ID,
				ToolName:  tc.Name,
				ToolArgs:  string(tc.Args),
			}
		}
		if rep.inTok > 0 || rep.outTok > 0 {
			ch <- ModelDelta{HasUsage: true, UsageIn: rep.inTok, UsageOut: rep.outTok}
		}
		stop := "stop"
		if len(rep.toolCalls) > 0 {
			stop = "tool_calls"
		}
		ch <- ModelDelta{Stop: stop}
	}()
	return ch, nil
}

type noopTools struct {
	specs []ToolSpec
	exec  func(ctx context.Context, name string, args []byte) (ToolOutcome, bool)
}

func (t noopTools) Specs() []ToolSpec         { return t.specs }
func (t noopTools) SpecsReadOnly() []ToolSpec { return t.specs }
func (t noopTools) Exec(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
	if t.exec != nil {
		return t.exec(ctx, name, args)
	}
	return ToolOutcome{Content: "ok", Summary: "ok"}, true
}

func TestParseLoopReview(t *testing.T) {
	raw := "```text\n<loop_review>\nverdict: REVISE\nsummary: 缺少并发安全分析\nissues:\n- 补充锁粒度说明\n- 2. 添加错误处理示例\n</loop_review>\n```"
	rev := ParseLoopReview(raw)
	if !rev.Parsed || rev.Verdict != "REVISE" {
		t.Fatalf("期望 REVISE 且 Parsed=true，实得 %+v", rev)
	}
	if rev.Summary != "缺少并发安全分析" {
		t.Fatalf("summary 不匹配: %q", rev.Summary)
	}
	if len(rev.Issues) != 2 || rev.Issues[0] != "补充锁粒度说明" {
		t.Fatalf("issues 解析错误: %#v", rev.Issues)
	}

	passRev := ParseLoopReview("<loop_review>\nverdict: pass\nsummary: 完整准确\nissues:\n- 无\n</loop_review>")
	if !passRev.Parsed || passRev.Verdict != "PASS" || len(passRev.Issues) != 0 {
		t.Fatalf("PASS 解析异常: %+v", passRev)
	}

	badRev := ParseLoopReview("这个答案看起来不错，没什么问题。")
	if badRev.Parsed {
		t.Fatalf("无协议块时不应 Parsed=true: %+v", badRev)
	}
}

// L1：提前收敛 —— Critic 第 1 轮返回 PASS，立刻结束，只跑 1 次主会话 + 1 次 Critic。
func TestLoopRefine_L1_EarlyPass(t *testing.T) {
	m := &scriptedModel{replies: []scriptedReply{
		{text: "这是高质量初稿", inTok: 100, outTok: 40},
		{text: "<loop_review>\nverdict: PASS\nsummary: 逻辑严密\nissues:\n</loop_review>", inTok: 60, outTok: 20},
	}}
	var events []LoopProgressInfo
	sess := NewSession(LoopConfig{
		Model: m,
		Tools: noopTools{},
		OnEvent: func(e Event) {
			if e.Kind == EvLoopProgress && e.Loop != nil {
				events = append(events, *e.Loop)
			}
		},
	})

	res, refined := sess.RunLoopRefine(context.Background(), "解释 Go channel", LoopRefineConfig{MaxRounds: 3})
	if res.Reason != "completed" || res.Final != "这是高质量初稿" {
		t.Fatalf("期望 completed + 初稿，实得 reason=%q final=%q", res.Reason, res.Final)
	}
	if refined != 0 {
		t.Fatalf("提前收敛应为 0 轮打磨，实得 %d", refined)
	}
	if len(m.reqs) != 2 {
		t.Fatalf("应仅调用 1 次主会话 + 1 次 Critic = 2 次，实得 %d", len(m.reqs))
	}
	if res.InputTokens != 160 || res.OutputTokens != 60 {
		t.Fatalf("累计 token 错误: in=%d out=%d", res.InputTokens, res.OutputTokens)
	}
	if len(events) != 2 || events[0].Phase != "reviewing" || events[1].Phase != "pass" {
		t.Fatalf("事件序列不符: %+v", events)
	}
}

// L2：多轮迭代 —— 第 1 轮 REVISE，第 2 轮 PASS；校验最终答案、累计 token 与历史收拢。
func TestLoopRefine_L2_ReviseThenPass(t *testing.T) {
	m := &scriptedModel{replies: []scriptedReply{
		{text: "初稿 v1", inTok: 100, outTok: 50},
		{text: "<loop_review>\nverdict: REVISE\nsummary: 缺少边界情况\nissues:\n- 补充零值场景\n- 补充错误示例\n</loop_review>", inTok: 80, outTok: 30},
		{text: "打磨后的完整定稿 v2", inTok: 150, outTok: 90},
		{text: "<loop_review>\nverdict: PASS\nsummary: 边界与示例均已补齐\nissues:\n</loop_review>", inTok: 90, outTok: 20},
	}}
	sess := NewSession(LoopConfig{Model: m, Tools: noopTools{}})

	res, refined := sess.RunLoopRefine(context.Background(), "写一个缓存方案", LoopRefineConfig{MaxRounds: 3})
	if res.Reason != "completed" || res.Final != "打磨后的完整定稿 v2" {
		t.Fatalf("期望 v2 定稿，实得 reason=%q final=%q", res.Reason, res.Final)
	}
	if refined != 1 {
		t.Fatalf("期望优化 1 轮，实得 %d", refined)
	}
	if len(m.reqs) != 4 {
		t.Fatalf("期望 4 次调用（主1+审1+主2+审2），实得 %d", len(m.reqs))
	}
	if res.InputTokens != 420 || res.OutputTokens != 190 {
		t.Fatalf("累计 token 错误: in=%d out=%d", res.InputTokens, res.OutputTokens)
	}
	// 验证历史收拢：不污染后续轮次，仅剩 1 条原始提问 + 1 条最终定稿
	hist := sess.History().Snapshot()
	if len(hist) != 2 || hist[0].Role != RoleUser || hist[0].Text != "写一个缓存方案" ||
		hist[1].Role != RoleAssistant || hist[1].Text != "打磨后的完整定稿 v2" {
		t.Fatalf("多轮打磨后历史应被收拢为干净一问一答，实得 %#v", hist)
	}
}

// L3：干净上下文隔离 —— Critic 请求不含主会话冗长历史与工具列表，且附带工具摘要。
func TestLoopRefine_L3_CleanCriticIsolation(t *testing.T) {
	m := &scriptedModel{replies: []scriptedReply{
		// 主会话第 1 步调用工具
		{
			text:      "先查一下文件",
			toolCalls: []ToolCall{{ID: "c1", Name: "Read", Args: []byte(`{"path":"main.go"}`)}},
			inTok:     50, outTok: 20,
		},
		// 主会话第 2 步产出初稿
		{text: "初稿结论", inTok: 80, outTok: 30},
		// Critic 审稿通过
		{text: "<loop_review>\nverdict: PASS\nsummary: 依据充分\n</loop_review>", inTok: 40, outTok: 15},
	}}
	tools := noopTools{
		specs: []ToolSpec{{Name: "Read", Description: "read file"}},
		exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			return ToolOutcome{Content: "package main\nfunc main() {}", Summary: "Read main.go"}, true
		},
	}
	var hooked []ModelRequest
	sess := NewSession(LoopConfig{
		Model:       m,
		Tools:       tools,
		RequestHook: func(req ModelRequest) { hooked = append(hooked, req) },
	})
	// 先塞一条历史旧对话，验证 Critic 不会继承主会话历史
	sess.History().Append(Message{Role: RoleUser, Text: "旧话题：昨天吃了什么"})
	sess.History().Append(Message{Role: RoleAssistant, Text: "旧回答：面条"})

	res, _ := sess.RunLoopRefine(context.Background(), "分析 main.go", LoopRefineConfig{MaxRounds: 3, Focus: "重点看安全性"})
	if res.Reason != "completed" {
		t.Fatalf("意外结果: %+v", res)
	}
	if len(hooked) != 3 {
		t.Fatalf("期望 3 次请求，实得 %d", len(hooked))
	}
	criticReq := hooked[2]
	if len(criticReq.Tools) != 0 {
		t.Fatalf("Critic 不应暴露任何工具，实得 %d 个", len(criticReq.Tools))
	}
	if len(criticReq.Messages) != 1 {
		t.Fatalf("Critic 应为单轮独立上下文，实得 %d 条消息", len(criticReq.Messages))
	}
	body := criticReq.Messages[0].Text
	if strings.Contains(body, "昨天吃了什么") || strings.Contains(body, "先查一下文件") {
		t.Fatalf("Critic 不应包含主会话历史或辩护草稿: %s", body)
	}
	if !strings.Contains(body, "重点看安全性") || !strings.Contains(body, "Read(") {
		t.Fatalf("Critic 应包含审稿焦点与精简工具摘要: %s", body)
	}
}

// L4：上限兜底 —— Critic 持续 REVISE，到达 max_rounds 准确停止并交付最新版。
func TestLoopRefine_L4_MaxRoundsCap(t *testing.T) {
	revise := "<loop_review>\nverdict: REVISE\nsummary: 还能更好\nissues:\n- 继续深化\n</loop_review>"
	m := &scriptedModel{replies: []scriptedReply{
		{text: "v1", inTok: 10, outTok: 5},
		{text: revise, inTok: 10, outTok: 5},
		{text: "v2", inTok: 10, outTok: 5},
		{text: revise, inTok: 10, outTok: 5},
		{text: "v3", inTok: 10, outTok: 5},
	}}
	var phases []string
	sess := NewSession(LoopConfig{
		Model: m,
		Tools: noopTools{},
		OnEvent: func(e Event) {
			if e.Kind == EvLoopProgress && e.Loop != nil {
				phases = append(phases, e.Loop.Phase)
			}
		},
	})

	res, refined := sess.RunLoopRefine(context.Background(), "写设计方案", LoopRefineConfig{MaxRounds: 2})
	if res.Reason != "completed" || res.Final != "v3" || refined != 2 {
		t.Fatalf("期望 completed / v3 / 2 轮，实得 reason=%q final=%q refined=%d", res.Reason, res.Final, refined)
	}
	if len(m.reqs) != 5 {
		t.Fatalf("1 初稿 + 2 审稿 + 2 打磨 = 5 次调用，实得 %d", len(m.reqs))
	}
	if phases[len(phases)-1] != "max_rounds" {
		t.Fatalf("末尾事件应为 max_rounds，实得 %v", phases)
	}
}

// L5 + R-03：解析容错 —— 无 <loop_review> 或 REVISE 却无 issues 时保留初稿不空转，
// 但必须明确标为 VerifyUnknown（绝不冒充 PASS）。
func TestLoopRefine_L5_ParseFallback(t *testing.T) {
	for name, criticText := range map[string]string{
		"no-tag":       "总体写得挺好的，可以交付。",
		"empty-issues": "<loop_review>\nverdict: REVISE\nsummary: 没啥硬伤\nissues:\n- 无\n</loop_review>",
	} {
		t.Run(name, func(t *testing.T) {
			m := &scriptedModel{replies: []scriptedReply{
				{text: "初稿内容", inTok: 20, outTok: 10},
				{text: criticText, inTok: 15, outTok: 8},
			}}
			sess := NewSession(LoopConfig{Model: m, Tools: noopTools{}})
			res, refined := sess.RunLoopRefine(context.Background(), "问题", LoopRefineConfig{MaxRounds: 3})
			if res.Reason != "completed" || res.VerifyStatus != VerifyUnknown || res.Final != "初稿内容" || refined != 0 {
				t.Fatalf("期望 completed/UNKNOWN 保留初稿，实得 reason=%q verify=%q final=%q refined=%d",
					res.Reason, res.VerifyStatus, res.Final, refined)
			}
			if len(m.reqs) != 2 {
				t.Fatalf("不应空转多轮，实得调用 %d 次", len(m.reqs))
			}
		})
	}
}

// L6：中途取消保底 —— 第 2 轮打磨途中取消 ctx，完整保留第 1 轮已完成的成果。
func TestLoopRefine_L6_CancelPreservesLastCompleteDraft(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := &scriptedModel{replies: []scriptedReply{
		{text: "完整且可用的第 1 版答案", inTok: 50, outTok: 30},
		{text: "<loop_review>\nverdict: REVISE\nsummary: 可补充细节\nissues:\n- 加一个例子\n</loop_review>", inTok: 30, outTok: 15},
		{waitCtx: true, onCall: func() { cancel() }},
	}}
	sess := NewSession(LoopConfig{Model: m, Tools: noopTools{}})

	res, refined := sess.RunLoopRefine(ctx, "写一份指南", LoopRefineConfig{MaxRounds: 3})
	if res.Reason != "canceled" {
		t.Fatalf("期望 canceled，实得 %q", res.Reason)
	}
	if res.Final != "完整且可用的第 1 版答案" {
		t.Fatalf("取消时必须保留上一版完整答案，实得 %q", res.Final)
	}
	if refined != 0 {
		t.Fatalf("第 2 轮未完成，refined 应为 0，实得 %d", refined)
	}
}
