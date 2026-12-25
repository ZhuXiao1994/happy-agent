package session

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Record 是 JSONL 中的一行（docs/08 §1.3）。
type Record struct {
	T        string        `json:"t"`
	ID       string        `json:"id,omitempty"`
	Text     string        `json:"text,omitempty"`
	ToolCall []ToolCallRec `json:"toolCalls,omitempty"`
	CallID   string        `json:"callId,omitempty"`
	Content  string        `json:"content,omitempty"`
	IsError  bool          `json:"isError,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	At       string        `json:"at,omitempty"`
	Model    string        `json:"model,omitempty"`
	Cwd      string        `json:"cwd,omitempty"`
	// Path / Kind 用于附件记录（T8 /upload）：Path 存落盘路径，Kind 存类型分类。
	// 正文不写这里（正文已作为 user 消息进历史），这里只存可复原的引用。
	Path string `json:"path,omitempty"`
	Kind string `json:"kind,omitempty"`
}

// ToolCallRec 是记录中的工具调用。
type ToolCallRec struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

// IndexEntry 是 index.json 的一条（docs/08 §1.4）。
type IndexEntry struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	Turns     int    `json:"turns"`
	Title     string `json:"title"`
	Model     string `json:"model"`
}

// Meta 是项目级元数据。
type Meta struct {
	Workspace   string `json:"workspace"`
	LastSession string `json:"lastSession,omitempty"`
}

// Store 管理一个工作区的会话存储。
type Store struct {
	Dir string // <HAPPY_HOME>/projects/<hash>
}

// NewStore 为工作区创建存储。
func NewStore(happyHome, workspace string) *Store {
	sum := sha256.Sum256([]byte(strings.ToLower(workspace)))
	h := hex.EncodeToString(sum[:8])
	return &Store{Dir: filepath.Join(happyHome, "projects", h)}
}

func (s *Store) sessionsDir() string { return filepath.Join(s.Dir, "sessions") }
func (s *Store) metaPath() string    { return filepath.Join(s.Dir, "meta.json") }
func (s *Store) indexPath() string   { return filepath.Join(s.sessionsDir(), "index.json") }

// attachmentsDir 返回某个会话的附件落盘目录（T7/T8 上传）。
// 命名约定与会话 id 一致（live.go 用 Writer.ID() 作为附件子目录名），
// 使 DeleteSessions 能按会话 id 精确清理附件。
func (s *Store) attachmentsDir(sessionID string) string {
	return filepath.Join(s.Dir, "attachments", sessionID)
}

// Ensure 创建目录结构。
func (s *Store) Ensure(workspace string) error {
	if err := os.MkdirAll(s.sessionsDir(), 0o755); err != nil {
		return fmt.Errorf("创建会话目录失败: %w", err)
	}
	if _, err := os.Stat(s.metaPath()); os.IsNotExist(err) {
		return s.writeMeta(Meta{Workspace: workspace})
	}
	return nil
}

// Writer 追加写一个会话。
type Writer struct {
	store *Store
	id    string
	path  string     // 会话 JSONL 的绝对路径（/export 读取已落盘记录用）
	mu    sync.Mutex // 保护 file 写入：sink 可能在别的 goroutine 里调 Append
	file  *os.File
	entry IndexEntry
}

// NewSession 创建新会话。
func (s *Store) NewSession(workspace, model string) (*Writer, error) {
	if err := s.Ensure(workspace); err != nil {
		return nil, err
	}
	now := time.Now()
	id := fmt.Sprintf("%s-%s", now.Format("20060102-150405"), randSuffix())
	name := id + ".jsonl"
	path := filepath.Join(s.sessionsDir(), name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	w := &Writer{
		store: s,
		id:    id,
		path:  path,
		file:  f,
		entry: IndexEntry{
			ID: id, File: name, CreatedAt: now.Format(time.RFC3339),
			UpdatedAt: now.Format(time.RFC3339), Model: model,
		},
	}
	_ = w.Append(Record{T: "meta", Model: model, Cwd: workspace, At: now.Format(time.RFC3339)})
	return w, nil
}

// OpenSession 以**追加**方式重新打开一个已存在的会话（/last 切回历史会话用）。
//
// 与 NewSession 的区别：
//   - 不新建文件、不写 meta 记录，沿用索引里的条目（Turns 继续累加、标题不变）；
//   - 之后 Append 的记录直接写进同一个 JSONL。
//
// 这一点很重要：如果"切换回某个会话"却另开一个新文件，会话就被劈成两半，
// /export 只导得出最新那段，用户也搜不到之前的内容（里程碑 215）。
func (s *Store) OpenSession(entry IndexEntry) (*Writer, error) {
	if entry.ID == "" || entry.File == "" {
		return nil, fmt.Errorf("会话条目缺少 id 或文件名")
	}
	path := filepath.Join(s.sessionsDir(), entry.File)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &Writer{store: s, id: entry.ID, path: path, file: f, entry: entry}, nil
}

// ID 返回会话 id。
func (w *Writer) ID() string { return w.id }

// Records 读取本会话**已落盘**的全部记录（/export 用）。
//
// 不关闭文件：Append 是即时写（O_APPEND + 直接 Write，无用户态缓冲），
// 已完成的记录都能立刻读到。正在执行中的 turn 的最后一条 assistant 记录
// 可能还没写（它在 Run 返回后才落盘），导出时如实反映即可。
func (w *Writer) Records() ([]Record, error) {
	if w == nil {
		return nil, fmt.Errorf("会话未记录")
	}
	w.mu.Lock()
	path := w.path
	w.mu.Unlock()
	if path == "" {
		return nil, fmt.Errorf("会话文件路径未知")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseRecords(data), nil
}

// Append 追加一条记录并落盘。
// Append 追加一条记录。
//
// 里程碑 92 起工具调用改为即时落盘，Append 会被 sink 所在的 goroutine
// 与主循环并发调用——不加锁会让 JSONL 行交错、整份记录不可解析。
func (w *Writer) Append(r Record) error {
	r.At = time.Now().Format(time.RFC3339)
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return fmt.Errorf("会话文件已关闭")
	}
	if _, err := w.file.Write(append(b, '\n')); err != nil {
		return err
	}
	return nil
}

// Clear 清空本会话已落盘的全部内容，但保留会话 id 与文件本身（/clear 用）。
//
// 做法：截断 JSONL，写回一条新的 meta 记录（模型/工作区/时间）把文件“重新开张”；
// 索引里的轮次与标题清零、updatedAt 置为现在，并立即写回索引——这样同一个进程里
// 紧接着执行 /sessions 就能看到这条会话已是 0 轮/无标题，而不是等退出才刷新。
//
// 与 /new 的区别：/new 另开一个新会话文件，旧对话仍留在磁盘上可 resume；
// /clear 是**原地清空**，旧内容不保留。文件仍是同一个（id 不变），后续记录继续追加。
func (w *Writer) Clear() error {
	if w == nil {
		return fmt.Errorf("会话未记录")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.path == "" {
		return fmt.Errorf("会话文件路径未知")
	}
	if w.file == nil {
		return fmt.Errorf("会话文件已关闭")
	}
	now := time.Now()
	ws := ""
	if w.store != nil {
		ws = w.store.ReadMeta().Workspace
	}
	rec := Record{T: "meta", Model: w.entry.Model, Cwd: ws, At: now.Format(time.RFC3339)}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	// 不能对 O_APPEND 句柄直接 Truncate：Windows 上 O_APPEND 的句柄没有
	// FILE_WRITE_DATA，SetEndOfFile 会返回 Access is denied（实测）。
	// 关掉、按 O_TRUNC 重建写回 meta，再以 O_APPEND 重新打开供后续 Append。
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	af, err := os.OpenFile(w.path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	w.file = af
	w.entry.Turns = 0
	w.entry.Title = ""
	w.entry.UpdatedAt = now.Format(time.RFC3339)
	if w.store != nil {
		return w.store.upsertIndex(w.entry)
	}
	return nil
}

// NoteTurn 更新索引中的轮次与标题。
//
// 加锁是**防御性**的，不是当前必需的。
//
// 里程碑 105 我判断"Append 由 sink 的 goroutine 调用，会与 NoteTurn 并发"，
// 里程碑 107 追查后**这个判断是错的**：
//   - `Session.emit` 是同步直接调用 sink，没有额外 goroutine
//   - `loop.go` 里 `go func` 数量为 0，工具执行完全串行
//   - `Append` 与 `NoteTurn` 因此都在同一个 goroutine 上顺序执行
//
// 锁保留的原因：`Writer` 是导出类型，将来若有人从别的 goroutine 调它，
// 至少不会静默出错。注释写清楚比留个错误的"必须加锁"更有用。
func (w *Writer) NoteTurn(title string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.entry.Turns++
	if w.entry.Title == "" && title != "" {
		w.entry.Title = truncateRunes(title, 40)
	}
	w.entry.UpdatedAt = time.Now().Format(time.RFC3339)
	// 立即落索引：/last、/sessions 在进程还没退出时也要看到最新轮次，
	// 否则会话被强杀（或长任务中途查看）时索引还停在 1 轮/旧标题。
	// 原来只在 Close 时写，用户实测 /last 菜单显示的是旧元数据。
	if w.store != nil {
		_ = w.store.upsertIndex(w.entry)
	}
}

// Close 关闭并更新索引。
func (w *Writer) Close() error {
	w.mu.Lock()
	if w.file != nil {
		w.file.Close()
		w.file = nil // 关闭后再 Append 会返回明确错误，而不是写到已关闭的句柄上
	}
	w.mu.Unlock()
	return w.store.upsertIndex(w.entry)
}

// List 返回会话索引（按更新时间倒序）。
func (s *Store) List() ([]IndexEntry, error) {
	data, err := os.ReadFile(s.indexPath())
	if err != nil {
		if os.IsNotExist(err) {
			// 索引文件不见了（被删、或首次从别的机器同步来）——
			// 同样应该从磁盘重建，否则会话文件成了孤儿（里程碑 170）。
			return s.rebuildIndex()
		}
		return nil, err
	}
	var entries []IndexEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		// 里程碑 170：索引损坏**不能**当成空列表返回。
		//
		// 原来是 `return nil, nil`，于是：
		//   - /sessions 显示"本工作区没有历史会话"
		//   - 用户以为所有会话都丢了
		//   - 实际它们都还在磁盘上，只是索引这个 JSON 坏了
		//
		// 会话文件才是真相，索引只是加速器。索引坏了应该
		// ① 告诉用户 ② 尝试从磁盘重建，而不是假装什么都没有。
		// 但**不能直接返回错误**就完事——那会让 /sessions 一直不可用。
		// 正确的做法是从磁盘上的会话文件重建（它们才是真相）。
		rebuilt, rerr := s.rebuildIndex()
		if rerr != nil {
			return nil, fmt.Errorf("会话索引已损坏（%w）且重建失败（%w）——索引文件：%s",
				err, rerr, s.indexPath())
		}
		return rebuilt, nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].UpdatedAt > entries[j].UpdatedAt })
	return entries, nil
}

// indexMu 串行化同进程内的索引写入。
var indexMu sync.Mutex

// DeleteSessions 删除若干会话（按 id 前缀匹配）：从活跃索引移除条目，并将 .jsonl 与附件
// 移入项目回收站（trash/），默认保留 30 天后自动彻底删除，期间可恢复。
// 返回实际移入回收站的会话 id 列表。id 用前缀匹配（与 /resume 一致），空列表/无匹配返回空。
// 若删除的会话正好是 meta.LastSession，会把它清空，避免 /last 指向回收站里的文件。
func (s *Store) DeleteSessions(prefixes []string) ([]string, error) {
	if len(prefixes) == 0 {
		return nil, nil
	}
	indexMu.Lock()
	entries, err := s.List()
	indexMu.Unlock()
	if err != nil {
		return nil, err
	}

	// 前缀 → 命中的条目（可能一个前缀命中多条，全移入回收站）。
	matched := map[string]bool{}
	var victims []IndexEntry
	for _, e := range entries {
		for _, p := range prefixes {
			if p != "" && (e.ID == p || strings.HasPrefix(e.ID, p)) {
				if !matched[e.ID] {
					matched[e.ID] = true
					victims = append(victims, e)
				}
				break
			}
		}
	}
	if len(victims) == 0 {
		return nil, nil
	}

	// 1) 重写活跃索引，剔除被删条目。
	indexMu.Lock()
	var remaining []IndexEntry
	for _, e := range entries {
		if !matched[e.ID] {
			remaining = append(remaining, e)
		}
	}
	werr := writeJSONAtomic(s.indexPath(), remaining)
	indexMu.Unlock()
	if werr != nil {
		return nil, werr
	}

	// 2) 将文件与附件目录移入回收站（单个失败不阻断其余，返回首个错误）。
	now := time.Now()
	var deleted []string
	var trashed []TrashEntry
	var firstErr error
	for _, e := range victims {
		te, merr := s.moveToTrash(e, now)
		if merr != nil {
			if firstErr == nil {
				firstErr = merr
			}
			// 若会话文件本身未能移动，跳过入回收站索引。
			if te.ID == "" {
				continue
			}
		}
		trashed = append(trashed, te)
		deleted = append(deleted, e.ID)
	}

	// 3) 写入回收站索引（去重同 id，最新删除时间在前）。
	if len(trashed) > 0 {
		indexMu.Lock()
		existing, _ := s.readTrashLocked()
		seen := map[string]bool{}
		merged := make([]TrashEntry, 0, len(trashed)+len(existing))
		for _, t := range trashed {
			seen[t.ID] = true
			merged = append(merged, t)
		}
		for _, t := range existing {
			if !seen[t.ID] {
				merged = append(merged, t)
			}
		}
		if twerr := s.writeTrashLocked(merged); twerr != nil && firstErr == nil {
			firstErr = twerr
		}
		indexMu.Unlock()
	}

	// 4) 若 LastSession 被删，清空它。
	if m := s.ReadMeta(); m.LastSession != "" && matched[m.LastSession] {
		m.LastSession = ""
		_ = s.writeMeta(m)
	}
	return deleted, firstErr
}

// employeesOrAll 只是为了在返回切片时保留原始顺序；语义等于原样返回。
func employeesOrAll(in []IndexEntry) []IndexEntry { return in }

// upsertIndex 插入或更新一条索引，并发安全。
//
// 原实现是朴素的"读-改-写"：两个并发方同时读到 N 条、各加一条写回，
// 后写的覆盖先写的。实测 20 个 goroutine 并发写，最后只剩 1 条。
//
// 修复两层：进程内 mutex（解决 goroutine 竞争）+ 回读校验重试（解决跨进程）。
func (s *Store) upsertIndex(e IndexEntry) error {
	indexMu.Lock()
	defer indexMu.Unlock()

	const maxRetries = 40
	for attempt := 0; attempt < maxRetries; attempt++ {
		entries, _ := s.List()
		want := len(entries)
		found := false
		for i := range entries {
			if entries[i].ID == e.ID {
				entries[i] = e
				found = true
				break
			}
		}
		if !found {
			entries = append(entries, e)
			want++
		}
		if err := writeJSONAtomic(s.indexPath(), entries); err != nil {
			return err
		}
		// 回读校验：条目数少于预期说明写期间被别人覆盖了，重试。
		after, err := s.List()
		if err != nil {
			return err
		}
		hasOurs := false
		for _, x := range after {
			if x.ID == e.ID {
				hasOurs = true
				break
			}
		}
		if hasOurs && len(after) >= want {
			return nil
		}
		time.Sleep(time.Duration(attempt+1) * time.Millisecond)
	}
	return fmt.Errorf("会话索引并发写入冲突：重试 %d 次仍未成功", maxRetries)
}

// ReadMeta 读取项目元数据。
func (s *Store) ReadMeta() Meta {
	var m Meta
	data, err := os.ReadFile(s.metaPath())
	if err == nil {
		json.Unmarshal(data, &m)
	}
	return m
}

func (s *Store) writeMeta(m Meta) error {
	return writeJSONAtomic(s.metaPath(), m)
}

// SetLast 记录上次活跃会话。
func (s *Store) SetLast(id string) error {
	m := s.ReadMeta()
	m.LastSession = id
	return s.writeMeta(m)
}

// LoadRecords 读取一个会话的全部记录。
func (s *Store) LoadRecords(entry IndexEntry) ([]Record, error) {
	data, err := os.ReadFile(filepath.Join(s.sessionsDir(), entry.File))
	if err != nil {
		return nil, err
	}
	return parseRecords(data), nil
}

// parseRecords 把 JSONL 内容解析成记录；损坏行跳过（docs/08 §1.5）。
func parseRecords(data []byte) []Record {
	lines := strings.Split(string(data), "\n")
	var out []Record
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out
}

// FindByPrefix 按 id 前缀查找会话。
func (s *Store) FindByPrefix(prefix string) (*IndexEntry, error) {
	entries, err := s.List()
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if strings.HasPrefix(entries[i].ID, prefix) {
			return &entries[i], nil
		}
	}
	return nil, fmt.Errorf("找不到会话 %q", prefix)
}

// LastEntry 返回上次活跃会话。
func (s *Store) LastEntry() (*IndexEntry, error) {
	m := s.ReadMeta()
	if m.LastSession == "" {
		return nil, fmt.Errorf("没有可恢复的会话")
	}
	entries, _ := s.List()
	for i := range entries {
		if entries[i].ID == m.LastSession {
			return &entries[i], nil
		}
	}
	return nil, fmt.Errorf("上次会话 %q 已不存在", m.LastSession)
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func randSuffix() string {
	return fmt.Sprintf("%04x", time.Now().UnixNano()&0xffff)
}

// rebuildIndex 从磁盘上的 .jsonl 会话文件重建索引。
//
// 里程碑 170：索引损坏时原来 `return nil, nil`（当成空），
// 后果是 /sessions 显示"没有历史会话"，而**新写入又会整个重写索引**——
// 旧会话永久从列表里消失，文件却还在磁盘上。
//
// 会话文件才是真相，索引只是加速器。索引坏了就重建。
func (s *Store) rebuildIndex() ([]IndexEntry, error) {
	dir := s.sessionsDir()
	files, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var out []IndexEntry
	for _, fi := range files {
		if fi.IsDir() || !strings.HasSuffix(fi.Name(), ".jsonl") {
			continue
		}
		p := filepath.Join(dir, fi.Name())
		e, ok := entryFromSessionFile(p, fi.Name())
		if !ok {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })

	// 把重建结果写回去，下次就不用再扫了。写失败不致命——
	// 至少这一次用户能看到完整的列表。
	if len(out) > 0 {
		_ = writeJSONAtomic(s.indexPath(), out)
	}
	return out, nil
}

// entryFromSessionFile 从会话文件里读出索引字段。
// 读不出来就跳过（文件损坏不该拖垮整个重建）。
func entryFromSessionFile(path, name string) (IndexEntry, bool) {
	f, err := os.Open(path)
	if err != nil {
		return IndexEntry{}, false
	}
	defer f.Close()

	e := IndexEntry{ID: strings.TrimSuffix(name, ".jsonl"), File: name}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	userSeen := 0
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if r.At != "" {
			if e.CreatedAt == "" {
				e.CreatedAt = r.At
			}
			e.UpdatedAt = r.At
		}
		switch r.T {
		case "meta":
			e.Model = r.Model
		case "user":
			userSeen++
			e.Turns++
			if e.Title == "" && strings.TrimSpace(r.Text) != "" {
				e.Title = truncateRunes(strings.TrimSpace(r.Text), 40)
			}
		}
	}
	if e.CreatedAt == "" {
		if info, err := f.Stat(); err == nil {
			ts := info.ModTime().Format(time.RFC3339)
			e.CreatedAt, e.UpdatedAt = ts, ts
		}
	}
	return e, true
}
