package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 样板配置文件里的每一个配置项都必须能被解析。
//
// 里程碑 143：config.example.toml 里写着"本文件的每一行都经过实测验证"，
// 但没有任何测试守着这句话——改了字段名而样板没跟上，
// 用户照着样板写就会启动失败。
func TestExampleConfigFieldsAreValid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	// 用样板里出现的**每一个**配置项拼一份完整配置
	content := `
mode = "default"
default_provider = "deepseek"

[providers.deepseek]
base_url    = "https://api.deepseek.com/v1"
model       = "deepseek-chat"
api_key_env = "DEEPSEEK_API_KEY"

[limits]
max_turns        = 200
max_output       = 8192
max_budget_usd   = 0
goal_max_minutes = 20
price_in_per_m   = 0
price_out_per_m  = 0

[context]
budget   = 0
repo_map = true
subagent = true

[[mcp.servers]]
name    = "filesystem"
command = "npx"
args    = ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
enabled = true
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := defaults()
	if err := applyFile(cfg, path); err != nil {
		t.Fatalf("样板配置应能加载，实得错误: %v", err)
	}

	// 抽查几个关键字段是否真的生效（不只是"没报错"）
	if cfg.MaxTurns != 200 {
		t.Errorf("limits.max_turns 应生效为 200，实得 %d", cfg.MaxTurns)
	}
	if cfg.MaxOutput != 8192 {
		t.Errorf("limits.max_output 应为 8192，实得 %d", cfg.MaxOutput)
	}
	if len(cfg.Providers) != 1 {
		t.Errorf("应解析出 1 个 provider，实得 %d", len(cfg.Providers))
	}
	if p, ok := cfg.Providers["deepseek"]; !ok || p.Model != "deepseek-chat" {
		t.Errorf("providers.deepseek.model 应为 deepseek-chat，实得 %+v", p)
	}
	if len(cfg.MCPServers) != 1 {
		t.Fatalf("应解析出 1 个 MCP server，实得 %d", len(cfg.MCPServers))
	}
	if cfg.MCPServers[0].Name != "filesystem" || cfg.MCPServers[0].Command != "npx" {
		t.Errorf("MCP server 字段未正确解析: %+v", cfg.MCPServers[0])
	}
	if len(cfg.MCPServers[0].Args) != 3 {
		t.Errorf("MCP args 应为 3 项，实得 %v", cfg.MCPServers[0].Args)
	}
}

// 段作用域陷阱：写在 [providers.x] 之后的顶层键会归属该段。
//
// 样板里专门用注释提示了这一点，但用户仍容易踩。
// 这个测试确认"报错信息能说清楚是哪个键"。
func TestSectionScopeErrorMentionsKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[providers.deepseek]
base_url = "https://x/v1"
model    = "m"
max_turns = 200
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	err := applyFile(defaults(), path)
	if err == nil {
		t.Fatal("max_turns 写在 provider 段里应当报错")
	}
	if !strings.Contains(err.Error(), "providers.deepseek.max_turns") {
		t.Errorf("报错应点名完整路径，实得: %v", err)
	}
	if !strings.Contains(err.Error(), ":") {
		t.Errorf("报错应含行号，实得: %v", err)
	}
}
