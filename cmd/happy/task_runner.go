package main

// 正式可恢复任务调度入口与检查点管理（V113-I01 & V113-I03）：
//   - 复用 core.RunResumableTask 统一内核，不引入第三套并行迭代引擎；
//   - 保持五模式预设行为兼容，同时透传 ExecutionProfile、CheckSpec、CriticTools、任务级 deadline 与检查点路径；
//   - 明确区分"恢复对话历史（--last / /resume）"与"恢复未完成任务（--resume-task / /resume-task / /api/checkpoint/resume）"。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"happy-agent/internal/core"
)

func checkpointFilePath(storeDir, sessionID string) string {
	if storeDir == "" || sessionID == "" {
		return ""
	}
	return filepath.Join(storeDir, "sessions", sessionID+".checkpoint.json")
}

// checkpointStatus 描述一个可恢复任务检查点的预检结果（供 CLI/TUI/Web 展示与用户确认）。
type checkpointStatus struct {
	Path                   string                 `json:"path"`
	Exists                 bool                   `json:"exists"`
	CanAutoResume          bool                   `json:"can_auto_resume"`
	WorkspaceMismatch      bool                   `json:"workspace_mismatch,omitempty"`
	WorkspaceDrifted       bool                   `json:"workspace_drifted,omitempty"`
	WorkspaceUnknown       bool                   `json:"workspace_unknown,omitempty"`
	NeedsPartialConfirm    bool                   `json:"needs_partial_confirm,omitempty"`
	NeedsCheckRetryConfirm bool                   `json:"needs_check_retry_confirm,omitempty"`
	Warning                string                 `json:"warning,omitempty"`
	Checkpoint             core.DurableCheckpoint `json:"checkpoint"`
}

// findCheckpointFile 解析检查点路径：支持直接文件路径、会话 ID 前缀，或留空查找当前项目最近一个未完成检查点。
func findCheckpointFile(storeDir, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref != "" {
		if info, err := os.Stat(ref); err == nil && !info.IsDir() {
			return ref, nil
		}
		if storeDir != "" {
			exact := checkpointFilePath(storeDir, ref)
			if _, err := os.Stat(exact); err == nil {
				return exact, nil
			}
			matches, _ := filepath.Glob(filepath.Join(storeDir, "sessions", ref+"*.checkpoint.json"))
			if len(matches) == 1 {
				return matches[0], nil
			}
			if len(matches) > 1 {
				return "", fmt.Errorf("匹配到多个检查点前缀 %q，请提供更精确的会话/任务 ID", ref)
			}
		}
		return "", fmt.Errorf("未找到任务检查点: %s", ref)
	}
	if storeDir == "" {
		return "", fmt.Errorf("未配置会话存储目录，无法查找任务检查点")
	}
	files, _ := filepath.Glob(filepath.Join(storeDir, "sessions", "*.checkpoint.json"))
	if len(files) == 0 {
		return "", fmt.Errorf("当前项目没有可恢复的任务检查点")
	}
	// 按文件修改时间倒序，优先选最近未完成的检查点
	type item struct {
		path string
		mod  time.Time
	}
	items := make([]item, 0, len(files))
	for _, f := range files {
		if info, err := os.Stat(f); err == nil {
			items = append(items, item{path: f, mod: info.ModTime()})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.After(items[j].mod) })
	for _, it := range items {
		if cp, err := core.LoadCheckpoint(it.path); err == nil && cp.Stage != core.StageCompleted {
			return it.path, nil
		}
	}
	return items[0].path, nil
}

