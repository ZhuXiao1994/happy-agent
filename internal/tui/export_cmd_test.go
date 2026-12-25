package tui

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func exportFakeSession(t *testing.T) (*fakeSession, string) {
	t.Helper()
	root := t.TempDir()
	fs := &fakeSession{
		mode: "plan", boundary: "workspace", wsRoot: root, modelName: "mock", sessionID: "sid-123",
		exportRecords: []ExportRecord{
			{Kind: "user", Text: "帮我做一个文本阅读器"},
			{Kind: "tool_call", ToolName: "Bash", ToolArgs: `{"command":"Get-ChildItem"}`},
			{Kind: "tool_result", ToolName: "Bash", Content: "a.txt"},
			{Kind: "assistant", Text: "好的"},
		},
	}
	return fs, root
}

// withExportDir 把"无路径时的默认导出目录"临时指到 dir。
func withExportDir(t *testing.T, dir string) {
	t.Helper()
	old := exportDirFn
	exportDirFn = func() string { return dir }
	t.Cleanup(func() { exportDirFn = old })
}

// /export 无参：默认写到**程序所在目录**（用注入目录模拟），内容可读。
func TestExportCommandDefaultToProgramDir(t *testing.T) {
	fs, _ := exportFakeSession(t)
	prog := t.TempDir()
	withExportDir(t, prog)
	r, out := newTestREPL(fs, "")
	r.handleCommand("/export")
	r.out.Flush()

	files, _ := filepath.Glob(filepath.Join(prog, "happy-export-*.md"))
	if len(files) != 1 {
		t.Fatalf("应在程序目录生成 1 个 md 导出文件，实得 %v（输出:\n%s）", files, out.String())
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("读取导出文件: %v", err)
	}
	md := string(data)
	for _, want := range []string{"# happy 会话导出", "帮我做一个文本阅读器", "$ Get-ChildItem", "好的"} {
		if !strings.Contains(md, want) {
			t.Errorf("导出内容应含 %q，实际:\n%s", want, md)
		}
	}
	if !strings.Contains(out.String(), "已导出") || !strings.Contains(out.String(), files[0]) {
		t.Errorf("输出应报告导出成功与路径，实际:\n%s", out.String())
	}
	// /export 是本地命令：不能触发模型调用（不进 turn，也就不经过权限层）。
	for _, c := range fs.commands {
		if strings.HasPrefix(c, "RUN:") {
			t.Fatalf("/export 不应触发模型调用，实际命令: %v", fs.commands)
		}
	}
}

