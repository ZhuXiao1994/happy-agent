// Package policy 把权限判定与快照组合成工具执行钩子。
package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"

	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tools"
)

// Hook 实现 tools.Hook：执行前判定权限并保存快照。
type Hook struct {
	Gate *perm.Gate
	Snap *session.Snapshot
	Root string

	saved    map[string]bool   // 同一文件在本次 turn 只快照一次
	observer func(path string) // 每次写入前通知（用于 undo 栈，docs/08 §3.4）
}

// SetObserver 设置写入前观察者。
func (h *Hook) SetObserver(f func(path string)) { h.observer = f }

// NewHook 创建钩子。
func NewHook(gate *perm.Gate, snap *session.Snapshot, root string) *Hook {
	return &Hook{Gate: gate, Snap: snap, Root: root, saved: map[string]bool{}}
}

// Before 在实际执行前判定权限，并对写入类工具保存快照。
func (h *Hook) Before(ctx context.Context, name string, args json.RawMessage) error {
	// Bash 没有 path 参数，必须先单独处理，否则会被下面的 extractPath 短路
	if name == "Bash" {
		cmd, _ := extractCommand(args)
		if err := h.Gate.CheckCommand(ctx, cmd); err != nil {
			return err
		}
		return nil
	}

	// 非内置工具（MCP）：一律需要确认（docs/09 §7）。
	//
	// 必须放在 extractPath **之前**。
	// 里程碑 83 的修复被放在函数末尾，结果被上游 `extractPath 失败 → return nil`
	// 短路掉了：不带 path 参数的 MCP 工具（如 probe__ping）根本走不到那里。
	// 而当时测试用的 mcp__fs__write_file 恰好带 path，所以没测出来。
	// 里程碑 97 用真实的 probe server 端到端跑才发现。
	if isForeignTool(name) {
		preview := ""
		if len(args) <= 200 {
			preview = string(args)
		}
		return h.Gate.CheckForeignTool(ctx, name, name, preview)
	}

	path, err := extractPath(args)
	if err != nil {
		return nil // 无法解析路径时交给工具自己报错
	}
	abs := h.abs(path)

	switch name {
	case "Edit", "Write":
		preview := ""
		if name == "Edit" {
			preview = buildEditPreview(args)
		}
		if err := h.Gate.CheckWrite(ctx, name, abs, preview); err != nil {
			return err
		}
		h.snapshotOnce(abs)
		return nil
	case "Read":
		if d := h.Gate.Guard.Read(abs); d == perm.Deny {
			return fmt.Errorf("%s 在工作区外（当前边界为 workspace）", path)
		}
		return nil
	}
	return nil
}

// isForeignTool 判断是否是外部（MCP）工具。
//
// 内置工具只有 6 个：Read/Edit/Write/Bash/Glob/Grep。
// MCP 工具按 <server>__<tool> 命名（bridge.qualify），
// 但为了不依赖命名约定，这里用**白名单**：不在内置名单里的一律当外部工具。
func isForeignTool(name string) bool {
	switch name {
	case "Read", "Edit", "Write", "Bash", "Glob", "Grep":
		return false
	}
	return true
}

// After 目前无额外处理（快照已在执行前保存）。
func (h *Hook) After(ctx context.Context, name string, args json.RawMessage, res tools.Result) {
	// 写入成功后记录文件的新内容哈希，供 /undo 判断"之后是否又被外部改过"。
	if res.IsError || h.Snap == nil {
		return
	}
	if name != "Edit" && name != "Write" {
		return
	}
	p, err := extractPath(args)
	if err != nil || p == "" {
		return
	}
	abs := p
	if h.Root != "" && !filepath.IsAbs(p) {
		abs = filepath.Join(h.Root, p)
	}
	if hash, err := session.HashFile(abs); err == nil {
		h.Snap.SetAfterHash(abs, hash)
	}
}

func (h *Hook) snapshotOnce(abs string) {
	if h.Snap == nil || h.saved[abs] {
		return
	}
	h.saved[abs] = true
	if h.observer != nil {
		h.observer(abs)
		return
	}
	if _, err := h.Snap.Save(abs); err != nil {
		// 仅在 observer 未设置时走到这里（测试或极简装配）。
		// 生产路径由 observer → undo.Note 处理，那边会把失败记进
		// undoStack.lastErr 并由 UI 提示（里程碑 68）。
		// 这里静默是刻意的：不阻断写操作，但也不假装成功。
		_ = err
	}
}

// ResetTurn 在每个新 turn 开始时清空"已快照"标记。
func (h *Hook) ResetTurn() {
	h.saved = map[string]bool{}
}

func (h *Hook) abs(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(h.Root, p)
}

func extractPath(args json.RawMessage) (string, error) {
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil {
		return "", err
	}
	if v, ok := m["path"].(string); ok {
		return v, nil
	}
	return "", fmt.Errorf("no path")
}

func extractCommand(args json.RawMessage) (string, error) {
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil {
		return "", err
	}
	if v, ok := m["command"].(string); ok {
		return v, nil
	}
	return "", fmt.Errorf("no command")
}

func buildEditPreview(args json.RawMessage) string {
	var m struct {
		Old string `json:"old_string"`
		New string `json:"new_string"`
	}
	if err := json.Unmarshal(args, &m); err != nil {
		return ""
	}
	return fmt.Sprintf("- %s\n+ %s", oneLine(m.Old), oneLine(m.New))
}

func oneLine(s string) string {
	out := []rune{}
	for _, r := range s {
		if r == '\n' {
			out = append(out, '⏎')
			continue
		}
		out = append(out, r)
	}
	if len(out) > 100 {
		return string(out[:100]) + "…"
	}
	return string(out)
}
