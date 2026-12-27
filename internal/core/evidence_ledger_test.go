package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestPhase2_CrossModuleContextContinuityAcrossBudgets 验证阶段二核心验收标准：
// 同一跨模块工程任务（API / Service / Store / Web 4 模块）在 16K、32K、64K 三档
// 模拟上下文预算下触发真实压缩（含 MicroCompact + 偷工减料的有损模型摘要），
// 验证压缩后发给模型的真实上下文仍完整保留：
//  1. 原始任务目标与全部不可变约束（不因摘要遗漏而丢失）
//  2. 关键设计决策与兼容红线
//  3. 跨模块文件路径、操作类型与版本哈希
//  4. 真实测试命令验证结果（失败→修复→通过）及可按需取回完整日志的 log_ref
//  5. 尚未完成的验收项与下一步
func TestPhase2_CrossModuleContextContinuityAcrossBudgets(t *testing.T) {
	budgets := []int{16000, 32000, 64000}

	for _, budget := range budgets {
		t.Run(fmt.Sprintf("budget_%dK", budget/1000), func(t *testing.T) {
			// 故意让摘要模型产出一段极简、遗漏了约束与测试结果的“差摘要”，
			// 用以验证“摘要不作为已验证证据的唯一来源”。
			lossySummarizer := &countingStopModel{
				onCall: func(n int) []ModelDelta {
					return []ModelDelta{
						{Text: "## Goal\n修了一下订单代码。\n## Next step\n继续。"},
						{HasUsage: true, UsageIn: 80, UsageOut: 20},
						{Stop: "stop"},
					}
				},
			}

			var capturedReqs []ModelRequest
			mainModel := &capturingCrossModuleModel{
				onReq: func(req ModelRequest) {
					capturedReqs = append(capturedReqs, req)
				},
			}

			s := NewSession(LoopConfig{
				Model:         mainModel,
				Tools:         &stubRunner{},
				ContextBudget: budget,
				Summarizer:    &Summarizer{Model: lossySummarizer},
				Cost:          &CostTracker{InputPerMillion: 1, OutputPerMillion: 2, Budget: 10},
			})

			// 1. 设定跨模块任务的原始目标、验收项、不可变约束
			origPrompt := "跨模块改造订单折扣逻辑：涉及 api/handler.go、service/order.go、store/repo.go、web/checkout.js。\n" +
				"约束：不得破坏旧版 /v1/orders JSON 响应字段；保持零外部依赖。\n" +
				"验收：1) go test ./service/... 通过；2) API 契约测试通过；3) 前端展示折后价。"
			s.Ledger().CaptureUserPrompt(origPrompt)
			s.Ledger().RecordDecision(DecisionEvidence{
				Topic:            "折扣精度",
				Choice:           "后端统一按分（int64 cents）计算",
				Reason:           "避免浮点舍入误差",
				CompatConstraint: "保留 /v1/orders 原 total_amount 字段语义",
				Turn:             1,
			})

			// 2. 模拟跨 4 个模块的 Read / Edit 与 2 次 Bash 测试（首次失败 → 修改后通过）
			s.Ledger().RecordTool(1, ToolCall{ID: "r1", Name: "Read", Args: json.RawMessage(`{"path":"api/handler.go","offset":1,"limit":120}`)},
				ToolOutcome{Content: "package api\nfunc HandleOrder() {}", Summary: "Read api/handler.go"})
			s.Ledger().RecordTool(1, ToolCall{ID: "r2", Name: "Read", Args: json.RawMessage(`{"path":"store/repo.go","offset":1,"limit":100}`)},
				ToolOutcome{Content: "package store\ntype OrderRepo struct{}", Summary: "Read store/repo.go"})
			s.Ledger().RecordTool(2, ToolCall{ID: "e1", Name: "Edit", Args: json.RawMessage(`{"path":"service/order.go","old_string":"return price","new_string":"return applyDiscountCents(price, rate)"}`)},
				ToolOutcome{Content: "edited service/order.go", Summary: "Edit 完成"})
			s.Ledger().RecordTool(2, ToolCall{ID: "b1", Name: "Bash", Args: json.RawMessage(`{"command":"go test ./service/..."}`)},
				ToolOutcome{Content: "--- FAIL: TestDiscountRounding\nexpected 950 got 951\nFAIL", Summary: "错误", IsError: true})
			s.Ledger().RecordTool(3, ToolCall{ID: "e2", Name: "Edit", Args: json.RawMessage(`{"path":"api/handler.go","old_string":"Total: o.Price","new_string":"Total: o.Price, DiscountedTotal: o.Discounted"}`)},
				ToolOutcome{Content: "edited api/handler.go", Summary: "Edit 完成"})
			s.Ledger().RecordTool(3, ToolCall{ID: "r3", Name: "Read", Args: json.RawMessage(`{"path":"web/checkout.js","offset":1,"limit":80}`)},
				ToolOutcome{Content: "export function renderPrice(o) { return o.total; }", Summary: "Read web/checkout.js"})
			s.Ledger().RecordTool(4, ToolCall{ID: "b2", Name: "Bash", Args: json.RawMessage(`{"command":"go test ./service/... ./api/..."}`)},
				ToolOutcome{Content: "ok  order/service 0.12s\nok  order/api 0.08s\nPASS", Summary: "Bash 完成", IsError: false})
			s.Ledger().SetPendingWork([]PendingWorkItem{
				{Item: "更新 web/checkout.js 展示 DiscountedTotal", Status: "pending", NextStep: "修改 renderPrice 并验证空值回退"},
			})

			// 3. 填充超过 85% 预算的跨模块长对话与大段 Read/Bash 历史，确保各档预算都真实触发压缩
			s.History().Append(Message{Role: RoleUser, Text: origPrompt})
			chunk := strings.Repeat("func crossModulePayloadLine() { /* padding for context pressure */ }\n", 80)
			targetFill := int(float64(budget) * 0.95)
			for i := 0; tokensOf(s.History().Snapshot()) < targetFill; i++ {
				callID := fmt.Sprintf("pad_%d", i)
				s.History().Append(Message{
					Role:      RoleAssistant,
					Text:      fmt.Sprintf("检查第 %d 批模块依赖", i),
					ToolCalls: []ToolCall{{ID: callID, Name: "Read", Args: json.RawMessage(`{"path":"store/repo.go"}`)}},
				})
				s.History().Append(Message{
					Role: RoleTool,
					ToolResult: &ToolResult{
						CallID:  callID,
						Content: fmt.Sprintf("     1→%s", chunk),
					},
				})
				s.History().Append(Message{Role: RoleAssistant, Text: fmt.Sprintf("已分析第 %d 批内容。", i)})
			}

			beforeTokens := tokensOf(s.History().Snapshot())
			if !s.compactor.NeedsCompact(s.History().Snapshot(), budget) {
				t.Fatalf("测试构造错误：预算 %d 下当前历史 %d 未达到压缩阈值", budget, beforeTokens)
			}

			// 4. 触发真实一轮 Session.Run（内部走 ensureBudget 压缩后再调模型）
			res := s.Run(context.Background(), "请继续完成剩余的前端验收项")
			if res.Reason != "completed" {
				t.Fatalf("期望 completed，实得 %q (err=%v)", res.Reason, res.Err)
			}
			if len(capturedReqs) == 0 {
				t.Fatal("主模型未被调用")
			}

			// 拼接压缩后真正发给模型的全部消息内容
			var sent strings.Builder
			for _, m := range capturedReqs[0].Messages {
				sent.WriteString(m.Text)
				sent.WriteString("\n")
				if m.ToolResult != nil {
					sent.WriteString(m.ToolResult.Content)
					sent.WriteString("\n")
				}
			}
			ctxText := sent.String()

			// 5. 逐项验收：原始目标/约束、决策/兼容、跨模块文件、真实验证结果、未完成项全部完整保留
			mustContain := []string{
				"<task_evidence>",
				"不得破坏旧版 /v1/orders JSON 响应字段",
				"零外部依赖",
				"折扣精度",
				"int64 cents",
				"api/handler.go",
				"service/order.go",
				"store/repo.go",
				"web/checkout.js",
				"go test ./service/...",
				"FAIL(exit=1)",
				"go test ./service/... ./api/...",
				"PASS",
				"更新 web/checkout.js 展示 DiscountedTotal",
			}
			for _, needle := range mustContain {
				if !strings.Contains(ctxText, needle) {
					t.Errorf("预算 %dK 压缩后发给模型的上下文丢失关键证据 %q\n实际上下文节选:\n%s",
						budget/1000, needle, clampUTF8Bytes(ctxText, 1200))
				}
			}

			// 6. 验证本地完整日志可按 log_ref 精确按需恢复（不常驻模型上下文）
			snap := s.Ledger().Snapshot()
			if len(snap.Validations) < 2 {
				t.Fatalf("应记录 2 次验证，实得 %d", len(snap.Validations))
			}
			failLog, ok := s.Ledger().GetLog(snap.Validations[0].LogRef)
			if !ok || !strings.Contains(failLog, "TestDiscountRounding") {
				t.Fatalf("应能按 log_ref=%s 取回完整失败测试日志，实得 ok=%v log=%q",
					snap.Validations[0].LogRef, ok, failLog)
			}
			// 确认压缩后确实减少了 token（没有越压越大）
			afterTokens := tokensOf(capturedReqs[0].Messages)
			if afterTokens >= beforeTokens {
				t.Errorf("预算 %dK 压缩后 token(%d) 应小于压缩前(%d)", budget/1000, afterTokens, beforeTokens)
			}
		})
	}
}

