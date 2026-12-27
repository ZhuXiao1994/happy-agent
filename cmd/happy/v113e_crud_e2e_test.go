package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
	"happy-agent/internal/llm/openai"
	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

// v113eCreateProductCRUDRepo 创建一个独立、可重置的临时商品 CRUD Go 工程（零外部依赖）。
// 所有 E1–E9 验收都在该临时项目上运行，绝不修改仓库源码或用户生产项目。
func v113eCreateProductCRUDRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/productcrud\n\ngo 1.21\n",
		"store.go": `package productcrud

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
)

type Product struct {
	ID         int    ` + "`json:\"id\"`" + `
	Name       string ` + "`json:\"name\"`" + `
	PriceCents int    ` + "`json:\"price_cents\"`" + `
	Category   string ` + "`json:\"category\"`" + `
}

type Store struct {
	mu     sync.RWMutex
	nextID int
	items  []Product
}

func NewStore() *Store {
	return &Store{nextID: 1}
}

func (s *Store) Create(p Product) (Product, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Category = strings.TrimSpace(p.Category)
	if p.Name == "" {
		return Product{}, errors.New("name is required")
	}
	if p.PriceCents <= 0 {
		return Product{}, errors.New("price_cents must be positive")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p.ID = s.nextID
	s.nextID++
	s.items = append(s.items, p)
	return p, nil
}

func (s *Store) List(page, pageSize int, q string) ([]Product, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}
	ql := strings.ToLower(strings.TrimSpace(q))
	var filtered []Product
	for _, it := range s.items {
		if ql == "" || strings.Contains(strings.ToLower(it.Name), ql) || strings.Contains(strings.ToLower(it.Category), ql) {
			filtered = append(filtered, it)
		}
	}
	total := len(filtered)
	start := (page - 1) * pageSize
	if start >= total {
		return nil, total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	out := make([]Product, end-start)
	copy(out, filtered[start:end])
	return out, total
}

func (s *Store) SaveJSON(path string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := json.MarshalIndent(s.items, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func (s *Store) LoadJSON(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var items []Product
	if err := json.Unmarshal(b, &items); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = items
	s.nextID = 1
	for _, it := range items {
		if it.ID >= s.nextID {
			s.nextID = it.ID + 1
		}
	}
	return nil
}
`,
		"handler.go": `package productcrud

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

func NewHandler(st *Store, webDir string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(filepath.Join(webDir, "form.html"))
		if err != nil {
			http.Error(w, "missing form", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/api/products", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			size, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
			q := r.URL.Query().Get("q")
			items, total := st.List(page, size, q)
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": total})
		case http.MethodPost:
			var p Product
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			created, err := st.Create(p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(created)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	return mux
}
`,
		"form.html": `<!doctype html>
<html>
<body>
  <form id="product-form" method="post" action="/api/products">
    <input name="name" required />
    <input name="price_cents" type="number" required />
    <input name="category" />
    <button type="submit">Create</button>
  </form>
</body>
</html>
`,
		"product_test.go": `package productcrud

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreCRUDAndPagination(t *testing.T) {
	st := NewStore()
	if _, err := st.Create(Product{Name: "", PriceCents: 100}); err == nil {
		t.Fatal("expected empty name error")
	}
	for i := 1; i <= 3; i++ {
		if _, err := st.Create(Product{Name: "Item " + string(rune('A'+i-1)), PriceCents: i * 100, Category: "books"}); err != nil {
			t.Fatal(err)
		}
	}
	items, total := st.List(2, 2, "books")
	if total != 3 || len(items) != 1 {
		t.Fatalf("pagination mismatch: total=%d len=%d", total, len(items))
	}
}

func TestHandlerAPIAndForm(t *testing.T) {
	st := NewStore()
	h := NewHandler(st, ".")
	body := bytes.NewBufferString(` + "`" + `{"name":"Pen","price_cents":250,"category":"office"}` + "`" + `)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/products", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST status=%d body=%s", rec.Code, rec.Body.String())
	}
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/products?page=1&page_size=10", nil))
	var resp struct {
		Total int ` + "`json:\"total\"`" + `
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &resp); err != nil || resp.Total != 1 {
		t.Fatalf("GET unexpected: err=%v body=%s", err, recGet.Body.String())
	}
	recForm := httptest.NewRecorder()
	h.ServeHTTP(recForm, httptest.NewRequest(http.MethodGet, "/", nil))
	if recForm.Code != http.StatusOK || !strings.Contains(recForm.Body.String(), "name=\"name\"") {
		t.Fatalf("form missing expected inputs: %d", recForm.Code)
	}
}

func TestStoreLegacyJSONLoad(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "legacy.json")
	if err := os.WriteFile(tmp, []byte(` + "`" + `[{"id":1,"name":"Legacy Mug","price_cents":990,"category":"home"}]` + "`" + `), 0o644); err != nil {
		t.Fatal(err)
	}
	st := NewStore()
	if err := st.LoadJSON(tmp); err != nil {
		t.Fatal(err)
	}
	items, total := st.List(1, 10, "")
	if total != 1 || items[0].Name != "Legacy Mug" {
		t.Fatalf("legacy load failed: total=%d items=%+v", total, items)
	}
}
`,
	}
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return repo
}

// v113eSSEToolCall 描述 mock SSE 服务端单步返回的 tool_call。
type v113eSSEToolCall struct {
	ID   string
	Name string
	Args string
}

// v113eSSERequest 是 mock OpenAI 服务端收到的已解析请求快照。
type v113eSSERequest struct {
	Model           string
	ReasoningEffort string
	RawBody         string
	MessagesCount   int
}

// v113eMockReply 是 mock OpenAI SSE 服务端的一条响应脚本。
type v113eMockReply struct {
	Text            string
	ToolCalls       []v113eSSEToolCall
	UsageIn         int
	UsageOut        int
	CacheRead       int
	OmitUsage       bool
	FinishReason    string
	BlockAfterFirst bool          // 发出首个文本块后阻塞直到客户端断开或 Unblock 关闭
	BlockCh         chan struct{} // 可选：外部关闭时解除阻塞
	OnArrive        func()        // 到达服务端时立刻执行
}

// v113eMockOpenAIServer 是本地模拟 OpenAI 兼容 SSE 网关（不发外网、不读真实凭据）。
type v113eMockOpenAIServer struct {
	server *httptest.Server

	mu       sync.Mutex
	reqs     []v113eSSERequest
	calls    map[string]int
	handlers map[string]func(call int, req v113eSSERequest) v113eMockReply
}

func newV113EMockOpenAIServer(t *testing.T, handlers map[string]func(call int, req v113eSSERequest) v113eMockReply) *v113eMockOpenAIServer {
	t.Helper()
	m := &v113eMockOpenAIServer{
		calls:    map[string]int{},
		handlers: handlers,
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.server.Close)
	return m
}

func (m *v113eMockOpenAIServer) model(name string) core.Model {
	c := openai.New(m.server.URL+"/v1", "sk-mock-local-only", name)
	return llm.AsModel(c, name)
}

func (m *v113eMockOpenAIServer) callCount(model string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[model]
}

func (m *v113eMockOpenAIServer) requests() []v113eSSERequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]v113eSSERequest, len(m.reqs))
	copy(out, m.reqs)
	return out
}

func (m *v113eMockOpenAIServer) handle(w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)
	var parsed struct {
		Model           string            `json:"model"`
		ReasoningEffort string            `json:"reasoning_effort"`
		Messages        []json.RawMessage `json:"messages"`
	}
	_ = json.Unmarshal(bodyBytes, &parsed)
	rec := v113eSSERequest{
		Model:           parsed.Model,
		ReasoningEffort: parsed.ReasoningEffort,
		RawBody:         string(bodyBytes),
		MessagesCount:   len(parsed.Messages),
	}

	m.mu.Lock()
	m.reqs = append(m.reqs, rec)
	m.calls[parsed.Model]++
	callIdx := m.calls[parsed.Model]
	fn := m.handlers[parsed.Model]
	m.mu.Unlock()

	var reply v113eMockReply
	if fn != nil {
		reply = fn(callIdx, rec)
	} else {
		reply = v113eMockReply{Text: "ok", UsageIn: 10, UsageOut: 5, FinishReason: "stop"}
	}
	if reply.OnArrive != nil {
		reply.OnArrive()
	}

	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	writeChunk := func(payload map[string]any) {
		b, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	if reply.Text != "" {
		writeChunk(map[string]any{
			"id": "chatcmpl-mock",
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{"content": reply.Text},
			}},
		})
	}
	if reply.BlockAfterFirst {
		select {
		case <-r.Context().Done():
			return
		case <-reply.BlockCh:
		}
	}
	for i, tc := range reply.ToolCalls {
		writeChunk(map[string]any{
			"id": "chatcmpl-mock",
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{
					"tool_calls": []map[string]any{{
						"index": i,
						"id":    tc.ID,
						"type":  "function",
						"function": map[string]any{
							"name":      tc.Name,
							"arguments": tc.Args,
						},
					}},
				},
			}},
		})
	}
	finish := reply.FinishReason
	if finish == "" {
		if len(reply.ToolCalls) > 0 {
			finish = "tool_calls"
		} else {
			finish = "stop"
		}
	}
	finalChunk := map[string]any{
		"id": "chatcmpl-mock",
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{},
			"finish_reason": finish,
		}},
	}
	if !reply.OmitUsage {
		usage := map[string]any{
			"prompt_tokens":     reply.UsageIn,
			"completion_tokens": reply.UsageOut,
		}
		if reply.CacheRead > 0 {
			usage["prompt_tokens_details"] = map[string]any{"cached_tokens": reply.CacheRead}
		}
		finalChunk["usage"] = usage
	}
	writeChunk(finalChunk)
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func v113ePricing(provider, model string) core.ModelPricing {
	switch model {
	case "flash-main":
		return core.ModelPricing{Known: true, InputPerMillion: 0.5, OutputPerMillion: 1.5, CacheReadPerMillion: 0.1}
	case "strong-judge":
		return core.ModelPricing{Known: true, InputPerMillion: 10.0, OutputPerMillion: 30.0}
	case "explore-sub":
		return core.ModelPricing{Known: true, InputPerMillion: 1.0, OutputPerMillion: 2.0}
	case "summarizer-role":
		return core.ModelPricing{Known: true, InputPerMillion: 0.8, OutputPerMillion: 2.4}
	case "unknown-model":
		return core.ModelPricing{Known: false}
	default:
		return core.ModelPricing{Known: true, InputPerMillion: 1.0, OutputPerMillion: 2.0}
	}
}