// inspectCheckpoint 读取并预检检查点状态（工作区一致性、磁盘漂移、未知态、半完成不可逆写入）。
func inspectCheckpoint(path, wsRoot string) (checkpointStatus, error) {
	st := checkpointStatus{Path: path}
	cp, err := core.LoadCheckpoint(path)
	if err != nil {
		return st, err
	}
	st.Exists = true
	st.Checkpoint = cp
	st.CanAutoResume = cp.Stage != core.StageCompleted || cp.VerifyStatus != core.VerifyPass

	var warns []string
	if cp.WorkspaceRoot != "" && wsRoot != "" && !pathsEqual(cp.WorkspaceRoot, wsRoot) {
		st.WorkspaceMismatch = true
		st.CanAutoResume = false
		warns = append(warns, fmt.Sprintf("检查点工作区(%s)与当前工作区(%s)不一致", cp.WorkspaceRoot, wsRoot))
	}
	if len(cp.PartialMutations) > 0 || cp.InFlightOp != nil {
		st.NeedsPartialConfirm = true
		st.CanAutoResume = false
		tools := append([]string(nil), cp.PartialMutations...)
		if cp.InFlightOp != nil && cp.InFlightOp.ToolName != "" {
			found := false
			for _, t := range tools {
				if t == cp.InFlightOp.ToolName {
					found = true
					break
				}
			}
			if !found {
				tools = append(tools, cp.InFlightOp.ToolName)
			}
		}
		warns = append(warns, fmt.Sprintf("上次中断前已执行部分写入/命令操作(%s)，需人工核对后显式确认续跑", strings.Join(tools, ", ")))
	}
	if cp.InFlightCheck != nil && cp.InFlightCheck.Started {
		pol := cp.InFlightCheck.RetryPolicy
		if pol == "" && cp.Check != nil {
			pol = core.EffectiveCheckRetryPolicy(*cp.Check)
		}
		if pol == "" {
			pol = core.CheckRetryManualConfirm
		}
		if pol == core.CheckRetryManualConfirm {
			st.NeedsCheckRetryConfirm = true
			st.CanAutoResume = false
			warns = append(warns, fmt.Sprintf("上次校验命令(%s)运行中中断且未声明可重复(repeatable)，需显式确认重跑", cp.InFlightCheck.Command))
		}
	}
	if wsRoot != "" && !st.WorkspaceMismatch {
		if err := core.VerifyWorkspaceHashes(wsRoot, cp.WorkspaceHashes); err != nil {
			st.WorkspaceDrifted = true
			st.CanAutoResume = false
			warns = append(warns, err.Error())
		} else {
			curWS := core.SnapshotWorkspace(wsRoot)
			if curWS.Unknown {
				st.WorkspaceUnknown = true
				st.CanAutoResume = false
				warns = append(warns, "无法确认当前工作区状态: "+curWS.UnknownWhy)
			} else if cp.WorkspaceUnknown {
				st.WorkspaceUnknown = true
				st.CanAutoResume = false
				warns = append(warns, "检查点保存时工作区状态未知，需复核并重新验证")
			} else if cp.WorkspaceFingerprint == "" && cp.Stage == core.StageCompleted && cp.VerifyStatus == core.VerifyPass {
				st.WorkspaceUnknown = true
				st.CanAutoResume = false
				warns = append(warns, "检查点缺少工作区指纹（旧 schema），无法确认磁盘未变化，不能直接复用旧 PASS")
			} else if cp.WorkspaceFingerprint != "" && curWS.Fingerprint != cp.WorkspaceFingerprint {
				st.WorkspaceDrifted = true
				st.CanAutoResume = false
				warns = append(warns, fmt.Sprintf("工作区指纹已变化(%s → %s)，需复核或重新验证", cp.WorkspaceFingerprint, curWS.Fingerprint))
			}
		}
	}
	if (st.WorkspaceDrifted || st.WorkspaceUnknown) && cp.Stage == core.StageCompleted && cp.VerifyStatus == core.VerifyPass {
		warns = append(warns, "旧 PASS 结论已失效；即使指定 --allow-drift 也仅允许重新验证，绝不复用旧结论")
	}
	st.Warning = strings.Join(warns, "；")
	return st, nil
}

// permissionRank 将批准档位映射为严格度序（值越小越严格）。
func permissionRank(p core.PermissionLevel) int {
	switch p {
	case core.PermReadOnly:
		return 0
	case core.PermAsk:
		return 1
	case core.PermAuto:
		return 2
	case core.PermFull:
		return 3
	default:
		return 1
	}
}

// resolveResumePermission 计算 CLI --resume-task 的有效批准档位：
// - 若用户/环境变量显式指定了权限策略（或配置强制 plan），与检查点原授权取更严交集，绝不提权；
// - 若未显式指定，则沿用检查点原授权（缺失时按保守的 Ask 处理）。
func resolveResumePermission(cpPerm core.PermissionLevel, explicitSpec bool, curMode string, approvalOverride core.PermissionLevel) core.PermissionLevel {
	effPerm := cpPerm
	if effPerm == "" {
		effPerm = core.PermAsk
	}
	if explicitSpec {
		effPerm = intersectPermission(effPerm, currentPermLevel(curMode, approvalOverride))
	}
	return effPerm
}

// intersectPermission 取检查点原授权与当前运行策略中更严格的一项，确保恢复绝不提权。
func intersectPermission(orig, cur core.PermissionLevel) core.PermissionLevel {
	if orig == "" {
		return cur
	}
	if cur == "" {
		return orig
	}
	if permissionRank(orig) <= permissionRank(cur) {
		return orig
	}
	return cur
}

// intersectBoundary 取原检查点边界与当前边界中更严格的一项（workspace < global）。
func intersectBoundary(orig, cur string) string {
	o := strings.ToLower(strings.TrimSpace(orig))
	c := strings.ToLower(strings.TrimSpace(cur))
	if o == "workspace" || c == "workspace" {
		return "workspace"
	}
	if o == "global" || c == "global" {
		return "global"
	}
	return "workspace"
}

