package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV113B_OrdinaryBashDoesNotMasqueradeAsValidation(t *testing.T) {
	l := NewEvidenceLedger()
	l.RecordTool(1, ToolCall{Name: "Write", Args: json.RawMessage(`{"path":"a.go","content":"v1"}`)}, ToolOutcome{Content: "ok"})
	// 普通只读查询与普通写入命令都不应写入 ValidationEvidence，也不应把只读查询误判为变更
	verBeforeQuery := l.Snapshot().Checkpoint.CandidateVersion
	l.RecordTool(2, ToolCall{Name: "Bash", Args: json.RawMessage(`{"command":"git status"}`)}, ToolOutcome{Content: "clean"})
	if got := l.Snapshot().Checkpoint.CandidateVersion; got != verBeforeQuery {
		t.Fatalf("read-only query should not advance CandidateVersion: before=%s after=%s", verBeforeQuery, got)
	}
	if got := len(l.Snapshot().Validations); got != 0 {
		t.Fatalf("read-only git status must not be recorded as ValidationEvidence, got %d", got)
	}

	// 普通写入 Bash 必须推进版本，且不能冒充验收通过
	l.RecordTool(3, ToolCall{Name: "Bash", Args: json.RawMessage(`{"command":"echo v2 > a.go"}`)}, ToolOutcome{Content: ""})
	if got := l.Snapshot().Checkpoint.CandidateVersion; got == verBeforeQuery {
		t.Fatalf("mutating Bash command must advance CandidateVersion")
	}
	if got := len(l.Snapshot().Validations); got != 0 {
		t.Fatalf("ordinary Bash file write must not be recorded as ValidationEvidence, got %d", got)
	}
}

