// Package mcp 实现 MCP（Model Context Protocol）客户端（docs/09）。
// 自己实现 JSON-RPC over stdio，不依赖外部 SDK：
// 协议本身很小，自研可控且零依赖。
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Tool 是 MCP server 暴露的工具。
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Server 描述一个 MCP server 配置。
//
// 传输方式二选一（docs/09 §2 / T2）：
//   - stdio：填 Command（+ Args/Env），拉起本地子进程。
//   - Streamable HTTP：填 URL（+ Headers），连接远程服务，不起子进程。
//
// 若 URL 非空则走 HTTP（忽略 Command）；否则走 stdio。Command 与 URL 都为空则报错。
type Server struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	// URL 是远程 MCP 服务的 Streamable HTTP 端点（如 https://host/mcp）。
	// 非空时走 HTTP 传输，不走 stdio（docs/09 §2 P1）。
	URL string `json:"url"`
	// Headers 是 HTTP 传输附加的请求头（如 Authorization: Bearer xxx）。
	Headers map[string]string `json:"headers"`
	Prefix  string            `json:"tool_prefix"` // 工具名前缀，默认用 Name
	Enabled bool              `json:"enabled"`
}

// jsonRPC 是 JSON-RPC 2.0 消息。
type jsonRPC struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("mcp error %d: %s", e.Code, e.Message) }

// Client 是一个已连接的 MCP server。
type Client struct {
	name string
	// tr 是底层传输（stdio 子进程 或 Streamable HTTP）。Client 只依赖这个抽象，
	// 不关心背后是子进程还是 HTTP 连接（T2）。
	tr Transport

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan jsonRPC

	tools []Tool
	done  chan struct{}
	err   error
	close sync.Once
}

// Transport 是 JSON-RPC 消息的收发抽象（docs/09 §2 / T2）。
//
// 两种实现：
//   - stdioTransport：本地子进程 stdin/stdout 换行分隔 JSON（P0，默认）。
//   - httpTransport：Streamable HTTP，POST JSON、响应可为 application/json 或
//     text/event-stream(SSE)（P1，远程服务）。
//
// Send 写出一条消息（不含分隔符，传输自己决定加换行/发 HTTP 请求）；
// Recv 阻塞读出一条完整消息。Client 的 readLoop 就是"循环 Recv 再分发"，
// 因此两种传输共用完全相同的上层逻辑。
type Transport interface {
	Recv() ([]byte, error)
	Send([]byte) error
	Close() error
}

// Connect 连接并初始化一个 MCP server（docs/09 §2）。
//
// 传输选择：
//   - s.URL 非空 → Streamable HTTP 远程传输（T2）；
//   - 否则 → stdio 本地子进程传输（默认）。
func Connect(ctx context.Context, s Server) (*Client, error) {
	if s.URL != "" {
		return connectHTTP(ctx, s)
	}
	return connectStdio(ctx, s)
}

// connectStdio 拉起本地子进程并通过 stdin/stdout 通信（P0，默认传输）。
func connectStdio(ctx context.Context, s Server) (*Client, error) {
	if s.Command == "" {
		return nil, fmt.Errorf("server %q 缺少 command（也未提供 url）", s.Name)
	}
	cmd := exec.Command(s.Command, s.Args...)
	// 环境变量隔离：只传配置里声明的（docs/09 §7）
	cmd.Env = buildEnv(s.Env)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// stderr 不能污染 TUI，但**也不能丢**。
	//
	// 真实缺陷（里程碑 78）：原来是 cmd.Stderr = nil，导致 server 起不来时
	// 用户只看到「server 已断开」。实测一个真实 MCP server 的失败原因是：
	//   npm error code EPERM
	//   npm error path C:\Users\<u>\AppData\Local\npm-cache\_cacache\tmp\...
	// 这条信息全被吞了，用户无从排查。
	//
	// 现在接一个环形缓冲：启动失败时回显最后若干行。
	stderr := &ringBuffer{maxLines: 20}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 %q 失败: %w", s.Name, err)
	}

	tr := &stdioTransport{
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdout, 1<<20),
		stderr: stderr,
	}
	return finishConnect(ctx, s.Name, tr)
}

