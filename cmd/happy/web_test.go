package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"happy-agent/internal/core"
	"happy-agent/internal/homedir"
	"happy-agent/internal/i18n"
	"happy-agent/internal/notify"
	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

func newWebTestHost(t *testing.T) *webHost {
	t.Helper()
	ws := t.TempDir()
	store := session.NewStore(t.TempDir(), ws)
	sess := core.NewSession(core.LoopConfig{
		Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3,
	})
	live := &liveSession{
		sess:      sess,
		mode:      "default",
		boundary:  "workspace",
		thinking:  "medium",
		store:     store,
		wsRoot:    ws,
		sessionID: "web-test",
		providerList: func() []tui.ProviderEntry {
			return []tui.ProviderEntry{{
				Name: "demo", Model: "gpt-test", BaseURL: "https://api.example.com",
				APIKey: "sk-SECRET-DO-NOT-LEAK", HasKey: true, Current: true,
			}}
		},
		modelStatus: func() tui.ModelStatusInfo {
			return tui.ModelStatusInfo{
				Current: "demo", Model: "gpt-test", ContextSize: 128000,
			}
		},
	}
	return newWebHost(live)
}

// TestWebEventFromCoreCoversAll12Kinds 断言全部 12 种 core.EventKind 在 Web 渲染路径都有非空输出，
// 且破甲注入事件不会把文本推给前端（docs/design/20 §0.6 & §7）。
func TestWebEventFromCoreCoversAll12Kinds(t *testing.T) {
	samples := []struct {
		kind core.EventKind
		ev   core.Event
		want string
	}{
		{core.EvTurnStarted, core.Event{Kind: core.EvTurnStarted, Turn: 1}, "turn_started"},
		{core.EvTextDelta, core.Event{Kind: core.EvTextDelta, Turn: 1, Text: &core.TextDelta{Delta: "hi"}}, "text_delta"},
		{core.EvTextDone, core.Event{Kind: core.EvTextDone, Turn: 1, Text: &core.TextDelta{Delta: "hi"}}, "text_done"},
		{core.EvToolStart, core.Event{Kind: core.EvToolStart, Turn: 1, ToolStart: &core.ToolStartInfo{CallID: "c1", Name: "Read", Args: "a.go"}}, "tool_start"},
		{core.EvToolEnd, core.Event{Kind: core.EvToolEnd, Turn: 1, ToolEnd: &core.ToolEndInfo{CallID: "c1", Name: "Read", Summary: "ok"}}, "tool_end"},
		{core.EvUsage, core.Event{Kind: core.EvUsage, Turn: 1, Usage: &core.UsageInfo{InputTokens: 10, OutputTokens: 5}}, "usage"},
		{core.EvTurnFinished, core.Event{Kind: core.EvTurnFinished, Finished: &core.TurnResult{Reason: "completed", TurnsRun: 1}}, "turn_finished"},
		{core.EvError, core.Event{Kind: core.EvError, Err: errString("boom")}, "error"},
		{core.EvPojiaInjected, core.Event{Kind: core.EvPojiaInjected, Turn: 1, Text: &core.TextDelta{Delta: "SENSITIVE-GUARD-TEXT"}}, "pojia"},
		{core.EvCompacted, core.Event{Kind: core.EvCompacted, Turn: 1, Text: &core.TextDelta{Delta: "摘要"}}, "compacted"},
		{core.EvGoalProgress, core.Event{Kind: core.EvGoalProgress, Turn: 2, Text: &core.TextDelta{Delta: "进行中"}}, "goal"},
		{core.EvLoopProgress, core.Event{Kind: core.EvLoopProgress, Turn: 3, Loop: &core.LoopProgressInfo{
			Phase: "revise", Round: 1, MaxRounds: 3, Verdict: "REVISE", Summary: "缺边界", Issues: []string{"补充边界"},
		}}, "loop"},
	}
	if len(samples) != 12 {
		t.Fatalf("期望覆盖全部 12 种事件，当前样本数 %d", len(samples))
	}
	for _, s := range samples {
		got, ok := webEventFromCore(s.ev)
		if !ok || got.Type != s.want {
			t.Errorf("kind=%d: 期望 (%q, true)，实得 (%q, %v)", s.kind, s.want, got.Type, ok)
		}
		if s.kind == core.EvPojiaInjected {
			b, _ := json.Marshal(got)
			if strings.Contains(string(b), "SENSITIVE-GUARD-TEXT") {
				t.Errorf("EvPojiaInjected 不应向前端泄露注入文本: %s", b)
			}
		}
	}
}

func TestClipWebContentUTF8Safe(t *testing.T) {
	src := strings.Repeat("中文测试字符", webToolContentMax/6+100)
	out := clipWebContent(src)
	if !utf8.ValidString(out) {
		t.Fatal("截断后破坏了 UTF-8 编码")
	}
	if !strings.Contains(out, "已截断") {
		t.Fatalf("期望带截断提示，实得末尾: %q", out[len(out)-40:])
	}
}

func TestParseWebPortAndLiteral(t *testing.T) {
	if p, err := parseWebPort(""); err != nil || p != 0 {
		t.Fatalf("空端口应为 0: %d %v", p, err)
	}
	if p, err := parseWebPort("7788"); err != nil || p != 7788 {
		t.Fatalf("7788 解析错误: %d %v", p, err)
	}
	if _, err := parseWebPort("0.0.0.0:8080"); err == nil {
		t.Fatal("不允许传入绑定地址（防止暴露非回环网卡）")
	}
	if _, err := parseWebPort("70000"); err == nil {
		t.Fatal("超范围端口应报错")
	}
	if !isPortLiteral("8080") || isPortLiteral("abc") || isPortLiteral("99999") {
		t.Fatal("isPortLiteral 判定异常")
	}
}

