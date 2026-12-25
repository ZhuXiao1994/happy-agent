package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Grep 按内容搜索。优先调 ripgrep（docs/03 §1），缺失时回退到内置实现。
type Grep struct {
	Root string
}

func (t *Grep) Name() string           { return "Grep" }
func (t *Grep) Parallel() bool         { return true }
func (t *Grep) Capability() Capability { return Capability{Kind: KindBuiltin, ReadOnly: true} }
func (t *Grep) Describe() string {
	return "Search file contents with a regular expression. Returns matching lines with file paths and line numbers. " +
		"Use this to find where something is defined or used before reading files."
}
func (t *Grep) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "pattern": {"type": "string", "description": "Regular expression (ripgrep syntax)."},
    "glob":    {"type": "string", "description": "Optional file glob filter, e.g. *.go."}
  },
  "required": ["pattern"]
}`)
}

type grepArgs struct {
	Pattern string `json:"pattern"`
	Glob    string `json:"glob"`
}

const grepMaxMatches = 250

func (t *Grep) Exec(ctx context.Context, raw json.RawMessage) Result {
	var a grepArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{IsError: true, Content: "Grep: 参数解析失败: " + err.Error()}
	}
	if a.Pattern == "" {
		return Result{IsError: true, Content: "Grep: " + missingParam(t.Schema(), "pattern")}
	}
	if _, err := regexp.Compile(a.Pattern); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf(
			"Error: 非法正则 %q: %v\n这是正则表达式语法错误，请修正 pattern。", a.Pattern, err)}
	}
	if rg, err := exec.LookPath("rg"); err == nil {
		return t.grepRG(ctx, rg, a)
	}
	return t.grepBuiltin(ctx, a)
}

func (t *Grep) grepRG(ctx context.Context, rg string, a grepArgs) Result {
	args := []string{"--line-number", "--no-heading", "--color", "never", "--max-columns", "250"}
	if a.Glob != "" {
		args = append(args, "--glob", a.Glob)
	}
	args = append(args, "--", a.Pattern)
	cmd := exec.CommandContext(ctx, rg, args...)
	if t.Root != "" {
		cmd.Dir = t.Root
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	_ = cmd.Run() // rg 无匹配时返回非零，这不是错误
	if out.Len() == 0 {
		msg := fmt.Sprintf("没有匹配 %q 的内容。可以扩大 pattern 或去掉 glob 过滤。", a.Pattern)
		if s := strings.TrimSpace(errb.String()); s != "" {
			msg += "\n" + s
		}
		return Result{Content: msg}
	}
	return Result{Content: truncate(strings.TrimRight(out.String(), "\n"), truncHead, grepMaxMatches)}
}

func (t *Grep) grepBuiltin(ctx context.Context, a grepArgs) Result {
	re, err := regexp.Compile(a.Pattern)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}
	}
	root := t.Root
	if root == "" {
		root = "."
	}
	var b strings.Builder
	matches := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			base := d.Name()
			if base == ".git" || base == "node_modules" || base == "vendor" || base == ".gocache" || base == ".gotmp" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if a.Glob != "" {
			if ok, _ := filepath.Match(a.Glob, d.Name()); !ok {
				return nil
			}
		}
		f, ferr := os.Open(path)
		if ferr != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		lineNo := 0
		rel, _ := filepath.Rel(root, path)
		for sc.Scan() {
			lineNo++
			if re.MatchString(sc.Text()) {
				fmt.Fprintf(&b, "%s:%d:%s\n", filepath.ToSlash(rel), lineNo, sc.Text())
				matches++
				if matches >= grepMaxMatches {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if matches == 0 {
		return Result{Content: fmt.Sprintf("没有匹配 %q 的内容。", a.Pattern)}
	}
	return Result{Content: strings.TrimRight(b.String(), "\n")}
}
