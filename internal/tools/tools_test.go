package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tmpRoot(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "a.go"), []byte("package a\nfunc Foo() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(d, "sub", "b.go"), []byte("package sub\nfunc Bar() {}\n"), 0o644)
	return d
}

func TestReadLines(t *testing.T) {
	root := tmpRoot(t)
	r := &Read{Root: root}
	res := r.Exec(context.Background(), json.RawMessage(`{"path":"a.go"}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	if !strings.Contains(res.Content, "package a") || !strings.Contains(res.Content, "→") {
		t.Fatalf("应含行号与内容: %q", res.Content)
	}
}

func TestReadMissing(t *testing.T) {
	r := &Read{Root: t.TempDir()}
	res := r.Exec(context.Background(), json.RawMessage(`{"path":"nope.go"}`))
	if !res.IsError {
		t.Fatal("不存在的文件应为错误")
	}
	if !strings.Contains(res.Content, "Glob") {
		t.Fatalf("错误信息应给出下一步建议: %q", res.Content)
	}
}

func TestGlobFinds(t *testing.T) {
	root := tmpRoot(t)
	g := &Glob{Root: root}
	res := g.Exec(context.Background(), json.RawMessage(`{"pattern":"**/*.go"}`))
	if res.IsError {
		t.Fatalf("unexpected: %s", res.Content)
	}
	if !strings.Contains(res.Content, "a.go") || !strings.Contains(res.Content, "b.go") {
		t.Fatalf("应找到两个 go 文件: %q", res.Content)
	}
}

func TestGrepContent(t *testing.T) {
	root := tmpRoot(t)
	g := &Grep{Root: root}
	res := g.Exec(context.Background(), json.RawMessage(`{"pattern":"Foo","glob":"*.go"}`))
	if res.IsError {
		t.Fatalf("unexpected: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Foo") || !strings.Contains(res.Content, "a.go") {
		t.Fatalf("应匹配 a.go 中的 Foo: %q", res.Content)
	}
}

func TestGrepNoMatch(t *testing.T) {
	root := tmpRoot(t)
	g := &Grep{Root: root}
	res := g.Exec(context.Background(), json.RawMessage(`{"pattern":"ZZZNotThere"}`))
	if res.IsError {
		t.Fatal("无匹配不是错误")
	}
	if !strings.Contains(res.Content, "没有匹配") {
		t.Fatalf("应提示无匹配: %q", res.Content)
	}
}

func TestRegistrySpecsReadOnly(t *testing.T) {
	reg := NewRegistry()
	reg.Add(&Read{})
	reg.Add(&Glob{})
	reg.Add(&Grep{})
	reg.Add(stubWriteTool{})
	reg.Add(stubExternalParallelTool{})
	all := reg.Specs()
	ro := reg.SpecsReadOnly()
	if len(all) != 5 {
		t.Fatalf("all=%d want 5", len(all))
	}
	if len(ro) != 3 {
		t.Fatalf("readonly=%d want 3", len(ro))
	}
	for _, s := range ro {
		if s.Name == "Write" || s.Name == "mcp__fake__parallel" {
			t.Fatalf("只读集合不应含 %s", s.Name)
		}
	}
}

type stubWriteTool struct{}

func (stubWriteTool) Name() string            { return "Write" }
func (stubWriteTool) Parallel() bool          { return false }
func (stubWriteTool) Describe() string        { return "write" }
func (stubWriteTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (stubWriteTool) Exec(context.Context, json.RawMessage) Result {
	return Result{}
}

type stubExternalParallelTool struct{}

func (stubExternalParallelTool) Name() string            { return "mcp__fake__parallel" }
func (stubExternalParallelTool) Parallel() bool          { return true }
func (stubExternalParallelTool) Describe() string        { return "external parallel tool" }
func (stubExternalParallelTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (stubExternalParallelTool) Exec(context.Context, json.RawMessage) Result {
	return Result{}
}