func TestWebHostDirectAccessCSRFAndHostGuard(t *testing.T) {
	h := newWebTestHost(t)
	handler := h.handler()

	// 1) DNS rebinding 防护：非回环 Host 必须 403
	r := httptest.NewRequest(http.MethodGet, "http://evil.example.com/", nil)
	r.Host = "evil.example.com:7788"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("非回环 Host 期望 403，实得 %d", w.Code)
	}

	// 2) 本地回环免授权直连：首页、API、全部静态资源无需 token/cookie 直接 200
	for _, p := range []string{
		"/", "/api/state", "/assets/i18n.js",
		"/assets/css/tokens.css", "/assets/css/layout.css", "/assets/css/chat.css",
		"/assets/css/markdown.css", "/assets/css/composer.css", "/assets/css/modals.css",
		"/assets/js/main.js", "/assets/js/state.js", "/assets/js/bridge.js",
		"/assets/js/notify.js", "/assets/js/modals.js", "/assets/js/modal-model.js",
		"/assets/js/modal-settings.js", "/assets/js/modal-trash.js",
		"/assets/js/sidebar.js", "/assets/js/stream.js", "/assets/js/composer.js",
		"/assets/js/markdown/highlight.js", "/assets/js/markdown/renderer.js", "/assets/js/markdown/enhancers.js",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788"+p, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("直连 %s 返回异常: code=%d len=%d", p, rec.Code, rec.Body.Len())
		}
	}

	// 3) 跨站 Origin POST 必须 403
	postReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/think", strings.NewReader(`{"level":"high"}`))
	postReq.Header.Set("Origin", "http://evil.com")
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusForbidden {
		t.Fatalf("跨站 Origin POST 期望 403，实得 %d", postRec.Code)
	}

	// 4) /api/providers 绝不泄露 APIKey 明文
	pReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/providers", nil)
	pRec := httptest.NewRecorder()
	handler.ServeHTTP(pRec, pReq)
	if pRec.Code != http.StatusOK {
		t.Fatalf("/api/providers 状态码 %d", pRec.Code)
	}
	if strings.Contains(pRec.Body.String(), "sk-SECRET-DO-NOT-LEAK") {
		t.Fatalf("/api/providers 泄露了 APIKey: %s", pRec.Body.String())
	}
}

func TestWebHostApproveRoundTripAndCancel(t *testing.T) {
	h := newWebTestHost(t)
	handler := h.handler()

	// 异步批准：返回 ChoiceAlwaysDir
	done := make(chan perm.Choice, 1)
	go func() {
		done <- h.Approve(context.Background(), perm.ApprovalRequest{
			Tool: "Bash", Target: "git reset --hard", Risk: "high",
		})
	}()

	var id string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		if len(h.order) > 0 {
			id = h.order[0]
		}
		h.mu.Unlock()
		if id != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if id == "" {
		t.Fatal("未观察到待确认请求入队")
	}

	body := bytes.NewBufferString(`{"id":"` + id + `","choice":"always"}`)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/approve", body)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve 返回 %d: %s", rec.Code, rec.Body.String())
	}
	if got := <-done; got != perm.ChoiceAlwaysDir {
		t.Fatalf("期望 ChoiceAlwaysDir，实得 %v", got)
	}

	// ctx 取消时自动拒绝，不挂死
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := h.Approve(ctx, perm.ApprovalRequest{Tool: "Write"}); got != perm.ChoiceNo {
		t.Fatalf("取消 ctx 期望 ChoiceNo，实得 %v", got)
	}
}

func TestWebHostSSEAndStateCommands(t *testing.T) {
	h := newWebTestHost(t)
	srv := httptest.NewServer(h.handler())
	defer srv.Close()
	defer h.Shutdown()

	client := srv.Client()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE 连接状态码 %d", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(firstLine, `"type":"hello"`) {
		t.Fatalf("SSE 首帧应为 hello，实得 %q", firstLine)
	}

	// 修改思考深度应推送 state 事件并更新后端状态
	pReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/think", strings.NewReader(`{"level":"high"}`))
	pResp, err := client.Do(pReq)
	if err != nil {
		t.Fatal(err)
	}
	pResp.Body.Close()
	if pResp.StatusCode != http.StatusOK || h.live.Thinking() != "high" {
		t.Fatalf("/api/think 未生效: code=%d thinking=%s", pResp.StatusCode, h.live.Thinking())
	}
}

