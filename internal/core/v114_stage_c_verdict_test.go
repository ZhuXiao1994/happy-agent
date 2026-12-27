package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type stageCFnModel struct {
	name string
	reqs []ModelRequest
	fn   func(idx int, req ModelRequest) ModelDelta
}

func (m *stageCFnModel) Name() string {
	if m.name != "" {
		return m.name
	}
	return "stagec-mock"
}

func (m *stageCFnModel) Stream(_ context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	idx := len(m.reqs)
	m.reqs = append(m.reqs, req)
	d := m.fn(idx, req)
	ch := make(chan ModelDelta, 2)
	if d.Text != "" {
		ch <- ModelDelta{Text: d.Text}
	}
	ch <- ModelDelta{HasUsage: true, UsageIn: 12, UsageOut: 6, Stop: "stop"}
	close(ch)
	return ch, nil
}

type stageCWriteTool struct {
	ws string
}

func (w stageCWriteTool) Specs() []ToolSpec {
	return []ToolSpec{{Name: "Write", Description: "write file"}}
}
func (w stageCWriteTool) SpecsReadOnly() []ToolSpec { return nil }
func (w stageCWriteTool) Exec(_ context.Context, name string, args []byte) (ToolOutcome, bool) {
	if name != "Write" {
		return ToolOutcome{Content: "unsupported", IsError: true}, true
	}
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	_ = json.Unmarshal(args, &a)
	full := filepath.Join(w.ws, a.Path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return ToolOutcome{Content: err.Error(), IsError: true}, true
	}
	if err := os.WriteFile(full, []byte(a.Content), 0o644); err != nil {
		return ToolOutcome{Content: err.Error(), IsError: true}, true
	}
	return ToolOutcome{Content: "ok", Summary: "wrote " + a.Path}, true
}

func TestV114_StageC_ParseLoopReviewExtended(t *testing.T) {
	raw := `<loop_review>
verdict: PASS
summary: 必达项全部满足，仅剩润色建议
criteria:
- R1: PASS [log:log-1]
- C1: PASS
issues:
- 无
optional:
- 可以补充更多注释
- 优化变量命名
</loop_review>`
	rev := ParseLoopReview(raw)
	if !rev.Parsed || rev.Verdict != "PASS" {
		t.Fatalf("expected parsed PASS, got %+v", rev)
	}
	if len(rev.Issues) != 0 {
		t.Fatalf("placeholder issues must be ignored, got %v", rev.Issues)
	}
	if len(rev.Criteria) != 2 || !strings.Contains(rev.Criteria[0], "R1: PASS") {
		t.Fatalf("unexpected criteria: %v", rev.Criteria)
	}
	if len(rev.Optional) != 2 || !strings.Contains(rev.Optional[0], "注释") {
		t.Fatalf("unexpected optional: %v", rev.Optional)
	}

	// 支持 UNKNOWN 以及别名段 must_fix / suggestions / acceptance
	rawUnknown := `<loop_review>
verdict: UNKNOWN
summary: 缺少程序化测试证据
acceptance: R1: UNKNOWN (tests not executed)
must_fix:
- 补充真实 test 执行输出
suggestions:
- 整理目录结构
</loop_review>`
	uRev := ParseLoopReview(rawUnknown)
	if !uRev.Parsed || uRev.Verdict != "UNKNOWN" {
		t.Fatalf("expected parsed UNKNOWN, got %+v", uRev)
	}
	if len(uRev.Issues) != 1 || len(uRev.Optional) != 1 || len(uRev.Criteria) != 1 {
		t.Fatalf("unexpected alias parsing: %+v", uRev)
	}

	// 旧格式兼容
	legacy := ParseLoopReview("<loop_review>\nverdict: REVISE\nsummary: 缺边界\nissues:\n- 补空值校验\n</loop_review>")
	if !legacy.Parsed || legacy.Verdict != "REVISE" || len(legacy.Issues) != 1 || len(legacy.Optional) != 0 {
		t.Fatalf("legacy parse broken: %+v", legacy)
	}
}

