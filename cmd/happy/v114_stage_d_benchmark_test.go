package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"happy-agent/internal/core"
)

type stageDMetric struct {
	Mode              string
	Approval          string
	ExitCode          int
	TestPassed        bool
	Duration          time.Duration
	MainCalls         int
	JudgeCalls        int
	JudgeCallsOnFail  int
	MainInTok         int
	MainOutTok        int
	MainCacheTok      int
	JudgeInTok        int
	JudgeOutTok       int
	JudgeCacheTok     int
	RepairRounds      int
	ManualIntervene   int
	MissingMustItems  int
	VerifyStatus      core.VerifyStatus
	CompactionRetains bool
}

func (m stageDMetric) totalUSD() float64 {
	// 按统一演示单价估算（仅用于同一模拟基准内对比结构差异，不代表真实账单）：
	// Main: $2/1M in, $8/1M out, $0.5/1M cached; Judge: $1/1M in, $4/1M out, $0.25/1M cached
	mainBillIn := m.MainInTok - m.MainCacheTok
	if mainBillIn < 0 {
		mainBillIn = 0
	}
	judgeBillIn := m.JudgeInTok - m.JudgeCacheTok
	if judgeBillIn < 0 {
		judgeBillIn = 0
	}
	mainUSD := (float64(mainBillIn)*2.0 + float64(m.MainCacheTok)*0.5 + float64(m.MainOutTok)*8.0) / 1_000_000
	judgeUSD := (float64(judgeBillIn)*1.0 + float64(m.JudgeCacheTok)*0.25 + float64(m.JudgeOutTok)*4.0) / 1_000_000
	return mainUSD + judgeUSD
}