func TestWebHostProjectsTree(t *testing.T) {
	home := t.TempDir()
	wsA := t.TempDir()
	wsB := t.TempDir()

	stA := session.NewStore(home, wsA)
	_ = stA.Ensure(wsA)
	wA, err := stA.NewSession(wsA, "gpt-test")
	if err != nil {
		t.Fatal(err)
	}
	wA.NoteTurn("项目 A 的对话")

	stB := session.NewStore(home, wsB)
	_ = stB.Ensure(wsB)
	wB, err := stB.NewSession(wsB, "gpt-test")
	if err != nil {
		t.Fatal(err)
	}
	wB.NoteTurn("项目 B 的历史对话")
	_ = wB.Close()

	sess := core.NewSession(core.LoopConfig{
		Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3,
	})
	live := &liveSession{
		sess: sess, mode: "default", boundary: "workspace",
		store: stA, writer: wA, wsRoot: wsA, sessionID: "tree-test",
	}
	defer func() { _ = wA.Close() }()

	h := newWebHost(live)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/projects", nil)
	rec := httptest.NewRecorder()
	h.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/projects 返回 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Projects []webProjectItem `json:"projects"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Projects) < 2 {
		t.Fatalf("期望至少列出 2 个项目，实得 %d: %+v", len(resp.Projects), resp.Projects)
	}
	var sawA, sawB bool
	for _, p := range resp.Projects {
		if pathsEqual(p.Path, wsA) && p.Current && len(p.Sessions) >= 1 {
			sawA = true
		}
		if pathsEqual(p.Path, wsB) && !p.Current && len(p.Sessions) == 1 && p.Sessions[0].Title == "项目 B 的历史对话" {
			sawB = true
		}
	}
	if !sawA || !sawB {
		t.Fatalf("项目树数据不完整: sawA=%v sawB=%v projects=%+v", sawA, sawB, resp.Projects)
	}
}

func TestWebHostTokPerSecTracking(t *testing.T) {
	h := newWebTestHost(t)
	h.eventSink(core.Event{Kind: core.EvTurnStarted, Turn: 1})
	time.Sleep(25 * time.Millisecond)
	h.eventSink(core.Event{Kind: core.EvUsage, Turn: 1, Usage: &core.UsageInfo{InputTokens: 200, OutputTokens: 120}})
	if got := h.state().TokPerSec; got <= 0 {
		t.Fatalf("期望 TokPerSec > 0，实得 %v", got)
	}
}

type recordingWebModel struct {
	seenMsgCounts []int
}

func (m *recordingWebModel) Name() string { return "rec" }
func (m *recordingWebModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	m.seenMsgCounts = append(m.seenMsgCounts, len(req.Messages))
	ch := make(chan core.ModelDelta, 3)
	ch <- core.ModelDelta{Text: "ok-reply"}
	ch <- core.ModelDelta{UsageIn: 20, UsageOut: 10, HasUsage: true}
	ch <- core.ModelDelta{Stop: "stop"}
	close(ch)
	return ch, nil
}

func TestWebHostQuestionAndReplyContextToggle(t *testing.T) {
	ws := t.TempDir()
	store := session.NewStore(t.TempDir(), ws)
	rm := &recordingWebModel{}
	var h *webHost
	sess := core.NewSession(core.LoopConfig{
		Model: rm, Tools: &noopRunner{}, MaxTurns: 3,
		OnEvent: func(e core.Event) {
			if h != nil {
				h.eventSink(e)
			}
		},
	})
	live := &liveSession{
		sess: sess, mode: "default", boundary: "workspace",
		store: store, wsRoot: ws, sessionID: "ctx-test",
	}
	t.Cleanup(func() {
		live.mu.Lock()
		w := live.writer
		live.mu.Unlock()
		if w != nil {
			_ = w.Close()
		}
	})
	h = newWebHost(live)
	handler := h.handler()

	waitIdle := func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if !h.isRunning() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("等待回合结束超时")
	}

	// 第 1 轮与第 2 轮：默认提问和回复都参与上下文
	for _, msg := range []string{"第一条提问", "第二条提问"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/send", strings.NewReader(`{"text":"`+msg+`"}`))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("send 失败: %d %s", rec.Code, rec.Body.String())
		}
		waitIdle()
	}
	if got := sess.History().Len(); got != 4 {
		t.Fatalf("两轮正常对话后 History 期望 4 条消息，实得 %d", got)
	}

	// 只取消勾选 r1 的回复（assistant），保留 r1 的提问（user）→ 剩余 3 条
	r1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/context", strings.NewReader(`{"id":"r1","target":"assistant","inContext":false}`))
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK || sess.History().Len() != 3 {
		t.Fatalf("移出 r1 回复后期望 3 条，code=%d len=%d", w1.Code, sess.History().Len())
	}

	// 再取消勾选 r1 的提问（user）→ 剩余 r2 的 2 条
	r2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/context", strings.NewReader(`{"id":"r1","target":"user","inContext":false}`))
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	if w2.Code != http.StatusOK || sess.History().Len() != 2 {
		t.Fatalf("移出 r1 提问后期望 2 条，code=%d len=%d", w2.Code, sess.History().Len())
	}

	// 取消勾选 r2 的提问但保留 r2 的回复 → 自动补合成 user 桥接，首条消息仍合法（RoleUser）
	r3 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/context", strings.NewReader(`{"id":"r2","target":"user","inContext":false}`))
	w3 := httptest.NewRecorder()
	handler.ServeHTTP(w3, r3)
	snap := sess.History().Snapshot()
	if w3.Code != http.StatusOK || len(snap) != 2 || snap[0].Role != core.RoleUser || snap[1].Role != core.RoleAssistant {
		t.Fatalf("保留首条回复时应有合成 user 桥接，实际: %+v", snap)
	}

	// 重新勾选 r1 的提问和回复，并恢复 r2 的提问 → 回到 4 条
	for _, body := range []string{
		`{"id":"r1","target":"both","inContext":true}`,
		`{"id":"r2","target":"user","inContext":true}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/context", strings.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("恢复勾选失败: %d %s", rec.Code, rec.Body.String())
		}
	}
	if got := sess.History().Len(); got != 4 {
		t.Fatalf("恢复全部勾选后 History 期望 4 条，实得 %d", got)
	}
}

