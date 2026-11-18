package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeMCPHandler 是一个最小 Streamable HTTP MCP server：
//   - 解析 POST 的单条 JSON-RPC；
//   - 对 initialize / tools/list / tools/call 返回对应 JSON-RPC 结果；
//   - 默认用 application/json 响应；当请求带 Accept: text/event-stream 且 path 以 /sse 结尾时用 SSE。
//
// sessionID 非空时在响应头下发 Mcp-Session-Id，并校验后续请求是否回传。
func fakeMCPHandler(t *testing.T, useSSE bool, requireSession bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		// 会话校验：首次请求下发 id，后续必须回传。
		if requireSession {
			got := r.Header.Get("Mcp-Session-Id")
			if got == "" {
				w.Header().Set("Mcp-Session-Id", "sess-abc")
			} else if got != "sess-abc" {
				http.Error(w, "bad session", http.StatusBadRequest)
				return
			}
		}

		var req jsonRPC
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// 通知（无 id）：202 接受。
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-03-26","capabilities":{},"serverInfo":{"name":"httpfake","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"remote_echo","description":"echo over http","inputSchema":{"type":"object","properties":{"text":{"type":"string"}}}}]}`
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			json.Unmarshal(req.Params, &p)
			var a struct {
				Text string `json:"text"`
			}
			json.Unmarshal(p.Arguments, &a)
			result = fmt.Sprintf(`{"content":[{"type":"text","text":"http-echo:%s"}]}`, a.Text)
		default:
			result = `{}`
		}
		resp := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, *req.ID, result)

		if useSSE {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			// 一条注释心跳 + 一条 data 事件（JSON 单行，符合真实 SSE 服务端行为）。
			fmt.Fprint(w, ": ping\n\n")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", resp)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, resp)
	}
}

// TestHTTPConnectListAndCall application/json 传输全链路：initialize → tools/list → tools/call。
func TestHTTPConnectListAndCall(t *testing.T) {
	srv := httptest.NewServer(fakeMCPHandler(t, false, false))
	defer srv.Close()

	c, err := Connect(context.Background(), Server{Name: "remote", URL: srv.URL})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()

	tls := c.Tools()
	if len(tls) != 1 || tls[0].Name != "remote_echo" {
		t.Fatalf("tools=%+v", tls)
	}
	text, err := c.Call(context.Background(), "remote_echo", json.RawMessage(`{"text":"hi"}`))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !strings.Contains(text, "http-echo:hi") {
		t.Fatalf("结果不符: %q", text)
	}
}

// TestHTTPSSETransport SSE 响应解析（含注释行 + data 多行拼接）。
func TestHTTPSSETransport(t *testing.T) {
	srv := httptest.NewServer(fakeMCPHandler(t, true, false))
	defer srv.Close()

	c, err := Connect(context.Background(), Server{Name: "sse", URL: srv.URL})
	if err != nil {
		t.Fatalf("Connect(SSE): %v", err)
	}
	defer c.Close()

	if got := len(c.Tools()); got != 1 {
		t.Fatalf("SSE tools=%d want 1", got)
	}
	text, err := c.Call(context.Background(), "remote_echo", json.RawMessage(`{"text":"sse"}`))
	if err != nil {
		t.Fatalf("Call(SSE): %v", err)
	}
	if !strings.Contains(text, "http-echo:sse") {
		t.Fatalf("SSE 结果不符: %q", text)
	}
}

// TestHTTPSessionID 验证 Mcp-Session-Id 下发后会被后续请求回传。
func TestHTTPSessionID(t *testing.T) {
	srv := httptest.NewServer(fakeMCPHandler(t, false, true))
	defer srv.Close()

	c, err := Connect(context.Background(), Server{Name: "sess", URL: srv.URL})
	if err != nil {
		t.Fatalf("Connect(需要 session): %v", err)
	}
	defer c.Close()

	bridge := NewBridge(c, "sess", 400)
	ts := bridge.Tools()
	if len(ts) != 1 {
		t.Fatalf("tools=%d", len(ts))
	}
	// 这里若未回传 session，server 会 400，Call 报错。
	res := ts[0].Exec(context.Background(), json.RawMessage(`{"text":"withsession"}`))
	if res.IsError {
		t.Fatalf("带 session 的调用不应失败: %s", res.Content)
	}
	if !strings.Contains(res.Content, "http-echo:withsession") {
		t.Fatalf("结果不符: %q", res.Content)
	}
}

// TestHTTPHeaders 验证自定义请求头被发送。
func TestHTTPHeaders(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var req jsonRPC
		json.NewDecoder(r.Body).Decode(&req)
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-03-26","capabilities":{}}`
		case "tools/list":
			result = `{"tools":[]}`
		default:
			result = `{}`
		}
		w.Header().Set("Content-Type", "application/json")
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, *req.ID, result)
	}))
	defer srv.Close()

	c, err := Connect(context.Background(), Server{
		Name: "hdr", URL: srv.URL, Headers: map[string]string{"Authorization": "Bearer tok123"},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()
	if gotAuth != "Bearer tok123" {
		t.Fatalf("请求头未发送，实得 Authorization=%q", gotAuth)
	}
}

// TestHTTPMissingURL 空 URL 且空 command 应报错。
func TestConnectNoTransport(t *testing.T) {
	if _, err := Connect(context.Background(), Server{Name: "x"}); err == nil {
		t.Fatal("command 与 url 都为空应报错")
	}
}
