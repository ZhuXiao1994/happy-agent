package core

// 本文件实现阶段四 & V113-I01 的可恢复任务检查点（DurableCheckpoint）与 Goal/Loop 共用迭代调度引擎：
//   - 在等待模型、写文件、运行验证、审稿四个阶段边界原子落盘（含 Sync，适配 Windows 文件替换语义）；
//   - 持久化任务 ID、会话 ID、工作区根、执行档位、目标、验收项、候选版本、真实磁盘字节指纹与哈希、
//     半完成不可逆写入标记、预算消耗、证据账本、审稿历史、验证状态与停止原因；
//   - 恢复前校验工作区路径、真实工作区变更/未知态与半完成写入：发现漂移/未知/持久化失败或未确认的半完成写入时，
//     立即拒绝静默恢复并明确提示需人工复核或显式确认。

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

// InFlightToolOp 记录在真实执行前已落盘的在途非只读工具调用（用于进程被强杀后防止盲重试，V113.1）。
type InFlightToolOp struct {
	Round     int       `json:"round"`
	CallID    string    `json:"call_id,omitempty"`
	ToolName  string    `json:"tool_name"`
	StartedAt time.Time `json:"started_at"`
}

// DurableCheckpoint 是可落盘、可校验、可恢复的完整任务检查点。
type DurableCheckpoint struct {
	TaskID               string              `json:"task_id"`
	SessionID            string              `json:"session_id,omitempty"`
	WorkspaceRoot        string              `json:"workspace_root,omitempty"`
	Profile              ExecutionProfile    `json:"profile"`
	UserPrompt           string              `json:"user_prompt"`
	Objective            string              `json:"objective,omitempty"`
	Focus                string              `json:"focus,omitempty"`
	Acceptance           []string            `json:"acceptance,omitempty"`
	Check                *CheckSpec          `json:"check,omitempty"`
	Stage                TaskStage           `json:"stage"`
	Round                int                 `json:"round"`
	MaxRounds            int                 `json:"max_rounds"`
	StopReason           string              `json:"stop_reason,omitempty"`
	VerifyStatus         VerifyStatus        `json:"verify_status,omitempty"`
	GoalStatus           string              `json:"goal_status,omitempty"` // "met" | "not_met" | "blocked" | "unknown"
	GoalEvidence         string              `json:"goal_evidence,omitempty"`
	GoalRound            int                 `json:"goal_round,omitempty"`
	GoalCandidateVersion string              `json:"goal_candidate_version,omitempty"`
	BestCandidate        string              `json:"best_candidate,omitempty"`
	PrevCandidate        string              `json:"prev_candidate,omitempty"`
	CandidateVersion     string              `json:"candidate_version,omitempty"`
	VerifiedVersion      string              `json:"verified_version,omitempty"`
	WorkspaceFingerprint string              `json:"workspace_fingerprint,omitempty"`
	WorkspaceUnknown     bool                `json:"workspace_unknown,omitempty"`
	WorkspaceHashes      map[string]string   `json:"workspace_hashes,omitempty"`
	CompletedOps         []string            `json:"completed_ops,omitempty"`
	PartialMutations     []string            `json:"partial_mutations,omitempty"`
	InFlightOp           *InFlightToolOp     `json:"in_flight_op,omitempty"`
	NextPrompt           string              `json:"next_prompt,omitempty"`
	BudgetUSD            float64             `json:"budget_usd,omitempty"`
	SpentUSD             float64             `json:"spent_usd,omitempty"`
	EstimatedSpentUSD    float64             `json:"estimated_spent_usd,omitempty"`
	UnknownUsageCalls    int                 `json:"unknown_usage_calls,omitempty"`
	UnknownCostCalls     int                 `json:"unknown_cost_calls,omitempty"`
	UnknownBudgetPolicy  UnknownBudgetPolicy `json:"unknown_budget_policy,omitempty"`
	BudgetCallIDs        []string            `json:"budget_call_ids,omitempty"`
	MaxDurationMs        int64               `json:"max_duration_ms,omitempty"`
	ElapsedMs            int64               `json:"elapsed_ms,omitempty"`
	TokensIn             int                 `json:"tokens_in"`
	TokensOut            int                 `json:"tokens_out"`
	Evidence             EvidenceSnapshot    `json:"evidence"`
	Reviews              []LoopReviewRecord  `json:"reviews,omitempty"`
	UpdatedAt            time.Time           `json:"updated_at"`
}

