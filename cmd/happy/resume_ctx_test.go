//go:build e2e

package main

// 会话恢复必须包含工具调用记录。
// 真实缺陷：此前只落盘 user/assistant 文本，恢复后 agent 不知道自己读过什么，
// 会回答"我没有实际读取过这个文件"。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"happy-agent/internal/session"
)

func TestResumeRestoresToolContext(t *testing.T) {
	bin := happyBin(t)
	home := t.TempDir()
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "data.txt"), []byte("代号 ALPHA-7"), 0o644)

	var n int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			// 第一轮：调用 Read
			write(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Read","arguments":"{\"path\":\"data.txt\"}"}}]}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
		} else {
			// 只回答"已读完"，不复述内容
			write(`{"choices":[{"delta":{"content":"已读完"}}]}`)
			write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		}
		write(`[DONE]`)
	}))
	defer mock.Close()

	env := []string{
		"HAPPY_TEST_HOME=" + home,
		"HAPPY_BASE_URL=" + mock.URL,
		"HAPPY_MODEL=mock",
		"NO_COLOR=1",
	}

	// 第一轮：单次任务（建立会话）
	ctx, cancel := context.WithTimeout(context.Background(), e2eTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", ws, "--yolo", "读 data.txt，只回答已读完")
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("第一轮失败: %v\n%s", err, out)
	}

	// 检查落盘的记录里有没有工具调用
	var recs []session.Record
	filepath.Walk(home, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		data, e := os.ReadFile(p)
		if e != nil {
			return nil
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var r session.Record
			if json.Unmarshal([]byte(line), &r) == nil {
				recs = append(recs, r)
			}
		}
		return nil
	})

	var hasCall, hasResult, hasContent bool
	for _, r := range recs {
		switch r.T {
		case "tool_call":
			hasCall = true
		case "tool_result":
			hasResult = true
			if strings.Contains(r.Content, "ALPHA-7") {
				hasContent = true
			}
		}
	}
	if !hasCall {
		t.Error("会话记录里没有 tool_call")
	}
	if !hasResult {
		t.Error("会话记录里没有 tool_result")
	}
	if !hasContent {
		t.Error("tool_result 里没有保存实际文件内容（只存了摘要）")
	}
}
