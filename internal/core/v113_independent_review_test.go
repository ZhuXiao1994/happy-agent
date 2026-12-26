package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIndependentV113CompletedDriftCannotReturnOldPass(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.go")
	if e := os.WriteFile(file, []byte("package a\n"), 0600); e != nil {
		t.Fatal(e)
	}
	prof, _ := ExpandModePreset("goal", "workspace", true)
	l := NewEvidenceLedger()
	l.BindWorkspace(root)
	cp := DurableCheckpoint{TaskID: "task", WorkspaceRoot: root, Profile: prof, Stage: StageCompleted, VerifyStatus: VerifyPass, Round: 1, MaxRounds: 2, BestCandidate: "old PASS", WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint, Evidence: l.Snapshot(), Check: &CheckSpec{Command: "go test"}}
	if e := os.WriteFile(file, []byte("broken source\n"), 0600); e != nil {
		t.Fatal(e)
	}
	m := &scriptedModel{replies: []scriptedReply{{text: "new"}}}
	s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
	r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{WorkspaceRoot: root, ResumeFrom: &cp, AllowWorkspaceDrift: true})
	if err == nil && r.VerifyStatus == VerifyPass && len(m.reqs) == 0 {
		t.Fatalf("old PASS returned on changed disk: reason=%s status=%s model calls=%d", r.Reason, r.VerifyStatus, len(m.reqs))
	}
}
func TestIndependentV113FingerprintLargeContent(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "data.json")
	n := int(wsHashMaxFileBytes) + 1
	if e := os.WriteFile(file, []byte(strings.Repeat("a", n)), 0600); e != nil {
		t.Fatal(e)
	}
	ts := time.Unix(1700000000, 0)
	if e := os.Chtimes(file, ts, ts); e != nil {
		t.Fatal(e)
	}
	a := SnapshotWorkspace(root)
	if e := os.WriteFile(file, []byte(strings.Repeat("b", n)), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Chtimes(file, ts, ts); e != nil {
		t.Fatal(e)
	}
	b := SnapshotWorkspace(root)
	if !a.Unknown && !b.Unknown && a.Fingerprint == b.Fingerprint {
		t.Fatalf("different %d byte files, same fingerprint %s; entry=%s", n, a.Fingerprint, b.Files["data.json"])
	}
}
func TestIndependentV113ResumeWithoutTrackerBudget(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("goal", "workspace", false)
	l := NewEvidenceLedger()
	l.BindWorkspace(root)
	cp := DurableCheckpoint{TaskID: "task", WorkspaceRoot: root, Profile: prof, Stage: StageInterrupted, Round: 1, MaxRounds: 1, BudgetUSD: 0.01, SpentUSD: 0.02, WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint, Evidence: l.Snapshot()}
	m := &scriptedModel{replies: []scriptedReply{{text: "model must not be called"}}}
	s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
	r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{WorkspaceRoot: root, ResumeFrom: &cp})
	if len(m.reqs) > 0 {
		t.Fatalf("resume made %d model calls despite persisted budget exceeded; reason=%s err=%v", len(m.reqs), r.Reason, err)
	}
}
func TestIndependentV113GoalNotMetSurvivesResume(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("goal", "workspace", true)
	ctx, cancel := context.WithCancel(context.Background())
	m := &scriptedModel{replies: []scriptedReply{{text: "still missing a feature\n<goal_check>\nstatus: not_met\nevidence: feature missing\n</goal_check>"}}}
	s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
	_, cp, err := s.RunResumableTask(ctx, ResumableTaskConfig{TaskID: "task", WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "implement feature", Check: &CheckSpec{Command: "go test"}, OnStagePersist: func(stage TaskStage, _ DurableCheckpoint) {
		if stage == StageRunningCheck {
			cancel()
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	s2 := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
	r, _, err := s2.RunResumableTask(context.Background(), ResumableTaskConfig{WorkspaceRoot: root, ResumeFrom: &cp, CheckRunner: func(_ context.Context, s CheckSpec) CheckResult {
		return CheckResult{Command: s.Command, ExitCode: 0, Passed: true, Executed: true, Status: CheckPassed}
	}})
	if err == nil && r.VerifyStatus == VerifyPass {
		t.Fatalf("not_met became PASS after resume, reason=%s completed ops=%v", r.Reason, cp.CompletedOps)
	}
}
func TestIndependentV113ActualTaskIDUsedByLedger(t *testing.T) {
	root := t.TempDir()
	prof, _ := ExpandModePreset("goal", "workspace", false)
	ul := NewUsageLedger()
	m := &scriptedModel{replies: []scriptedReply{{text: "<goal_check>\nstatus: met\nevidence: done\n</goal_check>", inTok: 100, outTok: 50}}}
	s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root, SessionID: "session-a", UsageLedger: ul})
	_, cp, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{WorkspaceRoot: root, TaskID: "task-a", SessionID: "session-a", Profile: prof, MaxRounds: 1, UserPrompt: "do task"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ul.TaskSummary(cp.TaskID); got.InputTokens != 100 {
		t.Fatalf("task %s input tokens=%d, session alias input=%d", cp.TaskID, got.InputTokens, ul.TaskSummary("session-a").InputTokens)
	}
}
