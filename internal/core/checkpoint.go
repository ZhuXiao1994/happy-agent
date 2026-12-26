package core

// 本文件实现阶段四的可恢复任务检查点（DurableCheckpoint）与 Goal/Loop 共用迭代调度引擎：
//   - 在等待模型、写文件、运行验证、审稿四个阶段边界原子持久化状态；
//   - 持久化目标、验收项、候选版本、工作区文件真实字节哈希、预算消耗、证据账本、审稿历史与停止原因；
//   - 恢复时校验工作区磁盘字节是否被外部修改，不丢预算与判据，不把未完成记作完成，不重复已完成的不可逆操作。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// TaskStage 精确标识可恢复任务中断/推进所处的阶段。
type TaskStage string

const (
	StageAwaitingModel TaskStage = "awaiting_model"
	StageWritingFiles  TaskStage = "writing_files"
	StageRunningCheck  TaskStage = "running_check"
	StageJudging       TaskStage = "judging"
	StageCompleted     TaskStage = "completed"
	StageInterrupted   TaskStage = "interrupted"
)

// DurableCheckpoint 是可落盘、可校验、可恢复的完整任务检查点。
type DurableCheckpoint struct {
	TaskID           string             `json:"task_id"`
	Profile          ExecutionProfile   `json:"profile"`
	UserPrompt       string             `json:"user_prompt"`
	Objective        string             `json:"objective,omitempty"`
	Acceptance       []string           `json:"acceptance,omitempty"`
	Check            *CheckSpec         `json:"check,omitempty"`
	Stage            TaskStage          `json:"stage"`
	Round            int                `json:"round"`
	MaxRounds        int                `json:"max_rounds"`
	StopReason       string             `json:"stop_reason,omitempty"`
	VerifyStatus     VerifyStatus       `json:"verify_status,omitempty"`
	BestCandidate    string             `json:"best_candidate,omitempty"`
	CandidateVersion string             `json:"candidate_version,omitempty"`
	VerifiedVersion  string             `json:"verified_version,omitempty"`
	WorkspaceHashes  map[string]string  `json:"workspace_hashes,omitempty"`
	CompletedOps     []string           `json:"completed_ops,omitempty"`
	BudgetUSD        float64            `json:"budget_usd,omitempty"`
	SpentUSD         float64            `json:"spent_usd,omitempty"`
	TokensIn         int                `json:"tokens_in"`
	TokensOut        int                `json:"tokens_out"`
	Evidence         EvidenceSnapshot   `json:"evidence"`
	Reviews          []LoopReviewRecord `json:"reviews,omitempty"`
	UpdatedAt        time.Time          `json:"updated_at"`
}

// WorkspaceDriftError 在恢复检查点发现工作区文件字节与检查点不一致时返回。
type WorkspaceDriftError struct {
	Changed []string
	Missing []string
}

func (e *WorkspaceDriftError) Error() string {
	return fmt.Sprintf("工作区文件与检查点不一致（已修改=%v，已缺失=%v），请核对或重新验证", e.Changed, e.Missing)
}

// SaveCheckpoint 原子写入检查点（先写临时文件再重命名，避免中断写坏 JSON）。
func SaveCheckpoint(path string, cp DurableCheckpoint) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadCheckpoint 从磁盘读取任务检查点。
func LoadCheckpoint(path string) (DurableCheckpoint, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return DurableCheckpoint{}, err
	}
	var cp DurableCheckpoint
	if err := json.Unmarshal(raw, &cp); err != nil {
		return DurableCheckpoint{}, fmt.Errorf("解析检查点失败: %w", err)
	}
	return cp, nil
}

// ComputeWorkspaceHashes 对工作区中指定相对路径列表计算真实磁盘字节 SHA-256 指纹。
func ComputeWorkspaceHashes(root string, relPaths []string) (map[string]string, error) {
	hashes := make(map[string]string, len(relPaths))
	if root == "" || len(relPaths) == 0 {
		return hashes, nil
	}
	seen := map[string]bool{}
	for _, rel := range relPaths {
		rel = filepath.ToSlash(strings.TrimSpace(rel))
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		full := rel
		if !filepath.IsAbs(rel) {
			full = filepath.Join(root, filepath.FromSlash(rel))
		}
		data, err := os.ReadFile(full)
		if err != nil {
			if os.IsNotExist(err) {
				hashes[rel] = "MISSING"
				continue
			}
			return nil, err
		}
		sum := sha256.Sum256(data)
		hashes[rel] = hex.EncodeToString(sum[:])
	}
	return hashes, nil
}

