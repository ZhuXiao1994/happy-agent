//go:build e2e

package main

// 交互路径回归测试：覆盖刻意的"异常路径"——MCP 崩溃、权限拒绝、
// 跨进程 undo 等。这些路径平时不会被用户主动触发，但一旦出错
// 就是挂起或崩溃，因此必须固化。

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestMCPCrashDoesNotHang 验证 MCP server 崩溃时快速返回错误，不挂起。
func TestMCPCrashDoesNotHang(t *testing.T) {
	root := repoRoot(t)
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 build: %v", err)
	}

	// 造一个收到 call 就退出的 MCP server
	srvDir := t.TempDir()
	writeMCPStub(t, srvDir, `os.Exit(3)`, "boom")
	exe := filepath.Join(srvDir, "stub.exe")
	buildStub(t, srvDir, exe)

	home := t.TempDir()
	cfg := "[[mcp.servers]]\nname = \"crash\"\ncommand = \"" +
		strings.ReplaceAll(exe, `\`, `\\`) + "\"\nargs = []\nenabled = true\n"
	os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o644)

	// mock provider：第一轮要求调用工具，第二轮给出答案
	var calls int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"crash__boom\",\"arguments\":\"{}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"已处理\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer mock.Close()

	// 120 秒而不是 60：MCP initialize 有 15s 超时，加上冷缓存构建 stub ~12s、
	// 两次模型调用，实测总共 ~40s。60s 在慢机器上会误报"挂起"。
	// 这个测试要断言的是"不会永久挂起"，不是"很快"。
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--workspace", t.TempDir(), "--yolo", "调用 crash__boom")
	cmd.Env = append(os.Environ(),
		"HAPPY_TEST_HOME="+home, "HAPPY_BASE_URL="+mock.URL, "HAPPY_MODEL=mock", "NO_COLOR=1")
	out, _ := cmd.CombinedOutput()

	if ctx.Err() != nil {
		t.Fatalf("MCP 崩溃导致挂起（超时）:\n%s", out)
	}
	s := string(out)
	if !strings.Contains(s, "已处理") && !strings.Contains(s, "失败") && !strings.Contains(s, "断开") {
		t.Fatalf("应给出错误或继续，实得:\n%s", s)
	}
}

// TestDeniedWriteDoesNotCrash 验证权限拒绝后进程正常结束（不崩溃、不死循环）。
//
// 修复（T10，2026-11-18）：原测试断言"工作区内写 a.txt 被拒、文件保持原样"——
// 这是**错误前提**。按权限规格（docs/05 §3.5 + internal/perm/pipeline.go CheckWrite）：
// workspace 边界下"当前目录内的增删改查全部允许"，default 模式对**工作区内**写入
// 直接返回 Allow，根本走到审批器；实测该写会成功（a.txt 变 "x"）。
// DenyApprover 只对"需要 Ask 的越界操作"生效，与工作区内普通写无关。
//
// 真正会被拒绝的写入是**工作区外**的写：workspace 边界下 Guard.Write 对越界路径返回
// Deny，CheckWrite 直接报错、文件不会被创建。这里改为写一个工作区外的绝对路径，
// 断言：① 越界文件未创建；② 进程正常退出（不挂起/不崩溃）；③ 不无限重试。
func TestDeniedWriteDoesNotCrash(t *testing.T) {
	root := repoRoot(t)
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 build: %v", err)
	}

	ws := t.TempDir()
	// 目标落在工作区**之外**的独立临时目录：workspace 边界下必被 Deny。
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "o.txt")

	var calls int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			// 第一轮：让模型尝试 Write 一个工作区外路径（绝对路径）。
			args := fmt.Sprintf(`{"path":%q,"content":"x"}`, outsideFile)
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"Write\",\"arguments\":%s}}]}}]}\n\n",
				strconv.Quote(args))
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"被拒绝了，我没改成\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer mock.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// single task + 管道 stdio + workspace 边界 → 越界写被 Deny。
	cmd := exec.CommandContext(ctx, bin, "--workspace", ws, "--mode", "default", "--boundary", "workspace", "写文件")
	cmd.Env = append(os.Environ(),
		"HAPPY_TEST_HOME="+t.TempDir(), "HAPPY_BASE_URL="+mock.URL, "HAPPY_MODEL=mock", "NO_COLOR=1")
	out, _ := cmd.CombinedOutput()

	if ctx.Err() != nil {
		t.Fatalf("权限拒绝后挂起:\n%s", out)
	}
	// 越界文件必须未被创建（写入被拒）。
	if _, err := os.Stat(outsideFile); err == nil {
		data, _ := os.ReadFile(outsideFile)
		t.Fatalf("被拒绝的越界写入却生效了: %q", data)
	}
	if n := atomic.LoadInt32(&calls); n > 5 {
		t.Fatalf("拒绝后不应无限重试，实际调用了 %d 次", n)
	}
}

// ---- 辅助 ----

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, _ := os.Getwd()
	return filepath.Dir(filepath.Dir(wd))
}

// writeMCPStub 生成一个最小 MCP server 源码，onCall 是 tools/call 的处理语句。
func writeMCPStub(t *testing.T, dir, onCall, toolName string) {
	t.Helper()
	src := `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
)

type req struct {
	JSONRPC string          ` + "`json:\"jsonrpc\"`" + `
	ID      *int64          ` + "`json:\"id\"`" + `
	Method  string          ` + "`json:\"method\"`" + `
	Params  json.RawMessage ` + "`json:\"params\"`" + `
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	for sc.Scan() {
		var r req
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == nil {
			continue
		}
		var res string
		switch r.Method {
		case "initialize":
			res = ` + "`{\"protocolVersion\":\"2024-11-05\",\"capabilities\":{},\"serverInfo\":{\"name\":\"stub\",\"version\":\"1\"}}`" + `
		case "tools/list":
			res = ` + "`" + `{"tools":[{"name":"TOOLNAME","description":"stub","inputSchema":{"type":"object","properties":{}}}]}` + "`" + `
		case "tools/call":
			ONCALL
			res = ` + "`{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}`" + `
		default:
			res = ` + "`{}`" + `
		}
		fmt.Fprintf(out, ` + "`{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":%s}`" + `+"\n", *r.ID, res)
		out.Flush()
	}
}
`
	src = strings.ReplaceAll(src, "ONCALL", onCall)
	src = strings.ReplaceAll(src, "TOOLNAME", toolName)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module stub\n\ngo 1.21\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644)
}

func buildStub(t *testing.T, dir, out string) {
	t.Helper()
	cache := filepath.Join(dir, ".gocache")
	tmp := filepath.Join(dir, ".gotmp")
	os.MkdirAll(cache, 0o755)
	os.MkdirAll(tmp, 0o755)
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOCACHE="+cache, "GOTMPDIR="+tmp)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("构建 stub 失败: %v\n%s", err, b)
	}
}

var _ = bufio.NewReader
var _ = json.Marshal
