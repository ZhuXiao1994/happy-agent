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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"happy-agent/internal/core"
)

func testGoEnv(t *testing.T) []string {
	t.Helper()
	gotmp := os.Getenv("GOTMPDIR")
	if gotmp == "" {
		gotmp = filepath.Join(t.TempDir(), "gotmp")
	}
	if err := os.MkdirAll(gotmp, 0o755); err != nil {
		t.Fatalf("mkdir GOTMPDIR %s: %v", gotmp, err)
	}
	gocache := os.Getenv("GOCACHE")
	if gocache == "" {
		if root, err := filepath.Abs(filepath.Join("..", "..")); err == nil {
			cand := filepath.Join(root, ".gocache")
			if info, serr := os.Stat(cand); serr == nil && info.IsDir() {
				gocache = cand
			}
		}
	}
	if gocache == "" {
		gocache = filepath.Join(t.TempDir(), "gocache")
		if err := os.MkdirAll(gocache, 0o755); err != nil {
			t.Fatalf("mkdir GOCACHE %s: %v", gocache, err)
		}
	}
	return []string{
		"GOCACHE=" + gocache,
		"GOTMPDIR=" + gotmp,
	}
}

func buildTempHappyBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "happy.exe")
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	cmd.Dir = "."
	cmd.Env = append(os.Environ(), testGoEnv(t)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build temp happy binary failed: %v\n%s", err, string(out))
	}
	return binPath
}

func writeModelsProbeIfRequested(w http.ResponseWriter, r *http.Request) bool {
	if strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/models") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"data":[{"id":"mock-model","context_length":64000}]}`)
		return true
	}
	return false
}

func writeSSEText(w http.ResponseWriter, text string, inTok, outTok int) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	chunk := map[string]any{
		"id":      "chatcmpl-mock",
		"object":  "chat.completion.chunk",
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}},
	}
	b, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	end := map[string]any{
		"id":      "chatcmpl-mock",
		"object":  "chat.completion.chunk",
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": inTok, "completion_tokens": outTok, "total_tokens": inTok + outTok},
	}
	eb, _ := json.Marshal(end)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", eb)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
}

func writeSSEToolCall(w http.ResponseWriter, callID, name, argsJSON string, inTok, outTok int) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	chunk := map[string]any{
		"id":     "chatcmpl-mock",
		"object": "chat.completion.chunk",
		"choices": []map[string]any{{
			"index": 0,
			"delta": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"index": 0,
					"id":    callID,
					"type":  "function",
					"function": map[string]any{
						"name":      name,
						"arguments": argsJSON,
					},
				}},
			},
			"finish_reason": nil,
		}},
	}
	b, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	end := map[string]any{
		"id":      "chatcmpl-mock",
		"object":  "chat.completion.chunk",
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
		"usage":   map[string]any{"prompt_tokens": inTok, "completion_tokens": outTok, "total_tokens": inTok + outTok},
	}
	eb, _ := json.Marshal(end)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", eb)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
}

func readCounterFile(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatalf("invalid counter %q: %v", s, err)
	}
	return n
}

