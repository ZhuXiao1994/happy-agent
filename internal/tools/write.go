package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
)

// Write 写入整个文件（新建或覆盖）。
type Write struct {
	Root string
}

func (t *Write) Name() string           { return "Write" }
func (t *Write) Parallel() bool         { return false }
func (t *Write) Capability() Capability { return Capability{Kind: KindBuiltin, ReadOnly: false} }
func (t *Write) Describe() string {
	return "Writes content to a file, creating it if it does not exist, overwriting if it does. " +
		"For modifying existing files, prefer Edit. You MUST Read a file before overwriting it."
}
func (t *Write) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "path":    {"type": "string", "description": "Path to the file."},
    "content": {"type": "string", "description": "Full file content."}
  },
  "required": ["path", "content"]
}`)
}

type writeArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (t *Write) Exec(ctx context.Context, raw json.RawMessage) Result {
	var a writeArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{IsError: true, Content: "Write: 参数解析失败: " + err.Error()}
	}
	if a.Path == "" {
		return Result{IsError: true, Content: "Write: " + missingParam(t.Schema(), "path")}
	}
	abs := t.resolve(a.Path)

	existed := false
	if _, err := os.Stat(abs); err == nil {
		existed = true
	}
	if err := os.WriteFile(abs, []byte(a.Content), 0o644); err != nil {
		return Result{IsError: true, Content: describeWriteErr(a.Path, err)}
	}
	verb := "新建"
	if existed {
		verb = "覆盖"
	}
	return Result{Content: fmt.Sprintf("已%s %s（%d 字节，%d 行）", verb, a.Path, len(a.Content), countLines(a.Content))}
}

func (t *Write) resolve(p string) string {
	if t.Root == "" || isAbsPath(p) {
		return p
	}
	return joinPath(t.Root, p)
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := 1
	for _, r := range s {
		if r == '\n' {
			n++
		}
	}
	return n
}
