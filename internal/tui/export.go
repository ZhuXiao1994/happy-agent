package tui

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"happy-agent/internal/i18n"
	"happy-agent/internal/tui/style"
)

// 会话导出（/export，里程碑 208）。
//
// 数据来源两条：
//   - 首选会话存储里的 JSONL 记录（`Session.ExportRecords`）——它包含**压缩前**
//     的完整对话，/resume 能恢复的就是这份；
//   - 记录不可用时回退到内存历史（会被 /compact 裁掉早期内容）。
//
// 渲染在这里（纯函数，可测）；读记录与落盘入口在实现了 Session 的 liveSession
// 和 REPL 的 exportFlow 里。

// 工具输出在 Markdown 里的截断上限。导出是给人读的，几十 MB 的工具输出
// 会把文件撑爆，也不可读；完整内容仍在会话记录里。
const (
	exportToolMaxLines = 60
	exportToolMaxBytes = 24 * 1024
)

// ExportRecord 是一条可供导出的会话记录（与存储层解耦的中立结构）。
type ExportRecord struct {
	Kind     string `json:"kind"` // user | assistant | tool_call | tool_result | synthetic | attachment | other
	Text     string `json:"text,omitempty"`
	ToolName string `json:"tool,omitempty"`
	ToolArgs string `json:"args,omitempty"` // 原始 JSON 参数
	CallID   string `json:"call_id,omitempty"`
	Content  string `json:"content,omitempty"`
	IsError  bool   `json:"is_error,omitempty"`
	Reason   string `json:"reason,omitempty"`
	At       string `json:"at,omitempty"`
	Images   int    `json:"images,omitempty"`
	Path     string `json:"path,omitempty"`
}

// ExportMeta 是导出文件的头部信息。
type ExportMeta struct {
	Workspace  string
	Model      string
	Mode       string
	SessionID  string
	ExportedAt time.Time
}

// RenderExportMarkdown 把记录渲染成可读的 Markdown 会话稿。
func RenderExportMarkdown(recs []ExportRecord, meta ExportMeta) string {
	var b strings.Builder
	b.WriteString("# " + i18n.T("exp.title") + "\n\n")
	row := func(k, v string) {
		if v == "" {
			return
		}
		b.WriteString("- " + k + "：" + v + "\n")
	}
	row(i18n.T("exp.workspace"), codeSpan(meta.Workspace))
	row(i18n.T("exp.model"), codeSpan(meta.Model))
	row(i18n.T("exp.mode"), meta.Mode)
	row(i18n.T("exp.session"), codeSpan(meta.SessionID))
	row(i18n.T("exp.exported_at"), meta.ExportedAt.Format("2006-01-02 15:04:05"))
	row(i18n.T("exp.records"), fmt.Sprintf("%d", len(recs)))
	b.WriteString("\n> " + i18n.T("exp.note") + "\n\n---\n\n")

	for _, rec := range recs {
		switch rec.Kind {
		case "user":
			b.WriteString("## " + i18n.T("exp.user") + "\n\n")
			b.WriteString(strings.TrimSpace(rec.Text) + "\n\n")
			writeImageNote(&b, rec.Images)
		case "synthetic":
			b.WriteString("## " + i18n.T("exp.synthetic") + "\n\n")
			if rec.Reason != "" {
				b.WriteString("*" + rec.Reason + "*\n\n")
			}
			b.WriteString(strings.TrimSpace(rec.Text) + "\n\n")
		case "assistant":
			title := i18n.T("exp.assistant")
			if rec.Reason != "" && rec.Reason != "completed" {
				title += "（" + rec.Reason + "）"
			}
			b.WriteString("## " + title + "\n\n")
			b.WriteString(strings.TrimSpace(rec.Text) + "\n\n")
		case "tool_call":
			name := rec.ToolName
			if name == "" {
				name = "?"
			}
			b.WriteString("### " + i18n.T("exp.tool_call") + " " + name + "\n\n")
			line := ToolArgsSummary(name, rec.ToolArgs)
			if line == "" {
				line = rec.ToolArgs
			}
			b.WriteString(fencedText(strings.TrimSpace(line)))
			b.WriteString("\n")
		case "tool_result":
			status := i18n.T("exp.ok")
			if rec.IsError {
				status = i18n.T("exp.err")
			}
			b.WriteString("### ↳ " + i18n.T("exp.tool_result") + "（" + status + "）\n\n")
			content := strings.TrimSpace(rec.Content)
			if content == "" {
				content = i18n.T("exp.empty_content")
			}
			b.WriteString(fencedText(content))
			b.WriteString("\n")
		case "attachment":
			b.WriteString("## " + i18n.T("exp.attachment") + "\n\n")
			b.WriteString(codeSpan(rec.Text) + "\n\n")
			if rec.Path != "" {
				b.WriteString(codeSpan(rec.Path) + "\n\n")
			}
		}
	}
	return b.String()
}