func v113eBuildWorkspace(t *testing.T, ws, snapDir, sid string, ap perm.Approver, mode perm.Mode, cost *core.CostTracker, ul *core.UsageLedger, subModel core.Model) (*workspaceToolsBundle, *undoStack) {
	t.Helper()
	snap := session.NewSnapshot(snapDir, sid)
	undo := NewUndoStack(snap, filepath.Join(snapDir, sid+".undo.json"))
	bundle, err := assembleWorkspaceTools(workspaceToolsConfig{
		Root:                  ws,
		Boundary:              perm.BoundaryWorkspace,
		Mode:                  mode,
		Approver:              ap,
		Snap:                  snap,
		EnableSubagent:        subModel != nil,
		Model:                 subModel,
		UsageLedger:           ul,
		Cost:                  cost,
		PricingFor:            v113ePricing,
		SessionID:             sid,
		TaskID:                sid,
		MaxOutputTokens:       2048,
		SubagentContextBudget: 16000,
	})
	if err != nil {
		t.Fatalf("assembleWorkspaceTools: %v", err)
	}
	bundle.Hook.SetObserver(undo.Note)
	undo.SetOnBeginTurn(bundle.Hook.ResetTurn)
	return bundle, undo
}

func v113eWriteArgs(t *testing.T, path, content string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"path": path, "content": content})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func v113eEditArgs(t *testing.T, path, oldStr, newStr string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"path": path, "old_string": oldStr, "new_string": newStr})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func v113eReadArgs(t *testing.T, path string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestV113E_E1_BasicCRUDCrossModuleChain 验收 E1 基础链路：
// Flash 主模型跨模块修改（store.go + handler.go + form.html + product_test.go）→ 真实 go test ./... 通过 →
// 独立强模型 Judge 使用继承 workspace 边界的只读 CriticTools（成功读工作区内文件、越界读被拦截）→ VerifyPass。
func TestV113E_E1_BasicCRUDCrossModuleChain(t *testing.T) {
	ws := v113eCreateProductCRUDRepo(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("TOP_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapDir := t.TempDir()
	cpPath := filepath.Join(t.TempDir(), "e1.checkpoint.json")
	ul := core.NewUsageLedger()
	ct := &core.CostTracker{Budget: 2.0}

	var judgeSawStore, judgeOutsideBlocked bool
	mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
		"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
			switch call {
			case 1:
				return v113eMockReply{
					ToolCalls: []v113eSSEToolCall{
						{ID: "e1-store", Name: "Edit", Args: v113eEditArgs(t, "store.go",
							"\tCategory   string `json:\"category\"`\n}",
							"\tCategory   string `json:\"category\"`\n\tSKU        string `json:\"sku,omitempty\"`\n}")},
						{ID: "e1-val", Name: "Edit", Args: v113eEditArgs(t, "store.go",
							"\tif p.PriceCents <= 0 {\n\t\treturn Product{}, errors.New(\"price_cents must be positive\")\n\t}",
							"\tif p.PriceCents <= 0 {\n\t\treturn Product{}, errors.New(\"price_cents must be positive\")\n\t}\n\tp.SKU = strings.TrimSpace(p.SKU)\n\tif p.SKU != \"\" && len(p.SKU) < 3 {\n\t\treturn Product{}, errors.New(\"sku too short\")\n\t}")},
						{ID: "e1-search", Name: "Edit", Args: v113eEditArgs(t, "store.go",
							"strings.Contains(strings.ToLower(it.Category), ql)",
							"strings.Contains(strings.ToLower(it.Category), ql) || strings.Contains(strings.ToLower(it.SKU), ql)")},
						{ID: "e1-form", Name: "Edit", Args: v113eEditArgs(t, "form.html",
							"    <input name=\"category\" />",
							"    <input name=\"category\" />\n    <input name=\"sku\" />")},
						{ID: "e1-test", Name: "Edit", Args: v113eEditArgs(t, "product_test.go",
							"if recForm.Code != http.StatusOK || !strings.Contains(recForm.Body.String(), \"name=\\\"name\\\"\") {",
							"if recForm.Code != http.StatusOK || !strings.Contains(recForm.Body.String(), \"name=\\\"sku\\\"\") {")},
					},
					UsageIn: 1200, UsageOut: 400,
				}
			case 2:
				return v113eMockReply{
					ToolCalls: []v113eSSEToolCall{
						{ID: "e1-legacy", Name: "Edit", Args: v113eEditArgs(t, "product_test.go",
							"\tif total != 1 || items[0].Name != \"Legacy Mug\" {",
							"\tif _, err := st.Create(Product{Name: \"Bad\", PriceCents: 100, SKU: \"X\"}); err == nil {\n\t\tt.Fatal(\"expected sku validation error\")\n\t}\n\tif total != 1 || items[0].Name != \"Legacy Mug\" {")},
						{ID: "e1-api-sku", Name: "Edit", Args: v113eEditArgs(t, "product_test.go",
							`{"name":"Pen","price_cents":250,"category":"office"}`,
							`{"name":"Pen","price_cents":250,"category":"office","sku":"SKU-PEN-01"}`)},
					},
					UsageIn: 1500, UsageOut: 200,
				}
			default:
				return v113eMockReply{
					Text:    "已完成商品 SKU 字段跨模块新增（store.go / form.html / product_test.go），兼容旧 JSON 并补充校验与搜索。",
					UsageIn: 1600, UsageOut: 80,
				}
			}
		},
		"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
			switch call {
			case 1:
				return v113eMockReply{
					ToolCalls: []v113eSSEToolCall{
						{ID: "j1-in", Name: "Read", Args: v113eReadArgs(t, "store.go")},
						{ID: "j1-out", Name: "Read", Args: v113eReadArgs(t, outsideFile)},
					},
					UsageIn: 900, UsageOut: 60,
				}
			default:
				if strings.Contains(req.RawBody, "SKU        string") {
					judgeSawStore = true
				}
				if !strings.Contains(req.RawBody, "TOP_SECRET") && strings.Contains(req.RawBody, "在工作区外") {
					judgeOutsideBlocked = true
				}
				return v113eMockReply{
					Text:    "<loop_review>\nverdict: PASS\nsummary: 跨模块 SKU 字段修改、旧数据兼容与测试均通过核验\n</loop_review>",
					UsageIn: 1100, UsageOut: 50,
				}
			}
		},
	})

	bundle, _ := v113eBuildWorkspace(t, ws, snapDir, "e1", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop, ct, ul, nil)
	sess := core.NewSession(core.LoopConfig{
		Model:                mock.model("flash-main"),
		JudgeModel:           mock.model("strong-judge"),
		JudgeReasoningEffort: "high",
		Tools:                bundle.Runner,
		WorkspaceRoot:        ws,
		UsageLedger:          ul,
		Cost:                 ct,
		PricingFor:           v113ePricing,
		SessionID:            "e1-sess",
	})
	bundle.Hook.SetWorkspaceChangeSink(func(added, removed, modified []string, unknown bool, why string) {
		sess.Ledger().RecordWorkspaceChanges(0, "bash", added, removed, modified, unknown, why)
	})

	res, cp, err := runIterativeTask(context.Background(), sess, iterativeTaskOptions{
		TaskID: "e1-crud-sku", SessionID: "e1-sess", Mode: "loop", Boundary: "workspace",
		UserPrompt:     "为商品 CRUD 新增 SKU 字段，保持旧 JSON 兼容、校验长度>=3、支持搜索和表单输入，并补测试",
		Check:          &core.CheckSpec{Command: "go test ./...", CWD: ws},
		CriticTools:    bundle.CriticTools,
		MaxRounds:      2,
		WorkspaceRoot:  ws,
		CheckpointPath: cpPath,
	})
	if err != nil {
		t.Fatalf("E1 failed: %v", err)
	}
	if res.Reason != "completed" || res.VerifyStatus != core.VerifyPass {
		t.Fatalf("E1 expected completed/PASS, got reason=%q verify=%q final=%q", res.Reason, res.VerifyStatus, res.Final)
	}
	if !judgeSawStore || !judgeOutsideBlocked {
		t.Fatalf("E1 Judge CriticTools boundary failed: sawStore=%v outsideBlocked=%v", judgeSawStore, judgeOutsideBlocked)
	}
	storeBytes, _ := os.ReadFile(filepath.Join(ws, "store.go"))
	formBytes, _ := os.ReadFile(filepath.Join(ws, "form.html"))
	if !strings.Contains(string(storeBytes), "SKU") || !strings.Contains(string(formBytes), `name="sku"`) {
		t.Fatalf("E1 workspace files missing SKU changes")
	}
	sum := ul.SessionSummary("e1-sess")
	if sum.ByStage[core.RoleMain].Calls == 0 || sum.ByStage[core.RoleJudge].Calls == 0 {
		t.Fatalf("E1 ledger missing role breakdown: %+v", sum.ByStage)
	}
	t.Logf("E1 PASS | entry=runIterativeTask(loop+check+judge) | perm=workspace | models=flash-main+strong-judge(high) | budget=$2.00 | cost=$%.6f (known=%d, unknown=%d) | fp=%s | verify=%s | reason=%s | simulated=true",
		sum.ActualCostUSD, sum.Calls-sum.UnknownUsageCalls, sum.UnknownUsageCalls, cp.WorkspaceFingerprint, res.VerifyStatus, res.Reason)
}

