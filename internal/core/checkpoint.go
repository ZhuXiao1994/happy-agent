package core

// 本文件实现阶段四 & V113-I01 / V113.2 的 Goal/Loop 共用可恢复任务调度引擎：
//   - 在等待模型、写文件、运行验证、审稿四个阶段边界原子落盘（数据结构与持久化见 checkpoint_persist.go）；
//   - 执行非只读工具前 fail-closed 持久化 InFlightToolOp，落盘失败绝不启动工具；
//   - 恢复时将检查点预算与 UsageLedger / 持久化 billing 严格按 TaskID+SessionID+CallID 对账；
//   - 执行程序化 check 前记录 InFlightCheck 与重试策略（repeatable / manual-confirm），
//     非已知可重复命令中断后未显式确认绝不盲重跑。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ResumableTaskConfig 是 Goal/Loop 共用的可恢复迭代任务配置（阶段四 & V113-I01 & V113.2）。
type ResumableTaskConfig struct {
	TaskID                string
	SessionID             string
	Profile               ExecutionProfile
	UserPrompt            string
	Objective             string
	Focus                 string
	Acceptance            []string
	Constraints           []string
	ReviseObjective       string
	AddAcceptance         []string
	AddConstraints        []string
	RevisionReason        string
	Check                 *CheckSpec
	CheckRunner           CheckRunner
	CriticTools           ToolRunner
	MaxRounds             int
	MaxDuration           time.Duration
	WorkspaceRoot         string
	TrackedFiles          []string           // 需要做磁盘字节指纹校验的文件列表（自动合并账本中改过的文件）
	CheckpointPath        string             // 非空时每个阶段边界自动原子落盘
	ResumeFrom            *DurableCheckpoint // 非空时从检查点恢复续跑
	AllowWorkspaceDrift   bool               // false 时发现工作区被外部修改立即拒绝静默继续
	ConfirmPartialRetry   bool               // false 时发现上次中断前有半完成写入操作立即拒绝静默重跑
	ConfirmCheckRetry     bool               // false 时发现中断的 manual-confirm check 拒绝静默重跑
	ConfirmBudgetOverride bool               // false 时恢复预算与当前策略取安全交集，禁止静默上调或取消上限
	RecoveredUsageRecords []UsageRecord      // cmd 层从独立按月账单加载的同任务历史记录（跨月覆盖）
	BillingLoadErr        error              // cmd 层加载账单失败错误（严禁静默当作 0）
	// OnStagePersist 可选测试/诊断钩子：每次检查点落盘后触发（便于确定性测试四阶段中断）。
	OnStagePersist func(stage TaskStage, cp DurableCheckpoint)
}

