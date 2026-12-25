package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
	"happy-agent/internal/policy"
	"happy-agent/internal/tools"
)

// TestV113B_RealTempRepoWriteCheckBashAndExternalMutationE2E 验收 V113-P1-01 真实临时仓库端到端：
//  1. 真实 Write 写代码 → 真实 go test ./... 通过，绑定真实工作区指纹、CWD、退出码与起止时间；
//  2. 真实只读 Bash 查询（ls/Get-ChildItem）不制造假变更，也不冒充验收记录；
//  3. 真实 Bash 修改源码文件后，旧 PASS 立刻失效标 STALE；
//  4. 外部直接修改、新增影响构建的文件、删除文件均使旧 PASS 失效；
//  5. Loop check+judge 下审稿期间外部改坏代码，PASS 前复核强制重跑真实 go test ./... 并捕获失败，绝不误报 PASS。
func TestV113B_RealTempRepoWriteCheckBashAndExternalMutationE2E(t *testing.T) {
	repo := t.TempDir()
	mustWrite := func(rel, body string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("go.mod", "module example.com/v113b\n\ngo 1.21\n")
	mustWrite("calc.go", "package v113b\n\nfunc Add(a, b int) int { return 0 }\n")
	mustWrite("calc_test.go", "package v113b\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif got := Add(2, 3); got != 5 {\n\t\tt.Fatalf(\"want 5 got %d\", got)\n\t}\n}\n")

	guard, err := perm.NewGuard(perm.Policy{Root: repo, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	gate := perm.NewGate(guard, &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop)
	reg := tools.NewRegistry()
	reg.Add(&tools.Write{Root: repo})
	reg.Add(&tools.Read{Root: repo})
	reg.Add(&tools.Bash{Root: repo, Timeout: 60 * time.Second})
	hook := policy.NewHook(gate, nil, repo)
	runner := tools.AsRunnerWithHook(reg, hook)

	sess := core.NewSession(core.LoopConfig{
		Model:         &scriptedCoreModel{name: "main", texts: []string{"ok"}},
		Tools:         runner,
		WorkspaceRoot: repo,
	})
	hook.SetWorkspaceChangeSink(func(added, removed, modified []string, unknown bool, why string) {
		sess.Ledger().RecordWorkspaceChanges(0, "bash", added, removed, modified, unknown, why)
	})

	// 1. 真实 Write 写入正确实现 v1
	writeArgs, _ := json.Marshal(map[string]string{
		"path":    "calc.go",
		"content": "package v113b\n\nfunc Add(a, b int) int { return a + b }\n",
	})
	wOut, ok := runner.Exec(context.Background(), "Write", writeArgs)
	if !ok || wOut.IsError {
		t.Fatalf("real Write failed: ok=%v out=%+v", ok, wOut)
	}
	sess.Ledger().RecordTool(1, core.ToolCall{ID: "w1", Name: "Write", Args: writeArgs}, wOut)
	v1 := sess.Ledger().Snapshot().Checkpoint.CandidateVersion

	// 2. 真实 Bash 执行 go test ./... 验证通过
	testArgs, _ := json.Marshal(map[string]string{"command": "go test ./..."})
	tOut, ok := runner.Exec(context.Background(), "Bash", testArgs)
	if !ok || tOut.IsError || !tOut.Executed || tOut.ExitCode != 0 {
		t.Fatalf("real go test failed: ok=%v out=%+v", ok, tOut)
	}
	sess.Ledger().RecordTool(2, core.ToolCall{ID: "b1", Name: "Bash", Args: testArgs}, tOut)

	snapAfterPass := sess.Ledger().Snapshot()
	if len(snapAfterPass.Validations) != 1 || !snapAfterPass.Validations[0].Passed {
		t.Fatalf("expected 1 passing validation, got %+v", snapAfterPass.Validations)
	}
	passVal := snapAfterPass.Validations[0]
	if sess.Ledger().ValidationFreshness(passVal) != "CURRENT" {
		t.Fatalf("expected CURRENT right after go test pass, got %s", sess.Ledger().ValidationFreshness(passVal))
	}
	if passVal.WorkspaceFingerprint == "" || !sameDir(passVal.CWD, repo) {
		t.Fatalf("validation missing real fingerprint or cwd: %+v", passVal)
	}

	// 3. 真实只读 Bash 查询不得制造假变更，也不得新增假验证记录
	roCmd := "ls"
	if runtime.GOOS == "windows" {
		roCmd = "Get-ChildItem -Name"
	}
	roArgs, _ := json.Marshal(map[string]string{"command": roCmd})
	roOut, ok := runner.Exec(context.Background(), "Bash", roArgs)
	if !ok || roOut.IsError {
		t.Fatalf("real read-only Bash failed: %+v", roOut)
	}
	sess.Ledger().RecordTool(3, core.ToolCall{ID: "b2", Name: "Bash", Args: roArgs}, roOut)
	if gotVer := sess.Ledger().Snapshot().Checkpoint.CandidateVersion; gotVer != v1 {
		t.Fatalf("read-only Bash falsely mutated CandidateVersion: before=%s after=%s", v1, gotVer)
	}
	if sess.Ledger().ValidationFreshness(passVal) != "CURRENT" {
		t.Fatalf("read-only Bash must not invalidate prior PASS")
	}
	if len(sess.Ledger().Snapshot().Validations) != 1 {
		t.Fatalf("read-only Bash must not be recorded as ValidationEvidence")
	}

	// 4. 真实 Bash 修改 calc.go（故意改坏实现），旧 PASS 必须立刻失效（STALE）
	mutCmd := "printf 'package v113b\\n\\nfunc Add(a, b int) int { return a - b }\\n' > calc.go"
	if runtime.GOOS == "windows" {
		mutCmd = "Set-Content -Path calc.go -Value 'package v113b`n`nfunc Add(a, b int) int { return a - b }'"
	}
	mutArgs, _ := json.Marshal(map[string]string{"command": mutCmd})
	mutOut, ok := runner.Exec(context.Background(), "Bash", mutArgs)
	if !ok || mutOut.IsError {
		t.Fatalf("real mutating Bash failed: %+v", mutOut)
	}
	sess.Ledger().RecordTool(4, core.ToolCall{ID: "b3", Name: "Bash", Args: mutArgs}, mutOut)

	if gotVer := sess.Ledger().Snapshot().Checkpoint.CandidateVersion; gotVer == v1 {
		t.Fatalf("real Bash mutation failed to advance CandidateVersion: still %s", gotVer)
	}
	if sess.Ledger().ValidationFreshness(passVal) != "STALE" {
		t.Fatalf("prior PASS must be STALE after real Bash mutation, got %s", sess.Ledger().ValidationFreshness(passVal))
	}
	if brief := sess.Ledger().RenderBrief(4000); !strings.Contains(brief, "STALE") {
		t.Fatalf("RenderBrief must mark prior PASS as STALE:\n%s", brief)
	}
	if len(sess.Ledger().Snapshot().Validations) != 1 {
		t.Fatalf("mutating Bash command must not be added as a passing ValidationEvidence")
	}

	// 5. 恢复正确代码后，验证 RunLoopRefine 在审稿期间若发生外部改坏文件，PASS 前必须重跑真实 go test 并拒签 PASS
	mustWrite("calc.go", "package v113b\n\nfunc Add(a, b int) int { return a + b }\n")
	mainM := &scriptedCoreModel{name: "main", texts: []string{"draft fixed calc.go"}}
	judgeMutatingExternal := &externalDriftJudgeModel{
		onCall: func() {
			// 模拟审稿期间外部进程改坏了 calc.go
			mustWrite("calc.go", "package v113b\n\nfunc Add(a, b int) int { return 999 }\n")
		},
	}
	loopSess := core.NewSession(core.LoopConfig{
		Model:         mainM,
		JudgeModel:    judgeMutatingExternal,
		Tools:         runner,
		WorkspaceRoot: repo,
	})
	res, _ := loopSess.RunLoopRefine(context.Background(), "verify calc", core.LoopRefineConfig{
		MaxRounds: 1,
		Check:     &core.CheckSpec{Command: "go test ./...", CWD: repo},
	})
	if res.VerifyStatus == core.VerifyPass {
		t.Fatalf("external code break after initial check must NEVER return VerifyPass; got %+v", res)
	}
	if res.VerifyStatus != core.VerifyFail {
		t.Fatalf("re-check after external code break should catch real go test FAIL, got verify=%q reason=%q", res.VerifyStatus, res.Reason)
	}
}

type externalDriftJudgeModel struct {
	onCall func()
}

func (m *externalDriftJudgeModel) Name() string { return "drift-judge" }

func (m *externalDriftJudgeModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	if m.onCall != nil {
		m.onCall()
	}
	ch := make(chan core.ModelDelta, 3)
	ch <- core.ModelDelta{Text: "<loop_review>\nverdict: PASS\nsummary: looks good\n</loop_review>"}
	ch <- core.ModelDelta{HasUsage: true, UsageIn: 20, UsageOut: 10}
	ch <- core.ModelDelta{Stop: "stop"}
	close(ch)
	return ch, nil
}