func TestLazySessionCreatedOnlyOnActualTurn(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	store := session.NewStore(home, ws)
	if err := store.Ensure(ws); err != nil {
		t.Fatal(err)
	}
	rm := &recordingWebModel{}
	sess := core.NewSession(core.LoopConfig{
		Model: rm, Tools: &noopRunner{}, MaxTurns: 3,
	})
	live := &liveSession{
		sess: sess, mode: "default", boundary: "workspace",
		store: store, wsRoot: ws, sessionID: "lazy-test",
	}
	t.Cleanup(func() {
		live.mu.Lock()
		w := live.writer
		live.mu.Unlock()
		if w != nil {
			_ = w.Close()
		}
	})

	// 1) 多次点击 /new 但不发任何消息 → 不得创建任何会话文件或索引记录
	for i := 0; i < 3; i++ {
		if err := live.NewSession(); err != nil {
			t.Fatal(err)
		}
	}
	if entries, _ := store.List(); len(entries) != 0 {
		t.Fatalf("未发言前不应生成空会话，实得 %d 条: %+v", len(entries), entries)
	}

	// 2) 真正发生一轮交流 → 此时才落盘 1 个有效会话并记录 last
	_ = live.Run(context.Background(), "第一条真实问题")
	entries, err := store.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("发言后应有 1 条会话，实得 err=%v len=%d", err, len(entries))
	}
	if entries[0].Turns != 1 || entries[0].Title != "第一条真实问题" {
		t.Fatalf("会话元数据异常: %+v", entries[0])
	}
	firstID := entries[0].ID

	// 3) 再开新对话但不发言 → 仍只有 1 条会话，且 last 仍指向第一条真实会话
	if err := live.NewSession(); err != nil {
		t.Fatal(err)
	}
	if entries2, _ := store.List(); len(entries2) != 1 {
		t.Fatalf("再次 /new 不发言不应新增空会话，实得 %d 条", len(entries2))
	}
	if last, _ := store.LastEntry(); last == nil || last.ID != firstID {
		t.Fatalf("空新对话不应覆盖 last 指针，期望 %s，实得 %+v", firstID, last)
	}
}

