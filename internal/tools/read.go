package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Read 读取文件，返回带行号的内容（docs/03 §4.4）。
type Read struct {
	Root string // 工作区根；空表示不限
}

func (t *Read) Name() string   { return "Read" }
func (t *Read) Parallel() bool { return true }
func (t *Read) Describe() string {
	return "Read a file from the filesystem. You MUST read a file before editing it. " +
		"Returns content with line numbers prefixed. By default reads 200 lines; use offset to read further. " +
		"For finding files by name use Glob. For searching content use Grep."
}
func (t *Read) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "path":   {"type": "string", "description": "Path to the file, relative to the working directory."},
    "offset": {"type": "integer", "description": "1-based line number to start reading from. Default 1."},
    "limit":  {"type": "integer", "description": "Maximum lines to read. Default 200, max 2000."}
  },
  "required": ["path"]
}`)
}

type readArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (t *Read) Exec(ctx context.Context, raw json.RawMessage) Result {
	var a readArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{IsError: true, Content: "Read: 参数解析失败: " + err.Error()}
	}
	if a.Path == "" {
		return Result{IsError: true, Content: "Read: 缺少 path 参数。"}
	}
	limit := a.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 2000 {
		limit = 2000
	}
	offset := a.Offset
	if offset < 1 {
		offset = 1
	}

	abs := t.resolve(a.Path)
	f, err := os.Open(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{IsError: true, Content: fmt.Sprintf(
				"Error: file not found: %s\n该路径不存在。可用 Glob 按文件名查找，或 Grep 搜索内容。", a.Path)}
		}
		return Result{IsError: true, Content: fmt.Sprintf("Error: 无法打开 %s: %v", a.Path, err)}
	}
	defer f.Close()

	if st, err := f.Stat(); err == nil && st.IsDir() {
		return Result{IsError: true, Content: fmt.Sprintf("Error: %s 是目录，不是文件。用 Glob 列出其中的文件。", a.Path)}
	}

	var b strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo, shown := 0, 0
	for sc.Scan() {
		lineNo++
		if lineNo < offset {
			continue
		}
		if shown >= limit {
			fmt.Fprintf(&b, "\n... [已达 %d 行上限，用 offset=%d 继续读取]", limit, lineNo)
			break
		}
		select {
		case <-ctx.Done():
			return Result{IsError: true, Content: "Read: 已取消"}
		default:
		}
		fmt.Fprintf(&b, "%6d→%s\n", lineNo, sc.Text())
		shown++
	}
	if err := sc.Err(); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("Error: 读取 %s 时出错: %v", a.Path, err)}
	}
	if shown == 0 {
		return Result{Content: fmt.Sprintf("(文件 %s 从第 %d 行起没有内容)", a.Path, offset)}
	}
	return Result{Content: b.String()}
}

func (t *Read) resolve(p string) string {
	if t.Root == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(t.Root, p)
}
