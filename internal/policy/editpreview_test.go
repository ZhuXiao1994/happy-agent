package policy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/perm"
	"happy-agent/internal/session"
)

// buildEditPreview 必须包含"改前/改后"两行。
//
// 里程碑 152：现有 6 个 hook 测试全用 Write，**没有一个走 Edit**，
// 所以 buildEditPreview / oneLine 覆盖率一直是 0%。
// 而 Edit 恰恰是最常用的写工具。
//
// 里程碑（权限规格变更）：当前目录内写入不再逐次询问，因此确认框不再出现，
// 无法再通过 Approver 捕获 preview。改为直接测试预览构造函数本身，
// 确保预览逻辑正确（若将来某边界仍需确认，预览即刻可用）。
func TestBuildEditPreview(t *testing.T) {
	args, _ := json.Marshal(map[string]string{
		"path":       "a.go",
		"old_string": "package a",
		"new_string": "package b\n\nfunc main() {}",
	})
	asked := buildEditPreview(args)
	if asked == "" {
		t.Fatal("Edit 预览不应为空")
	}
	if !strings.Contains(asked, "- package a") {
		t.Errorf("preview 应含删除行，实得 %q", asked)
	}
	if !strings.Contains(asked, "+ package b") {
		t.Errorf("preview 应含新增行，实得 %q", asked)
	}
	// 多行要被压成一行（用 ⏎ 表示换行），否则确认框会被撑爆
	if strings.Contains(asked, "\n\n") {
		t.Errorf("多行新内容应压平，实得 %q", asked)
	}
	t.Logf("preview: %s", asked)
}

// v1.14 规格：Edit 在 workspace 内：Ask（default）触发普通确认（MustApprove=false），Auto（yolo）直接放行。
func TestHookEditAllowsInsideNoAsk(t *testing.T) {
	root := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(root, ".snaps"), "s1")
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordingApprover{}
	askGate := perm.NewGate(g, rec, perm.ModeDefault)
	hAsk := NewHook(askGate, snap, root)

	target := filepath.Join(root, "a.go")
	os.WriteFile(target, []byte("package a\n"), 0o644)
	args, _ := json.Marshal(map[string]string{
		"path": "a.go", "old_string": "package a", "new_string": "package b",
	})
	if err := hAsk.Before(context.Background(), "Edit", args); err != nil {
		t.Fatalf("Ask 档经确认后工作区内 Edit 应放行，实得 %v", err)
	}
	if !rec.called {
		t.Error("Ask（default）档工作区内 Edit 应触发确认")
	}

	// Auto（yolo）档：0 次弹窗直接放行
	rec2 := &recordingApprover{}
	autoGate := perm.NewGate(g, rec2, perm.ModeYolo)
	hAuto := NewHook(autoGate, snap, root)
	if err := hAuto.Before(context.Background(), "Edit", args); err != nil {
		t.Fatalf("Auto 档工作区内 Edit 应放行，实得 %v", err)
	}
	if rec2.called {
		t.Error("Auto（yolo）档工作区内 Edit 不应触发确认")
	}
}

// recordingApprover 记录最后一次请求的 preview 与是否被调用。
type recordingApprover struct {
	lastPreview string
	called      bool
}

func (r *recordingApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	r.called = true
	r.lastPreview = req.Preview
	return perm.ChoiceYes
}