// TestPhase2_StaleValidationDetectedAfterSubsequentEdit 验证：
// 测试通过后再改代码，账本自动推进 CandidateVersion 并将旧验证标为 STALE。
func TestPhase2_StaleValidationDetectedAfterSubsequentEdit(t *testing.T) {
	l := NewEvidenceLedger()
	l.RecordTool(1, ToolCall{ID: "e1", Name: "Edit", Args: json.RawMessage(`{"path":"a.go","old_string":"1","new_string":"2"}`)},
		ToolOutcome{Content: "ok"})
	l.RecordTool(1, ToolCall{ID: "b1", Name: "Bash", Args: json.RawMessage(`{"command":"go test ./..."}`)},
		ToolOutcome{Content: "PASS"})

	brief1 := l.RenderBrief(4000)
	if strings.Contains(brief1, "STALE") {
		t.Fatalf("代码未变时验证不应标 STALE:\n%s", brief1)
	}

	// 再次修改文件，使先前验证针对的代码版本过期
	l.RecordTool(2, ToolCall{ID: "e2", Name: "Edit", Args: json.RawMessage(`{"path":"a.go","old_string":"2","new_string":"3"}`)},
		ToolOutcome{Content: "ok"})

	brief2 := l.RenderBrief(4000)
	if !strings.Contains(brief2, "STALE") {
		t.Fatalf("后续修改代码后，先前通过的验证必须标注 STALE:\n%s", brief2)
	}
}

