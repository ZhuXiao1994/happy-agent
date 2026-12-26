package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"happy-agent/internal/core"
)

func TestIndependentV1132StrictPartialReceiptsCLI(t *testing.T) {
	binPath := buildTempHappyBinary(t)

	writeMockConfig := func(t *testing.T, home, baseURL string, budgetUSD, inPerM, outPerM float64) {
		t.Helper()
		cfg := fmt.Sprintf(`default_provider = "mock"

[providers.mock]
kind = "openai"
base_url = %q
model = "mock-model"
api_key = "mock-key-no-real-creds"
price_in_per_m = %.4f
price_out_per_m = %.4f

[limits]
max_budget_usd = %.4f
price_in_per_m = %.4f
price_out_per_m = %.4f
`, baseURL, inPerM, outPerM, budgetUSD, inPerM, outPerM)
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	runHappy := func(home, ws, baseURL string, args ...string) (*exec.Cmd, *bytes.Buffer) {
		cmd := exec.Command(binPath, args...)
		cmd.Dir = ws
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		cmd.Env = append(append(os.Environ(),
			"HAPPY_TEST_HOME="+home,
			"HAPPY_BASE_URL="+baseURL,
			"HAPPY_MODEL=mock-model",
			"HAPPY_API_KEY=mock-key-no-real-creds",
			"HAPPY_LANG=zh",
		), testGoEnv(t)...)
		return cmd, &out
	}

	findOnlyCheckpoint := func(t *testing.T, home string) string {
		t.Helper()
		matches, _ := filepath.Glob(filepath.Join(home, "projects", "*", "sessions", "*.checkpoint.json"))
		if len(matches) != 1 {
			t.Fatalf("expected exactly 1 checkpoint under %s, got %v", home, matches)
		}
		return matches[0]
	}

	t.Run("kill_after_billing_sync_over_budget_blocks_new_model_calls", func(t *testing.T) {
		ws := t.TempDir()
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(ws, "README.md"), []byte("budget kill test\n"), 0o600)

		var callCount atomic.Int32
		secondCallCh := make(chan struct{}, 1)
		releaseCh := make(chan struct{})
		var releaseOnce sync.Once
		defer releaseOnce.Do(func() { close(releaseCh) })

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			n := callCount.Add(1)
			if n == 1 {
				// 第一次调用消耗 20,000 input token @ $1/M = $0.02 > 预算 $0.01，账单会立即 Sync
				writeSSEToolCall(w, "r1", "Read", `{"path":"README.md"}`, 20000, 0)
				return
			}
			select {
			case secondCallCh <- struct{}{}:
			default:
			}
			<-releaseCh
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		// 初始预算设为 $0.05：call 1 消耗 $0.02 并立即 Sync 到 billing（但 Read 是只读工具，
		// 不会触发 StageWritingFiles 检查点保存），call 2 发起前挂起后强杀进程。
		// 此时磁盘上 checkpoint 仍停留在 awaiting_model (spent=0)，但 billing 已 Sync $0.02！
		writeMockConfig(t, home, srv.URL+"/v1", 0.05, 1.0, 1.0)
		cmd, out := runHappy(home, ws, srv.URL+"/v1", "--mode", "goal", "--workspace", ws, "read readme")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-secondCallCh:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("timed out waiting for second SSE call; output:\n%s", out.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		releaseOnce.Do(func() { close(releaseCh) })

		cpPath := findOnlyCheckpoint(t, home)
		cp, err := core.LoadCheckpoint(cpPath)
		if err != nil {
			t.Fatal(err)
		}
		if cp.Stage != core.StageAwaitingModel || cp.SpentUSD != 0 {
			t.Fatalf("expected stale awaiting_model checkpoint with spent=0, got stage=%s spent=%.4f", cp.Stage, cp.SpentUSD)
		}
		// 该 checkpoint 已记录严格模式：第一笔已入账，第二笔模型请求在完成前被 kill。
		cp.UnknownBudgetPolicy = core.UnknownBudgetStrict
		if err := core.SaveCheckpoint(cpPath, cp); err != nil {
			t.Fatal(err)
		}
		var resumedCalls atomic.Int32
		srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			resumedCalls.Add(1)
			writeSSEText(w, "done\n<goal_check>\nstatus: met\nevidence: ok\n</goal_check>", 1000, 0)
		}))
		defer srvOK.Close()
		writeMockConfig(t, home, srvOK.URL+"/v1", 0.05, 1.0, 1.0)
		resCmd, resOut := runHappy(home, ws, srvOK.URL+"/v1", "--resume-task", cpPath, "--workspace", ws)
		err = resCmd.Run()
		if resumedCalls.Load() != 0 {
			t.Fatalf("strict issued %d new model request(s) after kill of second unsettled request; err=%v output=%s", resumedCalls.Load(), err, resOut.String())
		}
	})
}
