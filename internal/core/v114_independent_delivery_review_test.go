package core

import (
	"context"
	"strings"
	"testing"
)

// 独立验收反例（v1.14.1 收口）：三条均来自外部独立评审
// happy-agent-v1.14.1-independent-delivery-review.md 附录，保持原始断言不变。
func TestIndependentV114ContradictoryJudgeCannotPass(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("loop", "workspace", true)
	main := &stageCFnModel{name: "main", fn: func(_ int, _ ModelRequest) ModelDelta { return ModelDelta{Text: "draft"} }}
	judge := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "<loop_review>\nverdict: PASS\ncriteria:\n- R1: FAIL\nissues:\n- required permission check missing\n</loop_review>"}
	}}
	s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: noopContractTools{}, WorkspaceRoot: root})
	r, cp, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{Profile: prof, WorkspaceRoot: root, UserPrompt: "Implement module", Acceptance: []string{"must enforce permission checks"}, MaxRounds: 1, Check: &CheckSpec{Command: "go test"}, CheckRunner: func(_ context.Context, x CheckSpec) CheckResult {
		return CheckResult{Command: x.Command, Passed: true, Executed: true, Status: CheckPassed}
	}})
	if err == nil && r.VerifyStatus == VerifyPass {
		t.Fatalf("PASS despite explicit MUST failure: status=%s reviews=%+v", r.VerifyStatus, cp.Reviews)
	}
}
func TestIndependentV114RequiredTestCannotPassWithoutEvidence(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("loop", "workspace", false)
	main := &stageCFnModel{name: "main", fn: func(_ int, _ ModelRequest) ModelDelta { return ModelDelta{Text: "draft, tests not run"} }}
	judge := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "<loop_review>\nverdict: PASS\nsummary: looks good\nissues: none\n</loop_review>"}
	}}
	s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: noopContractTools{}, WorkspaceRoot: root})
	r, cp, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{Profile: prof, WorkspaceRoot: root, UserPrompt: "Implement module. Must run go test ./... and pass.", Acceptance: []string{"go test ./... must run and pass"}, MaxRounds: 1})
	if err == nil && r.VerifyStatus == VerifyPass {
		t.Fatalf("PASS without required actual test and no criteria evidence, status=%s reviews=%+v validations=%d", r.VerifyStatus, cp.Reviews, len(cp.Evidence.Validations))
	}
}
func TestIndependentV114SeparateLoopTasksDoNotMergeContracts(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("loop", "workspace", false)
	main := &stageCFnModel{name: "main", fn: func(_ int, _ ModelRequest) ModelDelta { return ModelDelta{Text: "draft"} }}
	judge := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "<loop_review>\nverdict: PASS\ncriteria: R1: PASS\n</loop_review>"}
	}}
	s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: noopContractTools{}, WorkspaceRoot: root, SessionID: "sess"})
	_, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{TaskID: "task-a", Profile: prof, WorkspaceRoot: root, UserPrompt: "Create alpha", Acceptance: []string{"alpha-only-criterion"}, Constraints: []string{"alpha-only-constraint"}, MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, cp, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{TaskID: "task-b", Profile: prof, WorkspaceRoot: root, UserPrompt: "Create beta", Acceptance: []string{"beta-only-criterion"}, MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(cp.Acceptance, "|"), "alpha-only") || strings.Contains(strings.Join(cp.Constraints, "|"), "alpha-only") {
		t.Fatalf("new task-b contains task-a acceptance/constraints: acceptance=%v constraints=%v", cp.Acceptance, cp.Constraints)
	}
}
