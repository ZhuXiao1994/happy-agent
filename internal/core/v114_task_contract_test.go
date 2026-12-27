package core

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

type recordingContractModel struct {
	name    string
	reqs    []ModelRequest
	replies []string
	idx     int
}

func (m *recordingContractModel) Name() string {
	if m.name != "" {
		return m.name
	}
	return "contract-mock"
}

func (m *recordingContractModel) Stream(_ context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	m.reqs = append(m.reqs, req)
	text := "<loop_review>\nverdict: PASS\nsummary: all criteria verified\nissues:\n</loop_review>"
	if m.idx < len(m.replies) {
		text = m.replies[m.idx]
	}
	m.idx++
	ch := make(chan ModelDelta, 2)
	ch <- ModelDelta{Text: text}
	ch <- ModelDelta{HasUsage: true, UsageIn: 10, UsageOut: 5, Stop: "stop"}
	close(ch)
	return ch, nil
}

type noopContractTools struct{}

func (noopContractTools) Specs() []ToolSpec         { return nil }
func (noopContractTools) SpecsReadOnly() []ToolSpec { return nil }
func (noopContractTools) Exec(_ context.Context, _ string, _ []byte) (ToolOutcome, bool) {
	return ToolOutcome{Content: "unused", IsError: true}, true
}

func TestV114_TaskContractDefaultR1AndEarlyPersistence(t *testing.T) {
	ws := t.TempDir()
	cpPath := filepath.Join(t.TempDir(), "task.checkpoint.json")

	mainM := &recordingContractModel{name: "main", replies: []string{"implemented crud"}}
	judgeM := &recordingContractModel{name: "judge", replies: []string{
		"<loop_review>\nverdict: PASS\nsummary: ok\ncriteria:\n- R1: PASS\n- C1: PASS\n- C2: PASS\nissues:\n</loop_review>",
	}}
	sess := NewSession(LoopConfig{
		Model:         mainM,
		JudgeModel:    judgeM,
		Tools:         noopContractTools{},
		WorkspaceRoot: ws,
	})
	prof, err := ExpandModePreset("loop", "workspace", false)
	if err != nil {
		t.Fatal(err)
	}

	var firstCP *DurableCheckpoint
	prompt := "实现用户管理模块，支持分页与角色权限"
	res, cp, err := sess.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID:         "task-m05",
		SessionID:      "sess-m05",
		Profile:        prof,
		UserPrompt:     prompt,
		Constraints:    []string{"兼容现有 URL", "不得修改数据库现有字段"},
		MaxRounds:      5,
		WorkspaceRoot:  ws,
		CheckpointPath: cpPath,
		OnStagePersist: func(stage TaskStage, snap DurableCheckpoint) {
			if stage == StageAwaitingModel && firstCP == nil {
				copied := snap
				firstCP = &copied
			}
		},
	})
	if err != nil || res.VerifyStatus != VerifyPass {
		t.Fatalf("expected completed/PASS, err=%v res=%+v", err, res)
	}
	if firstCP == nil {
		t.Fatal("expected StageAwaitingModel checkpoint before first model call")
	}
	// M05：首次模型调用前已持久化默认 R1、OriginalPrompt、Objective 与不可变约束
	if firstCP.ContractVersion != 1 || firstCP.Objective != prompt || firstCP.UserPrompt != prompt {
		t.Fatalf("first checkpoint missing contract fields: ver=%d obj=%q prompt=%q",
			firstCP.ContractVersion, firstCP.Objective, firstCP.UserPrompt)
	}
	if len(firstCP.Evidence.Spec.AcceptanceItems) == 0 || firstCP.Evidence.Spec.AcceptanceItems[0].ID != "R1" || !firstCP.Evidence.Spec.AcceptanceItems[0].Required {
		t.Fatalf("expected default R1 required item, got %+v", firstCP.Evidence.Spec.AcceptanceItems)
	}
	if len(firstCP.Constraints) != 2 || len(firstCP.Evidence.Spec.Constraints) != 2 {
		t.Fatalf("expected 2 constraints persisted, got cp=%v spec=%v", firstCP.Constraints, firstCP.Evidence.Spec.Constraints)
	}
	if cp.VerifiedContractVersion != 1 {
		t.Fatalf("expected VerifiedContractVersion=1, got %d", cp.VerifiedContractVersion)
	}
	// Judge prompt 收到完整的 TaskSpec (R1 + C1 + C2)
	if len(judgeM.reqs) != 1 {
		t.Fatalf("expected 1 judge call, got %d", len(judgeM.reqs))
	}
	judgePrompt := ""
	for _, m := range judgeM.reqs[0].Messages {
		judgePrompt += m.Text + "\n"
	}
	if !strings.Contains(judgePrompt, "R1") || !strings.Contains(judgePrompt, "兼容现有 URL") || !strings.Contains(judgePrompt, "不得修改数据库现有字段") {
		t.Fatalf("judge prompt missing contract R1/constraints:\n%s", judgePrompt)
	}
}

