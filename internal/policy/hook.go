// Package policy 把权限判定与快照组合成工具执行钩子。
package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tools"
)

// Hook 实现 tools.Hook 与 tools.CapabilityAwareHook：执行前判定权限并保存快照。
type Hook struct {
	Gate *perm.Gate
	Snap *session.Snapshot
	Root string

	subagentReadOnly bool // true 时强制将权限收敛为调用方的内置只读子集

	saved    map[string]bool   // 同一文件在本次 turn 只快照一次
	observer func(path string) // 每次写入前通知（用于 undo 栈，docs/08 §3.4）

	// bashBefore / onBashChange / onWorkspaceChange 支撑"Bash 改动了什么"的检测（里程碑 165 & V113-P1-01）。
	// Bash 没有快照能力（事先不知道它会改哪些文件），所以走"前后比对"；
	// 当扫描超限时标记 bashScanUnknown，防止静默假装工作区未变化。
	bashBefore        wsFingerprint
	bashScanUnknown   bool
	onBashChange      func(added, removed, modified []string, omitted int)
	onWorkspaceChange func(added, removed, modified []string, unknown bool, why string)
}

// SetBashChangeObserver 设置"Bash 执行后发现了文件变化"的回调。
//
// 回调里收到的路径是**已经被非快照途径改动**的文件——
// 它们无法 /undo，唯一能做的是告诉用户。
func (h *Hook) SetBashChangeObserver(f func(added, removed, modified []string, omitted int)) {
	h.onBashChange = f
}

// SetWorkspaceChangeSink 设置工作区变更与扫描未知态回调，供证据账本及时失效旧验证（V113-P1-01）。
func (h *Hook) SetWorkspaceChangeSink(f func(added, removed, modified []string, unknown bool, why string)) {
	h.onWorkspaceChange = f
}

// SetObserver 设置写入前观察者。
func (h *Hook) SetObserver(f func(path string)) { h.observer = f }

// NewHook 创建钩子。
func NewHook(gate *perm.Gate, snap *session.Snapshot, root string) *Hook {
	return &Hook{Gate: gate, Snap: snap, Root: root, saved: map[string]bool{}}
}

// NewSubagentHook 创建探索子代理专用钩子：
// 共享调用方的 perm.Gate（实时继承工作区与边界配置），但不持有主 Agent 的快照状态，
// 并在执行前将权限硬收敛为调用方的内置只读子集（不依赖 Prompt 承诺，也不受自动批准削弱）。
func NewSubagentHook(gate *perm.Gate, root string) *Hook {
	return &Hook{
		Gate:             gate,
		Root:             root,
		subagentReadOnly: true,
		saved:            map[string]bool{},
	}
}

// Before 在实际执行前判定权限（兼容直接按工具名调用的场景）。
func (h *Hook) Before(ctx context.Context, name string, args json.RawMessage) error {
	return h.BeforeWithCap(ctx, name, fallbackCapability(name), args)
}