// TestPhase2_R06_LoopCriticGetsVersionedDiffAndValidationEvidence 验证 R-06：
// 1. Loop Critic 收到的审稿上下文包含按文件版本整理的 diff 片段与测试结果；
// 2. 多轮打磨收拢历史后，账本中保存的文件版本、diff 与测试证据依然完整可用。
func TestPhase2_R06_LoopCriticGetsVersionedDiffAndValidationEvidence(t *testing.T) {
	m := &scriptedModel{replies: []scriptedReply{
		// 初稿第 1 步：改代码 + 跑测试
		{
			text: "修改代码并验证",
			toolCalls: []ToolCall{
				{ID: "c1", Name: "Edit", Args: json.RawMessage(`{"path":"service/calc.go","old_string":"a + b","new_string":"safeAdd(a, b)"}`)},
				{ID: "c2", Name: "Bash", Args: json.RawMessage(`{"command":"go test ./service/..."}`)},
			},
			inTok: 40, outTok: 20,
		},
		// 初稿第 2 步：输出初稿
		{text: "已完成 safeAdd 修改并通过测试。", inTok: 40, outTok: 20},
		// 第 1 轮 Critic：要求补充说明
		{text: "<loop_review>\nverdict: REVISE\nsummary: 需补充溢出边界说明\nissues:\n- 说明 int64 溢出处理\n</loop_review>", inTok: 30, outTok: 15},
		// 第 1 轮打磨输出定稿
		{text: "已完成 safeAdd（含 int64 溢出保护）并通过测试。", inTok: 50, outTok: 25},
		// 第 2 轮 Critic：通过
		{text: "<loop_review>\nverdict: PASS\nsummary: 改动与测试证据完整\ncriteria:\n- R1: PASS\n- C1: PASS\n</loop_review>", inTok: 30, outTok: 15},
	}}

	tools := noopTools{
		specs: []ToolSpec{{Name: "Edit"}, {Name: "Bash"}},
		exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
			if name == "Bash" {
				return ToolOutcome{Content: "ok  service/calc 0.05s\nPASS", Summary: "Bash 完成"}, true
			}
			return ToolOutcome{Content: "edited service/calc.go", Summary: "Edit 完成"}, true
		},
	}

	var criticReqs []ModelRequest
	sess := NewSession(LoopConfig{
		Model: m,
		Tools: tools,
		RequestHook: func(req ModelRequest) {
			if len(req.Tools) == 0 && strings.Contains(req.System, "Critic") {
				criticReqs = append(criticReqs, req)
			}
		},
	})

	res, refined := sess.RunLoopRefine(context.Background(), "修复 service/calc.go 溢出，约束：不得修改函数签名", LoopRefineConfig{MaxRounds: 3})
	if res.Reason != "completed" || res.VerifyStatus != VerifyPass || refined != 1 {
		t.Fatalf("期望 completed/PASS/1轮，实得 reason=%q verify=%q refined=%d", res.Reason, res.VerifyStatus, refined)
	}
	if len(criticReqs) == 0 {
		t.Fatal("未捕获到 Critic 请求")
	}
	criticBody := criticReqs[0].Messages[0].Text
	for _, want := range []string{"service/calc.go", "safeAdd(a, b)", "go test ./service/...", "PASS", "不得修改函数签名"} {
		if !strings.Contains(criticBody, want) {
			t.Errorf("R-06：Critic 审稿请求应包含版本化 diff/测试证据/约束 %q\n实得:\n%s", want, criticBody)
		}
	}

	// 收拢历史后，账本中仍完整保留文件版本、diff 与测试日志
	snap := sess.Ledger().Snapshot()
	if len(snap.Files) != 1 || snap.Files[0].Path != "service/calc.go" || snap.Files[0].DiffRef == "" {
		t.Fatalf("R-06：Loop 收拢历史后账本文件证据丢失: %+v", snap.Files)
	}
	if diff, ok := sess.Ledger().GetLog(snap.Files[0].DiffRef); !ok || !strings.Contains(diff, "safeAdd(a, b)") {
		t.Fatalf("R-06：应能按 diff_ref 取回真实 diff，实得 ok=%v diff=%q", ok, diff)
	}
	if len(snap.Validations) != 1 || !snap.Validations[0].Passed {
		t.Fatalf("R-06：Loop 收拢历史后账本验证证据丢失: %+v", snap.Validations)
	}
}

