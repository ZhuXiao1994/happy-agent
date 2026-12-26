package core

import (
	"context"
	"encoding/json"
	"testing"
)

func TestV112CheckRefuseAndStopDoesNotContinue(t *testing.T) {
	m := &scriptedModel{replies: []scriptedReply{{text: "initial draft"}, {text: "unexpected continuation after stop"}}}
	tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
		return ToolOutcome{Content: "user refused and stopped", IsError: true, Stop: true}, true
	}}
	s := NewSession(LoopConfig{Model: m, Tools: tools})
	r, _ := s.RunLoopRefine(context.Background(), "fixture", LoopRefineConfig{MaxRounds: 1, Check: &CheckSpec{Command: "synthetic check"}})
	if r.Reason != "aborted" || len(m.reqs) != 1 {
		t.Fatalf("want aborted after 1 main call; result=%s model calls=%d", r.Reason, len(m.reqs))
	}
}
func TestV112BashMutationInvalidatesPriorValidation(t *testing.T) {
	l := NewEvidenceLedger()
	l.RecordTool(1, ToolCall{Name: "Write", Args: json.RawMessage(`{"path":"fixture.go","content":"v1"}`)}, ToolOutcome{Content: "written"})
	l.RecordTool(2, ToolCall{Name: "Bash", Args: json.RawMessage(`{"command":"go test ./..."}`)}, ToolOutcome{Content: "PASS"})
	old := l.Snapshot().Checkpoint.CandidateVersion
	// Synthetic outcome represents a successful Bash file write; no command is executed.
	l.RecordTool(3, ToolCall{Name: "Bash", Args: json.RawMessage(`{"command":"echo v2 > fixture.go"}`)}, ToolOutcome{Content: ""})
	after := l.Snapshot()
	if after.Checkpoint.CandidateVersion == old {
		t.Fatalf("candidate version unchanged after Bash mutation: %s; old test remains current", old)
	}
}
func TestV112RolePricingBudgetMatchesLedger(t *testing.T) {
	main := &roleMockModel{provider: "cheap", model: "fast", handler: func(call int, req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "draft"}, {UsageIn: 1, HasUsage: true}, {Stop: "stop"}}
	}}
	judge := &roleMockModel{provider: "premium", model: "review", handler: func(call int, req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "<loop_review>\nverdict: REVISE\nissues:\n- correct issue\n</loop_review>"}, {UsageIn: 1000, HasUsage: true}, {Stop: "stop"}}
	}}
	ct := &CostTracker{Budget: 0.005, InputPerMillion: 1}
	ul := NewUsageLedger()
	s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: noopTools{}, Cost: ct, UsageLedger: ul, PricingFor: func(provider, model string) ModelPricing {
		rate := 1.0
		if provider == "premium" {
			rate = 10
		}
		return ModelPricing{Known: true, InputPerMillion: rate}
	}})
	r, _ := s.RunLoopRefine(context.Background(), "fixture", LoopRefineConfig{MaxRounds: 1})
	sum := ul.TaskSummary("")
	if sum.ActualCostUSD > ct.Budget && (!ct.Exceeded() || len(main.reqs) > 1) {
		t.Fatalf("ledger cost %.6f exceeds budget %.6f, tracker cost %.6f, model calls %d, reason %s", sum.ActualCostUSD, ct.Budget, ct.Cost(), len(main.reqs), r.Reason)
	}
}
