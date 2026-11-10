package perm

import (
	"os"
	"path/filepath"
	"testing"
)

// junction 保护由两个纯函数承担：isJunction / resolveJunction。
//
// 里程碑 154：端到端测试 TestJunctionCannotWriteSystemDir 在本机被 SKIP，
// 因为 Go 子进程里 `mklink /J` 报 Access denied（沙箱对子进程的限制，
// 和 python.exe 是同一现象）。
//
// 但**保护逻辑本身**不需要真的创建 junction 就能验证：
// 它靠 Lstat 的 ModeIrregular 和 Readlink 的返回值判断。
// 这两个函数必须单独测，否则"安全测试被跳过"就等于"没有测试"。
func TestIsJunctionOnNormalDir(t *testing.T) {
	dir := t.TempDir()
	if isJunction(dir) {
		t.Errorf("普通目录不该被判为 junction: %s", dir)
	}
}

func TestIsJunctionOnFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(f, []byte("x"), 0o644)
	if isJunction(f) {
		t.Error("普通文件不该被判为 junction")
	}
}

func TestIsJunctionOnMissing(t *testing.T) {
	if isJunction(filepath.Join(t.TempDir(), "nonexistent")) {
		t.Error("不存在的路径不该被判为 junction")
	}
}

// resolveJunction 对非 junction 返回空串（调用方按"无法确认"处理）。
func TestResolveJunctionOnNormalDir(t *testing.T) {
	dir := t.TempDir()
	if got := resolveJunction(dir); got != "" {
		t.Errorf("普通目录应返回空串，实得 %q", got)
	}
}

func TestResolveJunctionOnMissing(t *testing.T) {
	if got := resolveJunction(filepath.Join(t.TempDir(), "nope")); got != "" {
		t.Errorf("不存在的路径应返回空串，实得 %q", got)
	}
}

// evalSymlinksForTarget 对不存在的路径要能优雅处理（返回原值，不 panic）。
func TestEvalSymlinksForMissing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ghost", "file.txt")
	got := evalSymlinksForTarget(p)
	if got == "" {
		t.Error("不该返回空串（那会让调用方误判为越界）")
	}
	t.Logf("对不存在路径返回: %s", got)
}
