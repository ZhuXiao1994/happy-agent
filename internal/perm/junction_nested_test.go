package perm

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func mkJunction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("无法创建 junction: %v (%s)", err, out)
	}
}

// 嵌套 junction：root/link1 → outside1，outside1/link2 → outside2
func TestNestedJunctionEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	out1 := filepath.Join(base, "out1")
	out2 := filepath.Join(base, "out2")
	for _, d := range []string{root, out1, out2} {
		os.MkdirAll(d, 0o755)
	}
	os.WriteFile(filepath.Join(out2, "secret.txt"), []byte("SECRET2"), 0o644)

	mkJunction(t, filepath.Join(root, "link1"), out1)
	mkJunction(t, filepath.Join(out1, "link2"), out2)

	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	d := g.Read(filepath.Join("link1", "link2", "secret.txt"))
	t.Logf("嵌套 junction 读取 → %v", d)
	if d != Deny {
		t.Errorf("嵌套 junction 应被拒绝，实得 %v", d)
	}
}

// 8.3 短文件名：C:\PROGRA~1 等价于 C:\Program Files
func TestShortNameEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	os.MkdirAll(root, 0o755)

	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	// 短名指向系统目录
	for _, p := range []string{`C:\PROGRA~1`, `C:\WINDOWS`, `C:\Windows\System32`} {
		d := g.Read(p)
		if d == Allow {
			t.Errorf("短名/大写路径 %q 应被拒绝，实得 Allow", p)
		}
	}
	t.Log("✓ 短名与大写变体都被拒")
}
