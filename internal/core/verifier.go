package core

// 本文件实现程序化 check 验证器、审稿历史回放与受限只读工具 Critic 扩展（阶段四，plan §5.3）。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// CheckSpec 是用户批准的程序化验证命令规格。
type CheckSpec struct {
	Command string        `json:"command"`
	CWD     string        `json:"cwd,omitempty"`
	Timeout time.Duration `json:"timeout,omitempty"`
}

// CheckResult 是单次程序化 check 的执行结果，严格绑定当前代码版本指纹。
type CheckResult struct {
	Command     string `json:"command"`
	CWD         string `json:"cwd,omitempty"`
	ExitCode    int    `json:"exit_code"`
	Passed      bool   `json:"passed"`
	Output      string `json:"output,omitempty"`
	CodeVersion string `json:"code_version,omitempty"`
	LogRef      string `json:"log_ref,omitempty"`
	Err         string `json:"err,omitempty"`
}

// CheckRunner 执行一条程序化验证命令；生产路径通过统一 ToolRunner(Bash) 经过完整权限检查。
type CheckRunner func(ctx context.Context, spec CheckSpec) CheckResult

// ToolCheckRunner 通过统一 ToolRunner 执行 Bash 验证命令，不绕过 perm.Gate / policy.Hook。
func ToolCheckRunner(tools ToolRunner) CheckRunner {
	return func(ctx context.Context, spec CheckSpec) CheckResult {
		res := CheckResult{Command: spec.Command, CWD: spec.CWD}
		if tools == nil {
			res.ExitCode = 1
			res.Err = "未配置工具执行器"
			return res
		}
		if strings.TrimSpace(spec.Command) == "" {
			res.ExitCode = 1
			res.Err = "验证命令为空"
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
			res.ExitCode = 1
			res.Err = "Bash 工具未注册"
			return res
		}
		res.Output = out.Content
		if out.IsError {
			res.ExitCode = 1
			res.Passed = false
			res.Err = summarizeValidationOutput(out.Content, true)
			return res
		}
		res.ExitCode = 0
		res.Passed = true
		return res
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

// runProgrammaticCheck 执行一次程序化验证，将结果绑定当前代码版本指纹并写入 EvidenceLedger。
func (s *Session) runProgrammaticCheck(ctx context.Context, spec CheckSpec, runner CheckRunner) CheckResult {
	if runner == nil {
		runner = ToolCheckRunner(s.cfg.Tools)
	}
	res := runner(ctx, spec)
	snap := s.Ledger().Snapshot()
	res.CodeVersion = snap.Checkpoint.CandidateVersion
	args, _ := json.Marshal(map[string]string{"command": spec.Command})
	s.Ledger().RecordTool(s.turn, ToolCall{
		ID:   fmt.Sprintf("check_%d", s.turn),
		Name: "Bash",
		Args: args,
	}, ToolOutcome{
		Content: res.Output,
		IsError: !res.Passed,
		Summary: summarizeValidationOutput(res.Output, !res.Passed),
	})
	afterSnap := s.Ledger().Snapshot()
	if len(afterSnap.Validations) > 0 {
		res.LogRef = afterSnap.Validations[len(afterSnap.Validations)-1].LogRef
	}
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
