// Streamable HTTP 传输（docs/09 §2 P1 / T2）。
//
// MCP 的 Streamable HTTP 语义（规范 2025-03-26 / 2024-11-05 兼容版）：
//   - 客户端每条消息 POST 到同一端点（如 https://host/mcp），body 是单条 JSON-RPC；
//   - 服务端对"仅通知/响应"通常返回 202 Accepted（空体）；
//   - 对"请求"可返回：
//     1) Content-Type: application/json  → body 直接是 JSON-RPC 响应；
//     2) Content-Type: text/event-stream → body 是 SSE 流，每个 `data:` 行是一条 JSON-RPC。
//     我们兼容这两种（部分实现还会在 JSON 响应里带 Mcp-Session-Id 头，需回传）；
//   - 若响应头带 Mcp-Session-Id，则在后续请求里原样回传，维持会话。
//
// 与 stdio 的区别：HTTP 是"请求-响应"式，一次 POST 自带响应；但服务端也可能通过
// 独立的 GET SSE 流主动推送消息。为保持与 Client.readLoop（循环 Recv）一致，
// 这里把"每次 POST 收到的响应消息"塞进一个内部队列，Recv 从队列取。
// 这样 readLoop 完全不用改，仍然"循环 Recv 再按 id 分发"。
//
// 简化取舍（v1）：
//   - 不实现服务端主动推送的独立 GET SSE 流（绝大多数工具调用不需要）；
//   - 每个请求一个 POST，响应体解析后按 JSON-RPC 消息逐条投递。
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// httpTransport 实现 Transport，走 Streamable HTTP。
type httpTransport struct {
	url     string
	headers map[string]string
	client  *http.Client

	mu        sync.Mutex
	sessionID string // 服务端下发的 Mcp-Session-Id（若有）
	queue     [][]byte
	notify    chan struct{} // queue 非空 / 关闭时唤醒 Recv
	closed    bool
	err       error
}

// connectHTTP 连接一个远程 MCP server（Streamable HTTP）。
func connectHTTP(ctx context.Context, s Server) (*Client, error) {
	if s.URL == "" {
		return nil, fmt.Errorf("server %q 缺少 url", s.Name)
	}
	tr := &httpTransport{
		url:     s.URL,
		headers: s.Headers,
		notify:  make(chan struct{}, 1),
		client: &http.Client{
			// 不给全局超时：单条请求的超时由 context 控制（Client.call 带 ctx）。
			// 但连接建立/响应头阶段给一个上限，避免卡死。
			Transport: &http.Transport{
				ResponseHeaderTimeout: 60 * time.Second,
			},
		},
	}
	return finishConnect(ctx, s.Name, tr)
}

// Send 把一条 JSON-RPC 消息 POST 出去，并把响应体里解析出的消息投进队列。
func (t *httpTransport) Send(msg []byte) error {
	req, err := http.NewRequest(http.MethodPost, t.url, bytes.NewReader(msg))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	t.mu.Lock()
	if t.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", t.sessionID)
	}
	t.mu.Unlock()

	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("HTTP 请求失败: %w", err)
	}
	defer resp.Body.Close()

	// 回传会话 id（若有）。
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		t.mu.Lock()
		t.sessionID = sid
		t.mu.Unlock()
	}

	// 202 Accepted：仅有通知/响应被接受，无 body。
	if resp.StatusCode == http.StatusAccepted {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	ct := resp.Header.Get("Content-Type")
	switch {
	case strings.Contains(ct, "text/event-stream"):
		if err := t.readSSE(resp.Body); err != nil {
			return err
		}
	default:
		// application/json（或未声明）：整个 body 是一条（或多条用换行分隔的）消息。
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(data)) > 0 {
			t.enqueue(data)
		}
	}
	return nil
}

// readSSE 解析 SSE 流：累积每个事件的 data 行（多行以 \n 拼接），遇到空行即为一个事件，
// 把事件 data 作为一条消息入队。注释行（以 : 开头）忽略。
func (t *httpTransport) readSSE(r io.Reader) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	var dataLines []string
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		if strings.TrimSpace(payload) != "" {
			t.enqueue([]byte(payload))
		}
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			flush() // 事件边界
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue // SSE 注释/心跳
		}
		if strings.HasPrefix(line, "data:") {
			v := strings.TrimPrefix(line, "data:")
			v = strings.TrimPrefix(v, " ") // SSE 规范：data: 后一个可选空格
			dataLines = append(dataLines, v)
		}
		// event:/id:/retry: 等字段对 JSON-RPC 分发无意义，忽略。
	}
	flush() // 处理最后一个未以空行结尾的事件
	return sc.Err()
}

// enqueue 把一条消息放入队列并唤醒等待中的 Recv。
func (t *httpTransport) enqueue(msg []byte) {
	if len(bytes.TrimSpace(msg)) == 0 {
		return
	}
	t.mu.Lock()
	t.queue = append(t.queue, msg)
	t.mu.Unlock()
	select {
	case t.notify <- struct{}{}:
	default:
	}
}

// Recv 从队列取一条消息；队列空则阻塞，直到有消息、传输关闭或出错。
func (t *httpTransport) Recv() ([]byte, error) {
	for {
		t.mu.Lock()
		if len(t.queue) > 0 {
			msg := t.queue[0]
			t.queue = t.queue[1:]
			t.mu.Unlock()
			return msg, nil
		}
		if t.closed {
			err := t.err
			t.mu.Unlock()
			if err == nil {
				err = io.EOF
			}
			return nil, err
		}
		t.mu.Unlock()

		// 阻塞等待唤醒信号。
		<-t.notify
	}
}

// Close 关闭传输：标记关闭并唤醒所有等待者。
func (t *httpTransport) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.mu.Unlock()
	select {
	case t.notify <- struct{}{}:
	default:
	}
	return nil
}
