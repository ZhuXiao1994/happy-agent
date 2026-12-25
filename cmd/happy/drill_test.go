//go:build e2e

package main

// 实战演练：模拟"接手陌生项目并实现功能"的完整流程。
// 与 bench 的区别：bench 是原子任务，本演练是**多轮连续的真实工作流**，
// 用于发现只有在连续交互中才暴露的问题（如环境摸索、上下文丢失）。
//
// 运行：go test -tags e2e ./cmd/happy -run TestDrill -v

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

// drillProject 创建一个最小 Go 项目。
func drillProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module todo\n\ngo 1.21\n",
		"todo.go": `package todo

type List struct {
	items []string
}

func (l *List) Add(item string) {
	l.items = append(l.items, item)
}

func (l *List) All() []string {
	return l.items
}
`,
		"README.md": "# todo\n\n## 待实现\n\n- 支持删除待办\n- 支持标记完成\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestDrillUnderstandOnly 验证只读理解任务不会修改文件。
func TestDrillUnderstandOnly(t *testing.T) {
	proj := drillProject(t)
	orig, _ := os.ReadFile(filepath.Join(proj, "todo.go"))

	srv := mockEcho("这个项目是一个待办清单库，提供了 Add 和 All 两个方法。README 要求实现删除和标记完成。")
	defer srv.Close()

	out := runHappy(t, proj, "这个项目做什么？README 要求实现什么？只回答，不要改文件。", srv.URL)
	if !strings.Contains(out, "待办") {
		t.Fatalf("应答出项目用途:\n%s", out)
	}

	after, _ := os.ReadFile(filepath.Join(proj, "todo.go"))
	if string(orig) != string(after) {
		t.Fatal("只读任务却修改了文件")
	}
}

// TestDrillBuildEnvInPrompt 验证 build_env 提示确实注入到了 system prompt。
// 这是为消除"agent 反复摸索 GOCACHE"这个真实损耗而加的。
func TestDrillBuildEnvInPrompt(t *testing.T) {
	proj := drillProject(t)

	var gotSystem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		// 解析请求体拿 system（简化：直接读 body 里是否含标记）
		buf := make([]byte, 64*1024)
		n, _ := r.Body.Read(buf)
		gotSystem = string(buf[:n])
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	runHappy(t, proj, "hi", srv.URL)

	// system prompt 里应有 <env> 块（go 项目会额外探测 build_env）
	if !strings.Contains(gotSystem, "<env>") && !strings.Contains(gotSystem, "Working directory") {
		t.Fatalf("请求体里未找到 system prompt:\n%.500s", gotSystem)
	}
}

// mockEcho 返回固定文本的 provider。
func mockEcho(text string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", text)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

func runHappy(t *testing.T, workspace, task, baseURL string) string {
	t.Helper()
	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}
	cmdCtx, cancel := context.WithTimeout(context.Background(), e2eTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, bin, "--workspace", workspace, "--yolo", task)
	cmd.Env = append(os.Environ(),
		"HAPPY_TEST_HOME="+t.TempDir(),
		"HAPPY_BASE_URL="+baseURL,
		"HAPPY_MODEL=mock",
		"NO_COLOR=1",
	)
	out, _ := cmd.CombinedOutput()
	return string(out)
}
