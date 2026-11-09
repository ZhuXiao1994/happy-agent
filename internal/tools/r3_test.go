package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R3：带 UTF-8 BOM 的文件读取后不应把 BOM 当成内容。
// Windows 上记事本/PowerShell 常写 BOM，模型看到 \ufeff 会当成正文。
func TestR3_BOMStripped(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bom.txt")
	os.WriteFile(p, append([]byte{0xEF, 0xBB, 0xBF}, []byte("package main\n")...), 0o644)

	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "bom.txt"})
	res := r.Exec(context.Background(), args)

	if strings.Contains(res.Content, "\ufeff") {
		t.Fatalf("R3：Read 结果含 BOM 字符，模型会当成正文:\n%q", res.Content)
	}
	if !strings.Contains(res.Content, "package main") {
		t.Fatalf("应正常读到内容，实得 %q", res.Content)
	}
}

// R3：带 BOM 的文件，Edit 的 old_string 匹配不应受 BOM 干扰。
func TestR3_EditMatchesDespiteBOM(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bom.go")
	body := []byte("package main\n\nfunc a() { return 1 }\n")
	os.WriteFile(p, append([]byte{0xEF, 0xBB, 0xBF}, body...), 0o644)

	e := &Edit{Root: dir}
	args, _ := json.Marshal(map[string]any{
		"path":       "bom.go",
		"old_string": "func a() { return 1 }",
		"new_string": "func a() { return 2 }",
	})
	res := e.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("R3：Edit 应能在带 BOM 的文件里匹配，实得: %s", res.Content)
	}

	after, _ := os.ReadFile(p)
	if !strings.Contains(string(after), "return 2") {
		t.Fatalf("修改未生效: %q", after)
	}
}

// 没有 BOM 的文件行为不变。
func TestR3_NoBOMUnaffected(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "plain.go"), []byte("package main\n"), 0o644)
	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "plain.go"})
	res := r.Exec(context.Background(), args)
	if res.IsError || !strings.Contains(res.Content, "package main") {
		t.Fatalf("普通文件应正常读取: %s", res.Content)
	}
}