// RunResumableTask 以统一迭代调度引擎执行或恢复任务，覆盖 awaiting_model / writing_files /
// running_check / judging 四个阶段的可中断与安全恢复。
func (s *Session) RunResumableTask(ctx context.Context, cfg ResumableTaskConfig) (TurnResult, DurableCheckpoint, error) {
	cp := DurableCheckpoint{
		TaskID:        cfg.TaskID,
		SessionID:     cfg.SessionID,
		WorkspaceRoot: cfg.WorkspaceRoot,
		Profile:       cfg.Profile,
		UserPrompt:    cfg.UserPrompt,
		Objective:     cfg.Objective,
		Focus:         cfg.Focus,
		Acceptance:    append([]string(nil), cfg.Acceptance...),
		Constraints:   append([]string(nil), cfg.Constraints...),
		Check:         cfg.Check,
		Stage:         StageAwaitingModel,
		Round:         1,
		MaxRounds:     cfg.MaxRounds,
	}
	if cp.MaxRounds <= 0 {
		if cp.Profile.Verifier == VerifierSelf || cp.Profile.Verifier == VerifierCheck {
			cp.MaxRounds = 200
		} else {
			cp.MaxRounds = NormalizeLoopRounds(cfg.MaxRounds)
		}
	}
	if cp.TaskID == "" {
		cp.TaskID = nextGeneratedTaskID("task")
	}
	if cp.SessionID == "" {
		cp.SessionID = s.activeSessionID()
	}

	wsRoot := cfg.WorkspaceRoot
	if wsRoot == "" {
		wsRoot = s.cfg.WorkspaceRoot
	}
	completedSet := map[string]bool{}
	resuming := cfg.ResumeFrom != nil
	reverifyOnlyFromCompleted := false
	origCost := s.cost
	restoreCost := func() {}
	defer func() { restoreCost() }()
	priorElapsedMs := int64(0)
	runStart := now()
	var effMaxDur time.Duration
	wsUnknown, wsDrifted, wsMissingFP, evidenceIntact, goalRevised := false, false, false, true, false

	// P1-03：新 TaskID 必须拥有独立的任务契约、审稿历史与任务级验证状态；
	// 同 TaskID 的续跑/修订沿用既有契约，普通对话历史与权限配置不受影响。
	newTaskContract := false
	if !resuming {
		if cur := s.Ledger().TaskID(); cur != cp.TaskID {
			newTaskContract = true
			s.ledger = NewEvidenceLedger()
			s.RestoreReviewHistory(nil)
		}
		s.Ledger().bindTaskID(cp.TaskID)
	}

	if resuming {
		cp = *cfg.ResumeFrom
		if cp.TaskID == "" {
			if cfg.TaskID != "" {
				cp.TaskID = cfg.TaskID
			} else {
				cp.TaskID = nextGeneratedTaskID("task")
			}
		}
		if cp.SessionID == "" {
			if cfg.SessionID != "" {
				cp.SessionID = cfg.SessionID
			} else {
				cp.SessionID = s.activeSessionID()
			}
		}
		priorElapsedMs = cp.ElapsedMs
		if wsRoot == "" {
			wsRoot = cp.WorkspaceRoot
		}
		if cfg.Check != nil && cp.Check == nil {
			cp.Check = cfg.Check
		}
		if cp.MaxRounds <= 0 {
			cp.MaxRounds = NormalizeLoopRounds(cfg.MaxRounds)
		}
		for _, op := range cp.CompletedOps {
			completedSet[op] = true
		}
		// 1) 校验工作区根目录一致性
		if cp.WorkspaceRoot != "" && wsRoot != "" && !sameWorkspacePath(cp.WorkspaceRoot, wsRoot) {
			return newTurnResult("error", 0, cp.TokensIn, cp.TokensOut), cp, &WorkspaceMismatchError{
				Expected: cp.WorkspaceRoot, Actual: wsRoot,
			}
		}
		// 2) 校验半完成不可逆写入与在途操作（未经用户显式确认绝不静默重跑）
		if (len(cp.PartialMutations) > 0 || cp.InFlightOp != nil) && !cfg.ConfirmPartialRetry {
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
			return newTurnResult("error", 0, cp.TokensIn, cp.TokensOut), cp, &PartialExecutionError{
				Stage: cp.Stage, Tools: tools,
			}
		}
		// 3) 校验中断中的在途 check（非已知可重复命令未经确认绝不静默重跑，V113.2）
		if cp.InFlightCheck != nil && cp.InFlightCheck.Started {
			pol := cp.InFlightCheck.RetryPolicy
			if pol == "" && cp.Check != nil {
				pol = EffectiveCheckRetryPolicy(*cp.Check)
			}
			if pol == "" {
				pol = CheckRetryManualConfirm
			}
			if pol == CheckRetryManualConfirm && !cfg.ConfirmCheckRetry && !cfg.ConfirmPartialRetry {
				return newTurnResult("error", 0, cp.TokensIn, cp.TokensOut), cp, &CheckRetryConfirmationError{
					CheckID:     cp.InFlightCheck.ID,
					Round:       cp.InFlightCheck.Round,
					Command:     cp.InFlightCheck.Command,
					RetryPolicy: pol,
				}
			}
		}
		// 4) 无论是否允许漂移，恢复前都必须计算真实磁盘与指纹状态；
		//    AllowWorkspaceDrift 仅批准"继续处理"，绝不批准"继承旧 PASS"。
		wsUnknownWhy := ""
		var wsDriftErr error
		if wsRoot != "" {
			curWS := SnapshotWorkspace(wsRoot)
			if curWS.Unknown {
				wsUnknown = true
				wsUnknownWhy = curWS.UnknownWhy
			} else if cp.WorkspaceUnknown {
				wsUnknown = true
				wsUnknownWhy = "检查点落盘时工作区状态未知，需要人工复核"
			} else {
				if err := VerifyWorkspaceHashes(wsRoot, cp.WorkspaceHashes); err != nil {
					var wde *WorkspaceDriftError
					if errors.As(err, &wde) {
						wsDrifted = true
						wsDriftErr = err
					} else {
						wsUnknown = true
						wsUnknownWhy = err.Error()
					}
				}
				if cp.WorkspaceFingerprint == "" {
					wsMissingFP = true
				} else if curWS.Fingerprint != cp.WorkspaceFingerprint {
					wsDrifted = true
					if wsDriftErr == nil {
						wsDriftErr = &WorkspaceDriftError{
							Changed: []string{fmt.Sprintf("workspace_fingerprint(%s->%s)", cp.WorkspaceFingerprint, curWS.Fingerprint)},
						}
					}
				}
			}
		}
		if !cfg.AllowWorkspaceDrift {
			if wsUnknown {
				return newTurnResult("error", 0, cp.TokensIn, cp.TokensOut), cp, &WorkspaceUnknownError{Why: wsUnknownWhy}
			}
			if wsDrifted {
				return newTurnResult("error", 0, cp.TokensIn, cp.TokensOut), cp, wsDriftErr
			}
			if wsMissingFP && cp.Stage == StageCompleted && cp.VerifyStatus == VerifyPass {
				return newTurnResult("error", 0, cp.TokensIn, cp.TokensOut), cp, &WorkspaceUnknownError{
					Why: "检查点缺少工作区指纹（旧 schema），无法确认磁盘未变化，不能直接复用旧 PASS",
				}
			}
		}
		// 用户已显式确认继续：清除半完成告警、在途操作与在途校验标记
		cp.PartialMutations = nil
		cp.InFlightOp = nil
		cp.InFlightCheck = nil
		// 恢复任务预算与历史消耗，并与内存 UsageLedger + 持久化 billing 对账（V113.2 P1）
		if origCost != nil || cp.BudgetUSD > 0 || cp.UnknownBudgetPolicy == UnknownBudgetStrict {
			curBudget := 0.0
			var curPolicy UnknownBudgetPolicy
			if origCost != nil {
				curBudget = origCost.Budget
				curPolicy = origCost.UnknownPolicy
			}
			effBudget, effPolicy := resolveBudgetPolicy(cp.BudgetUSD, curBudget, cp.UnknownBudgetPolicy, curPolicy, cfg.ConfirmBudgetOverride)
			if origCost == nil {
				taskCT := &CostTracker{Budget: effBudget, UnknownPolicy: effPolicy}
				taskCT.BindTaskID(cp.TaskID)
				taskCT.RestoreBudgetState(cp.budgetSnapshot())
				s.cost = taskCT
				restoreCost = func() { s.cost = nil }
			} else if origCost.TaskID() != "" && origCost.TaskID() != cp.TaskID && (origCost.Cost() > 0 || origCost.EstimatedCost() > 0) {
				taskCT := origCost.ClonePolicy(effBudget, effPolicy)
				taskCT.BindTaskID(cp.TaskID)
				taskCT.RestoreBudgetState(cp.budgetSnapshot())
				s.cost = taskCT
				restoreCost = func() { s.cost = origCost }
			} else {
				prevBudget, prevPolicy := origCost.Budget, origCost.UnknownPolicy
				origCost.Budget = effBudget
				origCost.UnknownPolicy = effPolicy
				origCost.BindTaskID(cp.TaskID)
				origCost.RestoreBudgetState(cp.budgetSnapshot())
				restoreCost = func() {
					origCost.Budget = prevBudget
					origCost.UnknownPolicy = prevPolicy
				}
			}
			if s.cost != nil {
				var combined []UsageRecord
				if ul := s.UsageLedger(); ul != nil {
					combined = append(combined, ul.Records()...)
				}
				if len(cfg.RecoveredUsageRecords) > 0 {
					combined = append(combined, cfg.RecoveredUsageRecords...)
				}
				newCalls := s.cost.ReconcileUsageRecords(cp.TaskID, cp.SessionID, combined)
				if cfg.BillingLoadErr != nil {
					s.cost.MarkBudgetUncertain("历史消费账单读取或解析失败: " + cfg.BillingLoadErr.Error())
				}
				if (cp.Stage == StageAwaitingModel || cp.Stage == StageJudging) &&
					cp.StopReason == "" &&
					(newCalls == 0 || effPolicy == UnknownBudgetStrict) &&
					s.cost.Budget > 0 {
					reason := "检查点停留在未收敛的模型请求阶段且无新增已确认账单记录，可能存在未确认消耗"
					if newCalls > 0 {
						reason = "检查点处于未收敛的模型请求阶段，即使已有部分账单也无法确认所有调用都已结算"
					}
					s.cost.MarkBudgetUncertain(reason)
				}
			}
		}
		// 恢复任务规格、证据账本与审稿历史
		evDrifted := false
		evUnknown := false
		if raw, err := json.Marshal(cp.Evidence); err == nil {
			if restoredLedger, err := UnmarshalEvidenceLedger(raw); err == nil {
				if wsRoot != "" {
					evDrifted, evUnknown, _ = restoredLedger.SyncRestoredWorkspaceWithExpected(wsRoot, cp.WorkspaceFingerprint)
				}
				s.ledger = restoredLedger
			}
		}
		// 若调用方显式提供了用户目标修订，递增契约版本并立即废止旧 PASS 与旧验证缓存（M10）。
		s.Ledger().SetTaskSpec(TaskSpec{
			OriginalPrompt:  cp.UserPrompt,
			Objective:       cp.Objective,
			ContractVersion: cp.ContractVersion,
			Acceptance:      cp.Acceptance,
			Constraints:     cp.Constraints,
			Revisions:       cp.GoalRevisions,
		})
		if strings.TrimSpace(cfg.ReviseObjective) != "" || len(cfg.AddAcceptance) > 0 || len(cfg.AddConstraints) > 0 {
			prevVer := s.Ledger().Snapshot().Spec.ContractVersion
			newVer := s.Ledger().ReviseTaskSpec(cfg.RevisionReason, cfg.ReviseObjective, cfg.AddAcceptance, cfg.AddConstraints)
			if newVer > prevVer {
				goalRevised = true
				spec := s.Ledger().Snapshot().Spec
				cp.Acceptance = append([]string(nil), spec.Acceptance...)
				cp.Constraints = append([]string(nil), spec.Constraints...)
				cp.ContractVersion = spec.ContractVersion
				cp.GoalRevisions = append([]GoalRevision(nil), spec.Revisions...)
				cp.VerifyStatus = VerifyUnknown
				cp.VerifiedVersion = ""
				cp.VerifiedContractVersion = 0
				cp.LastPassedCheck = nil
				cp.GoalStatus = ""
				cp.GoalEvidence = ""
				cp.GoalRound = 0
				cp.GoalCandidateVersion = ""
				cp.LastFailureSig = ""
				cp.ConsecutiveSameFail = 0
				cp.ReanalyzePrompted = false
				if cp.Stage == StageCompleted || completedSet[fmt.Sprintf("round-%d:execute", cp.Round)] {
					cp.Round++
					if cp.Round > cp.MaxRounds {
						cp.MaxRounds = cp.Round
					}
				}
				cp.Stage = StageAwaitingModel
				cp.StopReason = ""
				cp.NextPrompt = buildGoalRevisionPrompt(spec)
			}
		}
		s.RestoreReviewHistory(cp.Reviews)
		// 检查证据完整性：最新验证记录若已 STALE/UNKNOWN，则不能复用旧 PASS
		evidenceIntact = !evDrifted && !evUnknown && !goalRevised && !cp.Evidence.Checkpoint.WorkspaceUnknown
		if vals := s.Ledger().Snapshot().Validations; len(vals) > 0 {
			if s.Ledger().ValidationFreshness(vals[len(vals)-1]) != "CURRENT" {
				evidenceIntact = false
			}
		}
		contractIntact := cp.ContractVersion <= 1 || cp.VerifiedContractVersion == cp.ContractVersion

		// 若已完成且工作区、契约版本与证据完全一致（未漂移、非未知、不缺指纹、未修订目标），幂等返回旧 PASS
		if cp.Stage == StageCompleted && cp.VerifyStatus == VerifyPass {
			if !wsUnknown && !wsDrifted && !wsMissingFP && evidenceIntact && contractIntact && !goalRevised {
				r := newTurnResult("completed", cp.Round, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyPass
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			// 漂移/未知/缺指纹/证据失效/目标修订：立即废止旧 PASS、旧判据与旧校验缓存
			cp.VerifyStatus = VerifyUnknown
			cp.VerifiedVersion = ""
			cp.VerifiedContractVersion = 0
			cp.LastPassedCheck = nil
			cp.GoalStatus = ""
			cp.GoalEvidence = ""
			cp.GoalRound = 0
			cp.GoalCandidateVersion = ""
			cp.Stage = StageInterrupted
			if wsUnknown {
				cp.StopReason = "workspace-unknown"
				cp.WorkspaceUnknown = true
				cp.UpdatedAt = now()
				_ = SaveCheckpoint(cfg.CheckpointPath, cp)
				r := newTurnResult("workspace-unknown", 0, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, nil
			}
			// 允许漂移但只做复查/重验，不擅自重跑已完成的不可逆写操作
			reverifyOnlyFromCompleted = true
			writeOpKey := fmt.Sprintf("round-%d:execute", cp.Round)
			if !completedSet[writeOpKey] {
				completedSet[writeOpKey] = true
				cp.CompletedOps = append(cp.CompletedOps, writeOpKey)
			}
		} else if wsDrifted || wsUnknown {
			// 未完成任务在允许漂移恢复时，旧验证、旧校验缓存与旧轮 Goal 判据不再适用于当前磁盘状态
			cp.VerifiedVersion = ""
			cp.LastPassedCheck = nil
			cp.GoalStatus = ""
			cp.GoalEvidence = ""
			cp.GoalRound = 0
			cp.GoalCandidateVersion = ""
		}
	}
	// 显式绑定本轮任务的真实 SessionID / TaskID（绝不用 SessionID 冒充新 TaskID）
	restoreTaskCtx := s.BindTaskContext(cp.SessionID, cp.TaskID)
	defer restoreTaskCtx()
	s.Ledger().bindTaskID(cp.TaskID)

	// 新任务若底层共享 CostTracker 上已有其他任务消费，切出独立任务预算避免跨任务误串花费
	if !resuming && origCost != nil {
		if origCost.TaskID() != "" && origCost.TaskID() != cp.TaskID && (origCost.Cost() > 0 || origCost.EstimatedCost() > 0) {
			taskCT := origCost.ClonePolicy(origCost.Budget, origCost.UnknownPolicy)
			taskCT.BindTaskID(cp.TaskID)
			s.cost = taskCT
			restoreCost = func() { s.cost = origCost }
		} else {
			origCost.BindTaskID(cp.TaskID)
		}
	}

	if wsRoot != "" && s.Ledger().WorkspaceRoot() == "" {
		s.Ledger().BindWorkspace(wsRoot)
	}
	cp.WorkspaceRoot = wsRoot

	// 同步任务规格进证据账本，并确保首次落盘前已固化默认 R1、自动抽取的约束与契约版本（M05）。
	if strings.TrimSpace(cp.Objective) == "" && strings.TrimSpace(cp.UserPrompt) != "" {
		cp.Objective = strings.TrimSpace(cp.UserPrompt)
	}
	initAcc := append([]string(nil), cp.Acceptance...)
	initCons := append([]string(nil), cp.Constraints...)
	if strings.TrimSpace(cp.UserPrompt) != "" {
		hintAcc, hintCons := extractSpecHints(cp.UserPrompt)
		for _, a := range hintAcc {
			initAcc = appendUniqueTrimmed(initAcc, a)
		}
		for _, c := range hintCons {
			initCons = appendUniqueTrimmed(initCons, c)
		}
	}
	s.Ledger().SetTaskSpec(TaskSpec{
		OriginalPrompt:   cp.UserPrompt,
		Objective:        cp.Objective,
		ContractVersion:  cp.ContractVersion,
		EvidenceProtocol: newTaskEvidenceProtocol(newTaskContract),
		Acceptance:       initAcc,
		Constraints:      initCons,
		Revisions:        cp.GoalRevisions,
	})
	if specSnap := s.Ledger().Snapshot().Spec; specSnap.ContractVersion > 0 {
		cp.Objective = specSnap.Objective
		cp.Acceptance = append([]string(nil), specSnap.Acceptance...)
		cp.Constraints = append([]string(nil), specSnap.Constraints...)
		cp.ContractVersion = specSnap.ContractVersion
		cp.GoalRevisions = append([]GoalRevision(nil), specSnap.Revisions...)
	}

	collectFiles := func() []string {
		out := append([]string(nil), cfg.TrackedFiles...)
		for _, f := range s.Ledger().Snapshot().Files {
			if f.Action != "" && f.Action != "read" {
				out = append(out, f.Path)
			}
		}
		return out
	}

	persist := func(stage TaskStage, stopReason string, vs VerifyStatus) error {
		cp.Stage = stage
		cp.StopReason = stopReason
		cp.VerifyStatus = vs
		if wsRoot != "" {
			_ = s.Ledger().SyncWorkspace(s.turn, "checkpoint")
		}
		cp.Evidence = s.Ledger().Snapshot()
		cp.CandidateVersion = cp.Evidence.Checkpoint.CandidateVersion
		cp.WorkspaceFingerprint = cp.Evidence.Checkpoint.WorkspaceFingerprint
		cp.WorkspaceUnknown = cp.Evidence.Checkpoint.WorkspaceUnknown
		cp.Reviews = s.ReviewHistory()
		if s.cost != nil {
			bs := s.cost.Snapshot()
			cp.BudgetUSD = bs.BudgetUSD
			cp.SpentUSD = bs.SpentUSD
			cp.EstimatedSpentUSD = bs.EstimatedSpentUSD
			cp.UnknownUsageCalls = bs.UnknownUsageCalls
			cp.UnknownCostCalls = bs.UnknownCostCalls
			cp.UnknownBudgetPolicy = bs.UnknownPolicy
			cp.BudgetCallIDs = bs.CallIDs
			cp.BudgetUncertain = bs.BudgetUncertain
			cp.BudgetUncertainReason = bs.BudgetUncertainReason
		}
		if effMaxDur > 0 {
			cp.MaxDurationMs = effMaxDur.Milliseconds()
		}
		cp.ElapsedMs = priorElapsedMs + now().Sub(runStart).Milliseconds()
		if hashes, err := ComputeWorkspaceHashes(wsRoot, collectFiles()); err == nil {
			cp.WorkspaceHashes = hashes
		}
		cp.UpdatedAt = now()
		if err := SaveCheckpoint(cfg.CheckpointPath, cp); err != nil {
			return fmt.Errorf("持久化任务检查点失败: %w", err)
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

	isJudgeFlow := cp.Profile.Verifier == VerifierJudge || cp.Profile.Verifier == VerifierCheckJudge
	isGoalFlow := cp.Profile.Verifier == VerifierSelf || cp.Profile.Verifier == VerifierCheck

	maxDur := cfg.MaxDuration
	if maxDur <= 0 {
		maxDur = defaultLoopMaxDuration
	}
	effMaxDur = maxDur
	if resuming && cp.MaxDurationMs > 0 {
		savedDur := time.Duration(cp.MaxDurationMs) * time.Millisecond
		if cfg.MaxDuration <= 0 || savedDur < effMaxDur {
			effMaxDur = savedDur
		}
	}
	remaining := effMaxDur
	if resuming && priorElapsedMs > 0 {
		remaining = effMaxDur - time.Duration(priorElapsedMs)*time.Millisecond
		if remaining <= 0 {
			reason := "loop-timeout"
			if isGoalFlow {
				reason = "goal-timeout"
			}
			pErr := persist(StageInterrupted, reason, VerifyUnknown)
			r := newTurnResult(reason, 0, cp.TokensIn, cp.TokensOut)
			r.VerifyStatus = VerifyUnknown
			r.Final = cp.BestCandidate
			s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
			return r, cp, pErr
		}
	}
	deadline := now().Add(remaining)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	taskCtx, cancelTask := context.WithDeadline(ctx, deadline)
	defer cancelTask()
	isTaskTimeout := func() bool {
		return ctx.Err() == nil && errors.Is(taskCtx.Err(), context.DeadlineExceeded)
	}

	executeCheckWithDurability := func(round int, spec CheckSpec) (CheckResult, error) {
		cp.InFlightCheck = nil
		if err := persist(StageRunningCheck, "", VerifyUnknown); err != nil {
			return CheckResult{}, err
		}
		if err := taskCtx.Err(); err != nil {
			return CheckResult{Command: spec.Command, Status: CheckCanceled, Canceled: true, Executed: false, Err: "canceled"}, nil
		}
		pol := EffectiveCheckRetryPolicy(spec)
		cp.InFlightCheck = &InFlightCheckOp{
			ID:          nextCheckOpID(),
			Round:       round,
			Command:     spec.Command,
			RetryPolicy: pol,
			StartedAt:   now(),
			Started:     true,
		}
		if err := persist(StageRunningCheck, "", VerifyUnknown); err != nil {
			cp.InFlightCheck = nil
			return CheckResult{}, err
		}
		cr := s.runProgrammaticCheck(taskCtx, spec, cfg.CheckRunner)
		if cr.Executed && (cr.Passed || cr.Status == CheckFailed) {
			if cr.Passed {
				cp.LastPassedCheck = &PassedCheckRecord{
					ID:                   cp.InFlightCheck.ID,
					Round:                round,
					Command:              spec.Command,
					CWD:                  cr.CWD,
					LogRef:               cr.LogRef,
					CodeVersion:          cr.CodeVersion,
					ContractVersion:      cp.ContractVersion,
					WorkspaceFingerprint: cr.WorkspaceFingerprint,
					RetryPolicy:          pol,
					FinishedAt:           now(),
				}
			}
			cp.InFlightCheck = nil
		} else if !cr.Executed && !cr.Canceled && !cr.TimedOut && !cr.Stop {
			// 未真正启动（例如用户拒绝/阻塞/配置无效），清除在途校验标记
			cp.InFlightCheck = nil
		}
		return cr, nil
	}

	totalTurns := 0
	for round := cp.Round; round <= cp.MaxRounds; round++ {
		cp.Round = round
		if s.cost != nil && s.cost.Exceeded() {
			pErr := persist(StageInterrupted, "budget-exceeded", VerifyUnknown)
			r := newTurnResult("budget-exceeded", totalTurns, cp.TokensIn, cp.TokensOut)
			r.VerifyStatus = VerifyUnknown
			r.Final = cp.BestCandidate
			s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
			return r, cp, pErr
		}

		// 阶段 1 & 2：等待模型与写文件（若本轮写操作已在检查点中完成且从 check/judge 中断恢复，则跳过避免重复不可逆操作！）
		writeOpKey := fmt.Sprintf("round-%d:execute", round)
		var goalStatus, goalEvidence string
		if !completedSet[writeOpKey] {
			// 新一轮执行前重置本轮 Goal 判据与旧校验缓存，避免沿用上一轮旧结论
			cp.GoalStatus = ""
			cp.GoalEvidence = ""
			cp.GoalRound = 0
			cp.GoalCandidateVersion = ""
			cp.LastPassedCheck = nil
			if err := persist(StageAwaitingModel, "", VerifyUnknown); err != nil {
				return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, err
			}
			prompt := cp.UserPrompt
			if round > 1 {
				if strings.TrimSpace(cp.NextPrompt) != "" {
					prompt = cp.NextPrompt
				} else if cp.Objective != "" {
					prompt = fmt.Sprintf("继续第 %d/%d 轮修复并满足目标：%s", round, cp.MaxRounds, cp.Objective)
				} else {
					prompt = fmt.Sprintf("继续第 %d/%d 轮优化并解决问题。", round, cp.MaxRounds)
				}
			}
			beforeIdx := len(s.history.Snapshot())
			beforeFP := s.Ledger().Snapshot().Checkpoint.WorkspaceFingerprint
			if isGoalFlow {
				s.hideGoalCheck = true
			}
			var beforeToolErr error
			restoreBeforeTool := func() {}
			if cfg.CheckpointPath != "" {
				prevBefore := s.onBeforeTool
				s.onBeforeTool = func(call ToolCall) error {
					switch call.Name {
					case "Read", "Glob", "Grep", "Task":
						return nil
					}
					nextCP := cp
					nextCP.PartialMutations = append([]string(nil), cp.PartialMutations...)
					nextCP.InFlightOp = &InFlightToolOp{
						Round:     round,
						CallID:    call.ID,
						ToolName:  call.Name,
						StartedAt: now(),
					}
					found := false
					for _, m := range nextCP.PartialMutations {
						if m == call.Name {
							found = true
							break
						}
					}
					if !found {
						nextCP.PartialMutations = append(nextCP.PartialMutations, call.Name)
					}
					nextCP.Stage = StageWritingFiles
					nextCP.UpdatedAt = now()
					if err := SaveCheckpoint(cfg.CheckpointPath, nextCP); err != nil {
						beforeToolErr = fmt.Errorf("持久化在途工具检查点失败: %w", err)
						return beforeToolErr
					}
					cp = nextCP
					return nil
				}
				restoreBeforeTool = func() { s.onBeforeTool = prevBefore }
			}
			runRes := s.Run(taskCtx, prompt)
			restoreBeforeTool()
			s.hideGoalCheck = false
			cp.TokensIn += runRes.InputTokens
			cp.TokensOut += runRes.OutputTokens
			totalTurns += runRes.TurnsRun

			if runRes.Reason == "checkpoint-persist-failed" || beforeToolErr != nil {
				errRet := beforeToolErr
				if errRet == nil {
					errRet = runRes.Err
				}
				r := newTurnResult("checkpoint-persist-failed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				r.Err = errRet
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, errRet
			}

			if runRes.Reason != "completed" {
				reason := runRes.Reason
				if isTaskTimeout() {
					if isGoalFlow {
						reason = "goal-timeout"
					} else {
						reason = "loop-timeout"
					}
				}
				// 捕获中途已发生的写入/命令操作，防止下次恢复静默重复状态未知的不可逆操作！
				muts := mutatingToolsSince(s.history.Snapshot(), beforeIdx)
				if wsRoot != "" {
					if d := s.Ledger().SyncWorkspace(s.turn, "interrupted"); d.HasChanges() && len(muts) == 0 {
						muts = append(muts, "workspace-files-modified")
					}
				}
				afterFP := s.Ledger().Snapshot().Checkpoint.WorkspaceFingerprint
				if beforeFP != "" && afterFP != "" && beforeFP != afterFP && len(muts) == 0 {
					muts = append(muts, "workspace-files-modified")
				}
				cp.PartialMutations = muts
				pErr := persist(StageInterrupted, reason, VerifyUnknown)
				r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				if cp.BestCandidate != "" {
					r.Final = cp.BestCandidate
					if len(muts) > 0 {
						r.Final = strings.TrimSpace(cp.BestCandidate) + fmt.Sprintf(
							"\n\n[注意] 本轮打磨已调用写入/命令工具（%s），当前无自动代码检查点可回滚工作区文件；"+
								"以上仅保留上一轮文字答案，请通过 git diff 或 /undo 核对实际代码状态。",
							strings.Join(muts, ", "))
					}
				} else {
					r.Final = runRes.Final
				}
				r.Err = runRes.Err
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			cp.PrevCandidate = cp.BestCandidate
			finalText := runRes.Final
			if wsRoot != "" {
				_ = s.Ledger().SyncWorkspace(s.turn, "post-execute")
			}
			if isGoalFlow {
				var rawGoalStatus string
				rawGoalStatus, goalEvidence = ParseGoalCheck(finalText)
				goalStatus = normalizeGoalStatus(rawGoalStatus)
				finalText = StripGoalCheck(finalText)
				cp.GoalStatus = goalStatus
				cp.GoalEvidence = goalEvidence
				cp.GoalRound = round
				cp.GoalCandidateVersion = s.Ledger().Snapshot().Checkpoint.CandidateVersion
				s.emit(goalProgressEvent(s.turn, fmt.Sprintf("🎯 goal 进度 [turn %d/%d] %s",
					round, cp.MaxRounds, goalStatusLabel(rawGoalStatus, goalEvidence))))
			}
			cp.BestCandidate = finalText
			cp.NextPrompt = ""
			cp.PartialMutations = nil
			cp.InFlightOp = nil
			markOp(writeOpKey)
			if err := persist(StageWritingFiles, "", VerifyUnknown); err != nil {
				return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, err
			}
			if err := taskCtx.Err(); err != nil {
				reason := "canceled"
				if isTaskTimeout() {
					if isGoalFlow {
						reason = "goal-timeout"
					} else {
						reason = "loop-timeout"
					}
				}
				pErr := persist(StageInterrupted, reason, VerifyUnknown)
				r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			if isGoalFlow && goalStatus == "blocked" {
				cp.BestCandidate = strings.TrimSpace(cp.BestCandidate) + "\n\n[goal 报告] 受阻：" + goalEvidence
				pErr := persist(StageCompleted, "blocked", VerifyBlocked)
				r := newTurnResult("blocked", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyBlocked
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyBlocked)
				return r, cp, pErr
			}
		} else if isGoalFlow {
			// 从已完成执行步骤的检查点恢复：仅当 round 与候选版本均匹配时才恢复耐久化 Goal 判据；
			// 缺失/空值/旧 schema/版本不匹配一律标为 unknown，绝不把空串当作 met。
			curVer := s.Ledger().Snapshot().Checkpoint.CandidateVersion
			if cp.GoalRound == round && (cp.GoalCandidateVersion == "" || curVer == "" || cp.GoalCandidateVersion == curVer) {
				goalStatus = normalizeGoalStatus(cp.GoalStatus)
				goalEvidence = cp.GoalEvidence
			} else {
				goalStatus = "unknown"
				goalEvidence = ""
			}
			if goalStatus == "blocked" {
				pErr := persist(StageCompleted, "blocked", VerifyBlocked)
				r := newTurnResult("blocked", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyBlocked
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyBlocked)
				return r, cp, pErr
			}
		}

		// 阶段 3：程序化 check（VerifierCheck / VerifierCheckJudge）
		needCheck := (cp.Profile.Verifier == VerifierCheck || cp.Profile.Verifier == VerifierCheckJudge) &&
			cp.Check != nil && strings.TrimSpace(cp.Check.Command) != ""
		var checkRes *CheckResult
		if needCheck {
			if isJudgeFlow {
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "reviewing", Round: round, MaxRounds: cp.MaxRounds,
				}))
			}
			curSnap := s.Ledger().Snapshot().Checkpoint
			canReusePassed := !wsDrifted && !wsUnknown && !wsMissingFP && !goalRevised && evidenceIntact &&
				cp.LastPassedCheck != nil &&
				cp.LastPassedCheck.Round == round &&
				cp.LastPassedCheck.Command == cp.Check.Command &&
				cp.LastPassedCheck.CodeVersion != "" &&
				cp.LastPassedCheck.CodeVersion == curSnap.CandidateVersion &&
				(cp.LastPassedCheck.ContractVersion == 0 || cp.LastPassedCheck.ContractVersion == cp.ContractVersion) &&
				cp.LastPassedCheck.WorkspaceFingerprint != "" &&
				cp.LastPassedCheck.WorkspaceFingerprint == curSnap.WorkspaceFingerprint
			var cr CheckResult
			if canReusePassed {
				cr = CheckResult{
					Command:              cp.LastPassedCheck.Command,
					CWD:                  cp.LastPassedCheck.CWD,
					LogRef:               cp.LastPassedCheck.LogRef,
					Passed:               true,
					Executed:             true,
					Status:               CheckPassed,
					CodeVersion:          cp.LastPassedCheck.CodeVersion,
					WorkspaceFingerprint: cp.LastPassedCheck.WorkspaceFingerprint,
					FinishedAt:           cp.LastPassedCheck.FinishedAt,
				}
			} else {
				var cErr error
				cr, cErr = executeCheckWithDurability(round, *cp.Check)
				if cErr != nil {
					return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, cErr
				}
			}
			checkRes = &cr
			if !cr.Passed {
				if stopLoop, reason, vs, phase, verdict, summary := classifyNonExecutedCheck(cr, isTaskTimeout()); stopLoop {
					s.appendReviewRecord(LoopReviewRecord{
						Round: round, CandidateVersion: cr.CodeVersion, Verdict: verdict,
						VerifyStatus: vs, Verified: false, Summary: summary,
						CheckPassed: nil, CheckCodeVersion: cr.CodeVersion,
					})
					if isJudgeFlow {
						s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
							Phase: phase, Round: round, MaxRounds: cp.MaxRounds,
							Verdict: verdict, Verified: false, Summary: summary,
						}))
					}
					st := StageInterrupted
					if reason == "completed" || reason == "blocked" {
						st = StageCompleted
					}
					pErr := persist(st, reason, vs)
					r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = vs
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, vs)
					return r, cp, pErr
				}
				p := false
				issue := fmt.Sprintf("程序化验证命令 `%s` 失败（exit=%d）：%s", cr.Command, cr.ExitCode, summarizeValidationOutput(cr.Output, true))
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: cr.CodeVersion, Verdict: "FAIL",
					VerifyStatus: VerifyFail, Verified: false,
					Summary: fmt.Sprintf("check 失败(exit=%d)", cr.ExitCode),
					Issues:  []string{issue}, CheckPassed: &p, CheckCodeVersion: cr.CodeVersion,
				})
				var stagAct StagnationAction
				sig := BuildFailureSignature("check", fmt.Sprintf("exit=%d %s", cr.ExitCode, summarizeValidationOutput(cr.Output, true)), cr.CodeVersion)
				cp.LastFailureSig, cp.ConsecutiveSameFail, cp.ReanalyzePrompted, stagAct = AdvanceStagnation(
					cp.LastFailureSig, cp.ConsecutiveSameFail, cp.ReanalyzePrompted, sig,
				)
				if stagAct == StagnationStop {
					summary := "连续多次同一程序化验证失败且无进展，已停止"
					if isJudgeFlow {
						s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
							Phase: "no_progress", Round: round, MaxRounds: cp.MaxRounds,
							Verdict: "FAIL", Verified: false, Summary: summary, Issues: []string{issue},
						}))
					} else if isGoalFlow {
						s.emit(goalProgressEvent(s.turn, fmt.Sprintf("🎯 goal 进度 [turn %d/%d] %s：%s",
							round, cp.MaxRounds, summary, issue)))
					}
					pErr := persist(StageCompleted, "no-progress", VerifyFail)
					r := newTurnResult("no-progress", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyFail
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyFail)
					return r, cp, pErr
				}
				if isJudgeFlow {
					s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
						Phase: "revise", Round: round, MaxRounds: cp.MaxRounds,
						Verdict: "FAIL", Verified: false, Summary: "程序化验证未通过，回退修复", Issues: []string{issue},
					}))
				} else if isGoalFlow {
					s.emit(goalProgressEvent(s.turn, fmt.Sprintf("🎯 goal 进度 [turn %d/%d] 校验未通过：%s",
						round, cp.MaxRounds, issue)))
				}
				if round == cp.MaxRounds || reverifyOnlyFromCompleted {
					stopReason := "max-turns"
					if reverifyOnlyFromCompleted {
						stopReason = "completed"
					}
					pErr := persist(StageCompleted, stopReason, VerifyFail)
					r := newTurnResult(stopReason, totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyFail
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyFail)
					return r, cp, pErr
				}
				nextPrompt := buildRefinePrompt(LoopReview{
					Verdict: "FAIL",
					Summary: "程序化验证命令未通过",
					Issues:  []string{issue},
				}, round, cp.MaxRounds)
				if stagAct == StagnationReanalyze {
					nextPrompt = BuildReanalyzeDirective("check", issue) + nextPrompt
				}
				cp.NextPrompt = nextPrompt
				continue
			}
			cp.VerifiedVersion = cr.CodeVersion
		}

		// 阶段 4：独立 Judge 审稿（VerifierJudge / VerifierCheckJudge）
		if isJudgeFlow {
			if !needCheck {
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "reviewing", Round: round, MaxRounds: cp.MaxRounds,
				}))
			}
			if s.cost != nil && s.cost.Exceeded() {
				pErr := persist(StageInterrupted, "budget-exceeded", VerifyUnknown)
				r := newTurnResult("budget-exceeded", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			if err := persist(StageJudging, "", VerifyUnknown); err != nil {
				return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, err
			}
			if err := taskCtx.Err(); err != nil {
				reason := "canceled"
				if isTaskTimeout() {
					reason = "loop-timeout"
				}
				pErr := persist(StageInterrupted, reason, VerifyUnknown)
				r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			ev := FormatCheckContextForJudge(needCheck, checkRes) + s.Ledger().RenderCriticEvidence(4000)
			if cmp := buildComparisonSection(cp.PrevCandidate, cp.BestCandidate); cmp != "" {
				ev = cmp + ev
			}
			focus := firstNonEmptyText(cp.Focus, cp.Objective)
			cReq := s.buildCriticRequest(cp.UserPrompt, cp.BestCandidate, ev, focus, round, cp.MaxRounds)
			cRes, cErr := s.callCriticWithOptionalTools(taskCtx, cReq, cfg.CriticTools)
			cp.TokensIn += cRes.Usage.InputTokens
			cp.TokensOut += cRes.Usage.OutputTokens
			if cErr != nil {
				reason := "completed"
				phase := "unknown"
				st := StageCompleted
				if errors.Is(cErr, errBudgetExceeded) {
					reason = "budget-exceeded"
					st = StageInterrupted
				} else if errors.Is(cErr, errToolAborted) {
					reason = "aborted"
					phase = "aborted"
					st = StageInterrupted
				} else if ctx.Err() != nil {
					reason = "canceled"
					phase = "canceled"
					st = StageInterrupted
				} else if isTaskTimeout() {
					reason = "loop-timeout"
					phase = "timeout"
					st = StageInterrupted
				}
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: phase, Round: round, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyUnknown), Verified: false,
					Summary: fmt.Sprintf("审稿未完成（%v），当前版本未经验证", cErr),
				}))
				pErr := persist(st, reason, VerifyUnknown)
				r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			rev := ParseLoopReview(cRes.Text)
			curVer := s.Ledger().Snapshot().Checkpoint.CandidateVersion
			if !rev.Parsed {
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "UNKNOWN", VerifyStatus: VerifyUnknown,
					Summary: "审稿输出无法解析",
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "unknown", Round: round, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyUnknown), Verified: false, Summary: "审稿输出未含合法 <loop_review> 结构块，当前版本未经验证",
				}))
				pErr := persist(StageCompleted, "completed", VerifyUnknown)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			if rev.Verdict == "UNKNOWN" {
				summary := firstNonEmptyText(rev.Summary, "审稿判定证据不足（UNKNOWN），当前版本未经验证")
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "UNKNOWN", VerifyStatus: VerifyUnknown,
					Summary: summary, Issues: rev.Issues, Optional: rev.Optional, Criteria: rev.Criteria,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "unknown", Round: round, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyUnknown), Verified: false, Summary: summary,
					Issues: rev.Issues, Optional: rev.Optional,
				}))
				pErr := persist(StageCompleted, "completed", VerifyUnknown)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			if rev.Verdict == "BLOCKED" {
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "BLOCKED", VerifyStatus: VerifyBlocked,
					Summary: rev.Summary, Issues: rev.Issues, Optional: rev.Optional, Criteria: rev.Criteria,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "blocked", Round: round, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyBlocked), Verified: false, Summary: rev.Summary,
					Issues: rev.Issues, Optional: rev.Optional,
				}))
				pErr := persist(StageCompleted, "blocked", VerifyBlocked)
				r := newTurnResult("blocked", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyBlocked
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyBlocked)
				return r, cp, pErr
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
					s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
						Phase: "unknown", Round: round, MaxRounds: cp.MaxRounds,
						Verdict: string(VerifyUnknown), Verified: false, Summary: "无法确认工作区是否变化（UNKNOWN），需重新验证",
					}))
					pErr := persist(StageCompleted, "completed", VerifyUnknown)
					r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyUnknown
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
					return r, cp, pErr
				}
				if needCheck && (checkRes == nil || checkRes.CodeVersion != curVer ||
					(curFP != "" && checkRes.WorkspaceFingerprint != "" && checkRes.WorkspaceFingerprint != curFP)) {
					cr, cErr := executeCheckWithDurability(round, *cp.Check)
					if cErr != nil {
						return newTurnResult("error", totalTurns, cp.TokensIn, cp.TokensOut), cp, cErr
					}
					checkRes = &cr
					if !cr.Passed {
						if stopLoop, reason, vs, phase, verdict, summary := classifyNonExecutedCheck(cr, isTaskTimeout()); stopLoop {
							s.appendReviewRecord(LoopReviewRecord{
								Round: round, CandidateVersion: curVer, Verdict: verdict, VerifyStatus: vs,
								Summary: summary, CheckPassed: nil, CheckCodeVersion: cr.CodeVersion,
							})
							s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
								Phase: phase, Round: round, MaxRounds: cp.MaxRounds,
								Verdict: verdict, Verified: false, Summary: summary,
							}))
							st := StageInterrupted
							if reason == "completed" || reason == "blocked" {
								st = StageCompleted
							}
							pErr := persist(st, reason, vs)
							r := newTurnResult(reason, totalTurns, cp.TokensIn, cp.TokensOut)
							r.VerifyStatus = vs
							r.Final = cp.BestCandidate
							s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, vs)
							return r, cp, pErr
						}
						p := false
						s.appendReviewRecord(LoopReviewRecord{
							Round: round, CandidateVersion: curVer, Verdict: "FAIL", VerifyStatus: VerifyFail,
							Summary: "终版复跑 check 失败", CheckPassed: &p, CheckCodeVersion: cr.CodeVersion,
						})
						pErr := persist(StageCompleted, "completed", VerifyFail)
						r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
						r.VerifyStatus = VerifyFail
						r.Final = cp.BestCandidate
						s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyFail)
						return r, cp, pErr
					}
				}
				var cpBool *bool
				checkVer := ""
				if checkRes != nil {
					b := checkRes.Passed
					cpBool = &b
					checkVer = checkRes.CodeVersion
				}
				verifyKind := "review-only"
				if needCheck && checkRes != nil && checkRes.Passed {
					verifyKind = "programmatic+review"
				}
				// P0-01 / P0-02：Judge 自报 PASS 必须通过统一验收闸门；
				// 自相矛盾、逐项缺项或缺少真实程序验证证据时依据实际证据降级。
				evSnap := s.Ledger().Snapshot()
				gate := EvaluatePassGate(evSnap.Spec, rev, evSnap, checkRes)
				s.Ledger().ApplyAcceptanceEvaluation(gate.Statuses, gate.Evidence)
				if gate.Verdict == "PASS" {
					defaultSummary := "审稿通过，无实质短板"
					if verifyKind == "review-only" {
						defaultSummary = "审查通过（未运行程序化检查）"
					}
					summary := firstNonEmptyText(rev.Summary, defaultSummary)
					s.appendReviewRecord(LoopReviewRecord{
						Round: round, CandidateVersion: curVer, Verdict: "PASS", VerifyStatus: VerifyPass,
						Verified: true, Summary: summary, Issues: rev.Issues, Optional: rev.Optional, Criteria: rev.Criteria,
						VerifyKind: verifyKind, CheckPassed: cpBool, CheckCodeVersion: checkVer,
					})
					s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
						Phase: "pass", Round: round, MaxRounds: cp.MaxRounds,
						Verdict: string(VerifyPass), Verified: true, Summary: summary,
						Optional: rev.Optional, VerifyKind: verifyKind,
					}))
					cp.LastFailureSig = ""
					cp.ConsecutiveSameFail = 0
					cp.ReanalyzePrompted = false
					cp.VerifiedVersion = curVer
					cp.VerifiedContractVersion = cp.ContractVersion
					pErr := persist(StageCompleted, "completed", VerifyPass)
					r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyPass
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyPass)
					return r, cp, pErr
				}
				if gate.Verdict == "FAIL" {
					issues := append([]string(nil), gate.Issues...)
					issues = append(issues, rev.Issues...)
					rev = LoopReview{
						Verdict: "FAIL", Summary: firstNonEmptyText(gate.Summary, rev.Summary),
						Issues: issues, Optional: rev.Optional, Criteria: rev.Criteria, Parsed: true,
					}
					// 不在此处返回：交给下方 REVISE/FAIL 的统一修复、停滞与停止逻辑。
				} else {
					vs := VerifyUnknown
					verdict, phase := "UNKNOWN", "unknown"
					if gate.Verdict == "BLOCKED" {
						vs, verdict, phase = VerifyBlocked, "BLOCKED", "blocked"
					}
					s.appendReviewRecord(LoopReviewRecord{
						Round: round, CandidateVersion: curVer, Verdict: verdict, VerifyStatus: vs,
						Verified: false, Summary: gate.Summary, Issues: gate.Issues,
						Optional: rev.Optional, Criteria: rev.Criteria,
						VerifyKind: verifyKind, CheckPassed: cpBool, CheckCodeVersion: checkVer,
					})
					s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
						Phase: phase, Round: round, MaxRounds: cp.MaxRounds,
						Verdict: verdict, Verified: false, Summary: gate.Summary,
						Issues: gate.Issues, Optional: rev.Optional, VerifyKind: verifyKind,
					}))
					pErr := persist(StageCompleted, "completed", vs)
					r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = vs
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, vs)
					return r, cp, pErr
				}
			}
			// REVISE / FAIL
			if len(rev.Issues) == 0 {
				summary := strings.TrimSpace(rev.Summary)
				if len(rev.Optional) > 0 {
					if summary == "" {
						summary = "审稿仅提出可选建议且无必须修复项，未触发额外轮次"
					} else {
						summary += "（仅含可选建议，无必须修复项，未触发额外轮次）"
					}
				} else if summary == "" {
					summary = "审稿未给出具体可执行改进清单，当前版本未经验证"
				}
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "UNKNOWN", VerifyStatus: VerifyUnknown,
					Summary: summary, Optional: rev.Optional, Criteria: rev.Criteria,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "unknown", Round: round, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyUnknown), Verified: false, Summary: summary,
					Optional: rev.Optional,
				}))
				pErr := persist(StageCompleted, "completed", VerifyUnknown)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			s.appendReviewRecord(LoopReviewRecord{
				Round: round, CandidateVersion: curVer, Verdict: rev.Verdict, VerifyStatus: VerifyFail,
				Summary: rev.Summary, Issues: rev.Issues, Optional: rev.Optional, Criteria: rev.Criteria,
			})
			var stagAct StagnationAction
			sig := BuildFailureSignature("judge", strings.Join(rev.Issues, "; "), curVer)
			cp.LastFailureSig, cp.ConsecutiveSameFail, cp.ReanalyzePrompted, stagAct = AdvanceStagnation(
				cp.LastFailureSig, cp.ConsecutiveSameFail, cp.ReanalyzePrompted, sig,
			)
			if stagAct == StagnationStop {
				summary := firstNonEmptyText(rev.Summary, "连续多次同一审稿问题且无进展，已停止")
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "no_progress", Round: round, MaxRounds: cp.MaxRounds,
					Verdict: "FAIL", Verified: false, Summary: summary, Issues: rev.Issues, Optional: rev.Optional,
				}))
				pErr := persist(StageCompleted, "no-progress", VerifyFail)
				r := newTurnResult("no-progress", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyFail
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyFail)
				return r, cp, pErr
			}
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "revise", Round: round, MaxRounds: cp.MaxRounds,
				Verdict: rev.Verdict, Verified: false, Summary: rev.Summary,
				Issues: rev.Issues, Optional: rev.Optional,
			}))
			if round == cp.MaxRounds || reverifyOnlyFromCompleted {
				if reverifyOnlyFromCompleted {
					pErr := persist(StageCompleted, "completed", VerifyFail)
					r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyFail
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyFail)
					return r, cp, pErr
				}
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "max_rounds", Round: cp.MaxRounds, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyUnknown), Verified: false,
					Summary: "已达最大优化轮数，最终版本未经复审（UNKNOWN）",
				}))
				pErr := persist(StageCompleted, "max-turns", VerifyUnknown)
				r := newTurnResult("max-turns", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
			nextPrompt := buildRefinePrompt(rev, round, cp.MaxRounds)
			if stagAct == StagnationReanalyze {
				nextPrompt = BuildReanalyzeDirective("judge", rev.Summary) + nextPrompt
			}
			cp.NextPrompt = nextPrompt
			continue
		}

		// 仅程序化 check（goal + check）且 check 通过 → 必须同时核验 Goal 判据！
		if needCheck && checkRes != nil && checkRes.Passed {
			if !isGoalFlow {
				cp.VerifiedContractVersion = cp.ContractVersion
				pErr := persist(StageCompleted, "completed", VerifyPass)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyPass
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyPass)
				return r, cp, pErr
			}
			if goalStatus == "met" && cp.GoalCandidateVersion != "" && checkRes.CodeVersion != "" && cp.GoalCandidateVersion != checkRes.CodeVersion {
				goalStatus = "unknown"
			}
			switch goalStatus {
			case "met":
				cp.VerifiedContractVersion = cp.ContractVersion
				pErr := persist(StageCompleted, "completed", VerifyPass)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyPass
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyPass)
				return r, cp, pErr
			case "blocked":
				pErr := persist(StageCompleted, "blocked", VerifyBlocked)
				r := newTurnResult("blocked", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyBlocked
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyBlocked)
				return r, cp, pErr
			case "not_met":
				if reverifyOnlyFromCompleted {
					pErr := persist(StageCompleted, "completed", VerifyFail)
					r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyFail
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyFail)
					return r, cp, pErr
				}
				if round < cp.MaxRounds {
					if strings.TrimSpace(goalEvidence) != "" {
						cp.NextPrompt = fmt.Sprintf("程序化校验已通过，但上轮目标判据仍为 not_met（%s）。继续推进，并给出 <goal_check> 判定。", goalEvidence)
					} else {
						cp.NextPrompt = "程序化校验已通过，但判据尚未满足（not_met）。继续推进，并给出 <goal_check> 判定。"
					}
					continue
				}
				pErr := persist(StageCompleted, "max-turns", VerifyFail)
				r := newTurnResult("max-turns", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyFail
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyFail)
				return r, cp, pErr
			default: // "unknown" / 缺判据 / 旧 schema
				if reverifyOnlyFromCompleted {
					pErr := persist(StageCompleted, "completed", VerifyUnknown)
					r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyUnknown
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
					return r, cp, pErr
				}
				if round < cp.MaxRounds {
					cp.NextPrompt = "程序化校验已通过，但缺少当前版本的明确 <goal_check> 判定。请核对所有目标判据并在末尾给出 <goal_check> 判定。"
					continue
				}
				pErr := persist(StageCompleted, "max-turns", VerifyUnknown)
				r := newTurnResult("max-turns", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
		}

		// 无验证或 self 验证
		if cp.Profile.Verifier == VerifierSelf {
			switch goalStatus {
			case "met":
				if reverifyOnlyFromCompleted {
					pErr := persist(StageCompleted, "completed", VerifyUnknown)
					r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
					r.VerifyStatus = VerifyUnknown
					r.Final = cp.BestCandidate
					s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
					return r, cp, pErr
				}
				cp.VerifiedContractVersion = cp.ContractVersion
				pErr := persist(StageCompleted, "completed", VerifyPass)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyPass
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyPass)
				return r, cp, pErr
			case "blocked":
				pErr := persist(StageCompleted, "blocked", VerifyBlocked)
				r := newTurnResult("blocked", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyBlocked
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyBlocked)
				return r, cp, pErr
			case "not_met":
				if round < cp.MaxRounds && !reverifyOnlyFromCompleted {
					cp.NextPrompt = "判据尚未满足。继续推进，并给出 <goal_check> 判定。"
					continue
				}
				pErr := persist(StageCompleted, "max-turns", VerifyFail)
				r := newTurnResult("max-turns", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyFail
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyFail)
				return r, cp, pErr
			default: // "unknown"
				if round < cp.MaxRounds && !reverifyOnlyFromCompleted {
					cp.NextPrompt = "继续推进目标，并在本轮末尾给出 <goal_check> 判定。"
					continue
				}
				stopReason := "max-turns"
				if reverifyOnlyFromCompleted {
					stopReason = "completed"
				}
				pErr := persist(StageCompleted, stopReason, VerifyUnknown)
				r := newTurnResult(stopReason, totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyUnknown
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
				return r, cp, pErr
			}
		}

		if reverifyOnlyFromCompleted {
			pErr := persist(StageCompleted, "completed", VerifyUnknown)
			r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
			r.VerifyStatus = VerifyUnknown
			r.Final = cp.BestCandidate
			s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
			return r, cp, pErr
		}
		pErr := persist(StageCompleted, "completed", VerifyNone)
		r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
		r.VerifyStatus = VerifyNone
		r.Final = cp.BestCandidate
		return r, cp, pErr
	}

	pErr := persist(StageCompleted, "max-turns", VerifyUnknown)
	r := newTurnResult("max-turns", totalTurns, cp.TokensIn, cp.TokensOut)
	r.VerifyStatus = VerifyUnknown
	r.Final = cp.BestCandidate
	s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyUnknown)
	return r, cp, pErr
}
