package main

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
	"time"
)

// 端到端：流中途断开时，用户应看到已收到的内容 + 不完整提示。
func TestE2EMidStreamDisconnect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 启动时的 /models 上下文探针不是聊天请求，不参与流中断模拟。
		if strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/models") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"这是模型已经写出的\"}}]}\n\n")
		if fl != nil {
			fl.Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"一段文字\"}}]}\n\n")
		if fl != nil {
			fl.Flush()
		}
		// 直接断开，无 finish_reason
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 build: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", t.TempDir(), "--yolo", "写点东西")
	cmd.Env = append(os.Environ(),
		"HAPPY_TEST_HOME="+t.TempDir(),
		"HAPPY_BASE_URL="+srv.URL, "HAPPY_MODEL=mock", "NO_COLOR=1")
	out, _ := cmd.CombinedOutput()
	s := string(out)

	if !strings.Contains(s, "这是模型已经写出的") {
		t.Fatalf("应保留已收到的内容:\n%s", s)
	}
	if !strings.Contains(s, "不完整") && !strings.Contains(s, "未收到 finish_reason") {
		t.Fatalf("应提示回答不完整:\n%s", s)
	}
	t.Logf("输出:\n%s", s)
}