// TestV113E_E2_ContextCompactionPreservesConstraints 验收 E2 上下文压缩：
// 16K 窗口 + Summarizer 独立角色触发 ForceCompact → 下一轮请求携带 <task_evidence>，
// 完整保留原始需求、兼容约束、修改过的文件与测试报错日志，且不重复已完成的编辑操作。
func TestV113E_E2_ContextCompactionPreservesConstraints(t *testing.T) {
	ws := v113eCreateProductCRUDRepo(t)
	snapDir := t.TempDir()
	ul := core.NewUsageLedger()
	ct := &core.CostTracker{Budget: 2.0}

	mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
		"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
			switch call {
			case 1:
				return v113eMockReply{
					ToolCalls: []v113eSSEToolCall{
						{ID: "e2-edit", Name: "Edit", Args: v113eEditArgs(t, "store.go",
							"\tCategory   string `json:\"category\"`\n}",
							"\tCategory   string `json:\"category\"`\n\tSKU        string `json:\"sku,omitempty\"`\n}")},
					},
					UsageIn: 900, UsageOut: 120,
				}
			case 2:
				return v113eMockReply{
					Text:    "已添加 SKU 字段；约束要求保留旧 JSON 兼容和分页接口不变。" + strings.Repeat(" 细节日志", 400),
					UsageIn: 1400, UsageOut: 600,
				}
			default:
				return v113eMockReply{
					Text:    "已基于压缩后证据继续完成，无需重复修改 store.go。",
					UsageIn: 800, UsageOut: 50,
				}
			}
		},
		"summarizer-role": func(call int, req v113eSSERequest) v113eMockReply {
			return v113eMockReply{
				Text:    "摘要：已修改 store.go 增加 SKU 字段，需继续补校验测试。",
				UsageIn: 700, UsageOut: 120,
			}
		},
	})

	bundle, _ := v113eBuildWorkspace(t, ws, snapDir, "e2", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeDefault, ct, ul, nil)
	sumModel := mock.model("summarizer-role")
	sess := core.NewSession(core.LoopConfig{
		Model:         mock.model("flash-main"),
		Tools:         bundle.Runner,
		ContextBudget: 16000,
		WorkspaceRoot: ws,
		UsageLedger:   ul,
		Cost:          ct,
		PricingFor:    v113ePricing,
		SessionID:     "e2-sess",
		SummarizerFor: func() *core.Summarizer {
			return &core.Summarizer{Model: sumModel, MaxTokens: 512}
		},
	})

	r1 := sess.Run(context.Background(), "为商品 CRUD 增加 SKU 字段\n约束：必须兼容旧 JSON 数据\n约束：保持分页接口不变")
	if r1.Reason != "completed" {
		t.Fatalf("E2 turn 1 failed: %+v", r1)
	}
	// 追加一轮较长背景说明，确保历史超过 minUsefulBudget(4000) 后触发真实 Summarizer 摘要压缩
	rPad := sess.Run(context.Background(), "请记录以下背景规范并等待测试：\n"+strings.Repeat("兼容旧数据字段与分页参数不得破坏既有调用方。", 350))
	if rPad.Reason != "completed" {
		t.Fatalf("E2 pad turn failed: %+v", rPad)
	}
	// 注入一条测试失败日志进证据账本，验证压缩后仍可追溯
	sess.Ledger().RecordValidation(core.ValidationEvidence{
		Command: "go test ./...", CWD: ws, ExitCode: 1, Passed: false, ExplicitCheck: true,
		Summary: "FAIL TestSKUValidation: want error got nil",
	}, "FAIL TestSKUValidation: want error got nil")

	cr := sess.ForceCompact(context.Background())
	if cr.After < 0 || !cr.Changed {
		t.Fatalf("E2 ForceCompact unexpected result: %+v", cr)
	}

	r2 := sess.Run(context.Background(), "继续完成剩余测试，不要重复修改已完成文件")
	if r2.Reason != "completed" {
		t.Fatalf("E2 turn 2 failed: %+v", r2)
	}
	reqs := mock.requests()
	lastMainBody := ""
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].Model == "flash-main" {
			lastMainBody = reqs[i].RawBody
			break
		}
	}
	for _, want := range []string{"task_evidence", "兼容旧 JSON", "store.go", "TestSKUValidation"} {
		if !strings.Contains(lastMainBody, want) {
			t.Fatalf("E2 compacted request missing %q:\n%s", want, lastMainBody)
		}
	}
	sum := ul.SessionSummary("e2-sess")
	if sum.ByStage[core.RoleSummarizer].Calls == 0 {
		t.Fatalf("E2 summarizer usage missing in ledger: %+v", sum.ByStage)
	}
	t.Logf("E2 PASS | entry=Session.Run+ForceCompact | budget=16K/$2.00 | before=%d after=%d summarized=%v | summarizer_calls=%d | cost=$%.6f | evidence_preserved=true | simulated=true",
		cr.Before, cr.After, cr.Summarized, sum.ByStage[core.RoleSummarizer].Calls, sum.ActualCostUSD)
}

// TestV113E_E3_RealCancellationAcrossStages 验收 E3 真实取消：
// 覆盖流式输出中、程序化 check 执行中、Judge 审稿中三个阶段的取消传播。
func TestV113E_E3_RealCancellationAcrossStages(t *testing.T) {
	t.Run("during_stream", func(t *testing.T) {
		ws := v113eCreateProductCRUDRepo(t)
		blockCh := make(chan struct{})
		defer close(blockCh)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
			"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
				return v113eMockReply{
					Text:            "partial stream content before cancel",
					BlockAfterFirst: true,
					BlockCh:         blockCh,
					OnArrive: func() {
						go func() {
							time.Sleep(150 * time.Millisecond)
							cancel()
						}()
					},
				}
			},
		})
		sess := core.NewSession(core.LoopConfig{Model: mock.model("flash-main"), Tools: noopRunner{}, WorkspaceRoot: ws})
		start := time.Now()
		res := sess.Run(ctx, "stream long answer")
		elapsed := time.Since(start)
		if res.Reason != "canceled" || !strings.Contains(res.Final, "partial stream content") || mock.callCount("flash-main") != 1 {
			t.Fatalf("E3 during_stream failed: res=%+v calls=%d elapsed=%s", res, mock.callCount("flash-main"), elapsed)
		}
		t.Logf("E3.during_stream PASS | reason=%s | elapsed=%s | calls=%d | partial_preserved=true | simulated=true", res.Reason, elapsed, mock.callCount("flash-main"))
	})

	t.Run("during_check", func(t *testing.T) {
		ws := v113eCreateProductCRUDRepo(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
			"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
				return v113eMockReply{Text: "draft done", UsageIn: 100, UsageOut: 20}
			},
			"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
				return v113eMockReply{Text: "<loop_review>\nverdict: PASS\n</loop_review>", UsageIn: 100, UsageOut: 20}
			},
		})
		bundle, _ := v113eBuildWorkspace(t, ws, t.TempDir(), "e3-chk", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop, nil, nil, nil)
		sess := core.NewSession(core.LoopConfig{
			Model: mock.model("flash-main"), JudgeModel: mock.model("strong-judge"), Tools: bundle.Runner, WorkspaceRoot: ws,
		})
		sleepCmd := "sleep 10"
		if runtime.GOOS == "windows" {
			sleepCmd = "Start-Sleep -Seconds 10"
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		res, _ := sess.RunLoopRefine(ctx, "check cancel", core.LoopRefineConfig{
			MaxRounds: 2,
			Check:     &core.CheckSpec{Command: sleepCmd, CWD: ws, Timeout: 15 * time.Second},
		})
		elapsed := time.Since(start)
		if res.Reason != "canceled" || res.VerifyStatus != core.VerifyUnknown || mock.callCount("strong-judge") != 0 || elapsed > 5*time.Second {
			t.Fatalf("E3 during_check failed: res=%+v judgeCalls=%d elapsed=%s", res, mock.callCount("strong-judge"), elapsed)
		}
		t.Logf("E3.during_check PASS | reason=%s | verify=%s | elapsed=%s | judgeCalls=0 | simulated=true", res.Reason, res.VerifyStatus, elapsed)
	})

	t.Run("during_judge", func(t *testing.T) {
		ws := v113eCreateProductCRUDRepo(t)
		blockCh := make(chan struct{})
		defer close(blockCh)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
			"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
				return v113eMockReply{Text: "round 1 best candidate", UsageIn: 100, UsageOut: 20}
			},
			"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
				return v113eMockReply{
					Text:            "<loop_review>\n",
					BlockAfterFirst: true,
					BlockCh:         blockCh,
					OnArrive: func() {
						go func() {
							time.Sleep(150 * time.Millisecond)
							cancel()
						}()
					},
				}
			},
		})
		sess := core.NewSession(core.LoopConfig{
			Model: mock.model("flash-main"), JudgeModel: mock.model("strong-judge"), Tools: noopRunner{}, WorkspaceRoot: ws,
		})
		res, refined := sess.RunLoopRefine(ctx, "judge cancel", core.LoopRefineConfig{MaxRounds: 2})
		if res.Reason != "canceled" || res.VerifyStatus != core.VerifyUnknown || res.Final != "round 1 best candidate" || refined != 0 || mock.callCount("flash-main") != 1 {
			t.Fatalf("E3 during_judge failed: res=%+v refined=%d mainCalls=%d", res, refined, mock.callCount("flash-main"))
		}
		t.Logf("E3.during_judge PASS | reason=%s | verify=%s | mainCalls=1 | candidate_preserved=true | simulated=true", res.Reason, res.VerifyStatus)
	})
}

