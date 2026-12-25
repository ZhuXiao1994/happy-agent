//go:build e2e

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
	"sync/atomic"
	"testing"
	"time"
)

// 上下文窗口探针端到端（里程碑 222）：
//
//  1. 启动：配置里没有 context_window，用 /models 元数据探到 m1=64000 → 底栏 /64k；
//  2. /model m2：探到 m2=1,000,000 → 底栏 /1.0M；
//  3. 再次 /model m2（同一模型）：仍重新探测，网关这次回 2,000,000 → 底栏 /2.0M，
//     并提示"模型已是 m2（已重新探测上下文窗口）"而不是报错。
//
// 三次探测各发一次 /models 请求，共 3 次。
func TestE2EContextWindowProbed(t *testing.T) {
	var capsCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			n := atomic.AddInt32(&capsCalls, 1)
			m2 := 1000000
			if n >= 3 {
				m2 = 2000000 // 第三次（同模型重选）换个数，证明真的重新探了
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w,
				`{"data":[{"id":"m1","context_length":64000},{"id":"m2","context_length":%d}]}`, m2)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2}}\n\n")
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
	cmd := exec.CommandContext(ctx, bin, "--workspace", t.TempDir())
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=m1",
		"HAPPY_API_KEY=k",
		"HAPPY_TEST_HOME="+t.TempDir(),
		"NO_COLOR=1",
	)
	cmd.Stdin = strings.NewReader("第一轮\n/model m2\n/model m2\n/quit\n")
	out, _ := cmd.CombinedOutput()
	text := string(out)

	if !strings.Contains(text, "/64k") {
		t.Errorf("启动探针应把 m1 的 64000 显示为上下文上限（/64k）\n输出:\n%s", text)
	}
	if !strings.Contains(text, "/1.0M") {
		t.Errorf("/model m2 后应显示探到的 /1.0M\n输出:\n%s", text)
	}
	if !strings.Contains(text, "/2.0M") {
		t.Errorf("再次 /model m2 应重新探测并显示 /2.0M\n输出:\n%s", text)
	}
	if !strings.Contains(text, "模型已是 m2") {
		t.Errorf("同模型重选应提示已重新探测，而不是报错\n输出:\n%s", text)
	}
	if strings.Contains(text, "切换模型失败") {
		t.Errorf("同模型重选不应报错\n输出:\n%s", text)
	}
	if got := atomic.LoadInt32(&capsCalls); got != 3 {
		t.Errorf("应恰好发 3 次 /models 探针（启动 + 两次 /model），实得 %d\n输出:\n%s", got, text)
	}
}