func TestWebHostProviderSettingsAPI(t *testing.T) {
	ws := t.TempDir()
	store := session.NewStore(t.TempDir(), ws)
	sess := core.NewSession(core.LoopConfig{
		Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3,
	})
	providers := map[string]tui.ProviderEntry{
		"demo": {
			Name: "demo", Model: "gpt-test", BaseURL: "https://api.example.com/v1",
			APIKey: "sk-SECRET-DEMO", KeyEnv: "DEMO_KEY", HasKey: true, Current: true, ContextSize: 128000,
		},
	}
	var defaultProv string
	var fetchedURL, fetchedKey string
	live := &liveSession{
		sess: sess, mode: "default", boundary: "workspace",
		store: store, wsRoot: ws, sessionID: "prov-test",
		providerList: func() []tui.ProviderEntry {
			out := make([]tui.ProviderEntry, 0, len(providers))
			for _, p := range providers {
				out = append(out, p)
			}
			return out
		},
		providerAdd: func(e tui.ProviderEntry) error {
			e.HasKey = e.APIKey != "" || e.KeyEnv != ""
			providers[e.Name] = e
			return nil
		},
		providerUpdate: func(name string, e tui.ProviderEntry) error {
			cur, ok := providers[name]
			if !ok {
				return errString("not found")
			}
			if e.BaseURL != "" {
				cur.BaseURL = e.BaseURL
			}
			if e.Model != "" {
				cur.Model = e.Model
			}
			if e.KeyEnv != "" {
				cur.KeyEnv = e.KeyEnv
				cur.HasKey = true
			}
			if e.ContextSize > 0 {
				cur.ContextSize = e.ContextSize
			}
			providers[name] = cur
			return nil
		},
		providerDisable: func(name string, disabled bool) error {
			cur, ok := providers[name]
			if !ok {
				return errString("not found")
			}
			cur.Disabled = disabled
			providers[name] = cur
			return nil
		},
		providerDefault: func(name string) error {
			defaultProv = name
			return nil
		},
		providerRemove: func(name string) error {
			delete(providers, name)
			return nil
		},
		fetchModels: func(baseURL, apiKey string) ([]string, error) {
			fetchedURL, fetchedKey = baseURL, apiKey
			return []string{"m-alpha", "m-beta"}, nil
		},
	}
	h := newWebHost(live)
	handler := h.handler()

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788"+path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1) 缺必填字段返回 400
	if rec := post("/api/providers/add", `{"name":"bad"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("缺字段应返回 400，实得 %d", rec.Code)
	}

	// 2) 新增供应商
	if rec := post("/api/providers/add", `{"name":"backup","baseURL":"https://b.example/v1","model":"b-1","apiKey":"sk-BACKUP-SECRET","keyEnv":"BACKUP_KEY","contextSize":64000}`); rec.Code != http.StatusOK {
		t.Fatalf("新增供应商失败: %d %s", rec.Code, rec.Body.String())
	}

	// 3) GET /api/providers 包含 keyEnv 但绝不返回 APIKey
	gRec := httptest.NewRecorder()
	handler.ServeHTTP(gRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/providers", nil))
	if gRec.Code != http.StatusOK {
		t.Fatalf("GET /api/providers 失败: %d", gRec.Code)
	}
	body := gRec.Body.String()
	if strings.Contains(body, "sk-SECRET-DEMO") || strings.Contains(body, "sk-BACKUP-SECRET") {
		t.Fatalf("泄露了 APIKey 明文: %s", body)
	}
	if !strings.Contains(body, `"keyEnv":"BACKUP_KEY"`) {
		t.Fatalf("期望包含 keyEnv 字段，实得: %s", body)
	}

	// 4) 编辑、禁用、设为默认、探测模型、删除
	if rec := post("/api/providers/update", `{"name":"backup","model":"b-2","contextSize":200000}`); rec.Code != http.StatusOK || providers["backup"].Model != "b-2" || providers["backup"].ContextSize != 200000 {
		t.Fatalf("更新供应商失败: code=%d entry=%+v", rec.Code, providers["backup"])
	}
	if rec := post("/api/providers/disable", `{"name":"backup","disabled":true}`); rec.Code != http.StatusOK || !providers["backup"].Disabled {
		t.Fatalf("禁用供应商失败: code=%d entry=%+v", rec.Code, providers["backup"])
	}
	if rec := post("/api/providers/default", `{"name":"backup"}`); rec.Code != http.StatusOK || defaultProv != "backup" {
		t.Fatalf("设为默认失败: code=%d default=%q", rec.Code, defaultProv)
	}
	mRec := post("/api/providers/models", `{"baseURL":"https://b.example/v1","apiKey":"sk-probe"}`)
	if mRec.Code != http.StatusOK || fetchedURL != "https://b.example/v1" || fetchedKey != "sk-probe" || !strings.Contains(mRec.Body.String(), "m-alpha") {
		t.Fatalf("探测模型失败: code=%d url=%q body=%s", mRec.Code, fetchedURL, mRec.Body.String())
	}
	if rec := post("/api/providers/delete", `{"name":"backup"}`); rec.Code != http.StatusOK {
		t.Fatalf("删除供应商失败: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := providers["backup"]; ok {
		t.Fatal("backup 未从列表移除")
	}
}

func TestWebHostCachedModelsAndCrossProviderModelSwitch(t *testing.T) {
	ws := t.TempDir()
	store := session.NewStore(t.TempDir(), ws)
	sess := core.NewSession(core.LoopConfig{
		Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3,
	})
	curProv := "provA"
	curModel := "a-1"
	var refreshCalls int
	cache := map[string][]string{
		"provA": {"a-1", "a-2"},
		"provB": {"b-1", "b-2"},
	}
	live := &liveSession{
		sess: sess, mode: "default", boundary: "workspace",
		store: store, wsRoot: ws, sessionID: "cache-test",
		modelStatus: func() tui.ModelStatusInfo {
			return tui.ModelStatusInfo{Current: curProv, Model: curModel}
		},
		providerList: func() []tui.ProviderEntry {
			return []tui.ProviderEntry{
				{Name: "provA", Model: "a-1", BaseURL: "https://a/v1", HasKey: true, Current: curProv == "provA", Models: cache["provA"]},
				{Name: "provB", Model: "b-1", BaseURL: "https://b/v1", HasKey: true, Current: curProv == "provB", Models: cache["provB"]},
			}
		},
		cachedModels: func(prov string) ([]string, bool) {
			ms := cache[prov]
			return ms, len(ms) > 0
		},
		refreshModels: func(prov string) ([]string, error) {
			refreshCalls++
			cache[prov] = []string{"b-1", "b-2", "b-3-new"}
			return cache[prov], nil
		},
		switchModel: func(name string) error {
			curProv = name
			if name == "provB" {
				curModel = "b-1"
			}
			return nil
		},
		setModel: func(model string) error {
			curModel = model
			return nil
		},
	}
	h := newWebHost(live)
	handler := h.handler()

	// 1) GET /api/providers 直接带回缓存模型列表，不触发网络刷新
	pRec := httptest.NewRecorder()
	handler.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/providers", nil))
	if pRec.Code != http.StatusOK || !strings.Contains(pRec.Body.String(), `"b-2"`) || !strings.Contains(pRec.Body.String(), `"modelsCached":true`) {
		t.Fatalf("/api/providers 应直接返回缓存模型: code=%d body=%s", pRec.Code, pRec.Body.String())
	}

	// 2) GET /api/models?provider=provB 默认只读缓存，不触发 refresh
	mRec := httptest.NewRecorder()
	handler.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/models?provider=provB", nil))
	if mRec.Code != http.StatusOK || refreshCalls != 0 || !strings.Contains(mRec.Body.String(), `"b-2"`) {
		t.Fatalf("默认 /api/models 不应触发网络刷新: code=%d calls=%d body=%s", mRec.Code, refreshCalls, mRec.Body.String())
	}

	// 3) GET /api/models?provider=provB&refresh=1 显式刷新才拉网关
	rRec := httptest.NewRecorder()
	handler.ServeHTTP(rRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/models?provider=provB&refresh=1", nil))
	if rRec.Code != http.StatusOK || refreshCalls != 1 || !strings.Contains(rRec.Body.String(), `"b-3-new"`) {
		t.Fatalf("refresh=1 应刷新缓存: code=%d calls=%d body=%s", rRec.Code, refreshCalls, rRec.Body.String())
	}

	// 4) POST /api/model 带 provider + model 一步跨供应商切换指定模型
	swReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/model", strings.NewReader(`{"provider":"provB","model":"b-2"}`))
	swRec := httptest.NewRecorder()
	handler.ServeHTTP(swRec, swReq)
	if swRec.Code != http.StatusOK || curProv != "provB" || curModel != "b-2" {
		t.Fatalf("跨供应商切换模型失败: code=%d prov=%s model=%s body=%s", swRec.Code, curProv, curModel, swRec.Body.String())
	}
}

func TestWebHostLangSync(t *testing.T) {
	t.Cleanup(func() { i18n.SetLang("zh") })
	prevHome := homedir.Get()
	homedir.Set(t.TempDir())
	t.Cleanup(func() { homedir.Set(prevHome) })
	i18n.SetLang("zh")

	h := newWebTestHost(t)
	handler := h.handler()

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/lang", strings.NewReader(`{"lang":"en"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || h.live.Lang() != "en" || h.state().Lang != "en" {
		t.Fatalf("/api/lang en 失败: code=%d lang=%q stateLang=%q body=%s", rec.Code, h.live.Lang(), h.state().Lang, rec.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/lang", strings.NewReader(`{"lang":"zh"}`))
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || h.live.Lang() != "zh" || h.state().Lang != "zh" {
		t.Fatalf("/api/lang zh 失败: code=%d lang=%q stateLang=%q", rec2.Code, h.live.Lang(), h.state().Lang)
	}
}

func TestWebHostNotifyEndpointsAndDedup(t *testing.T) {
	h := newWebTestHost(t)
	var saved notify.Settings
	n := notify.New(notify.DefaultSettings())
	n.SetWebSuppressed(h.isWebNotifySuppressed)
	h.live.notifier = n
	h.live.saveNotify = func(s notify.Settings) error {
		saved = s
		return nil
	}
	handler := h.handler()

	// 1) POST /api/notify 更新并持久化，同步到 state()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/notify",
		strings.NewReader(`{"enabled":true,"minSeconds":25,"onDone":true,"onApproval":true,"onError":false,"sound":false,"channel":"flash"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/notify 失败: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if saved.MinSeconds != 25 || saved.Channel != notify.ChannelFlash || saved.Sound || saved.OnError {
		t.Fatalf("saved notify mismatch: %+v", saved)
	}
	if h.state().Notify.MinSeconds != 25 || h.state().Notify.Channel != notify.ChannelFlash {
		t.Fatalf("state().Notify 未同步: %+v", h.state().Notify)
	}

	// 2) 非法通道应返回 400
	badReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/notify",
		strings.NewReader(`{"enabled":true,"channel":"invalid-ch"}`))
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("非法通道应返回 400，实际 %d", badRec.Code)
	}

	// 3) POST /api/notify/client + 活跃 SSE 客户端共同决定去重
	if h.isWebNotifySuppressed() {
		t.Fatalf("无客户端时不应抑制 OS 通知")
	}
	cReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/notify/client",
		strings.NewReader(`{"ready":true}`))
	cRec := httptest.NewRecorder()
	handler.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusOK {
		t.Fatalf("/api/notify/client 失败: %d", cRec.Code)
	}
	// 无活跃 SSE 客户端时仍不抑制
	if h.isWebNotifySuppressed() {
		t.Fatalf("无活跃 SSE 连接时不应抑制 OS 通知")
	}
	// 加入一个活跃 SSE 客户端后应启用去重
	dummy := &webClient{ch: make(chan []byte, 1), done: make(chan struct{})}
	h.mu.Lock()
	h.clients[dummy] = struct{}{}
	h.mu.Unlock()
	if !h.isWebNotifySuppressed() {
		t.Fatalf("活跃 SSE 连接 + ready=true 时应启用去重")
	}
}

func TestWebHostTrashLifecycle(t *testing.T) {
	home := t.TempDir()
	prevHome := homedir.Get()
	homedir.Set(home)
	t.Cleanup(func() { homedir.Set(prevHome) })

	ws := t.TempDir()
	store := session.NewStore(home, ws)
	mkChat := func(title string) string {
		w, err := store.NewSession(ws, "m")
		if err != nil {
			t.Fatal(err)
		}
		_ = w.Append(session.Record{T: "user", Text: title})
		w.NoteTurn(title)
		id := w.ID()
		_ = w.Close()
		time.Sleep(2 * time.Millisecond)
		return id
	}
	id1 := mkChat("待恢复会话")
	id2 := mkChat("待清空会话")

	sess := core.NewSession(core.LoopConfig{Model: &recordingWebModel{}, Tools: &noopRunner{}, MaxTurns: 2})
	live := &liveSession{sess: sess, mode: "default", boundary: "workspace", store: store, wsRoot: ws, sessionID: "trash-web"}
	h := newWebHost(live)
	handler := h.handler()

	// 1) 删除两条会话 → 进入回收站
	for _, id := range []string{id1, id2} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/sessions/delete",
			strings.NewReader(`{"id":"`+id+`"}`))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("delete %s failed: %d %s", id, rec.Code, rec.Body.String())
		}
	}

	// 2) GET /api/trash 应列出 2 条，且保留天数 = 30
	reqList := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/trash", nil)
	recList := httptest.NewRecorder()
	handler.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("/api/trash failed: %d %s", recList.Code, recList.Body.String())
	}
	var listResp struct {
		Items         []webTrashItem `json:"items"`
		RetentionDays int            `json:"retentionDays"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Items) != 2 || listResp.RetentionDays != 30 {
		t.Fatalf("expected 2 trash items & 30d retention, got %+v", listResp)
	}

	// 3) 恢复 id1
	reqRestore := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/trash/restore",
		strings.NewReader(`{"id":"`+id1+`"}`))
	recRestore := httptest.NewRecorder()
	handler.ServeHTTP(recRestore, reqRestore)
	if recRestore.Code != http.StatusOK {
		t.Fatalf("/api/trash/restore failed: %d %s", recRestore.Code, recRestore.Body.String())
	}
	if active, _ := store.List(); len(active) != 1 || active[0].ID != id1 {
		t.Fatalf("id1 should be restored to active list, got %+v", active)
	}

	// 4) 清空剩余回收站（id2）
	reqEmpty := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/trash/empty", strings.NewReader(`{}`))
	recEmpty := httptest.NewRecorder()
	handler.ServeHTTP(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("/api/trash/empty failed: %d %s", recEmpty.Code, recEmpty.Body.String())
	}
	if left, _ := session.ListAllTrash(home); len(left) != 0 {
		t.Fatalf("trash should be empty after /api/trash/empty, got %d", len(left))
	}
}

func TestWebHostProjectDeleteAndTrashLifecycle(t *testing.T) {
	home := t.TempDir()
	prevHome := homedir.Get()
	homedir.Set(home)
	t.Cleanup(func() { homedir.Set(prevHome) })

	wsMain := filepath.Join(t.TempDir(), "proj-main")
	wsOther := filepath.Join(t.TempDir(), "proj-other")
	_ = os.MkdirAll(wsMain, 0o755)
	_ = os.MkdirAll(wsOther, 0o755)

	stMain := session.NewStore(home, wsMain)
	_ = stMain.Ensure(wsMain)
	stOther := session.NewStore(home, wsOther)
	w, err := stOther.NewSession(wsOther, "m")
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Append(session.Record{T: "user", Text: "hello other"})
	w.NoteTurn("hello other")
	_ = w.Close()

	sess := core.NewSession(core.LoopConfig{Model: &recordingWebModel{}, Tools: &noopRunner{}, MaxTurns: 2})
	live := &liveSession{sess: sess, mode: "default", boundary: "workspace", store: stMain, wsRoot: wsMain, sessionID: "proj-trash"}
	h := newWebHost(live)
	handler := h.handler()

	// 1) 删除非活跃项目 wsOther → 进入项目回收站
	body, _ := json.Marshal(map[string]string{"workspace": wsOther})
	reqDel := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/project/delete", bytes.NewReader(body))
	recDel := httptest.NewRecorder()
	handler.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK {
		t.Fatalf("/api/project/delete failed: %d %s", recDel.Code, recDel.Body.String())
	}
	var delResp struct {
		Deleted session.TrashProjectEntry `json:"deleted"`
	}
	if err := json.Unmarshal(recDel.Body.Bytes(), &delResp); err != nil {
		t.Fatal(err)
	}
	if delResp.Deleted.ID == "" || delResp.Deleted.Name != "proj-other" {
		t.Fatalf("unexpected deleted project response: %+v", delResp)
	}

	// 2) GET /api/trash 应包含该被删项目
	reqList := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/trash", nil)
	recList := httptest.NewRecorder()
	handler.ServeHTTP(recList, reqList)
	var listResp struct {
		Projects []webTrashProjectItem `json:"projects"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Projects) != 1 || listResp.Projects[0].ID != delResp.Deleted.ID {
		t.Fatalf("expected 1 trashed project, got %+v", listResp.Projects)
	}

	// 3) 此时删除唯一的活跃项目 wsMain 应返回 400
	bodyMain, _ := json.Marshal(map[string]string{"workspace": wsMain})
	reqOnly := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/project/delete", bytes.NewReader(bodyMain))
	recOnly := httptest.NewRecorder()
	handler.ServeHTTP(recOnly, reqOnly)
	if recOnly.Code != http.StatusBadRequest {
		t.Fatalf("sole active project delete should return 400, got %d", recOnly.Code)
	}

	// 4) 恢复项目 wsOther
	reqRes := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/trash/restore",
		strings.NewReader(`{"kind":"project","id":"`+delResp.Deleted.ID+`"}`))
	recRes := httptest.NewRecorder()
	handler.ServeHTTP(recRes, reqRes)
	if recRes.Code != http.StatusOK {
		t.Fatalf("/api/trash/restore project failed: %d %s", recRes.Code, recRes.Body.String())
	}
	if rw, _ := session.RecentWorkspaces(home, 10); len(rw) != 2 {
		t.Fatalf("expected 2 workspaces after restore, got %d", len(rw))
	}
}

func TestWebVendorIntegrityAndCSP(t *testing.T) {
	// 1) 解析 webui/vendor/VERSIONS.md 中的 SHA-256 清单
	manifestBytes, err := webUIFS.ReadFile("webui/vendor/VERSIONS.md")
	if err != nil {
		t.Fatalf("missing webui/vendor/VERSIONS.md: %v", err)
	}
	expected := map[string]string{}
	inBlock := false
	for _, rawLine := range strings.Split(string(manifestBytes), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "```sha256" {
			inBlock = true
			continue
		}
		if inBlock && line == "```" {
			inBlock = false
			continue
		}
		if !inBlock || line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("invalid sha256 manifest line: %q", line)
		}
		expected[fields[1]] = strings.ToLower(fields[0])
	}
	if len(expected) < 4 {
		t.Fatalf("expected at least 4 vendor entries in VERSIONS.md, got %d", len(expected))
	}

	// 2) 遍历嵌入的 webui/vendor/ 文件，断言与清单 1:1 匹配且 SHA-256 逐字节吻合
	seen := map[string]bool{}
	err = fs.WalkDir(webUIFS, "webui/vendor", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		rel := strings.TrimPrefix(p, "webui/vendor/")
		if rel == "VERSIONS.md" {
			return nil
		}
		want, ok := expected[rel]
		if !ok {
			t.Errorf("unlisted vendor file embedded: %s", rel)
			return nil
		}
		data, rerr := webUIFS.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		sum := sha256.Sum256(data)
		got := hex.EncodeToString(sum[:])
		if got != want {
			t.Errorf("vendor SHA-256 mismatch for %s: got %s, want %s", rel, got, want)
		}
		seen[rel] = true
		return nil
	})
	if err != nil {
		t.Fatalf("walk webui/vendor failed: %v", err)
	}
	for rel := range expected {
		if !seen[rel] {
			t.Errorf("manifest entry missing from embedded webui/vendor/: %s", rel)
		}
	}

	// 3) 断言 CSP 响应头与关键 vendor 资源 MIME 类型
	h := newWebTestHost(t)
	handler := h.handler()
	for _, tc := range []struct {
		path   string
		ctPart string
	}{
		{"/", "text/html"},
		{"/vendor/marked.esm.js", "javascript"},
		{"/vendor/purify.es.mjs", "javascript"},
		{"/vendor/katex/katex.min.js", "javascript"},
		{"/vendor/katex/katex.min.css", "text/css"},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788"+tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("GET %s failed: code=%d len=%d", tc.path, rec.Code, rec.Body.Len())
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "default-src 'self'") {
			t.Fatalf("GET %s missing strict CSP header, got %q", tc.path, csp)
		}
		if ct := strings.ToLower(rec.Header().Get("Content-Type")); !strings.Contains(ct, tc.ctPart) {
			t.Fatalf("GET %s unexpected Content-Type %q (want contains %q)", tc.path, ct, tc.ctPart)
		}
	}
}

