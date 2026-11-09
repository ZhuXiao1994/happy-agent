package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// minified JS / 压缩 JSON 这类超长单行，Read 会返回多大？
func TestReadHugeSingleLineSize(t *testing.T) {
	dir := t.TempDir()
	// 一行 2MB 的 minified JS
	line := "var x=" + strings.Repeat(`"data"`, 200000) + ";"
	os.WriteFile(filepath.Join(dir, "min.js"), []byte(line), 0o644)

	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "min.js"})
	res := r.Exec(context.Background(), args)

	t.Logf("原文件 %d 字节 → Read 返回 %d 字符 (isErr=%v)", len(line), len(res.Content), res.IsError)
	// 上限是 512KB，留一点余量给提示语
	if len(res.Content) > 540*1024 {
		t.Errorf("单行 %d 字节的文件返回了 %d 字符，超出上限", len(line), len(res.Content))
	}
	if !strings.Contains(res.Content, "已截断") {
		t.Errorf("截断时应给出说明，实得结尾: %q", tail(res.Content, 120))
	}
}
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
