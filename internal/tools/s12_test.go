package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// S12：读 .env 等敏感文件要告警，但允许（不拦截）。
func TestS12_SecretFileWarns(t *testing.T) {
	dir := t.TempDir()
	cases := []string{".env", ".env.local", "id_rsa", "server.pem", ".npmrc"}
	for _, name := range cases {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("SECRET=abc123"), 0o644)
		r := &Read{Root: dir}
		args, _ := json.Marshal(map[string]any{"path": name})
		res := r.Exec(context.Background(), args)
		if res.IsError {
			t.Errorf("%s 读取不应失败: %s", name, res.Content)
			continue
		}
		if !strings.Contains(res.Content, "注意") {
			t.Errorf("%s 应有告警，实得: %s", name, res.Content)
		}
		if !strings.Contains(res.Content, "SECRET=abc123") {
			t.Errorf("%s 内容应仍然返回（只警告不拦截）", name)
		}
	}
}

// 普通文件不应有告警。
func TestS12_NormalFileNoWarn(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main"), 0o644)
	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "main.go"})
	res := r.Exec(context.Background(), args)
	if strings.Contains(res.Content, "注意") {
		t.Errorf("普通文件不应告警: %s", res.Content)
	}
}
