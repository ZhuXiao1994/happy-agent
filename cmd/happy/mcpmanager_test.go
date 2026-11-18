package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"happy-agent/internal/config"
)

// minimalMCPServerSrc 是一个最小 MCP server（stdio），提供 2 个工具。
const minimalMCPServerSrc = `package main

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
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	for sc.Scan() {
		var r req
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == nil {
			continue
		}
		var result string
		switch r.Method {
		case "initialize":
			result = ` + "`{\"protocolVersion\":\"2024-11-05\",\"capabilities\":{},\"serverInfo\":{\"name\":\"mini\",\"version\":\"1\"}}`" + `
		case "tools/list":
			result = ` + "`{\"tools\":[{\"name\":\"t1\",\"description\":\"tool one\",\"inputSchema\":{\"type\":\"object\"}},{\"name\":\"t2\",\"description\":\"tool two\",\"inputSchema\":{\"type\":\"object\"}}]}`" + `
		default:
			result = ` + "`{}`" + `
		}
		fmt.Fprintf(out, ` + "`{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":%s}`" + `+"\n", *r.ID, result)
		out.Flush()
	}
}
`

var (
	miniOnce sync.Once
	miniPath string
	miniErr  string
)

func buildMiniServer(t *testing.T) string {
	t.Helper()
	miniOnce.Do(func() {
		base := os.Getenv("GOTMPDIR")
		if base == "" {
			base = os.TempDir()
		}
		dir, err := os.MkdirTemp(base, "mcpmgr-")
		if err != nil {
			miniErr = err.Error()
			return
		}
		os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module mini\n\ngo 1.21\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "main.go"), []byte(minimalMCPServerSrc), 0o644)
		exe := filepath.Join(dir, "mini.exe")
		cmd := exec.Command("go", "build", "-o", exe, ".")
		cmd.Dir = dir
		cmd.Env = os.Environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			miniErr = fmt.Sprintf("%v\n%s", err, out)
			return
		}
		miniPath = exe
	})
	if miniErr != "" {
		t.Skipf("无法构建测试用 MCP server: %s", miniErr)
	}
	return miniPath
}

// T4：mcpManager 连接/状态/工具/断开 全链路。
func TestMCPManagerLifecycle(t *testing.T) {
	exe := buildMiniServer(t)
	cfgs := []config.MCPServerConfig{
		{Name: "mini", Command: exe, Enabled: true},
	}
	m := newMCPManager(cfgs, 400, 4000, false)

	// 未连接时：状态显示未连接，无工具。
	if st := m.Status(); len(st) != 1 || st[0].Connected {
		t.Fatalf("初始应 1 个未连接 server，实得 %+v", st)
	}
	if got := m.Tools(); len(got) != 0 {
		t.Fatalf("未连接不应有工具，实得 %d", len(got))
	}

	// 连接后：状态 connected + 2 工具；Tools() 返回 2 个带前缀的工具。
	ctx := context.Background()
	if err := m.Connect(ctx, "mini"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer m.Close()
	st := m.Status()
	if !st[0].Connected || st[0].ToolCount != 2 {
		t.Fatalf("连接后应 connected 且 2 工具，实得 %+v", st[0])
	}
	ts := m.Tools()
	if len(ts) != 2 {
		t.Fatalf("应有 2 个工具，实得 %d", len(ts))
	}
	// 工具名应带 server 前缀（mini__t1）。
	names := []string{ts[0].Name(), ts[1].Name()}
	found := false
	for _, n := range names {
		if n == "mini__t1" {
			found = true
		}
	}
	if !found {
		t.Errorf("工具名应带 mini__ 前缀，实得 %v", names)
	}

	// ToolInfos 应列出 2 个工具并带 server 归属。
	infos := m.ToolInfos("")
	if len(infos) != 2 || infos[0].Server != "mini" {
		t.Fatalf("ToolInfos 应 2 个属 mini，实得 %+v", infos)
	}
	// 带过滤：不存在的 server → 0 个。
	if got := m.ToolInfos("nope"); len(got) != 0 {
		t.Errorf("过滤不存在的 server 应 0 个，实得 %d", len(got))
	}

	// 重复连接应报错。
	if err := m.Connect(ctx, "mini"); err == nil {
		t.Error("重复连接应报错")
	}
	// 连接不存在的 server 应报错。
	if err := m.Connect(ctx, "ghost"); err == nil {
		t.Error("连接不存在的 server 应报错")
	}

	// 断开后：无工具、状态未连接。
	if err := m.Disconnect("mini"); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if len(m.Tools()) != 0 {
		t.Error("断开后不应有工具")
	}
	if m.Status()[0].Connected {
		t.Error("断开后状态应为未连接")
	}
	// 重复断开应报错。
	if err := m.Disconnect("mini"); err == nil {
		t.Error("重复断开应报错")
	}
}

// T3：mcpManager.Tools() 施加描述总量预算；SetUserText 影响"被提及"判定；BudgetInfos 可查。
// 用极小的 budget 强制降级，验证：预算记录在 BudgetInfos、ToolInfos 反映 brief、提及优先保留。
func TestMCPManagerToolBudget(t *testing.T) {
	exe := buildMiniServer(t)
	cfgs := []config.MCPServerConfig{
		{Name: "mini", Command: exe, Enabled: true},
	}
	// budget=1 极小 → 必定超预算 → 全部降级为 brief。
	m := newMCPManager(cfgs, 400, 1, false)
	m.SetUserText("请调用 mini__t1") // 提及 t1
	ctx := context.Background()
	if err := m.Connect(ctx, "mini"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer m.Close()

	ts := m.Tools()
	if len(ts) != 2 {
		t.Fatalf("降级不删工具，应 2 个，实得 %d", len(ts))
	}
	// BudgetInfos 应记录 2 条，且都估算过 token。
	bis := m.BudgetInfos()
	if len(bis) != 2 {
		t.Fatalf("BudgetInfos 应 2 条，实得 %d", len(bis))
	}
	for _, bi := range bis {
		if bi.Tokens <= 0 {
			t.Errorf("每工具应有正 token 估算: %+v", bi)
		}
	}
	// budget=1 太小，两件都会 brief；ToolInfos 的 Brief 标记应能反映。
	if m.Budget() != 1 {
		t.Errorf("Budget() 应返回 1，实得 %d", m.Budget())
	}
	infos := m.ToolInfos("")
	anyBrief := false
	for _, in := range infos {
		if in.Brief {
			anyBrief = true
		}
	}
	if !anyBrief {
		t.Error("预算过小时 ToolInfos 应体现至少一个 brief 标记")
	}
}

// T4：连接失败应记录到 Status().Error，且不 panic。
func TestMCPManagerConnectFailure(t *testing.T) {
	m := newMCPManager([]config.MCPServerConfig{
		{Name: "bad", Command: "this-command-does-not-exist-xyz", Enabled: true},
	}, 400, 4000, false)
	defer m.Close()
	if err := m.Connect(context.Background(), "bad"); err == nil {
		t.Fatal("连接不存在的命令应报错")
	}
	st := m.Status()
	if st[0].Connected || st[0].Error == "" {
		t.Errorf("连接失败应记录 Error 且未连接，实得 %+v", st[0])
	}
}
