//go:build e2e

package main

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
	"testing"
	"time"
)

// /new 端到端（里程碑 218）：清掉的是**模型上下文**，不只是屏幕。
//
// 断言第二次请求里既没有第一句的内容，user 消息也只有一条——
// 防止 /new 只刷新界面、历史却还在发送。
func TestE2ENewClearsModelContext(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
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
		"HAPPY_BASE_URL="+srv.URL, "HAPPY_MODEL=mock",
		"HAPPY_TEST_HOME="+t.TempDir(), "NO_COLOR=1")
	cmd.Stdin = strings.NewReader("第一句暗号 ALPHA\n/new\n第二句 BETA\n/quit\n")
	out, _ := cmd.CombinedOutput()

	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("应有 2 次模型请求，实得 %d 次\n输出:\n%s", len(got), string(out))
	}
	if !strings.Contains(got[0], "ALPHA") {
		t.Errorf("第 1 次请求应含第一句内容\n请求:\n%s", got[0])
	}
	if strings.Contains(got[1], "ALPHA") {
		t.Errorf("/new 之后模型不该再看到之前的对话\n请求:\n%s", got[1])
	}
	if !strings.Contains(got[1], "BETA") {
		t.Errorf("第 2 次请求应含新的一句\n请求:\n%s", got[1])
	}
	if n := countRoleIn(got[1], "user"); n != 1 {
		t.Errorf("/new 之后请求里应只有 1 条 user 消息，实得 %d\n请求:\n%s", n, got[1])
	}
	if n := countRoleIn(got[1], "assistant"); n != 0 {
		t.Errorf("/new 之后请求里不该有历史 assistant 消息，实得 %d\n请求:\n%s", n, got[1])
	}
}

// countRoleIn 数请求体 messages 里某个 role 的条数。
func countRoleIn(body, role string) int {
	var req struct {
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
	if json.Unmarshal([]byte(body), &req) != nil {
		return -1
	}
	n := 0
	for _, m := range req.Messages {
		if m.Role == role {
			n++
		}
	}
	return n
}
