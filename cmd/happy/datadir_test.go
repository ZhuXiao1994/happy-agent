package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/homedir"
)

// 2026-11-18 设计：数据根固定 = <用户主目录>/.happy（homedir.Get），
// 不读 HAPPY_HOME、不回退到 AppData/Temp/当前目录。
// 可写 → 成功；不可写 → 明确报错（而不是悄悄换地方）。

// 数据根可写时应成功。
func TestResolveDataDirUsesFixedHomeWhenWritable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".happy")
	setTestHome(t, dir)

	if err := resolveDataDir("C:\\whatever\\ws"); err != nil {
		t.Fatalf("可写的数据根不应报错: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("数据根目录应被创建: %v", err)
	}
}

// 数据根不可写时应报错（不静默回退）。
func TestResolveDataDirFailsWhenHomeUnwritable(t *testing.T) {
	tmp := t.TempDir()
	// 用一个"文件"充当数据根：MkdirAll 必失败，模拟不可写。
	block := filepath.Join(tmp, "as-file")
	if err := os.WriteFile(block, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	setTestHome(t, block)

	err := resolveDataDir("C:\\ws")
	if err == nil {
		t.Fatal("数据根不可写时必须报错，不能静默回退")
	}
	if !strings.Contains(err.Error(), "不可用") {
		t.Fatalf("错误信息应说明数据目录不可用，实得: %v", err)
	}
}

// 关键不变量：无论从哪个 workspace 启动，数据根都不应变成 <workspace>/.happy。
func TestResolveDataDirNeverUsesWorkspace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".happy")
	setTestHome(t, dir)
	ws := filepath.Join(t.TempDir(), "some-repo")
	os.MkdirAll(ws, 0o755)

	if err := resolveDataDir(ws); err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(homedir.Get()) != filepath.Clean(dir) {
		t.Fatalf("数据根被改动了: %s", homedir.Get())
	}
	if _, err := os.Stat(filepath.Join(ws, ".happy")); err == nil {
		t.Fatal("不应在 workspace 下创建 .happy")
	}
}
