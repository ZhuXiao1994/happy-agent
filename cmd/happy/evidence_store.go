package main

// 会话级证据账本持久化与恢复校验（V113-I02）：
//   - 落盘路径：<store>/sessions/<id>.evidence.json（原子写 + Sync）；
//   - 恢复时调用 core.UnmarshalEvidenceLedger 并核对真实工作区磁盘指纹；
//   - 文件损坏、解析失败、工作区未知或发生版本漂移时显式返回告警/错误，绝不静默采用错误证据。

import (
	"fmt"
	"os"
	"path/filepath"

	"happy-agent/internal/core"
)

func evidenceLedgerPath(storeDir, sessionID string) string {
	if storeDir == "" || sessionID == "" {
		return ""
	}
	return filepath.Join(storeDir, "sessions", sessionID+".evidence.json")
}

func saveSessionEvidence(storeDir, sessionID string, l *core.EvidenceLedger) error {
	if storeDir == "" || sessionID == "" || l == nil || !l.HasEvidence() {
		return nil
	}
	raw, err := l.MarshalJSON()
	if err != nil {
		return err
	}
	dst := evidenceLedgerPath(storeDir, sessionID)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		if info, serr := os.Stat(dst); serr == nil && info.IsDir() {
			_ = os.Remove(tmp)
			return err
		}
		_ = os.Remove(dst)
		if rerr := os.Rename(tmp, dst); rerr != nil {
			_ = os.Remove(tmp)
			return rerr
		}
	}
	return nil
}

// loadSessionEvidence 从磁盘加载会话证据账本，并与当前工作区核对版本漂移：
//   - 文件不存在：返回 (nil, "", nil)；
//   - 文件损坏或读取失败：返回 (nil, "", err)，调用方必须提示用户且不得静默采用损坏证据；
//   - 工作区漂移或状态未知：仍返回已标 STALE/UNKNOWN 的账本，同时返回非空 warning 供显式提示。
func loadSessionEvidence(storeDir, sessionID, wsRoot string) (led *core.EvidenceLedger, warning string, err error) {
	p := evidenceLedgerPath(storeDir, sessionID)
	if p == "" {
		return nil, "", nil
	}
	raw, rerr := os.ReadFile(p)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("读取证据账本失败(%s): %w", filepath.Base(p), rerr)
	}
	led, uerr := core.UnmarshalEvidenceLedger(raw)
	if uerr != nil {
		return nil, "", fmt.Errorf("解析证据账本失败(%s，文件可能已损坏): %w", filepath.Base(p), uerr)
	}
	if wsRoot != "" {
		drifted, unknown, why := led.SyncRestoredWorkspace(wsRoot)
		if unknown {
			warning = fmt.Sprintf("恢复证据账本后无法确认工作区状态（UNKNOWN）：%s", why)
		} else if drifted {
			warning = fmt.Sprintf("恢复证据账本检测到工作区漂移：%s", why)
		}
	}
	return led, warning, nil
}
