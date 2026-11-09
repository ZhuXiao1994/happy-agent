package perm

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBashWriteInGlobalBoundary(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")

	// global 边界：读放开
	g, err := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	if err != nil {
		t.Fatal(err)
	}
	gate := NewGate(g, nil, ModeYolo)

	cases := []string{
		`Remove-Item C:\Windows\win.ini -Force`,
		`Set-Content C:\Windows\test.txt "x"`,
		`New-Item C:\Windows\evil.txt`,
	}
	for _, c := range cases {
		err := gate.CheckCommand(t.Context(), c)
		t.Logf("%-45s → %v", c, err)
		if err == nil {
			t.Errorf("写系统目录的命令应被拒绝: %q", c)
		}
	}
}

// 修复不能误伤：工作区内写命令、只读命令都要正常放行。
func TestBashWriteStillWorksInside(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	os.MkdirAll(root, 0o755)

	for _, boundary := range []Boundary{BoundaryWorkspace, BoundaryGlobal} {
		g, err := NewGuard(Policy{Root: root, Boundary: boundary})
		if err != nil {
			t.Fatal(err)
		}
		gate := NewGate(g, nil, ModeYolo)

		ok := []string{
			`Set-Content out.txt "x"`,
			`New-Item -ItemType Directory sub`,
			`Remove-Item old.txt`,
			`Get-Content in.txt`,
			`Get-ChildItem`,
		}
		for _, c := range ok {
			if err := gate.CheckCommand(t.Context(), c); err != nil {
				t.Errorf("[%v] 工作区内的命令被误拒: %q → %v", boundary, c, err)
			}
		}
	}
	t.Log("✓ 工作区内的读写命令在两个边界下都正常")
}

// 只读命令读系统目录在 global 边界下应放行（读放开是 global 的定义）。
func TestReadSystemFileAllowedInGlobal(t *testing.T) {
	base := t.TempDir()
	g, _ := NewGuard(Policy{Root: filepath.Join(base, "root"), Boundary: BoundaryGlobal})
	gate := NewGate(g, nil, ModeYolo)
	if err := gate.CheckCommand(t.Context(), `Get-Content C:\Windows\win.ini`); err != nil {
		t.Errorf("global 边界下读系统文件应放行，实得 %v", err)
	} else {
		t.Log("✓ global 下读系统文件正常")
	}
}