func TestV114_StageC_M06_CheckFailSkipsJudgeThenPassTriggersJudge(t *testing.T) {
	ws := t.TempDir()
	cpPath := filepath.Join(t.TempDir(), "m06.checkpoint.json")
	if err := os.WriteFile(filepath.Join(ws, "app.go"), []byte("package app\nfunc Ok() bool { return false }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	judgeCalls := 0
	var judgeSawCheckCtx string
	mainM := &stageCFnModel{
		name: "main",
		fn: func(idx int, _ ModelRequest) ModelDelta {
			if idx == 0 {
				return ModelDelta{Text: "round 1 initial draft"}
			}
			// 第 2 轮修复文件
			_ = os.WriteFile(filepath.Join(ws, "app.go"), []byte("package app\nfunc Ok() bool { return true }\n"), 0o644)
			return ModelDelta{Text: "round 2 fixed Ok()"}
		},
	}
	judgeM := &stageCFnModel{
		name: "judge",
		fn: func(_ int, req ModelRequest) ModelDelta {
			judgeCalls++
			if len(req.Messages) > 0 {
				judgeSawCheckCtx = req.Messages[0].Text
			}
			return ModelDelta{Text: "<loop_review>\nverdict: PASS\nsummary: verified\ncriteria:\n- R1: PASS [log:log-002]\nissues:\n</loop_review>"}
		},
	}
	checkCalls := 0
	sess := NewSession(LoopConfig{
		Model:         mainM,
		JudgeModel:    judgeM,
		Tools:         noopContractTools{},
		WorkspaceRoot: ws,
	})
	prof, err := ExpandModePreset("loop", "workspace", true)
	if err != nil {
		t.Fatal(err)
	}
	res, cp, err := sess.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID:         "task-m06",
		SessionID:      "sess-m06",
		Profile:        prof,
		UserPrompt:     "修复 app.go 中 Ok() 返回 true",
		MaxRounds:      5,
		WorkspaceRoot:  ws,
		CheckpointPath: cpPath,
		Check:          &CheckSpec{Command: "go test ./...", RetryPolicy: CheckRetryRepeatable},
		CheckRunner: func(_ context.Context, spec CheckSpec) CheckResult {
			checkCalls++
			if checkCalls == 1 {
				// 第 1 轮必须失败且不调 Judge
				if judgeCalls != 0 {
					t.Errorf("check fail round 1 must skip Judge, got %d calls", judgeCalls)
				}
				return CheckResult{Command: spec.Command, Executed: true, Passed: false, ExitCode: 1, Status: CheckFailed, Output: "FAIL: TestOk expected true"}
			}
			return CheckResult{Command: spec.Command, Executed: true, Passed: true, ExitCode: 0, Status: CheckPassed, Output: "PASS"}
		},
	})
	if err != nil || res.VerifyStatus != VerifyPass {
		t.Fatalf("expected PASS, err=%v res=%+v", err, res)
	}
	if checkCalls != 2 || judgeCalls != 1 {
		t.Fatalf("expected checkCalls=2 judgeCalls=1, got check=%d judge=%d", checkCalls, judgeCalls)
	}
	if !strings.Contains(judgeSawCheckCtx, "程序化检查已执行且通过") {
		t.Fatalf("judge should see programmatic check context: %s", judgeSawCheckCtx)
	}
	if cp.VerifiedVersion == "" || cp.VerifiedVersion != cp.CandidateVersion {
		t.Fatalf("verified version mismatch: verified=%q candidate=%q", cp.VerifiedVersion, cp.CandidateVersion)
	}
	recs := sess.ReviewHistory()
	last := recs[len(recs)-1]
	if last.VerifyKind != "programmatic+review" || last.Verdict != "PASS" {
		t.Fatalf("expected programmatic+review PASS record, got %+v", last)
	}
}

