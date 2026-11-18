package main

import (
	"os"
	"path/filepath"
	"testing"
)

// T5：listWorkspaceChildren 只列一级子目录，排除隐藏目录与 .happy，按名字排序。
func TestListWorkspaceChildren(t *testing.T) {
	dir := t.TempDir()
	// 建目录：alpha、beta（应列入）；.git、.happy、.hidden（应排除）；普通文件（应排除）。
	for _, d := range []string{"beta", "alpha", ".git", ".happy", ".hidden"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("x"), 0o644)

	got, err := listWorkspaceChildren(dir)
	if err != nil {
		t.Fatalf("listWorkspaceChildren 出错: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("应只列 2 个子目录（alpha,beta），实得 %d 个: %+v", len(got), got)
	}
	if got[0].Name != "alpha" || got[1].Name != "beta" {
		t.Errorf("应按名字排序为 alpha,beta，实得 %s,%s", got[0].Name, got[1].Name)
	}
	if got[0].Path != filepath.Join(dir, "alpha") {
		t.Errorf("Path 拼接错误: %s", got[0].Path)
	}
}

// T5：listWorkspaceChildren 对空目录返回空切片（不是错误）。
func TestListWorkspaceChildrenEmpty(t *testing.T) {
	dir := t.TempDir()
	got, err := listWorkspaceChildren(dir)
	if err != nil {
		t.Fatalf("空目录不应报错: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("空目录应返回空切片，实得 %d", len(got))
	}
}

// T5：resolveWorkspaceTarget 支持相对当前工作区与绝对路径。
func TestResolveWorkspaceTarget(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "sub")
	os.MkdirAll(sub, 0o755)

	// 相对路径："sub" 相对 base → base/sub。
	got, err := resolveWorkspaceTarget(base, "sub")
	if err != nil {
		t.Fatal(err)
	}
	if got != sub {
		t.Errorf("相对路径解析错误: got %s want %s", got, sub)
	}

	// 绝对路径：原样（规范化后）。
	got2, err := resolveWorkspaceTarget(base, sub)
	if err != nil {
		t.Fatal(err)
	}
	if got2 != sub {
		t.Errorf("绝对路径解析错误: got %s want %s", got2, sub)
	}
}
