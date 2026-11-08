//go:build e2e

package main

// 端到端验证：起一个本地 OpenAI 兼容 mock server，回放
// "先调用 Grep 找定义，再返回答案" 的两轮响应；
// 然后以 --root 指向本仓库运行 happy，断言输出包含工具执行与最终答案。
// 运行：go test -tags e2e ./cmd/happy -run TestE2E -v

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestE2E(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := atomic.AddInt32(&n, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		write := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s); if fl != nil { fl.Flush() } }

		if call == 1 {
			// 第一轮：调用 Grep 查找 "func main"
			write(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Grep","arguments":"{\"pattern\":\"func main\"}"}}]}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
		} else {
			// 第二轮：给出最终答案
			write(`{"choices":[{"delta":{"content":"入口在 "}}]}`)
			write(`{"choices":[{"delta":{"content":"cmd/happy/main.go 的 func main。"}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
			write(`{"usage":{"prompt_tokens":120,"completion_tokens":15}}`)
		}
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root)) // cmd/happy -> repo root
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	cmd := exec.Command(bin, "--root", root, "这个项目的入口在哪")
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"HAPPY_MODEL_UNUSED=x",
	)
	// 本地 mock 不需要 key，但 needsKey 对 127.0.0.1 返回 false
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("运行失败: %v\n%s", err, out)
	}
	s := string(out)
	if !strings.Contains(s, "Grep") {
		t.Fatalf("输出应包含工具调用 Grep:\n%s", s)
	}
	if !strings.Contains(s, "func main") {
		t.Fatalf("应包含最终答案:\n%s", s)
	}
	t.Logf("E2E 输出:\n%s", s)
}