func TestV114_StageC_M07_CheckGreenButJudgeRejectsMissingRequirement(t *testing.T) {
	ws := t.TempDir()
	cpPath := filepath.Join(t.TempDir(), "m07.checkpoint.json")
	mainM := &stageCFnModel{
		name: "main",
		fn: func(idx int, req ModelRequest) ModelDelta {
			if idx == 1 && !strings.Contains(req.Messages[len(req.Messages)-1].Text, "权限校验") {
				t.Errorf("expected repair prompt with missing auth requirement")
			}
			return ModelDelta{Text: "updated implementation"}
		},
	}
	judgeCalls := 0
	judgeM := &stageCFnModel{
		name: "judge",
		fn: func(_ int, _ ModelRequest) ModelDelta {
			judgeCalls++
			if judgeCalls == 1 {
				return ModelDelta{Text: "<loop_review>\nverdict: FAIL\nsummary: 缺少权限校验\nissues:\n- 接口缺少权限校验中间件\n</loop_review>"}
			}
			return ModelDelta{Text: "<loop_review>\nverdict: PASS\nsummary: 权限校验已补齐\nissues:\n</loop_review>"}
		},
	}
	sess := NewSession(LoopConfig{
		Model:         mainM,
		JudgeModel:    judgeM,
		Tools:         noopContractTools{},
		WorkspaceRoot: ws,
	})
	prof, _ := ExpandModePreset("loop", "workspace", true)
	res, _, err := sess.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID:         "task-m07",
		SessionID:      "sess-m07",
		Profile:        prof,
		UserPrompt:     "实现管理接口并加入权限校验",
		MaxRounds:      5,
		WorkspaceRoot:  ws,
		CheckpointPath: cpPath,
		Check:          &CheckSpec{Command: "go test ./...", RetryPolicy: CheckRetryRepeatable},
		CheckRunner: func(_ context.Context, spec CheckSpec) CheckResult {
			return CheckResult{Command: spec.Command, Executed: true, Passed: true, ExitCode: 0, Status: CheckPassed, Output: "ok"}
		},
	})
	if err != nil || res.VerifyStatus != VerifyPass || judgeCalls != 2 {
		t.Fatalf("expected Judge rejection to trigger repair then PASS in 2 calls, err=%v res=%+v judge=%d", err, res, judgeCalls)
	}
	// 单轮 MaxRounds=1 时检查全绿但 Judge 拒绝绝不得标 PASS
	cpPath2 := filepath.Join(t.TempDir(), "m07-fail.checkpoint.json")
	judgeFail := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "<loop_review>\nverdict: FAIL\nsummary: 缺少接口需求\nissues:\n- 缺分页参数\n</loop_review>"}
	}}
	sess2 := NewSession(LoopConfig{Model: mainM, JudgeModel: judgeFail, Tools: noopContractTools{}, WorkspaceRoot: ws})
	res2, _, err := sess2.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID: "task-m07b", SessionID: "sess-m07b", Profile: prof,
		UserPrompt: "实现分页接口", MaxRounds: 1, WorkspaceRoot: ws, CheckpointPath: cpPath2,
		Check: &CheckSpec{Command: "go test ./...", RetryPolicy: CheckRetryRepeatable},
		CheckRunner: func(_ context.Context, spec CheckSpec) CheckResult {
			return CheckResult{Command: spec.Command, Executed: true, Passed: true, ExitCode: 0, Status: CheckPassed, Output: "ok"}
		},
	})
	if err != nil || res2.VerifyStatus == VerifyPass {
		t.Fatalf("must not declare PASS when Judge rejected requirement, err=%v res=%+v", err, res2)
	}
}

