package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// 新增一个 provider 段，保留原有内容。
func TestUpsertProviderAppends(t *testing.T) {
	p := writeTemp(t, `default_provider = "a"
[providers.a]
kind = "openai"
base_url = "https://a/v1"
model = "m-a"
`)
	err := UpsertProvider(p, ProviderConfig{
		Name: "b", Kind: "openai", BaseURL: "https://b/v1", Model: "m-b", APIKey: "sk-b",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	got := read(t, p)
	for _, want := range []string{"[providers.a]", "[providers.b]", `base_url = "https://b/v1"`, `model = "m-b"`, `api_key = "sk-b"`} {
		if !strings.Contains(got, want) {
			t.Errorf("应包含 %q，实际:\n%s", want, got)
		}
	}
}

// 覆盖已存在的同名段，不重复出现段头。
func TestUpsertProviderReplaces(t *testing.T) {
	p := writeTemp(t, `[providers.a]
kind = "openai"
model = "old"
[providers.b]
model = "keep"
`)
	err := UpsertProvider(p, ProviderConfig{Name: "a", Kind: "openai", Model: "new", BaseURL: "https://a/v1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	got := read(t, p)
	if strings.Count(got, "[providers.a]") != 1 {
		t.Errorf("段头不应重复，实际:\n%s", got)
	}
	if !strings.Contains(got, `model = "new"`) || strings.Contains(got, `model = "old"`) {
		t.Errorf("应替换为新值，实际:\n%s", got)
	}
	if !strings.Contains(got, `model = "keep"`) {
		t.Errorf("其它段应保留，实际:\n%s", got)
	}
}

// setDefault 时把 default_provider 改为新名字。
func TestUpsertProviderSetDefault(t *testing.T) {
	p := writeTemp(t, `default_provider = "a"
[providers.a]
model = "m"
`)
	if err := UpsertProvider(p, ProviderConfig{Name: "b", Model: "m2", BaseURL: "https://b"}, true); err != nil {
		t.Fatal(err)
	}
	got := read(t, p)
	if !strings.Contains(got, `default_provider = "b"`) {
		t.Errorf("default_provider 应改为 b，实际:\n%s", got)
	}
	// 只出现一次
	if strings.Count(got, "default_provider") != 1 {
		t.Errorf("default_provider 不应重复，实际:\n%s", got)
	}
}

// setDefault 不能误伤形似的键（如 default_provider_x = ...）。
func TestUpsertProviderSetDefaultNoFalseMatch(t *testing.T) {
	p := writeTemp(t, `default_provider_x = "keep-me"
[providers.a]
model = "m"
`)
	if err := UpsertProvider(p, ProviderConfig{Name: "b", Model: "m2", BaseURL: "https://b"}, true); err != nil {
		t.Fatal(err)
	}
	got := read(t, p)
	if !strings.Contains(got, `default_provider_x = "keep-me"`) {
		t.Errorf("相似键 default_provider_x 必须保持原值，实际:\n%s", got)
	}
	if !strings.Contains(got, `default_provider = "b"`) {
		t.Errorf("应新增 default_provider = b，实际:\n%s", got)
	}
}

// 删除段，保留其它段。
func TestRemoveProvider(t *testing.T) {
	p := writeTemp(t, `default_provider = "a"
[providers.a]
model = "m-a"
[providers.b]
model = "m-b"
`)
	ok, err := RemoveProvider(p, "b")
	if err != nil || !ok {
		t.Fatalf("应删除成功，ok=%v err=%v", ok, err)
	}
	got := read(t, p)
	if strings.Contains(got, "[providers.b]") || strings.Contains(got, `model = "m-b"`) {
		t.Errorf("b 段应被删除，实际:\n%s", got)
	}
	if !strings.Contains(got, "[providers.a]") {
		t.Errorf("a 段应保留，实际:\n%s", got)
	}
}

// 删除不存在的段返回 false 且不报错。
func TestRemoveProviderMissing(t *testing.T) {
	p := writeTemp(t, `[providers.a]
model = "m"
`)
	ok, err := RemoveProvider(p, "nope")
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if ok {
		t.Error("删除不存在的段应返回 false")
	}
}

// 文件不存在时新增应能创建。
func TestUpsertProviderCreatesFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.toml")
	if err := UpsertProvider(p, ProviderConfig{Name: "x", Model: "m", BaseURL: "https://x"}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, p), "[providers.x]") {
		t.Error("应创建文件并含新段")
	}
}

// 写出的配置能被 Load 正确解析回来（往返一致性）。
func TestUpsertProviderRoundTrip(t *testing.T) {
	p := writeTemp(t, `default_provider = "a"
[providers.a]
kind = "openai"
base_url = "https://a/v1"
model = "m-a"
`)
	if err := UpsertProvider(p, ProviderConfig{
		Name: "b", Kind: "openai", BaseURL: "https://b/v1", Model: "m-b", APIKeyEnv: "B_KEY",
	}, false); err != nil {
		t.Fatal(err)
	}
	cfg := Defaults()
	if err := applyFile(cfg, p); err != nil {
		t.Fatalf("重新解析失败: %v", err)
	}
	pb, ok := cfg.Providers["b"]
	if !ok {
		t.Fatal("解析后应有 provider b")
	}
	if pb.BaseURL != "https://b/v1" || pb.Model != "m-b" || pb.APIKeyEnv != "B_KEY" {
		t.Errorf("往返值不一致: %+v", pb)
	}
}