// finishConnect 用给定传输建立 Client、启动读循环并做 initialize+list tools。
// stdio 与 HTTP 共用这一段（传输无关）。
func finishConnect(ctx context.Context, name string, tr Transport) (*Client, error) {
	c := &Client{
		name:    name,
		tr:      tr,
		pending: map[int64]chan jsonRPC{},
		done:    make(chan struct{}),
	}
	go c.readLoop()

	if err := c.initialize(ctx); err != nil {
		c.Close()
		// stdio 场景把 server 的 stderr 附在错误里，否则用户只能看到"已断开"。
		if st, ok := tr.(*stdioTransport); ok {
			if log := st.stderr.String(); log != "" {
				return nil, fmt.Errorf("%w\n  server 输出:\n%s", err, indentLines(log, "    "))
			}
		}
		return nil, err
	}
	return c, nil
}

// stdioTransport 是本地子进程传输：Send 往 stdin 写一行 JSON，Recv 从 stdout 读一行。
type stdioTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *ringBuffer
}

func (t *stdioTransport) Send(msg []byte) error {
	_, err := t.stdin.Write(append(msg, '\n'))
	return err
}

func (t *stdioTransport) Recv() ([]byte, error) {
	return t.stdout.ReadBytes('\n')
}

func (t *stdioTransport) Close() error {
	if t.cmd == nil {
		return nil
	}
	if t.stdin != nil {
		t.stdin.Close()
	}
	var err error
	if t.cmd.Process != nil {
		killTree(t.cmd)
		// Process.Wait 没有 context 版本；taskkill 超时放弃后，进程可能
		// 还没退出（高负载/杀软扫描时实测可拖到 40s）。这里再套一层
		// 3s 上限，避免 Connect 失败路径把整个启动/测试卡住。
		done := make(chan error, 1)
		go func() {
			_, werr := t.cmd.Process.Wait()
			done <- werr
		}()
		select {
		case err = <-done:
		case <-time.After(3 * time.Second):
			err = fmt.Errorf("等待 MCP server 进程退出超时")
		}
	}
	return err
}

// ringBuffer 只保留最近若干行，避免 server 狂刷日志吃内存。
type ringBuffer struct {
	mu       sync.Mutex
	lines    []string
	partial  string
	maxLines int
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.partial += string(p)
	for {
		idx := strings.IndexByte(r.partial, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(r.partial[:idx], "\r")
		r.partial = r.partial[idx+1:]
		if strings.TrimSpace(line) == "" {
			continue
		}
		r.lines = append(r.lines, line)
		if len(r.lines) > r.maxLines {
			r.lines = r.lines[len(r.lines)-r.maxLines:]
		}
	}
	return len(p), nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "\n")
}

// indentLines 给多行文本加统一缩进。
func indentLines(s, prefix string) string {
	parts := strings.Split(s, "\n")
	for i := range parts {
		parts[i] = prefix + parts[i]
	}
	return strings.Join(parts, "\n")
}