// /export json → 默认目录下 .json；/export json <目录> → 目录不存在则创建。
func TestExportCommandFormatAndDir(t *testing.T) {
	fs, _ := exportFakeSession(t)
	prog := t.TempDir()
	withExportDir(t, prog)
	r, out := newTestREPL(fs, "")

	r.handleCommand("/export json")
	r.out.Flush()
	jsonFiles, _ := filepath.Glob(filepath.Join(prog, "happy-export-*.json"))
	if len(jsonFiles) != 1 {
		t.Fatalf("应在程序目录生成 .json，实得 %v（输出:\n%s）", jsonFiles, out.String())
	}

	// 显式目录（不存在）→ 自动创建，文件按默认名落在里面。
	dir := filepath.Join(t.TempDir(), "导出 目录")
	r.handleCommand(`/export csv "` + dir + `"`)
	r.out.Flush()
	csvFiles, _ := filepath.Glob(filepath.Join(dir, "happy-export-*.csv"))
	if len(csvFiles) != 1 {
		t.Fatalf("应创建目录并在其中生成 .csv，实得 %v（输出:\n%s）", csvFiles, out.String())
	}
	data, err := os.ReadFile(csvFiles[0])
	if err != nil {
		t.Fatalf("读取 csv: %v", err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil {
		t.Fatalf("导出 CSV 不合法: %v\n%s", err, data)
	}
	if len(rows) != 5 { // 表头 + 4 条记录
		t.Fatalf("CSV 行数 = %d，期望 5:\n%s", len(rows), data)
	}
	wantHeader := []string{"index", "kind", "tool", "args", "text", "content", "is_error", "reason", "at"}
	if strings.Join(rows[0], ",") != strings.Join(wantHeader, ",") {
		t.Errorf("CSV 表头 = %v，期望 %v", rows[0], wantHeader)
	}
	if rows[1][1] != "user" || rows[1][4] != "帮我做一个文本阅读器" {
		t.Errorf("CSV 用户行不对: %v", rows[1])
	}
}

// 显式文件路径（旧写法：按扩展名推断格式）。
func TestExportCommandLegacyPath(t *testing.T) {
	fs, root := exportFakeSession(t)
	r, out := newTestREPL(fs, "")
	r.handleCommand("/export legacy.json")
	r.out.Flush()

	path := filepath.Join(root, "legacy.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("旧写法应生成 legacy.json: %v\n输出:\n%s", err, out.String())
	}
	var payload struct {
		Format  string         `json:"format"`
		Records []ExportRecord `json:"records"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("导出的 JSON 不合法: %v", err)
	}
	if payload.Format != "happy-session-export/1" || len(payload.Records) != 4 {
		t.Errorf("JSON 内容不对: %+v", payload)
	}
}

// 带空格的引号路径必须整体解析（复用 /upload 的 parseQuotedArgs）。
func TestExportCommandQuotedPath(t *testing.T) {
	fs, root := exportFakeSession(t)
	r, out := newTestREPL(fs, "")
	r.handleCommand(`/export "my notes.md"`)
	r.out.Flush()

	path := filepath.Join(root, "my notes.md")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("引号路径应生成文件 %s: %v\n输出:\n%s", path, err, out.String())
	}
}

// 空会话：明确提示，不生成文件。
func TestExportCommandEmpty(t *testing.T) {
	prog := t.TempDir()
	withExportDir(t, prog)
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "")
	r.handleCommand("/export")
	r.out.Flush()

	if !strings.Contains(out.String(), "无法导出") {
		t.Errorf("空会话应提示无法导出，实际:\n%s", out.String())
	}
	files, _ := filepath.Glob(filepath.Join(prog, "happy-export-*"))
	if len(files) != 0 {
		t.Errorf("空会话不应生成文件，实得 %v", files)
	}
}

// 导出失败要报出来，不能静默。
func TestExportCommandError(t *testing.T) {
	fs, _ := exportFakeSession(t)
	fs.exportErr = os.ErrPermission
	withExportDir(t, t.TempDir())
	r, out := newTestREPL(fs, "")
	r.handleCommand("/export")
	r.out.Flush()
	if !strings.Contains(out.String(), "导出失败") {
		t.Errorf("失败应提示导出失败，实际:\n%s", out.String())
	}
}

// 参数不合法给出用法。
func TestExportCommandUsage(t *testing.T) {
	fs, _ := exportFakeSession(t)
	r, out := newTestREPL(fs, "")
	r.handleCommand("/export a.md b.md")
	r.out.Flush()
	if !strings.Contains(out.String(), "用法") {
		t.Errorf("参数不合法应提示用法，实际:\n%s", out.String())
	}
}

// 覆盖已有文件要提示。
func TestExportCommandOverwriteNotice(t *testing.T) {
	fs, root := exportFakeSession(t)
	r, out := newTestREPL(fs, "")
	path := filepath.Join(root, "same.md")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.handleCommand(`/export "` + path + `"`)
	r.out.Flush()
	if !strings.Contains(out.String(), "覆盖") {
		t.Errorf("覆盖已有文件应提示，实际:\n%s", out.String())
	}
}

// /export 必须注册进命令注册表（联想与 /help 可见）。
func TestExportRegisteredInRegistry(t *testing.T) {
	for _, c := range commandRegistry {
		if c.Name == "/export" {
			if c.HelpKey == "" {
				t.Fatal("/export 缺少 HelpKey")
			}
			return
		}
	}
	t.Fatal("/export 未注册进 commandRegistry")
}

// 文件系统拒绝写入时，要明确说明"这不是程序里的权限确认"（用户实测误解）。
func TestExportCommandPermissionHint(t *testing.T) {
	fs, root := exportFakeSession(t)
	r, out := newTestREPL(fs, "")
	path := filepath.Join(root, "readonly.md")
	if err := os.WriteFile(path, []byte("x"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	r.handleCommand(`/export "` + path + `"`)
	r.out.Flush()
	if !strings.Contains(out.String(), "不是程序里的权限确认") {
		t.Errorf("权限错误应说明这不是应用内确认，实际:\n%s", out.String())
	}
}

// 全角斜杠开头的命令必须被识别，不能被当成普通消息发给模型。
func TestNormalizeSlashCommand(t *testing.T) {
	cases := map[string]string{
		"／export":      "/export",
		"／export json": "/export json",
		"/export":      "/export",
		"普通消息／不是命令":    "普通消息／不是命令",
		"":             "",
	}
	for in, want := range cases {
		if got := normalizeSlashCommand(in); got != want {
			t.Errorf("normalizeSlashCommand(%q) = %q，期望 %q", in, got, want)
		}
	}
}
