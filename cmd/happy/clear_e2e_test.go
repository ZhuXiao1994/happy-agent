//go:build e2e

package main

import (
	"context"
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

// /clear 端到端（里程碑 221）：清空的是**当前会话的全部内容**——
//  1. 屏幕上旧对话消失、欢迎页保留；
//  2. 模型上下文里不再有旧对话（下一次请求只有新的一句）；
//  3. 磁盘上当前会话的 JSONL 也被截断（不含旧内容），且不新建会话文件。
func TestE2EClearSession(t *testing.T) {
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
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好的\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", t.TempDir(), "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL, "HAPPY_MODEL=mock",
		"HAPPY_TEST_HOME="+home, "NO_COLOR=1")
	cmd.Stdin = strings.NewReader("第一句暗号 ALPHA\n/clear\n第二句 BETA\n/quit\n")
	out, _ := cmd.CombinedOutput()
	text := string(out)

	if !strings.Contains(text, "已清空当前会话") {
		t.Fatalf("输出里应有清空提示\n输出:\n%s", text)
	}

	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("/clear 不应触发模型调用：应有 2 次请求（两句各一轮），实得 %d\n输出:\n%s", len(got), text)
	}
	if !strings.Contains(got[0], "ALPHA") {
		t.Errorf("第 1 次请求应含第一句内容\n请求:\n%s", got[0])
	}
	if strings.Contains(got[1], "ALPHA") {
		t.Errorf("/clear 之后模型不该再看到旧对话\n请求:\n%s", got[1])
	}
	if !strings.Contains(got[1], "BETA") {
		t.Errorf("第 2 次请求应含新的一句\n请求:\n%s", got[1])
	}
	if n := countRoleIn(got[1], "user"); n != 1 {
		t.Errorf("/clear 之后请求里应只有 1 条 user 消息，实得 %d", n)
	}
	if n := countRoleIn(got[1], "assistant"); n != 0 {
		t.Errorf("/clear 之后请求里不该有历史 assistant 消息，实得 %d", n)
	}

	// 磁盘：同一会话文件被截断，旧内容已删除。
	files, _ := filepath.Glob(filepath.Join(home, "projects", "*", "sessions", "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("应只有 1 个会话文件（/clear 不新建文件），实得 %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("读取会话文件: %v", err)
	}
	jsonl := string(data)
	if strings.Contains(jsonl, "ALPHA") {
		t.Errorf("清空后 JSONL 仍含旧内容:\n%s", jsonl)
	}
	if !strings.Contains(jsonl, "BETA") {
		t.Errorf("清空后新内容应写入同一个会话文件:\n%s", jsonl)
	}
}
