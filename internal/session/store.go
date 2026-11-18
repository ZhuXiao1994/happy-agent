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
	f, err := os.OpenFile(filepath.Join(s.sessionsDir(), name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	w := &Writer{
		store: s,
		id:    id,
		file:  f,
		entry: IndexEntry{
			ID: id, File: name, CreatedAt: now.Format(time.RFC3339),
			UpdatedAt: now.Format(time.RFC3339), Model: model,
		},
	}
	_ = w.Append(Record{T: "meta", Model: model, Cwd: workspace, At: now.Format(time.RFC3339)})
	return w, nil
}

// ID 返回会话 id。
func (w *Writer) ID() string { return w.id }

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

// DeleteSessions 删除若干会话（按 id 前缀匹配）：从索引移除条目 + 删除对应 .jsonl 文件。
// 返回实际删除的会话 id 列表。id 用前缀匹配（与 /resume 一致），空列表/无匹配返回空。
// 若删除的会话正好是 meta.LastSession，会把它清空，避免 /last 指向已删文件。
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

	// 前缀 → 命中的条目（可能一个前缀命中多条，全删）。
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

	// 1) 重写索引，剔除被删条目（复用 upsert 的原子写 + 回读校验思路）。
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

	// 2) 删文件（单个失败不阻断其余，返回首个错误）。
	var deleted []string
	var firstErr error
	for _, e := range victims {
		if err := os.Remove(filepath.Join(s.sessionsDir(), e.File)); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		// 连带删除该会话的附件目录（T7 图片/文本上传落盘）。
		// 命名约定：attachments/<会话id>/（live.go UploadAttachments 用 w.ID() 作为目录名，
		// 与会话文件 id 一致），因此这里按 e.ID 精确删，避免残留孤儿附件。
		// 删除附件失败不改变"会话已删"这一事实（会话文件已删），只记错误。
		if err := os.RemoveAll(s.attachmentsDir(e.ID)); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
		deleted = append(deleted, e.ID)
	}

	// 3) 若 LastSession 被删，清空它。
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
	lines := strings.Split(string(data), "\n")
	var out []Record
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			continue // 跳过损坏行（docs/08 §1.5）
		}
		out = append(out, r)
	}
	return out, nil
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
