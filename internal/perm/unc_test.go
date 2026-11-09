package perm

import (
	"path/filepath"
	"testing"
)

func TestOtherEscapeForms(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})

	cases := []string{
		`\\server\share\secret.txt`, // UNC
		`\\?\C:\Windows\win.ini`,    // 长路径前缀
		`\\.\C:\Windows\win.ini`,    // 设备命名空间
		`C:\Windows\win.ini`,
		`c:\windows\WIN.INI`,            // 大小写
		`C:/Windows/win.ini`,            // 正斜杠
		`C:\Windows\..\Windows\win.ini`, // 中间 ..
	}
	for _, p := range cases {
		d := g.Read(p)
		t.Logf("%-40s → %v", p, d)
		if d == Allow {
			t.Errorf("%q 应被拒绝", p)
		}
	}
}
