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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 用 mock 模型强制发出指定工具调用，返回 happy 的完整输出。
func runForcedToolCall(t *testing.T, tool, args string, extraFlags ...string) string {
	t.Helper()
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