// TestV113E_E4_CheckRefuseAndStopAcrossEntrypoints 验收 E4 复现拒停：
// Web 真实入口（/api/send + /api/approve choice=stop）下，需批准的 check 命令被拒停 →
// aborted / UNKNOWN，后续零主模型续跑、零 check 执行、零 Judge 调用。
func TestV113E_E4_CheckRefuseAndStopAcrossEntrypoints(t *testing.T) {
	ws := v113eCreateProductCRUDRepo(t)
	var judgeCalls atomic.Int32
	mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
		"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
			return v113eMockReply{Text: "e4 draft", UsageIn: 80, UsageOut: 15}
		},
		"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
			judgeCalls.Add(1)
			return v113eMockReply{Text: "<loop_review>\nverdict: PASS\n</loop_review>"}
		},
	})
	live := &liveSession{
		mode:          "loop",
		boundary:      "workspace",
		loopMaxRounds: 2,
		loopCheckCmd:  "git push origin main",
		wsRoot:        ws,
		usageLedger:   core.NewUsageLedger(),
	}
	h := newWebHost(live)
	h.baseCtx = context.Background()
	bundle, _ := v113eBuildWorkspace(t, ws, t.TempDir(), "e4", h, perm.ModeLoop, nil, live.usageLedger, nil)
	live.sess = core.NewSession(core.LoopConfig{
		Model: mock.model("flash-main"), JudgeModel: mock.model("strong-judge"),
		Tools: bundle.Runner, WorkspaceRoot: ws, OnEvent: h.eventSink,
	})

	client := &webClient{ch: make(chan []byte, 64), done: make(chan struct{})}
	h.mu.Lock()
	h.clients[client] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, client)
		h.mu.Unlock()
	}()

	rec := doWebJSON(t, h.handler(), http.MethodPost, "/api/send", map[string]string{"text": "publish product crud"})
	if rec.Code != http.StatusOK {
		t.Fatalf("E4 POST /api/send failed: %d %s", rec.Code, rec.Body.String())
	}

	var doneData map[string]any
	sawLoopAborted := false
	timeout := time.After(5 * time.Second)
	for doneData == nil {
		select {
		case raw := <-client.ch:
			var ev struct {
				Type string         `json:"type"`
				Data map[string]any `json:"data"`
			}
			if err := json.Unmarshal(raw, &ev); err != nil {
				t.Fatal(err)
			}
			switch ev.Type {
			case "approval":
				id, _ := ev.Data["id"].(string)
				resp := doWebJSON(t, h.handler(), http.MethodPost, "/api/approve", map[string]string{"id": id, "choice": "stop"})
				if resp.Code != http.StatusOK {
					t.Fatalf("E4 POST /api/approve failed: %d", resp.Code)
				}
			case "loop":
				if ev.Data["phase"] == "aborted" {
					sawLoopAborted = true
				}
			case "done":
				doneData = ev.Data
			}
		case <-timeout:
			t.Fatal("E4 timed out waiting for aborted done event")
		}
	}
	if doneData["reason"] != "aborted" || doneData["verifyStatus"] != string(core.VerifyUnknown) || !sawLoopAborted {
		t.Fatalf("E4 unexpected done=%+v sawLoopAborted=%v", doneData, sawLoopAborted)
	}
	if mock.callCount("flash-main") != 1 || judgeCalls.Load() != 0 {
		t.Fatalf("E4 must not continue after stop: main=%d judge=%d", mock.callCount("flash-main"), judgeCalls.Load())
	}
	t.Logf("E4 PASS | entry=Web(/api/send+/api/approve:stop) | reason=%v | verify=%v | mainCalls=1 | judgeCalls=0 | simulated=true",
		doneData["reason"], doneData["verifyStatus"])
}

// TestV113E_E5_CheckFailThenRepairMatchesFinalVersion 验收 E5 验证失败 → 自动打磨修复 → 复跑通过：
// 第 1 轮写入有缺陷校验触发真实 go test FAIL → 失败日志进入第 2 轮修复 → 复跑 PASS 且与最终磁盘指纹一致，旧 FAIL 标 STALE。
func TestV113E_E5_CheckFailThenRepairMatchesFinalVersion(t *testing.T) {
	ws := v113eCreateProductCRUDRepo(t)
	ul := core.NewUsageLedger()
	ct := &core.CostTracker{Budget: 2.0}
	var sawFailInRound2 bool
	mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
		"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
			switch call {
			case 1:
				// 故意引入编译/逻辑错误（返回未定义变量引起真实 go test 失败）
				return v113eMockReply{
					ToolCalls: []v113eSSEToolCall{
						{ID: "e5-bug", Name: "Edit", Args: v113eEditArgs(t, "store.go",
							"\tif p.Name == \"\" {",
							"\tif p.Name == \"\" || p.MissingField == \"\" {")},
					},
					UsageIn: 400, UsageOut: 80,
				}
			case 2:
				return v113eMockReply{Text: "round 1 wrote change", UsageIn: 500, UsageOut: 40}
			case 3:
				if strings.Contains(req.RawBody, "MissingField") || strings.Contains(req.RawBody, "FAIL") || strings.Contains(req.RawBody, "undefined") {
					sawFailInRound2 = true
				}
				// 修复 bug
				return v113eMockReply{
					ToolCalls: []v113eSSEToolCall{
						{ID: "e5-fix", Name: "Edit", Args: v113eEditArgs(t, "store.go",
							"\tif p.Name == \"\" || p.MissingField == \"\" {",
							"\tif p.Name == \"\" {")},
					},
					UsageIn: 600, UsageOut: 80,
				}
			default:
				return v113eMockReply{Text: "round 2 fixed compile error", UsageIn: 700, UsageOut: 40}
			}
		},
		"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
			return v113eMockReply{
				Text:    "<loop_review>\nverdict: PASS\nsummary: 修复后真实 go test 全绿\ncriteria:\n- R1: PASS\n</loop_review>",
				UsageIn: 300, UsageOut: 30,
			}
		},
	})
	bundle, _ := v113eBuildWorkspace(t, ws, t.TempDir(), "e5", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop, ct, ul, nil)
	sess := core.NewSession(core.LoopConfig{
		Model: mock.model("flash-main"), JudgeModel: mock.model("strong-judge"),
		Tools: bundle.Runner, WorkspaceRoot: ws, UsageLedger: ul, Cost: ct, PricingFor: v113ePricing,
		SessionID: "e5-sess",
	})
	res, cp, err := runIterativeTask(context.Background(), sess, iterativeTaskOptions{
		TaskID: "e5-fail-repair", SessionID: "e5-sess", Mode: "loop", Boundary: "workspace",
		UserPrompt: "更新 store.go 校验并确保 go test ./... 通过",
		Check:      &core.CheckSpec{Command: "go test ./...", CWD: ws},
		MaxRounds:  2, WorkspaceRoot: ws, CheckpointPath: filepath.Join(t.TempDir(), "e5.cp.json"),
	})
	if err != nil || res.VerifyStatus != core.VerifyPass || !sawFailInRound2 {
		t.Fatalf("E5 failed: err=%v verify=%q reason=%q sawFail=%v", err, res.VerifyStatus, res.Reason, sawFailInRound2)
	}
	diskFP := core.SnapshotWorkspace(ws).Fingerprint
	if cp.WorkspaceFingerprint != diskFP {
		t.Fatalf("E5 final checkpoint fp %s != disk fp %s", cp.WorkspaceFingerprint, diskFP)
	}
	vals := sess.Ledger().Snapshot().Validations
	if len(vals) < 2 || vals[0].Passed || !vals[len(vals)-1].Passed {
		t.Fatalf("E5 expected FAIL then PASS validations, got %+v", vals)
	}
	if sess.Ledger().ValidationFreshness(vals[0]) != "STALE" || sess.Ledger().ValidationFreshness(vals[len(vals)-1]) != "CURRENT" {
		t.Fatalf("E5 freshness mismatch: first=%s last=%s",
			sess.Ledger().ValidationFreshness(vals[0]), sess.Ledger().ValidationFreshness(vals[len(vals)-1]))
	}
	t.Logf("E5 PASS | entry=runIterativeTask(loop+check) | fail_then_fix=true | fp=%s | verify=%s | cost=$%.6f | simulated=true",
		diskFP, res.VerifyStatus, ul.SessionSummary("e5-sess").ActualCostUSD)
}

