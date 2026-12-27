package core

import (
	"path/filepath"
	"strings"
	"testing"
)

func testGateSpec(objective string, acceptance, constraints []string, protocol int) TaskSpec {
	return NormalizeTaskSpec(TaskSpec{
		OriginalPrompt:   objective,
		Objective:        objective,
		Acceptance:       acceptance,
		Constraints:      constraints,
		EvidenceProtocol: protocol,
	})
}

func testGateEvidence() EvidenceSnapshot {
	return EvidenceSnapshot{
		Checkpoint: TaskCheckpoint{
			Phase:                "running",
			CandidateVersion:     "v1",
			ContractVersion:      1,
			WorkspaceFingerprint: "fp-1",
		},
	}
}

func TestPassGateRejectsSelfContradictoryPASS(t *testing.T) {
	spec := testGateSpec("Implement module", []string{"must enforce permission checks"}, nil, currentEvidenceProtocol)
	ev := testGateEvidence()

	// 非空 MUST 与 PASS 不能同时成立。
	rev := LoopReview{Verdict: "PASS", Issues: []string{"required permission check missing"}, Parsed: true}
	if got := EvaluatePassGate(spec, rev, ev, nil); got.Verdict != "FAIL" || len(got.Issues) == 0 {
		t.Fatalf("PASS with MUST issues must downgrade to FAIL preserving issues: %+v", got)
	}

	// 必达验收项 criteria FAIL 与 PASS 不能同时成立。
	rev = LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: FAIL"}, Parsed: true}
	if got := EvaluatePassGate(spec, rev, ev, nil); got.Verdict != "FAIL" {
		t.Fatalf("PASS with required item FAIL must downgrade to FAIL: %+v", got)
	}

	// 同一验收项冲突状态不能 PASS。
	rev = LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS", "R2: FAIL"}, Parsed: true}
	if got := EvaluatePassGate(spec, rev, ev, nil); got.Verdict != "UNKNOWN" {
		t.Fatalf("conflicting duplicate criteria IDs must downgrade to UNKNOWN: %+v", got)
	}

	// 非法/未解析 criteria 条目不能 PASS。
	rev = LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: 也许吧", "R9: PASS"}, Parsed: true}
	if got := EvaluatePassGate(spec, rev, ev, nil); got.Verdict != "UNKNOWN" {
		t.Fatalf("malformed/unknown criteria must downgrade to UNKNOWN: %+v", got)
	}
}

