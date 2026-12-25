package session

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RecentWorkspace 是"最近用过的项目"（工作区），不是会话（里程碑 216）。
//
// 与 RecentSession 的区别：会话是 `/last` 的语义（恢复到某次对话），
// 工作区是 `/workspace` 的语义（换个目录干活，对话清空）。两者不能混。
type RecentWorkspace struct {
	Path      string // 工作区绝对路径
	Name      string // 末级目录名（展示用）
	UpdatedAt string // RFC3339，该项目最后一次活动
	Sessions  int    // 该项目下的会话条数
}

// DefaultRecentWorkspaceLimit 是 /workspace 默认列出的项目条数。
const DefaultRecentWorkspaceLimit = 8

// RecentWorkspaces 扫描 HAPPY_HOME/projects/ 下记录过的全部工作区，
// 按最后活动倒序返回最多 limit 条（里程碑 216）。
//
// 数据来源是每个项目的 meta.json（里面写着原始 workspace 路径）与 sessions/ 目录，
// 因此**跨项目**、不受当前工作区限制——这正是 /workspace 想解决的"回到用过的项目"。
//
// 三条过滤规则（都是为了别把噪声当项目）：
//   - 工作区目录已不存在（临时目录清理、项目被删/改名）→ 跳过；
//   - 同一路径大小写不同（Windows）→ 去重，保留更晚的那条；
//   - 一个会话都没有的项目 → 仍列出（它确实被启动过），但 Sessions=0 如实展示。
func RecentWorkspaces(happyHome string, limit int) ([]RecentWorkspace, error) {
	if limit <= 0 {
		limit = DefaultRecentWorkspaceLimit
	}
	root := filepath.Join(happyHome, "projects")
	dirs, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	type cand struct {
		ws   RecentWorkspace
		last time.Time
	}
	best := map[string]cand{}

	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		st := &Store{Dir: filepath.Join(root, d.Name())}
		ws := st.ReadMeta().Workspace
		if ws == "" {
			continue // 不是 happy 的项目目录
		}
		// 目录没了就不列：否则 /workspace 里全是点不进去的死项目。
		if info, serr := os.Stat(ws); serr != nil || !info.IsDir() {
			continue
		}

		last := time.Time{}
		count := 0
		if entries, lerr := st.List(); lerr == nil {
			for _, e := range entries {
				if t := parseRFC3339(e.UpdatedAt); t.After(last) {
					last = t
				}
			}
		}
		// 索引只在正常退出时刷新，正在跑的会话索引是旧的；文件 mtime 更接近真相。
		if files, derr := os.ReadDir(st.sessionsDir()); derr == nil {
			for _, f := range files {
				if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
					continue
				}
				count++
				if info, ierr := f.Info(); ierr == nil && info.ModTime().After(last) {
					last = info.ModTime()
				}
			}
		}

		name := filepath.Base(ws)
		if name == "" || name == string(filepath.Separator) || name == "." {
			name = ws
		}
		rw := RecentWorkspace{Path: ws, Name: name, Sessions: count}
		if !last.IsZero() {
			rw.UpdatedAt = last.Format(time.RFC3339)
		}

		key := strings.ToLower(filepath.Clean(ws))
		if prev, ok := best[key]; !ok || last.After(prev.last) {
			best[key] = cand{ws: rw, last: last}
		}
	}

	out := make([]RecentWorkspace, 0, len(best))
	for _, c := range best {
		out = append(out, c.ws)
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := parseRFC3339(out[i].UpdatedAt), parseRFC3339(out[j].UpdatedAt)
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out[i].Path < out[j].Path
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
