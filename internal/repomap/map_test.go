package repomap

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// 里程碑 215：主目录下启动时 Build 无上限，实测 3m49s / 169,788 文件，
// 表现为"输入 happy 直接卡住"。以下三条守住"超限必须停且必须可见"。
func TestBuildTruncatesAtFileLimit(t *testing.T) {
	oldMax := maxFiles
	maxFiles = 3
	t.Cleanup(func() { maxFiles = oldMax })

	dir := t.TempDir()
	for i := 0; i < 10; i++ {
		writeGo(t, dir, fmt.Sprintf("f%d.go", i), "package a\nfunc F() {}\n")
	}
	m, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Truncated {
		t.Fatal("超过文件数上限必须标记 Truncated")
	}
	if len(m.Files) > maxFiles {
		t.Fatalf("应在上限处停止，实得 %d 个文件（上限 %d）", len(m.Files), maxFiles)
	}
	if !strings.Contains(m.Render(100000), "已截断") {
		t.Fatal("地图被截断时，渲染文本必须明确告知（否则模型会误判符号不存在）")
	}
}

func TestBuildTruncatesWhenOverTime(t *testing.T) {
	oldMax := maxBuildTime
	maxBuildTime = time.Nanosecond
	t.Cleanup(func() { maxBuildTime = oldMax })

	dir := t.TempDir()
	writeGo(t, dir, "a.go", "package a\nfunc A() {}\n")
	m, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Truncated {
		t.Fatal("超过时间上限必须标记 Truncated")
	}
}

func TestBuildSkipsUserProfileCaches(t *testing.T) {
	dir := t.TempDir()
	writeGo(t, dir, "a.go", "package a\nfunc Foo() {}\n")
	writeGo(t, filepath.Join(dir, "AppData"), "b.go", "package b\nfunc Bar() {}\n")
	writeGo(t, filepath.Join(dir, "site-packages"), "c.py", "def baz():\n    pass\n")

	m, err := Build(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Render(10000), "Foo") {
		t.Fatal("正常文件应被索引")
	}
	for _, f := range m.Files {
		if strings.Contains(f.Path, "AppData") || strings.Contains(f.Path, "site-packages") {
			t.Fatalf("应跳过用户缓存目录，实得 %s", f.Path)
		}
	}
}
