package main

import (
	"bytes"
	"encoding/json"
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

func TestV1132_BillingReconcileAndCheckRetryCLI(t *testing.T) {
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
		// 即使模拟 /clear 删除了 .usage.json，独立 billing 仍保留记录！
		usageFiles, _ := filepath.Glob(filepath.Join(home, "projects", "*", "sessions", "*.usage.json"))
		for _, uf := range usageFiles {
			_ = os.Remove(uf)
		}
		// 同时注入一条上个月的其他任务账单，验证 cross-month & TaskID 隔离
		prevMonth := time.Now().AddDate(0, -1, 0)
		prevPath := filepath.Join(home, "billing", fmt.Sprintf("usage-%04d-%02d.jsonl", prevMonth.Year(), int(prevMonth.Month())))
		_ = os.MkdirAll(filepath.Dir(prevPath), 0o755)
		otherRec, _ := json.Marshal(core.UsageRecord{
			CallID: "other-task-call", TaskID: "other-task", SessionID: cp.SessionID,
			Stage: core.RoleMain, InputTokens: 500000, UsageStatus: core.UsageKnown, ActualCostUSD: 0.50, CostKnown: true, RecordedAt: prevMonth,
		})
		_ = os.WriteFile(prevPath, append(otherRec, '\n'), 0o600)

		// 收紧配置预算至 $0.01（与检查点 $0.05 取交集 = $0.01 < billing 已 Sync $0.02）：必须 0 新请求并停止！
		writeMockConfig(t, home, srv.URL+"/v1", 0.01, 1.0, 1.0)
		callsBeforeResume := callCount.Load()
		resCmd, resOut := runHappy(home, ws, srv.URL+"/v1", "--resume-task", cpPath, "--workspace", ws)
		if err := resCmd.Run(); err != nil {
			t.Fatalf("resume expected clean budget-exceeded stop, got err=%v\n%s", err, resOut.String())
		}
		if callCount.Load() != callsBeforeResume {
			t.Fatalf("expected 0 new model calls after over-budget billing reconcile, before=%d after=%d\n%s",
				callsBeforeResume, callCount.Load(), resOut.String())
		}
		if !strings.Contains(resOut.String(), "预算") {
			t.Fatalf("expected budget-exceeded message, got:\n%s", resOut.String())
		}
		// 恢复预算为 $0.05 且检查点仍未超预算（对账后 spent=$0.02 < $0.05）：应正常完成并落盘 SpentUSD >= $0.02
		// 注意：先还原 cpPath 的 awaiting_model 快照以模拟同一检查点在不同预算下的对比
		cp.Stage = core.StageInterrupted
		cp.StopReason = "canceled"
		cp.BudgetUSD = 0.05
		cp.SpentUSD = 0
		if err := core.SaveCheckpoint(cpPath, cp); err != nil {
			t.Fatal(err)
		}
		writeMockConfig(t, home, srv.URL+"/v1", 0.05, 1.0, 1.0)
		// 此时 call 3 返回完成
		srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			writeSSEText(w, "done\n<goal_check>\nstatus: met\nevidence: ok\n</goal_check>", 10000, 0)
		}))
		defer srvOK.Close()
		writeMockConfig(t, home, srvOK.URL+"/v1", 0.05, 1.0, 1.0)
		okCmd, okOut := runHappy(home, ws, srvOK.URL+"/v1", "--resume-task", cpPath, "--workspace", ws)
		if err := okCmd.Run(); err != nil {
			t.Fatalf("expected under-budget resume to complete, got err=%v\n%s", err, okOut.String())
		}
		cpFinal, err := core.LoadCheckpoint(cpPath)
		if err != nil {
			t.Fatal(err)
		}
		if cpFinal.Stage != core.StageCompleted || cpFinal.SpentUSD < 0.029 || cpFinal.SpentUSD > 0.031 {
			t.Fatalf("expected completed with reconciled spent ~$0.03 (0.02 prior + 0.01 new), got stage=%s spent=%.4f\n%s",
				cpFinal.Stage, cpFinal.SpentUSD, okOut.String())
		}
	})

	t.Run("kill_during_manual_confirm_check_requires_explicit_flag", func(t *testing.T) {
		ws := t.TempDir()
		home := t.TempDir()
		ext := t.TempDir()
		counterFile := filepath.Join(ext, "check-count.txt")
		startedMarker := filepath.Join(ext, "check-started.txt")

		script := fmt.Sprintf(`package main
import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)
func main() {
	p := %q
	m := %q
	n := 0
	if b, err := os.ReadFile(p); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			n = v
		}
	}
	n++
	_ = os.WriteFile(p, []byte(strconv.Itoa(n)), 0600)
	if _, err := os.Stat(m); os.IsNotExist(err) {
		_ = os.WriteFile(m, []byte("1"), 0600)
		time.Sleep(10 * time.Second)
	}
	fmt.Printf("ok=%%d\n", n)
}
`, counterFile, startedMarker)
		if err := os.WriteFile(filepath.Join(ws, "mycheck.go"), []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			writeSSEText(w, "done\n<goal_check>\nstatus: met\nevidence: ok\n</goal_check>", 10, 5)
		}))
		defer srv.Close()

		cmd, out := runHappy(home, ws, srv.URL+"/v1", "--mode", "goal", "--check", "go run mycheck.go", "--workspace", ws, "do task")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(startedMarker); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if _, err := os.Stat(startedMarker); err != nil {
			_ = cmd.Process.Kill()
			t.Fatalf("manual-confirm check did not start; output:\n%s", out.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()

		if got := readCounterFile(t, counterFile); got != 1 {
			t.Fatalf("expected counter=1 before kill, got %d", got)
		}
		cpPath := findOnlyCheckpoint(t, home)
		// 不带 --confirm-check-retry 必须拒绝重跑（exit 2），counter 保持 1
		refuseCmd, refuseOut := runHappy(home, ws, srv.URL+"/v1", "--resume-task", cpPath, "--workspace", ws)
		err := refuseCmd.Run()
		if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 2 {
			t.Fatalf("expected exit 2 without --confirm-check-retry, got err=%v\n%s", err, refuseOut.String())
		}
		if got := readCounterFile(t, counterFile); got != 1 {
			t.Fatalf("counter must remain 1 when check retry unconfirmed, got %d", got)
		}
		// 显式带 --confirm-check-retry 允许重跑并完成 PASS，counter=2
		okCmd, okOut := runHappy(home, ws, srv.URL+"/v1", "--resume-task", cpPath, "--confirm-check-retry", "--workspace", ws)
		if err := okCmd.Run(); err != nil {
			t.Fatalf("expected confirmed check retry to succeed, err=%v\n%s", err, okOut.String())
		}
		if got := readCounterFile(t, counterFile); got != 2 {
			t.Fatalf("expected counter=2 after confirmed retry, got %d", got)
		}
		cpAfter, err := core.LoadCheckpoint(cpPath)
		if err != nil {
			t.Fatal(err)
		}
		if cpAfter.Stage != core.StageCompleted || cpAfter.VerifyStatus != core.VerifyPass {
			t.Fatalf("expected completed/PASS, got %+v", cpAfter)
		}
	})

	t.Run("kill_during_explicit_repeatable_check_auto_retries", func(t *testing.T) {
		ws := t.TempDir()
		home := t.TempDir()
		ext := t.TempDir()
		startedMarker := filepath.Join(ext, "rep-started.txt")

		script := fmt.Sprintf(`package main
import (
	"fmt"
	"os"
	"time"
)
func main() {
	m := %q
	if _, err := os.Stat(m); os.IsNotExist(err) {
		_ = os.WriteFile(m, []byte("1"), 0600)
		time.Sleep(10 * time.Second)
	}
	fmt.Println("repeatable-ok")
}
`, startedMarker)
		if err := os.WriteFile(filepath.Join(ws, "repcheck.go"), []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			writeSSEText(w, "done\n<goal_check>\nstatus: met\nevidence: ok\n</goal_check>", 10, 5)
		}))
		defer srv.Close()

		cmd, out := runHappy(home, ws, srv.URL+"/v1", "--mode", "goal", "--check", "go run repcheck.go", "--check-retry", "repeatable", "--workspace", ws, "do task")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(startedMarker); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if _, err := os.Stat(startedMarker); err != nil {
			_ = cmd.Process.Kill()
			t.Fatalf("repeatable check did not start; output:\n%s", out.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()

		cpPath := findOnlyCheckpoint(t, home)
		resCmd, resOut := runHappy(home, ws, srv.URL+"/v1", "--resume-task", cpPath, "--workspace", ws)
		if err := resCmd.Run(); err != nil {
			t.Fatalf("expected repeatable check auto-retry to succeed, err=%v\n%s", err, resOut.String())
		}
		cpAfter, err := core.LoadCheckpoint(cpPath)
		if err != nil {
			t.Fatal(err)
		}
		if cpAfter.Stage != core.StageCompleted || cpAfter.VerifyStatus != core.VerifyPass {
			t.Fatalf("expected completed/PASS after repeatable auto-retry, got %+v", cpAfter)
		}
	})
}
