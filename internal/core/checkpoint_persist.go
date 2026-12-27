package core

// 本文件承载可恢复任务检查点的数据结构、错误类型、原子落盘与磁盘字节指纹校验
// （从 checkpoint.go 拆出，避免单一状态机文件持续膨胀，V113.2）。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

var checkOpSeq uint64

func nextCheckOpID() string {
	n := atomic.AddUint64(&checkOpSeq, 1)
	return fmt.Sprintf("chk-%d-%d", now().UnixNano(), n)
}

// checkpointWriteAtomic 允许测试确定性注入写盘/Sync/Rename 故障（如 ENOSPC / 权限 / 目录替换）。
var checkpointWriteAtomic = defaultCheckpointWriteAtomic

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

// InFlightCheckOp 记录在真实执行前已落盘的在途程序化 check（V113.2）。
type InFlightCheckOp struct {
	ID          string           `json:"id"`
	Round       int              `json:"round"`
	Command     string           `json:"command"`
	RetryPolicy CheckRetryPolicy `json:"retry_policy,omitempty"`
	StartedAt   time.Time        `json:"started_at"`
	Started     bool             `json:"started"`
}

// PassedCheckRecord 记录已完成并通过的 check 及其对应的代码版本与工作区指纹（用于契约允许时复用证据）。
type PassedCheckRecord struct {
	ID                   string           `json:"id,omitempty"`
	Round                int              `json:"round"`
	Command              string           `json:"command"`
	CWD                  string           `json:"cwd,omitempty"`
	LogRef               string           `json:"log_ref,omitempty"`
	CodeVersion          string           `json:"code_version,omitempty"`
	ContractVersion      int              `json:"contract_version,omitempty"`
	WorkspaceFingerprint string           `json:"workspace_fingerprint,omitempty"`
	RetryPolicy          CheckRetryPolicy `json:"retry_policy,omitempty"`
	FinishedAt           time.Time        `json:"finished_at"`
}

