package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaults(t *testing.T) {
	t.Setenv("HAPPY_HOME", t.TempDir()) // 隔离真实用户配置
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
	t.Setenv("HAPPY_HOME", t.TempDir())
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
	t.Setenv("HAPPY_HOME", t.TempDir())
	dir := t.TempDir()
	hh := filepath.Join(dir, ".happy")
	os.MkdirAll(hh, 0o755)
	os.WriteFile(filepath.Join(hh, "settings.toml"), []byte("[modes]\nmodd = \"plan\"\n"), 0o644)
	if _, err := Load(dir); err == nil {
		t.Fatal("未知配置项必须报错（docs/08 §4.3）")
	}
}
