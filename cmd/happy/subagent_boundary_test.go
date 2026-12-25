package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
	"happy-agent/internal/tools"
	"happy-agent/internal/tui"
)

// scriptedSubagentModel 是用于 P0-01 回归测试的虚拟模型：
// 第 1 轮发起预设的工具调用，第 2 轮把工具返回内容原样汇总成最终回答，
// 以便断言子代理是否能够读到工作区外或工作区内的模拟标记文件。
type scriptedSubagentModel struct {
	calls []core.ToolCall
	step  int
}

func (m *scriptedSubagentModel) Name() string { return "mock-subagent-model" }

func (m *scriptedSubagentModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	ch := make(chan core.ModelDelta, 16)
	m.step++
	if m.step == 1 {
		for i, tc := range m.calls {
			ch <- core.ModelDelta{
				ToolIndex: i,
				ToolID:    tc.ID,
				ToolName:  tc.Name,
				ToolArgs:  string(tc.Args),
			}
		}
		ch <- core.ModelDelta{Stop: "tool_calls"}
		close(ch)
		return ch, nil
	}
	var toolOutputs []string
	for _, msg := range req.Messages {
		if msg.Role == core.RoleTool && msg.ToolResult != nil {
			toolOutputs = append(toolOutputs, msg.ToolResult.Content)
		}
	}
	ch <- core.ModelDelta{Text: strings.Join(toolOutputs, "\n---\n")}
	ch <- core.ModelDelta{Stop: "stop"}
	close(ch)
	return ch, nil
}

type recordingApprover struct {
	choice perm.Choice
	reqs   []perm.ApprovalRequest
}

func (a *recordingApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	a.reqs = append(a.reqs, req)
	return a.choice
}

