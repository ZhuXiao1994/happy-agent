package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEditReplaces(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.go", "package a\n\nfunc Foo() {\n\tpanic(\"x\")\n}\n")
	e := &Edit{Root: dir}
	args, _ := json.Marshal(map[string]string{
		"path":       "a.go",
		"old_string": "\tpanic(\"x\")",
		"new_string": "\treturn",
	})
	res := e.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("unexpected: %s", res.Content)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.go"))
	if !strings.Contains(string(data), "\treturn") || strings.Contains(string(data), "panic") {
		t.Fatalf("替换未生效: %s", data)
	}
}

func TestEditNotFoundGivesHint(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.go", "package a\n\nfunc Foo() {\n\treturn\n}\n")
	e := &Edit{Root: dir}
	args, _ := json.Marshal(map[string]string{
		"path":       "a.go",
		"old_string": "func Foo() {\n\tpanic(\"x\")",
		"new_string": "x",
	})
	res := e.Exec(context.Background(), args)
	if !res.IsError {
		t.Fatal("不匹配应报错")
	}
	if !strings.Contains(res.Content, "首行在文件第") && !strings.Contains(res.Content, "Read") {
		t.Fatalf("错误信息应给出定位提示: %s", res.Content)
	}
}

func TestEditNotUnique(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.go", "x := 1\nx := 1\n")
	e := &Edit{Root: dir}
	args, _ := json.Marshal(map[string]string{
		"path": "a.go", "old_string": "x := 1", "new_string": "x := 2",
	})
	res := e.Exec(context.Background(), args)
	if !res.IsError {
		t.Fatal("不唯一应报错")
	}
	if !strings.Contains(res.Content, "不唯一") || !strings.Contains(res.Content, "2 次") {
		t.Fatalf("应说明出现次数: %s", res.Content)
	}
}

func TestWriteNewAndOverwrite(t *testing.T) {
	dir := t.TempDir()
	w := &Write{Root: dir}
	args, _ := json.Marshal(map[string]string{"path": "new.txt", "content": "hello"})
	res := w.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("unexpected: %s", res.Content)
	}
	if !strings.Contains(res.Content, "新建") {
		t.Fatalf("应报告新建: %s", res.Content)
	}
	res = w.Exec(context.Background(), args)
	if !strings.Contains(res.Content, "覆盖") {
		t.Fatalf("第二次应报告覆盖: %s", res.Content)
	}
}

func TestWriteMissingDirFails(t *testing.T) {
	dir := t.TempDir()
	w := &Write{Root: dir}
	args, _ := json.Marshal(map[string]string{"path": "nodir/x.txt", "content": "x"})
	res := w.Exec(context.Background(), args)
	if !res.IsError {
		t.Fatal("目录不存在应报错，而不是自动创建")
	}
}

func TestBashSuccess(t *testing.T) {
	dir := t.TempDir()
	b := &Bash{Root: dir}
	var cmd string
	if os.PathSeparator == '\\' {
		cmd = "Write-Output hello-bash"
	} else {
		cmd = "echo hello-bash"
	}
	args, _ := json.Marshal(map[string]any{"command": cmd})
	res := b.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("unexpected: %s", res.Content)
	}
	if !strings.Contains(res.Content, "hello-bash") {
		t.Fatalf("应含输出: %s", res.Content)
	}
}

func TestBashExitCode(t *testing.T) {
	dir := t.TempDir()
	b := &Bash{Root: dir}
	var cmd string
	if os.PathSeparator == '\\' {
		cmd = "Write-Output out; exit 3"
	} else {
		cmd = "echo out; exit 3"
	}
	args, _ := json.Marshal(map[string]any{"command": cmd})
	res := b.Exec(context.Background(), args)
	if !res.IsError {
		t.Fatal("非零退出码应报错")
	}
	if !strings.Contains(res.Content, "退出码 3") {
		t.Fatalf("应含退出码: %s", res.Content)
	}
}

func TestBashTimeout(t *testing.T) {
	dir := t.TempDir()
	b := &Bash{Root: dir}
	var cmd string
	if os.PathSeparator == '\\' {
		cmd = "Start-Sleep -Seconds 5"
	} else {
		cmd = "sleep 5"
	}
	args, _ := json.Marshal(map[string]any{"command": cmd, "timeout": 1})
	res := b.Exec(context.Background(), args)
	if !res.IsError {
		t.Fatal("超时应报错")
	}
	if !strings.Contains(res.Content, "超时") {
		t.Fatalf("应提示超时: %s", res.Content)
	}
}

func TestBashChineseOutput(t *testing.T) {
	dir := t.TempDir()
	b := &Bash{Root: dir}
	var cmd string
	if os.PathSeparator == '\\' {
		cmd = "Write-Output '中文输出测试'"
	} else {
		cmd = "echo 中文输出测试"
	}
	args, _ := json.Marshal(map[string]any{"command": cmd})
	res := b.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("unexpected: %s", res.Content)
	}
	if !strings.Contains(res.Content, "中文输出测试") {
		t.Fatalf("中文应正确输出（可能编码问题）: %s", res.Content)
	}
}
