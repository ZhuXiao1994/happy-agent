package core

// 本文件实现程序化 check 验证器、审稿历史回放与受限只读工具 Critic 扩展（阶段四，plan §5.3）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ToolExecStatus 标识工具执行的结构化状态，避免仅用 IsError 压扁失败、拒停、拒绝、取消、超时与权限阻塞。
type ToolExecStatus string

const (
	ToolStatusUnset       ToolExecStatus = ""
	ToolStatusOK          ToolExecStatus = "ok"
	ToolStatusFailed      ToolExecStatus = "failed"
	ToolStatusAborted     ToolExecStatus = "aborted"
	ToolStatusRefused     ToolExecStatus = "refused"
	ToolStatusCanceled    ToolExecStatus = "canceled"
	ToolStatusTimedOut    ToolExecStatus = "timeout"
	ToolStatusDenied      ToolExecStatus = "denied"
	ToolStatusStartFailed ToolExecStatus = "start_failed"
)

// CheckStatus 标识单次程序化 check 的结构化执行结果。
type CheckStatus string

const (
	CheckStatusUnset CheckStatus = ""
	CheckPassed      CheckStatus = "passed"
	CheckFailed      CheckStatus = "failed"
	CheckAborted     CheckStatus = "aborted"
	CheckRefused     CheckStatus = "refused"
	CheckCanceled    CheckStatus = "canceled"
	CheckTimedOut    CheckStatus = "timeout"
	CheckBlocked     CheckStatus = "blocked"
	CheckUnknown     CheckStatus = "unknown"
)

// errToolAborted 表示用户在 Critic 只读工具审批中选择"拒绝并停止"。
var errToolAborted = errors.New("用户拒绝并停止")

// errBudgetExceeded 表示在发起下一次 Judge/Critic 模型调用前已触发任务成本预算上限。
var errBudgetExceeded = errors.New("已达成本预算上限")

// CheckRetryPolicy 明确定义程序化 check 在运行途中中断后是否允许自动重跑（V113.2）。
type CheckRetryPolicy string

const (
	// CheckRetryAuto 表示未显式声明：仅严格匹配已知可重复的测试/编译/lint 命令才自动重跑，
	// 其余任意脚本默认视为 manual-confirm，绝不静默重复可能具有外部副作用的命令。
	CheckRetryAuto CheckRetryPolicy = ""
	// CheckRetryRepeatable 表示命令已确认为幂等/可重复执行，中断恢复后可自动重跑。
	CheckRetryRepeatable CheckRetryPolicy = "repeatable"
	// CheckRetryManualConfirm 表示命令可能存在副作用或结果不确定，中断恢复前需显式确认。
	CheckRetryManualConfirm CheckRetryPolicy = "manual-confirm"
)

// ParseCheckRetryPolicy 解析并校验 check 重试策略参数。
func ParseCheckRetryPolicy(s string) (CheckRetryPolicy, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return CheckRetryAuto, nil
	case string(CheckRetryRepeatable):
		return CheckRetryRepeatable, nil
	case string(CheckRetryManualConfirm), "manual", "manual_confirm":
		return CheckRetryManualConfirm, nil
	default:
		return "", fmt.Errorf("未知 check 重试策略 %q（支持 repeatable / manual-confirm）", s)
	}
}

// EffectiveCheckRetryPolicy 返回 CheckSpec 生效的重试策略。
func EffectiveCheckRetryPolicy(spec CheckSpec) CheckRetryPolicy {
	switch strings.ToLower(strings.TrimSpace(string(spec.RetryPolicy))) {
	case string(CheckRetryRepeatable):
		return CheckRetryRepeatable
	case string(CheckRetryManualConfirm), "manual", "manual_confirm":
		return CheckRetryManualConfirm
	default:
		if isKnownRepeatableCheckCommand(spec.Command) {
			return CheckRetryRepeatable
		}
		return CheckRetryManualConfirm
	}
}