// DurableCheckpoint 是可落盘、可校验、可恢复的完整任务检查点。
type DurableCheckpoint struct {
	TaskID                  string              `json:"task_id"`
	SessionID               string              `json:"session_id,omitempty"`
	WorkspaceRoot           string              `json:"workspace_root,omitempty"`
	Profile                 ExecutionProfile    `json:"profile"`
	UserPrompt              string              `json:"user_prompt"`
	Objective               string              `json:"objective,omitempty"`
	Focus                   string              `json:"focus,omitempty"`
	Acceptance              []string            `json:"acceptance,omitempty"`
	Constraints             []string            `json:"constraints,omitempty"`
	ContractVersion         int                 `json:"contract_version,omitempty"`
	VerifiedContractVersion int                 `json:"verified_contract_version,omitempty"`
	GoalRevisions           []GoalRevision      `json:"goal_revisions,omitempty"`
	Check                   *CheckSpec          `json:"check,omitempty"`
	Stage                   TaskStage           `json:"stage"`
	Round                   int                 `json:"round"`
	MaxRounds               int                 `json:"max_rounds"`
	StopReason              string              `json:"stop_reason,omitempty"`
	VerifyStatus            VerifyStatus        `json:"verify_status,omitempty"`
	GoalStatus              string              `json:"goal_status,omitempty"` // "met" | "not_met" | "blocked" | "unknown"
	GoalEvidence            string              `json:"goal_evidence,omitempty"`
	GoalRound               int                 `json:"goal_round,omitempty"`
	GoalCandidateVersion    string              `json:"goal_candidate_version,omitempty"`
	BestCandidate           string              `json:"best_candidate,omitempty"`
	PrevCandidate           string              `json:"prev_candidate,omitempty"`
	CandidateVersion        string              `json:"candidate_version,omitempty"`
	VerifiedVersion         string              `json:"verified_version,omitempty"`
	WorkspaceFingerprint    string              `json:"workspace_fingerprint,omitempty"`
	WorkspaceUnknown        bool                `json:"workspace_unknown,omitempty"`
	WorkspaceHashes         map[string]string   `json:"workspace_hashes,omitempty"`
	CompletedOps            []string            `json:"completed_ops,omitempty"`
	PartialMutations        []string            `json:"partial_mutations,omitempty"`
	InFlightOp              *InFlightToolOp     `json:"in_flight_op,omitempty"`
	InFlightCheck           *InFlightCheckOp    `json:"in_flight_check,omitempty"`
	LastPassedCheck         *PassedCheckRecord  `json:"last_passed_check,omitempty"`
	NextPrompt              string              `json:"next_prompt,omitempty"`
	BudgetUSD               float64             `json:"budget_usd,omitempty"`
	SpentUSD                float64             `json:"spent_usd,omitempty"`
	EstimatedSpentUSD       float64             `json:"estimated_spent_usd,omitempty"`
	UnknownUsageCalls       int                 `json:"unknown_usage_calls,omitempty"`
	UnknownCostCalls        int                 `json:"unknown_cost_calls,omitempty"`
	UnknownBudgetPolicy     UnknownBudgetPolicy `json:"unknown_budget_policy,omitempty"`
	BudgetCallIDs           []string            `json:"budget_call_ids,omitempty"`
	BudgetUncertain         bool                `json:"budget_uncertain,omitempty"`
	BudgetUncertainReason   string              `json:"budget_uncertain_reason,omitempty"`
	MaxDurationMs           int64               `json:"max_duration_ms,omitempty"`
	ElapsedMs               int64               `json:"elapsed_ms,omitempty"`
	TokensIn                int                 `json:"tokens_in"`
	TokensOut               int                 `json:"tokens_out"`
	Evidence                EvidenceSnapshot    `json:"evidence"`
	Reviews                 []LoopReviewRecord  `json:"reviews,omitempty"`
	LastFailureSig          string              `json:"last_failure_sig,omitempty"`
	ConsecutiveSameFail     int                 `json:"consecutive_same_fail,omitempty"`
	ReanalyzePrompted       bool                `json:"reanalyze_prompted,omitempty"`
	UpdatedAt               time.Time           `json:"updated_at"`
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

// CheckRetryConfirmationError 在上次中断的 check 命令不具备已知可重复性且未显式确认重试时返回（V113.2）。
type CheckRetryConfirmationError struct {
	CheckID     string
	Round       int
	Command     string
	RetryPolicy CheckRetryPolicy
}

func (e *CheckRetryConfirmationError) Error() string {
	return fmt.Sprintf("上次校验命令 `%s`（check=%s, round=%d, policy=%s）在运行途中中断且未声明为可重复（repeatable）；请先核对外部副作用并显式确认（--confirm-check-retry / confirmCheckRetry）后再重跑",
		e.Command, e.CheckID, e.Round, e.RetryPolicy)
}

func defaultCheckpointWriteAtomic(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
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
	// 严格禁止在 Rename 失败时删除旧目标文件：保留上一个完整检查点供恢复，
	// 并保留已落盘完整的 .tmp 文件供排查原因（V113.2 P0）。
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return nil
}

// SaveCheckpoint 原子写入检查点（写临时文件 + Sync + Close + Rename；失败绝不毁坏旧版检查点）。
func SaveCheckpoint(path string, cp DurableCheckpoint) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now()
	}
	raw, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	return checkpointWriteAtomic(path, raw)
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
		BudgetUSD:             cp.BudgetUSD,
		SpentUSD:              cp.SpentUSD,
		EstimatedSpentUSD:     cp.EstimatedSpentUSD,
		UnknownUsageCalls:     cp.UnknownUsageCalls,
		UnknownCostCalls:      cp.UnknownCostCalls,
		UnknownPolicy:         cp.UnknownBudgetPolicy,
		CallIDs:               cp.BudgetCallIDs,
		BudgetUncertain:       cp.BudgetUncertain,
		BudgetUncertainReason: cp.BudgetUncertainReason,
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