func TestV113B_WorkspaceIncludeExcludeAndExternalMutations(t *testing.T) {
	root := t.TempDir()
	mainFile := filepath.Join(root, "calc.go")
	if err := os.WriteFile(mainFile, []byte("package calc\nfunc Val() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	l := NewEvidenceLedger()
	l.BindWorkspace(root)

	// 登记一次绑定当前磁盘指纹的显式验证
	v := l.RecordValidation(ValidationEvidence{
		Command:       "go test ./...",
		CWD:           root,
		ExitCode:      0,
		Passed:        true,
		ExplicitCheck: true,
		Summary:       "PASS",
	}, "PASS")
	if got := l.ValidationFreshness(v); got != "CURRENT" {
		t.Fatalf("want CURRENT before changes, got %s", got)
	}

	// 1. 测试生成物 / 排除目录不应制造假变更
	if err := os.WriteFile(filepath.Join(root, "coverage.out"), []byte("mode: set\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "calc.test.exe"), []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".happy-bash-123"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".happy-bash-123", "out"), []byte("tmp"), 0o644); err != nil {
		t.Fatal(err)
	}
	if diff := l.SyncWorkspace(1, "noise"); diff.HasChanges() || diff.Unknown {
		t.Fatalf("excluded test/temp artifacts must not cause false mutation: %+v", diff)
	}
	if got := l.ValidationFreshness(v); got != "CURRENT" {
		t.Fatalf("validation should remain CURRENT after excluded artifacts, got %s", got)
	}

	// 2. 外部同长度编辑（return 1 -> return 2）必须被磁盘字节 SHA-256 识别并使旧验证 STALE
	if err := os.WriteFile(mainFile, []byte("package calc\nfunc Val() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diffEdit := l.SyncWorkspace(2, "external")
	if !diffEdit.HasChanges() || len(diffEdit.Modified) != 1 || diffEdit.Modified[0] != "calc.go" {
		t.Fatalf("external same-length edit not detected: %+v", diffEdit)
	}
	if got := l.ValidationFreshness(v); got != "STALE" {
		t.Fatalf("want STALE after external edit, got %s", got)
	}

	// 重新验证后测试新增、重命名、删除
	v2 := l.RecordValidation(ValidationEvidence{Command: "go test ./...", Passed: true, ExplicitCheck: true}, "PASS")
	extraFile := filepath.Join(root, "extra.go")
	if err := os.WriteFile(extraFile, []byte("package calc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := l.SyncWorkspace(3, "external"); len(d.Added) != 1 || d.Added[0] != "extra.go" {
		t.Fatalf("new file not detected: %+v", d)
	}
	if l.ValidationFreshness(v2) != "STALE" {
		t.Fatal("adding build-relevant file must invalidate prior PASS")
	}

	v3 := l.RecordValidation(ValidationEvidence{Command: "go test ./...", Passed: true, ExplicitCheck: true}, "PASS")
	renamed := filepath.Join(root, "renamed.go")
	if err := os.Rename(extraFile, renamed); err != nil {
		t.Fatal(err)
	}
	if d := l.SyncWorkspace(4, "external"); len(d.Added) != 1 || len(d.Removed) != 1 {
		t.Fatalf("rename must appear as add+remove: %+v", d)
	}
	if l.ValidationFreshness(v3) != "STALE" {
		t.Fatal("renaming file must invalidate prior PASS")
	}

	v4 := l.RecordValidation(ValidationEvidence{Command: "go test ./...", Passed: true, ExplicitCheck: true}, "PASS")
	if err := os.Remove(renamed); err != nil {
		t.Fatal(err)
	}
	if d := l.SyncWorkspace(5, "external"); len(d.Removed) != 1 || d.Removed[0] != "renamed.go" {
		t.Fatalf("delete not detected: %+v", d)
	}
	if l.ValidationFreshness(v4) != "STALE" {
		t.Fatal("deleting file must invalidate prior PASS")
	}
}

func TestV113B_CheckMutationDuringRunAndUnknownWorkspaceNeverClaimPass(t *testing.T) {
	t.Run("workspace_mutated_during_check_marks_unknown_not_pass", func(t *testing.T) {
		root := t.TempDir()
		f := filepath.Join(root, "app.go")
		if err := os.WriteFile(f, []byte("package app\n// v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mainM := &scriptedModel{replies: []scriptedReply{{text: "draft v1"}}}
		judgeCalls := 0
		judgeM := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			judgeCalls++
			return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\n</loop_review>"}, {Stop: "stop"}}
		}}
		s := NewSession(LoopConfig{Model: mainM, JudgeModel: judgeM, Tools: noopTools{}, WorkspaceRoot: root})

		res, _ := s.RunLoopRefine(context.Background(), "verify", LoopRefineConfig{
			MaxRounds: 1,
			Check:     &CheckSpec{Command: "synthetic-check", CWD: root},
			CheckRunner: func(ctx context.Context, spec CheckSpec) CheckResult {
				// 校验进行期间文件被修改，前后版本不一致！
				_ = os.WriteFile(f, []byte("package app\n// mutated-mid-check\n"), 0o644)
				return CheckResult{Command: spec.Command, CWD: root, ExitCode: 0, Passed: true, Executed: true, Status: CheckPassed, Output: "PASS"}
			},
		})
		if res.VerifyStatus == VerifyPass || res.VerifyStatus != VerifyUnknown {
			t.Fatalf("check with mid-run workspace mutation must never claim PASS; got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		if judgeCalls != 0 {
			t.Fatalf("should not proceed to Judge PASS after mid-check mutation, judgeCalls=%d", judgeCalls)
		}
		vals := s.Ledger().Snapshot().Validations
		if len(vals) != 1 || s.Ledger().ValidationFreshness(vals[0]) != "STALE" {
			t.Fatalf("mid-check validation must be recorded as STALE against final version, got %+v", vals)
		}
	})

	t.Run("workspace_scan_unknown_marks_unknown_and_blocks_pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "b.go"), []byte("package a\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		origMax := wsScanMaxFiles
		wsScanMaxFiles = 1 // 强制触发超限 → WorkspaceUnknown=true
		defer func() { wsScanMaxFiles = origMax }()

		mainM := &scriptedModel{replies: []scriptedReply{{text: "draft v1"}}}
		judgeM := &roleMockModel{provider: "j", model: "jm", handler: func(call int, req ModelRequest) []ModelDelta {
			return []ModelDelta{{Text: "<loop_review>\nverdict: PASS\nsummary: ok\n</loop_review>"}, {Stop: "stop"}}
		}}
		s := NewSession(LoopConfig{Model: mainM, JudgeModel: judgeM, Tools: noopTools{}, WorkspaceRoot: root})

		res, _ := s.RunLoopRefine(context.Background(), "check", LoopRefineConfig{
			MaxRounds: 1,
			Check:     &CheckSpec{Command: "go test ./...", CWD: root},
			CheckRunner: func(ctx context.Context, spec CheckSpec) CheckResult {
				return CheckResult{Command: spec.Command, CWD: root, ExitCode: 0, Passed: true, Executed: true, Status: CheckPassed, Output: "PASS"}
			},
		})
		if res.VerifyStatus == VerifyPass || res.VerifyStatus != VerifyUnknown {
			t.Fatalf("unknown workspace state must produce VerifyUnknown (never PASS), got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		brief := s.Ledger().RenderBrief(4000)
		if !strings.Contains(brief, "[UNKNOWN:") {
			t.Fatalf("RenderBrief should surface [UNKNOWN:] when workspace cannot be confirmed:\n%s", brief)
		}
	})

	t.Run("check_result_binds_metadata_timestamps_and_fingerprint", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
		cr := s.runProgrammaticCheck(context.Background(), CheckSpec{Command: "go test ./...", CWD: root}, func(ctx context.Context, spec CheckSpec) CheckResult {
			return CheckResult{Command: spec.Command, CWD: root, ExitCode: 0, Passed: true, Executed: true, Status: CheckPassed, Output: "ok a 0.01s"}
		})
		if !cr.Passed || cr.WorkspaceFingerprint == "" || cr.BeforeFingerprint != cr.AfterFingerprint {
			t.Fatalf("expected clean bound fingerprint, got %+v", cr)
		}
		if cr.LogRef == "" || cr.StartedAt.IsZero() || cr.FinishedAt.IsZero() || cr.FinishedAt.Before(cr.StartedAt) {
			t.Fatalf("check metadata incomplete: %+v", cr)
		}
		vals := s.Ledger().Snapshot().Validations
		if len(vals) != 1 || vals[0].WorkspaceFingerprint != cr.WorkspaceFingerprint || vals[0].CWD != root || !vals[0].ExplicitCheck {
			t.Fatalf("validation evidence metadata mismatch: %+v", vals)
		}
	})
}