// RenderExportJSON 把记录渲染成机器可读的 JSON（字段见 ExportRecord）。
func RenderExportJSON(recs []ExportRecord, meta ExportMeta) ([]byte, error) {
	payload := struct {
		Format     string         `json:"format"`
		ExportedAt string         `json:"exported_at"`
		Workspace  string         `json:"workspace,omitempty"`
		Model      string         `json:"model,omitempty"`
		Mode       string         `json:"mode,omitempty"`
		SessionID  string         `json:"session_id,omitempty"`
		Records    []ExportRecord `json:"records"`
	}{
		Format:     "happy-session-export/1",
		ExportedAt: meta.ExportedAt.Format(time.RFC3339),
		Workspace:  meta.Workspace,
		Model:      meta.Model,
		Mode:       meta.Mode,
		SessionID:  meta.SessionID,
		Records:    recs,
	}
	if payload.Records == nil {
		payload.Records = []ExportRecord{}
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// RenderExportCSV 把记录渲染成 CSV（Excel / 脚本可直接打开）。
//
// 表头固定英文（机器可读、跨语言稳定），一行一条记录：
// index,kind,tool,args,text,content,is_error,reason,at
// 内容按 RFC 4180 转义（encoding/csv 处理多行/引号）。
func RenderExportCSV(recs []ExportRecord, meta ExportMeta) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{
		"index", "kind", "tool", "args", "text", "content", "is_error", "reason", "at",
	})
	for i, rec := range recs {
		_ = w.Write([]string{
			strconv.Itoa(i + 1),
			rec.Kind,
			rec.ToolName,
			rec.ToolArgs,
			rec.Text,
			rec.Content,
			strconv.FormatBool(rec.IsError),
			rec.Reason,
			rec.At,
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// exportFormats 是 /export 第一参数支持的格式名（markdown 作 md 的别名保留）。
var exportFormats = map[string]string{
	"md":       "md",
	"markdown": "md",
	"json":     "json",
	"csv":      "csv",
}

// normalizeExportFormat 规范化格式名；未知格式返回 ok=false。
func normalizeExportFormat(s string) (string, bool) {
	f, ok := exportFormats[strings.ToLower(strings.TrimSpace(s))]
	return f, ok
}

// exportExt 返回格式对应的文件扩展名。
func exportExt(format string) string {
	switch format {
	case "json":
		return ".json"
	case "csv":
		return ".csv"
	default:
		return ".md"
	}
}

// formatFromExt 按扩展名推断格式（兼容 "/export 某路径" 写法）。
func formatFromExt(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".json":
		return "json"
	case ".csv":
		return "csv"
	default:
		return "md"
	}
}

// exportDirFn 返回"没有指定路径时"的默认导出目录。
//
// 用户要求：默认导出到**程序所在文件夹**（exe 旁边），而不是工作区。
// 做成变量是为了测试注入临时目录。
var exportDirFn = programDir

// programDir 返回 happy 可执行文件所在目录。
func programDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if dir := filepath.Dir(exe); dir != "" {
		return dir
	}
	return "."
}

// defaultExportName 生成默认文件名：happy-export-<YYYYMMDD-HHMMSS>.<ext>。
func defaultExportName(format string) string {
	return "happy-export-" + time.Now().Format("20060102-150405") + exportExt(format)
}

// parseExportArgs 解析 /export 参数：
//
//	[]                          → ("md", "")
//	["json"]                    → ("json", "")
//	["json", "C:/doc"]          → ("json", "C:/doc")
//	["C:/doc/out.md"]（旧写法）  → ("md", "C:/doc/out.md")
//
// 两个参数时，第一个必须是格式名；否则返回 ok=false（提示用法）。
func parseExportArgs(args []string) (format, path string, ok bool) {
	switch len(args) {
	case 0:
		return "md", "", true
	case 1:
		if f, isFmt := normalizeExportFormat(args[0]); isFmt {
			return f, "", true
		}
		return formatFromExt(args[0]), args[0], true
	case 2:
		f, isFmt := normalizeExportFormat(args[0])
		if !isFmt {
			return "", "", false
		}
		return f, args[1], true
	default:
		return "", "", false
	}
}

// resolveExportTarget 把参数里的路径解析成最终文件路径。
//
// 规则：
//   - 空 → 程序目录/happy-export-<时间>.<ext>
//   - 已存在的目录 → 目录/happy-export-<时间>.<ext>
//   - 已存在的文件 / 带扩展名的路径 → 直接作为文件
//   - 其它（无扩展名且不存在）→ 当目录，创建后写入默认文件名
//   - 相对路径 → 相对工作区根
func (r *REPL) resolveExportTarget(path, format string) string {
	name := defaultExportName(format)
	if path == "" {
		return filepath.Join(exportDirFn(), name)
	}
	if !filepath.IsAbs(path) {
		if root := r.Sess.WorkspaceInfo().Root; root != "" {
			path = filepath.Join(root, path)
		}
	}
	if fi, err := os.Stat(path); err == nil {
		if fi.IsDir() {
			return filepath.Join(path, name)
		}
		return path
	}
	if filepath.Ext(path) == "" {
		return filepath.Join(path, name)
	}
	return path
}

// exportFlow 处理 /export：写文件并把结果回报到界面。
//
// 参数语义（第一参数是格式；路径可省略）：
//
//	/export                    → md，程序所在目录/happy-export-<时间>.md
//	/export json               → json，程序所在目录
//	/export csv C:/doc         → csv，写进 C:/doc（目录不存在会创建）
//	/export md C:/doc/out.md   → 指定文件
//	/export C:/doc/out.json    → 旧写法：按扩展名推断格式
//
// 这是纯本地命令：**不经过权限层、不调用模型**（用户实测曾被全角 "／" 误导成
// 普通消息、模型改用 Bash/Write 来完成而弹权限框——全角斜杠已在输入层规范化）。
func (r *REPL) exportFlow(args []string) {
	format, path, ok := parseExportArgs(args)
	if !ok {
		fmt.Fprintln(r.out, i18n.T("export.usage"))
		return
	}
	target := r.resolveExportTarget(path, format)

	recs, err := r.Sess.ExportRecords()
	if err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("export.failed", err.Error())))
		return
	}
	if len(recs) == 0 {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("export.empty")))
		return
	}

	meta := ExportMeta{
		Workspace:  r.Sess.WorkspaceInfo().Root,
		Model:      r.Sess.ModelStatus().Model,
		Mode:       r.Sess.Mode(),
		SessionID:  r.Sess.SessionID(),
		ExportedAt: time.Now(),
	}
	var data []byte
	switch format {
	case "json":
		data, err = RenderExportJSON(recs, meta)
	case "csv":
		data, err = RenderExportCSV(recs, meta)
	default:
		data = []byte(RenderExportMarkdown(recs, meta))
	}
	if err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("export.failed", err.Error())))
		return
	}

	// 目录不存在就创建（用户显式给了路径，导出命令应当能直接落盘）。
	if dir := filepath.Dir(target); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			r.exportFailed(err)
			return
		}
	}
	_, statErr := os.Stat(target)
	if err := os.WriteFile(target, data, 0o644); err != nil {
		r.exportFailed(err)
		return
	}
	line := i18n.Tf("export.done", len(recs), humanBytes(int64(len(data))), target)
	if statErr == nil {
		line += i18n.T("export.overwrote")
	}
	fmt.Fprintln(r.out, style.FG(style.Accent, line))
}

