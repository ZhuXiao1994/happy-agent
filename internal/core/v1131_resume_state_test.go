package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestV1131A_CompletedResumeDriftDeleteAddUnknownOldSchemaAndIdempotent(t *testing.T) {
	t.Run("unchanged_disk_stays_idempotent_zero_calls", func(t *testing.T) {
		root := t.TempDir()
		f := filepath.Join(root, "a.go")
		if err := os.WriteFile(f, []byte("package a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		prof, _ := ExpandModePreset("goal", "workspace", true)
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		l.RecordValidation(ValidationEvidence{
			Command: "go test", ExitCode: 0, Passed: true, ExplicitCheck: true, Summary: "PASS",
		}, "PASS")
		cp := DurableCheckpoint{
			TaskID: "t-idem", WorkspaceRoot: root, Profile: prof,
			Stage: StageCompleted, VerifyStatus: VerifyPass, Round: 1, MaxRounds: 2,
			BestCandidate:        "done ok",
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
			Check:                &CheckSpec{Command: "go test"},
		}
		m := &scriptedModel{replies: []scriptedReply{{text: "must not be called"}}}
		s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp,
		})
		if err != nil || r.Reason != "completed" || r.VerifyStatus != VerifyPass || len(m.reqs) != 0 {
			t.Fatalf("expected idempotent PASS with 0 calls, got r=%+v calls=%d err=%v", r, len(m.reqs), err)
		}
	})

	driftCases := []struct {
		name   string
		mutate func(t *testing.T, root string)
	}{
		{
			name: "modified_file",
			mutate: func(t *testing.T, root string) {
				if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a // broken\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "deleted_file",
			mutate: func(t *testing.T, root string) {
				if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "added_file",
			mutate: func(t *testing.T, root string) {
				if err := os.WriteFile(filepath.Join(root, "extra.go"), []byte("package a\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range driftCases {
		t.Run(tc.name+"_invalidates_old_pass_without_rerunning_write", func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			prof, _ := ExpandModePreset("goal", "workspace", true)
			l := NewEvidenceLedger()
			l.BindWorkspace(root)
			l.RecordValidation(ValidationEvidence{
				Command: "go test", ExitCode: 0, Passed: true, ExplicitCheck: true, Summary: "PASS",
			}, "PASS")
			cp := DurableCheckpoint{
				TaskID: "t-drift", WorkspaceRoot: root, Profile: prof,
				Stage: StageCompleted, VerifyStatus: VerifyPass, Round: 1, MaxRounds: 2,
				GoalStatus: "met", GoalRound: 1,
				BestCandidate:        "old PASS",
				WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
				Evidence:             l.Snapshot(),
				Check:                &CheckSpec{Command: "go test"},
			}
			tc.mutate(t, root)

			// 1) 未允许漂移 → 明确返回 WorkspaceDriftError
			sReject := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
			_, _, rerr := sReject.RunResumableTask(context.Background(), ResumableTaskConfig{
				WorkspaceRoot: root, ResumeFrom: &cp,
			})
			var wde *WorkspaceDriftError
			if !errors.As(rerr, &wde) {
				t.Fatalf("expected WorkspaceDriftError, got %v", rerr)
			}

			// 2) 允许漂移 → 废止旧 PASS，重跑 check 而不重跑写步骤；check 失败则返回 FAIL
			m := &scriptedModel{replies: []scriptedReply{{text: "must not re-execute write"}}}
			checkCalls := 0
			sAllow := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
			r, gotCP, err := sAllow.RunResumableTask(context.Background(), ResumableTaskConfig{
				WorkspaceRoot: root, ResumeFrom: &cp, AllowWorkspaceDrift: true,
				CheckRunner: func(_ context.Context, spec CheckSpec) CheckResult {
					checkCalls++
					return CheckResult{Command: spec.Command, ExitCode: 1, Passed: false, Executed: true, Status: CheckFailed, Output: "FAIL"}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if r.VerifyStatus == VerifyPass || r.VerifyStatus != VerifyFail || checkCalls != 1 || len(m.reqs) != 0 {
				t.Fatalf("drift reverify expected FAIL without re-running write: r=%+v checkCalls=%d modelCalls=%d cp=%+v",
					r, checkCalls, len(m.reqs), gotCP)
			}

			// 3) 即使重跑 check 返回 PASS，因 GoalStatus 已被废止，也不能复用旧 PASS
			sAllowPass := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
			r2, _, err := sAllowPass.RunResumableTask(context.Background(), ResumableTaskConfig{
				WorkspaceRoot: root, ResumeFrom: &cp, AllowWorkspaceDrift: true,
				CheckRunner: func(_ context.Context, spec CheckSpec) CheckResult {
					return CheckResult{Command: spec.Command, ExitCode: 0, Passed: true, Executed: true, Status: CheckPassed, Output: "PASS"}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if r2.VerifyStatus == VerifyPass || r2.VerifyStatus != VerifyUnknown {
				t.Fatalf("drifted goal task without fresh judgment must be UNKNOWN, got r=%+v", r2)
			}
		})
	}

	t.Run("unknown_workspace_blocks_old_pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "b.go"), []byte("package a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		prof, _ := ExpandModePreset("goal", "workspace", true)
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		cp := DurableCheckpoint{
			TaskID: "t-unk", WorkspaceRoot: root, Profile: prof,
			Stage: StageCompleted, VerifyStatus: VerifyPass, Round: 1, MaxRounds: 2,
			BestCandidate:        "old PASS",
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
			Check:                &CheckSpec{Command: "go test"},
		}

		origMax := wsScanMaxFiles
		wsScanMaxFiles = 1
		defer func() { wsScanMaxFiles = origMax }()

		m := &scriptedModel{replies: []scriptedReply{{text: "must not run"}}}
		s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, AllowWorkspaceDrift: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if r.VerifyStatus != VerifyUnknown || len(m.reqs) != 0 {
			t.Fatalf("unknown workspace must return UNKNOWN with 0 calls, got r=%+v calls=%d", r, len(m.reqs))
		}
	})

	t.Run("old_schema_missing_fingerprint_cannot_reuse_old_pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		prof, _ := ExpandModePreset("goal", "workspace", false)
		cp := DurableCheckpoint{
			TaskID: "t-old", WorkspaceRoot: root, Profile: prof,
			Stage: StageCompleted, VerifyStatus: VerifyPass, Round: 1, MaxRounds: 2,
			BestCandidate:        "old PASS",
			WorkspaceFingerprint: "", // 旧 schema 缺少指纹
		}
		s1 := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
		_, _, err1 := s1.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp,
		})
		var wue *WorkspaceUnknownError
		if !errors.As(err1, &wue) {
			t.Fatalf("missing fingerprint without allow-drift must return WorkspaceUnknownError, got %v", err1)
		}
		s2 := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
		r2, _, err2 := s2.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, AllowWorkspaceDrift: true,
		})
		if err2 != nil || r2.VerifyStatus != VerifyUnknown {
			t.Fatalf("missing fingerprint with allow-drift must invalidate to UNKNOWN, got r=%+v err=%v", r2, err2)
		}
	})
}

func TestV1131B_GoalJudgmentPersistenceAcrossCancelPoints(t *testing.T) {
	passCheck := func(_ context.Context, s CheckSpec) CheckResult {
		return CheckResult{Command: s.Command, ExitCode: 0, Passed: true, Executed: true, Status: CheckPassed, Output: "PASS"}
	}

	t.Run("met_plus_check_pass_returns_pass", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("goal", "workspace", true)
		m := &scriptedModel{replies: []scriptedReply{
			{text: "done\n<goal_check>\nstatus: met\nevidence: all reqs met\n</goal_check>"},
		}}
		s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
		r, cp, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			TaskID: "g-met", WorkspaceRoot: root, Profile: prof, MaxRounds: 2, UserPrompt: "do",
			Check: &CheckSpec{Command: "go test"}, CheckRunner: passCheck,
		})
		if err != nil || r.VerifyStatus != VerifyPass || cp.GoalStatus != "met" {
			t.Fatalf("expected met+PASS, got r=%+v cp.GoalStatus=%q err=%v", r, cp.GoalStatus, err)
		}
	})

	t.Run("not_met_plus_check_pass_continues_to_next_round_when_budget_remains", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("goal", "workspace", true)
		ctx, cancel := context.WithCancel(context.Background())
		m1 := &scriptedModel{replies: []scriptedReply{
			{text: "partial\n<goal_check>\nstatus: not_met\nevidence: missing edge case\n</goal_check>"},
		}}
		s1 := NewSession(LoopConfig{Model: m1, Tools: noopTools{}, WorkspaceRoot: root})
		_, cp, err := s1.RunResumableTask(ctx, ResumableTaskConfig{
			TaskID: "g-cont", WorkspaceRoot: root, Profile: prof, MaxRounds: 2, UserPrompt: "do",
			Check: &CheckSpec{Command: "go test"},
			OnStagePersist: func(stage TaskStage, _ DurableCheckpoint) {
				if stage == StageRunningCheck {
					cancel()
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if cp.GoalStatus != "not_met" || cp.GoalEvidence != "missing edge case" || cp.GoalRound != 1 {
			t.Fatalf("goal judgment not persisted before check: %+v", cp)
		}
		m2 := &scriptedModel{replies: []scriptedReply{
			{text: "completed edge case\n<goal_check>\nstatus: met\nevidence: edge case done\n</goal_check>"},
		}}
		s2 := NewSession(LoopConfig{Model: m2, Tools: noopTools{}, WorkspaceRoot: root})
		r, cp2, err := s2.RunResumableTask(context.Background(), ResumableTaskConfig{
			TaskID: "g-cont", WorkspaceRoot: root, Profile: prof, MaxRounds: 2,
			ResumeFrom: &cp, CheckRunner: passCheck,
		})
		if err != nil || r.VerifyStatus != VerifyPass || cp2.Round != 2 || len(m2.reqs) != 1 {
			t.Fatalf("expected round 2 continuation to PASS, got r=%+v round=%d calls=%d err=%v", r, cp2.Round, len(m2.reqs), err)
		}
	})

	t.Run("blocked_stops_immediately_on_resume", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("goal", "workspace", true)
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		cp := DurableCheckpoint{
			TaskID: "g-blk", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, Round: 1, MaxRounds: 3,
			GoalStatus: "blocked", GoalEvidence: "missing api token", GoalRound: 1,
			CompletedOps:         []string{"round-1:execute"},
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
			Check:                &CheckSpec{Command: "go test"},
		}
		m := &scriptedModel{replies: []scriptedReply{{text: "must not run"}}}
		s := NewSession(LoopConfig{Model: m, Tools: noopTools{}, WorkspaceRoot: root})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, CheckRunner: passCheck,
		})
		if err != nil || r.VerifyStatus != VerifyBlocked || r.Reason != "blocked" || len(m.reqs) != 0 {
			t.Fatalf("blocked must stop with 0 calls, got r=%+v calls=%d err=%v", r, len(m.reqs), err)
		}
	})

	t.Run("missing_goal_status_old_checkpoint_never_passes", func(t *testing.T) {
		root := t.TempDir()
		prof, _ := ExpandModePreset("goal", "workspace", true)
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		cp := DurableCheckpoint{
			TaskID: "g-miss", WorkspaceRoot: root, Profile: prof,
			Stage: StageInterrupted, Round: 1, MaxRounds: 1,
			CompletedOps:         []string{"round-1:execute"},
			WorkspaceFingerprint: SnapshotWorkspace(root).Fingerprint,
			Evidence:             l.Snapshot(),
			Check:                &CheckSpec{Command: "go test"},
		}
		s := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: noopTools{}, WorkspaceRoot: root})
		r, _, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{
			WorkspaceRoot: root, ResumeFrom: &cp, CheckRunner: passCheck,
		})
		if err != nil || r.VerifyStatus == VerifyPass || r.VerifyStatus != VerifyUnknown {
			t.Fatalf("missing goal status must return UNKNOWN, got r=%+v err=%v", r, err)
		}
	})

	cancelPoints := []string{"writing_files", "before_check", "during_check", "after_check"}
	for _, pt := range cancelPoints {
		t.Run("cancel_at_"+pt+"_matches_non_canceled_control", func(t *testing.T) {
			root := t.TempDir()
			prof, _ := ExpandModePreset("goal", "workspace", true)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m1 := &scriptedModel{replies: []scriptedReply{
				{
					text:      "wrote file",
					toolCalls: []ToolCall{{ID: "w1", Name: "Write", Args: json.RawMessage(`{"path":"x.go","content":"package x\n"}`)}},
				},
				{text: "still incomplete\n<goal_check>\nstatus: not_met\nevidence: todo\n</goal_check>"},
			}}
			writeTools := noopTools{
				specs: []ToolSpec{{Name: "Write"}},
				exec: func(_ context.Context, name string, args []byte) (ToolOutcome, bool) {
					var a struct {
						Path    string `json:"path"`
						Content string `json:"content"`
					}
					_ = json.Unmarshal(args, &a)
					_ = os.WriteFile(filepath.Join(root, a.Path), []byte(a.Content), 0o600)
					return ToolOutcome{Content: "ok"}, true
				},
			}
			s1 := NewSession(LoopConfig{Model: m1, Tools: writeTools, WorkspaceRoot: root})
			_, cp, err := s1.RunResumableTask(ctx, ResumableTaskConfig{
				TaskID: "g-cp-" + pt, WorkspaceRoot: root, Profile: prof, MaxRounds: 1, UserPrompt: "do",
				Check: &CheckSpec{Command: "go test"},
				CheckRunner: func(cctx context.Context, spec CheckSpec) CheckResult {
					if pt == "during_check" {
						cancel()
						return CheckResult{Command: spec.Command, ExitCode: -1, Canceled: true, Executed: false, Status: CheckCanceled}
					}
					if pt == "after_check" {
						cancel()
					}
					return passCheck(cctx, spec)
				},
				OnStagePersist: func(stage TaskStage, _ DurableCheckpoint) {
					if pt == "writing_files" && stage == StageWritingFiles {
						cancel()
					}
					if pt == "before_check" && stage == StageRunningCheck {
						cancel()
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if pt == "after_check" {
				// after_check 已在完成 check 后识别 not_met 并落盘 FAIL
				if cp.VerifyStatus != VerifyFail {
					t.Fatalf("after_check expected VerifyFail, got %+v", cp)
				}
				return
			}
			s2 := NewSession(LoopConfig{Model: &scriptedModel{}, Tools: writeTools, WorkspaceRoot: root})
			r2, _, err := s2.RunResumableTask(context.Background(), ResumableTaskConfig{
				WorkspaceRoot: root, ResumeFrom: &cp, CheckRunner: passCheck,
			})
			if err != nil || r2.VerifyStatus != VerifyFail {
				t.Fatalf("cancel point %s resume expected VerifyFail (matching control), got r=%+v cp=%+v err=%v", pt, r2, cp, err)
			}
		})
	}
}