func TestPassGateRequiresCoverageAndRealProgrammaticEvidence(t *testing.T) {
	spec := testGateSpec("Implement module", []string{"go test ./... must run and pass"}, nil, currentEvidenceProtocol)
	ev := testGateEvidence()

	// 显式验收项缺逐项覆盖 + 缺真实程序证据：不能 PASS，且两者都要保留在理由里。
	rev := LoopReview{Verdict: "PASS", Summary: "looks good", Parsed: true}
	got := EvaluatePassGate(spec, rev, ev, nil)
	if got.Verdict == "PASS" {
		t.Fatalf("PASS without coverage/evidence must be rejected: %+v", got)
	}
	joined := strings.Join(got.Issues, "；")
	if !strings.Contains(joined, "覆盖") || !strings.Contains(joined, "程序化验证") {
		t.Fatalf("downgrade reasons must include coverage and missing programmatic evidence: %v", got.Issues)
	}

	// 有逐项覆盖但无真实执行证据仍不能 PASS，且程序验收项不得记为 met。
	badRefRev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS [log:log-404]"}, Parsed: true}
	got = EvaluatePassGate(spec, badRefRev, ev, nil)
	if got.Verdict != "UNKNOWN" {
		t.Fatalf("criteria-only PASS without programmatic evidence must be UNKNOWN: %+v", got)
	}
	if got.Statuses["R2"] == "met" || got.Evidence["R2"] == "log-404" {
		t.Fatalf("missing programmatic evidence must never persist met or nonexistent ref: %+v", got)
	}

	// 当前版本真实验证证据 + 完整覆盖 + 真实日志引用 log-001 -> PASS，并写回验收项状态/证据引用。
	ev.Validations = []ValidationEvidence{{
		Command: "go test ./...", ExitCode: 0, Passed: true, ExplicitCheck: true,
		CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
		LogRef: "log-001", Summary: "ok",
	}}
	ev.Logs = map[string]string{"log-001": "$ go test ./...\nPASS"}
	goodRev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS [log:log-001]"}, Parsed: true}
	got = EvaluatePassGate(spec, goodRev, ev, nil)
	if got.Verdict != "PASS" {
		t.Fatalf("PASS with current real evidence should stay PASS: %+v", got)
	}
	if got.Statuses["R1"] != "met" || got.Statuses["R2"] != "met" || got.Evidence["R2"] != "log-001" {
		t.Fatalf("unexpected per-item statuses/evidence: statuses=%v evidence=%v", got.Statuses, got.Evidence)
	}

	// P1-04 独立负向：唯一真实日志 log-001 存在，Judge 伪造引用 log-404 -> 降级 UNKNOWN，
	// 真实 Evidence["R2"] 仍为 log-001，ClaimedRefs["R2"] 保留 log-404 供审计。
	got = EvaluatePassGate(spec, badRefRev, ev, nil)
	if got.Verdict != "UNKNOWN" {
		t.Fatalf("nonexistent Judge ref must downgrade to UNKNOWN even with real programmatic evidence: %+v", got)
	}
	if got.Evidence["R2"] != "log-001" {
		t.Fatalf("verified evidence must remain log-001, got %+v", got.Evidence)
	}
	if len(got.ClaimedRefs["R2"]) != 1 || got.ClaimedRefs["R2"][0] != "log-404" {
		t.Fatalf("claimed ref should be preserved separately: %+v", got.ClaimedRefs)
	}
	if got.Statuses["R2"] == "met" {
		t.Fatalf("unverified/downgraded programmatic item must not be persisted as met: %+v", got.Statuses)
	}

	// 纯文档/方案 review-only 有可核查内容证据仍可 PASS。
	docSpec := testGateSpec("整理技术方案文档", nil, nil, currentEvidenceProtocol)
	docRev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS"}, Parsed: true}
	if got := EvaluatePassGate(docSpec, docRev, testGateEvidence(), nil); got.Verdict != "PASS" {
		t.Fatalf("review-only doc task with item coverage should PASS: %+v", got)
	}

	// 纯审查任务引用不存在的 log 不算证据。
	badDocRev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS [log:log-999]"}, Parsed: true}
	if got := EvaluatePassGate(docSpec, badDocRev, testGateEvidence(), nil); got.Verdict != "UNKNOWN" {
		t.Fatalf("nonexistent cited log must not count as evidence: %+v", got)
	}
}

