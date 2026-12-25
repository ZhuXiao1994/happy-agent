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

// /export 端到端：真实 REPL 里跑一轮对话，再导出，断言文件里有两边内容。
//
// 单元测试覆盖了渲染与命令分发，这里补的是**装配**：
// liveSession.ExportRecords → session.Writer.Records → 文件。
func TestE2EExportSession(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		write := func(s string) {
			fmt.Fprintf(w, "data: %s\n\n", s)
			if fl != nil {
				fl.Flush()
			}
		}
		write(`{"choices":[{"delta":{"content":"这是回答"}}]}`)
		write(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		write(`{"usage":{"prompt_tokens":5,"completion_tokens":3}}`)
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
	cmd := exec.CommandContext(ctx, bin, "--workspace", ws, "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL,
		"HAPPY_MODEL=mock",
		"HAPPY_TEST_HOME="+t.TempDir(),
		"NO_COLOR=1",
	)
	// 故意用**全角斜杠**（中文输入法常见）：必须被规范化成命令，
	// 不能被当成用户消息发给模型（否则模型会去用 Bash/Write，触发权限框）。
	cmd.Stdin = strings.NewReader("你好，导出测试\n／export md \"" + ws + "\"\n/quit\n")
	out, _ := cmd.CombinedOutput()
	text := string(out)

	if !strings.Contains(text, "已导出") {
		t.Fatalf("输出里应有导出成功提示\n输出:\n%s", text)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("模型应只被调用 1 次（导出是本地命令），实际 %d 次\n输出:\n%s", got, text)
	}
	files, _ := filepath.Glob(filepath.Join(ws, "happy-export-*.md"))
	if len(files) != 1 {
		t.Fatalf("应在指定目录生成 1 个导出文件，实得 %v\n输出:\n%s", files, text)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("读取导出文件: %v", err)
	}
	md := string(data)
	for _, want := range []string{"# happy 会话导出", "你好，导出测试", "这是回答", "mock"} {
		if !strings.Contains(md, want) {
			t.Errorf("导出内容应含 %q，实际:\n%s", want, md)
		}
	}
	t.Logf("✓ 会话已导出: %s（%d 字节）", files[0], len(data))
}

// /export 不带路径：必须导出到**程序所在目录**（不是工作区）。
//
// 把 happy.exe 复制到临时目录再运行，避免往仓库根目录写文件。
func TestE2EExportDefaultDirIsProgramDir(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	src := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}
	progDir := t.TempDir()
	bin := filepath.Join(progDir, "happy.exe")
	if err := copyFileForTest(src, bin); err != nil {
		t.Fatalf("复制二进制: %v", err)
	}

	ws := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", ws, "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL, "HAPPY_MODEL=mock", "HAPPY_TEST_HOME="+t.TempDir(), "NO_COLOR=1")
	cmd.Stdin = strings.NewReader("你好\n/export\n/quit\n")
	out, _ := cmd.CombinedOutput()

	files, _ := filepath.Glob(filepath.Join(progDir, "happy-export-*.md"))
	if len(files) != 1 {
		t.Fatalf("默认应导出到程序目录 %s，实得 %v\n输出:\n%s", progDir, files, string(out))
	}
	if wsFiles, _ := filepath.Glob(filepath.Join(ws, "happy-export-*")); len(wsFiles) != 0 {
		t.Errorf("不应导出到工作区，实得 %v", wsFiles)
	}
}

func copyFileForTest(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o755)
}

// /export <path>.json 端到端：JSON 可被程序解析，且包含 user/assistant 记录。
func TestE2EExportSessionJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"答案\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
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
	cmd := exec.CommandContext(ctx, bin, "--workspace", ws, "--yolo")
	cmd.Env = append(os.Environ(),
		"HAPPY_BASE_URL="+srv.URL, "HAPPY_MODEL=mock", "HAPPY_TEST_HOME="+t.TempDir(), "NO_COLOR=1")
	cmd.Stdin = strings.NewReader("问题\n/export json dump.json\n/export csv dump.csv\n/quit\n")
	out, _ := cmd.CombinedOutput()

	path := filepath.Join(ws, "dump.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("应生成 dump.json: %v\n输出:\n%s", err, string(out))
	}
	got := string(data)
	if !strings.Contains(got, `"format": "happy-session-export/1"`) ||
		!strings.Contains(got, `"kind": "user"`) ||
		!strings.Contains(got, `"kind": "assistant"`) {
		t.Fatalf("JSON 导出内容不对:\n%s", got)
	}

	csvData, err := os.ReadFile(filepath.Join(ws, "dump.csv"))
	if err != nil {
		t.Fatalf("应生成 dump.csv: %v\n输出:\n%s", err, string(out))
	}
	csvText := string(csvData)
	if !strings.HasPrefix(csvText, "index,kind,tool,args,text,content,is_error,reason,at") {
		t.Fatalf("CSV 表头不对:\n%s", csvText)
	}
	if !strings.Contains(csvText, "user") || !strings.Contains(csvText, "assistant") {
		t.Fatalf("CSV 应含 user/assistant 行:\n%s", csvText)
	}
}