func buildEnv(extra map[string]string) []string {
	// 基础环境只保留必要项，避免泄露全部环境变量。
	//
	// 真实缺陷（里程碑 78）：最初只给了 PATH/SystemRoot/TEMP/HOME/USERPROFILE，
	// 结果 npx 启动的真实 MCP server 直接失败：
	//   npm error path C:\Users\<u>\npm-cache
	//   npm error errno EPERM
	// 因为缺 APPDATA 后 npm 回退了缓存目录。
	// 这些不是敏感信息，是**进程能正常启动的最低要求**。
	keep := []string{
		"PATH", "Path", "PATHEXT", // 命令解析
		"SystemRoot", "SYSTEMDRIVE", "windir", // Windows 系统路径
		"ComSpec",               // cmd.exe（npx / .cmd 包装器依赖）
		"TEMP", "TMP", "TMPDIR", // 临时目录
		"HOME", "USERPROFILE", // 用户主目录
		"APPDATA", "LOCALAPPDATA", // Windows 用户级缓存（npm/pnpm 等）
		"XDG_CACHE_HOME", "XDG_CONFIG_HOME", // Unix 对应项
		"LANG", "LC_ALL", // 编码/语言
	}
	base := []string{}
	seen := map[string]bool{}
	for _, k := range keep {
		if seen[k] {
			continue
		}
		seen[k] = true
		if v, ok := lookupEnv(k); ok {
			base = append(base, k+"="+v)
		}
	}
	for k, v := range extra {
		base = append(base, k+"="+v)
	}
	return base
}

// readLoop 读取 server 的 JSON-RPC 响应并按 id 分发。
func (c *Client) readLoop() {
	defer close(c.done)
	for {
		line, err := c.tr.Recv()
		if err != nil {
			c.fail(err)
			return
		}
		line = bytesTrimSpace(line)
		if len(line) == 0 {
			continue // HTTP 传输可能返回空体（如纯通知并被 202 接受）
		}
		var msg jsonRPC
		if json.Unmarshal(line, &msg) != nil {
			continue // 忽略无法解析的行
		}
		if msg.ID == nil {
			continue // server -> client 的通知，暂不处理
		}
		c.mu.Lock()
		ch, ok := c.pending[*msg.ID]
		delete(c.pending, *msg.ID)
		c.mu.Unlock()
		if ok {
			ch <- msg
		}
	}
}

// bytesTrimSpace 去掉首尾空白（含 \r\n），供 readLoop 判空。
func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	c.err = err
	pending := c.pending
	c.pending = map[int64]chan jsonRPC{}
	c.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

// call 发送请求并等待响应。
func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := atomic.AddInt64(&c.nextID, 1)
	msg := jsonRPC{JSONRPC: "2.0", ID: &id, Method: method}
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		msg.Params = b
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}

	ch := make(chan jsonRPC, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return nil, err
	}
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.tr.Send(data); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("写入失败: %w", err)
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		return nil, fmt.Errorf("server 已断开")
	case resp, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("server 已断开")
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	}
}

func (c *Client) initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name": "happy", "version": "0.1.0",
		},
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := c.call(cctx, "initialize", params); err != nil {
		return fmt.Errorf("initialize 失败: %w", err)
	}
	// 发送 initialized 通知（无 id）
	notif, _ := json.Marshal(jsonRPC{JSONRPC: "2.0", Method: "notifications/initialized"})
	_ = c.tr.Send(notif)

	// 拉取工具列表
	res, err := c.call(cctx, "tools/list", map[string]any{})
	if err != nil {
		// 没有 tools/list 能力的 server 不算错误
		return nil
	}
	var out struct {
		Tools []Tool `json:"tools"`
	}
	if json.Unmarshal(res, &out) == nil {
		c.tools = out.Tools
	}
	return nil
}

// Tools 返回该 server 提供的工具。
func (c *Client) Tools() []Tool { return c.tools }

// Name 返回 server 名。
func (c *Client) Name() string { return c.name }

// Call 调用一个工具。
func (c *Client) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = json.RawMessage(args)
	}
	res, err := c.call(ctx, "tools/call", params)
	if err != nil {
		return "", err
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return string(res), nil
	}
	var b []byte
	for _, c := range out.Content {
		if c.Type == "text" {
			b = append(b, c.Text...)
			b = append(b, '\n')
		}
	}
	text := string(b)
	if out.IsError {
		return "", fmt.Errorf("%s", text)
	}
	return text, nil
}

// Close 关闭连接：stdio 杀子进程树，HTTP 关闭闲置连接。
func (c *Client) Close() error {
	var err error
	c.close.Do(func() {
		if c.tr != nil {
			err = c.tr.Close()
		}
	})
	return err
}
