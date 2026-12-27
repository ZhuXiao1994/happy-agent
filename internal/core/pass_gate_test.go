package core

import (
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

	// 有逐项覆盖但无真实执行证据仍不能 PASS。
	rev = LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS", "R2: PASS [log:log-404]"}, Parsed: true}
	if got := EvaluatePassGate(spec, rev, ev, nil); got.Verdict != "UNKNOWN" {
		t.Fatalf("criteria-only PASS without programmatic evidence must be UNKNOWN: %+v", got)
	}

	// 当前版本真实验证证据 + 完整覆盖 -> PASS，并写回验收项状态/证据引用。
	ev.Validations = []ValidationEvidence{{
		Command: "go test ./...", ExitCode: 0, Passed: true, ExplicitCheck: true,
		CodeVersion: "v1", ContractVersion: 1, WorkspaceFingerprint: "fp-1",
		LogRef: "log-001", Summary: "ok",
	}}
	ev.Logs = map[string]string{"log-001": "$ go test ./...\nPASS"}
	got = EvaluatePassGate(spec, rev, ev, nil)
	if got.Verdict != "PASS" {
		t.Fatalf("PASS with current real evidence should stay PASS: %+v", got)
	}
	if got.Statuses["R1"] != "met" || got.Statuses["R2"] != "met" || got.Evidence["R2"] != "log-404" {
		t.Fatalf("unexpected per-item statuses/evidence: statuses=%v evidence=%v", got.Statuses, got.Evidence)
	}

	// 纯文档/方案 review-only 有可核查内容证据仍可 PASS。
	docSpec := testGateSpec("整理技术方案文档", nil, nil, currentEvidenceProtocol)
	docRev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS"}, Parsed: true}
	if got := EvaluatePassGate(docSpec, docRev, testGateEvidence(), nil); got.Verdict != "PASS" {
		t.Fatalf("review-only doc task with item coverage should PASS: %+v", got)
	}

	// 纯审查任务引用不存在的 log 不算证据。
	badRev := LoopReview{Verdict: "PASS", Criteria: []string{"R1: PASS [log:log-999]"}, Parsed: true}
	if got := EvaluatePassGate(docSpec, badRev, testGateEvidence(), nil); got.Verdict != "UNKNOWN" {
		t.Fatalf("nonexistent cited log must not count as evidence: %+v", got)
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