func TestV114_GoalRevisionInvalidatesOldPASSAndSurvivesCompaction(t *testing.T) {
	ws := t.TempDir()
	cpPath := filepath.Join(t.TempDir(), "rev.checkpoint.json")

	// 第一轮：v1 契约通过 check+judge -> PASS (VerifiedContractVersion=1)
	main1 := &recordingContractModel{name: "main", replies: []string{"v1 done"}}
	judge1 := &recordingContractModel{name: "judge", replies: []string{
		"<loop_review>\nverdict: PASS\nsummary: v1 verified\ncriteria:\n- R1: PASS\n- C1: PASS\nissues:\n</loop_review>",
	}}
	checkCalls := 0
	runner := func(_ context.Context, spec CheckSpec) CheckResult {
		checkCalls++
		return CheckResult{Command: spec.Command, Passed: true, Executed: true, Status: CheckPassed, ExitCode: 0}
	}
	prof, _ := ExpandModePreset("loop", "workspace", true)
	sess1 := NewSession(LoopConfig{Model: main1, JudgeModel: judge1, Tools: noopContractTools{}, WorkspaceRoot: ws})
	_, cp1, err := sess1.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID:         "task-m10",
		SessionID:      "sess-m10",
		Profile:        prof,
		UserPrompt:     "实现用户查询接口",
		Constraints:    []string{"不改现有字段"},
		Check:          &CheckSpec{Command: "go test ./...", CWD: ws, RetryPolicy: CheckRetryRepeatable},
		CheckRunner:    runner,
		MaxRounds:      5,
		WorkspaceRoot:  ws,
		CheckpointPath: cpPath,
	})
	if err != nil || cp1.VerifyStatus != VerifyPass || cp1.ContractVersion != 1 || cp1.VerifiedContractVersion != 1 || checkCalls != 1 {
		t.Fatalf("v1 run failed: err=%v status=%s ver=%d verifiedVer=%d checks=%d",
			err, cp1.VerifyStatus, cp1.ContractVersion, cp1.VerifiedContractVersion, checkCalls)
	}

	// M10：恢复已完成检查点并追加新必达项与约束 -> 旧 PASS 与旧 check 缓存立即失效，重跑 v2
	main2 := &recordingContractModel{name: "main", replies: []string{"v2 done with role filter"}}
	judge2 := &recordingContractModel{name: "judge", replies: []string{
		"<loop_review>\nverdict: PASS\nsummary: v2 verified\ncriteria:\n- R1: PASS\n- R2: PASS\n- C1: PASS\n- C2: PASS\nissues:\n</loop_review>",
	}}
	sess2 := NewSession(LoopConfig{Model: main2, JudgeModel: judge2, Tools: noopContractTools{}, WorkspaceRoot: ws})
	res2, cp2, err := sess2.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID:              cp1.TaskID,
		SessionID:           cp1.SessionID,
		Profile:             cp1.Profile,
		Check:               cp1.Check,
		CheckRunner:         runner,
		WorkspaceRoot:       ws,
		CheckpointPath:      cpPath,
		ResumeFrom:          &cp1,
		AddAcceptance:       []string{"支持按角色过滤查询"},
		AddConstraints:      []string{"仅管理员可导出"},
		RevisionReason:      "用户中途追加需求",
		MaxRounds:           5,
		AllowWorkspaceDrift: false,
	})
	if err != nil || res2.VerifyStatus != VerifyPass {
		t.Fatalf("v2 run failed: err=%v res=%+v", err, res2)
	}
	if len(main2.reqs) != 1 || len(judge2.reqs) != 1 || checkCalls != 2 {
		t.Fatalf("revision must invalidate old PASS and re-run main/check/judge: main=%d judge=%d checks=%d",
			len(main2.reqs), len(judge2.reqs), checkCalls)
	}
	if cp2.ContractVersion != 2 || cp2.VerifiedContractVersion != 2 || len(cp2.GoalRevisions) != 1 {
		t.Fatalf("expected ContractVersion=2, VerifiedContractVersion=2, 1 revision: %+v", cp2)
	}
	// 原有 R1 与约束绝不丢失
	if len(cp2.Acceptance) < 2 || len(cp2.Constraints) != 2 {
		t.Fatalf("original R1/constraints must be retained: acc=%v cons=%v", cp2.Acceptance, cp2.Constraints)
	}
	// 旧 v1 验证记录在证据摘要中必须标为 STALE
	brief := sess2.Ledger().RenderBrief(400)
	if !strings.Contains(brief, "原始目标: 实现用户查询接口") ||
		!strings.Contains(brief, "R1: 实现用户查询接口") ||
		!strings.Contains(brief, "R2: 支持按角色过滤查询") ||
		!strings.Contains(brief, "不改现有字段") ||
		!strings.Contains(brief, "仅管理员可导出") ||
		!strings.Contains(brief, "变更 v2:") {
		t.Fatalf("RenderBrief under tight compaction budget dropped contract fields:\n%s", brief)
	}
	// 验证旧 v1 ValidationEvidence freshness 判定为 STALE
	vals := sess2.Ledger().Snapshot().Validations
	if len(vals) < 2 {
		t.Fatalf("expected >=2 validations (v1 + v2), got %d", len(vals))
	}
	if got := sess2.Ledger().ValidationFreshness(vals[0]); got != "STALE" {
		t.Fatalf("v1 validation must be STALE after v2 revision, got %s", got)
	}
	if got := sess2.Ledger().ValidationFreshness(vals[len(vals)-1]); got != "CURRENT" {
		t.Fatalf("v2 validation must be CURRENT, got %s", got)
	}
}

