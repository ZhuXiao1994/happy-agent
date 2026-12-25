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

	// bashBefore / onBashChange 支撑"Bash 改动了什么"的检测（里程碑 165）。
	// Bash 没有快照能力（事先不知道它会改哪些文件），所以走"前后比对"。
	bashBefore   wsFingerprint
	onBashChange func(added, removed, modified []string, omitted int)
}

// SetBashChangeObserver 设置"Bash 执行后发现了文件变化"的回调。
//
// 回调里收到的路径是**已经被非快照途径改动**的文件——
// 它们无法 /undo，唯一能做的是告诉用户。
func (h *Hook) SetBashChangeObserver(f func(added, removed, modified []string, omitted int)) {
	h.onBashChange = f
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
		h.bashBefore = nil // 每次调用先清掉上一次的指纹
		cmd, _ := extractCommand(args)
		if err := h.Gate.CheckCommand(ctx, cmd); err != nil {
			return err
		}
		// 只读命令不可能改文件，不必为它扫描工作区。
		// 在用户主目录启动时，这次扫描会遍历整个 home 并持续数分钟，
		// 还会把后台缓存写入误报成"Bash 改的"。
		if perm.IsReadOnlyCommand(cmd) {
			return nil
		}
		// 记录执行前的工作区指纹（里程碑 165），供 After 比对。
		//
		// 位置很关键：这一段必须在这个 return 之前。
		// 我先把它放在函数中段（extractPath 之前），以为够了——
		// 但 Bash 在**函数开头就 return**，中段根本执行不到。
		//
		// 这是同一个坑的第 3 次：里程碑 83 的 MCP 检查、
		// 以及我这一版，都是"放对了顺序但放错了分支"。
		if h.onBashChange != nil && h.Root != "" {
			h.bashBefore = fingerprint(h.Root)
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
	// Bash 的改动检测（里程碑 165）——与是否出错无关，
	// 失败的删除命令也可能删掉了一半。
	if name == "Bash" && h.bashBefore != nil {
		after := fingerprint(h.Root)
		added, removed, modified := h.bashBefore.diff(after)
		h.bashBefore = nil
		if h.onBashChange != nil {
			ka, oa := filterSignificant(added, 20)
			kr, or := filterSignificant(removed, 20)
			km, om := filterSignificant(modified, 20)
			h.onBashChange(ka, kr, km, oa+or+om)
		}
	}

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
