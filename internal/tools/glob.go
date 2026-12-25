package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Glob 按模式查找文件，按修改时间倒序（docs/03 §1）。
// 支持 ** 递归通配（filepath.Match 不跨目录，故自行实现）。
type Glob struct {
	Root string
}

func (t *Glob) Name() string           { return "Glob" }
func (t *Glob) Parallel() bool         { return true }
func (t *Glob) Capability() Capability { return Capability{Kind: KindBuiltin, ReadOnly: true} }
func (t *Glob) Describe() string {
	return "Find files matching a glob pattern (e.g. \"**/*.go\", \"src/**/*.ts\"). " +
		"Returns paths sorted by modification time, newest first."
}
func (t *Glob) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "pattern": {"type": "string", "description": "Glob pattern. Use ** to recurse (e.g. **/*.go)."}
  },
  "required": ["pattern"]
}`)
}

type globArgs struct {
	Pattern string `json:"pattern"`
}

const globMaxResults = 200

func (t *Glob) Exec(ctx context.Context, raw json.RawMessage) Result {
	var a globArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{IsError: true, Content: "Glob: 参数解析失败: " + err.Error()}
	}
	if a.Pattern == "" {
		return Result{IsError: true, Content: "Glob: " + missingParam(t.Schema(), "pattern")}
	}
	root := t.Root
	if root == "" {
		root = "."
	}
	pat := filepath.ToSlash(a.Pattern)

	type entry struct {
		path string
		mod  time.Time
	}
	var found []entry

	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if d.IsDir() {
			base := d.Name()
			if base == ".git" || base == "node_modules" || base == "vendor" || base == ".gocache" || base == ".gotmp" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !matchGlob(pat, rel) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		found = append(found, entry{path: rel, mod: info.ModTime()})
		if len(found) > globMaxResults*4 {
			return filepath.SkipAll
		}
		return nil
	})

	if len(found) == 0 {
		return Result{Content: fmt.Sprintf("没有匹配 %q 的文件。检查模式是否需要 ** 递归，或换个模式。", a.Pattern)}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].mod.After(found[j].mod) })

	var b strings.Builder
	for i, e := range found {
		if i >= globMaxResults {
			fmt.Fprintf(&b, "\n... [共 %d 个匹配，只显示最近 %d 个]", len(found), globMaxResults)
			break
		}
		b.WriteString(e.path)
		b.WriteString("\n")
	}
	return Result{Content: strings.TrimRight(b.String(), "\n")}
}

// matchGlob 支持 **（匹配任意层目录）与普通 * / ?。
func matchGlob(pattern, path string) bool {
	// 若无 **，退化为 filepath.Match
	if !strings.Contains(pattern, "**") {
		ok, _ := filepath.Match(pattern, path)
		return ok
	}
	// 把 pattern 按 ** 切段，逐段匹配
	return matchSegments(strings.Split(pattern, "/"), strings.Split(path, "/"))
}

func matchSegments(pat, seg []string) bool {
	if len(pat) == 0 {
		return len(seg) == 0
	}
	if pat[0] == "**" {
		// ** 匹配 0 层或多层
		if matchSegments(pat[1:], seg) {
			return true
		}
		if len(seg) > 0 {
			return matchSegments(pat, seg[1:])
		}
		return false
	}
	if len(seg) == 0 {
		return false
	}
	if ok, _ := filepath.Match(pat[0], seg[0]); !ok {
		return false
	}
	return matchSegments(pat[1:], seg[1:])
}
