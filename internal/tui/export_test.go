package tui

import (
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sampleExportRecords() []ExportRecord {
	return []ExportRecord{
		{Kind: "user", Text: "帮我做一个文本阅读器"},
		{Kind: "tool_call", ToolName: "Bash", ToolArgs: `{"command":"Get-ChildItem -Recurse"}`, CallID: "c1"},
		{Kind: "tool_result", ToolName: "Bash", CallID: "c1", Content: "a.txt\nb.txt"},
		{Kind: "assistant", Text: "工作区是空的，我先确认工具链可用。"},
	}
}

func sampleExportMeta() ExportMeta {
	return ExportMeta{
		Workspace:  `C:\work\proj`,
		Model:      "deepseek-v4.1-flash",
		Mode:       "plan",
		SessionID:  "20261201-120000-abcd",
		ExportedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
	}
}

// Markdown 导出必须包含头部信息、用户/助手正文、工具调用目标与结果。
func TestRenderExportMarkdown(t *testing.T) {
	md := RenderExportMarkdown(sampleExportRecords(), sampleExportMeta())
	for _, want := range []string{
		"# happy 会话导出",
		"工作区", `C:\work\proj`,
		"deepseek-v4.1-flash",
		"plan",
		"20261201-120000-abcd",
		"👤 用户", "帮我做一个文本阅读器",
		"🔧 工具调用 Bash",
		"$ Get-ChildItem -Recurse",
		"结果（成功）", "a.txt",
		"🤖 助手", "工作区是空的",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown 应含 %q，实际:\n%s", want, md)
		}
	}
}

// 工具结果超长按行截断并标注；且不能把围栏提前闭合（内容里的 ``` 要处理）。
func TestRenderExportMarkdownTruncates(t *testing.T) {
	var lines []string
	for i := 0; i < 100; i++ {
		lines = append(lines, "line")
	}
	lines[0] = "a ``` b" // 内容里有三反引号，围栏必须加长
	recs := []ExportRecord{
		{Kind: "tool_result", ToolName: "Bash", Content: strings.Join(lines, "\n")},
	}
	md := RenderExportMarkdown(recs, sampleExportMeta())
	if strings.Contains(md, "（已截断") == false {
		t.Errorf("超长结果应带截断提示，实际:\n%s", md)
	}
	if !strings.Contains(md, "原 100 行") {
		t.Errorf("截断提示应写原行数，实际:\n%s", md)
	}
	// 围栏必须比内容里最长的反引号更长：出现 ```` 或更长的围栏。
	if !strings.Contains(md, "````text") {
		t.Errorf("内容含 ``` 时围栏应加长，实际:\n%s", md)
	}
}

// 空内容 / 失败结果要有明确标注。
func TestRenderExportMarkdownEdgeCases(t *testing.T) {
	recs := []ExportRecord{
		{Kind: "tool_result", ToolName: "Bash", Content: "", IsError: true},
		{Kind: "synthetic", Text: "继续执行", Reason: "pojia/continue"},
		{Kind: "attachment", Text: "notes.txt", Path: `C:\tmp\notes.txt`},
	}
	md := RenderExportMarkdown(recs, sampleExportMeta())
	for _, want := range []string{"结果（失败）", "（无输出）", "⚙️ 系统注入", "pojia/continue", "📎 附件", "notes.txt"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown 应含 %q，实际:\n%s", want, md)
		}
	}
}

// JSON 导出必须是合法 JSON，且字段可直接被程序消费。
func TestRenderExportJSON(t *testing.T) {
	data, err := RenderExportJSON(sampleExportRecords(), sampleExportMeta())
	if err != nil {
		t.Fatalf("RenderExportJSON: %v", err)
	}
	var got struct {
		Format    string         `json:"format"`
		SessionID string         `json:"session_id"`
		Records   []ExportRecord `json:"records"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("导出的 JSON 不合法: %v\n%s", err, data)
	}
	if got.Format != "happy-session-export/1" {
		t.Errorf("format = %q", got.Format)
	}
	if got.SessionID != "20261201-120000-abcd" {
		t.Errorf("session_id = %q", got.SessionID)
	}
	if len(got.Records) != 4 || got.Records[1].ToolName != "Bash" {
		t.Errorf("records 不对: %+v", got.Records)
	}
}

// 空记录也要给出合法 JSON（records 为 []，不是 null）。
func TestRenderExportJSONEmpty(t *testing.T) {
	data, err := RenderExportJSON(nil, sampleExportMeta())
	if err != nil {
		t.Fatalf("RenderExportJSON: %v", err)
	}
	if !strings.Contains(string(data), `"records": []`) {
		t.Errorf("空记录的 records 应为 []，实际:\n%s", data)
	}
}

// CSV 导出：固定英文表头、一行一条记录、内容按 RFC 4180 转义。
func TestRenderExportCSV(t *testing.T) {
	recs := []ExportRecord{
		{Kind: "user", Text: "含逗号,和\n换行"},
		{Kind: "tool_call", ToolName: "Bash", ToolArgs: `{"command":"ls"}`},
		{Kind: "tool_result", ToolName: "Bash", Content: "a,b", IsError: true},
	}
	data, err := RenderExportCSV(recs, sampleExportMeta())
	if err != nil {
		t.Fatalf("RenderExportCSV: %v", err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil {
		t.Fatalf("CSV 不合法: %v\n%s", err, data)
	}
	if len(rows) != 4 {
		t.Fatalf("应有 表头+3 行，实得 %d:\n%s", len(rows), data)
	}
	want := []string{"index", "kind", "tool", "args", "text", "content", "is_error", "reason", "at"}
	if strings.Join(rows[0], "|") != strings.Join(want, "|") {
		t.Errorf("表头 = %v", rows[0])
	}
	if rows[1][1] != "user" || rows[1][4] != "含逗号,和\n换行" {
		t.Errorf("用户行转义不对: %q", rows[1])
	}
	if rows[2][2] != "Bash" || rows[2][3] != `{"command":"ls"}` {
		t.Errorf("tool_call 行不对: %v", rows[2])
	}
	if rows[3][6] != "true" || rows[3][5] != "a,b" {
		t.Errorf("tool_result 行不对: %v", rows[3])
	}
}

func TestFenceFor(t *testing.T) {
	if got := fenceFor("no backticks"); got != "```" {
		t.Errorf("无冲突时应 3 反引号，实得 %q", got)
	}
	if got := fenceFor("```"); got != "````" {
		t.Errorf("内容含 ``` 时应 4 反引号，实得 %q", got)
	}
	if got := fenceFor("``````"); got != "```````" {
		t.Errorf("内容含 6 反引号时应 7，实得 %q", got)
	}
}