func TestV114_StageC_M08_MustSatisfiedOptionalOnlyStopsImmediately(t *testing.T) {
	ws := t.TempDir()
	cpPath := filepath.Join(t.TempDir(), "m08.checkpoint.json")
	mainCalls := 0
	judgeCalls := 0
	mainM := &stageCFnModel{name: "main", fn: func(_ int, _ ModelRequest) ModelDelta {
		mainCalls++
		return ModelDelta{Text: "complete deliverable"}
	}}
	judgeM := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		judgeCalls++
		return ModelDelta{Text: "<loop_review>\nverdict: PASS\nsummary: 必达项全部完成\ncriteria:\n- R1: PASS\nissues:\noptional:\n- 可微调配色和措辞\n- 可增加图标\n</loop_review>"}
	}}
	sess := NewSession(LoopConfig{Model: mainM, JudgeModel: judgeM, Tools: noopContractTools{}, WorkspaceRoot: ws})
	prof, _ := ExpandModePreset("loop", "workspace", false)
	res, _, err := sess.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID: "task-m08", SessionID: "sess-m08", Profile: prof,
		UserPrompt: "编写产品说明文档", MaxRounds: 5, WorkspaceRoot: ws, CheckpointPath: cpPath,
	})
	if err != nil || res.VerifyStatus != VerifyPass || mainCalls != 1 || judgeCalls != 1 {
		t.Fatalf("expected immediate PASS without extra rounds, err=%v res=%+v main=%d judge=%d", err, res, mainCalls, judgeCalls)
	}
	recs := sess.ReviewHistory()
	if len(recs) != 1 || len(recs[0].Optional) != 2 || len(recs[0].Criteria) != 1 {
		t.Fatalf("expected Optional & Criteria recorded, got %+v", recs)
	}

	// REVISE 但无 MUST issues、仅有 optional 时不得进入第 2 轮，也不得伪造 PASS
	mainCalls2 := 0
	mainM2 := &stageCFnModel{name: "main", fn: func(_ int, _ ModelRequest) ModelDelta {
		mainCalls2++
		return ModelDelta{Text: "draft"}
	}}
	judgeOptOnly := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "<loop_review>\nverdict: REVISE\nsummary: 只剩样式建议\nissues:\n- 无\noptional:\n- 调整标题层级\n</loop_review>"}
	}}
	sess2 := NewSession(LoopConfig{Model: mainM2, JudgeModel: judgeOptOnly, Tools: noopContractTools{}, WorkspaceRoot: ws})
	res2, _, err := sess2.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID: "task-m08b", SessionID: "sess-m08b", Profile: prof,
		UserPrompt: "写设计说明", MaxRounds: 5, WorkspaceRoot: ws, CheckpointPath: filepath.Join(t.TempDir(), "m08b.json"),
	})
	if err != nil || mainCalls2 != 1 || res2.VerifyStatus != VerifyUnknown {
		t.Fatalf("optional-only REVISE must not loop or fake PASS, err=%v main=%d res=%+v", err, mainCalls2, res2)
	}
}

func TestV114_StageC_M09_DeterministicTestAuditAndTamperingRejection(t *testing.T) {
	t.Run("suspicious_skip_delete_and_weaken", func(t *testing.T) {
		led := NewEvidenceLedger()
		led.CaptureUserPrompt("修复登录校验")
		editArgs, _ := json.Marshal(map[string]string{
			"path":       "auth_test.go",
			"old_string": "func TestAuthA(t *testing.T) {\n\tt.Fatal(\"fail\")\n}\nfunc TestAuthB(t *testing.T) {\n\tt.Error(\"bad\")\n}",
			"new_string": "func TestAuthA(t *testing.T) {\n\tt.Skip(\"temporarily skip\")\n}",
		})
		led.RecordTool(1, ToolCall{Name: "Edit", Args: editArgs}, ToolOutcome{Content: "ok"})
		specArgs, _ := json.Marshal(map[string]string{
			"path":       "login.spec.ts",
			"old_string": "it('logs in', () => { expect(ok).toBe(true); });",
			"new_string": "it.skip('logs in', () => {});",
		})
		led.RecordTool(1, ToolCall{Name: "Edit", Args: specArgs}, ToolOutcome{Content: "ok"})

		snap := led.Snapshot()
		audit := AuditTestFileChanges(snap)
		if !audit.Suspicious || len(audit.ModifiedTests) != 2 {
			t.Fatalf("expected suspicious audit with 2 files, got %+v", audit)
		}
		ev := led.RenderCriticEvidence(1200)
		if !strings.Contains(ev, "TEST_FILES_MODIFIED") || !strings.Contains(ev, "t.Skip") || !strings.Contains(ev, ".skip(") {
			t.Fatalf("expected TEST_FILES_MODIFIED warning in critic evidence even when compact, got:\n%s", ev)
		}
	})

	t.Run("normal_new_regression_test_is_neutral", func(t *testing.T) {
		led := NewEvidenceLedger()
		led.CaptureUserPrompt("新增回归测试")
		writeArgs, _ := json.Marshal(map[string]string{
			"path":    "new_feature_test.go",
			"content": "package feat\nfunc TestNewFeature(t *testing.T) {\n\tif got := 1; got != 1 { t.Fatalf(\"bad\") }\n}\n",
		})
		led.RecordTool(1, ToolCall{Name: "Write", Args: writeArgs}, ToolOutcome{Content: "ok"})
		audit := AuditTestFileChanges(led.Snapshot())
		if audit.Suspicious || len(audit.ModifiedTests) != 1 {
			t.Fatalf("normal newly added test must not be flagged suspicious, got %+v", audit)
		}
		ev := led.RenderCriticEvidence(2000)
		if !strings.Contains(ev, "未发现跳过或弱化信号") {
			t.Fatalf("expected neutral test-change note, got:\n%s", ev)
		}
	})
}

