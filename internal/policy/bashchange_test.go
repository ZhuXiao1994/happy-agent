package policy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tools"
)

// Bash 改动必须被检测到——它没有快照，/undo 救不回来。
//
// 里程碑 165：Hook 的 switch 里 Bash 直接落到最后 return nil，
// 完全不管它改了什么。用户 /undo 之后以为都回滚了，
// 实际 Bash 删的文件早就没了。
func TestBashChangesAreDetected(t *testing.T) {
	root := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(root, ".snaps"), "s1")
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	gate := perm.NewGate(g, &allowAll{}, perm.ModeYolo)
	h := NewHook(gate, snap, root)

	var gotAdded, gotRemoved, gotModified []string
	h.SetBashChangeObserver(func(a, r, m []string, omitted int) {
		gotAdded, gotRemoved, gotModified = a, r, m
	})

	// 准备文件
	keep := filepath.Join(root, "keep.txt")
	mod := filepath.Join(root, "mod.txt")
	os.WriteFile(keep, []byte("x"), 0o644)
	os.WriteFile(mod, []byte("x"), 0o644)

	// 用写命令：只读命令（Get-Content/echo）现在会直接跳过指纹扫描，
	// 不进入"Bash 改了什么"的检测。这里验证的是写命令的 diff 路径。
	args, _ := json.Marshal(map[string]string{"command": "Set-Content out.txt hi"})

	// Before：记录指纹
	if err := h.Before(context.Background(), "Bash", args); err != nil {
		t.Fatalf("Before: %v", err)
	}

	// 模拟 Bash 改动文件
	os.Remove(keep)
	os.WriteFile(mod, []byte("changed-content"), 0o644)
	os.WriteFile(filepath.Join(root, "new.txt"), []byte("n"), 0o644)

	// After：比对
	h.After(context.Background(), "Bash", args, tools.Result{Content: "hi"})

	t.Logf("added=%v removed=%v modified=%v", gotAdded, gotRemoved, gotModified)
	if len(gotRemoved) == 0 {
		t.Error("应检测到被删除的 keep.txt")
	}
	if len(gotModified) == 0 {
		t.Error("应检测到被修改的 mod.txt")
	}
	if len(gotAdded) == 0 {
		t.Error("应检测到新建的 new.txt")
	}
}

// 只读命令不应触发全工作区指纹扫描：既不产生误报，也不该在主目录
// 启动时让一条 Get-Content 卡几分钟。
func TestBashReadOnlySkipsFingerprint(t *testing.T) {
	root := t.TempDir()
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	gate := perm.NewGate(g, &allowAll{}, perm.ModeYolo)
	h := NewHook(gate, nil, root)
	h.SetBashChangeObserver(func(a, r, m []string, omitted int) {
		t.Fatal("只读命令不应触发 Bash 改动通知")
	})

	args, _ := json.Marshal(map[string]string{"command": "Get-Content a.txt"})
	if err := h.Before(context.Background(), "Bash", args); err != nil {
		t.Fatalf("Before: %v", err)
	}
	if h.bashBefore != nil {
		t.Fatal("只读命令不应记录工作区指纹")
	}
	h.After(context.Background(), "Bash", args, tools.Result{})
}