// BeforeWithCap 基于工具显式声明的 Capability 判定权限，并对写入类工具保存快照。
func (h *Hook) BeforeWithCap(ctx context.Context, name string, cap tools.Capability, args json.RawMessage) error {
	if h.Gate == nil {
		return nil
	}

	// 探索子代理强只读子集边界：
	// 仅允许内置只读工具（Read/Glob/Grep），拒绝写工具、Bash、嵌套 Task 及外部 MCP 工具，
	// 即使在 yolo 或自动批准模式下也不可绕过。
	if h.subagentReadOnly {
		if cap.Kind != tools.KindBuiltin || !cap.ReadOnly || name == "Task" {
			return fmt.Errorf("子代理权限拒绝：%s 不在允许的只读工具子集内", name)
		}
	}

	// 非内置工具（如 MCP）：以显式 Capability.Kind 为准，不靠名称猜测。
	if cap.Kind != tools.KindBuiltin {
		preview := ""
		if len(args) <= 200 {
			preview = string(args)
		}
		return h.Gate.CheckForeignTool(ctx, name, name, preview)
	}

	// Bash 没有 path 参数，必须先单独处理，否则会被下面的 extractPath 短路
	if name == "Bash" {
		h.bashBefore = nil // 每次调用先清掉上一次的指纹
		h.bashScanUnknown = false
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
		if (h.onBashChange != nil || h.onWorkspaceChange != nil) && h.Root != "" {
			h.bashBefore = fingerprint(h.Root)
			if h.bashBefore == nil {
				h.bashScanUnknown = true
			}
		}
		return nil
	}

	// 内置探索子代理 Task：其子工具集已绑定 NewSubagentHook（与主 Agent 共享 Guard 边界
	// 且强只读），不再误按外部 MCP 触发 CheckForeignTool。
	if name == "Task" {
		return nil
	}

	// Glob / Grep：若显式传入 path 或越界 glob/pattern，同样受 Guard.Read 边界约束。
	if name == "Glob" || name == "Grep" {
		if path, err := extractPath(args); err == nil && path != "" {
			if d := h.Gate.Guard.Read(h.abs(path)); d == perm.Deny {
				return fmt.Errorf("%s 在工作区外（当前边界为 workspace）", path)
			}
		}
		if h.Gate.Guard != nil && h.Gate.Guard.PolicyBoundary() == perm.BoundaryWorkspace {
			if name == "Glob" {
				if pat := extractStringField(args, "pattern"); isEscapingPattern(pat) {
					return fmt.Errorf("%s 超出工作区边界（当前边界为 workspace）", pat)
				}
			}
			if name == "Grep" {
				if pat := extractStringField(args, "glob"); isEscapingPattern(pat) {
					return fmt.Errorf("%s 超出工作区边界（当前边界为 workspace）", pat)
				}
			}
		}
		return nil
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

// fallbackCapability 在直接调用 Hook.Before（未通过 Registry 传入 Tool 实例）时
// 推导工具安全属性；生产执行路径统一通过 BeforeWithCap 读取工具声明的 Capability。
func fallbackCapability(name string) tools.Capability {
	switch name {
	case "Read", "Glob", "Grep", "Task":
		return tools.Capability{Kind: tools.KindBuiltin, ReadOnly: true}
	case "Edit", "Write", "Bash":
		return tools.Capability{Kind: tools.KindBuiltin, ReadOnly: false}
	default:
		return tools.Capability{Kind: tools.KindExternal, ReadOnly: false}
	}
}

// isForeignTool 判断是否是外部（MCP）工具（保留给既有单测与 fallback 路径）。
func isForeignTool(name string) bool {
	return fallbackCapability(name).Kind != tools.KindBuiltin
}

func extractStringField(args json.RawMessage, field string) string {
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil {
		return ""
	}
	if v, ok := m[field].(string); ok {
		return v
	}
	return ""
}

// isEscapingPattern 判断 Glob/Grep 模式是否显式包含绝对路径或父目录穿越（..）。
func isEscapingPattern(pat string) bool {
	s := strings.TrimSpace(pat)
	if s == "" {
		return false
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	if strings.HasPrefix(norm, "/") {
		return true
	}
	if len(norm) >= 2 && ((norm[0] >= 'a' && norm[0] <= 'z') || (norm[0] >= 'A' && norm[0] <= 'Z')) && norm[1] == ':' {
		return true
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// After 目前无额外处理（快照已在执行前保存）。
func (h *Hook) After(ctx context.Context, name string, args json.RawMessage, res tools.Result) {
	// Bash 的改动检测（里程碑 165 & V113-P1-01）——与是否出错无关，
	// 失败的删除命令也可能删掉了一半；扫描超限时通过 onWorkspaceChange 报 UNKNOWN。
	if name == "Bash" {
		if h.bashScanUnknown {
			h.bashScanUnknown = false
			if h.onWorkspaceChange != nil {
				h.onWorkspaceChange(nil, nil, nil, true, "工作区前置指纹扫描超过上限，无法确认 Bash 是否变更文件")
			}
		} else if h.bashBefore != nil {
			before := h.bashBefore
			h.bashBefore = nil
			after := fingerprint(h.Root)
			if after == nil {
				if h.onWorkspaceChange != nil {
					h.onWorkspaceChange(nil, nil, nil, true, "工作区后置指纹扫描超过上限，无法确认 Bash 是否变更文件")
				}
			} else {
				added, removed, modified := before.diff(after)
				if h.onWorkspaceChange != nil {
					ka, _ := filterSignificant(added, len(added))
					kr, _ := filterSignificant(removed, len(removed))
					km, _ := filterSignificant(modified, len(modified))
					if len(ka) > 0 || len(kr) > 0 || len(km) > 0 {
						h.onWorkspaceChange(ka, kr, km, false, "")
					}
				}
				if h.onBashChange != nil {
					ka, oa := filterSignificant(added, 20)
					kr, or := filterSignificant(removed, 20)
					km, om := filterSignificant(modified, 20)
					h.onBashChange(ka, kr, km, oa+or+om)
				}
			}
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