func TestPassGateP001ScopeCWDNoTestsAndShellChaining(t *testing.T) {
	ws := t.TempDir()
	otherDir := t.TempDir()
	spec := testGateSpec("Implement module", []string{"go test ./... must run and pass"}, nil, currentEvidenceProtocol)
	rev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS"}, Parsed: true}

	makeEV := func(cmd, cwd, logText string) EvidenceSnapshot {
		ev := testGateEvidence()
		ev.Checkpoint.WorkspaceRoot = ws
		ev.Validations = []ValidationEvidence{{
			Command: cmd, CWD: cwd, ExitCode: 0, Passed: true, ExplicitCheck: true,
			CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
			LogRef: "log-001",
		}}
		ev.Logs = map[string]string{"log-001": logText}
		return ev
	}

	cases := []struct {
		name    string
		cmd     string
		cwd     string
		log     string
		wantOK  bool
		wantTag string
	}{
		{"full_suite_exact_pass", "go test ./...", ws, "$ go test ./...\nok  example.com/a\n", true, "PASS"},
		{"full_suite_allowed_flags_pass", "go test -v -count=1 ./...", ws, "$ go test -v -count=1 ./...\n--- PASS: TestA\nok  example.com/a\n", true, "PASS"},
		{"full_suite_trailing_flags_pass", "go test ./... -count=1 -v", ws, "$ go test ./... -count=1 -v\nok  example.com/a\n", true, "PASS"},
		{"subset_pkg_rejected", "go test ./good", ws, "ok example.com/good\n", false, "UNKNOWN"},
		{"root_dot_does_not_cover_recursive", "go test .", ws, "ok example.com\n", false, "UNKNOWN"},
		{"run_filter_narrows_scope", "go test -run TestGood ./...", ws, "ok example.com/a\n", false, "UNKNOWN"},
		{"zero_tests_matched_warning", "go test ./...", ws, "testing: warning: no tests to run\nPASS\nok  example.com/a [no tests to run]\n", false, "UNKNOWN"},
		{"different_cwd_rejected", "go test ./...", otherDir, "ok example.com/a\n", false, "UNKNOWN"},
		{"chdir_flag_rejected", "go test -C " + filepath.Base(otherDir) + " ./...", ws, "ok example.com/a\n", false, "UNKNOWN"},
		{"shell_or_true_masked", "go test ./... || true", ws, "ok\n", false, "UNKNOWN"},
		{"shell_semi_true_masked", "go test ./...; true", ws, "ok\n", false, "UNKNOWN"},
		{"shell_pipe_cat_masked", "go test ./... | cat", ws, "ok\n", false, "UNKNOWN"},
		{"shell_cd_and_chain", "cd good && go test ./...", ws, "ok\n", false, "UNKNOWN"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := makeEV(tc.cmd, tc.cwd, tc.log)
			got := EvaluatePassGate(spec, rev, ev, nil)
			if tc.wantOK && got.Verdict != "PASS" {
				t.Fatalf("expected PASS, got %+v", got)
			}
			if !tc.wantOK && got.Verdict != tc.wantTag {
				t.Fatalf("expected %s, got %+v", tc.wantTag, got)
			}
		})
	}
}

