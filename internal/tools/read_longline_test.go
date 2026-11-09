package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 超长单行（minified JS、压缩 JSON）不应让 Read 直接失败。
// 真实缺陷：scanner 缓冲 4MB，5MB 单行触发 "token too long" 后整个读取失败。
func TestReadLongSingleLine(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("A", 5*1024*1024) // 5MB 单行
	path := filepath.Join(dir, "huge.txt")
	if err := os.WriteFile(path, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}

	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "huge.txt"})
	res := r.Exec(context.Background(), args)

	if res.IsError {
		t.Fatalf("超长单行不应导致读取失败: %s", res.Content)
	}
	if !strings.Contains(res.Content, "超长单行") {
		t.Error("应说明已降级为按块读取")
	}
	if !strings.Contains(res.Content, "文件总大小") {
		t.Error("应告知文件总大小")
	}
	if !strings.Contains(res.Content, "offset=") {
		t.Error("应告知如何继续读取")
	}
	// 应真的返回了一部分内容
	if !strings.Contains(res.Content, "AAAA") {
		t.Error("应返回实际文件内容")
	}
	t.Logf("返回 %d 字节", len(res.Content))
}

// 相对路径在降级路径下也必须能正确解析。
// 真实缺陷：readByChunk 最初传的是未解析的 a.Path，导致相对路径打开失败。
func TestReadLongLineWithRelativePath(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("B", 5*1024*1024)
	if err := os.WriteFile(filepath.Join(dir, "big.js"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "big.js"})
	res := r.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("相对路径应能读超长单行: %s", res.Content)
	}
	if !strings.Contains(res.Content, "BBBB") {
		t.Error("应返回内容")
	}
}

// 正常的多行大文件仍走按行读取，不受影响。
func TestReadNormalFileUnaffected(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	for i := 0; i < 300; i++ {
		b.WriteString("line content\n")
	}
	os.WriteFile(filepath.Join(dir, "normal.txt"), []byte(b.String()), 0o644)

	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "normal.txt"})
	res := r.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("正常文件读取失败: %s", res.Content)
	}
	if strings.Contains(res.Content, "超长单行") {
		t.Error("正常文件不应触发降级")
	}
	if !strings.Contains(res.Content, "已达 200 行上限") {
		t.Error("应有行数上限提示")
	}
}