// exportFailed 输出导出失败原因；文件系统拒绝写入时额外说明这不是"权限确认"。
func (r *REPL) exportFailed(err error) {
	msg := i18n.Tf("export.failed", err.Error())
	if errors.Is(err, fs.ErrPermission) {
		msg += "\n  " + i18n.T("export.perm_hint")
	}
	fmt.Fprintln(r.out, style.FG(style.Error, msg))
}

// writeImageNote 在用户消息下标注图片附件数量（导出不内嵌二进制）。
func writeImageNote(b *strings.Builder, n int) {
	if n <= 0 {
		return
	}
	b.WriteString("*" + i18n.Tf("exp.images", n) + "*\n\n")
}

// codeSpan 把值包进 Markdown 行内代码；值里带反引号时退回普通文本。
func codeSpan(s string) string {
	if s == "" {
		return ""
	}
	if strings.ContainsRune(s, '`') {
		return s
	}
	return "`" + s + "`"
}

// fencedText 把文本包进围栏代码块；超长时按行/字节截断并标注。
func fencedText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	total := len(lines)
	truncated := false
	if total > exportToolMaxLines {
		lines = lines[:exportToolMaxLines]
		truncated = true
	}
	// 字节上限：逐行累加，超了就停。
	var kept []string
	size := 0
	for _, l := range lines {
		if size+len(l)+1 > exportToolMaxBytes {
			truncated = true
			break
		}
		kept = append(kept, l)
		size += len(l) + 1
	}
	fence := fenceFor(strings.Join(kept, "\n"))
	var b strings.Builder
	b.WriteString(fence + "text\n")
	if len(kept) > 0 {
		b.WriteString(strings.Join(kept, "\n"))
		b.WriteString("\n")
	}
	b.WriteString(fence + "\n")
	if truncated {
		b.WriteString("\n*" + i18n.Tf("exp.truncated", total, len(kept)) + "*\n")
	}
	return b.String()
}

// fenceFor 选一个不会与内容冲突的围栏（内容里出现 ``` 时加长）。
func fenceFor(s string) string {
	longest, cur := 0, 0
	for _, r := range s {
		if r == '`' {
			cur++
			if cur > longest {
				longest = cur
			}
			continue
		}
		cur = 0
	}
	n := 3
	if longest >= n {
		n = longest + 1
	}
	return strings.Repeat("`", n)
}