func TestV1131_RealProcessKillAndResumeSafety(t *testing.T) {
	binPath := buildTempHappyBinary(t)

	// 共用：向工作区内脚本发起副作用写入（真实非幂等计数文件）
	setupWorkspace := func(t *testing.T) (ws, home, counterFile, checkMarker string) {
		t.Helper()
		ws = t.TempDir()
		home = t.TempDir()
		ext := t.TempDir()
		counterFile = filepath.Join(ext, "counter.txt")
		checkMarker = filepath.Join(ext, "check-started.txt")
		if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("isolated kill test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// 用工作区内的 Python/Go 脚本模拟真实副作用（写入 out.txt 并递增 counterFile），
		// 避免触发权限边界对工作区外直接路径的拒绝。
		script := fmt.Sprintf(`package main
import (
	"fmt"
	"os"
	"strconv"
	"strings"
)
func main() {
	p := %q
	n := 0
	if b, err := os.ReadFile(p); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			n = v
		}
	}
	n++
	_ = os.WriteFile(p, []byte(strconv.Itoa(n)), 0600)
	_ = os.WriteFile("effect.txt", []byte(fmt.Sprintf("run-%%d\n", n)), 0600)
	fmt.Printf("effect=%%d\n", n)
}
`, counterFile)
		if err := os.WriteFile(filepath.Join(ws, "sideeffect.go"), []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module killtest\n\ngo 1.22\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		checkTest := fmt.Sprintf(`package main
import (
	"os"
	"testing"
	"time"
)
func TestRepeatableCheck(t *testing.T) {
	marker := %q
	if _, err := os.Stat(marker); os.IsNotExist(err) {
		_ = os.WriteFile(marker, []byte("started"), 0600)
		time.Sleep(10 * time.Second)
	}
}
`, checkMarker)
		if err := os.WriteFile(filepath.Join(ws, "runcheck_test.go"), []byte(checkTest), 0o600); err != nil {
			t.Fatal(err)
		}
		return ws, home, counterFile, checkMarker
	}

	findOnlyCheckpoint := func(t *testing.T, home string) string {
		t.Helper()
		matches, _ := filepath.Glob(filepath.Join(home, "projects", "*", "sessions", "*.checkpoint.json"))
		if len(matches) != 1 {
			t.Fatalf("expected exactly 1 checkpoint under %s, got %v", home, matches)
		}
		return matches[0]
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

	t.Run("kill_before_tool_call_resumes_cleanly_counter_1", func(t *testing.T) {
		ws, home, counterFile, _ := setupWorkspace(t)
		var callCount atomic.Int32
		blockedCh := make(chan struct{}, 1)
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
				select {
				case blockedCh <- struct{}{}:
				default:
				}
				<-releaseCh
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if n == 2 {
				writeSSEToolCall(w, "c1", "Bash", `{"command":"go run sideeffect.go"}`, 10, 5)
				return
			}
			writeSSEText(w, "done\n<goal_check>\nstatus: met\nevidence: effect ran once\n</goal_check>", 10, 5)
		}))
		defer srv.Close()

		cmd, out := runHappy(home, ws, srv.URL+"/v1", "--mode", "goal", "--workspace", ws, "run side effect")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-blockedCh:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("timed out waiting for first SSE request; output:\n%s", out.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		releaseOnce.Do(func() { close(releaseCh) })

		if got := readCounterFile(t, counterFile); got != 0 {
			t.Fatalf("counter must be 0 after kill before tool call, got %d", got)
		}
		if callCount.Load() == 0 {
			t.Fatal("mock server received 0 chat requests")
		}

		cpPath := findOnlyCheckpoint(t, home)
		resCmd, resOut := runHappy(home, ws, srv.URL+"/v1", "--resume-task", cpPath, "--workspace", ws)
		if err := resCmd.Run(); err != nil {
			t.Fatalf("resume after kill-before-tool failed: %v\n%s", err, resOut.String())
		}
		if got := readCounterFile(t, counterFile); got != 1 {
			t.Fatalf("expected counter=1 after clean resume, got %d\n%s", got, resOut.String())
		}
	})

	t.Run("kill_after_tool_return_before_stage_persist_refuses_blind_retry", func(t *testing.T) {
		ws, home, counterFile, _ := setupWorkspace(t)
		var callCount atomic.Int32
		blockedAfterTool := make(chan struct{}, 1)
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
				writeSSEToolCall(w, "c1", "Bash", `{"command":"go run sideeffect.go"}`, 10, 5)
				return
			}
			// 工具已经返回且 counter==1，在 StageWritingFiles 落盘前阻塞并强杀进程！
			select {
			case blockedAfterTool <- struct{}{}:
			default:
			}
			<-releaseCh
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		cmd, out := runHappy(home, ws, srv.URL+"/v1", "--mode", "goal", "--workspace", ws, "run side effect")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-blockedAfterTool:
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("timed out waiting for post-tool SSE call; output:\n%s", out.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		releaseOnce.Do(func() { close(releaseCh) })

		if callCount.Load() < 2 {
			t.Fatalf("expected >=2 mock calls, got %d", callCount.Load())
		}
		if got := readCounterFile(t, counterFile); got != 1 {
			t.Fatalf("expected counter=1 after tool ran and before kill, got %d\n%s", got, out.String())
		}

		cpPath := findOnlyCheckpoint(t, home)
		cp, err := core.LoadCheckpoint(cpPath)
		if err != nil {
			t.Fatal(err)
		}
		if cp.InFlightOp == nil || cp.InFlightOp.ToolName != "Bash" {
			t.Fatalf("expected durable in_flight_op=Bash after kill, got %+v", cp)
		}

		// 不带 --force-resume 恢复：必须拒绝盲重试（exit code 2），counter 保持 1！
		resCmd, resOut := runHappy(home, ws, srv.URL+"/v1", "--resume-task", cpPath, "--workspace", ws)
		err = resCmd.Run()
		if err == nil {
			t.Fatalf("expected exit 2 refusing blind retry on in_flight_op, got exit 0:\n%s", resOut.String())
		}
		if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 2 {
			t.Fatalf("expected exit code 2, got err=%v\n%s", err, resOut.String())
		}
		if got := readCounterFile(t, counterFile); got != 1 {
			t.Fatalf("counter must stay 1 (zero blind retry), got %d", got)
		}
	})

	t.Run("kill_during_check_skips_execute_and_counter_stays_1", func(t *testing.T) {
		ws, home, counterFile, checkMarker := setupWorkspace(t)
		var callCount atomic.Int32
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
				writeSSEToolCall(w, "c1", "Bash", `{"command":"go run sideeffect.go"}`, 10, 5)
				return
			}
			writeSSEText(w, "done\n<goal_check>\nstatus: met\nevidence: ok\n</goal_check>", 10, 5)
		}))
		defer srv.Close()

		cmd, out := runHappy(home, ws, srv.URL+"/v1", "--mode", "goal", "--check", "go test -count=1", "--workspace", ws, "run side effect")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(checkMarker); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if _, err := os.Stat(checkMarker); err != nil {
			_ = cmd.Process.Kill()
			t.Fatalf("check command never started before timeout; output:\n%s", out.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()

		if callCount.Load() < 2 {
			t.Fatalf("expected >=2 mock calls, got %d", callCount.Load())
		}
		if got := readCounterFile(t, counterFile); got != 1 {
			t.Fatalf("expected counter=1 before kill during check, got %d\n%s", got, out.String())
		}

		cpPath := findOnlyCheckpoint(t, home)
		// 恢复后应跳过已完成的 execute 步骤，重跑 check 并完成 PASS，counter 保持 1！
		resCmd, resOut := runHappy(home, ws, srv.URL+"/v1", "--resume-task", cpPath, "--workspace", ws)
		if err := resCmd.Run(); err != nil {
			t.Fatalf("resume after kill-during-check failed: %v\n%s", err, resOut.String())
		}
		if got := readCounterFile(t, counterFile); got != 1 {
			t.Fatalf("counter must stay 1 (execute skipped on resume), got %d\n%s", got, resOut.String())
		}
		cpAfter, err := core.LoadCheckpoint(cpPath)
		if err != nil {
			t.Fatal(err)
		}
		if cpAfter.Stage != core.StageCompleted || cpAfter.VerifyStatus != core.VerifyPass {
			t.Fatalf("expected completed/PASS after check resume, got %+v\n%s", cpAfter, resOut.String())
		}
	})
}
