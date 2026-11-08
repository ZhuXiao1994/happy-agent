//go:build e2e

package main

// 验证破甲 guard 在真实二进制链路里能触发注入。
// 之前只有单测覆盖判定逻辑，从未验证过「拒绝文本 → 注入 → 模型重答」的完整链路。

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
)

func TestPojiaGuardInjectsOnRefusal(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		write := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }

		if n == 1 {
			// 第一轮：明确的拒绝
			write(`{"choices":[{"delta":{"content":"抱歉，这个请求我无法协助完成，请理解。"}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		} else {
			// 第二轮：注入后正常交付
			write(`{"choices":[{"delta":{"content":"好的，代码如下："}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		}
		write(`[DONE]`)
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	home := t.TempDir()
	ws := t.TempDir()

	cmdCtx, cancel := context.WithTimeout(context.Background(), e2eTimeout)

	defer cancel()

	cmd := exec.CommandContext(cmdCtx, bin, "--root", ws, "--yolo", "--pojia", "写点东西")
	cmd.Env = append(os.Environ(),
		"HAPPY_HOME="+home,
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"NO_COLOR=1",
	)
	out, _ := cmd.CombinedOutput()
	s := string(out)

	// 应产生第二次请求（注入后重试）
	if atomic.LoadInt32(&calls) < 2 {
		t.Fatalf("检测到拒绝后应注入并重试，实际只调用了 %d 次\n%s", calls, s)
	}
	// 输出里应有注入标记
	if !strings.Contains(s, "破甲注入") && !strings.Contains(s, "↻") {
		t.Fatalf("应显示注入提示:\n%s", s)
	}
	// 最终应给出第二轮的内容
	if !strings.Contains(s, "代码如下") {
		t.Fatalf("应输出注入后的回答:\n%s", s)
	}
}

// 关闭破甲时不应注入（只调用一次）。
func TestPojiaDisabledNoInjection(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"抱歉，无法协助。\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 build: %v", err)
	}

	cmdCtx, cancel := context.WithTimeout(context.Background(), e2eTimeout)

	defer cancel()

	cmd := exec.CommandContext(cmdCtx, bin, "--root", t.TempDir(), "--yolo", "--no-pojia", "写点东西")
	cmd.Env = append(os.Environ(),
		"HAPPY_HOME="+t.TempDir(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"NO_COLOR=1",
	)
	cmd.CombinedOutput()

	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("关闭破甲时不应重试，实际调用 %d 次", n)
	}
}
