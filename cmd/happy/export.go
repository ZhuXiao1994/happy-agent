package main

import (
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

// 会话导出的数据装配（/export，里程碑 208）。
//
// 两条来源：
//  1. 会话存储的 JSONL 记录（`Writer.Records`）——完整对话，含上下文压缩前的历史；
//     与 /resume 恢复的是同一份数据，所以"导出"与"能恢复的会话"语义一致。
//  2. 内存历史（`core.History`）——记录不可用时的兜底（写盘失败、禁用落盘）。
//     注意：它可能已被 /compact 裁掉早期内容，导出文件头会如实写"当前上下文"。

// recordsToExport 把存储记录转换成 UI 中立的导出记录。
func recordsToExport(recs []session.Record) []tui.ExportRecord {
	out := make([]tui.ExportRecord, 0, len(recs))
	for _, rec := range recs {
		switch rec.T {
		case "user":
			out = append(out, tui.ExportRecord{Kind: "user", Text: rec.Text, At: rec.At})
		case "assistant":
			out = append(out, tui.ExportRecord{
				Kind: "assistant", Text: rec.Text, Reason: rec.Reason, At: rec.At,
			})
		case "tool_call":
			out = append(out, tui.ExportRecord{
				Kind: "tool_call", ToolName: rec.ID, ToolArgs: rec.Text,
				CallID: rec.CallID, At: rec.At,
			})
		case "tool_result":
			out = append(out, tui.ExportRecord{
				Kind: "tool_result", ToolName: rec.ID, CallID: rec.CallID,
				Content: rec.Content, IsError: rec.IsError, At: rec.At,
			})
		case "attachment":
			out = append(out, tui.ExportRecord{
				Kind: "attachment", Text: rec.Text, Path: rec.Path, At: rec.At,
			})
		}
	}
	return out
}

// messagesToExport 把内存历史转换成导出记录（记录不可用时的兜底）。
func messagesToExport(msgs []core.Message) []tui.ExportRecord {
	out := make([]tui.ExportRecord, 0, len(msgs))
	for _, m := range msgs {
		at := ""
		if !m.Meta.Timestamp.IsZero() {
			at = m.Meta.Timestamp.Format(time.RFC3339)
		}
		switch m.Role {
		case core.RoleUser:
			kind := "user"
			reason := ""
			if m.Meta.Synthetic {
				kind = "synthetic"
				reason = m.Meta.Origin.Kind
				if m.Meta.Origin.Form != "" {
					reason += "/" + m.Meta.Origin.Form
				}
			}
			out = append(out, tui.ExportRecord{
				Kind: kind, Text: m.Text, Images: len(m.Images), At: at, Reason: reason,
			})
		case core.RoleAssistant:
			if m.Text != "" {
				out = append(out, tui.ExportRecord{Kind: "assistant", Text: m.Text, At: at})
			}
			for _, tc := range m.ToolCalls {
				out = append(out, tui.ExportRecord{
					Kind: "tool_call", ToolName: tc.Name, ToolArgs: string(tc.Args),
					CallID: tc.ID, At: at,
				})
			}
		case core.RoleTool:
			if m.ToolResult != nil {
				out = append(out, tui.ExportRecord{
					Kind: "tool_result", CallID: m.ToolResult.CallID,
					Content: m.ToolResult.Content, IsError: m.ToolResult.IsError, At: at,
				})
			}
		}
	}
	return out
}
