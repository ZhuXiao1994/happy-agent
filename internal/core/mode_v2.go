package core

// 本文件实现模式 v2 的底层正交维度与五预设展开（阶段四，plan §5.1-5.2）。
//
// 核心原则：
//   - 底层拆分，UI 与 CLI 仍保留五个模式入口（plan / default / yolo / goal / loop）作为预设；
//   - Boundary（workspace / global）绝不随工作流自动扩大；
//   - 高级用户可显式组合，例如 read-only + iterate(judge) 或 ask + iterate(check)。

import (
	"fmt"
	"strings"
)

// PermissionLevel 是批准策略正交维度。
type PermissionLevel string

const (
	PermReadOnly PermissionLevel = "read-only"
	PermAsk      PermissionLevel = "ask"
	PermAuto     PermissionLevel = "auto"
)

// WorkflowKind 是任务推进方式正交维度。
type WorkflowKind string

const (
	WorkflowOnce    WorkflowKind = "once"
	WorkflowPlan    WorkflowKind = "plan"
	WorkflowIterate WorkflowKind = "iterate"
)

// VerifierKind 是结果验证策略正交维度。
type VerifierKind string

const (
	VerifierNone       VerifierKind = "none"
	VerifierSelf       VerifierKind = "self"
	VerifierCheck      VerifierKind = "check"
	VerifierJudge      VerifierKind = "judge"
	VerifierCheckJudge VerifierKind = "check+judge"
)

// ExecutionMode 预留运行载体维度（当前仅实现 foreground）。
type ExecutionMode string

const (
	ExecForeground ExecutionMode = "foreground"
	ExecBackground ExecutionMode = "background"
)

// TriggerKind 预留触发方式维度（当前仅实现 manual）。
type TriggerKind string

const (
	TriggerManual    TriggerKind = "manual"
	TriggerScheduled TriggerKind = "scheduled"
)

// ExecutionProfile 表示一次任务的完整底层正交执行配置。
type ExecutionProfile struct {
	Preset     string          `json:"preset,omitempty"`
	Permission PermissionLevel `json:"permission"`
	Boundary   string          `json:"boundary"` // "workspace" | "global"，不随工作流自动扩大
	Workflow   WorkflowKind    `json:"workflow"`
	Verifier   VerifierKind    `json:"verifier"`
	Thinking   string          `json:"thinking,omitempty"`
	Execution  ExecutionMode   `json:"execution,omitempty"`
	Trigger    TriggerKind     `json:"trigger,omitempty"`
}

// ExpandModePreset 将五个旧模式预设展开为底层正交维度（plan §5.2）。
// boundary 显式透传，绝不因切换 goal/loop/yolo 而自动扩大为 global。
func ExpandModePreset(preset, boundary string, hasCheckCmd bool) (ExecutionProfile, error) {
	b := strings.ToLower(strings.TrimSpace(boundary))
	if b == "" {
		b = "workspace"
	}
	if b != "workspace" && b != "global" {
		return ExecutionProfile{}, fmt.Errorf("无效边界 %q（可用: workspace | global）", boundary)
	}

	p := ExecutionProfile{
		Preset:    strings.ToLower(strings.TrimSpace(preset)),
		Boundary:  b,
		Execution: ExecForeground,
		Trigger:   TriggerManual,
	}
	switch p.Preset {
	case "plan":
		p.Permission = PermReadOnly
		p.Workflow = WorkflowPlan
		p.Verifier = VerifierNone
	case "", "default":
		p.Preset = "default"
		p.Permission = PermAsk
		p.Workflow = WorkflowOnce
		p.Verifier = VerifierNone
	case "yolo":
		p.Permission = PermAuto
		p.Workflow = WorkflowOnce
		p.Verifier = VerifierNone
	case "goal":
		p.Permission = PermAuto
		p.Workflow = WorkflowIterate
		if hasCheckCmd {
			p.Verifier = VerifierCheck
		} else {
			p.Verifier = VerifierSelf
		}
	case "loop":
		p.Permission = PermAuto
		p.Workflow = WorkflowIterate
		if hasCheckCmd {
			p.Verifier = VerifierCheckJudge
		} else {
			p.Verifier = VerifierJudge
		}
	default:
		return ExecutionProfile{}, fmt.Errorf("未知模式预设 %q（可用: plan | default | yolo | goal | loop）", preset)
	}
	return p, nil
}

// WithPermissionOverride 在不改变工作流与边界的前提下显式覆盖批准档位，
// 支持高级正交组合（如 read-only + iterate(judge) 或 ask + iterate(check)）。
func (p ExecutionProfile) WithPermissionOverride(level PermissionLevel) (ExecutionProfile, error) {
	switch level {
	case PermReadOnly, PermAsk, PermAuto:
		p.Permission = level
		return p, nil
	default:
		return p, fmt.Errorf("未知批准档位 %q（可用: read-only | ask | auto）", level)
	}
}

// WithVerifierOverride 显式覆盖验证策略（none / self / check / judge / check+judge）。
func (p ExecutionProfile) WithVerifierOverride(v VerifierKind) (ExecutionProfile, error) {
	switch v {
	case VerifierNone, VerifierSelf, VerifierCheck, VerifierJudge, VerifierCheckJudge:
		p.Verifier = v
		return p, nil
	default:
		return p, fmt.Errorf("未知验证策略 %q", v)
	}
}

// Validate 校验正交配置是否完整合法。
func (p ExecutionProfile) Validate() error {
	switch p.Permission {
	case PermReadOnly, PermAsk, PermAuto:
	default:
		return fmt.Errorf("非法批准档位: %q", p.Permission)
	}
	if p.Boundary != "workspace" && p.Boundary != "global" {
		return fmt.Errorf("非法边界: %q", p.Boundary)
	}
	switch p.Workflow {
	case WorkflowOnce, WorkflowPlan, WorkflowIterate:
	default:
		return fmt.Errorf("非法工作流: %q", p.Workflow)
	}
	switch p.Verifier {
	case VerifierNone, VerifierSelf, VerifierCheck, VerifierJudge, VerifierCheckJudge:
	default:
		return fmt.Errorf("非法验证策略: %q", p.Verifier)
	}
	return nil
}

// ParsePermissionLevel 校验并解析批准档位字符串（供 CLI/TUI /approval 使用）。
func ParsePermissionLevel(s string) (PermissionLevel, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "read-only", "readonly", "ro":
		return PermReadOnly, true
	case "ask":
		return PermAsk, true
	case "auto":
		return PermAuto, true
	default:
		return "", false
	}
}