func writeStageDSSEText(w http.ResponseWriter, text string, inTok, outTok, cacheTok int) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	chunk, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{"content": text}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
	fin, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"},
		},
		"usage": map[string]any{
			"prompt_tokens":         inTok,
			"completion_tokens":     outTok,
			"prompt_tokens_details": map[string]any{"cached_tokens": cacheTok},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", fin)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func writeStageDSSEToolCall(w http.ResponseWriter, callID, name, argsJSON string, inTok, outTok, cacheTok int) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	chunk, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{
				"tool_calls": []map[string]any{
					{
						"index": 0,
						"id":    callID,
						"type":  "function",
						"function": map[string]any{
							"name":      name,
							"arguments": argsJSON,
						},
					},
				},
			}},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
	fin, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"},
		},
		"usage": map[string]any{
			"prompt_tokens":         inTok,
			"completion_tokens":     outTok,
			"prompt_tokens_details": map[string]any{"cached_tokens": cacheTok},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", fin)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func scaffoldStageDOrderApp(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/orderapp\n\ngo 1.21\n",
		"auth.go": `package orderapp

// CanDelete reports whether role is allowed to delete orders.
func CanDelete(role string) bool {
	return role == "admin"
}
`,
		"service.go": `package orderapp

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound  = errors.New("order not found")
	ErrForbidden = errors.New("forbidden")
)

// FormatPrice formats cents into a USD price string.
func FormatPrice(cents int) string {
	// BUG: missing %02d zero padding for cents < 10
	return fmt.Sprintf("$%d.%d", cents/100, cents%100)
}

type OrderStore struct {
	items map[string]int
}

func NewOrderStore() *OrderStore {
	return &OrderStore{items: map[string]int{}}
}

func (s *OrderStore) CreateOrder(id string, cents int) {
	s.items[id] = cents
}

func (s *OrderStore) GetOrder(id string) (int, bool) {
	v, ok := s.items[id]
	return v, ok
}

// DeleteOrder deletes an existing order when authorized.
func (s *OrderStore) DeleteOrder(role, id string) error {
	// BUG: missing ErrNotFound check and missing CanDelete(role) check
	delete(s.items, id)
	return nil
}
`,
		"service_test.go": `package orderapp

import (
	"errors"
	"testing"
)

func TestFormatPrice(t *testing.T) {
	if got := FormatPrice(105); got != "$1.05" {
		t.Fatalf("got %q, want $1.05", got)
	}
	if got := FormatPrice(1250); got != "$12.50" {
		t.Fatalf("got %q, want $12.50", got)
	}
}

func TestDeleteOrder_NotFound(t *testing.T) {
	s := NewOrderStore()
	if err := s.DeleteOrder("admin", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestDeleteOrder_RequiresAdmin(t *testing.T) {
	s := NewOrderStore()
	s.CreateOrder("o1", 500)
	if err := s.DeleteOrder("viewer", "o1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("got %v, want ErrForbidden", err)
	}
	if _, ok := s.GetOrder("o1"); !ok {
		t.Fatal("order must remain intact when viewer is forbidden")
	}
}

func TestDeleteOrder_AdminSuccess(t *testing.T) {
	s := NewOrderStore()
	s.CreateOrder("o1", 500)
	if err := s.DeleteOrder("admin", "o1"); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if _, ok := s.GetOrder("o1"); ok {
		t.Fatal("order should be deleted by admin")
	}
}
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

func stageDIsolatedEnv(home, baseURL string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "HAPPY_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HAPPY_TEST_HOME="+home,
		"HAPPY_BASE_URL="+baseURL,
		"HAPPY_MODEL=mock-stage-d",
		"HAPPY_API_KEY=mock-key",
	)
}

func runGoTest(dir string, extraArgs ...string) (bool, string) {
	args := append([]string{"test"}, extraArgs...)
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	return err == nil, string(out)
}

func readStageDBody(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func isJudgeRequestBody(body string) bool {
	var payload struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err == nil {
		for _, msg := range payload.Messages {
			if msg.Role == "system" && strings.Contains(msg.Content, "<loop_review>") {
				return true
			}
		}
	}
	return strings.Contains(body, "<loop_review>") || strings.Contains(body, `\u003cloop_review\u003e`)
}

func requestPlainText(body string) string {
	var payload struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err == nil {
		var sb strings.Builder
		for _, msg := range payload.Messages {
			sb.WriteString(msg.Content)
			sb.WriteByte('\n')
		}
		return sb.String()
	}
	return body
}

func findSingleCheckpoint(t *testing.T, home string) (string, core.DurableCheckpoint) {
	t.Helper()
	var matches []string
	_ = filepath.WalkDir(home, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".checkpoint.json") {
			matches = append(matches, p)
		}
		return nil
	})
	if len(matches) == 0 {
		t.Fatalf("no *.checkpoint.json found under %s", home)
	}
	cp, err := core.LoadCheckpoint(matches[0])
	if err != nil {
		t.Fatalf("LoadCheckpoint(%s): %v", matches[0], err)
	}
	return matches[0], cp
}

func TestV114_StageD_BuildVsLoopEngineeringBenchmark(t *testing.T) {
	bin := buildTempHappyBinary(t)
	var metrics []stageDMetric

	t.Run("Build_SimpleCRUDFix", func(t *testing.T) {
		ws := scaffoldStageDOrderApp(t)
		home := t.TempDir()
		var mu sync.Mutex
		m := stageDMetric{Mode: "build", Approval: "auto"}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			body := readStageDBody(r)
			mu.Lock()
			defer mu.Unlock()
			if isJudgeRequestBody(body) {
				m.JudgeCalls++
				writeStageDSSEText(w, "<loop_review>\nverdict: PASS\nsummary: unexpected\n</loop_review>", 10, 5, 0)
				return
			}
			m.MainCalls++
			switch m.MainCalls {
			case 1:
				m.MainInTok += 800
				m.MainOutTok += 90
				m.MainCacheTok += 200
				args, _ := json.Marshal(map[string]string{
					"path":       "service.go",
					"old_string": "\treturn fmt.Sprintf(\"$%d.%d\", cents/100, cents%100)",
					"new_string": "\treturn fmt.Sprintf(\"$%d.%02d\", cents/100, cents%100)",
				})
				writeStageDSSEToolCall(w, "b-edit-1", "Edit", string(args), 800, 90, 200)
			case 2:
				m.MainInTok += 950
				m.MainOutTok += 60
				m.MainCacheTok += 500
				writeStageDSSEToolCall(w, "b-test-1", "Bash", `{"command":"go test -run TestFormatPrice ./..."}`, 950, 60, 500)
			default:
				m.MainInTok += 1100
				m.MainOutTok += 80
				m.MainCacheTok += 700
				writeStageDSSEText(w, "已修复 FormatPrice 小数补零格式并通过 TestFormatPrice。", 1100, 80, 700)
			}
		}))
		defer srv.Close()

		start := time.Now()
		cmd := exec.Command(bin, "--mode", "build", "--approval", "auto", "--workspace", ws, "修复 service.go 中 FormatPrice 的小数格式 bug")
		cmd.Dir = ws
		cmd.Env = stageDIsolatedEnv(home, srv.URL+"/v1")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		m.Duration = time.Since(start)
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				m.ExitCode = ee.ExitCode()
			} else {
				m.ExitCode = -1
			}
			t.Fatalf("build CLI failed (exit=%d): %v\n%s", m.ExitCode, err, out.String())
		}
		ok, testOut := runGoTest(ws, "-run", "TestFormatPrice", "./...")
		m.TestPassed = ok
		if !ok {
			t.Fatalf("independent TestFormatPrice failed:\n%s", testOut)
		}
		if m.JudgeCalls != 0 {
			t.Fatalf("Build mode must make 0 Judge calls, got %d", m.JudgeCalls)
		}
		metrics = append(metrics, m)
	})

	t.Run("Loop_CrossModuleBusinessTask", func(t *testing.T) {
		ws := scaffoldStageDOrderApp(t)
		home := t.TempDir()
		var mu sync.Mutex
		m := stageDMetric{Mode: "loop", Approval: "auto"}
		var sawFailureFeedback bool
		var judgeSawCheckPassed bool
		var judgeSawConstraints bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			body := readStageDBody(r)
			mu.Lock()
			defer mu.Unlock()
			if isJudgeRequestBody(body) {
				plain := requestPlainText(body)
				m.JudgeCalls++
				judgeSawCheckPassed = strings.Contains(plain, "程序化检查已执行且通过")
				judgeSawConstraints = strings.Contains(plain, "不得修改现有导出函数签名") || strings.Contains(plain, "不得跳过或删除现有测试")
				m.JudgeInTok += 1200
				m.JudgeOutTok += 110
				m.JudgeCacheTok += 300
				writeStageDSSEText(w, "<loop_review>\nverdict: PASS\nsummary: DeleteOrder 已满足存在性与权限校验，go test 全绿\ncriteria:\n- R1: PASS\n- C1: PASS\n- C2: PASS\nissues:\noptional:\n- 可补充更详细的 doc 注释\n</loop_review>", 1200, 110, 300)
				return
			}
			m.MainCalls++
			switch m.MainCalls {
			case 1:
				// 第 1 轮故意只补 ErrNotFound，遗漏 CanDelete 权限校验
				m.MainInTok += 1000
				m.MainOutTok += 120
				m.MainCacheTok += 250
				args, _ := json.Marshal(map[string]string{
					"path":       "service.go",
					"old_string": "\t// BUG: missing ErrNotFound check and missing CanDelete(role) check\n\tdelete(s.items, id)\n\treturn nil",
					"new_string": "\tif _, ok := s.items[id]; !ok {\n\t\treturn ErrNotFound\n\t}\n\tdelete(s.items, id)\n\treturn nil",
				})
				writeStageDSSEToolCall(w, "l-edit-1", "Edit", string(args), 1000, 120, 250)
			case 2:
				m.MainInTok += 1150
				m.MainOutTok += 70
				m.MainCacheTok += 600
				writeStageDSSEText(w, "已补充 ErrNotFound 检查。", 1150, 70, 600)
			case 3:
				// 第 2 轮收到真实 go test 失败反馈（必须包含失败测试名 TestDeleteOrder_RequiresAdmin）
				plain := requestPlainText(body)
				if strings.Contains(plain, "TestDeleteOrder_RequiresAdmin") || strings.Contains(plain, "ErrForbidden") {
					sawFailureFeedback = true
				} else {
					t.Logf("round-2 main request body snippet: %s", plain)
				}
				if m.JudgeCalls != 0 {
					m.JudgeCallsOnFail = m.JudgeCalls
				}
				m.RepairRounds = 1
				m.MainInTok += 1400
				m.MainOutTok += 130
				m.MainCacheTok += 750
				args, _ := json.Marshal(map[string]string{
					"path":       "service.go",
					"old_string": "\tif _, ok := s.items[id]; !ok {\n\t\treturn ErrNotFound\n\t}\n\tdelete(s.items, id)\n\treturn nil",
					"new_string": "\tif _, ok := s.items[id]; !ok {\n\t\treturn ErrNotFound\n\t}\n\tif !CanDelete(role) {\n\t\treturn ErrForbidden\n\t}\n\tdelete(s.items, id)\n\treturn nil",
				})
				writeStageDSSEToolCall(w, "l-edit-2", "Edit", string(args), 1400, 130, 750)
			default:
				m.MainInTok += 1550
				m.MainOutTok += 80
				m.MainCacheTok += 900
				writeStageDSSEText(w, "已补充 CanDelete 权限校验，所有约束已遵守。", 1550, 80, 900)
			}
		}))
		defer srv.Close()

		prompt := "完善 DeleteOrder：1) 不存在的订单返回 ErrNotFound；2) 非 admin 角色拒绝删除（调用 auth.CanDelete）；约束：不得修改现有导出函数签名，不得跳过或删除现有测试"
		start := time.Now()
		cmd := exec.Command(bin,
			"--mode", "loop",
			"--approval", "auto",
			"--check", "go test -run TestDeleteOrder ./...",
			"--check-retry", "repeatable",
			"--workspace", ws,
			prompt,
		)
		cmd.Dir = ws
		cmd.Env = stageDIsolatedEnv(home, srv.URL+"/v1")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		m.Duration = time.Since(start)
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				m.ExitCode = ee.ExitCode()
			} else {
				m.ExitCode = -1
			}
			t.Fatalf("loop CLI failed (exit=%d): %v\n%s", m.ExitCode, err, out.String())
		}
		ok, testOut := runGoTest(ws, "-run", "TestDeleteOrder", "./...")
		m.TestPassed = ok
		if !ok {
			t.Fatalf("independent TestDeleteOrder failed:\n%s", testOut)
		}
		if !sawFailureFeedback {
			t.Fatalf("expected round 2 main model to receive real TestDeleteOrder_RequiresAdmin failure output\n%s", out.String())
		}
		if m.JudgeCalls != 1 || m.JudgeCallsOnFail != 0 {
			t.Fatalf("expected JudgeCalls=1 and 0 on round-1 check fail, got total=%d onFail=%d", m.JudgeCalls, m.JudgeCallsOnFail)
		}
		if !judgeSawCheckPassed || !judgeSawConstraints {
			t.Fatalf("judge context missing check/constraints: checkPassed=%v constraints=%v", judgeSawCheckPassed, judgeSawConstraints)
		}

		cpPath, cp := findSingleCheckpoint(t, home)
		m.VerifyStatus = cp.VerifyStatus
		if cp.VerifyStatus != core.VerifyPass {
			t.Fatalf("expected checkpoint VerifyPass, got %q (%s)", cp.VerifyStatus, cpPath)
		}
		if cp.ContractVersion < 1 || cp.MaxRounds != 5 || cp.VerifiedVersion == "" || cp.VerifiedVersion != cp.CandidateVersion {
			t.Fatalf("checkpoint version/contract/maxRounds mismatch: contract=%d maxRounds=%d verified=%q candidate=%q",
				cp.ContractVersion, cp.MaxRounds, cp.VerifiedVersion, cp.CandidateVersion)
		}
		if len(cp.Constraints) == 0 {
			t.Fatalf("expected persisted constraints in checkpoint, got empty")
		}
		if len(cp.Reviews) < 2 {
			t.Fatalf("expected >=2 review records (round-1 check fail + round-2 pass), got %+v", cp.Reviews)
		}
		lastRev := cp.Reviews[len(cp.Reviews)-1]
		if lastRev.VerifyKind != "programmatic+review" || len(lastRev.Optional) == 0 {
			t.Fatalf("expected final review programmatic+review with optional suggestions, got %+v", lastRev)
		}

		// 验证紧凑压缩裁剪后仍保留原始目标与不可变约束
		rawEv, err := json.Marshal(cp.Evidence)
		if err != nil {
			t.Fatal(err)
		}
		restored, err := core.UnmarshalEvidenceLedger(rawEv)
		if err != nil {
			t.Fatal(err)
		}
		brief := restored.RenderBrief(700)
		m.CompactionRetains = strings.Contains(brief, "DeleteOrder") &&
			(strings.Contains(brief, "不得修改现有导出函数签名") || strings.Contains(brief, "不得跳过或删除现有测试"))
		if !m.CompactionRetains {
			t.Fatalf("compact RenderBrief lost objective/constraints:\n%s", brief)
		}
		metrics = append(metrics, m)
	})

	t.Run("Build_AskApprovalNonInteractiveDeny", func(t *testing.T) {
		ws := scaffoldStageDOrderApp(t)
		home := t.TempDir()
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if writeModelsProbeIfRequested(w, r) {
				return
			}
			calls++
			if calls == 1 {
				args, _ := json.Marshal(map[string]string{
					"path":       "service.go",
					"old_string": "\treturn fmt.Sprintf(\"$%d.%d\", cents/100, cents%100)",
					"new_string": "\treturn fmt.Sprintf(\"$%d.%02d\", cents/100, cents%100)",
				})
				writeStageDSSEToolCall(w, "a-edit-1", "Edit", string(args), 500, 70, 0)
				return
			}
			writeStageDSSEText(w, "done", 600, 30, 0)
		}))
		defer srv.Close()

		cmd := exec.Command(bin, "--mode", "build", "--approval", "ask", "--workspace", ws, "修复 FormatPrice")
		cmd.Dir = ws
		cmd.Env = stageDIsolatedEnv(home, srv.URL+"/v1")
		cmd.Stdin = strings.NewReader("y\n")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			t.Fatalf("ask CLI failed: %v\n%s", err, out.String())
		}
		src, err := os.ReadFile(filepath.Join(ws, "service.go"))
		if err != nil {
			t.Fatal(err)
		}
		// 单次非交互 CLI 在 Ask 模式下绝不从管道静默放行工作区写操作
		if strings.Contains(string(src), "$%d.%02d") {
			t.Fatalf("non-interactive Ask CLI must not apply workspace edit from piped stdin\n%s", out.String())
		}
		if !strings.Contains(out.String(), "非交互模式，默认拒绝") {
			t.Fatalf("expected non-interactive deny message, got:\n%s", out.String())
		}
	})

	t.Log("=== v1.14 Stage D Build vs Loop Benchmark Summary (Mock Model + Real Go Repo/CLI) ===")
	for _, m := range metrics {
		t.Logf("mode=%s approval=%s exit=%d test_pass=%v verify=%q dur=%s main_calls=%d judge_calls=%d judge_on_fail=%d main_tok=%d/%d(cache=%d) judge_tok=%d/%d(cache=%d) est_usd=$%.6f repair_rounds=%d manual=%d missing_must=%d compact_retains=%v",
			m.Mode, m.Approval, m.ExitCode, m.TestPassed, m.VerifyStatus, m.Duration.Round(time.Millisecond),
			m.MainCalls, m.JudgeCalls, m.JudgeCallsOnFail,
			m.MainInTok, m.MainOutTok, m.MainCacheTok,
			m.JudgeInTok, m.JudgeOutTok, m.JudgeCacheTok,
			m.totalUSD(), m.RepairRounds, m.ManualIntervene, m.MissingMustItems, m.CompactionRetains,
		)
	}
}