// TestPhase2_EvidenceLedgerLocalPersistenceRoundTrip 验证完整账本 JSON 序列化/恢复无损。
func TestPhase2_EvidenceLedgerLocalPersistenceRoundTrip(t *testing.T) {
	orig := NewEvidenceLedger()
	orig.CaptureUserPrompt("重构认证模块\n约束：保持 token 格式兼容")
	orig.AddAcceptance("全部 auth 单测全绿")
	orig.RecordDecision(DecisionEvidence{Topic: "签名算法", Choice: "保留 HS256", CompatConstraint: "旧 token 仍可验签", Turn: 1})
	orig.RecordTool(1, ToolCall{ID: "e1", Name: "Write", Args: json.RawMessage(`{"path":"auth/jwt.go","content":"package auth\n"}`)},
		ToolOutcome{Content: "ok"})
	orig.RecordTool(1, ToolCall{ID: "b1", Name: "Bash", Args: json.RawMessage(`{"command":"go test ./auth/..."}`)},
		ToolOutcome{Content: "ok auth 0.03s"})

	raw, err := orig.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON 失败: %v", err)
	}
	restored, err := UnmarshalEvidenceLedger(raw)
	if err != nil {
		t.Fatalf("UnmarshalEvidenceLedger 失败: %v", err)
	}

	s1, s2 := orig.Snapshot(), restored.Snapshot()
	if s1.Spec.OriginalPrompt != s2.Spec.OriginalPrompt || len(s2.Files) != 1 || len(s2.Validations) != 1 {
		t.Fatalf("恢复后账本不一致:\norig=%+v\nrestored=%+v", s1, s2)
	}
	if logText, ok := restored.GetLog(s2.Validations[0].LogRef); !ok || !strings.Contains(logText, "ok auth") {
		t.Fatalf("恢复后无法按 log_ref 取回本地日志: ok=%v text=%q", ok, logText)
	}
}

type capturingCrossModuleModel struct {
	onReq func(req ModelRequest)
}

func (m *capturingCrossModuleModel) Name() string { return "cross-module-mock" }

func (m *capturingCrossModuleModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	if m.onReq != nil {
		m.onReq(req)
	}
	ch := make(chan ModelDelta, 4)
	ch <- ModelDelta{Text: "已基于证据账本继续处理 web/checkout.js。"}
	ch <- ModelDelta{HasUsage: true, UsageIn: 300, UsageOut: 40}
	ch <- ModelDelta{Stop: "stop"}
	close(ch)
	return ch, nil
}
