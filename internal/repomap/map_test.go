package repomap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildFindsSymbols(t *testing.T) {
	dir := t.TempDir()
	writeGo(t, dir, "a.go", `package a

func Foo() {}

type Bar struct{}

func (b *Bar) Method() {}
`)
	m, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	files, syms := m.Stats()
	if files != 1 {
		t.Fatalf("files=%d want 1", files)
	}
	if syms < 3 {
		t.Fatalf("syms=%d want >=3", syms)
	}
	text := m.Render(3000)
	if !strings.Contains(text, "Foo") || !strings.Contains(text, "Bar") {
		t.Fatalf("渲染应含符号名: %s", text)
	}
}

func TestBuildSkipsIgnoredDirs(t *testing.T) {
	dir := t.TempDir()
	writeGo(t, dir, "a.go", "package a\nfunc Foo() {}\n")
	writeGo(t, filepath.Join(dir, "node_modules"), "b.go", "package b\nfunc Bar() {}\n")
	m, _ := Build(dir)
	for _, f := range m.Files {
		if strings.Contains(f.Path, "node_modules") {
			t.Fatal("应跳过 node_modules")
		}
	}
}

func TestRenderRespectsBudget(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 10; i++ {
		writeGo(t, dir, string(rune('a'+i))+".go", "package x\nfunc Function"+string(rune('A'+i))+"() {}\n")
	}
	m, _ := Build(dir)
	tiny := m.Render(20) // 极小预算
	if len(tiny) > 500 {
		t.Fatalf("应受预算限制，实得 %d 字符", len(tiny))
	}
	full := m.Render(10000)
	if len(full) <= len(tiny) {
		t.Fatal("大预算应渲染更多内容")
	}
}

func TestPythonAndTypeScript(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.py"), []byte("def foo():\n    pass\nclass Bar:\n    pass\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.ts"), []byte("export function baz() {}\nexport class Qux {}\n"), 0o644)
	m, _ := Build(dir)
	text := m.Render(5000)
	for _, want := range []string{"foo", "Bar", "baz", "Qux"} {
		if !strings.Contains(text, want) {
			t.Fatalf("应含 %s: %s", want, text)
		}
	}
}

func writeGo(t *testing.T, dir, name, content string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
