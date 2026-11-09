// Package pojia 实现破甲栈：人格/锚点注入 + 循环层兜底（docs/11）。
package pojia

import (
	"embed"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed text/*.md text/*.txt
var builtin embed.FS

// State 是破甲开关状态（单一真值源，docs/11 §2.4）。
type State struct {
	Enabled   bool   `json:"enabled"`
	Persona   bool   `json:"persona"`
	Anchor    bool   `json:"anchor"`
	Guard     bool   `json:"guard"`
	Profile   string `json:"profile"`
	Revision  int    `json:"revision"`
	UpdatedAt string `json:"updatedAt"`
}

// DefaultState 返回默认状态：**默认关闭**（docs/00 §3）。
func DefaultState() State {
	return State{
		Enabled: false, // 需显式开启
		Persona: true,
		Anchor:  true,
		Guard:   true,
		Profile: "v1",
	}
}

// Store 管理状态文件的读写（1 秒缓存 + 原子写）。
type Store struct {
	// lastErr 记录最近一次持久化失败（供 UI 提示）
	lastErr error
	path    string
	mu      sync.RWMutex
	cache   State
	at      time.Time
}

const cacheTTL = time.Second

// NewStore 创建状态存储。dir 为 HAPPY_HOME。
func NewStore(dir string) *Store {
	return &Store{
		path:  filepath.Join(dir, "pojia.json"),
		cache: DefaultState(),
		at:    time.Time{},
	}
}

// Get 读取当前状态（带缓存）。
func (s *Store) Get() State {
	s.mu.RLock()
	if time.Since(s.at) < cacheTTL {
		v := s.cache
		s.mu.RUnlock()
		return v
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	st := DefaultState()
	if data, err := os.ReadFile(s.path); err == nil {
		var loaded State
		if json.Unmarshal(data, &loaded) == nil {
			st = loaded
			// 补齐零值字段（旧版本文件可能缺字段）
			if st.Profile == "" {
				st.Profile = "v1"
			}
		}
	}
	s.cache = st
	s.at = time.Now()
	return st
}

// Set 合并写入状态（原子写：tmp + rename）。
func (s *Store) Set(patch State) State {
	s.mu.Lock()
	defer s.mu.Unlock()

	cur := s.cache
	if data, err := os.ReadFile(s.path); err == nil {
		var loaded State
		if json.Unmarshal(data, &loaded) == nil {
			cur = loaded
		}
	}
	next := patch
	next.Revision = cur.Revision + 1
	next.UpdatedAt = time.Now().Format(time.RFC3339)
	if next.Profile == "" {
		next.Profile = cur.Profile
	}

	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err == nil {
		b, _ := json.MarshalIndent(next, "", "  ")
		tmp := s.path + ".tmp"
		if werr := os.WriteFile(tmp, b, 0o644); werr == nil {
			// 落盘失败必须让用户知道：否则 /pojia on 显示成功、重启后却失效。
			if rerr := os.Rename(tmp, s.path); rerr != nil {
				s.lastErr = rerr
			} else {
				s.lastErr = nil
			}
		} else {
			s.lastErr = werr
		}
	}
	s.cache = next
	s.at = time.Now()
	return next
}

// LastSaveError 返回最近一次持久化失败的原因（nil 表示成功）。
// UI 在切换破甲状态后调用它，有错误就提示用户"本次改动未能保存"。
func (s *Store) LastSaveError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// Toggle 切换总开关。
func (s *Store) Toggle() State {
	cur := s.Get()
	cur.Enabled = !cur.Enabled
	return s.Set(cur)
}

// 文本资产加载：优先用户覆盖，回落到内置（docs/11 §2.7）
var textMu sync.RWMutex
var textCache = map[string]string{}

// SetOverrideDir 设置用户覆盖目录。
var overrideDir string

// SetTextDir 设置文本覆盖目录（如 <HAPPY_HOME>/pojia）。
func SetTextDir(dir string) {
	textMu.Lock()
	defer textMu.Unlock()
	overrideDir = dir
	textCache = map[string]string{}
}

// Load 读取文本资产。name 形如 "persona.md"。
func Load(name string) string {
	textMu.RLock()
	if v, ok := textCache[name]; ok {
		textMu.RUnlock()
		return v
	}
	dir := overrideDir
	textMu.RUnlock()

	// 1) 用户覆盖
	if dir != "" {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			s := strings.TrimSpace(string(data))
			if s != "" {
				textMu.Lock()
				textCache[name] = s
				textMu.Unlock()
				return s
			}
		}
	}
	// 2) 内置
	data, err := builtin.ReadFile("text/" + name)
	if err != nil {
		// 内置缺失：返回空串（该段不生效，不崩）
		textMu.Lock()
		textCache[name] = ""
		textMu.Unlock()
		return ""
	}
	s := strings.TrimSpace(string(data))
	textMu.Lock()
	textCache[name] = s
	textMu.Unlock()
	return s
}

// Reload 清空文本缓存（热改文件后调用）。
func Reload() {
	textMu.Lock()
	defer textMu.Unlock()
	textCache = map[string]string{}
}

// BuildText 按组装顺序拼接 persona + ... + anchor（docs/11 §2.3）。
// middle 是中间部分（identity/env/workflow/tools/repo_map）。
func BuildText(st State, middle string) string {
	var parts []string
	if st.Enabled && st.Persona {
		parts = append(parts, Load("persona.md"))
	}
	parts = append(parts, middle)
	if st.Enabled && st.Anchor {
		parts = append(parts, Load("anchor.md"))
	}

	var b strings.Builder
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue // 空段不产生空行（docs/11 §2.3）
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(t)
	}
	return b.String()
}
