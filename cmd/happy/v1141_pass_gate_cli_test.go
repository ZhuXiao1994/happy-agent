package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"happy-agent/internal/core"
)

func TestV1141_CLIMultiPackagePassGate(t *testing.T) {
	bin := buildTempHappyBinary(t)

	setupRepo := func(t *testing.T, badFails bool) string {
		t.Helper()
		root := t.TempDir()
		badBody := "package bad\nimport \"testing\"\nfunc TestBad(t *testing.T) {}\n"
		if badFails {
			badBody = "package bad\nimport \"testing\"\nfunc TestBad(t *testing.T) { t.Fatal(\"real required test failure\") }\n"
		}
		for rel, content := range map[string]string{
			"go.mod":            "module example.com/v1141cli\n\ngo 1.26\n",
			"good/good_test.go": "package good\nimport \"testing\"\nfunc TestGood(t *testing.T) {}\n",
			"bad/bad_test.go":   badBody,
		} {
			f := filepath.Join(root, rel)
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}

	runCLI := func(t *testing.T, ws, checkCmd string) core.DurableCheckpoint {
		t.Helper()
		home := t.TempDir()
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			body := readStageDBody(r)
			mu.Lock()
			defer mu.Unlock()
			if isJudgeRequestBody(body) {
				writeStageDSSEText(w, "<loop_review>\nverdict: PASS\nsummary: judge approved\ncriteria:\n- R1: PASS\n- R2: PASS\nissues:\n</loop_review>", 100, 40, 0)
				return
			}
			writeStageDSSEText(w, "draft completed", 100, 40, 0)
		}))
		defer srv.Close()

		prompt := "Implement module\n验收：go test ./... must run and pass"
		cmd := exec.Command(bin,
			"--mode", "loop",
			"--approval", "auto",
			"--workspace", ws,
			"--check", checkCmd,
			"--check-retry", "repeatable",
			prompt,
		)
		cmd.Dir = ws
		cmd.Env = stageDIsolatedEnv(home, srv.URL+"/v1")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			t.Fatalf("CLI failed: %v\n%s", err, out.String())
		}
		_, cp := findSingleCheckpoint(t, home)
		return cp
	}

	t.Run("subset_check_cannot_pass_when_full_suite_fails", func(t *testing.T) {
		ws := setupRepo(t, true)
		cp := runCLI(t, ws, "go test ./good")
		if cp.VerifyStatus == core.VerifyPass {
			t.Fatalf("CLI must NOT return PASS when only go test ./good ran and bad/ fails: %+v", cp.Evidence.Validations)
		}
	})

	t.Run("full_suite_check_passes_with_real_log_ref", func(t *testing.T) {
		ws := setupRepo(t, false)
		cp := runCLI(t, ws, "go test ./...")
		if cp.VerifyStatus != core.VerifyPass {
			t.Fatalf("CLI expected PASS when full suite passes, got %s (reviews=%+v)", cp.VerifyStatus, cp.Reviews)
		}
		foundLog := false
		for _, it := range cp.Evidence.Spec.AcceptanceItems {
			if strings.HasPrefix(it.EvidenceRef, "log-") {
				if _, ok := cp.Evidence.Logs[it.EvidenceRef]; ok {
					foundLog = true
				}
			}
		}
		if !foundLog {
			t.Fatalf("expected persisted acceptance item to reference real log-*: %+v", cp.Evidence.Spec.AcceptanceItems)
		}
	})
}