func currentPermLevel(mode string, approvalOverride core.PermissionLevel) core.PermissionLevel {
	if strings.EqualFold(strings.TrimSpace(mode), "plan") {
		return core.PermReadOnly
	}
	if approvalOverride != "" {
		return approvalOverride
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "yolo", "goal", "loop":
		return core.PermAuto
	default:
		return core.PermAsk
	}
}

func modeForPerm(p core.PermissionLevel) string {
	switch p {
	case core.PermReadOnly:
		return "plan"
	case core.PermAuto, core.PermFull:
		return "yolo"
	default:
		return "default"
	}
}

// buildTaskProfile 把五模式预设 + 可选正交审批覆盖 + 校验规格展开为 ExecutionProfile。
func buildTaskProfile(mode, boundary string, approvalOverride core.PermissionLevel, hasCheck bool) (core.ExecutionProfile, error) {
	if boundary == "" {
		boundary = "workspace"
	}
	prof, err := core.ExpandModePreset(mode, boundary, hasCheck)
	if err != nil {
		return core.ExecutionProfile{}, err
	}
	if approvalOverride != "" {
		prof, err = prof.WithPermissionOverride(approvalOverride)
		if err != nil {
			return core.ExecutionProfile{}, err
		}
	}
	if strings.EqualFold(strings.TrimSpace(mode), "plan") {
		prof.Permission = core.PermReadOnly
	}
	return prof, nil
}

type iterativeTaskOptions struct {
	TaskID                string
	SessionID             string
	Mode                  string
	Boundary              string
	ApprovalOverride      core.PermissionLevel
	UserPrompt            string
	Objective             string
	Focus                 string
	Acceptance            []string
	Constraints           []string
	ReviseObjective       string
	AddAcceptance         []string
	AddConstraints        []string
	RevisionReason        string
	Check                 *core.CheckSpec
	CriticTools           core.ToolRunner
	MaxRounds             int
	MaxDuration           time.Duration
	WorkspaceRoot         string
	CheckpointPath        string
	ResumeFrom            *core.DurableCheckpoint
	AllowWorkspaceDrift   bool
	ConfirmPartialRetry   bool
	ConfirmCheckRetry     bool
	ConfirmBudgetOverride bool
	RecoveredUsageRecords []core.UsageRecord
	BillingLoadErr        error
	OnStagePersist        func(stage core.TaskStage, cp core.DurableCheckpoint)
}

// runIterativeTask 是 CLI / TUI / Web 共用的正式可恢复迭代任务调度入口（V113-I01）。
func runIterativeTask(ctx context.Context, sess *core.Session, opts iterativeTaskOptions) (core.TurnResult, core.DurableCheckpoint, error) {
	hasCheck := opts.Check != nil && strings.TrimSpace(opts.Check.Command) != ""
	var prof core.ExecutionProfile
	if opts.ResumeFrom != nil {
		prof = opts.ResumeFrom.Profile
		if opts.Check != nil && opts.ResumeFrom.Check == nil {
			hasCheck = true
		}
	} else {
		var err error
		prof, err = buildTaskProfile(opts.Mode, opts.Boundary, opts.ApprovalOverride, hasCheck)
		if err != nil {
			return core.TurnResult{Reason: "error", Err: err}, core.DurableCheckpoint{}, err
		}
	}
	taskID := opts.TaskID
	if taskID == "" {
		taskID = fmt.Sprintf("task-%d", time.Now().UnixNano())
	}
	cfg := core.ResumableTaskConfig{
		TaskID:                taskID,
		SessionID:             opts.SessionID,
		Profile:               prof,
		UserPrompt:            opts.UserPrompt,
		Objective:             opts.Objective,
		Focus:                 opts.Focus,
		Acceptance:            opts.Acceptance,
		Constraints:           opts.Constraints,
		ReviseObjective:       opts.ReviseObjective,
		AddAcceptance:         opts.AddAcceptance,
		AddConstraints:        opts.AddConstraints,
		RevisionReason:        opts.RevisionReason,
		Check:                 opts.Check,
		CriticTools:           opts.CriticTools,
		MaxRounds:             opts.MaxRounds,
		MaxDuration:           opts.MaxDuration,
		WorkspaceRoot:         opts.WorkspaceRoot,
		CheckpointPath:        opts.CheckpointPath,
		ResumeFrom:            opts.ResumeFrom,
		AllowWorkspaceDrift:   opts.AllowWorkspaceDrift,
		ConfirmPartialRetry:   opts.ConfirmPartialRetry,
		ConfirmCheckRetry:     opts.ConfirmCheckRetry,
		ConfirmBudgetOverride: opts.ConfirmBudgetOverride,
		RecoveredUsageRecords: opts.RecoveredUsageRecords,
		BillingLoadErr:        opts.BillingLoadErr,
		OnStagePersist:        opts.OnStagePersist,
	}
	return sess.RunResumableTask(ctx, cfg)
}