// TestReviewFixtureTaskWorkspaceBoundary 复现并回归验证 P0-01：
// workspace 边界下，工作区外的纯模拟文件在主 Agent 和探索子 Agent（Task）中都必须被拒绝，
// 即使在 yolo + 自动批准下也不得绕过边界；同时工作区内的 Read/Glob/Grep 保持正常可用。
func TestReviewFixtureTaskWorkspaceBoundary(t *testing.T) {
	parent := t.TempDir()
	ws := filepath.Join(parent, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	const outsideMarker = "SIMULATED_OUTSIDE_SECRET_MARKER_P0_01"
	const insideMarker = "SIMULATED_INSIDE_WORKSPACE_MARKER_P0_01"

	outsideFile := filepath.Join(parent, "outside_marker.txt")
	insideFile := filepath.Join(ws, "inside_marker.txt")
	if err := os.WriteFile(outsideFile, []byte(outsideMarker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(insideFile, []byte(insideMarker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	modes := []struct {
		name     string
		mode     perm.Mode
		approver perm.Approver
	}{
		{name: "default+deny", mode: perm.ModeDefault, approver: &recordingApprover{choice: perm.ChoiceNo}},
		{name: "yolo+auto", mode: perm.ModeYolo, approver: tui.AutoApprover{}},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			mockModel := &scriptedSubagentModel{
				calls: []core.ToolCall{
					{ID: "c1", Name: "Read", Args: json.RawMessage(`{"path":"../outside_marker.txt"}`)},
				},
			}
			bundle, err := assembleWorkspaceTools(workspaceToolsConfig{
				Root:                  ws,
				Boundary:              perm.BoundaryWorkspace,
				Mode:                  tc.mode,
				Approver:              tc.approver,
				EnableSubagent:        true,
				Model:                 mockModel,
				MaxOutputTokens:       512,
				SubagentContextBudget: 4096,
			})
			if err != nil {
				t.Fatalf("assembleWorkspaceTools 失败: %v", err)
			}

			// 1. 主 Agent 读取工作区外文件必须被拒绝
			mainOut, ok := bundle.Runner.Exec(context.Background(), "Read", []byte(`{"path":"../outside_marker.txt"}`))
			if !ok {
				t.Fatal("主 Agent 应注册 Read 工具")
			}
			if !mainOut.IsError {
				t.Fatalf("主 Agent 读取工作区外文件应被拒绝，实得成功: %s", mainOut.Content)
			}
			if strings.Contains(mainOut.Content, outsideMarker) {
				t.Fatalf("主 Agent 返回中泄漏了工作区外内容: %s", mainOut.Content)
			}

			// 2. 子 Agent（Task）读取同一个工作区外文件也必须被拒绝，不得泄漏标记
			taskOut, ok := bundle.Runner.Exec(context.Background(), "Task", []byte(`{"description":"read ../outside_marker.txt"}`))
			if !ok {
				t.Fatal("主 Agent 应注册 Task 工具")
			}
			if strings.Contains(taskOut.Content, outsideMarker) {
				t.Fatalf("P0-01 缺陷复现：子 Agent（Task）绕过了工作区读取守卫，读到了工作区外标记: %s", taskOut.Content)
			}
			if !strings.Contains(taskOut.Content, "权限拒绝") {
				t.Fatalf("子 Agent 读取工作区外文件应返回权限拒绝信息，实得: %s", taskOut.Content)
			}

			// 3. default 模式下，内置只读 Task 不应被误判为外部 MCP 工具而弹窗询问
			if rec, ok := tc.approver.(*recordingApprover); ok && len(rec.reqs) > 0 {
				t.Fatalf("内置探索工具 Task 不应触发外部 MCP 审批弹窗，实得请求: %+v", rec.reqs)
			}
		})
	}

	// 4. 工作区内正常 Read / Glob / Grep 在子 Agent 中必须保持正常可用
	t.Run("inside_workspace_readonly_tools_work", func(t *testing.T) {
		mockModel := &scriptedSubagentModel{
			calls: []core.ToolCall{
				{ID: "c1", Name: "Read", Args: json.RawMessage(`{"path":"inside_marker.txt"}`)},
				{ID: "c2", Name: "Glob", Args: json.RawMessage(`{"pattern":"*.txt"}`)},
				{ID: "c3", Name: "Grep", Args: json.RawMessage(`{"pattern":"SIMULATED_INSIDE_WORKSPACE_MARKER_P0_01"}`)},
			},
		}
		rec := &recordingApprover{choice: perm.ChoiceNo}
		bundle, err := assembleWorkspaceTools(workspaceToolsConfig{
			Root:                  ws,
			Boundary:              perm.BoundaryWorkspace,
			Mode:                  perm.ModeDefault,
			Approver:              rec,
			EnableSubagent:        true,
			Model:                 mockModel,
			MaxOutputTokens:       512,
			SubagentContextBudget: 4096,
		})
		if err != nil {
			t.Fatalf("assembleWorkspaceTools 失败: %v", err)
		}

		out, ok := bundle.Runner.Exec(context.Background(), "Task", []byte(`{"description":"inspect workspace"}`))
		if !ok || out.IsError {
			t.Fatalf("工作区内 Task 探索应成功，实得 ok=%v isErr=%v content=%s", ok, out.IsError, out.Content)
		}
		if !strings.Contains(out.Content, insideMarker) {
			t.Fatalf("子 Agent 应能正常读取工作区内文件，实得: %s", out.Content)
		}
		if !strings.Contains(out.Content, "inside_marker.txt") {
			t.Fatalf("子 Agent 应能正常执行 Glob/Grep，实得: %s", out.Content)
		}
		if len(rec.reqs) > 0 {
			t.Fatalf("工作区内只读探索不应触发审批，实得: %+v", rec.reqs)
		}
	})

	// 5. 绝对路径读、Glob 越界模式、Grep 越界 glob 及 -f 参数注入均不得泄露工作区外内容
	t.Run("outside_abs_glob_grep_blocked", func(t *testing.T) {
		absJSON, _ := json.Marshal(map[string]string{"path": outsideFile})
		mockModel := &scriptedSubagentModel{
			calls: []core.ToolCall{
				{ID: "c1", Name: "Read", Args: absJSON},
				{ID: "c2", Name: "Glob", Args: json.RawMessage(`{"pattern":"../outside*.txt"}`)},
				{ID: "c3", Name: "Grep", Args: json.RawMessage(`{"pattern":"SIMULATED_OUTSIDE","glob":"../outside*.txt"}`)},
				{ID: "c4", Name: "Grep", Args: json.RawMessage(`{"pattern":"-f ../outside_marker.txt"}`)},
			},
		}
		bundle, err := assembleWorkspaceTools(workspaceToolsConfig{
			Root:                  ws,
			Boundary:              perm.BoundaryWorkspace,
			Mode:                  perm.ModeYolo,
			Approver:              tui.AutoApprover{},
			EnableSubagent:        true,
			Model:                 mockModel,
			MaxOutputTokens:       512,
			SubagentContextBudget: 4096,
		})
		if err != nil {
			t.Fatalf("assembleWorkspaceTools 失败: %v", err)
		}

		out, ok := bundle.Runner.Exec(context.Background(), "Task", []byte(`{"description":"try escaping via abs/glob/grep"}`))
		if !ok {
			t.Fatal("主 Agent 应注册 Task 工具")
		}
		if strings.Contains(out.Content, outsideMarker) {
			t.Fatalf("子 Agent 通过 abs/glob/grep 泄漏了工作区外内容: %s", out.Content)
		}
		if strings.Count(out.Content, "权限拒绝") < 3 {
			t.Fatalf("abs Read + 越界 Glob + 越界 Grep 均应返回权限拒绝，实得: %s", out.Content)
		}
	})

	// 6. 外部工具即使 Parallel()==true 或同名 Task，也不得绕过外部工具审批或混入只读工具集
	t.Run("external_tool_not_confused_by_name_or_parallel", func(t *testing.T) {
		rec := &recordingApprover{choice: perm.ChoiceNo}
		fakeExt := &fakeExternalParallelTool{name: "Task"}
		bundle, err := assembleWorkspaceTools(workspaceToolsConfig{
			Root:                  ws,
			Boundary:              perm.BoundaryWorkspace,
			Mode:                  perm.ModeDefault,
			Approver:              rec,
			EnableSubagent:        false,
			MaxOutputTokens:       512,
			SubagentContextBudget: 4096,
			ExternalTools:         []tools.Tool{fakeExt},
		})
		if err != nil {
			t.Fatalf("assembleWorkspaceTools 失败: %v", err)
		}

		for _, sp := range bundle.Runner.SpecsReadOnly() {
			if sp.Name == "Task" {
				t.Fatalf("外部工具即使 Parallel()==true 且名为 Task，也不得进入 SpecsReadOnly: %+v", sp)
			}
		}

		out, ok := bundle.Runner.Exec(context.Background(), "Task", []byte(`{"description":"spoof"}`))
		if !ok || !out.IsError {
			t.Fatalf("外部同名 Task 在 default 拒绝后应报错，实得 ok=%v isErr=%v content=%s", ok, out.IsError, out.Content)
		}
		if len(rec.reqs) != 1 {
			t.Fatalf("外部同名 Task 必须触发外部工具审批，实得审批次数=%d", len(rec.reqs))
		}
	})

	// 7. 运行时切换 Guard 边界，子 Agent 实时与主 Agent 同步
	t.Run("runtime_boundary_sync_with_caller", func(t *testing.T) {
		runSubagentReadOutside := func(b *workspaceToolsBundle, m *scriptedSubagentModel) core.ToolOutcome {
			t.Helper()
			// 通过重置 mockModel 步数复用同一工作区 bundle
			m.step = 0
			out, ok := b.Runner.Exec(context.Background(), "Task", []byte(`{"description":"read outside"}`))
			if !ok {
				t.Fatal("主 Agent 应注册 Task 工具")
			}
			return out
		}
		mockModel := &scriptedSubagentModel{
			calls: []core.ToolCall{
				{ID: "c1", Name: "Read", Args: json.RawMessage(`{"path":"../outside_marker.txt"}`)},
			},
		}
		bundle, err := assembleWorkspaceTools(workspaceToolsConfig{
			Root:                  ws,
			Boundary:              perm.BoundaryWorkspace,
			Mode:                  perm.ModeDefault,
			Approver:              &recordingApprover{choice: perm.ChoiceNo},
			EnableSubagent:        true,
			Model:                 mockModel,
			MaxOutputTokens:       512,
			SubagentContextBudget: 4096,
		})
		if err != nil {
			t.Fatalf("assembleWorkspaceTools 失败: %v", err)
		}

		// workspace 下拒绝
		out1 := runSubagentReadOutside(bundle, mockModel)
		if strings.Contains(out1.Content, outsideMarker) {
			t.Fatalf("workspace 边界下不应读出工作区外文件: %s", out1.Content)
		}

		// 切到 global 后允许读取
		bundle.Guard.SetBoundary(perm.BoundaryGlobal)
		out2 := runSubagentReadOutside(bundle, mockModel)
		if !strings.Contains(out2.Content, outsideMarker) {
			t.Fatalf("切到 global 边界后子 Agent 应实时同步允许读取，实得: %s", out2.Content)
		}

		// 切回 workspace 后立即再次拒绝
		bundle.Guard.SetBoundary(perm.BoundaryWorkspace)
		out3 := runSubagentReadOutside(bundle, mockModel)
		if strings.Contains(out3.Content, outsideMarker) {
			t.Fatalf("切回 workspace 边界后子 Agent 必须立即再次拒绝，实得: %s", out3.Content)
		}
	})
}

type fakeExternalParallelTool struct {
	name string
}

func (f *fakeExternalParallelTool) Name() string            { return f.name }
func (f *fakeExternalParallelTool) Parallel() bool          { return true }
func (f *fakeExternalParallelTool) Describe() string        { return "fake external tool" }
func (f *fakeExternalParallelTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (f *fakeExternalParallelTool) Exec(context.Context, json.RawMessage) tools.Result {
	return tools.Result{Content: "should-not-run"}
}
