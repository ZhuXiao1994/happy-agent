package perm

import (
	"path/filepath"
	"runtime"
	"testing"
)

// 05 §3.6 承诺：系统保护目录即使 global 边界下写也永久 Deny。
func TestSystemProtectedDirsAllDenied(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows 专用")
	}
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})

	protected := []string{
		`C:\Windows\System32\evil.dll`,
		`C:\Windows\win.ini`,
		`C:\Program Files\app\x.exe`,
		`C:\Program Files (x86)\app\x.exe`,
		`C:\boot\x.bin`,
		`C:\Recovery\x.bin`,
		`C:\ProgramData\Microsoft\x.xml`,
	}
	for _, p := range protected {
		if d := g.Write(p); d != Deny {
			t.Errorf("%s 应被永久 Deny，实得 %v", p, d)
		}
	}
}

// 但读取这些目录是允许的（文档明确说明：读允许、写禁止）。
func TestSystemProtectedDirsReadable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows 专用")
	}
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	if d := g.Read(`C:\Windows\win.ini`); d != Allow {
		t.Errorf("global 边界下读系统目录应允许，实得 %v", d)
	}
}

// 普通用户目录在 global 下应可写（不被误判为系统目录）。
func TestUserDirNotProtected(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	// 用测试临时目录模拟用户目录
	if d := g.Write(filepath.Join(t.TempDir(), "x.txt")); d == Deny {
		t.Error("普通用户目录不应被当作系统保护目录")
	}
}