// isKnownRepeatableCheckCommand 仅对单一（非复合）且命中严格白名单的测试/构建/lint 命令返回 true。
func isKnownRepeatableCheckCommand(cmd string) bool {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return false
	}
	for _, meta := range []string{"&&", "||", ";", "|", ">", "<", "`", "$(", "\n", "\r"} {
		if strings.Contains(c, meta) {
			return false
		}
	}
	fields := strings.Fields(c)
	if len(fields) == 0 {
		return false
	}
	bin := strings.ToLower(fields[0])
	arg1 := ""
	if len(fields) > 1 {
		arg1 = strings.ToLower(fields[1])
	}
	arg2 := ""
	if len(fields) > 2 {
		arg2 = strings.ToLower(fields[2])
	}
	switch bin {
	case "go":
		return arg1 == "test" || arg1 == "vet" || arg1 == "build"
	case "pytest", "golangci-lint", "eslint", "mypy", "tsc", "ctest":
		return true
	case "python", "python3", "py":
		return arg1 == "-m" && (arg2 == "pytest" || arg2 == "unittest")
	case "cargo":
		return arg1 == "test" || arg1 == "check" || arg1 == "clippy" || arg1 == "build"
	case "npm":
		return arg1 == "test" || (arg1 == "run" && (arg2 == "test" || arg2 == "lint" || arg2 == "typecheck"))
	case "pnpm", "yarn":
		return arg1 == "test"
	case "dotnet":
		return arg1 == "test" || arg1 == "build"
	case "mvn", "gradle":
		return arg1 == "test"
	case "ruff":
		return arg1 == "check"
	default:
		return false
	}
}

// CheckSpec 是用户批准的程序化验证命令规格。
type CheckSpec struct {
	Command     string           `json:"command"`
	CWD         string           `json:"cwd,omitempty"`
	Timeout     time.Duration    `json:"timeout,omitempty"`
	RetryPolicy CheckRetryPolicy `json:"retry_policy,omitempty"`
}

// CheckResult 是单次程序化 check 的结构化执行结果，严格绑定真实工作区指纹、命令、CWD、退出码、日志引用与起止时间。
type CheckResult struct {
	Command                     string      `json:"command"`
	CWD                         string      `json:"cwd,omitempty"`
	ExitCode                    int         `json:"exit_code"`
	Passed                      bool        `json:"passed"`
	Executed                    bool        `json:"executed"`
	Status                      CheckStatus `json:"status,omitempty"`
	Stop                        bool        `json:"stop,omitempty"`
	Canceled                    bool        `json:"canceled,omitempty"`
	TimedOut                    bool        `json:"timed_out,omitempty"`
	Output                      string      `json:"output,omitempty"`
	CodeVersion                 string      `json:"code_version,omitempty"`
	WorkspaceFingerprint        string      `json:"workspace_fingerprint,omitempty"`
	BeforeFingerprint           string      `json:"before_fingerprint,omitempty"`
	AfterFingerprint            string      `json:"after_fingerprint,omitempty"`
	WorkspaceChangedDuringCheck bool        `json:"workspace_changed_during_check,omitempty"`
	WorkspaceUnknown            bool        `json:"workspace_unknown,omitempty"`
	LogRef                      string      `json:"log_ref,omitempty"`
	StartedAt                   time.Time   `json:"started_at,omitempty"`
	FinishedAt                  time.Time   `json:"finished_at,omitempty"`
	Err                         string      `json:"err,omitempty"`
}

// CheckRunner 执行一条程序化验证命令；生产路径通过统一 ToolRunner(Bash) 经过完整权限检查。
type CheckRunner func(ctx context.Context, spec CheckSpec) CheckResult

