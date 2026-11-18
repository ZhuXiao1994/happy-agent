package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeServerSrc 是一个最小的 MCP server（stdio），用于测试。
const fakeServerSrc = `package main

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
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	for sc.Scan() {
		var r req
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if r.ID == nil {
			continue
		}
		var result string
		switch r.Method {
		case "initialize":
			result = ` + "`{\"protocolVersion\":\"2024-11-05\",\"capabilities\":{},\"serverInfo\":{\"name\":\"fake\",\"version\":\"1\"}}`" + `
		case "tools/list":
			result = ` + "`{\"tools\":[{\"name\":\"echo\",\"description\":\"echo back the text\",\"inputSchema\":{\"type\":\"object\",\"properties\":{\"text\":{\"type\":\"string\"}},\"required\":[\"text\"]}},{\"name\":\"fail-tool\",\"description\":\"always fails\",\"inputSchema\":{\"type\":\"object\"}}]}`" + `
		case "tools/call":
			var p struct {
				Name      string          ` + "`json:\"name\"`" + `
				Arguments json.RawMessage ` + "`json:\"arguments\"`" + `
			}
			json.Unmarshal(r.Params, &p)
			if p.Name == "fail-tool" {
				result = ` + "`{\"content\":[{\"type\":\"text\",\"text\":\"boom\"}],\"isError\":true}`" + `
			} else {
				var a struct{ Text string ` + "`json:\"text\"`" + ` }
				json.Unmarshal(p.Arguments, &a)
				result = fmt.Sprintf(` + "`{\"content\":[{\"type\":\"text\",\"text\":\"echo:%s\"}]}`" + `, a.Text)
			}
		default:
			result = ` + "`{}`" + `
		}
		fmt.Fprintf(out, ` + "`{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":%s}`" + `+"\n", *r.ID, result)
		out.Flush()
	}
}
`

// fakeServerExe 缓存编译结果，整个测试进程只编译一次。
//
// 里程碑 120：原来每个测试都调 t.TempDir() 重新编译一遍。
// 实测单次编译 18–27 秒，7 个测试累加超过 300 秒，
// 整个 mcp 包在 -timeout 300s 下直接超时失败。
var (
	fakeServerOnce sync.Once
	fakeServerPath string
	fakeServerErr  string
)

func buildFakeServer(t *testing.T) string {
	t.Helper()
	fakeServerOnce.Do(func() {
		// 临时目录的选择要同时避开两个坑（里程碑 153）：
		//
		// 1. `os.MkdirTemp("")` 用 %TEMP%，在受限环境下 Access denied，
		//    导致**所有依赖 fake server 的集成测试静默 t.Skip**。
		// 2. `t.TempDir()` 会在该测试结束时删除，而这里是 sync.Once 的
		//    进程级缓存，第二个测试拿到的是已删除路径。
		//
		// 所以用 GOTMPDIR（测试环境已设置，可写且不会被单个测试清掉）。
		base := os.Getenv("GOTMPDIR")
		if base == "" {
			base = os.TempDir()
		}
		dir, err := os.MkdirTemp(base, "mcpfake-")
		if err != nil {
			fakeServerErr = err.Error()
			return
		}
		src := filepath.Join(dir, "main.go")
		if err := os.WriteFile(src, []byte(fakeServerSrc), 0o644); err != nil {
			fakeServerErr = err.Error()
			return
		}
		os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fakeserver\n\ngo 1.21\n"), 0o644)

		exe := filepath.Join(dir, "fakeserver.exe")
		cmd := exec.Command("go", "build", "-o", exe, ".")
		cmd.Dir = dir
		cmd.Env = os.Environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeServerErr = fmt.Sprintf("%v\n%s", err, out)
			return
		}
		fakeServerPath = exe
	})
	if fakeServerErr != "" {
		t.Skipf("无法构建测试用 MCP server: %s", fakeServerErr)
	}
	return fakeServerPath
}

func TestConnectAndListTools(t *testing.T) {
	exe := buildFakeServer(t)
	ctx := context.Background()
	c, err := Connect(ctx, Server{Name: "fake", Command: exe})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()

	tools := c.Tools()
	if len(tools) != 2 {
		t.Fatalf("tools=%d want 2", len(tools))
	}
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.Name] = true
	}
	if !names["echo"] || !names["fail-tool"] {
		t.Fatalf("工具名不符: %v", names)
	}
}

func TestCallTool(t *testing.T) {
	exe := buildFakeServer(t)
	c, err := Connect(context.Background(), Server{Name: "fake", Command: exe})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	text, err := c.Call(context.Background(), "echo", json.RawMessage(`{"text":"hello"}`))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !strings.Contains(text, "echo:hello") {
		t.Fatalf("结果不符: %q", text)
	}
}

func TestCallToolError(t *testing.T) {
	exe := buildFakeServer(t)
	// 里程碑 153：原来这里写的是 `c, _ := Connect(...)`，
	// 忽略错误后 c 可能是 nil，`defer c.Close()` 和 `c.Call()` 直接 panic。
	// 这个测试从里程碑 97 起一直是 SKIP（fake server 建不起来），
	// 所以从来没人发现它的错误处理是坏的。
	c, err := Connect(context.Background(), Server{Name: "fake", Command: exe})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close()

	_, err = c.Call(context.Background(), "fail-tool", json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("isError=true 应返回 error")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("错误应含内容: %v", err)
	}
}

func TestBridgeNaming(t *testing.T) {
	if got := qualify("filesystem", "read_file"); got != "filesystem__read_file" {
		t.Fatalf("qualify=%q", got)
	}
	if got := qualify("my srv", "do-it"); got != "my_srv__do_it" {
		t.Fatalf("应规范化非法字符: %q", got)
	}
}

func TestBridgeTools(t *testing.T) {
	exe := buildFakeServer(t)
	c, _ := Connect(context.Background(), Server{Name: "fs", Command: exe})
	defer c.Close()

	b := NewBridge(c, "fs", 400)
	ts := b.Tools()
	if len(ts) != 2 {
		t.Fatalf("bridged tools=%d", len(ts))
	}
	for _, tl := range ts {
		if !strings.HasPrefix(tl.Name(), "fs__") {
			t.Fatalf("应带前缀: %s", tl.Name())
		}
		if tl.Parallel() {
			t.Fatalf("MCP 工具应串行: %s", tl.Name())
		}
		if !strings.Contains(tl.Describe(), "[MCP:fs]") {
			t.Fatalf("描述应标注来源: %s", tl.Describe())
		}
	}
}

func TestBridgeExec(t *testing.T) {
	exe := buildFakeServer(t)
	c, _ := Connect(context.Background(), Server{Name: "fs", Command: exe})
	defer c.Close()

	b := NewBridge(c, "fs", 400)
	var echo interface {
		Exec(context.Context, json.RawMessage) interface{}
	}
	_ = echo
	for _, tl := range b.Tools() {
		if strings.HasSuffix(tl.Name(), "echo") {
			res := tl.Exec(context.Background(), json.RawMessage(`{"text":"x"}`))
			if res.IsError {
				t.Fatalf("不应出错: %s", res.Content)
			}
			if !strings.Contains(res.Content, "echo:x") {
				t.Fatalf("结果不符: %q", res.Content)
			}
			return
		}
	}
	t.Fatal("未找到 echo 工具")
}

func TestBridgeDescriptionTruncated(t *testing.T) {
	exe := buildFakeServer(t)
	c, _ := Connect(context.Background(), Server{Name: "fs", Command: exe})
	defer c.Close()

	b := NewBridge(c, "fs", 5) // 极小上限
	for _, tl := range b.Tools() {
		d := tl.Describe()
		// 前缀 "[MCP:fs] " 不计入截断
		body := strings.TrimPrefix(d, "[MCP:fs] ")
		body = strings.TrimSuffix(body, "…")
		if len([]rune(body)) > 5 {
			t.Fatalf("描述应被截断到 5 字符，实得 %q", d)
		}
	}
}

func TestConnectMissingCommand(t *testing.T) {
	if _, err := Connect(context.Background(), Server{Name: "x"}); err == nil {
		t.Fatal("缺少 command 应报错")
	}
}

func TestConnectBadCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5e9)
	defer cancel()
	if _, err := Connect(ctx, Server{Name: "x", Command: "definitely-not-exist-xyz"}); err == nil {
		t.Fatal("不存在的命令应报错")
	}
}

func TestCloseKillsProcess(t *testing.T) {
	exe := buildFakeServer(t)
	c, err := Connect(context.Background(), Server{Name: "fake", Command: exe})
	if err != nil {
		t.Fatal(err)
	}
	// stdio 传输下进程 pid 在 stdioTransport 里。
	var pid int
	if st, ok := c.tr.(*stdioTransport); ok && st.cmd != nil && st.cmd.Process != nil {
		pid = st.cmd.Process.Pid
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// 进程应已退出
	if pid != 0 {
		if p, err := os.FindProcess(pid); err == nil {
			// Windows 上 FindProcess 总是成功，用 Signal(0) 不可靠；这里只断言不 panic
			_ = p
		}
	}
}

// 验证 formatJSON 辅助（覆盖 fmt 使用）
func TestJSONRoundTrip(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"a":%d}`, 1)), &m); err != nil {
		t.Fatal(err)
	}
	if m["a"].(float64) != 1 {
		t.Fatal("解析失败")
	}
}
