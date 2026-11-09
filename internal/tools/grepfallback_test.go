package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rg 缺失时必须回退到内置实现，不能报错。
func TestGrepFallbackWithoutRg(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("func main() {}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.go"), []byte("func helper() {}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "c.txt"), []byte("func notGo()\n"), 0o644)

	// 清空 PATH 让 LookPath("rg") 失败
	oldPath := os.Getenv("PATH")
	os.Setenv("PATH", t.TempDir())
	defer os.Setenv("PATH", oldPath)

	g := &Grep{Root: dir}
	args, _ := json.Marshal(map[string]any{"pattern": "func main"})
	res := g.Exec(context.Background(), args)

	if res.IsError {
		t.Fatalf("rg 缺失时不应报错（应回退到内置实现）: %s", res.Content)
	}
	if !strings.Contains(res.Content, "a.go") {
		t.Fatalf("应找到 a.go，实得: %s", res.Content)
	}
	t.Logf("回退结果: %s", strings.TrimSpace(res.Content))
}

// 回退实现应支持 glob 过滤。
func TestGrepFallbackWithGlob(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("target\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("target\n"), 0o644)

	oldPath := os.Getenv("PATH")
	os.Setenv("PATH", t.TempDir())
	defer os.Setenv("PATH", oldPath)

	g := &Grep{Root: dir}
	args, _ := json.Marshal(map[string]any{"pattern": "target", "glob": "*.go"})
	res := g.Exec(context.Background(), args)

	if res.IsError {
		t.Fatalf("不应报错: %s", res.Content)
	}
	if !strings.Contains(res.Content, "a.go") {
		t.Errorf("应找到 a.go")
	}
	if strings.Contains(res.Content, "b.txt") {
		t.Errorf("glob=*.go 时不应匹配 b.txt，实得: %s", res.Content)
	}
}
