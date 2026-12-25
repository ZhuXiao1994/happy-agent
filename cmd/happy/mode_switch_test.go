//go:build e2e

package main

// 模式切换必须保留对话历史。
// 真实 bug：/mode 切换后模型忘记了之前说过的话（rebuild 用了启动时的 restored 而非当前历史）。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestModeSwitchKeepsHistory(t *testing.T) {
	var msgCounts []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		buf := make([]byte, 1<<20)
		n, _ := r.Body.Read(buf)
		body := string(buf[:n])
		msgCounts = append(msgCounts, strings.Count(body, `"role"`))

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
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

	cmd := exec.CommandContext(cmdCtx, bin, "--workspace", t.TempDir(), "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_TEST_HOME="+t.TempDir(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"NO_COLOR=1",
	)
	cmd.Stdin = strings.NewReader("第一句话\n第二句话\n/mode plan\n第三句话\n/quit\n")
	cmd.CombinedOutput()

	if len(msgCounts) < 3 {
		t.Fatalf("应有 3 次请求，实得 %d", len(msgCounts))
	}
	// 第三次请求（切模式后）的消息数必须 >= 第二次，说明历史没丢
	if msgCounts[2] < msgCounts[1] {
		t.Fatalf("切模式后历史丢失：第2次 %d 条，第3次 %d 条", msgCounts[1], msgCounts[2])
	}
	t.Logf("各次请求消息数：%v", msgCounts)
}