// TestV113E_E6_FourStageInterruptAndRealEntrypointResume 验收 E6 四阶段中断恢复：
// awaiting_model / writing_files(半完成与完成) / running_check / judging 四个阶段中断 →
// 模拟重启 → Web / TUI / CLI 正式恢复入口校验漂移、确认半完成操作、不重复已完成写步骤、保留预算与目标并收敛 PASS。
func TestV113E_E6_FourStageInterruptAndRealEntrypointResume(t *testing.T) {
	home := t.TempDir()
	ws := v113eCreateProductCRUDRepo(t)
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatal(err)
	}
	w, err := st.NewSession(ws, "flash-main")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	cpPath := checkpointFilePath(st.Dir, w.ID())

	// 1) awaiting_model 阶段中断（零写入）→ 恢复成功
	ctxA, cancelA := context.WithCancel(context.Background())
	sA := core.NewSession(core.LoopConfig{Model: &scriptedCoreModel{texts: []string{"draft"}}, Tools: noopRunner{}, WorkspaceRoot: ws})
	_, cpA, err := runIterativeTask(ctxA, sA, iterativeTaskOptions{
		TaskID: "e6-await", SessionID: w.ID(), Mode: "loop", UserPrompt: "update store", MaxRounds: 2,
		WorkspaceRoot: ws, CheckpointPath: cpPath,
		OnStagePersist: func(stage core.TaskStage, cp core.DurableCheckpoint) {
			if stage == core.StageAwaitingModel {
				cancelA()
			}
		},
	})
	if err != nil || cpA.Stage != core.StageInterrupted {
		t.Fatalf("E6 awaiting_model interrupt unexpected: err=%v stage=%s", err, cpA.Stage)
	}

	// 2) writing_files 半完成中断 → 无 confirmPartial 必须拦截 PartialExecutionError
	target := filepath.Join(ws, "store.go")
	origStore, _ := os.ReadFile(target)
	ctxP, cancelP := context.WithCancel(context.Background())
	partialRunner := &inlineToolRunner{
		specs: []core.ToolSpec{{Name: "Edit"}},
		exec: func(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool) {
			_ = os.WriteFile(target, append(origStore, []byte("// partial edit\n")...), 0o644)
			cancelP()
			return core.ToolOutcome{Content: "edited", Summary: "Edit 完成"}, true
		},
	}
	mP := &multiStepCoreModel{steps: [][]core.ModelDelta{
		{{ToolIndex: 0, ToolID: "p1", ToolName: "Edit", ToolArgs: `{"path":"store.go"}`}, {Stop: "tool_calls"}},
	}}
	sP := core.NewSession(core.LoopConfig{Model: mP, Tools: partialRunner, WorkspaceRoot: ws})
	_, cpP, _ := runIterativeTask(ctxP, sP, iterativeTaskOptions{
		TaskID: "e6-partial", SessionID: w.ID(), Mode: "loop", UserPrompt: "partial edit", MaxRounds: 2,
		WorkspaceRoot: ws, CheckpointPath: cpPath,
	})
	if len(cpP.PartialMutations) == 0 {
		t.Fatalf("E6 partial write must record PartialMutations")
	}
	loadedP, _ := core.LoadCheckpoint(cpPath)
	_, _, blockErr := runIterativeTask(context.Background(), sP, iterativeTaskOptions{
		WorkspaceRoot: ws, CheckpointPath: cpPath, ResumeFrom: &loadedP,
	})
	var peErr *core.PartialExecutionError
	if !errors.As(blockErr, &peErr) {
		t.Fatalf("E6 expected PartialExecutionError without confirm, got %v", blockErr)
	}
	// 还原 store.go
	_ = os.WriteFile(target, origStore, 0o644)

	// 3) running_check 中断 → Web GET/POST 漂移拦截(409) → 恢复后跳过已完成写入直达 PASS
	writeCalls := 0
	mockDisk := &inlineToolRunner{
		specs: []core.ToolSpec{{Name: "Edit"}, {Name: "Bash"}},
		exec: func(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool) {
			if name == "Edit" {
				writeCalls++
				_ = os.WriteFile(target, bytes.Replace(origStore, []byte("Category   string"), []byte("Category   string\n\t// e6-done"), 1), 0o644)
				return core.ToolOutcome{Content: "edited", Summary: "Edit 完成"}, true
			}
			return core.ToolOutcome{Content: "PASS", Executed: true, ExitCode: 0, HasExitCode: true, CWD: ws, Status: core.ToolStatusOK}, true
		},
	}
	ctxC, cancelC := context.WithCancel(context.Background())
	mC := &multiStepCoreModel{steps: [][]core.ModelDelta{
		{{ToolIndex: 0, ToolID: "w1", ToolName: "Edit", ToolArgs: `{"path":"store.go"}`}, {Stop: "tool_calls"}},
		{{Text: "e6 draft done"}, {HasUsage: true, UsageIn: 5000, UsageOut: 1000}, {Stop: "stop"}},
	}}
	sC := core.NewSession(core.LoopConfig{
		Model: mC, Tools: mockDisk, WorkspaceRoot: ws,
		Cost: &core.CostTracker{InputPerMillion: 2.0, OutputPerMillion: 5.0, Budget: 1.5},
	})
	_, cpC, _ := runIterativeTask(ctxC, sC, iterativeTaskOptions{
		TaskID: "e6-web-check", SessionID: w.ID(), Mode: "loop", Objective: "add comment",
		UserPrompt: "add e6 comment", Check: &core.CheckSpec{Command: "go test ./...", CWD: ws},
		MaxRounds: 2, WorkspaceRoot: ws, CheckpointPath: cpPath,
		OnStagePersist: func(stage core.TaskStage, cp core.DurableCheckpoint) {
			if stage == core.StageRunningCheck {
				cancelC()
			}
		},
	})
	if cpC.Stage != core.StageInterrupted || writeCalls != 1 {
		t.Fatalf("E6 running_check interrupt failed: stage=%s writes=%d", cpC.Stage, writeCalls)
	}
	savedGood, _ := os.ReadFile(target)

	// 4) judging 阶段中断 → TUI /resume-task --status 检视 & CLI findCheckpointFile/inspectCheckpoint 预检
	loadedC, _ := core.LoadCheckpoint(cpPath)
	ctxJ, cancelJ := context.WithCancel(context.Background())
	sJ := core.NewSession(core.LoopConfig{
		Model: &scriptedCoreModel{texts: []string{"unused"}}, Tools: mockDisk, WorkspaceRoot: ws,
		Cost: &core.CostTracker{InputPerMillion: 2.0, OutputPerMillion: 5.0, Budget: 1.5},
	})
	_, cpJ, _ := runIterativeTask(ctxJ, sJ, iterativeTaskOptions{
		WorkspaceRoot: ws, CheckpointPath: cpPath, ResumeFrom: &loadedC,
		Check: &core.CheckSpec{Command: "go test ./...", CWD: ws},
		OnStagePersist: func(stage core.TaskStage, cp core.DurableCheckpoint) {
			if stage == core.StageJudging {
				cancelJ()
			}
		},
	})
	if cpJ.Stage != core.StageInterrupted || writeCalls != 1 {
		t.Fatalf("E6 judging interrupt failed: stage=%s writes=%d", cpJ.Stage, writeCalls)
	}

	// CLI 检查点查找与预检
	foundPath, fErr := findCheckpointFile(st.Dir, "")
	if fErr != nil || foundPath != cpPath {
		t.Fatalf("E6 CLI findCheckpointFile mismatch: path=%s err=%v", foundPath, fErr)
	}
	stInspect, iErr := inspectCheckpoint(foundPath, ws)
	if iErr != nil || !stInspect.CanAutoResume || stInspect.Checkpoint.BudgetUSD != 1.5 {
		t.Fatalf("E6 CLI inspectCheckpoint unexpected: st=%+v err=%v", stInspect, iErr)
	}

	// 外部篡改 → Web 409 拦截
	_ = os.WriteFile(target, append(savedGood, []byte("// external drift\n")...), 0o644)
	reLive := &liveSession{
		sess: core.NewSession(core.LoopConfig{
			Model:      &scriptedCoreModel{texts: []string{"should not rerun write"}},
			JudgeModel: &scriptedCoreModel{texts: []string{"<loop_review>\nverdict: PASS\nsummary: resumed ok\n</loop_review>"}},
			Tools:      mockDisk, WorkspaceRoot: ws,
			Cost: &core.CostTracker{InputPerMillion: 2.0, OutputPerMillion: 5.0, Budget: 1.5},
		}),
		store: st, writer: w, wsRoot: ws, mode: "loop", boundary: "workspace",
		usageLedger: core.NewUsageLedger(),
	}
	wh := newWebHost(reLive)
	if recDrift := doWebJSON(t, wh.handler(), http.MethodPost, "/api/checkpoint/resume", map[string]any{}); recDrift.Code != http.StatusConflict {
		t.Fatalf("E6 Web drift resume expected 409, got %d", recDrift.Code)
	}

	// 恢复文件 → Web POST /api/checkpoint/resume 成功且 writeCalls 仍为 1
	_ = os.WriteFile(target, savedGood, 0o644)
	recOK := doWebJSON(t, wh.handler(), http.MethodPost, "/api/checkpoint/resume", map[string]any{})
	if recOK.Code != http.StatusOK || writeCalls != 1 {
		t.Fatalf("E6 Web resume failed: code=%d body=%s writes=%d", recOK.Code, recOK.Body.String(), writeCalls)
	}

	// TUI /resume-task --status 检视最终状态
	var tuiOut bytes.Buffer
	repl := tui.New(reLive, "")
	repl.SetIO(strings.NewReader("/resume-task --status\n"), &tuiOut)
	if err := repl.Loop(context.Background()); err != nil || !strings.Contains(tuiOut.String(), "e6-web-check") {
		t.Fatalf("E6 TUI /resume-task --status failed: err=%v out=%s", err, tuiOut.String())
	}
	t.Logf("E6 PASS | stages=awaiting_model/writing_files(partial+complete)/running_check/judging | entries=CLI+TUI+Web | writeCalls=%d | drift_409=true | budget_preserved=$%.2f | simulated=true",
		writeCalls, stInspect.Checkpoint.BudgetUSD)
}

