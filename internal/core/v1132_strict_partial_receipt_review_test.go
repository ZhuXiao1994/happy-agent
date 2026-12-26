package core

import (
	"context"
	"testing"
)

func TestIndependentV1132StrictWithNewerKnownReceiptAndUnsettledPhase(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("goal", "workspace", false)
	l := NewEvidenceLedger()
	l.BindWorkspace(root)
	cp := DurableCheckpoint{TaskID: "task", SessionID: "session", WorkspaceRoot: root, Profile: prof, Stage: StageAwaitingModel, Round: 1, MaxRounds: 1, BudgetUSD: 1, UnknownBudgetPolicy: UnknownBudgetStrict, WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint, Evidence: l.Snapshot()}
	// 模拟第一个调用已入账，第二个请求已发出但进程在 usage 出现前被强杀。
	// 检查点仍是 awaiting_model；无法据此证明没有第二个未确认调用。
	rec := UsageRecord{CallID: "first-call", TaskID: "task", SessionID: "session", Stage: RoleMain, InputTokens: 20000, UsageStatus: UsageKnown, CostKnown: true, ActualCostUSD: 0.02}
	model := &scriptedModel{replies: []scriptedReply{{text: "<goal_check>\nstatus: met\nevidence: done\n</goal_check>"}}}
	s := NewSession(LoopConfig{Model: model, Tools: noopTools{}, WorkspaceRoot: root})
	r, out, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{WorkspaceRoot: root, ResumeFrom: &cp, RecoveredUsageRecords: []UsageRecord{rec}})
	if len(model.reqs) > 0 {
		t.Fatalf("strict resumed despite unresolved model phase and partial receipt: calls=%d reason=%s uncertain=%v spent=%.4f err=%v", len(model.reqs), r.Reason, out.BudgetUncertain, out.SpentUSD, err)
	}
}
