package perm

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 05 §3.3 表格逐条验证。
func TestEscapeTable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows 专用")
	}
	root := t.TempDir()
	g, err := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("dotdot", func(t *testing.T) {
		if d := g.Read("../foo.txt"); d != Deny {
			t.Errorf("../foo.txt 应 Deny，实得 %v", d)
		}
	})
	t.Run("windows_system32", func(t *testing.T) {
		if d := g.Read(`..\..\Windows\system32`); d != Deny {
			t.Errorf("应 Deny，实得 %v", d)
		}
	})
	t.Run("subdir_escape", func(t *testing.T) {
		if d := g.Read("subdir/../../outside"); d != Deny {
			t.Errorf("应 Deny，实得 %v", d)
		}
	})
	t.Run("prefix_trap", func(t *testing.T) {
		// root 是 t.TempDir()，构造同前缀兄弟目录
		sibling := root + "-evil"
		if d := g.Read(sibling + `\x.txt`); d != Deny {
			t.Errorf("前缀陷阱应 Deny，实得 %v", d)
		}
	})
	t.Run("unc_long_path", func(t *testing.T) {
		// \\?\C:\... 这类前缀必须仍然被拦住
		p := `\\?\C:\Windows\System32\evil.dll`
		if d := g.Read(p); d != Deny {
			t.Errorf("UNC 长路径应 Deny，实得 %v", d)
		}
	})
	t.Run("abs_inside_allowed", func(t *testing.T) {
		os.WriteFile(filepath.Join(root, "ok.txt"), []byte("x"), 0o644)
		if d := g.Read(filepath.Join(root, "ok.txt")); d != Allow {
			t.Errorf("工作区内绝对路径应 Allow，实得 %v", d)
		}
	})
}
