// Package session 负责会话持久化与文件快照（docs/08）。
package session

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Snapshot 保存被修改文件的原始内容，用于回滚（docs/08 §3）。
type Snapshot struct {
	Root string // 快照存储根目录
	sess string // 会话 id
}

// NewSnapshot 创建快照管理器。
func NewSnapshot(root, sessionID string) *Snapshot {
	return &Snapshot{Root: root, sess: sessionID}
}

// Entry 是一次快照记录。
type Entry struct {
	Path    string    `json:"path"`    // 绝对路径
	Existed bool      `json:"existed"` // 原本是否存在
	Backup  string    `json:"backup"`  // 备份文件路径（Existed=false 时为空）
	Size    int64     `json:"size"`
	At      time.Time `json:"at"`
}

func (s *Snapshot) dir() string {
	return filepath.Join(s.Root, s.sess)
}

// Save 在执行写操作前保存文件原内容。文件不存在时记录 Existed=false。
func (s *Snapshot) Save(path string) (*Entry, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.dir(), 0o755); err != nil {
		return nil, err
	}
	info, statErr := os.Stat(abs)
	entry := &Entry{Path: abs, At: time.Now()}
	if statErr != nil {
		if os.IsNotExist(statErr) {
			entry.Existed = false
			return entry, nil
		}
		return nil, statErr
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(abs))
	name := hex.EncodeToString(sum[:8]) + filepath.Ext(abs)
	backup := filepath.Join(s.dir(), name)
	if err := os.WriteFile(backup, data, 0o600); err != nil {
		return nil, err
	}
	entry.Existed = true
	entry.Backup = backup
	entry.Size = info.Size()
	return entry, nil
}

// Restore 回滚一条快照。
func (s *Snapshot) Restore(e *Entry) error {
	if !e.Existed {
		if err := os.Remove(e.Path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("删除新建文件失败: %w", err)
		}
		return nil
	}
	data, err := os.ReadFile(e.Backup)
	if err != nil {
		return fmt.Errorf("读取备份失败: %w", err)
	}
	return os.WriteFile(e.Path, data, 0o644)
}
