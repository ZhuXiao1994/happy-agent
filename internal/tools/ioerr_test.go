package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 只读文件的写入错误应给人话 + 建议，而不是英文 Access is denied。
func TestIOErr_ReadOnlyFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ro.txt")
	os.WriteFile(p, []byte("orig"), 0o444)
	defer os.Chmod(p, 0o644)

	w := &Write{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "ro.txt", "content": "x"})
	res := w.Exec(context.Background(), args)

	if !res.IsError {
		t.Skip("当前环境下只读文件可写（可能以管理员运行）")
	}
	if !strings.Contains(res.Content, "权限") {
		t.Errorf("应提到权限，实得: %s", res.Content)
	}
	if !strings.Contains(res.Content, "只读") || !strings.Contains(res.Content, "attrib") {
		t.Errorf("应给出解决建议，实得: %s", res.Content)
	}
	t.Logf("只读文件错误: %s", res.Content)
}

// 读不存在的文件应给出寻找建议。
func TestIOErr_MissingFile(t *testing.T) {
	dir := t.TempDir()
	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "nope.txt"})
	res := r.Exec(context.Background(), args)
	if !res.IsError {
		t.Fatal("不存在应报错")
	}
	if !strings.Contains(res.Content, "不存在") || !strings.Contains(res.Content, "Glob") {
		t.Errorf("应提示不存在并建议用 Glob，实得: %s", res.Content)
	}
	t.Logf("缺文件错误: %s", res.Content)
}

// 上级目录不存在时的写入
func TestIOErr_MissingParentDir(t *testing.T) {
	dir := t.TempDir()
	w := &Write{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": "no/such/dir/a.txt", "content": "x"})
	res := w.Exec(context.Background(), args)
	t.Logf("父目录缺失: isErr=%v %s", res.IsError, res.Content)
	if !res.IsError {
		t.Fatal("父目录不存在时应报错（或自动创建目录）")
	}
	// 提示必须指向"先建目录"，而不是笼统的"文件不存在"
	if !strings.Contains(res.Content, "目录") {
		t.Errorf("应提示是目录问题，实得: %s", res.Content)
	}
}

func TestFriendlyIOErrorPermissionAttribution(t *testing.T) {
	msg := describeWriteErr("ARCHITECTURE.md", fs.ErrPermission)
	for _, want := range []string{
		"ARCHITECTURE.md",
		"不是 happy 的 Plan 只读模式",
		"Low Integrity",
		"attrib -R",
		"icacls",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected %q in permission error, got: %s", want, msg)
		}
	}

	raw := describeWriteErr("probe.txt", errors.New("open probe.txt: Access is denied."))
	if !strings.Contains(raw, "不是 happy 的 Plan 只读模式") || !strings.Contains(raw, "Low Integrity") {
		t.Fatalf("expected OS/sandbox attribution for Access is denied, got: %s", raw)
	}
}