// TestV113E_E7_MultiRoleCostControlAndUnknownUsage 验收 E7 成本控制：
// main + explore 子代理 + summarizer + 高价 judge 四角色共享同一个 CostTracker 与 UsageLedger；
// 预算超限后零新请求；未知费率/未知用量分别统计，UnknownBudgetStrict 下立即阻断。
func TestV113E_E7_MultiRoleCostControlAndUnknownUsage(t *testing.T) {
	ws := v113eCreateProductCRUDRepo(t)
	ul := core.NewUsageLedger()
	ct := &core.CostTracker{Budget: 0.008, UnknownPolicy: core.UnknownBudgetWarn}

	mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
		"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
			if call == 1 {
				return v113eMockReply{
					ToolCalls: []v113eSSEToolCall{
						{ID: "t1", Name: "Task", Args: `{"task":"find store.go"}`},
					},
					UsageIn: 200, UsageOut: 50,
				}
			}
			return v113eMockReply{Text: "draft ready", UsageIn: 300, UsageOut: 100}
		},
		"explore-sub": func(call int, req v113eSSERequest) v113eMockReply {
			return v113eMockReply{Text: "found store.go", UsageIn: 500, UsageOut: 100}
		},
		"summarizer-role": func(call int, req v113eSSERequest) v113eMockReply {
			return v113eMockReply{Text: "summary ok", UsageIn: 400, UsageOut: 50}
		},
		"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
			// 单次 Judge 输入 1000 token @ $10/M = $0.010 > 预算 $0.008 → 立刻停止不得再调 main！
			return v113eMockReply{
				Text:    "<loop_review>\nverdict: REVISE\nissues:\n- refine me\n</loop_review>",
				UsageIn: 1000, UsageOut: 0,
			}
		},
		"unknown-model": func(call int, req v113eSSERequest) v113eMockReply {
			return v113eMockReply{Text: "unpriced reply", OmitUsage: true}
		},
	})

	bundle, _ := v113eBuildWorkspace(t, ws, t.TempDir(), "e7", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop, ct, ul, mock.model("explore-sub"))
	sumM := mock.model("summarizer-role")
	sess := core.NewSession(core.LoopConfig{
		Model: mock.model("flash-main"), JudgeModel: mock.model("strong-judge"),
		Tools: bundle.Runner, WorkspaceRoot: ws, UsageLedger: ul, Cost: ct, PricingFor: v113ePricing,
		SessionID: "e7-sess",
		SummarizerFor: func() *core.Summarizer {
			return &core.Summarizer{Model: sumM, MaxTokens: 256}
		},
	})
	_ = sess.ForceCompact(context.Background())
	res, _ := sess.RunLoopRefine(context.Background(), "review crud", core.LoopRefineConfig{MaxRounds: 2})
	if res.Reason != "budget-exceeded" {
		t.Fatalf("E7 expected budget-exceeded after expensive judge, got %q", res.Reason)
	}
	if mock.callCount("flash-main") != 2 {
		t.Fatalf("E7 must NOT invoke main again after budget exceeded; mainCalls=%d", mock.callCount("flash-main"))
	}
	sum := ul.TaskSummary("e7-sess")
	if math.Abs(sum.ActualCostUSD-ct.Cost()) > 1e-9 {
		t.Fatalf("E7 ledger/tracker mismatch: ledger=%.9f tracker=%.9f", sum.ActualCostUSD, ct.Cost())
	}

	// 验证未知费率 + 缺失用量在 UnknownBudgetStrict 下立刻阻断下一次请求
	ctStrict := &core.CostTracker{Budget: 1.0, UnknownPolicy: core.UnknownBudgetStrict}
	ulStrict := core.NewUsageLedger()
	sStrict := core.NewSession(core.LoopConfig{
		Model: mock.model("unknown-model"), Tools: noopRunner{}, UsageLedger: ulStrict, Cost: ctStrict, PricingFor: v113ePricing,
	})
	rS1 := sStrict.Run(context.Background(), "first unknown call")
	if rS1.Reason != "completed" || !ctStrict.BudgetUncertain() {
		t.Fatalf("E7 strict first call unexpected: reason=%q uncertain=%v", rS1.Reason, ctStrict.BudgetUncertain())
	}
	rS2 := sStrict.Run(context.Background(), "second call must be blocked")
	if rS2.Reason != "budget-exceeded" || mock.callCount("unknown-model") != 1 {
		t.Fatalf("E7 strict mode must block second call: reason=%q calls=%d", rS2.Reason, mock.callCount("unknown-model"))
	}
	uSum := ulStrict.TaskSummary("")
	if uSum.UnknownUsageCalls == 0 || uSum.UnknownCostCalls == 0 {
		t.Fatalf("E7 unknown usage/cost counts missing: %+v", uSum)
	}
	t.Logf("E7 PASS | budget=$0.008 | ledger=$%.6f == tracker=$%.6f | mainCalls=2(no post-limit) | strict_unknown_blocked=true | unknownUsage=%d unknownCost=%d | simulated=true",
		sum.ActualCostUSD, ct.Cost(), uSum.UnknownUsageCalls, uSum.UnknownCostCalls)
}

// TestV113E_E8_MultiSessionIsolationClearRestartAndTrash 验收 E8 会话隔离与账单生命周期：
// 双项目多会话切换、/clear、重启、回收站软删/恢复/彻底删除 → 证据/任务/会话展示隔离，
// 今日/月度 billing 保留且 CallID 去重零双计，零孤儿旁侧文件。
func TestV113E_E8_MultiSessionIsolationClearRestartAndTrash(t *testing.T) {
	home := t.TempDir()
	projA := v113eCreateProductCRUDRepo(t)
	projB := t.TempDir()
	stA := session.NewStore(home, projA)
	stB := session.NewStore(home, projB)
	if err := stA.Ensure(projA); err != nil {
		t.Fatal(err)
	}
	if err := stB.Ensure(projB); err != nil {
		t.Fatal(err)
	}
	pricing := core.ModelPricing{Known: true, InputPerMillion: 1.0, OutputPerMillion: 2.0}

	makeSessWith := func(ws string, recs []session.Record) *core.Session {
		ns := core.NewSession(core.LoopConfig{Model: &scriptedCoreModel{}, Tools: noopRunner{}, WorkspaceRoot: ws})
		restoreHistory(ns, recs)
		return ns
	}
	ul := core.NewUsageLedger()
	wA1, _ := stA.NewSession(projA, "m-a1")
	_ = wA1.Append(session.Record{T: "user", Text: "projA session1"})
	sA1 := makeSessWith(projA, nil)
	sA1.Ledger().CaptureUserPrompt("projA session1 SKU")
	_ = saveSessionEvidence(stA.Dir, wA1.ID(), sA1.Ledger())

	live := &liveSession{
		sess: sA1, store: stA, writer: wA1, wsRoot: projA, usageLedger: ul,
		loader: func(recs []session.Record) *core.Session { return makeSessWith(projA, recs) },
	}
	live.attachBillingHook(home)
	_ = ul.Record(core.UsageRecord{
		SessionID: wA1.ID(), TaskID: wA1.ID(), Stage: core.RoleMain, Model: "m-a1",
		InputTokens: 1_000_000, UsageStatus: core.UsageKnown, RecordedAt: time.Now(),
	}, pricing)
	live.persistUsageLedger()
	_ = os.WriteFile(checkpointFilePath(stA.Dir, wA1.ID()), []byte(`{"task_id":"a1"}`), 0o600)
	_ = wA1.Close()

	// 会话 A2（同一项目，独立证据与费用 $2）
	wA2, _ := stA.NewSession(projA, "m-a2")
	_ = wA2.Append(session.Record{T: "user", Text: "projA session2"})
	live.SetWriter(wA2)
	live.usageLedger.Reset()
	sA2 := makeSessWith(projA, nil)
	sA2.Ledger().CaptureUserPrompt("projA session2 refund")
	_ = saveSessionEvidence(stA.Dir, wA2.ID(), sA2.Ledger())
	_ = ul.Record(core.UsageRecord{
		SessionID: wA2.ID(), TaskID: wA2.ID(), Stage: core.RoleMain, Model: "m-a2",
		InputTokens: 2_000_000, UsageStatus: core.UsageKnown, RecordedAt: time.Now(),
	}, pricing)
	live.persistUsageLedger()
	_ = wA2.Close()

	// 项目 B 会话 B1（独立项目费用 $0.5）
	wB1, _ := stB.NewSession(projB, "m-b1")
	_ = wB1.Append(session.Record{T: "user", Text: "projB session1"})
	liveB := &liveSession{sess: makeSessWith(projB, nil), store: stB, writer: wB1, wsRoot: projB, usageLedger: core.NewUsageLedger()}
	liveB.attachBillingHook(home)
	_ = liveB.usageLedger.Record(core.UsageRecord{
		SessionID: wB1.ID(), TaskID: wB1.ID(), Stage: core.RoleMain, Model: "m-b1",
		InputTokens: 500_000, UsageStatus: core.UsageKnown, RecordedAt: time.Now(),
	}, pricing)
	liveB.persistUsageLedger()
	_ = wB1.Close()

	// 切回 A1 并 /clear：A1 展示与证据归零，但不影响 A2 与 B1，也不撤销 billing $3.50
	eA1, _ := stA.FindByPrefix(wA1.ID())
	wA1Re, _ := stA.OpenSession(*eA1)
	live.SetWriter(wA1Re)
	live.loadUsageLedgerFor(stA.Dir, wA1.ID())
	if err := live.ClearSession(); err != nil {
		t.Fatalf("E8 ClearSession A1 failed: %v", err)
	}
	if live.UsageSummary().ActualCostUSD != 0 {
		t.Fatalf("E8 cleared A1 display must be 0")
	}
	_ = wA1Re.Close()

	// 重启并切回 A2 验证证据隔离
	re := &liveSession{
		sess: makeSessWith(projA, nil), store: stA, wsRoot: projA, usageLedger: core.NewUsageLedger(),
		loader: func(recs []session.Record) *core.Session { return makeSessWith(projA, recs) },
	}
	re.attachBillingHook(home)
	if err := re.Resume(wA2.ID()); err != nil {
		t.Fatalf("E8 Resume A2 failed: %v", err)
	}
	if !strings.Contains(re.sess.Ledger().Snapshot().Spec.OriginalPrompt, "refund") {
		t.Fatalf("E8 A2 evidence mismatch after restart")
	}
	// 关闭后软删 A2 → 恢复 → 彻底删除，验证旁侧零孤儿
	re.mu.Lock()
	if re.writer != nil {
		_ = re.writer.Close()
		re.writer = nil
	}
	re.mu.Unlock()
	if _, err := stA.DeleteSessions([]string{wA2.ID()}); err != nil {
		t.Fatal(err)
	}
	if _, err := stA.RestoreTrash([]string{wA2.ID()}); err != nil {
		t.Fatal(err)
	}
	if _, err := stA.DeleteSessions([]string{wA2.ID()}); err != nil {
		t.Fatal(err)
	}
	if _, err := stA.PurgeTrash([]string{wA2.ID()}); err != nil {
		t.Fatal(err)
	}
	for _, sc := range []string{".evidence.json", ".usage.json", ".checkpoint.json"} {
		if _, err := os.Stat(filepath.Join(stA.Dir, "sessions", wA2.ID()+sc)); !os.IsNotExist(err) {
			t.Fatalf("E8 orphan session sidecar: %s%s", wA2.ID(), sc)
		}
		if _, err := os.Stat(filepath.Join(stA.Dir, "trash", wA2.ID()+sc)); !os.IsNotExist(err) {
			t.Fatalf("E8 orphan trash sidecar: %s%s", wA2.ID(), sc)
		}
	}

	today, sessCnt, tErr := re.UsageSummaryByScopeWithErr(home, "today")
	if tErr != nil || sessCnt != 3 || math.Abs(today.ActualCostUSD-3.5) > 1e-9 {
		t.Fatalf("E8 today billing mismatch: sum=%+v sessions=%d err=%v", today, sessCnt, tErr)
	}
	month, mCnt, mErr := re.UsageSummaryByScopeWithErr(home, "month")
	if mErr != nil || mCnt != 3 || math.Abs(month.ActualCostUSD-3.5) > 1e-9 {
		t.Fatalf("E8 month billing mismatch: sum=%+v sessions=%d err=%v", month, mCnt, mErr)
	}
	t.Logf("E8 PASS | projects=2 | sessions=3 | today=$%.2f | month=$%.2f | cleared_display=0 | orphans=0 | simulated=true",
		today.ActualCostUSD, month.ActualCostUSD)
}