func firstNonEmptyText(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// normalizeCheckResult 补齐自定义 CheckRunner 省略的结构化字段，保证未执行状态绝不伪装为通过或退出码 0。
func normalizeCheckResult(res CheckResult, ctxErr error) CheckResult {
	if res.Status == CheckStatusUnset {
		switch {
		case res.Stop:
			res.Status = CheckAborted
		case res.Canceled || errors.Is(ctxErr, context.Canceled):
			res.Status = CheckCanceled
		case res.TimedOut || errors.Is(ctxErr, context.DeadlineExceeded):
			res.Status = CheckTimedOut
		case res.Passed:
			res.Status = CheckPassed
		default:
			res.Status = CheckFailed
		}
	}
	switch res.Status {
	case CheckPassed:
		res.Passed = true
		res.Executed = true
	case CheckFailed:
		res.Passed = false
		res.Executed = true
	case CheckAborted:
		res.Stop = true
		res.Passed = false
		res.Executed = false
		if res.ExitCode == 0 {
			res.ExitCode = -1
		}
	case CheckCanceled:
		res.Canceled = true
		res.Passed = false
		res.Executed = false
		if res.ExitCode == 0 {
			res.ExitCode = -1
		}
	case CheckTimedOut:
		res.TimedOut = true
		res.Passed = false
		res.Executed = false
		if res.ExitCode == 0 {
			res.ExitCode = -1
		}
	case CheckRefused, CheckBlocked, CheckUnknown:
		res.Passed = false
		res.Executed = false
		if res.ExitCode == 0 {
			res.ExitCode = -1
		}
	}
	return res
}

// ToolCheckRunner 通过统一 ToolRunner 执行 Bash 验证命令，不绕过 perm.Gate / policy.Hook，
// 并完整保留实际退出码、实际工作目录、是否执行、用户拒停/拒绝、取消、超时与权限阻塞语义。
func ToolCheckRunner(tools ToolRunner) CheckRunner {
	return func(ctx context.Context, spec CheckSpec) CheckResult {
		res := CheckResult{Command: spec.Command, CWD: spec.CWD, ExitCode: -1}
		if tools == nil {
			res.Status = CheckBlocked
			res.Err = "未配置工具执行器"
			return res
		}
		if strings.TrimSpace(spec.Command) == "" {
			res.Status = CheckUnknown
			res.Err = "验证命令为空"
			return res
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			res.Status = CheckCanceled
			res.Canceled = true
			res.Err = "验证已取消"
			return res
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			res.Status = CheckTimedOut
			res.TimedOut = true
			res.Err = "验证已超时"
			return res
		}
		runCtx := ctx
		var cancel context.CancelFunc
		if spec.Timeout > 0 {
			runCtx, cancel = context.WithTimeout(ctx, spec.Timeout)
			defer cancel()
		}
		args, _ := json.Marshal(map[string]string{"command": spec.Command})
		out, ok := tools.Exec(runCtx, "Bash", args)
		if !ok {
			res.Status = CheckBlocked
			res.Err = "Bash 工具未注册"
			return res
		}
		res.Output = out.Content
		if strings.TrimSpace(out.CWD) != "" {
			res.CWD = out.CWD
		}

		switch {
		case out.Stop || out.Status == ToolStatusAborted:
			res.Status = CheckAborted
			res.Stop = true
			res.Executed = false
			res.ExitCode = -1
			res.Passed = false
			res.Err = firstNonEmptyText(summarizeValidationOutput(out.Content, true), "用户拒绝并停止")
			return res
		case out.Status == ToolStatusRefused:
			res.Status = CheckRefused
			res.Executed = false
			res.ExitCode = -1
			res.Passed = false
			res.Err = firstNonEmptyText(summarizeValidationOutput(out.Content, true), "用户拒绝执行验证命令")
			return res
		case out.Status == ToolStatusCanceled || errors.Is(ctx.Err(), context.Canceled):
			res.Status = CheckCanceled
			res.Canceled = true
			res.Executed = false
			res.ExitCode = -1
			res.Passed = false
			res.Err = firstNonEmptyText(summarizeValidationOutput(out.Content, true), "验证已取消")
			return res
		case out.Status == ToolStatusTimedOut || errors.Is(runCtx.Err(), context.DeadlineExceeded):
			res.Status = CheckTimedOut
			res.TimedOut = true
			res.Executed = false
			res.ExitCode = -1
			res.Passed = false
			res.Err = firstNonEmptyText(summarizeValidationOutput(out.Content, true), "验证命令超时")
			return res
		case out.Status == ToolStatusDenied:
			res.Status = CheckBlocked
			res.Executed = false
			res.ExitCode = -1
			res.Passed = false
			res.Err = firstNonEmptyText(summarizeValidationOutput(out.Content, true), "权限不允许执行验证命令")
			return res
		case out.Status == ToolStatusStartFailed:
			res.Status = CheckBlocked
			res.Executed = false
			res.ExitCode = -1
			res.Passed = false
			res.Err = firstNonEmptyText(summarizeValidationOutput(out.Content, true), "验证命令无法启动")
			return res
		case out.IsError:
			res.Status = CheckFailed
			res.Executed = true
			res.Passed = false
			if out.HasExitCode {
				res.ExitCode = out.ExitCode
			} else if out.ExitCode != 0 {
				res.ExitCode = out.ExitCode
			} else {
				res.ExitCode = 1
			}
			res.Err = summarizeValidationOutput(out.Content, true)
			return res
		default:
			res.Status = CheckPassed
			res.Executed = true
			res.Passed = true
			res.ExitCode = 0
			return res
		}
	}
}

// LoopReviewRecord 是可持久化和回放的审稿历史记录（阶段四第 4 条）。
type LoopReviewRecord struct {
	Round            int          `json:"round"`
	CandidateVersion string       `json:"candidate_version,omitempty"`
	Verdict          string       `json:"verdict"`
	VerifyStatus     VerifyStatus `json:"verify_status"`
	Verified         bool         `json:"verified"`
	Summary          string       `json:"summary,omitempty"`
	Issues           []string     `json:"issues,omitempty"`
	Optional         []string     `json:"optional,omitempty"`
	Criteria         []string     `json:"criteria,omitempty"`
	VerifyKind       string       `json:"verify_kind,omitempty"` // "programmatic+review" | "review-only" | "programmatic"
	CheckPassed      *bool        `json:"check_passed,omitempty"`
	CheckCodeVersion string       `json:"check_code_version,omitempty"`
	RecordedAt       time.Time    `json:"recorded_at"`
}

// ReviewHistory 返回本会话已记录的全部审稿历史（供回放与持久化）。
func (s *Session) ReviewHistory() []LoopReviewRecord {
	if s == nil || len(s.reviewHistory) == 0 {
		return nil
	}
	out := make([]LoopReviewRecord, len(s.reviewHistory))
	copy(out, s.reviewHistory)
	return out
}

// RestoreReviewHistory 在恢复检查点时还原历史审稿记录。
func (s *Session) RestoreReviewHistory(recs []LoopReviewRecord) {
	if s == nil {
		return
	}
	s.reviewHistory = make([]LoopReviewRecord, len(recs))
	copy(s.reviewHistory, recs)
}

func (s *Session) appendReviewRecord(rec LoopReviewRecord) {
	if rec.RecordedAt.IsZero() {
		rec.RecordedAt = now()
	}
	s.reviewHistory = append(s.reviewHistory, rec)
}

// classifyNonExecutedCheck 将未实际执行（或被拒停/拒绝/取消/超时/权限阻塞）的 check 结果
// 映射为外层迭代调度应传播的终止原因与验证状态。仅真实执行失败（CheckFailed）返回 stopLoop=false。
func classifyNonExecutedCheck(cr CheckResult, isLoopTimeout bool) (stopLoop bool, reason string, vs VerifyStatus, phase string, verdict string, summary string) {
	switch cr.Status {
	case CheckAborted:
		return true, "aborted", VerifyUnknown, "aborted", "ABORTED",
			firstNonEmptyText(cr.Err, "用户拒绝并停止验证，任务已中止")
	case CheckCanceled:
		return true, "canceled", VerifyUnknown, "canceled", "CANCELED",
			"验证途中已取消，保留当前已完成版本（未验证）"
	case CheckTimedOut:
		r := "check-timeout"
		if isLoopTimeout {
			r = "loop-timeout"
		}
		return true, r, VerifyUnknown, "timeout", "UNKNOWN",
			firstNonEmptyText(cr.Err, "程序化验证命令超时，任务已停止（未验证）")
	case CheckRefused:
		return true, "completed", VerifyUnknown, "unknown", "UNKNOWN",
			fmt.Sprintf("用户拒绝执行验证命令 `%s`（未执行，未冒充通过或失败）", cr.Command)
	case CheckBlocked:
		return true, "blocked", VerifyBlocked, "blocked", "BLOCKED",
			fmt.Sprintf("程序化验证命令 `%s` 无法执行：%s", cr.Command, firstNonEmptyText(cr.Err, "权限不允许或无法启动"))
	case CheckUnknown:
		return true, "completed", VerifyUnknown, "unknown", "UNKNOWN",
			fmt.Sprintf("程序化验证命令 `%s` 未能执行：%s", cr.Command, firstNonEmptyText(cr.Err, "验证配置无效"))
	default:
		if cr.Stop {
			return true, "aborted", VerifyUnknown, "aborted", "ABORTED",
				firstNonEmptyText(cr.Err, "用户拒绝并停止验证，任务已中止")
		}
		if cr.Canceled {
			return true, "canceled", VerifyUnknown, "canceled", "CANCELED",
				"验证途中已取消，保留当前已完成版本（未验证）"
		}
		if cr.TimedOut {
			r := "check-timeout"
			if isLoopTimeout {
				r = "loop-timeout"
			}
			return true, r, VerifyUnknown, "timeout", "UNKNOWN",
				firstNonEmptyText(cr.Err, "程序化验证命令超时，任务已停止（未验证）")
		}
		return false, "", VerifyFail, "revise", "FAIL", ""
	}
}

// runProgrammaticCheck 执行一次程序化验证，绑定真实工作区指纹、命令、实际 cwd、退出码、日志引用与起止时间；
// 校验前先同步工作区以捕获外部变更；校验后再次同步：
//   - 若工作区状态无法确认（Unknown），标 CheckUnknown 并拒绝宣称 PASS；
//   - 若校验期间工作区相关文件发生变化（前后版本不一致），标 CheckUnknown 且将本次结果绑定到旧版本（自动 STALE），
//     绝不宣称测试验证的是最终版本；
//   - 仅当命令实际执行过时才写入 EvidenceLedger.Validations，避免把拒停/拒绝/取消/超时/阻塞冒充为测试结果。
func (s *Session) runProgrammaticCheck(ctx context.Context, spec CheckSpec, runner CheckRunner) CheckResult {
	if runner == nil {
		runner = ToolCheckRunner(s.cfg.Tools)
	}
	root := s.Ledger().WorkspaceRoot()
	if root == "" {
		root = strings.TrimSpace(s.cfg.WorkspaceRoot)
		if root == "" {
			root = strings.TrimSpace(spec.CWD)
		}
		if root != "" {
			s.Ledger().BindWorkspace(root)
		}
	}
	if root != "" {
		_ = s.Ledger().SyncWorkspace(s.turn, "pre-check")
	}
	beforeSnap := s.Ledger().Snapshot()
	beforeVer := beforeSnap.Checkpoint.CandidateVersion
	beforeFP := beforeSnap.Checkpoint.WorkspaceFingerprint
	beforeUnknown := beforeSnap.Checkpoint.WorkspaceUnknown

	startedAt := now()
	res := normalizeCheckResult(runner(ctx, spec), ctx.Err())
	finishedAt := now()
	if res.StartedAt.IsZero() {
		res.StartedAt = startedAt
	}
	if res.FinishedAt.IsZero() {
		res.FinishedAt = finishedAt
	}
	if strings.TrimSpace(res.CWD) == "" && root != "" {
		res.CWD = root
	}

	var afterDiff WorkspaceDiff
	if root != "" {
		afterDiff = s.Ledger().SyncWorkspace(s.turn, "post-check")
	}
	afterSnap := s.Ledger().Snapshot()
	afterVer := afterSnap.Checkpoint.CandidateVersion
	afterFP := afterSnap.Checkpoint.WorkspaceFingerprint
	afterUnknown := afterSnap.Checkpoint.WorkspaceUnknown

	res.BeforeFingerprint = beforeFP
	res.AfterFingerprint = afterFP
	res.WorkspaceFingerprint = afterFP
	res.CodeVersion = afterVer

	if !res.Executed {
		return res
	}

	// 工作区状态未知：无法证明验证针对的是可控/未变代码，不得宣称 PASS。
	if beforeUnknown || afterUnknown || afterDiff.Unknown {
		res.WorkspaceUnknown = true
		res.Passed = false
		res.Status = CheckUnknown
		why := firstNonEmptyText(afterDiff.Why, afterSnap.Checkpoint.WorkspaceUnknownWhy, beforeSnap.Checkpoint.WorkspaceUnknownWhy)
		res.Err = "无法确认工作区是否发生变化，验证状态为 UNKNOWN，需要重新验证"
		if why != "" {
			res.Err += "（" + why + "）"
		}
		ve := s.Ledger().RecordValidation(ValidationEvidence{
			Command:              clampInline(spec.Command, 160),
			CWD:                  res.CWD,
			ExitCode:             res.ExitCode,
			Passed:               false,
			ExplicitCheck:        true,
			Summary:              res.Err,
			CodeVersion:          afterVer,
			WorkspaceFingerprint: "",
			Turn:                 s.turn,
			StartedAt:            res.StartedAt,
			FinishedAt:           res.FinishedAt,
			RecordedAt:           finishedAt,
		}, res.Output)
		res.LogRef = ve.LogRef
		return res
	}

	// 校验前后工作区版本不一致（校验期间发生文件修改/外部变动）：
	// 将本次结果绑定到校验前版本（使其自动 STALE），并拒绝宣称测试验证了最终版本。
	if (beforeFP != "" && afterFP != "" && beforeFP != afterFP) || (beforeVer != "" && afterVer != "" && beforeVer != afterVer) {
		res.WorkspaceChangedDuringCheck = true
		res.Passed = false
		res.Status = CheckUnknown
		res.Err = "校验前后工作区版本不一致（校验期间发生相关文件变更），不能宣称测试验证的是最终版本，请重新验证"
		ve := s.Ledger().RecordValidation(ValidationEvidence{
			Command:              clampInline(spec.Command, 160),
			CWD:                  res.CWD,
			ExitCode:             res.ExitCode,
			Passed:               res.ExitCode == 0,
			ExplicitCheck:        true,
			Summary:              summarizeValidationOutput(res.Output, res.ExitCode != 0) + "（校验期间工作区变化，已失效）",
			CodeVersion:          beforeVer,
			WorkspaceFingerprint: beforeFP,
			Turn:                 s.turn,
			StartedAt:            res.StartedAt,
			FinishedAt:           res.FinishedAt,
			RecordedAt:           finishedAt,
		}, res.Output)
		res.LogRef = ve.LogRef
		return res
	}

	ve := s.Ledger().RecordValidation(ValidationEvidence{
		Command:              clampInline(spec.Command, 160),
		CWD:                  res.CWD,
		ExitCode:             res.ExitCode,
		Passed:               res.Passed,
		ExplicitCheck:        true,
		Summary:              summarizeValidationOutput(res.Output, !res.Passed),
		CodeVersion:          afterVer,
		WorkspaceFingerprint: afterFP,
		Turn:                 s.turn,
		StartedAt:            res.StartedAt,
		FinishedAt:           res.FinishedAt,
		RecordedAt:           finishedAt,
	}, res.Output)
	res.LogRef = ve.LogRef
	return res
}

// callCriticWithOptionalTools 当配置了受限只读 CriticTools 时，允许 Judge 最多 4 轮
// 调用只读工具（如 Read/Glob/Grep）核查真实代码，再给出 <loop_review>；
// 未配置 CriticTools 时退回零工具单轮 callCritic。
func (s *Session) callCriticWithOptionalTools(ctx context.Context, req ModelRequest, criticTools ToolRunner) (ChatResult, error) {
	if criticTools == nil {
		return s.callCritic(ctx, req)
	}
	specs := criticTools.SpecsReadOnly()
	if len(specs) == 0 {
		specs = criticTools.Specs()
	}
	// 仅暴露只读工具声明给 Judge，防御性过滤一切写/执行工具。
	var roSpecs []ToolSpec
	for _, sp := range specs {
		switch sp.Name {
		case "Read", "Glob", "Grep":
			roSpecs = append(roSpecs, sp)
		}
	}
	if len(roSpecs) == 0 {
		return s.callCritic(ctx, req)
	}

	msgs := append([]Message(nil), req.Messages...)
	var totalUsage Usage
	const maxJudgeSteps = 4
	for step := 0; step < maxJudgeSteps; step++ {
		if err := ctx.Err(); err != nil {
			return ChatResult{Usage: totalUsage}, err
		}
		if s.cost != nil && s.cost.Exceeded() {
			return ChatResult{Usage: totalUsage}, errBudgetExceeded
		}
		stepReq := req
		stepReq.Messages = msgs
		stepReq.Tools = roSpecs
		cRes, err := s.callCritic(ctx, stepReq)
		totalUsage.InputTokens += cRes.Usage.InputTokens
		totalUsage.OutputTokens += cRes.Usage.OutputTokens
		totalUsage.CacheReadTokens += cRes.Usage.CacheReadTokens
		totalUsage.CacheWriteTokens += cRes.Usage.CacheWriteTokens
		if err != nil {
			cRes.Usage = totalUsage
			return cRes, err
		}
		if len(cRes.ToolCalls) == 0 {
			cRes.Usage = totalUsage
			return cRes, nil
		}
		msgs = append(msgs, Message{
			Role:      RoleAssistant,
			Text:      cRes.Text,
			ToolCalls: cRes.ToolCalls,
			Meta:      Meta{Timestamp: now()},
		})
		for _, tc := range cRes.ToolCalls {
			if err := ctx.Err(); err != nil {
				return ChatResult{Usage: totalUsage}, err
			}
			if tc.Name != "Read" && tc.Name != "Glob" && tc.Name != "Grep" {
				msgs = append(msgs, Message{
					Role: RoleTool,
					ToolResult: &ToolResult{
						CallID:  tc.ID,
						Content: "权限拒绝：Judge 仅允许使用只读工具（Read/Glob/Grep）",
						IsError: true,
					},
				})
				continue
			}
			out, ok := criticTools.Exec(ctx, tc.Name, tc.Args)
			if !ok {
				out = ToolOutcome{Content: "unknown tool: " + tc.Name, IsError: true}
			}
			if out.Stop || out.Status == ToolStatusAborted {
				return ChatResult{Usage: totalUsage}, errToolAborted
			}
			msgs = append(msgs, Message{
				Role: RoleTool,
				ToolResult: &ToolResult{
					CallID:  tc.ID,
					Content: out.Content,
					IsError: out.IsError,
				},
			})
		}
	}
	// 最后一轮不带工具，强制 Judge 收敛输出 <loop_review>
	if s.cost != nil && s.cost.Exceeded() {
		return ChatResult{Usage: totalUsage}, errBudgetExceeded
	}
	finalReq := req
	finalReq.Messages = msgs
	finalReq.Tools = nil
	finalRes, err := s.callCritic(ctx, finalReq)
	totalUsage.InputTokens += finalRes.Usage.InputTokens
	totalUsage.OutputTokens += finalRes.Usage.OutputTokens
	totalUsage.CacheReadTokens += finalRes.Usage.CacheReadTokens
	totalUsage.CacheWriteTokens += finalRes.Usage.CacheWriteTokens
	finalRes.Usage = totalUsage
	return finalRes, err
}

// buildComparisonSection 构造第 2 轮起给 Judge 的对比审稿段落（上一版 vs 当前版）。
func buildComparisonSection(prevDraft, curDraft string) string {
	p := strings.TrimSpace(prevDraft)
	c := strings.TrimSpace(curDraft)
	if p == "" || p == c {
		return ""
	}
	return fmt.Sprintf("## 上一版候选（用于对比审稿，确认本轮是否真实改善且未引入退化）\n%s\n\n",
		clampUTF8Bytes(p, 2000))
}
