package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Edit 做精确字符串替换（docs/03 §1）。
type Edit struct {
	Root  string
	Guard WriteGuard // 可选：权限守卫
}

// WriteGuard 是工具依赖的写权限检查。
type WriteGuard interface {
	Write(path string) (allowed bool, decision string)
}

func (t *Edit) Name() string           { return "Edit" }
func (t *Edit) Parallel() bool         { return false }
func (t *Edit) Capability() Capability { return Capability{Kind: KindBuiltin, ReadOnly: false} }
func (t *Edit) Describe() string {
	return "Performs exact string replacement in a file. The old_string must match EXACTLY, " +
		"including indentation, and must be UNIQUE in the file. Include 2-3 lines of surrounding " +
		"context to ensure uniqueness. Use this instead of Write for modifying existing files."
}
func (t *Edit) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "path":       {"type": "string", "description": "Path to the file, relative to the working directory."},
    "old_string": {"type": "string", "description": "Exact text to replace. Must be unique in the file."},
    "new_string": {"type": "string", "description": "Replacement text."}
  },
  "required": ["path", "old_string", "new_string"]
}`)
}

type editArgs struct {
	Path      string `json:"path"`
	OldString string `json:"old_string"`
	NewString string `json:"new_string"`
}

func (t *Edit) Exec(ctx context.Context, raw json.RawMessage) Result {
	var a editArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{IsError: true, Content: "Edit: 参数解析失败: " + err.Error()}
	}
	if a.Path == "" {
		return Result{IsError: true, Content: "Edit: " + missingParam(t.Schema(), "path")}
	}
	if a.OldString == "" {
		return Result{IsError: true, Content: "Edit: old_string 不能为空。要新建文件请用 Write。"}
	}

	abs := t.resolve(a.Path)
	data, err := readTextFile(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{IsError: true, Content: fmt.Sprintf(
				"Error: file not found: %s\n编辑前必须先 Read 该文件；新文件请用 Write。", a.Path)}
		}
		return Result{IsError: true, Content: "读取失败：" + friendlyIOError(a.Path, err)}
	}
	content := string(data)

	count := strings.Count(content, a.OldString)
	if count == 0 {
		return Result{IsError: true, Content: notFoundMessage(content, a.OldString, a.Path)}
	}
	if count > 1 {
		return Result{IsError: true, Content: fmt.Sprintf(
			"Error: old_string 在 %s 中出现 %d 次，不唯一。\n"+
				"请包含前后各 2-3 行上下文使其唯一。", a.Path, count)}
	}

	updated := strings.Replace(content, a.OldString, a.NewString, 1)
	if err := os.WriteFile(abs, []byte(updated), 0o644); err != nil {
		return Result{IsError: true, Content: describeWriteErr(a.Path, err)}
	}

	return Result{Content: fmt.Sprintf("已修改 %s：\n%s", a.Path, miniDiff(a.OldString, a.NewString))}
}

func (t *Edit) resolve(p string) string {
	if t.Root == "" || isAbsPath(p) {
		return p
	}
	return joinPath(t.Root, p)
}

// notFoundMessage 生成"最接近的匹配"提示（docs/03 §5.1）。
func notFoundMessage(content, oldString, path string) string {
	firstLine := strings.SplitN(strings.TrimSpace(oldString), "\n", 2)[0]
	firstLine = strings.TrimSpace(firstLine)
	var best int = -1
	if firstLine != "" {
		if idx := strings.Index(content, firstLine); idx >= 0 {
			best = idx
		}
	}
	msg := fmt.Sprintf("Error: old_string 未在 %s 中找到。\n", path)
	if best >= 0 {
		lineNo := strings.Count(content[:best], "\n") + 1
		lines := strings.Split(content, "\n")
		start := lineNo - 2
		if start < 0 {
			start = 0
		}
		end := lineNo + 2
		if end > len(lines) {
			end = len(lines)
		}
		var b strings.Builder
		for i := start; i < end; i++ {
			fmt.Fprintf(&b, "%6d→%s\n", i+1, lines[i])
		}
		msg += fmt.Sprintf("首行在文件第 %d 行附近出现，实际内容是：\n%s\n", lineNo, b.String())
	}
	msg += "提示：先 Read 该文件确认当前内容（可能已被修改），再复制精确文本。"
	return msg
}

// miniDiff 生成简短 diff。
func miniDiff(oldS, newS string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(oldS, "\n"), "\n") {
		b.WriteString("  - " + l + "\n")
	}
	for _, l := range strings.Split(strings.TrimRight(newS, "\n"), "\n") {
		b.WriteString("  + " + l + "\n")
	}
	return b.String()
}
