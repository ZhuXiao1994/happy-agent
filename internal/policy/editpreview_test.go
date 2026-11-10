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

// Edit 的确认预览必须包含"改前/改后"两行。
//
// 里程碑 152：现有 6 个 hook 测试全用 Write，**没有一个走 Edit**，
// 所以 buildEditPreview / oneLine 覆盖率一直是 0%。
// 而 Edit 恰恰是最常用的写工具——用户在确认框里最需要看的就是这个 diff 预览。
func TestHookEditPreview(t *testing.T) {
	root := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(root, ".snaps"), "s1")
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}

	// 用一个会记录请求的 approver 拿到 preview
	rec := &recordingApprover{}
	gate := perm.NewGate(g, rec, perm.ModeDefault)
	h := NewHook(gate, snap, root)

	target := filepath.Join(root, "a.go")
	os.WriteFile(target, []byte("package a\n"), 0o644)

	args, _ := json.Marshal(map[string]string{
		"path":       "a.go",
		"old_string": "package a",
		"new_string": "package b\n\nfunc main() {}",
	})
	if err := h.Before(context.Background(), "Edit", args); err != nil {
		t.Fatalf("Edit 在工作区内应放行，实得 %v", err)
	}

	asked := rec.lastPreview
	if asked == "" {
		t.Fatal("Edit 的确认请求应带 preview（改前/改后 diff）")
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

// recordingApprover 记录最后一次请求的 preview。
type recordingApprover struct {
	lastPreview string
}

func (r *recordingApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	r.lastPreview = req.Preview
	return perm.ChoiceYes
}