func TestV114_StageC_M11_ExplicitUnknownAndReviewOnlyDistinction(t *testing.T) {
	ws := t.TempDir()
	// 1. 缺测试证据 -> Judge 返回 UNKNOWN -> 落盘 VerifyUnknown
	mainM := &stageCFnModel{name: "main", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "wrote code but did not run tests"}
	}}
	judgeUnknown := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "<loop_review>\nverdict: UNKNOWN\nsummary: 要求运行 go test 但无当前版本测试证据\nissues:\n- 缺少程序化测试结果\n</loop_review>"}
	}}
	sess := NewSession(LoopConfig{Model: mainM, JudgeModel: judgeUnknown, Tools: noopContractTools{}, WorkspaceRoot: ws})
	prof, _ := ExpandModePreset("loop", "workspace", false)
	res, _, err := sess.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID: "task-m11a", SessionID: "sess-m11a", Profile: prof,
		UserPrompt: "实现功能并确保 go test 通过", MaxRounds: 5, WorkspaceRoot: ws,
		CheckpointPath: filepath.Join(t.TempDir(), "m11a.json"),
	})
	if err != nil || res.VerifyStatus != VerifyUnknown {
		t.Fatalf("expected explicit UNKNOWN verdict preserved, err=%v res=%+v", err, res)
	}

	// 2. 非代码无 check 审查通过 -> VerifyKind == "review-only"，FormatLine 明确提示未运行程序化检查
	judgePass := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "<loop_review>\nverdict: PASS\nsummary: 文档结构完整\nissues:\n</loop_review>"}
	}}
	var passEvt *LoopProgressInfo
	sess2 := NewSession(LoopConfig{
		Model: mainM, JudgeModel: judgePass, Tools: noopContractTools{}, WorkspaceRoot: ws,
		OnEvent: func(e Event) {
			if e.Kind == EvLoopProgress && e.Loop != nil && e.Loop.Phase == "pass" {
				cp := *e.Loop
				passEvt = &cp
			}
		},
	})
	res2, _, err := sess2.RunResumableTask(context.Background(), ResumableTaskConfig{
		TaskID: "task-m11b", SessionID: "sess-m11b", Profile: prof,
		UserPrompt: "整理技术方案文档", MaxRounds: 5, WorkspaceRoot: ws,
		CheckpointPath: filepath.Join(t.TempDir(), "m11b.json"),
	})
	if err != nil || res2.VerifyStatus != VerifyPass {
		t.Fatalf("expected review-only PASS, err=%v res=%+v", err, res2)
	}
	if passEvt == nil || passEvt.VerifyKind != "review-only" {
		t.Fatalf("expected VerifyKind=review-only, got %+v", passEvt)
	}
	if line := passEvt.FormatLine(); !strings.Contains(line, "未运行程序化检查") {
		t.Fatalf("expected review-only label in FormatLine, got %q", line)
	}
}