func TestV114_ExtractSpecHintsSingleLineClauseSplitting(t *testing.T) {
	t.Run("single_line_long_prompt_trailing_constraints", func(t *testing.T) {
		prompt := `完善 service.go 中 DeleteOrder(role, id string) error：1) 不存在的订单返回 ErrNotFound；2) 非 admin 角色调用 auth.go 的 CanDelete(role) 返回 ErrForbidden 且不删除订单；3) 删除成功时若 s.Audit != nil 调用 s.Audit.Record("delete", role, id)，失败或拒绝时绝不记录审计；4) 为 DeleteOrder 补充简洁 GoDoc 注释说明权限与审计规则。约束：不得修改导出函数签名，不得修改或跳过 service_test.go。`
		acc, cons := extractSpecHints(prompt)
		if len(acc) != 0 {
			t.Fatalf("expected no acceptance hints, got %v", acc)
		}
		if len(cons) != 2 {
			t.Fatalf("expected 2 clean constraints, got %d: %v", len(cons), cons)
		}
		if cons[0] != "不得修改导出函数签名" || cons[1] != "不得修改或跳过 service_test.go" {
			t.Fatalf("unexpected split constraints: %v", cons)
		}
	})

	t.Run("single_line_both_acceptance_and_constraints", func(t *testing.T) {
		prompt := "重构认证模块。验收：go test ./... 全绿；约束：保持 token 格式兼容，不要修改导出签名，仅限工作区内改动。"
		acc, cons := extractSpecHints(prompt)
		if len(acc) != 1 || acc[0] != "go test ./... 全绿" {
			t.Fatalf("unexpected acceptance: %v", acc)
		}
		if len(cons) != 3 || cons[0] != "保持 token 格式兼容" || cons[1] != "不要修改导出签名" || cons[2] != "仅限工作区内改动" {
			t.Fatalf("unexpected constraints: %v", cons)
		}
	})

	t.Run("comma_inside_non_constraint_phrase_not_split", func(t *testing.T) {
		prompt := "改造接口\n约束：保持响应字段 id, name, status 兼容；不得删除旧路由。"
		_, cons := extractSpecHints(prompt)
		if len(cons) != 2 || !strings.Contains(cons[0], "id") || !strings.Contains(cons[0], "status") || cons[1] != "不得删除旧路由" {
			t.Fatalf("unexpected constraints preserving internal commas: %v", cons)
		}
	})

	t.Run("unlabeled_fallback_kept", func(t *testing.T) {
		prompt := "不得破坏旧版 API\n所有新增单测 must pass"
		acc, cons := extractSpecHints(prompt)
		if len(cons) != 1 || cons[0] != "不得破坏旧版 API" {
			t.Fatalf("unexpected unlabeled constraints: %v", cons)
		}
		if len(acc) != 1 || acc[0] != "所有新增单测 must pass" {
			t.Fatalf("unexpected unlabeled acceptance: %v", acc)
		}
	})
}
