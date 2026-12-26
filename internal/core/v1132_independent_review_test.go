package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestReview1131CheckpointWriteFailurePreventsTool(t *testing.T) {
	root := t.TempDir()
	cpPath := filepath.Join(t.TempDir(), "task.json")
	prof, _ := ExpandModePreset("goal", "workspace", false)
	model := &scriptedModel{replies: []scriptedReply{{toolCalls: []ToolCall{{ID: "w1", Name: "Write", Args: json.RawMessage(`{"path":"marker.txt","content":"changed"}`)}}}, {text: "<goal_check>\nstatus: met\nevidence: done\n</goal_check>"}}}
	calls := 0
	tools := noopTools{specs: []ToolSpec{{Name: "Write"}}, exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
		calls++
		if err := os.WriteFile(filepath.Join(root, "marker.txt"), []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		return ToolOutcome{Content: "written"}, true
	}}
	s := NewSession(LoopConfig{Model: model, Tools: tools, WorkspaceRoot: root})
	_, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "write marker", CheckpointPath: cpPath, OnStagePersist: func(stage TaskStage, _ DurableCheckpoint) {
		if stage == StageAwaitingModel {
			if e := os.Remove(cpPath); e != nil {
				t.Fatal(e)
			}
			if e := os.Mkdir(cpPath, 0700); e != nil {
				t.Fatal(e)
			}
		}
	}})
	if calls != 0 {
		t.Fatalf("tool executed %d times despite durable in-flight save failure; final error=%v", calls, err)
	}
}
func TestReview1131RecoveredLedgerNewerThanCheckpoint(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("goal", "workspace", false)
	l := NewEvidenceLedger()
	l.BindWorkspace(root)
	cp := DurableCheckpoint{TaskID: "task-a", SessionID: "s", WorkspaceRoot: root, Profile: prof, Stage: StageAwaitingModel, Round: 1, MaxRounds: 1, BudgetUSD: 0.01, WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint, Evidence: l.Snapshot()}
	ul := NewUsageLedger()
	ul.Record(UsageRecord{CallID: "already-billed", TaskID: "task-a", SessionID: "s", InputTokens: 20000, UsageStatus: UsageKnown, Stage: RoleMain}, ModelPricing{InputPerMillion: 1, Known: true})
	if ul.TaskSummary("task-a").ActualCostUSD < 0.019 {
		t.Fatal("bad fixture")
	}
	model := &scriptedModel{replies: []scriptedReply{{text: "<goal_check>\nstatus: met\nevidence: done\n</goal_check>"}}}
	s := NewSession(LoopConfig{Model: model, Tools: noopTools{}, WorkspaceRoot: root, UsageLedger: ul})
	r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{WorkspaceRoot: root, ResumeFrom: &cp})
	if len(model.reqs) > 0 {
		t.Fatalf("new request despite ledger already spent $0.02 > $0.01 checkpoint budget; calls=%d reason=%s err=%v", len(model.reqs), r.Reason, err)
	}
}
func TestReview1131CheckSideEffectRepeatedAfterCancel(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("goal", "workspace", true)
	model := &scriptedModel{replies: []scriptedReply{{text: "<goal_check>\nstatus: met\nevidence: done\n</goal_check>"}}}
	s := NewSession(LoopConfig{Model: model, Tools: noopTools{}, WorkspaceRoot: root})
	ctx, cancel := context.WithCancel(context.Background())
	cpPath := filepath.Join(t.TempDir(), "checkpoint.json")
	// 外部临时计数器代表有副作用的用户校验脚本，不接触真实系统。
	counter := 0
	_, cp, err := s.RunResumableTask(ctx, ResumableTaskConfig{WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "do task", CheckpointPath: cpPath, Check: &CheckSpec{Command: "synthetic-check"}, CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
		counter++
		cancel()
		return CheckResult{Command: s.Command, Executed: true, Status: CheckCanceled, Err: "canceled"}
	}})
	if err != nil {
		t.Fatal(err)
	}
	s2 := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
	r, _, err := s2.RunResumableTask(context.Background(), ResumableTaskConfig{WorkspaceRoot: root, ResumeFrom: &cp, CheckpointPath: cpPath, CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
		counter++
		return CheckResult{Command: s.Command, Executed: true, Passed: true, Status: CheckPassed}
	}})
	if counter > 1 {
		t.Fatalf("check with uncertain effects repeated without explicit confirmation, calls=%d reason=%s err=%v", counter, r.Reason, err)
	}
}