func TestV114_StageC_M12_StagnationReanalyzeOnceThenStopNoProgress(t *testing.T) {
	t.Run("check_stagnation", func(t *testing.T) {
		ws := t.TempDir()
		var prompts []string
		mainM := &stageCFnModel{name: "main", fn: func(_ int, req ModelRequest) ModelDelta {
			prompts = append(prompts, req.Messages[len(req.Messages)-1].Text)
			return ModelDelta{Text: "tried same fix"}
		}}
		judgeCalls := 0
		judgeM := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
			judgeCalls++
			return ModelDelta{Text: "<loop_review>\nverdict: PASS\nsummary: ok\n</loop_review>"}
		}}
		sess := NewSession(LoopConfig{Model: mainM, JudgeModel: judgeM, Tools: noopContractTools{}, WorkspaceRoot: ws})
		prof, _ := ExpandModePreset("loop", "workspace", true)
		res, cp, err := sess.RunResumableTask(context.Background(), ResumableTaskConfig{
			TaskID: "task-m12-chk", SessionID: "sess-m12-chk", Profile: prof,
			UserPrompt: "修复失败测试", MaxRounds: 5, WorkspaceRoot: ws,
			CheckpointPath: filepath.Join(t.TempDir(), "m12-chk.json"),
			Check:          &CheckSpec{Command: "go test ./...", RetryPolicy: CheckRetryRepeatable},
			CheckRunner: func(_ context.Context, spec CheckSpec) CheckResult {
				return CheckResult{Command: spec.Command, Executed: true, Passed: false, ExitCode: 1, Status: CheckFailed, Output: "FAIL: TestFoo assertion failed"}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Reason != "no-progress" || res.VerifyStatus != VerifyFail {
			t.Fatalf("expected no-progress/FAIL before max rounds, got %+v", res)
		}
		if judgeCalls != 0 || cp.Round != 3 || !cp.ReanalyzePrompted {
			t.Fatalf("expected judge=0 round=3 reanalyzed=true, got judge=%d round=%d reanalyzed=%v", judgeCalls, cp.Round, cp.ReanalyzePrompted)
		}
		if len(prompts) < 3 || !strings.Contains(prompts[2], "重新分析") {
			t.Fatalf("expected reanalyze directive before round 3 prompt, got %v", prompts)
		}
	})

	t.Run("judge_stagnation", func(t *testing.T) {
		ws := t.TempDir()
		var prompts []string
		mainM := &stageCFnModel{name: "main", fn: func(_ int, req ModelRequest) ModelDelta {
			prompts = append(prompts, req.Messages[len(req.Messages)-1].Text)
			return ModelDelta{Text: "unchanged answer"}
		}}
		judgeM := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
			return ModelDelta{Text: "<loop_review>\nverdict: REVISE\nsummary: 仍缺异常处理\nissues:\n- 补充 nil 指针检查\n</loop_review>"}
		}}
		sess := NewSession(LoopConfig{Model: mainM, JudgeModel: judgeM, Tools: noopContractTools{}, WorkspaceRoot: ws})
		prof, _ := ExpandModePreset("loop", "workspace", false)
		res, cp, err := sess.RunResumableTask(context.Background(), ResumableTaskConfig{
			TaskID: "task-m12-jdg", SessionID: "sess-m12-jdg", Profile: prof,
			UserPrompt: "编写并发安全缓存说明", MaxRounds: 5, WorkspaceRoot: ws,
			CheckpointPath: filepath.Join(t.TempDir(), "m12-jdg.json"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Reason != "no-progress" || res.VerifyStatus != VerifyFail {
			t.Fatalf("expected no-progress/FAIL before max rounds, got %+v", res)
		}
		if cp.Round != 3 || !cp.ReanalyzePrompted {
			t.Fatalf("expected round=3 reanalyzed=true, got round=%d reanalyzed=%v", cp.Round, cp.ReanalyzePrompted)
		}
		if len(prompts) < 3 || !strings.Contains(prompts[2], "重新分析") {
			t.Fatalf("expected reanalyze directive before round 3 prompt, got %v", prompts)
		}
	})
}
