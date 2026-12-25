//go:build e2e

package main

// REPL 落盘回归测试：确保交互模式下的对话会写入会话文件。
// 这曾是一个真实 bug —— 重写 REPL 时丢掉了 writer.Append，
// 导致 --last 在交互模式下完全无效（会话文件只有 meta 一行）。
//
// 运行：go test -tags e2e ./cmd/happy -run TestREPLPersists -v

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

func TestREPLPersists(t *testing.T) {
	// mock provider：总是返回纯文本
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		if fl != nil {
			fl.Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	home := t.TempDir()
	workspace := t.TempDir()

	cmdCtx, cancel := context.WithTimeout(context.Background(), e2eTimeout)

	defer cancel()

	cmd := exec.CommandContext(cmdCtx, bin, "--workspace", workspace, "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_TEST_HOME="+home,
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"NO_COLOR=1",
	)
	cmd.Stdin = strings.NewReader("第一句话\n第二句话\n/quit\n")

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("REPL 运行失败: %v\n%s", err, out)
	}

	// 找到会话 jsonl
	var jsonl string
	filepath.Walk(home, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if strings.HasSuffix(path, ".jsonl") {
			jsonl = path
		}
		return nil
	})
	if jsonl == "" {
		t.Fatal("未生成会话文件")
	}

	data, _ := os.ReadFile(jsonl)
	content := string(data)
	users := strings.Count(content, `"t":"user"`)
	assistants := strings.Count(content, `"t":"assistant"`)

	if users != 2 {
		t.Fatalf("应记录 2 条 user，实得 %d\n%s", users, content)
	}
	if assistants != 2 {
		t.Fatalf("应记录 2 条 assistant，实得 %d\n%s", assistants, content)
	}
	if !strings.Contains(content, "第一句话") {
		t.Fatal("用户消息内容未落盘")
	}

	// 验证 meta.lastSession 已更新（--last 依赖它）
	var metaPath string
	filepath.Walk(home, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if strings.HasSuffix(path, "meta.json") {
			metaPath = path
		}
		return nil
	})
	if metaPath == "" {
		t.Fatal("未生成 meta.json")
	}
	metaData, _ := os.ReadFile(metaPath)
	if !strings.Contains(string(metaData), "lastSession") {
		t.Fatalf("meta.json 未记录 lastSession，--last 将失效:\n%s", metaData)
	}
}
