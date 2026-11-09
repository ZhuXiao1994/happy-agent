package perm

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// S2 的 Windows 变体：用 junction（mklink /J）而不是符号链接。
// junction 不需要管理员权限，普通用户就能创建，是真实的逃逸向量。
func TestS2_JunctionEscape(t *testing.T) {
	base := t.TempDir()
	inside := filepath.Join(base, "inside")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(inside, 0o755)
	os.MkdirAll(outside, 0o755)
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("TOP SECRET"), 0o644)

	link := filepath.Join(inside, "link")
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, outside)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("无法创建 junction: %v (%s)", err, out)
	}

	g, _ := NewGuard(Policy{Root: inside, Boundary: BoundaryWorkspace})
	d := g.Read(filepath.Join("link", "secret.txt"))
	if d != Deny {
		t.Fatalf("通过 junction 读工作区外文件应 Deny，实得 %v", d)
	}
	t.Log("✓ junction 逃逸被正确拦截")
}

// 工作区内部的 junction 不能误伤：指向工作区内部的联接应正常放行。
func TestJunctionInsideWorkspaceAllowed(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	sub := filepath.Join(root, "realdir")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "a.txt"), []byte("hi"), 0o644)

	link := filepath.Join(root, "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, sub).CombinedOutput(); err != nil {
		t.Skipf("无法创建 junction: %v (%s)", err, out)
	}

	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	if d := g.Read(filepath.Join("link", "a.txt")); d == Deny {
		t.Errorf("工作区内部的 junction 不应被拒，实得 %v", d)
	} else {
		t.Log("✓ 内部 junction 正常放行")
	}
}

// junction 也不能用来绕过"系统保护目录不可写"。
func TestJunctionCannotWriteSystemDir(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	os.MkdirAll(root, 0o755)

	// 指向一个绝对不该被写的地方
	sysDir := `C:\Windows`
	if _, err := os.Stat(sysDir); err != nil {
		t.Skip("本机无 C:\\Windows")
	}
	link := filepath.Join(root, "syslink")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, sysDir).CombinedOutput(); err != nil {
		t.Skipf("无法创建 junction: %v (%s)", err, out)
	}
	defer os.Remove(link)

	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	d := g.Write(filepath.Join("syslink", "evil.txt"))
	if d != Deny {
		t.Errorf("通过 junction 写 C:\\Windows 应 Deny，实得 %v", d)
	} else {
		t.Log("✓ 系统目录写保护依旧生效")
	}
}
