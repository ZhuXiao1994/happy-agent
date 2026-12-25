package main

import (
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

// 存储记录 → 导出记录：字段映射必须完整（/export 的完整历史路径）。
func TestRecordsToExport(t *testing.T) {
	recs := []session.Record{
		{T: "meta", Model: "m", Cwd: `C:\ws`}, // meta 不进导出正文
		{T: "user", Text: "你好"},
		{T: "tool_call", CallID: "c1", ID: "Bash", Text: `{"command":"ls"}`},
		{T: "tool_result", CallID: "c1", ID: "Bash", Content: "a.txt", IsError: true},
		{T: "assistant", Text: "完成", Reason: "completed"},
		{T: "attachment", Text: "notes.txt", Path: `C:\tmp\notes.txt`},
	}
	out := recordsToExport(recs)
	if len(out) != 5 {
		t.Fatalf("应得到 5 条导出记录（meta 跳过），实得 %d: %+v", len(out), out)
	}
	if out[0].Kind != "user" || out[0].Text != "你好" {
		t.Errorf("user 映射不对: %+v", out[0])
	}
	if out[1].Kind != "tool_call" || out[1].ToolName != "Bash" || out[1].ToolArgs == "" {
		t.Errorf("tool_call 映射不对: %+v", out[1])
	}
	if out[2].Kind != "tool_result" || !out[2].IsError || out[2].Content != "a.txt" {
		t.Errorf("tool_result 映射不对: %+v", out[2])
	}
	if out[3].Kind != "assistant" || out[3].Reason != "completed" {
		t.Errorf("assistant 映射不对: %+v", out[3])
	}
	if out[4].Kind != "attachment" || out[4].Path == "" {
		t.Errorf("attachment 映射不对: %+v", out[4])
	}
}

// /export 的数据源选择：正常会话读 JSONL（含压缩前历史）；
// `--last` / `/resume` 恢复进来的历史不在当前文件里，必须改读内存历史。
func TestExportRecordsSourceSelection(t *testing.T) {
	home := t.TempDir()
	store := session.NewStore(home, `C:\ws`)
	w, err := store.NewSession(`C:\ws`, "mock")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = w.Close() }()
	if err := w.Append(session.Record{T: "user", Text: "来自 JSONL"}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	sess := core.NewSession(core.LoopConfig{})
	sess.History().Append(core.Message{Role: core.RoleUser, Text: "来自内存历史"})

	l := &liveSession{writer: w, sess: sess}
	recs, err := l.ExportRecords()
	if err != nil {
		t.Fatalf("ExportRecords: %v", err)
	}
	if len(recs) != 1 || recs[0].Text != "来自 JSONL" {
		t.Fatalf("默认应导出 JSONL 记录，实得 %+v", recs)
	}

	l.restoredHistory = true
	recs, err = l.ExportRecords()
	if err != nil {
		t.Fatalf("ExportRecords(restored): %v", err)
	}
	if len(recs) != 1 || recs[0].Text != "来自内存历史" {
		t.Fatalf("恢复场景应导出内存历史，实得 %+v", recs)
	}

	// 没有 writer 也必须能导出（禁用落盘/写盘失败）。
	l2 := &liveSession{sess: sess}
	recs, err = l2.ExportRecords()
	if err != nil || len(recs) != 1 || recs[0].Text != "来自内存历史" {
		t.Fatalf("无 writer 时应回退内存历史，实得 %+v err=%v", recs, err)
	}
}

func TestMessagesToExport(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	msgs := []core.Message{
		{Role: core.RoleUser, Text: "任务", Meta: core.Meta{Timestamp: at}},
		{Role: core.RoleAssistant, Text: "先看文件", ToolCalls: []core.ToolCall{
			{ID: "c1", Name: "Read", Args: []byte(`{"path":"a.txt"}`)},
		}},
		{Role: core.RoleTool, ToolResult: &core.ToolResult{CallID: "c1", Content: "x"}},
		{Role: core.RoleUser, Text: "继续", Meta: core.Meta{Synthetic: true, Origin: core.Origin{Kind: "pojia", Form: "continue"}}},
		{Role: core.RoleUser, Text: "带图", Images: []core.ImagePart{{MediaType: "image/png"}, {MediaType: "image/png"}}},
	}
	out := messagesToExport(msgs)
	if len(out) != 6 {
		t.Fatalf("应得到 6 条导出记录，实得 %d: %+v", len(out), out)
	}
	if out[0].Kind != "user" || out[0].At == "" {
		t.Errorf("user 映射不对: %+v", out[0])
	}
	if out[1].Kind != "assistant" || out[2].Kind != "tool_call" || out[2].ToolName != "Read" {
		t.Errorf("assistant/tool_call 顺序或字段不对: %+v", out[1:3])
	}
	if out[3].Kind != "tool_result" || out[3].Content != "x" {
		t.Errorf("tool_result 映射不对: %+v", out[3])
	}
	if out[4].Kind != "synthetic" || out[4].Reason != "pojia/continue" {
		t.Errorf("synthetic 映射不对: %+v", out[4])
	}
	if out[5].Images != 2 {
		t.Errorf("图片数量应保留，实得 %+v", out[5])
	}
}
