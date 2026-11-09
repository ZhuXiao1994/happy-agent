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
	// afterHash 记录每个文件"最近一次 agent 写入后"的内容哈希（按绝对路径）。
	// 由 policy.Hook.After 填充，供 /undo 判断冲突。
	afterHash map[string]string
}

// NewSnapshot 创建快照管理器。
func NewSnapshot(root, sessionID string) *Snapshot {
	return &Snapshot{Root: root, sess: sessionID, afterHash: map[string]string{}}
}

// Entry 是一次快照记录。
type Entry struct {
	Path    string    `json:"path"`    // 绝对路径
	Existed bool      `json:"existed"` // 原本是否存在
	Backup  string    `json:"backup"`  // 备份文件路径（Existed=false 时为空）
	Size    int64     `json:"size"`
	At      time.Time `json:"at"`
	// SavedHash 是保存快照时文件内容的 sha256（Existed=false 时为空）。
	SavedHash string `json:"savedHash,omitempty"`
	// AfterHash 是 agent 写入完成后的文件内容 sha256。
	// /undo 前用它判断"这次改动之后是否又被外部改过"——
	// 若当前内容 != AfterHash，说明有人在我们之后动过文件，恢复会覆盖别人。
	AfterHash string `json:"afterHash,omitempty"`
	// ReadOnly 记录快照时该文件是否带只读属性。
	//
	// 缺陷来源（里程碑 64）：agent 为了让 Edit 能写入，会用 Bash 去掉只读属性。
	// 但 /undo 只恢复内容、不恢复属性——用户回滚后文件仍是可写的，
	// 和原来的状态不一致。回滚是数据安全功能，不做半吊子。
	ReadOnly bool `json:"readOnly,omitempty"`
}

func (s *Snapshot) dir() string {
	return filepath.Join(s.Root, s.sess)
}

// Save 在执行写操作前保存文件原内容。文件不存在时记录 Existed=false。
// 备份文件名带递增序号，避免同一文件多次快照互相覆盖（否则多轮回滚会失效）。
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
	h := sha256.Sum256(data)
	entry.SavedHash = hex.EncodeToString(h[:])
	// 记录只读属性，供 /undo 时恢复（见 Entry.ReadOnly 的说明）
	entry.ReadOnly = isReadOnly(info)
	// 备份名用**内容哈希**，相同内容天然复用同一份文件。
	//
	// 里程碑 118：原来用"路径哈希 + 递增序号"，同一文件改 100 次就存 100 份副本
	// （实测 5KB 文件改 100 次 → 488KB 快照，完全无去重）。
	// 真实使用里一个文件改几十次很常见，14 天保留期内会持续累积。
	//
	// 改成内容哈希后：
	//   - 内容没变的重复保存 → 直接复用，不写盘
	//   - 内容变了但和历史某次相同（改回原样）→ 也复用
	contentSum := sha256.Sum256(data)
	backup := filepath.Join(s.dir(), hex.EncodeToString(contentSum[:8])+hex.EncodeToString(contentSum[8:12])+filepath.Ext(abs))
	if _, err := os.Stat(backup); os.IsNotExist(err) {
		if err := os.WriteFile(backup, data, 0o600); err != nil {
			return nil, err
		}
	}
	entry.Existed = true
	entry.Backup = backup
	entry.Size = info.Size()
	return entry, nil
}

// Restore 回滚一条快照。
//
// 注意：不做"文件是否被外部改动"的检查——快照是在写入**前**保存的，
// 恢复时文件必然已是改动后的状态，无法用内容哈希区分"agent 改的"和"别人改的"。
// 调用方（/undo）应在恢复前用 ModifiedSince + AfterHash 自行判断。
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
	// 先清掉只读属性再写：原文件是只读的话，直接 WriteFile 会失败。
	if e.ReadOnly {
		_ = os.Chmod(e.Path, 0o644)
	}
	if err := os.WriteFile(e.Path, data, 0o644); err != nil {
		return err
	}
	// 内容恢复完再把只读属性还回去，保持回滚前的状态一致。
	if e.ReadOnly {
		_ = os.Chmod(e.Path, 0o444)
	}
	return nil
}

// isReadOnly 判断文件是否带只读属性。
//
// Unix 上通过权限位判断；Windows 上 Go 的 ModePerm 里 0200（写位）被清掉
// 就代表 ReadOnly 属性，所以同一个判断两边都适用。
func isReadOnly(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	return info.Mode().Perm()&0o200 == 0
}

// SetAfterHash 记录某个文件在 agent 写入后的内容哈希。
func (s *Snapshot) SetAfterHash(abs, hash string) {
	if s.afterHash == nil {
		s.afterHash = map[string]string{}
	}
	s.afterHash[abs] = hash
}

// AfterHash 返回记录过的"agent 写入后"哈希。
func (s *Snapshot) AfterHash(abs string) string {
	if s.afterHash == nil {
		return ""
	}
	return s.afterHash[abs]
}

// HashFile 返回文件内容的 sha256 十六进制串。
func HashFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}

// ModifiedSince 判断文件内容是否与给定哈希不同（用于 /undo 冲突检测）。
func ModifiedSince(path, expectedHash string) (bool, error) {
	if expectedHash == "" {
		return false, nil
	}
	cur, err := HashFile(path)
	if err != nil {
		return false, err
	}
	return cur != expectedHash, nil
}
