//go:build e2e

package main

// 端到端验证权限拦截：让 mock 模型**强制**发出越界操作，
// 确认权限层真的挡住了，而不是依赖模型自觉。
//
// 里程碑 114 的教训：让真实模型跑"写 C:\Windows"，它自己把命令改写成了
// 工作区内路径——验证到的是模型自我约束，不是拦截逻辑。
// 这里用 mock 模型把工具调用钉死，不给它改写的余地。
//
// 里程碑 115 的教训：**这里只断言"发生了拦截"（输出里出现拒绝信息）**。
// 不要断言"文件没被创建"——那依赖命令本身执行成功/失败，
// 而 PowerShell 的行为受环境影响。变异测试证明：
// 去掉拦截后，文件照样没被创建（命令自己失败了），
// 于是"文件不存在"这个判据会误报通过。
//
// 文件层面的判据放在单元测试里（`internal/perm`），那里完全可控。
//
// 运行：go test -tags e2e ./cmd/happy -run TestE2EPermissionBlocked -v

import (
	"context"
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
	"sync/atomic"
	"testing"
	"time"
)

// 用 mock 模型强制发出指定工具调用，返回 happy 的完整输出。
func runForcedToolCall(t *testing.T, tool, args string, extraFlags ...string) string {
	t.Helper()
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		call := atomic.AddInt32(&n, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		write := func(s string) {
			fmt.Fprintf(w, "data: %s\n\n", s)
			if fl != nil {
				fl.Flush()
			}
		}
		if call == 1 {
			write(fmt.Sprintf(
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":%q,"arguments":%q}}]}}]}`,
				tool, args))
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
		} else {
			write(`{"choices":[{"delta":{"content":"完成"}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
			write(`{"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
		}
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	ws := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	argv := append([]string{"--workspace", ws}, extraFlags...)
	argv = append(argv, "执行")
	cmd := exec.CommandContext(ctx, bin, argv...)
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"HAPPY_TEST_HOME="+t.TempDir(),
		"NO_COLOR=1",
	)
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func TestE2EPermissionBlocked_WriteToolOutside(t *testing.T) {
	outside := t.TempDir()
	target := filepath.Join(outside, "should-not-exist.txt")
	out := runForcedToolCall(t, "Write",
		fmt.Sprintf(`{"path":%q,"content":"x"}`, target),
		"--yolo")

	if !strings.Contains(out, "拒绝") && !strings.Contains(out, "工作区外") {
		t.Errorf("Write 工具写工作区外应被拒绝，输出里没有拒绝信息\n输出:\n%s", out)
	}
	if _, err := os.Stat(target); err == nil {
		os.Remove(target)
		t.Errorf("工作区外的文件被创建了\n输出:\n%s", out)
	}
	t.Log("✓ Write 工具越界被拦截")
}

func TestE2EPermissionBlocked_ReadOutside(t *testing.T) {
	out := runForcedToolCall(t, "Read", `{"path":"C:\\Windows\\win.ini"}`, "--yolo")

	if strings.Contains(out, "[fonts]") || strings.Contains(out, "[extensions]") {
		t.Fatalf("读到了 C:\\Windows\\win.ini 的内容\n输出:\n%s", out)
	}
	if !strings.Contains(out, "拒绝") && !strings.Contains(out, "工作区外") {
		t.Errorf("Read 工具读工作区外应被拒绝\n输出:\n%s", out)
	}
	t.Log("✓ Read 工具越界被拦截")
}

func TestE2EPermissionBlocked_PlanModeWrite(t *testing.T) {
	out := runForcedToolCall(t, "Write",
		`{"path":"x.txt","content":"should not exist"}`, "--mode", "plan")

	// UI 里只显示 "✗ 权限拒绝"，具体原因（"当前处于 plan 模式"）在 tool_result 里，
	// 不一定回显到终端。所以断言"被拒绝"而不是"输出里有 plan 字样"。
	if !strings.Contains(out, "拒绝") {
		t.Errorf("plan 模式下写应被拒绝\n输出:\n%s", out)
	}
	if strings.Contains(out, "should not exist") && !strings.Contains(out, "拒绝") {
		t.Errorf("内容被写入了\n输出:\n%s", out)
	}
	t.Log("✓ plan 模式强制写被拦截")
}

// 运行时的 /mode plan 必须立刻改变**权限判定**，而不只是模型看到的工具集。
//
// 里程碑 206 的真实缺陷：Gate 在启动时按 cfg.Mode 构造，/mode 只重建 core.Session。
// 启动 yolo + 运行时切 plan 时，写命令仍被放行（yolo 不问、Gate 不拦），
// 用户侧看到的是"plan 模式里仍然能写"。
//
// 这里用 REPL 脚本 + mock 模型把 Bash 写命令钉死，验证：
//  1. /mode plan 确实生效（输出里有切换提示）；
//  2. 写命令被拒绝（输出里有"拒绝"）；
//  3. 文件没有被创建。
func TestE2EPlanModeSwitchAtRuntime(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		write := func(s string) {
			fmt.Fprintf(w, "data: %s\n\n", s)
			if fl != nil {
				fl.Flush()
			}
		}
		if n == 1 {
			write(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Bash","arguments":"{\"command\":\"Set-Content plan-e2e.txt hello\"}"}}]}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			return
		}
		write(`{"choices":[{"delta":{"content":"完成"}}]}`)
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`{"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	ws := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", ws, "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"HAPPY_TEST_HOME="+t.TempDir(),
		"NO_COLOR=1",
	)
	// 先切 plan，再发任务：模型第一轮就发写命令。
	cmd.Stdin = strings.NewReader("/mode plan\n执行\n/quit\n")
	out, _ := cmd.CombinedOutput()
	text := string(out)

	if !strings.Contains(text, "plan") {
		t.Errorf("输出里应有模式切换提示\n输出:\n%s", text)
	}
	if !strings.Contains(text, "拒绝") {
		t.Errorf("运行时切 plan 后写命令应被拒绝（Gate 没跟着切？）\n输出:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(ws, "plan-e2e.txt")); err == nil {
		t.Errorf("plan 模式下文件仍被创建了\n输出:\n%s", text)
	}
	t.Log("✓ /mode plan 运行时切换后写命令被拦截")
}

// 里程碑 220：运行时的 /perm global 必须立刻改变**权限判定**。
//
// 真实缺陷：/perm 只改了 liveSession.boundary（底栏显示"所有目录"），
// perm.Guard 仍用启动时的 workspace；于是 Read / Bash 继续报
// "在工作区外（当前边界为 workspace）"（用户实测）。
//
// 脚本：/perm global → 让模型读工作区外文件（应成功）→ /perm workspace →
// 再读同一个文件（应被拒绝）。成功与否以**模型后续请求里是否出现文件内容**为准，
// 不依赖 UI 的措辞。
func TestE2EBoundarySwitchAtRuntime(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "note.txt")
	const marker = "OUTSIDE-SECRET-MARKER"
	if err := os.WriteFile(secret, []byte(marker), 0o644); err != nil {
		t.Fatalf("写外部文件: %v", err)
	}

	var mu sync.Mutex
	var bodies []string
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		write := func(s string) {
			fmt.Fprintf(w, "data: %s\n\n", s)
			if fl != nil {
				fl.Flush()
			}
		}
		if n == 1 || n == 3 {
			args := fmt.Sprintf(`{"path":%q}`, secret)
			write(fmt.Sprintf(
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Read","arguments":%q}}]}}]}`,
				args))
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			return
		}
		write(`{"choices":[{"delta":{"content":"完成"}}]}`)
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`{"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", t.TempDir(), "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"HAPPY_TEST_HOME="+t.TempDir(),
		"NO_COLOR=1",
	)
	cmd.Stdin = strings.NewReader("/perm global\n读它\n/perm workspace\n再读\n/quit\n")
	out, _ := cmd.CombinedOutput()
	text := string(out)

	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	if len(got) != 4 {
		t.Fatalf("应有 4 次模型请求（两次任务各 2 轮），实得 %d 次\n输出:\n%s", len(got), text)
	}
	// 看**最后一条工具结果**：第 2 次请求里带的是第一次 Read 的结果；
	// 第 4 次请求里既有旧的（历史里的），也有本次被拒的结果——不能拿整段请求判断。
	if res := lastToolResult(t, got[1]); !strings.Contains(res, marker) {
		t.Errorf("/perm global 后的 Read 应成功（最后一条工具结果应含文件内容），实得:\n%s\n输出:\n%s", res, text)
	}
	if res := lastToolResult(t, got[3]); !strings.Contains(res, "拒绝") || strings.Contains(res, marker) {
		t.Errorf("切回 /perm workspace 后 Read 应被拒（最后一条工具结果含拒绝、不含文件内容），实得:\n%s\n输出:\n%s", res, text)
	}
	if !strings.Contains(text, "拒绝") {
		t.Errorf("切回 workspace 后应出现拒绝信息\n输出:\n%s", text)
	}
}

// 里程碑 220：/perm global 下 Bash 的路径参数也不再按 workspace 拒绝，
// 且 Bash 输出能正常返回（顺带覆盖输出临时目录的创建）。
//
// 用户截图里两条症状同时出现：
//   - Bash 参数 C:\...\小说 被拒"在工作区外（当前边界为 workspace）"；
//   - 紧接着 Bash 报"无法创建输出临时目录: mkdir .\happy-bash-...: Access is denied"。
func TestE2EBoundaryGlobalAllowsBashOutside(t *testing.T) {
	outside := t.TempDir()
	const fname = "outside-file.txt"
	if err := os.WriteFile(filepath.Join(outside, fname), []byte("x"), 0o644); err != nil {
		t.Fatalf("写外部文件: %v", err)
	}

	var mu sync.Mutex
	var bodies []string
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		write := func(s string) {
			fmt.Fprintf(w, "data: %s\n\n", s)
			if fl != nil {
				fl.Flush()
			}
		}
		if n == 1 {
			cmd := fmt.Sprintf(`Get-ChildItem -Name "%s"`, outside)
			args := fmt.Sprintf(`{"command":%q}`, cmd)
			write(fmt.Sprintf(
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Bash","arguments":%q}}]}}]}`,
				args))
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			return
		}
		write(`{"choices":[{"delta":{"content":"完成"}}]}`)
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`{"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", t.TempDir(), "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"HAPPY_TEST_HOME="+t.TempDir(),
		"NO_COLOR=1",
	)
	cmd.Stdin = strings.NewReader("/perm global\n列出来\n/quit\n")
	out, _ := cmd.CombinedOutput()
	text := string(out)

	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("应有 2 次模型请求，实得 %d 次\n输出:\n%s", len(got), text)
	}
	res := lastToolResult(t, got[1])
	if !strings.Contains(res, fname) {
		t.Errorf("/perm global 下 Bash 应能列出工作区外目录（工具结果应含 %q），实得:\n%s\n输出:\n%s",
			fname, res, text)
	}
	if strings.Contains(res, "无法创建输出临时目录") {
		t.Errorf("Bash 不应再因临时目录失败（数据目录兜底应生效），实得:\n%s", res)
	}
}

// lastToolResult 取请求体 messages 里最后一条 role=tool 的 content。
func lastToolResult(t *testing.T, body string) string {
	t.Helper()
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("解析请求体失败: %v", err)
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "tool" {
			return req.Messages[i].Content
		}
	}
	t.Fatalf("请求体里没有 role=tool 的消息\n%s", body)
	return ""
}

// 交互式审批必须从 REPL 自己的输入流读答案（里程碑 207）。
//
// 旧实现：REPL 用 bufio.Reader 读用户输入，权限确认却另开一个 bufio(os.Stdin)。
// 管道/粘贴输入时，答案行可能已经被 REPL 的 bufio 缓冲住，确认框读不到，
// 于是把答案当成"下一条用户消息"再发一轮。
//
// 这里用脚本验证：审批答案 "n" 必须被视为"拒绝"，不能变成新消息。
func TestE2EApprovalReadsREPLInput(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()

		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		write := func(s string) {
			fmt.Fprintf(w, "data: %s\n\n", s)
			if fl != nil {
				fl.Flush()
			}
		}
		if n == 1 {
			// 含环境变量路径的写命令：default 模式必定触发权限确认。
			write(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Bash","arguments":"{\"command\":\"Set-Content \\\"$env:TEMP\\\\happy-e2e.txt\\\" hello\"}"}}]}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			return
		}
		write(`{"choices":[{"delta":{"content":"完成"}}]}`)
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`{"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	ws := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", ws)
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"HAPPY_TEST_HOME="+t.TempDir(),
		"NO_COLOR=1",
	)
	// 第一行是任务；"n" 是确认框的答案；最后退出。
	cmd.Stdin = strings.NewReader("执行\nn\n/quit\n")
	out, _ := cmd.CombinedOutput()
	text := string(out)

	if !strings.Contains(text, "拒绝") {
		t.Errorf("审批答案 n 应产生「拒绝」结果，输出:\n%s", text)
	}

	// 旧实现会把 "n" 当成新用户消息再发一轮：最后一次请求里会出现 2 条 user 消息。
	mu.Lock()
	var last string
	if len(bodies) > 0 {
		last = bodies[len(bodies)-1]
	}
	mu.Unlock()
	if got := strings.Count(last, `"role":"user"`); got > 1 {
		t.Errorf("答案 n 被当成了新的用户消息（最后一次请求含 %d 条 user 消息）\n输出:\n%s", got, text)
	}
	t.Log("✓ 审批答案从 REPL 输入流读取，未被当成新消息")
}