// VerifyWorkspaceHashes 校验当前磁盘字节是否与检查点记录的哈希完全一致。
func VerifyWorkspaceHashes(root string, expected map[string]string) error {
	if root == "" || len(expected) == 0 {
		return nil
	}
	keys := make([]string, 0, len(expected))
	for k := range expected {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var changed, missing []string
	for _, rel := range keys {
		want := expected[rel]
		full := rel
		if !filepath.IsAbs(rel) {
			full = filepath.Join(root, filepath.FromSlash(rel))
		}
		data, err := os.ReadFile(full)
		if err != nil {
			if os.IsNotExist(err) {
				if want != "MISSING" {
					missing = append(missing, rel)
				}
				continue
			}
			return err
		}
		if want == "MISSING" {
			changed = append(changed, rel)
			continue
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != want {
			changed = append(changed, rel)
		}
	}
	if len(changed) > 0 || len(missing) > 0 {
		return &WorkspaceDriftError{Changed: changed, Missing: missing}
	}
	return nil
}

// ResumableTaskConfig 是 Goal/Loop 共用的可恢复迭代任务配置（阶段四）。
type ResumableTaskConfig struct {
	TaskID              string
	Profile             ExecutionProfile
	UserPrompt          string
	Objective           string
	Acceptance          []string
	Check               *CheckSpec
	CheckRunner         CheckRunner
	CriticTools         ToolRunner
	MaxRounds           int
	MaxDuration         time.Duration
	WorkspaceRoot       string
	TrackedFiles        []string           // 需要做磁盘字节指纹校验的文件列表（自动合并账本中改过的文件）
	CheckpointPath      string             // 非空时每个阶段边界自动原子落盘
	ResumeFrom          *DurableCheckpoint // 非空时从检查点恢复续跑
	AllowWorkspaceDrift bool               // false 时发现工作区被外部修改立即拒绝静默继续
	// OnStagePersist 可选测试/诊断钩子：每次检查点落盘后触发（便于确定性测试四阶段中断）。
	OnStagePersist func(stage TaskStage, cp DurableCheckpoint)
}

// RunResumableTask 以统一迭代调度引擎执行或恢复任务，覆盖 awaiting_model / writing_files /
// running_check / judging 四个阶段的可中断与安全恢复。
func (s *Session) RunResumableTask(ctx context.Context, cfg ResumableTaskConfig) (TurnResult, DurableCheckpoint, error) {
	cp := DurableCheckpoint{
		TaskID:     cfg.TaskID,
		Profile:    cfg.Profile,
		UserPrompt: cfg.UserPrompt,
		Objective:  cfg.Objective,
		Acceptance: append([]string(nil), cfg.Acceptance...),
		Check:      cfg.Check,
		Stage:      StageAwaitingModel,
		Round:      1,
		MaxRounds:  NormalizeLoopRounds(cfg.MaxRounds),
	}
	if cp.TaskID == "" {
		cp.TaskID = s.cfg.SessionID
	}

	completedSet := map[string]bool{}
	resuming := cfg.ResumeFrom != nil
	if resuming {
		cp = *cfg.ResumeFrom
		if cfg.Check != nil && cp.Check == nil {
			cp.Check = cfg.Check
		}
		if cp.MaxRounds <= 0 {
			cp.MaxRounds = NormalizeLoopRounds(cfg.MaxRounds)
		}
		for _, op := range cp.CompletedOps {
			completedSet[op] = true
		}
		// 恢复前必须校验工作区真实字节是否发生外部漂移
		if !cfg.AllowWorkspaceDrift {
			if err := VerifyWorkspaceHashes(cfg.WorkspaceRoot, cp.WorkspaceHashes); err != nil {
				return newTurnResult("error", 0, cp.TokensIn, cp.TokensOut), cp, err
			}
		}
		// 恢复预算与历史消耗，绝不因重启重置预算上限
		if s.cost != nil {
			if cp.BudgetUSD > 0 && s.cost.Budget <= 0 {
				s.cost.Budget = cp.BudgetUSD
			}
			s.cost.RestoreSpent(cp.SpentUSD, 0, 0)
		}
		// 恢复任务规格、证据账本与审稿历史
		if raw, err := json.Marshal(cp.Evidence); err == nil {
			if restoredLedger, err := UnmarshalEvidenceLedger(raw); err == nil {
				s.ledger = restoredLedger
			}
		}
		s.RestoreReviewHistory(cp.Reviews)
	}

	// 同步任务规格进证据账本
	s.Ledger().SetTaskSpec(TaskSpec{
		OriginalPrompt: cp.UserPrompt,
		Acceptance:     cp.Acceptance,
	})
	if cp.Objective != "" {
		s.Ledger().AddAcceptance(cp.Objective)
	}

	// 已完成且已验证通过且工作区无漂移：幂等返回，不重复不可逆操作
	if resuming && cp.Stage == StageCompleted && cp.VerifyStatus == VerifyPass {
		r := newTurnResult("completed", cp.Round, cp.TokensIn, cp.TokensOut)
		r.VerifyStatus = VerifyPass
		r.Final = cp.BestCandidate
		return r, cp, nil
	}

	collectFiles := func() []string {
		out := append([]string(nil), cfg.TrackedFiles...)
		for _, f := range s.Ledger().Snapshot().Files {
			if f.Action == "edit" || f.Action == "write" {
				out = append(out, f.Path)
			}
		}
		return out
	}

	persist := func(stage TaskStage, stopReason string, vs VerifyStatus) error {
		cp.Stage = stage
		cp.StopReason = stopReason
		cp.VerifyStatus = vs
		cp.Evidence = s.Ledger().Snapshot()
		cp.CandidateVersion = cp.Evidence.Checkpoint.CandidateVersion
		cp.Reviews = s.ReviewHistory()
		if s.cost != nil {
			cp.BudgetUSD = s.cost.Budget
			cp.SpentUSD = s.cost.Cost()
		}
		if hashes, err := ComputeWorkspaceHashes(cfg.WorkspaceRoot, collectFiles()); err == nil {
			cp.WorkspaceHashes = hashes
		}
		cp.UpdatedAt = now()
		if err := SaveCheckpoint(cfg.CheckpointPath, cp); err != nil {
			return err
		}
		if cfg.OnStagePersist != nil {
			cfg.OnStagePersist(stage, cp)
		}
		return nil
	}

	markOp := func(op string) {
		if !completedSet[op] {
			completedSet[op] = true
			cp.CompletedOps = append(cp.CompletedOps, op)
		}
	}

	maxDur := cfg.MaxDuration
	if maxDur <= 0 {
		maxDur = defaultLoopMaxDuration
	}
	taskCtx, cancelTask := context.WithDeadline(ctx, now().Add(maxDur))
	defer cancelTask()

	totalTurns := 0
	for round := cp.Round; round <= cp.MaxRounds; round++ {
		cp.Round = round
		if s.cost != nil && s.cost.Exceeded() {
			_ = persist(StageInterrupted, "budget-exceeded", VerifyUnknown)
			r := newTurnResult("budget-exceeded", totalTurns, cp.TokensIn, cp.TokensOut)
			r.VerifyStatus = VerifyUnknown
			r.Final = cp.BestCandidate
			return r, cp, nil
		}

		// 阶段 1 & 2：等待模型与写文件（若本轮写操作已在检查点中完成且从 check/judge 中断恢复，则跳过避免重复不可逆操作！）
		writeOpKey := fmt.Sprintf("round-%d:execute", round)
		if !completedSet[writeOpKey] {
			if err := persist(StageAwaitingModel, "", VerifyUnknown); err != nil {
				return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, err
			}
			prompt := cp.UserPrompt
			if round > 1 {
				prompt = fmt.Sprintf("继续第 %d/%d 轮修复并满足目标：%s", round, cp.MaxRounds, cp.Objective)
			}
			runRes := s.Run(taskCtx, prompt)
			cp.TokensIn += runRes.InputTokens
			cp.TokensOut += runRes.OutputTokens
			totalTurns += runRes.TurnsRun

			if runRes.Reason != "completed" {
				reason := runRes.Reason
				if ctx.Err() == nil && taskCtx.Err() == context.DeadlineExceeded {
					reason = "loop-timeout"
				}
				_ = persist(StageInterrupted, reason, VerifyUnknown)
				r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				r.Err = runRes.Err
				return r, cp, nil
			}
			cp.BestCandidate = runRes.Final
			markOp(writeOpKey)
			if err := persist(StageWritingFiles, "", VerifyUnknown); err != nil {
				return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, err
			}
		}

		// 阶段 3：程序化 check（VerifierCheck / VerifierCheckJudge）
		needCheck := (cp.Profile.Verifier == VerifierCheck || cp.Profile.Verifier == VerifierCheckJudge) &&
			cp.Check != nil && strings.TrimSpace(cp.Check.Command) != ""
		var checkRes *CheckResult
		if needCheck {
			if err := persist(StageRunningCheck, "", VerifyUnknown); err != nil {
				return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, err
			}
			if err := taskCtx.Err(); err != nil {
				reason := "canceled"
				if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
					reason = "loop-timeout"
				}
				_ = persist(StageInterrupted, reason, VerifyUnknown)
				r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			cr := s.runProgrammaticCheck(taskCtx, *cp.Check, cfg.CheckRunner)
			checkRes = &cr
			if !cr.Passed {
				isTaskTimeout := ctx.Err() == nil && errors.Is(taskCtx.Err(), context.DeadlineExceeded)
				if stopLoop, reason, vs, _, verdict, summary := classifyNonExecutedCheck(cr, isTaskTimeout); stopLoop {
					s.appendReviewRecord(LoopReviewRecord{
						Round: round, CandidateVersion: cr.CodeVersion, Verdict: verdict,
						VerifyStatus: vs, Verified: false, Summary: summary,
						CheckPassed: nil, CheckCodeVersion: cr.CodeVersion,
					})
					st := StageInterrupted
					if reason == "completed" || reason == "blocked" {
						st = StageCompleted
					}
					_ = persist(st, reason, vs)
					r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = vs
					r.Final = cp.BestCandidate
					return r, cp, nil
				}
				p := false
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: cr.CodeVersion, Verdict: "FAIL",
					VerifyStatus: VerifyFail, Verified: false,
					Summary:     fmt.Sprintf("check 失败(exit=%d)", cr.ExitCode),
					CheckPassed: &p, CheckCodeVersion: cr.CodeVersion,
				})
				if round == cp.MaxRounds {
					_ = persist(StageCompleted, "max-turns", VerifyFail)
					r := newTurnResult("max-turns", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyFail
					r.Final = cp.BestCandidate
					return r, cp, nil
				}
				continue
			}
			cp.VerifiedVersion = cr.CodeVersion
		}

		// 阶段 4：独立 Judge 审稿（VerifierJudge / VerifierCheckJudge）
		needJudge := cp.Profile.Verifier == VerifierJudge || cp.Profile.Verifier == VerifierCheckJudge
		if needJudge {
			if s.cost != nil && s.cost.Exceeded() {
				_ = persist(StageInterrupted, "budget-exceeded", VerifyUnknown)
				r := newTurnResult("budget-exceeded", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			if err := persist(StageJudging, "", VerifyUnknown); err != nil {
				return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, err
			}
			if err := taskCtx.Err(); err != nil {
				reason := "canceled"
				if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
					reason = "loop-timeout"
				}
				_ = persist(StageInterrupted, reason, VerifyUnknown)
				r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			ev := s.Ledger().RenderCriticEvidence(4000)
			cReq := s.buildCriticRequest(cp.UserPrompt, cp.BestCandidate, ev, cp.Objective, round, cp.MaxRounds)
			cRes, cErr := s.callCriticWithOptionalTools(taskCtx, cReq, cfg.CriticTools)
			cp.TokensIn += cRes.Usage.InputTokens
			cp.TokensOut += cRes.Usage.OutputTokens
			if cErr != nil {
				reason := "completed"
				st := StageCompleted
				if errors.Is(cErr, errBudgetExceeded) {
					reason = "budget-exceeded"
					st = StageInterrupted
				} else if errors.Is(cErr, errToolAborted) {
					reason = "aborted"
					st = StageInterrupted
				} else if ctx.Err() != nil {
					reason = "canceled"
					st = StageInterrupted
				} else if taskCtx.Err() == context.DeadlineExceeded {
					reason = "loop-timeout"
					st = StageInterrupted
				}
				_ = persist(st, reason, VerifyUnknown)
				r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			rev := ParseLoopReview(cRes.Text)
			curVer := s.Ledger().Snapshot().Checkpoint.CandidateVersion
			if !rev.Parsed {
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "UNKNOWN", VerifyStatus: VerifyUnknown,
					Summary: "审稿输出无法解析",
				})
				_ = persist(StageCompleted, "completed", VerifyUnknown)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			if rev.Verdict == "BLOCKED" {
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "BLOCKED", VerifyStatus: VerifyBlocked,
					Summary: rev.Summary, Issues: rev.Issues,
				})
				_ = persist(StageCompleted, "blocked", VerifyBlocked)
				r := newTurnResult("blocked", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyBlocked
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			if rev.Verdict == "PASS" {
				_ = s.Ledger().SyncWorkspace(s.turn, "pre-pass")
				postSnap := s.Ledger().Snapshot()
				curVer = postSnap.Checkpoint.CandidateVersion
				curFP := postSnap.Checkpoint.WorkspaceFingerprint
				if postSnap.Checkpoint.WorkspaceUnknown {
					s.appendReviewRecord(LoopReviewRecord{
						Round: round, CandidateVersion: curVer, Verdict: "UNKNOWN", VerifyStatus: VerifyUnknown,
						Summary: "无法确认工作区是否变化（UNKNOWN），需重新验证",
					})
					_ = persist(StageCompleted, "completed", VerifyUnknown)
					r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyUnknown
					r.Final = cp.BestCandidate
					return r, cp, nil
				}
				if needCheck && (checkRes == nil || checkRes.CodeVersion != curVer ||
					(curFP != "" && checkRes.WorkspaceFingerprint != "" && checkRes.WorkspaceFingerprint != curFP)) {
					cr := s.runProgrammaticCheck(taskCtx, *cp.Check, cfg.CheckRunner)
					checkRes = &cr
					if !cr.Passed {
						isTaskTimeout := ctx.Err() == nil && errors.Is(taskCtx.Err(), context.DeadlineExceeded)
						if stopLoop, reason, vs, _, verdict, summary := classifyNonExecutedCheck(cr, isTaskTimeout); stopLoop {
							s.appendReviewRecord(LoopReviewRecord{
								Round: round, CandidateVersion: curVer, Verdict: verdict, VerifyStatus: vs,
								Summary: summary, CheckPassed: nil, CheckCodeVersion: cr.CodeVersion,
							})
							st := StageInterrupted
							if reason == "completed" || reason == "blocked" {
								st = StageCompleted
							}
							_ = persist(st, reason, vs)
							r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
							r.VerifyStatus = vs
							r.Final = cp.BestCandidate
							return r, cp, nil
						}
						p := false
						s.appendReviewRecord(LoopReviewRecord{
							Round: round, CandidateVersion: curVer, Verdict: "FAIL", VerifyStatus: VerifyFail,
							Summary: "终版复跑 check 失败", CheckPassed: &p, CheckCodeVersion: cr.CodeVersion,
						})
						_ = persist(StageCompleted, "completed", VerifyFail)
						r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
						r.VerifyStatus = VerifyFail
						r.Final = cp.BestCandidate
						return r, cp, nil
					}
				}
				var cpBool *bool
				checkVer := ""
				if checkRes != nil {
					b := checkRes.Passed
					cpBool = &b
					checkVer = checkRes.CodeVersion
				}
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "PASS", VerifyStatus: VerifyPass,
					Verified: true, Summary: rev.Summary, CheckPassed: cpBool, CheckCodeVersion: checkVer,
				})
				cp.VerifiedVersion = curVer
				_ = persist(StageCompleted, "completed", VerifyPass)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyPass
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			// REVISE / FAIL
			s.appendReviewRecord(LoopReviewRecord{
				Round: round, CandidateVersion: curVer, Verdict: rev.Verdict, VerifyStatus: VerifyFail,
				Summary: rev.Summary, Issues: rev.Issues,
			})
			if round == cp.MaxRounds {
				_ = persist(StageCompleted, "max-turns", VerifyUnknown)
				r := newTurnResult("max-turns", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			continue
		}

		// 仅程序化 check（如 goal + check）且 check 通过 → 达成 PASS！
		if needCheck && checkRes != nil && checkRes.Passed {
			_ = persist(StageCompleted, "completed", VerifyPass)
			r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
			r.VerifyStatus = VerifyPass
			r.Final = cp.BestCandidate
			return r, cp, nil
		}

		// 无验证或 self 验证单轮收敛
		vs := VerifyNone
		if cp.Profile.Verifier == VerifierSelf {
			vs = VerifyUnknown
			if st, _ := ParseGoalCheck(cp.BestCandidate); st == "met" {
				vs = VerifyPass
			} else if st == "blocked" {
				vs = VerifyBlocked
			}
		}
		_ = persist(StageCompleted, "completed", vs)
		r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
		r.VerifyStatus = vs
		r.Final = cp.BestCandidate
		return r, cp, nil
	}

	_ = persist(StageCompleted, "max-turns", VerifyUnknown)
	r := newTurnResult("max-turns", totalTurns, cp.TokensIn, cp.TokensOut)
	r.VerifyStatus = VerifyUnknown
	r.Final = cp.BestCandidate
	return r, cp, nil
}
