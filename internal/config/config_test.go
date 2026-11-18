package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaults(t *testing.T) {
	setDataHome(t, t.TempDir())
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Model != "deepseek-chat" {
		t.Fatalf("default model=%s", cfg.Provider.Model)
	}
	if cfg.MaxTurns != 200 {
		t.Fatalf("default maxTurns=%d want 200 (docs/11 §4.7)", cfg.MaxTurns)
	}
}

func TestProjectFileAndUnknownKey(t *testing.T) {
	setDataHome(t, t.TempDir())
	dir := t.TempDir()
	hh := filepath.Join(dir, ".happy")
	os.MkdirAll(hh, 0o755)
	os.WriteFile(filepath.Join(hh, "settings.toml"),
		[]byte("[modes]\nmode = \"plan\"\n[limits]\nmax_turns = 42\n"), 0o644)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != "plan" {
		t.Fatalf("mode=%s", cfg.Mode)
	}
	if cfg.MaxTurns != 42 {
		t.Fatalf("maxTurns=%d", cfg.MaxTurns)
	}
}

func TestUnknownKeyRejected(t *testing.T) {
	setDataHome(t, t.TempDir())
	dir := t.TempDir()
	hh := filepath.Join(dir, ".happy")
	os.MkdirAll(hh, 0o755)
	os.WriteFile(filepath.Join(hh, "settings.toml"), []byte("[modes]\nmodd = \"plan\"\n"), 0o644)
	if _, err := Load(dir); err == nil {
		t.Fatal("未知配置项必须报错（docs/08 §4.3）")
	}
}

// T3：MCP 工具描述总量预算可由 [context].mcp_tool_budget_tokens 配置。
func TestMCPToolBudgetConfig(t *testing.T) {
	setDataHome(t, t.TempDir())
	dir := t.TempDir()
	hh := filepath.Join(dir, ".happy")
	os.MkdirAll(hh, 0o755)
	os.WriteFile(filepath.Join(hh, "settings.toml"),
		[]byte("[context]\nmcp_tool_budget_tokens = 1234\n"), 0o644)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MCPToolBudget != 1234 {
		t.Fatalf("MCPToolBudget=%d want 1234", cfg.MCPToolBudget)
	}
	// 默认应为 4000。
	cfg2, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.MCPToolBudget != 4000 {
		t.Fatalf("默认 MCPToolBudget=%d want 4000", cfg2.MCPToolBudget)
	}
}

// T2：MCP server 可配置 Streamable HTTP 的 url 与 headers。
func TestMCPServerURLHeadersConfig(t *testing.T) {
	setDataHome(t, t.TempDir())
	dir := t.TempDir()
	hh := filepath.Join(dir, ".happy")
	os.MkdirAll(hh, 0o755)
	toml := `[[mcp.servers]]
name = "remote"
url = "https://example.com/mcp"
headers = { Authorization = "Bearer abc", X-Trace = "1" }
enabled = true
`
	os.WriteFile(filepath.Join(hh, "settings.toml"), []byte(toml), 0o644)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.MCPServers) != 1 {
		t.Fatalf("应有 1 个 MCP server，实得 %d", len(cfg.MCPServers))
	}
	s := cfg.MCPServers[0]
	if s.URL != "https://example.com/mcp" {
		t.Errorf("URL=%q", s.URL)
	}
	if s.Headers["Authorization"] != "Bearer abc" {
		t.Errorf("headers Authorization=%q", s.Headers["Authorization"])
	}
	if s.Headers["X-Trace"] != "1" {
		t.Errorf("headers X-Trace=%q", s.Headers["X-Trace"])
	}
}
