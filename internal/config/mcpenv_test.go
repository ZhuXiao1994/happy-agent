package config

import (
	"os"
	"path/filepath"
	"testing"
)

// parseInlineEnv 基本形式。
func TestParseInlineEnv(t *testing.T) {
	m, err := parseInlineEnv(`{ A = "1", B = "two" }`)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if m["A"] != "1" || m["B"] != "two" {
		t.Errorf("解析结果不对: %#v", m)
	}
}

// 空表 → nil。
func TestParseInlineEnvEmpty(t *testing.T) {
	for _, in := range []string{`{}`, `{ }`, ``} {
		m, err := parseInlineEnv(in)
		if err != nil || m != nil {
			t.Errorf("in=%q 期望 nil,nil，实际 %#v,%v", in, m, err)
		}
	}
}

// ${VAR} 环境变量展开。
func TestParseInlineEnvExpandsEnv(t *testing.T) {
	t.Setenv("MY_TOKEN", "s3cr3t")
	m, err := parseInlineEnv(`{ GITHUB_TOKEN = "${MY_TOKEN}" }`)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if m["GITHUB_TOKEN"] != "s3cr3t" {
		t.Errorf("应展开为 s3cr3t，实际 %q", m["GITHUB_TOKEN"])
	}
}

// 未加引号的值也接受，多个键逗号分隔。
func TestParseInlineEnvUnquoted(t *testing.T) {
	m, err := parseInlineEnv(`{ NPM_CACHE = /tmp/cache, X = y }`)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if m["NPM_CACHE"] != "/tmp/cache" || m["X"] != "y" {
		t.Errorf("解析结果不对: %#v", m)
	}
}

// 缺 = 报错。
func TestParseInlineEnvMalformed(t *testing.T) {
	if _, err := parseInlineEnv(`{ BAD }`); err == nil {
		t.Error("缺少 = 应报错")
	}
}

// 端到端：从 config.toml 读 [[mcp.servers]] 的 env 字段。
func TestConfigReadsMCPEnv(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	content := `
default_provider = "p"

[providers.p]
kind = "openai"
base_url = "http://x/v1"
model = "m"

[[mcp.servers]]
name = "github"
command = "npx"
args = ["-y", "server-github"]
enabled = true
env = { GITHUB_TOKEN = "${TEST_GH_TOKEN}", NPM_CACHE = "/tmp/npm" }
`
	t.Setenv("TEST_GH_TOKEN", "tok123")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := Defaults()
	if err := applyFile(cfg, p); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(cfg.MCPServers) != 1 {
		t.Fatalf("应读到 1 个 server，实得 %d", len(cfg.MCPServers))
	}
	s := cfg.MCPServers[0]
	if s.Env["GITHUB_TOKEN"] != "tok123" {
		t.Errorf("env GITHUB_TOKEN 应展开为 tok123，实际 %#v", s.Env)
	}
	if s.Env["NPM_CACHE"] != "/tmp/npm" {
		t.Errorf("env NPM_CACHE 应为 /tmp/npm，实际 %#v", s.Env)
	}
}