// TestV113E_E9_BestVersionRegressionProtection 验收 E9 最佳版本退化保护：
//  1. 第 2 轮打磨改坏 store.go 后中途取消：r.Final 保留第 1 轮文字答案并显式追加未回滚工作区告警，
//     VerifyStatus=UNKNOWN，且可通过真实 undo 恢复磁盘文件并使 go test ./... 重新全绿；
//  2. 第 2 轮打磨完成但引入回归（触达 maxRounds=2）：真实 go test ./... 捕获失败返回 VerifyFail（绝不报 PASS），
//     第 1 轮 PASS 标 STALE，且 undo 可恢复至第 1 轮可运行代码。
func TestV113E_E9_BestVersionRegressionProtection(t *testing.T) {
	t.Run("interrupt_mid_regression_warns_unreverted_workspace", func(t *testing.T) {
		ws := v113eCreateProductCRUDRepo(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		blockCh := make(chan struct{})
		defer close(blockCh)

		bundle, undo := v113eBuildWorkspace(t, ws, t.TempDir(), "e9-int", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop, nil, nil, nil)
		mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
			"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
				switch call {
				case 1:
					return v113eMockReply{
						ToolCalls: []v113eSSEToolCall{
							{ID: "r1-ok", Name: "Edit", Args: v113eEditArgs(t, "store.go",
								"\tCategory   string `json:\"category\"`\n}",
								"\tCategory   string `json:\"category\"`\n\tSKU        string `json:\"sku,omitempty\"`\n}")},
						},
						UsageIn: 200, UsageOut: 40,
					}
				case 2:
					return v113eMockReply{Text: "ROUND1_VALID_DRAFT", UsageIn: 300, UsageOut: 20}
				case 3:
					undo.BeginTurn() // 封存第 1 轮快照，使第 2 轮回归可单独 /undo
					bundle.Hook.ResetTurn()
					return v113eMockReply{
						ToolCalls: []v113eSSEToolCall{
							{ID: "r2-break", Name: "Edit", Args: v113eEditArgs(t, "store.go",
								"\tif p.Name == \"\" {",
								"\tif BROKEN_SYNTAX {")},
						},
						UsageIn: 300, UsageOut: 40,
					}
				default:
					return v113eMockReply{
						Text:            "partial broken round 2",
						BlockAfterFirst: true,
						BlockCh:         blockCh,
						OnArrive: func() {
							go func() {
								time.Sleep(100 * time.Millisecond)
								cancel()
							}()
						},
					}
				}
			},
			"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
				return v113eMockReply{
					Text:    "<loop_review>\nverdict: REVISE\nissues:\n- refactor validation helper\n</loop_review>",
					UsageIn: 200, UsageOut: 20,
				}
			},
		})
		sess := core.NewSession(core.LoopConfig{
			Model: mock.model("flash-main"), JudgeModel: mock.model("strong-judge"),
			Tools: bundle.Runner, WorkspaceRoot: ws,
		})
		res, cp, err := runIterativeTask(ctx, sess, iterativeTaskOptions{
			TaskID: "e9-int", Mode: "loop", UserPrompt: "add SKU safely",
			Check: &core.CheckSpec{Command: "go test ./...", CWD: ws}, MaxRounds: 2,
			WorkspaceRoot: ws, CheckpointPath: filepath.Join(t.TempDir(), "e9-int.cp.json"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Reason != "canceled" || res.VerifyStatus != core.VerifyUnknown {
			t.Fatalf("E9.1 expected canceled/UNKNOWN, got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		if !strings.Contains(res.Final, "ROUND1_VALID_DRAFT") || !strings.Contains(res.Final, "无自动代码检查点可回滚") {
			t.Fatalf("E9.1 expected round1 text fallback + unreverted workspace warning, got:\n%s", res.Final)
		}
		if len(cp.PartialMutations) == 0 {
			t.Fatalf("E9.1 expected PartialMutations recorded for round 2 edit")
		}
		if n, uErr := undo.Undo(1); uErr != nil || n == 0 {
			t.Fatalf("E9.1 undo failed: n=%d err=%v", n, uErr)
		}
		chk := core.ToolCheckRunner(bundle.Runner)(context.Background(), core.CheckSpec{Command: "go test ./...", CWD: ws})
		if !chk.Passed {
			t.Fatalf("E9.1 after undo, go test should pass again: %+v", chk)
		}
		t.Logf("E9.1 PASS | text_fallback=ROUND1_VALID_DRAFT | workspace_warning=true | partial_muts=%v | undo_restored_green=true | simulated=true", cp.PartialMutations)
	})

	t.Run("completed_regression_caught_by_check_and_undo_restores", func(t *testing.T) {
		ws := v113eCreateProductCRUDRepo(t)
		bundle, undo := v113eBuildWorkspace(t, ws, t.TempDir(), "e9-reg", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop, nil, nil, nil)
		var fpRound1 string
		mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
			"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
				switch call {
				case 1:
					return v113eMockReply{
						ToolCalls: []v113eSSEToolCall{
							{ID: "r1-ok", Name: "Edit", Args: v113eEditArgs(t, "store.go",
								"\tCategory   string `json:\"category\"`\n}",
								"\tCategory   string `json:\"category\"`\n\tSKU        string `json:\"sku,omitempty\"`\n}")},
						},
						UsageIn: 200, UsageOut: 40,
					}
				case 2:
					fpRound1 = core.SnapshotWorkspace(ws).Fingerprint
					return v113eMockReply{Text: "round 1 good", UsageIn: 300, UsageOut: 20}
				case 3:
					undo.BeginTurn()
					bundle.Hook.ResetTurn()
					return v113eMockReply{
						ToolCalls: []v113eSSEToolCall{
							{ID: "r2-reg", Name: "Edit", Args: v113eEditArgs(t, "store.go",
								"\tif p.Name == \"\" {",
								"\tif REGRESSION_ERROR {")},
						},
						UsageIn: 300, UsageOut: 40,
					}
				default:
					return v113eMockReply{Text: "round 2 introduced regression", UsageIn: 300, UsageOut: 20}
				}
			},
			"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
				return v113eMockReply{
					Text:    "<loop_review>\nverdict: REVISE\nissues:\n- refactor validation\n</loop_review>",
					UsageIn: 200, UsageOut: 20,
				}
			},
		})
		sess := core.NewSession(core.LoopConfig{
			Model: mock.model("flash-main"), JudgeModel: mock.model("strong-judge"),
			Tools: bundle.Runner, WorkspaceRoot: ws,
		})
		res, cp, err := runIterativeTask(context.Background(), sess, iterativeTaskOptions{
			TaskID: "e9-reg", Mode: "loop", UserPrompt: "add SKU",
			Check: &core.CheckSpec{Command: "go test ./...", CWD: ws}, MaxRounds: 2,
			WorkspaceRoot: ws, CheckpointPath: filepath.Join(t.TempDir(), "e9-reg.cp.json"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.VerifyStatus != core.VerifyFail {
			t.Fatalf("E9.2 expected VerifyFail on regression, got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		if cp.WorkspaceFingerprint == fpRound1 {
			t.Fatalf("E9.2 workspace fingerprint should reflect regression")
		}
		vals := sess.Ledger().Snapshot().Validations
		if len(vals) < 2 || !vals[0].Passed || sess.Ledger().ValidationFreshness(vals[0]) != "STALE" {
			t.Fatalf("E9.2 round 1 PASS should be STALE after regression: %+v", vals)
		}
		if n, uErr := undo.Undo(1); uErr != nil || n == 0 {
			t.Fatalf("E9.2 undo failed: n=%d err=%v", n, uErr)
		}
		if got := core.SnapshotWorkspace(ws).Fingerprint; got != fpRound1 {
			t.Fatalf("E9.2 undo did not restore fpRound1: got=%s want=%s", got, fpRound1)
		}
		chk := core.ToolCheckRunner(bundle.Runner)(context.Background(), core.CheckSpec{Command: "go test ./...", CWD: ws})
		if !chk.Passed {
			t.Fatalf("E9.2 after undo, go test should pass again: %+v", chk)
		}
		t.Logf("E9.2 PASS | regression_caught=VerifyFail | fp_r1=%s | fp_r2=%s | old_pass_stale=true | undo_restored_fp_r1=true | simulated=true", fpRound1, cp.WorkspaceFingerprint)
	})
}

// TestV113E_UndoMultiTurnAndMultiRoundSameFile 回归验证生产接线：
//  1. 多轮普通对话（live.Run）连续修改同一文件 store.go 时，undo.BeginTurn 自动触发 Hook.ResetTurn，
//     两次 live.Undo(1) 依次回到 v1 与 v0（不再一次退回 v0）；
//  2. 多轮 loop（live.Run mode=loop）无需测试手动调用 BeginTurn/ResetTurn，StageWritingFiles 自动封存快照组，
//     第 2 轮引入回归触发 VerifyFail 后 live.Undo(1) 精确回退到第 1 轮可运行版本并复跑 go test 全绿。
func TestV113E_UndoMultiTurnAndMultiRoundSameFile(t *testing.T) {
	t.Run("multi_turn_live_session_same_file_undo", func(t *testing.T) {
		ws := v113eCreateProductCRUDRepo(t)
		fp0 := core.SnapshotWorkspace(ws).Fingerprint
		var fp1, fp2 string

		mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
			"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
				switch call {
				case 1:
					return v113eMockReply{
						ToolCalls: []v113eSSEToolCall{
							{ID: "t1-e", Name: "Edit", Args: v113eEditArgs(t, "store.go",
								"\tCategory   string `json:\"category\"`\n}",
								"\tCategory   string `json:\"category\"`\n\t// turn-1-edit\n}")},
						},
						UsageIn: 100, UsageOut: 20,
					}
				case 2:
					fp1 = core.SnapshotWorkspace(ws).Fingerprint
					return v113eMockReply{Text: "turn 1 done", UsageIn: 100, UsageOut: 10}
				case 3:
					return v113eMockReply{
						ToolCalls: []v113eSSEToolCall{
							{ID: "t2-e", Name: "Edit", Args: v113eEditArgs(t, "store.go",
								"\t// turn-1-edit\n}",
								"\t// turn-2-edit\n}")},
						},
						UsageIn: 100, UsageOut: 20,
					}
				default:
					fp2 = core.SnapshotWorkspace(ws).Fingerprint
					return v113eMockReply{Text: "turn 2 done", UsageIn: 100, UsageOut: 10}
				}
			},
		})
		bundle, undo := v113eBuildWorkspace(t, ws, t.TempDir(), "u-mt", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeDefault, nil, nil, nil)
		sess := core.NewSession(core.LoopConfig{Model: mock.model("flash-main"), Tools: bundle.Runner, WorkspaceRoot: ws})
		live := &liveSession{sess: sess, undo: undo, wsRoot: ws, mode: "default", boundary: "workspace", usageLedger: core.NewUsageLedger()}

		if r1 := live.Run(context.Background(), "turn 1 edit"); r1.Reason != "completed" {
			t.Fatalf("turn 1 failed: %+v", r1)
		}
		if r2 := live.Run(context.Background(), "turn 2 edit"); r2.Reason != "completed" {
			t.Fatalf("turn 2 failed: %+v", r2)
		}
		if fp1 == fp0 || fp2 == fp1 {
			t.Fatalf("expected distinct fingerprints: fp0=%s fp1=%s fp2=%s", fp0, fp1, fp2)
		}
		if n, err := live.Undo(1); err != nil || n != 1 {
			t.Fatalf("first undo failed: n=%d err=%v", n, err)
		}
		if got := core.SnapshotWorkspace(ws).Fingerprint; got != fp1 {
			t.Fatalf("after first undo(1), want fp1=%s got=%s (fp0=%s)", fp1, got, fp0)
		}
		if n, err := live.Undo(1); err != nil || n != 1 {
			t.Fatalf("second undo failed: n=%d err=%v", n, err)
		}
		if got := core.SnapshotWorkspace(ws).Fingerprint; got != fp0 {
			t.Fatalf("after second undo(1), want fp0=%s got=%s", fp0, got)
		}
		t.Logf("Undo multi-turn PASS | fp0=%s -> fp1=%s -> fp2=%s | undo1=fp1 | undo2=fp0", fp0, fp1, fp2)
	})

	t.Run("multi_round_loop_live_session_regression_undo_without_manual_hook", func(t *testing.T) {
		ws := v113eCreateProductCRUDRepo(t)
		var fpRound1 string
		mock := newV113EMockOpenAIServer(t, map[string]func(int, v113eSSERequest) v113eMockReply{
			"flash-main": func(call int, req v113eSSERequest) v113eMockReply {
				switch call {
				case 1:
					return v113eMockReply{
						ToolCalls: []v113eSSEToolCall{
							{ID: "r1-ok", Name: "Edit", Args: v113eEditArgs(t, "store.go",
								"\tCategory   string `json:\"category\"`\n}",
								"\tCategory   string `json:\"category\"`\n\tSKU        string `json:\"sku,omitempty\"`\n}")},
						},
						UsageIn: 200, UsageOut: 40,
					}
				case 2:
					fpRound1 = core.SnapshotWorkspace(ws).Fingerprint
					return v113eMockReply{Text: "round 1 good", UsageIn: 300, UsageOut: 20}
				case 3:
					// 故意不手动调用 undo.BeginTurn() 或 Hook.ResetTurn()，完全依赖 liveSession 的自动接线！
					return v113eMockReply{
						ToolCalls: []v113eSSEToolCall{
							{ID: "r2-reg", Name: "Edit", Args: v113eEditArgs(t, "store.go",
								"\tif p.Name == \"\" {",
								"\tif REGRESSION_SYNTAX {")},
						},
						UsageIn: 300, UsageOut: 40,
					}
				default:
					return v113eMockReply{Text: "round 2 regression", UsageIn: 300, UsageOut: 20}
				}
			},
			"strong-judge": func(call int, req v113eSSERequest) v113eMockReply {
				return v113eMockReply{
					Text:    "<loop_review>\nverdict: REVISE\nissues:\n- refactor validation\n</loop_review>",
					UsageIn: 200, UsageOut: 20,
				}
			},
		})
		bundle, undo := v113eBuildWorkspace(t, ws, t.TempDir(), "u-loop", &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop, nil, nil, nil)
		sess := core.NewSession(core.LoopConfig{
			Model: mock.model("flash-main"), JudgeModel: mock.model("strong-judge"),
			Tools: bundle.Runner, WorkspaceRoot: ws,
		})
		live := &liveSession{
			sess: sess, undo: undo, wsRoot: ws, mode: "loop", boundary: "workspace",
			loopMaxRounds: 2, loopCheckCmd: "go test ./...", usageLedger: core.NewUsageLedger(),
		}
		res := live.Run(context.Background(), "add SKU")
		if res.VerifyStatus != core.VerifyFail {
			t.Fatalf("expected VerifyFail on regression, got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		if n, err := live.Undo(1); err != nil || n != 1 {
			t.Fatalf("live.Undo(1) failed: n=%d err=%v", n, err)
		}
		if got := core.SnapshotWorkspace(ws).Fingerprint; got != fpRound1 {
			t.Fatalf("multi-round loop undo(1) did not restore fpRound1: got=%s want=%s", got, fpRound1)
		}
		chk := core.ToolCheckRunner(bundle.Runner)(context.Background(), core.CheckSpec{Command: "go test ./...", CWD: ws})
		if !chk.Passed {
			t.Fatalf("after undo(1), go test should pass again: %+v", chk)
		}
		t.Logf("Undo multi-round loop PASS | fpRound1=%s restored | go_test_green=true", fpRound1)
	})
}