// WorkspaceDriftError 在恢复检查点发现工作区文件字节与检查点不一致时返回。
type WorkspaceDriftError struct {
	Changed []string
	Missing []string
	Added   []string
}

func (e *WorkspaceDriftError) Error() string {
	return fmt.Sprintf("工作区文件与检查点不一致（已修改=%v，已缺失=%v，已新增=%v），请核对或重新验证", e.Changed, e.Missing, e.Added)
}

// WorkspaceMismatchError 在尝试跨不同项目根目录恢复任务检查点时返回。
type WorkspaceMismatchError struct {
	Expected string
	Actual   string
}

func (e *WorkspaceMismatchError) Error() string {
	return fmt.Sprintf("检查点所属工作区（%s）与当前工作区（%s）不一致，已拒绝静默恢复", e.Expected, e.Actual)
}

// WorkspaceUnknownError 在恢复检查点时无法确认当前工作区磁盘状态时返回。
type WorkspaceUnknownError struct {
	Why string
}

func (e *WorkspaceUnknownError) Error() string {
	return fmt.Sprintf("无法确认当前工作区文件状态（UNKNOWN：%s），请复核后重新验证", e.Why)
}

// PartialExecutionError 在上次任务中断前已执行部分写入/命令操作但该阶段未完整收敛时返回，
// 防止未经用户确认静默重跑状态未知的不可逆操作（V113-I01）。
type PartialExecutionError struct {
	Stage TaskStage
	Tools []string
}

func (e *PartialExecutionError) Error() string {
	return fmt.Sprintf("上次任务在 %s 阶段中断前已执行部分写入/命令操作（%s），状态未完全确认；请先核对工作区改动并显式确认后再继续恢复",
		e.Stage, strings.Join(e.Tools, ", "))
}

// SaveCheckpoint 原子写入检查点（写临时文件 + Sync + Close + Windows 兼容替换，避免中断写坏 JSON）。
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
	if err := os.Rename(tmp, path); err != nil {
		if info, serr := os.Stat(path); serr == nil && info.IsDir() {
			_ = os.Remove(tmp)
			return err
		}
		_ = os.Remove(path)
		if rerr := os.Rename(tmp, path); rerr != nil {
			_ = os.Remove(tmp)
			return rerr
		}
	}
	return nil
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

func (cp DurableCheckpoint) budgetSnapshot() BudgetSnapshot {
	return BudgetSnapshot{
		BudgetUSD:         cp.BudgetUSD,
		SpentUSD:          cp.SpentUSD,
		EstimatedSpentUSD: cp.EstimatedSpentUSD,
		UnknownUsageCalls: cp.UnknownUsageCalls,
		UnknownCostCalls:  cp.UnknownCostCalls,
		UnknownPolicy:     cp.UnknownBudgetPolicy,
		CallIDs:           cp.BudgetCallIDs,
	}
}

func resolveBudgetPolicy(cpBudget, curBudget float64, cpPolicy, curPolicy UnknownBudgetPolicy, confirmOverride bool) (float64, UnknownBudgetPolicy) {
	if confirmOverride {
		return curBudget, curPolicy
	}
	effBudget := 0.0
	switch {
	case cpBudget > 0 && curBudget > 0:
		effBudget = cpBudget
		if curBudget < effBudget {
			effBudget = curBudget
		}
	case cpBudget > 0:
		effBudget = cpBudget
	case curBudget > 0:
		effBudget = curBudget
	}
	effPolicy := cpPolicy
	if cpPolicy == UnknownBudgetStrict || curPolicy == UnknownBudgetStrict {
		effPolicy = UnknownBudgetStrict
	} else if effPolicy == "" {
		effPolicy = curPolicy
	}
	return effBudget, effPolicy
}

func normalizeGoalStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "met":
		return "met"
	case "not_met":
		return "not_met"
	case "blocked":
		return "blocked"
	default:
		return "unknown"
	}
}

func sameWorkspacePath(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	if ra, err := filepath.EvalSymlinks(aa); err == nil {
		aa = ra
	}
	if rb, err := filepath.EvalSymlinks(bb); err == nil {
		bb = rb
	}
	return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
}

// ResumableTaskConfig 是 Goal/Loop 共用的可恢复迭代任务配置（阶段四 & V113-I01）。
type ResumableTaskConfig struct {
	TaskID                string
	SessionID             string
	Profile               ExecutionProfile
	UserPrompt            string
	Objective             string
	Focus                 string
	Acceptance            []string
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
	ConfirmBudgetOverride bool               // false 时恢复预算与当前策略取安全交集，禁止静默上调或取消上限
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
		// 3) 无论是否允许漂移，恢复前都必须计算真实磁盘与指纹状态；
		//    AllowWorkspaceDrift 仅批准"继续处理"，绝不批准"继承旧 PASS"。
		wsUnknown := false
		wsUnknownWhy := ""
		wsDrifted := false
		var wsDriftErr error
		wsMissingFP := false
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
		// 用户已显式确认继续：清除半完成告警与在途操作标记
		cp.PartialMutations = nil
		cp.InFlightOp = nil
		// 恢复任务预算与历史消耗：无 tracker 时强制初始化，有 tracker 时与当前策略取安全交集，
		// 绝不因重启绕过、丢失、上调或双计预算消耗。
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
		s.RestoreReviewHistory(cp.Reviews)
		// 检查证据完整性：最新验证记录若已 STALE/UNKNOWN，则不能复用旧 PASS
		evidenceIntact := !evDrifted && !evUnknown && !cp.Evidence.Checkpoint.WorkspaceUnknown
		if vals := s.Ledger().Snapshot().Validations; len(vals) > 0 {
			if s.Ledger().ValidationFreshness(vals[len(vals)-1]) != "CURRENT" {
				evidenceIntact = false
			}
		}

		// 若已完成且工作区与证据完全一致（未漂移、非未知、不缺指纹），幂等返回旧 PASS
		if cp.Stage == StageCompleted && cp.VerifyStatus == VerifyPass {
			if !wsUnknown && !wsDrifted && !wsMissingFP && evidenceIntact {
				r := newTurnResult("completed", cp.Round, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyPass
				r.Final = cp.BestCandidate
				return r, cp, nil
			}
			// 漂移/未知/缺指纹/证据失效：立即废止旧 PASS 与旧判据，绝不继承旧结论
			cp.VerifyStatus = VerifyUnknown
			cp.VerifiedVersion = ""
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
			// 未完成任务在允许漂移恢复时，旧验证与旧轮 Goal 判据不再适用于当前磁盘状态
			cp.VerifiedVersion = ""
			cp.GoalStatus = ""
			cp.GoalEvidence = ""
			cp.GoalRound = 0
			cp.GoalCandidateVersion = ""
		}
	}
	// 显式绑定本轮任务的真实 SessionID / TaskID（绝不用 SessionID 冒充新 TaskID）
	restoreTaskCtx := s.BindTaskContext(cp.SessionID, cp.TaskID)
	defer restoreTaskCtx()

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

	// 同步任务规格进证据账本
	s.Ledger().SetTaskSpec(TaskSpec{
		OriginalPrompt: cp.UserPrompt,
		Acceptance:     cp.Acceptance,
	})
	if cp.Objective != "" {
		s.Ledger().AddAcceptance(cp.Objective)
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
			// 新一轮执行前重置本轮 Goal 判据，避免沿用上一轮旧结论
			cp.GoalStatus = ""
			cp.GoalEvidence = ""
			cp.GoalRound = 0
			cp.GoalCandidateVersion = ""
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
			restoreBeforeTool := func() {}
			if cfg.CheckpointPath != "" {
				prevBefore := s.onBeforeTool
				s.onBeforeTool = func(call ToolCall) {
					switch call.Name {
					case "Read", "Glob", "Grep", "Task":
						return
					}
					cp.InFlightOp = &InFlightToolOp{
						Round:     round,
						CallID:    call.ID,
						ToolName:  call.Name,
						StartedAt: now(),
					}
					found := false
					for _, m := range cp.PartialMutations {
						if m == call.Name {
							found = true
							break
						}
					}
					if !found {
						cp.PartialMutations = append(cp.PartialMutations, call.Name)
					}
					cp.Stage = StageWritingFiles
					cp.UpdatedAt = now()
					_ = SaveCheckpoint(cfg.CheckpointPath, cp)
				}
				restoreBeforeTool = func() { s.onBeforeTool = prevBefore }
			}
			runRes := s.Run(taskCtx, prompt)
			restoreBeforeTool()
			s.hideGoalCheck = false
			cp.TokensIn += runRes.InputTokens
			cp.TokensOut += runRes.OutputTokens
			totalTurns += runRes.TurnsRun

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
			if err := persist(StageRunningCheck, "", VerifyUnknown); err != nil {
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
			cr := s.runProgrammaticCheck(taskCtx, *cp.Check, cfg.CheckRunner)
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
				cp.NextPrompt = buildRefinePrompt(LoopReview{
					Verdict: "FAIL",
					Summary: "程序化验证命令未通过",
					Issues:  []string{issue},
				}, round, cp.MaxRounds)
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
			ev := s.Ledger().RenderCriticEvidence(4000)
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
			if rev.Verdict == "BLOCKED" {
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "BLOCKED", VerifyStatus: VerifyBlocked,
					Summary: rev.Summary, Issues: rev.Issues,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "blocked", Round: round, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyBlocked), Verified: false, Summary: rev.Summary, Issues: rev.Issues,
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
					cr := s.runProgrammaticCheck(taskCtx, *cp.Check, cfg.CheckRunner)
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
				summary := firstNonEmptyText(rev.Summary, "审稿通过，无实质短板")
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "PASS", VerifyStatus: VerifyPass,
					Verified: true, Summary: summary, CheckPassed: cpBool, CheckCodeVersion: checkVer,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "pass", Round: round, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyPass), Verified: true, Summary: summary,
				}))
				cp.VerifiedVersion = curVer
				pErr := persist(StageCompleted, "completed", VerifyPass)
				r := newTurnResult("completed", totalTurns, cp.TokensIn, cp.TokensOut)
				r.VerifyStatus = VerifyPass
				r.Final = cp.BestCandidate
				s.UsageLedger().SetTaskVerifyStatus(cp.TaskID, VerifyPass)
				return r, cp, pErr
			}
			// REVISE / FAIL
			if len(rev.Issues) == 0 {
				summary := firstNonEmptyText(rev.Summary, "审稿未给出具体可执行改进清单，当前版本未经验证")
				s.appendReviewRecord(LoopReviewRecord{
					Round: round, CandidateVersion: curVer, Verdict: "UNKNOWN", VerifyStatus: VerifyUnknown,
					Summary: summary,
				})
				s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
					Phase: "unknown", Round: round, MaxRounds: cp.MaxRounds,
					Verdict: string(VerifyUnknown), Verified: false, Summary: summary,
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
				Summary: rev.Summary, Issues: rev.Issues,
			})
			s.emit(loopProgressEvent(s.turn, &LoopProgressInfo{
				Phase: "revise", Round: round, MaxRounds: cp.MaxRounds,
				Verdict: rev.Verdict, Verified: false, Summary: rev.Summary, Issues: rev.Issues,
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
			cp.NextPrompt = buildRefinePrompt(rev, round, cp.MaxRounds)
			continue
		}

		// 仅程序化 check（goal + check）且 check 通过 → 必须同时核验 Goal 判据！
		if needCheck && checkRes != nil && checkRes.Passed {
			if !isGoalFlow {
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