func TestPassGateP002LatestResultWinsWithoutUnrelatedPollution(t *testing.T) {
	spec := testGateSpec("Implement module", []string{"go test ./... must run and pass"}, nil, currentEvidenceProtocol)
	rev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS"}, Parsed: true}

	// 同版本旧 PASS + 新 FAIL -> FAIL 且 R2 标 unmet
	ev := testGateEvidence()
	ev.Validations = []ValidationEvidence{
		{Command: "go test ./...", ExitCode: 0, Passed: true, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-old"},
		{Command: "go test ./...", ExitCode: 1, Passed: false, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-new"},
	}
	ev.Logs = map[string]string{"log-old": "ok", "log-new": "FAIL"}
	got := EvaluatePassGate(spec, rev, ev, nil)
	if got.Verdict != "FAIL" || got.Statuses["R2"] != "unmet" {
		t.Fatalf("expected FAIL with R2=unmet on newer failure, got %+v", got)
	}

	// 最新匹配记录缺日志 -> UNKNOWN（不得越过它回退旧绿灯）
	evMissingLog := testGateEvidence()
	evMissingLog.Validations = []ValidationEvidence{
		{Command: "go test ./...", ExitCode: 0, Passed: true, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-old"},
		{Command: "go test ./...", ExitCode: 0, Passed: true, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-gone"},
	}
	evMissingLog.Logs = map[string]string{"log-old": "ok"}
	got = EvaluatePassGate(spec, rev, evMissingLog, nil)
	if got.Verdict != "UNKNOWN" {
		t.Fatalf("expected UNKNOWN when latest matching record misses its log, got %+v", got)
	}

	// 不相关命令失败（go vet ./...）不得误伤已通过的 go test ./...
	evUnrelated := testGateEvidence()
	evUnrelated.Validations = []ValidationEvidence{
		{Command: "go test ./...", ExitCode: 0, Passed: true, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-test"},
		{Command: "go vet ./...", ExitCode: 1, Passed: false, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-vet"},
	}
	evUnrelated.Logs = map[string]string{"log-test": "ok example.com/a\n", "log-vet": "vet error"}
	got = EvaluatePassGate(spec, rev, evUnrelated, nil)
	if got.Verdict != "PASS" || got.Evidence["R2"] != "log-test" {
		t.Fatalf("unrelated go vet failure must not negate passing go test ./..., got %+v", got)
	}
}

func TestPassGateP103ConstraintsCoverageAndPureReviewOnly(t *testing.T) {
	// 仅存在 C1 时，bare PASS 必须降级 UNKNOWN 且 C1 不能标 met
	specC := testGateSpec("Write design document", nil, []string{"Must preserve existing authentication"}, currentEvidenceProtocol)
	got := EvaluatePassGate(specC, LoopReview{Verdict: "PASS", Parsed: true}, testGateEvidence(), nil)
	if got.Verdict != "UNKNOWN" || got.Statuses["C1"] == "met" {
		t.Fatalf("C1-only bare PASS must be UNKNOWN without C1=met: %+v", got)
	}

	// R1 与 C1 全部覆盖并 PASS -> PASS
	got = EvaluatePassGate(specC, LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "C1: PASS"}, Parsed: true}, testGateEvidence(), nil)
	if got.Verdict != "PASS" || got.Statuses["R1"] != "met" || got.Statuses["C1"] != "met" {
		t.Fatalf("R1+C1 both PASS should stay PASS: %+v", got)
	}

	// 无显式验收项、无约束、无程序验证要求的纯审查任务允许轻量 verdict-only PASS
	pureDoc := testGateSpec("Write design document", nil, nil, currentEvidenceProtocol)
	got = EvaluatePassGate(pureDoc, LoopReview{Verdict: "PASS", Parsed: true}, testGateEvidence(), nil)
	if got.Verdict != "PASS" {
		t.Fatalf("pure review-only task should allow verdict-only PASS: %+v", got)
	}
}

func TestPassGateP104ReviewRefValidatedEvenWithProgrammaticCheck(t *testing.T) {
	spec := testGateSpec("Write design doc", []string{"go test ./... must run and pass"}, nil, currentEvidenceProtocol)
	ev := testGateEvidence()
	ev.Validations = []ValidationEvidence{{
		Command: "go test ./...", ExitCode: 0, Passed: true, ExplicitCheck: true,
		CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
		LogRef: "log-real",
	}}
	ev.Logs = map[string]string{"log-real": "$ go test ./...\nok example.com/a\n"}
	chk := &CheckResult{
		Command: "go test ./...", ExitCode: 0, Passed: true, Executed: true,
		Status: CheckPassed, CodeVersion: "v1", WorkspaceFingerprint: "fp-1", LogRef: "log-real",
	}

	// 即使存在通过的程序化 check，R1（review-only 项）引用不存在的 log 也必须降级 UNKNOWN。
	rev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS [log:log-fake]", "R2: PASS [log:log-real]"}, Parsed: true}
	got := EvaluatePassGate(spec, rev, ev, chk)
	if got.Verdict != "UNKNOWN" {
		t.Fatalf("nonexistent ref on review item must downgrade even when programmatic check passes: %+v", got)
	}
	if got.Evidence["R1"] != "" || got.Evidence["R2"] != "log-real" {
		t.Fatalf("only verified refs may enter Evidence: %+v", got.Evidence)
	}
}

func TestPassGateLegacyProtocolDoesNotUpgradeToEvidenceGradePASS(t *testing.T) {
	// 旧协议（EvidenceProtocol=0）：仅防矛盾，不做新协议覆盖/证据要求（但也不会把结果标成证据级 PASS）。
	spec := testGateSpec("整理技术方案文档", nil, nil, 0)
	ev := testGateEvidence()
	rev := LoopReview{Verdict: "PASS", Parsed: true}
	got := EvaluatePassGate(spec, rev, ev, nil)
	if got.Verdict != "PASS" {
		t.Fatalf("legacy protocol should keep existing behavior: %+v", got)
	}
	// 但旧协议也不能放过非空 MUST。
	rev.Issues = []string{"must fix"}
	if got := EvaluatePassGate(spec, rev, ev, nil); got.Verdict != "FAIL" {
		t.Fatalf("legacy protocol must still reject PASS with MUST issues: %+v", got)
	}
}

func TestPassGateGenericTestKindRejectsBuildVetAndNarrowFlags(t *testing.T) {
	spec := testGateSpec("Implement module", []string{"必须运行全部单元测试并通过"}, nil, currentEvidenceProtocol)
	rev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS"}, Parsed: true}

	makeEV := func(cmd, logRef, logText string) EvidenceSnapshot {
		ev := testGateEvidence()
		ev.Validations = []ValidationEvidence{{
			Command: cmd, ExitCode: 0, Passed: true, ExplicitCheck: true,
			CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
			LogRef: logRef,
		}}
		ev.Logs = map[string]string{logRef: logText}
		return ev
	}

	// 正向：真实全量测试通过 -> PASS 且 R2=met, Evidence["R2"]="log-test"
	got := EvaluatePassGate(spec, rev, makeEV("go test ./...", "log-test", "$ go test ./...\nok example.com/a\n"), nil)
	if got.Verdict != "PASS" || got.Statuses["R2"] != "met" || got.Evidence["R2"] != "log-test" {
		t.Fatalf("generic test requirement should PASS with real go test ./..., got %+v", got)
	}

	// 负向：build / vet / 普通命令 / 缩小范围测试均不得满足通用测试要求
	for _, tc := range []struct {
		name string
		cmd  string
		log  string
	}{
		{"build_only", "go build ./...", "$ go build ./...\n"},
		{"vet_only", "go vet ./...", "$ go vet ./...\n"},
		{"echo_ok", "echo ok", "ok\n"},
		{"narrowed_run_flag", "go test -run TestA ./...", "$ go test -run TestA ./...\nok example.com/a\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluatePassGate(spec, rev, makeEV(tc.cmd, "log-001", tc.log), nil)
			if got.Verdict != "UNKNOWN" || got.Statuses["R2"] == "met" || got.Evidence["R2"] != "" {
				t.Fatalf("command %q must not satisfy generic test requirement, got %+v", tc.cmd, got)
			}
		})
	}
}

func TestPassGateMultiCommandANDRequirements(t *testing.T) {
	rev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS"}, Parsed: true}
	for _, tc := range []struct {
		name string
		req  string
	}{
		{"backticked", "必须执行 `go build ./...` 和 `go test ./...` 且均通过"},
		{"bare", "必须执行 go build ./... 和 go test ./... 且均通过"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := testGateSpec("Implement module", []string{tc.req}, nil, currentEvidenceProtocol)

			// 仅构建通过 -> UNKNOWN，R2 不得标 met，也不得写入构建日志冒充完成
			evBuildOnly := testGateEvidence()
			evBuildOnly.Validations = []ValidationEvidence{{
				Command: "go build ./...", ExitCode: 0, Passed: true, ExplicitCheck: true,
				CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
				LogRef: "log-build",
			}}
			evBuildOnly.Logs = map[string]string{"log-build": "$ go build ./...\n"}
			got := EvaluatePassGate(spec, rev, evBuildOnly, nil)
			if got.Verdict != "UNKNOWN" || got.Statuses["R2"] == "met" || got.Evidence["R2"] != "" {
				t.Fatalf("build-only must not satisfy build+test AND requirement, got %+v", got)
			}

			// 构建通过 + 测试失败 -> FAIL 且 R2=unmet
			evTestFail := testGateEvidence()
			evTestFail.Validations = []ValidationEvidence{
				{Command: "go build ./...", ExitCode: 0, Passed: true, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-build"},
				{Command: "go test ./...", ExitCode: 1, Passed: false, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-test"},
			}
			evTestFail.Logs = map[string]string{"log-build": "$ go build ./...\n", "log-test": "FAIL"}
			got = EvaluatePassGate(spec, rev, evTestFail, nil)
			if got.Verdict != "FAIL" || got.Statuses["R2"] != "unmet" {
				t.Fatalf("build pass + test fail must yield FAIL/unmet, got %+v", got)
			}

			// 构建和测试均真实通过 -> PASS 且 R2=met，保留全部日志引用
			evBothPass := testGateEvidence()
			evBothPass.Validations = []ValidationEvidence{
				{Command: "go build ./...", ExitCode: 0, Passed: true, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-build"},
				{Command: "go test ./...", ExitCode: 0, Passed: true, CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1", LogRef: "log-test"},
			}
			evBothPass.Logs = map[string]string{"log-build": "$ go build ./...\n", "log-test": "$ go test ./...\nok example.com/a\n"}
			got = EvaluatePassGate(spec, rev, evBothPass, nil)
			if got.Verdict != "PASS" || got.Statuses["R2"] != "met" || got.Evidence["R2"] != "log-build/log-test" {
				t.Fatalf("both build and test passing must yield PASS with both logs, got %+v", got)
			}
		})
	}
}

func TestPassGateAmbiguousRequirementsFailClosed(t *testing.T) {
	rev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS"}, Parsed: true}
	evBuild := testGateEvidence()
	evBuild.Validations = []ValidationEvidence{{
		Command: "go build ./...", ExitCode: 0, Passed: true, ExplicitCheck: true,
		CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
		LogRef: "log-build",
	}}
	evBuild.Logs = map[string]string{"log-build": "$ go build ./...\n"}

	for _, tc := range []struct {
		name string
		req  string
	}{
		{"explicit_or", "必须执行 `go build ./...` 或 `go test ./...`"},
		{"shell_and_chain", "必须运行 `go build ./... && go test ./...`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := testGateSpec("Implement module", []string{tc.req}, nil, currentEvidenceProtocol)
			got := EvaluatePassGate(spec, rev, evBuild, nil)
			if got.Verdict != "UNKNOWN" || got.Statuses["R2"] == "met" {
				t.Fatalf("ambiguous requirement %q must fail closed to UNKNOWN, got %+v", tc.req, got)
			}
		})
	}

	// 显式 programmatic 但 Kind=unknown 的要求也必须 fail closed。
	unknownSpec := TaskSpec{
		OriginalPrompt:   "Implement module",
		Objective:        "Implement module",
		EvidenceProtocol: currentEvidenceProtocol,
		AcceptanceItems: []AcceptanceItem{
			{ID: "R1", Text: "Implement module", Required: true, Verification: AcceptanceVerifyReview},
			{
				ID: "R2", Text: "自定义程序验证", Required: true, Verification: AcceptanceVerifyProgrammatic,
				Requirements: []VerificationRequirement{{RawText: "自定义程序验证", Kind: VerifyKindUnknown, RequireExit0: true, RequireLogRef: true}},
			},
		},
	}
	got := EvaluatePassGate(unknownSpec, rev, evBuild, nil)
	if got.Verdict != "UNKNOWN" || got.Statuses["R2"] == "met" {
		t.Fatalf("unknown verification kind must fail closed to UNKNOWN, got %+v", got)
	}
}

func TestPassGateLegacyRequirementBackfill(t *testing.T) {
	rev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS"}, Parsed: true}
	evBuild := testGateEvidence()
	evBuild.Validations = []ValidationEvidence{{
		Command: "go build ./...", ExitCode: 0, Passed: true, ExplicitCheck: true,
		CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
		LogRef: "log-build",
	}}
	evBuild.Logs = map[string]string{"log-build": "$ go build ./...\n"}

	cases := []struct {
		name string
		text string
		req  *VerificationRequirement
	}{
		{
			name: "legacy_generic_test_without_kind",
			text: "必须运行全部单元测试并通过",
			req:  &VerificationRequirement{RawText: "必须运行全部单元测试并通过", RequireExit0: true, RequireLogRef: true},
		},
		{
			name: "legacy_single_requirement_dropped_second_cmd",
			text: "必须执行 `go build ./...` 和 `go test ./...` 且均通过",
			req:  &VerificationRequirement{RawText: "必须执行 `go build ./...` 和 `go test ./...` 且均通过", Command: "go build ./...", CommandFamily: "go build", ExactCommand: true, RequireExit0: true, RequireLogRef: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := TaskSpec{
				OriginalPrompt:   "Implement module",
				Objective:        "Implement module",
				EvidenceProtocol: currentEvidenceProtocol,
				AcceptanceItems: []AcceptanceItem{
					{ID: "R1", Text: "Implement module", Required: true, Verification: AcceptanceVerifyReview},
					{ID: "R2", Text: tc.text, Required: true, Verification: AcceptanceVerifyProgrammatic, Requirement: tc.req},
				},
			}
			got := EvaluatePassGate(spec, rev, evBuild, nil)
			if got.Verdict != "UNKNOWN" || got.Statuses["R2"] == "met" {
				t.Fatalf("legacy requirement must not pass with build-only evidence, got %+v", got)
			}
		})
	}
}

func TestPassGateGenericAllScopeEnforcement(t *testing.T) {
	rev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS"}, Parsed: true}
	makeEV := func(cmd, logRef, logText string) EvidenceSnapshot {
		ev := testGateEvidence()
		ev.Validations = []ValidationEvidence{{
			Command: cmd, ExitCode: 0, Passed: true, ExplicitCheck: true,
			CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
			LogRef: logRef,
		}}
		ev.Logs = map[string]string{logRef: logText}
		return ev
	}

	// 正向：泛化全量测试要求 + 真实 go test ./... -> PASS
	allSpec := testGateSpec("Implement module", []string{"必须运行全部单元测试并通过"}, nil, currentEvidenceProtocol)
	got := EvaluatePassGate(allSpec, rev, makeEV("go test ./...", "log-all", "$ go test ./...\nok example.com/a\n"), nil)
	if got.Verdict != "PASS" || got.Statuses["R2"] != "met" || got.Evidence["R2"] != "log-all" {
		t.Fatalf("generic all-tests requirement should PASS with go test ./..., got %+v", got)
	}

	// 负向：子包 / 根包 / 无参数 go test 不得满足全量要求
	for _, cmd := range []string{"go test ./good", "go test .", "go test"} {
		t.Run("reject_subset_"+cmd, func(t *testing.T) {
			got := EvaluatePassGate(allSpec, rev, makeEV(cmd, "log-sub", "$ "+cmd+"\nok example.com/good\n"), nil)
			if got.Verdict != "UNKNOWN" || got.Statuses["R2"] == "met" {
				t.Fatalf("command %q must not satisfy generic all-tests requirement, got %+v", cmd, got)
			}
		})
	}

	// 负向：英文全量要求 + 非 Go 命令无法证明全量覆盖 -> UNKNOWN
	enAllSpec := testGateSpec("Implement module", []string{"must run all unit tests and pass"}, nil, currentEvidenceProtocol)
	got = EvaluatePassGate(enAllSpec, rev, makeEV("pytest", "log-py", "1 passed"), nil)
	if got.Verdict != "UNKNOWN" || got.Statuses["R2"] == "met" {
		t.Fatalf("non-Go command must fail closed for generic all-tests requirement, got %+v", got)
	}

	// 正向：未要求全量的普通测试要求仍允许局部测试通过
	localSpec := testGateSpec("Implement module", []string{"必须运行单元测试并通过"}, nil, currentEvidenceProtocol)
	got = EvaluatePassGate(localSpec, rev, makeEV("go test ./good", "log-good", "$ go test ./good\nok example.com/good\n"), nil)
	if got.Verdict != "PASS" || got.Statuses["R2"] != "met" {
		t.Fatalf("non-all generic test requirement should allow local go test ./good, got %+v", got)
	}

	// 旧数据兼容：无 Scope 字段的泛化全量要求仍拦截子包
	legacySpec := TaskSpec{
		OriginalPrompt:   "Implement module",
		Objective:        "Implement module",
		EvidenceProtocol: currentEvidenceProtocol,
		AcceptanceItems: []AcceptanceItem{
			{ID: "R1", Text: "Implement module", Required: true, Verification: AcceptanceVerifyReview},
			{
				ID: "R2", Text: "必须运行全部单元测试并通过", Required: true, Verification: AcceptanceVerifyProgrammatic,
				Requirement: &VerificationRequirement{RawText: "必须运行全部单元测试并通过", Kind: VerifyKindTest, RequireExit0: true, RequireLogRef: true},
			},
		},
	}
	got = EvaluatePassGate(legacySpec, rev, makeEV("go test ./good", "log-good", "$ go test ./good\nok example.com/good\n"), nil)
	if got.Verdict != "UNKNOWN" || got.Statuses["R2"] == "met" {
		t.Fatalf("legacy generic all-tests requirement without Scope must reject subset, got %+v", got)
	}
}
