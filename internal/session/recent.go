package session

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RecentSession 是跨工作区的一条"最近会话"（/last 用）。
type RecentSession struct {
	ID        string
	Title     string
	Workspace string // 该会话所属的工作区绝对路径
	UpdatedAt string // RFC3339（索引 updatedAt 与文件 mtime 取较晚者）
	Turns     int
}

// DefaultRecentLimit 是 /last 默认列出的条数。
const DefaultRecentLimit = 5

// recentCandidate 是扫描过程中的中间项（带排序用的真实时间）。
type recentCandidate struct {
	dir   string // 项目目录（含 sessions/ 与 meta.json）
	entry IndexEntry
	ws    string
	upd   time.Time
}

// RecentSessions 跨全部项目扫描"最近有内容更新"的会话，最多返回 limit 条，
// 按最后更新时间倒序（里程碑 215）。
//
// 为什么跨项目：用户经常在多个仓库之间来回，/last 的意义就是省掉
// "先 /cd 到某个目录、再 /resume 认出会话"这一串操作。
//
// 为什么同时看索引 updatedAt 和文件 mtime：索引里的 updatedAt 只在 Writer.Close
// （正常退出）时刷新，正在跑的会话索引是旧的；而每条记录都即时写盘，
// 文件 mtime 更接近"最后一次内容更新"。
//
// 为什么还要读文件：索引里的 Turns/Title 同样只在 Close 时写，正在跑的会话是 0/空。
// 而 /cd 之类的动作会顺手建出**空会话文件**。这里用"文件里有没有 user 记录"
// 把空会话滤掉，避免 /last 把一个没聊过的壳子排在第一。
func RecentSessions(happyHome string, limit int) ([]RecentSession, error) {
	if limit <= 0 {
		limit = DefaultRecentLimit
	}
	root := filepath.Join(happyHome, "projects")
	dirs, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var cands []recentCandidate
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(root, d.Name())
		st := &Store{Dir: dir}
		ws := st.ReadMeta().Workspace
		if ws == "" {
			continue // 不是 happy 的项目目录
		}
		entries, lerr := st.List()
		if lerr != nil {
			continue // 单个项目的索引坏了不该拖垮整个 /last
		}
		for _, e := range entries {
			upd := parseRFC3339(e.UpdatedAt)
			if info, serr := os.Stat(filepath.Join(st.sessionsDir(), e.File)); serr == nil {
				if mt := info.ModTime(); mt.After(upd) {
					upd = mt
				}
			}
			cands = append(cands, recentCandidate{dir: dir, entry: e, ws: ws, upd: upd})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if !cands[i].upd.Equal(cands[j].upd) {
			return cands[i].upd.After(cands[j].upd)
		}
		return cands[i].entry.ID > cands[j].entry.ID
	})

	out := make([]RecentSession, 0, limit)
	for _, c := range cands {
		turns, title := c.entry.Turns, c.entry.Title
		if turns == 0 {
			// 索引没记轮次（会话还开着 / 上次没正常关闭）：直接看文件。
			n, t := countUserRecords(filepath.Join(c.dir, "sessions", c.entry.File))
			turns = n
			if title == "" {
				title = t
			}
		}
		if turns == 0 {
			continue // 空会话（只有 meta，没聊过）不算"有内容更新"
		}
		out = append(out, RecentSession{
			ID:        c.entry.ID,
			Title:     title,
			Workspace: c.ws,
			UpdatedAt: c.upd.Format(time.RFC3339),
			Turns:     turns,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// countUserRecords 数一个会话文件里的 user 记录条数，并顺带取第一句当标题。
func countUserRecords(path string) (int, string) {
	f, err := os.Open(path)
	if err != nil {
		return 0, ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	n, title := 0, ""
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if r.T != "user" || strings.TrimSpace(r.Text) == "" {
			continue
		}
		n++
		if title == "" {
			title = truncateRunes(strings.TrimSpace(r.Text), 40)
		}
	}
	return n, title
}

// parseRFC3339 解析时间；解析失败返回零值（排到最后）。
func parseRFC3339(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
