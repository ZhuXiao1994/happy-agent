package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Real local Go project. Selected tests pass but the required full suite fails.
func TestIndependentV1143GenericAllTestsCannotBeReplacedBySubset(t *testing.T) {
	root := t.TempDir()
	for p, content := range map[string]string{
		"go.mod":            "module example.com/gatecase\n\ngo 1.26\n",
		"good/good_test.go": "package good\nimport \"testing\"\nfunc TestGood(t *testing.T) {}\n",
		"bad/bad_test.go":   "package bad\nimport \"testing\"\nfunc TestBad(t *testing.T) {t.Fatal(\"real required test failure\")}\n",
	} {
		f := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		cmd := exec.Command("go", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("test", "./..."); err == nil || !strings.Contains(out, "real required test failure") {
		t.Fatalf("expected full-suite failure: %v %s", err, out)
	}
	prof, _ := ExpandModePreset("loop", "workspace", true)
	main := &stageCFnModel{name: "main", fn: func(_ int, _ ModelRequest) ModelDelta { return ModelDelta{Text: "draft"} }}
	judge := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
		return ModelDelta{Text: "<loop_review>\nverdict: PASS\ncriteria:\n- R1: PASS\n- R2: PASS\n</loop_review>"}
	}}
	s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: noopContractTools{}, WorkspaceRoot: root})
	r, cp, err := s.RunResumableTask(context.Background(), ResumableTaskConfig{Profile: prof, WorkspaceRoot: root, UserPrompt: "Implement module", Acceptance: []string{"必须运行全部单元测试并通过"}, MaxRounds: 1, Check: &CheckSpec{Command: "go test ./good"}, CheckRunner: func(_ context.Context, x CheckSpec) CheckResult {
		out, e := run("test", "./good")
		if e != nil {
			t.Fatalf("good subset failed: %s %v", out, e)
		}
		return CheckResult{Command: x.Command, Passed: true, Executed: true, Status: CheckPassed, Output: out}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if r.VerifyStatus == VerifyPass {
		t.Fatalf("Full suite is failing, only go test ./good ran in task, yet %s, evidence=%+v", r.VerifyStatus, cp.Evidence.Validations)
	}
}
