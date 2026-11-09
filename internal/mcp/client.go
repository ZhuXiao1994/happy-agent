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
type Server struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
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
	name   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan jsonRPC

	tools []Tool
	done  chan struct{}
	err   error
	close sync.Once
}

// Connect 启动并初始化一个 MCP server（stdio 传输）。
func Connect(ctx context.Context, s Server) (*Client, error) {
	if s.Command == "" {
		return nil, fmt.Errorf("server %q 缺少 command", s.Name)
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

	c := &Client{
		name:    s.Name,
		cmd:     cmd,
		stdin:   stdin,
		stdout:  bufio.NewReaderSize(stdout, 1<<20),
		pending: map[int64]chan jsonRPC{},
		done:    make(chan struct{}),
	}
	go c.readLoop()

	if err := c.initialize(ctx); err != nil {
		c.Close()
		// 把 server 的 stderr 附在错误里，否则用户只能看到"已断开"。
		if log := stderr.String(); log != "" {
			return nil, fmt.Errorf("%w\n  server 输出:\n%s", err, indentLines(log, "    "))
		}
		return nil, err
	}
	return c, nil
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
		line, err := c.stdout.ReadBytes('\n')
		if err != nil {
			c.fail(err)
			return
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

	if _, err := c.stdin.Write(append(data, '\n')); err != nil {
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
	c.stdin.Write(append(notif, '\n'))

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

// Close 关闭连接并杀掉子进程树。
func (c *Client) Close() error {
	var err error
	c.close.Do(func() {
		if c.stdin != nil {
			c.stdin.Close()
		}
		if c.cmd != nil && c.cmd.Process != nil {
			killTree(c.cmd)
			_, err = c.cmd.Process.Wait()
		}
	})
	return err
}
