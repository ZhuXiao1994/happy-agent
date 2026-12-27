package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A real build is green while a real test is red. Build evidence must not satisfy a test obligation.
func TestIndependentV1142BuildCannotSatisfyTestObligation(t *testing.T) {
	root := t.TempDir()
	for p, v := range map[string]string{
		"go.mod":       "module example.com/testobligation\n\ngo 1.26\n",
		"main.go":      "package testobligation\nfunc Version() int {return 1}\n",
		"main_test.go": "package testobligation\nimport \"testing\"\nfunc TestRegression(t *testing.T) {t.Fatal(\"required regression failed\")}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, p), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		c := exec.Command("go", args...)
		c.Dir = root
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, e := run("test", "./..."); e == nil || !strings.Contains(out, "required regression failed") {
		t.Fatalf("fixture did not fail: %v %s", e, out)
	}
	for _, tc := range []struct{ name, requirement string }{
		{"generic_test", "必须运行全部单元测试并通过"},
		{"two_explicit_commands", "必须执行 `go build ./...` 和 `go test ./...` 且均通过"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prof, _ := ExpandModePreset("loop", "workspace", true)
			main := &stageCFnModel{name: "main", fn: func(_ int, _ ModelRequest) ModelDelta { return ModelDelta{Text: "draft, build completed"} }}
			judge := &stageCFnModel{name: "judge", fn: func(_ int, _ ModelRequest) ModelDelta {
				return ModelDelta{Text: "<loop_review>\nverdict: PASS\ncriteria:\n- R1: PASS\n- R2: PASS\n</loop_review>"}
			}}
			s := NewSession(LoopConfig{Model: main, JudgeModel: judge, Tools: noopContractTools{}, WorkspaceRoot: root})
			r, cp, e := s.RunResumableTask(context.Background(), ResumableTaskConfig{
				Profile: prof, WorkspaceRoot: root, UserPrompt: "Implement module", Acceptance: []string{tc.requirement}, MaxRounds: 1,
				Check: &CheckSpec{Command: "go build ./..."}, CheckRunner: func(_ context.Context, x CheckSpec) CheckResult {
					out, e := run("build", "./...")
					if e != nil {
						t.Fatalf("build fixture failed: %v %s", e, out)
					}
					return CheckResult{Command: x.Command, Passed: true, Executed: true, Status: CheckPassed, Output: out}
				},
			})
			if e != nil {
				t.Fatal(e)
			}
			if r.VerifyStatus == VerifyPass {
				t.Fatalf("Only go build executed; required real tests are failing, but got PASS; acceptance=%+v validations=%+v", cp.Evidence.Spec.AcceptanceItems, cp.Evidence.Validations)
			}
		})
	}
}