func TestWebLoopModeAPI(t *testing.T) {
	h := newWebTestHost(t)
	handler := h.handler()

	// 1) 切换到 loop 模式并设定轮数为 5
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7788/api/mode", strings.NewReader(`{"mode":"loop","loopRounds":5}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/mode loop 失败: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2) 查询 /api/state 应返回 mode="loop" 与 loopRounds=5
	req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7788/api/state", nil)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /api/state 失败: code=%d", rec2.Code)
	}
	var st webState
	if err := json.Unmarshal(rec2.Body.Bytes(), &st); err != nil {
		t.Fatalf("unmarshal state 失败: %v", err)
	}
	if st.Mode != "loop" || st.LoopRounds != 5 {
		t.Fatalf("期望 mode=loop loopRounds=5，实得 mode=%q loopRounds=%d", st.Mode, st.LoopRounds)
	}
}

func TestWebHostCacheHitTrackingAndFallback(t *testing.T) {
	h := newWebTestHost(t)

	// 1) 新会话无样本时应返回 -1（前端隐藏胶囊，不误显 0%）
	if st := h.state(); st.CacheHitPct != -1 {
		t.Fatalf("初始 CacheHitPct 应为 -1，实得 %d", st.CacheHitPct)
	}

	// 2) SSE usage 事件应携带真实 cacheRead 与 cacheHitPct
	ev, ok := webEventFromCore(core.Event{
		Kind: core.EvUsage,
		Turn: 1,
		Usage: &core.UsageInfo{
			InputTokens:     1000,
			OutputTokens:    120,
			CacheReadTokens: 820,
			CacheHit:        true,
		},
	})
	if !ok || ev.Type != "usage" {
		t.Fatalf("webEventFromCore EvUsage 失败: ok=%v type=%q", ok, ev.Type)
	}
	if ev.Data["cacheRead"] != 820 || ev.Data["cacheHitPct"] != 82 || ev.Data["cacheHit"] != true {
		t.Fatalf("SSE usage 数据异常: %+v", ev.Data)
	}

	// 3) 实时 eventSink 更新状态快照与 JSON（无 omitempty，显式写出 0/-1）
	h.eventSink(core.Event{
		Kind: core.EvUsage,
		Turn: 1,
		Usage: &core.UsageInfo{
			InputTokens:     1000,
			OutputTokens:    120,
			CacheReadTokens: 820,
			CacheHit:        true,
		},
	})
	st := h.state()
	if st.CacheHitPct != 82 || st.LastCacheRead != 820 || st.LastInputTokens != 1000 {
		t.Fatalf("实时命中率状态异常: pct=%d lastCache=%d lastIn=%d", st.CacheHitPct, st.LastCacheRead, st.LastInputTokens)
	}

	// 4) 切换会话后归零并验证 JSON 显式包含 cacheHitPct:-1
	h.afterSessionChange()
	st = h.state()
	if st.CacheHitPct != -1 || st.LastCacheRead != 0 || st.LastInputTokens != 0 {
		t.Fatalf("切换会话后应重置为 -1/0/0，实得 pct=%d lastCache=%d lastIn=%d", st.CacheHitPct, st.LastCacheRead, st.LastInputTokens)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state 失败: %v", err)
	}
	if !strings.Contains(string(raw), `"cacheHitPct":-1`) {
		t.Fatalf("JSON 应显式包含 cacheHitPct:-1，实得: %s", string(raw))
	}

	// 5) 无实时样本时，从持久化 UsageSummary 回退计算累计命中率
	h.live.mu.Lock()
	h.live.usageSummary = func() core.TaskUsageSummary {
		return core.TaskUsageSummary{
			Calls:           2,
			InputTokens:     2000,
			OutputTokens:    300,
			CacheReadTokens: 1500,
		}
	}
	h.live.mu.Unlock()
	if got := h.state().CacheHitPct; got != 75 {
		t.Fatalf("UsageSummary 回退命中率期望 75，实得 %d", got)
	}

	// 6) eventSink 推送的 SSE usage 帧包含 cacheRead/cacheHitPct，并累计本轮总量
	ch := make(chan []byte, 64)
	c := &webClient{ch: ch}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
	}()

	h.eventSink(core.Event{
		Kind: core.EvUsage,
		Turn: 1,
		Usage: &core.UsageInfo{
			InputTokens:     1000,
			OutputTokens:    100,
			CacheReadTokens: 600,
			CacheHit:        true,
		},
	})
	select {
	case msg := <-ch:
		s := string(msg)
		if !strings.Contains(s, `"cacheRead":600`) || !strings.Contains(s, `"cacheHitPct":60`) {
			t.Fatalf("SSE usage 帧缺少缓存字段: %s", s)
		}
	default:
		t.Fatal("期望 SSE 客户端收到 usage 帧")
	}
	h.eventSink(core.Event{
		Kind: core.EvUsage,
		Turn: 2,
		Usage: &core.UsageInfo{
			InputTokens:     1000,
			OutputTokens:    100,
			CacheReadTokens: 800,
			CacheHit:        true,
		},
	})
	if got := h.state().CacheHitPct; got != 80 {
		t.Fatalf("最近一步命中率期望 80，实得 %d", got)
	}
	h.mu.Lock()
	turnIn, turnCache := h.turnInputTokens, h.turnCacheRead
	h.mu.Unlock()
	if turnIn != 2000 || turnCache != 1400 || core.CacheHitPercent(turnIn, turnCache) != 70 {
		t.Fatalf("本轮累计缓存命中异常: in=%d cache=%d pct=%d", turnIn, turnCache, core.CacheHitPercent(turnIn, turnCache))
	}
}
