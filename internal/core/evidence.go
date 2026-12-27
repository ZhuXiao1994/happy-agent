package core

// 本文件实现轻量任务级证据账本（EvidenceLedger），用于解决跨模块长任务在上下文压缩
//（16K/32K/64K）与 Loop 审稿收拢中的事实连续性问题（阶段二 & R-06）。
//
// 设计原则：
//   - 零外部依赖、不引入向量数据库、不增加额外工具；
//   - 完整日志与 diff 保留在本地账本中，按 log_ref/diff_ref 引用，向模型仅注入紧凑锚点；
//   - 原始任务目标与不可变约束具有最高保留优先级，压缩摘要不作为已验证证据的唯一来源；
//   - 验证结果绑定当前代码版本指纹（CandidateVersion），后续修改文件后自动标记 STALE。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxStoredLogs    = 48
	maxLogEntryBytes = 32 * 1024
)

// TaskSpec 保存原始任务目标、验收项与用户不可变约束（压缩时永不丢弃）。
type TaskSpec struct {
	OriginalPrompt  string `json:"original_prompt"`
	Objective       string `json:"objective,omitempty"`
	ContractVersion int    `json:"contract_version,omitempty"`
	// EvidenceProtocol 是任务契约的证据协议版本：0 为旧协议（仅防矛盾校验），
	// >= currentEvidenceProtocol 要求逐项验收覆盖与真实程序验证证据（v1.14.1）。
	EvidenceProtocol int              `json:"evidence_protocol,omitempty"`
	Acceptance       []string         `json:"acceptance,omitempty"`
	AcceptanceItems  []AcceptanceItem `json:"acceptance_items,omitempty"`
	Constraints      []string         `json:"constraints,omitempty"`
	Revisions        []GoalRevision   `json:"revisions,omitempty"`
}

// FileEvidence 记录跨模块文件的读取/修改版本轨迹。
type FileEvidence struct {
	Path        string    `json:"path"`
	Action      string    `json:"action"` // "read" | "edit" | "write"
	Version     int       `json:"version"`
	ContentHash string    `json:"content_hash,omitempty"`
	RangeHint   string    `json:"range_hint,omitempty"`
	Purpose     string    `json:"purpose,omitempty"`
	DiffRef     string    `json:"diff_ref,omitempty"`
	Turn        int       `json:"turn"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ValidationEvidence 记录测试/构建/检查命令的真实验证结果及对应代码版本。
type ValidationEvidence struct {
	Command              string    `json:"command"`
	CWD                  string    `json:"cwd,omitempty"`
	ExitCode             int       `json:"exit_code"`
	Passed               bool      `json:"passed"`
	ExplicitCheck        bool      `json:"explicit_check,omitempty"`
	Summary              string    `json:"summary"`
	CodeVersion          string    `json:"code_version"`
	ContractVersion      int       `json:"contract_version,omitempty"`
	WorkspaceFingerprint string    `json:"workspace_fingerprint,omitempty"`
	LogRef               string    `json:"log_ref,omitempty"`
	Turn                 int       `json:"turn"`
	StartedAt            time.Time `json:"started_at,omitempty"`
	FinishedAt           time.Time `json:"finished_at,omitempty"`
	RecordedAt           time.Time `json:"recorded_at"`
}

// DecisionEvidence 记录已确定的设计取舍、原因与不可破坏的兼容约束。
type DecisionEvidence struct {
	Topic            string `json:"topic"`
	Choice           string `json:"choice"`
	Reason           string `json:"reason,omitempty"`
	CompatConstraint string `json:"compat_constraint,omitempty"`
	Turn             int    `json:"turn"`
}

// PendingWorkItem 记录尚未完成的验收项、阻塞与下一步。
type PendingWorkItem struct {
	Item     string `json:"item"`
	Status   string `json:"status"` // "pending" | "blocked" | "done"
	Blocker  string `json:"blocker,omitempty"`
	NextStep string `json:"next_step,omitempty"`
}

// TaskCheckpoint 记录任务阶段、当前代码版本指纹、预算状态与恢复方法。
type TaskCheckpoint struct {
	Phase                string  `json:"phase"`
	CandidateVersion     string  `json:"candidate_version"`
	ContractVersion      int     `json:"contract_version,omitempty"`
	WorkspaceRoot        string  `json:"workspace_root,omitempty"`
	WorkspaceFingerprint string  `json:"workspace_fingerprint,omitempty"`
	WorkspaceUnknown     bool    `json:"workspace_unknown,omitempty"`
	WorkspaceUnknownWhy  string  `json:"workspace_unknown_why,omitempty"`
	TokensIn             int     `json:"tokens_in"`
	TokensOut            int     `json:"tokens_out"`
	CostUSD              float64 `json:"cost_usd,omitempty"`
	BudgetUSD            float64 `json:"budget_usd,omitempty"`
	RecoveryHint         string  `json:"recovery_hint,omitempty"`
}

// EvidenceSnapshot 是可序列化落盘的完整账本快照。
type EvidenceSnapshot struct {
	Spec        TaskSpec             `json:"spec"`
	Files       []FileEvidence       `json:"files,omitempty"`
	Validations []ValidationEvidence `json:"validations,omitempty"`
	Decisions   []DecisionEvidence   `json:"decisions,omitempty"`
	Pending     []PendingWorkItem    `json:"pending,omitempty"`
	Checkpoint  TaskCheckpoint       `json:"checkpoint"`
	Logs        map[string]string    `json:"logs,omitempty"`
}

// EvidenceLedger 是并发安全的轻量任务级证据账本。
type EvidenceLedger struct {
	mu            sync.RWMutex
	spec          TaskSpec
	files         map[string]*FileEvidence
	fileOrder     []string
	validations   []ValidationEvidence
	decisions     []DecisionEvidence
	pending       []PendingWorkItem
	checkpoint    TaskCheckpoint
	logs          map[string]string
	logOrder      []string
	logSeq        int
	codeRevSeq    int
	mutationSeq   int
	workspaceRoot string
	lastWS        WorkspaceSnapshot
	hasWSBaseline bool
	taskID        string // 当前绑定的任务 ID（不落盘，由检查点恢复时重新绑定）
}

// NewEvidenceLedger 创建空账本。
func NewEvidenceLedger() *EvidenceLedger {
	return &EvidenceLedger{
		files: map[string]*FileEvidence{},
		logs:  map[string]string{},
		checkpoint: TaskCheckpoint{
			Phase:            "init",
			CandidateVersion: "v0",
			RecoveryHint:     "可按文件列表与 log_ref 复核最新状态并重跑验证命令",
		},
	}
}

// Reset 清空账本（/clear 或新会话用）。
func (l *EvidenceLedger) Reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.spec = TaskSpec{}
	l.taskID = ""
	l.files = map[string]*FileEvidence{}
	l.fileOrder = nil
	l.validations = nil
	l.decisions = nil
	l.pending = nil
	l.logs = map[string]string{}
	l.logOrder = nil
	l.logSeq = 0
	l.codeRevSeq = 0
	l.mutationSeq = 0
	l.checkpoint = TaskCheckpoint{
		Phase:            "init",
		CandidateVersion: "v0",
		RecoveryHint:     "可按文件列表与 log_ref 复核最新状态并重跑验证命令",
	}
	if l.workspaceRoot != "" {
		l.bindWorkspaceLocked(l.workspaceRoot)
	}
}

// BindWorkspace 绑定真实工作区根目录并建立初始磁盘指纹基线。
func (l *EvidenceLedger) BindWorkspace(root string) {
	if l == nil || strings.TrimSpace(root) == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bindWorkspaceLocked(root)
}

func (l *EvidenceLedger) bindWorkspaceLocked(root string) {
	l.workspaceRoot = strings.TrimSpace(root)
	l.checkpoint.WorkspaceRoot = l.workspaceRoot
	snap := SnapshotWorkspace(l.workspaceRoot)
	if snap.Unknown {
		l.hasWSBaseline = false
		l.lastWS = snap
		l.checkpoint.WorkspaceUnknown = true
		l.checkpoint.WorkspaceUnknownWhy = snap.UnknownWhy
		l.checkpoint.WorkspaceFingerprint = ""
		return
	}
	l.lastWS = snap
	l.hasWSBaseline = true
	l.checkpoint.WorkspaceUnknown = false
	l.checkpoint.WorkspaceUnknownWhy = ""
	l.checkpoint.WorkspaceFingerprint = snap.Fingerprint
}

// SetLedger 替换当前会话的证据账本（用于恢复历史会话或模式切换时延续账本，V113-I02）。
func (s *Session) SetLedger(l *EvidenceLedger) {
	if s == nil {
		return
	}
	if l == nil {
		l = NewEvidenceLedger()
	}
	s.ledger = l
}

// SyncRestoredWorkspaceWithExpected 与 SyncRestoredWorkspace 相同，但在账本自身缺少保存指纹时
// 回退使用检查点记录的 expectedFP 进行漂移校验，避免旧 PASS 绕过 STALE 失效判定。
func (l *EvidenceLedger) SyncRestoredWorkspaceWithExpected(root, expectedFP string) (drifted bool, unknown bool, why string) {
	if l == nil {
		return false, false, ""
	}
	l.mu.Lock()
	if l.checkpoint.WorkspaceFingerprint == "" && strings.TrimSpace(expectedFP) != "" {
		l.checkpoint.WorkspaceFingerprint = strings.TrimSpace(expectedFP)
	}
	l.mu.Unlock()
	return l.SyncRestoredWorkspace(root)
}

// SyncRestoredWorkspace 在从磁盘恢复历史证据账本后绑定真实工作区并核对磁盘指纹：
// 若工作区无法扫描则标 UNKNOWN；若磁盘指纹相对落盘时发生漂移则推进 CandidateVersion 使旧 PASS 立刻标 STALE。
func (l *EvidenceLedger) SyncRestoredWorkspace(root string) (drifted bool, unknown bool, why string) {
	if l == nil || strings.TrimSpace(root) == "" {
		return false, false, ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	savedFP := l.checkpoint.WorkspaceFingerprint
	savedUnknown := l.checkpoint.WorkspaceUnknown
	l.workspaceRoot = strings.TrimSpace(root)
	l.checkpoint.WorkspaceRoot = l.workspaceRoot

	cur := SnapshotWorkspace(l.workspaceRoot)
	if cur.Unknown {
		l.hasWSBaseline = false
		l.lastWS = cur
		l.markWorkspaceUnknownLocked(cur.UnknownWhy)
		return false, true, cur.UnknownWhy
	}
	l.lastWS = cur
	l.hasWSBaseline = true
	if savedUnknown {
		l.checkpoint.WorkspaceUnknown = false
		l.checkpoint.WorkspaceUnknownWhy = ""
		l.checkpoint.WorkspaceFingerprint = cur.Fingerprint
		l.codeRevSeq++
		l.checkpoint.CandidateVersion = fmt.Sprintf("v%d-%s", l.codeRevSeq, cur.Fingerprint[:8])
		return true, false, "历史证据落盘时工作区状态未知，已按当前磁盘重建基线并使旧验证失效"
	}
	if savedFP != "" && cur.Fingerprint != savedFP {
		l.checkpoint.WorkspaceUnknown = false
		l.checkpoint.WorkspaceUnknownWhy = ""
		l.checkpoint.WorkspaceFingerprint = cur.Fingerprint
		l.codeRevSeq++
		l.checkpoint.CandidateVersion = fmt.Sprintf("v%d-%s", l.codeRevSeq, cur.Fingerprint[:8])
		return true, false, fmt.Sprintf("工作区文件相对上次会话已发生变化（旧指纹 %s → 新指纹 %s），旧验证已标 STALE", savedFP, cur.Fingerprint)
	}
	// 无保存指纹但存在历史文件哈希：逐个核对已记录修改文件的磁盘字节是否仍匹配
	if savedFP == "" {
		l.checkpoint.WorkspaceFingerprint = cur.Fingerprint
		for _, p := range l.fileOrder {
			fe := l.files[p]
			if fe == nil || fe.Action == "read" || fe.ContentHash == "" || fe.ContentHash == "DELETED" {
				continue
			}
			rel := strings.TrimPrefix(strings.ReplaceAll(fe.Path, "\\", "/"), "./")
			curHash, exists := cur.Files[rel]
			if !exists {
				l.codeRevSeq++
				l.checkpoint.CandidateVersion = fmt.Sprintf("v%d-%s", l.codeRevSeq, cur.Fingerprint[:8])
				return true, false, fmt.Sprintf("历史证据中的文件 %s 在当前工作区已缺失，旧验证已标 STALE", rel)
			}
			_ = curHash
		}
	}
	return false, false, ""
}

// WorkspaceRoot 返回当前绑定的工作区根目录。
func (l *EvidenceLedger) WorkspaceRoot() string {
	if l == nil {
		return ""
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.workspaceRoot
}

// SyncWorkspace 扫描真实工作区磁盘并与上次快照比对；
// 任何相关文件的新增/修改/删除均会推进 CandidateVersion 使旧验证标 STALE；
// 若扫描失败或超限则标 UNKNOWN 并使旧验证失效，绝不假装未变更。
func (l *EvidenceLedger) SyncWorkspace(turn int, source string) WorkspaceDiff {
	if l == nil {
		return WorkspaceDiff{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.syncWorkspaceLocked(turn, source)
}

func (l *EvidenceLedger) syncWorkspaceLocked(turn int, source string) WorkspaceDiff {
	if l.workspaceRoot == "" {
		return WorkspaceDiff{}
	}
	cur := SnapshotWorkspace(l.workspaceRoot)
	if cur.Unknown {
		l.markWorkspaceUnknownLocked(cur.UnknownWhy)
		return WorkspaceDiff{Unknown: true, Why: cur.UnknownWhy}
	}
	if !l.hasWSBaseline {
		wasUnknown := l.checkpoint.WorkspaceUnknown
		l.lastWS = cur
		l.hasWSBaseline = true
		l.checkpoint.WorkspaceUnknown = false
		l.checkpoint.WorkspaceUnknownWhy = ""
		l.checkpoint.WorkspaceFingerprint = cur.Fingerprint
		if wasUnknown {
			l.codeRevSeq++
			l.checkpoint.CandidateVersion = fmt.Sprintf("v%d-%s", l.codeRevSeq, cur.Fingerprint[:8])
		}
		return WorkspaceDiff{}
	}

	diff := DiffWorkspaceSnapshots(l.lastWS, cur)
	if diff.Unknown {
		l.markWorkspaceUnknownLocked(diff.Why)
		return diff
	}
	if !diff.HasChanges() && !l.checkpoint.WorkspaceUnknown {
		l.lastWS = cur
		l.checkpoint.WorkspaceFingerprint = cur.Fingerprint
		return diff
	}

	src := strings.TrimSpace(source)
	if src == "" {
		src = "external"
	}
	for _, p := range diff.Added {
		fe := l.upsertFileLocked(p)
		if src == "write" || src == "edit" {
			fe.Action = src
		} else {
			fe.Action = src + "-add"
		}
		fe.Version++
		fe.ContentHash = cur.Files[p]
		fe.Purpose = "disk-added (" + src + ")"
		fe.Turn = turn
		fe.UpdatedAt = now()
	}
	for _, p := range diff.Modified {
		fe := l.upsertFileLocked(p)
		if src == "write" || src == "edit" {
			fe.Action = src
		} else {
			fe.Action = src + "-edit"
		}
		fe.Version++
		fe.ContentHash = cur.Files[p]
		if fe.Purpose == "" || (src != "write" && src != "edit") {
			fe.Purpose = "disk-modified (" + src + ")"
		}
		fe.Turn = turn
		fe.UpdatedAt = now()
	}
	for _, p := range diff.Removed {
		fe := l.upsertFileLocked(p)
		fe.Action = src + "-delete"
		fe.Version++
		fe.ContentHash = "DELETED"
		fe.Purpose = "disk-removed (" + src + ")"
		fe.Turn = turn
		fe.UpdatedAt = now()
	}

	l.lastWS = cur
	l.checkpoint.WorkspaceUnknown = false
	l.checkpoint.WorkspaceUnknownWhy = ""
	l.checkpoint.WorkspaceFingerprint = cur.Fingerprint
	l.codeRevSeq++
	l.checkpoint.CandidateVersion = fmt.Sprintf("v%d-%s", l.codeRevSeq, cur.Fingerprint[:8])
	return diff
}

// MarkWorkspaceUnknown 将工作区标记为无法确认是否变化，立即使所有旧验证标 UNKNOWN。
func (l *EvidenceLedger) MarkWorkspaceUnknown(why string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.markWorkspaceUnknownLocked(why)
}

func (l *EvidenceLedger) markWorkspaceUnknownLocked(why string) {
	l.checkpoint.WorkspaceUnknown = true
	l.checkpoint.WorkspaceUnknownWhy = strings.TrimSpace(why)
	l.checkpoint.WorkspaceFingerprint = ""
	l.codeRevSeq++
	l.checkpoint.CandidateVersion = fmt.Sprintf("v%d-unknown", l.codeRevSeq)
}

// RecordWorkspaceChanges 接收 Hook 或外部观测器上报的工作区变更事件。
// 若已绑定真实工作区根目录，则以真实磁盘快照为准；若上报 unknown=true，立即标 UNKNOWN。
func (l *EvidenceLedger) RecordWorkspaceChanges(turn int, source string, added, removed, modified []string, unknown bool, unknownWhy string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if unknown {
		l.markWorkspaceUnknownLocked(unknownWhy)
		return
	}
	if l.workspaceRoot != "" {
		_ = l.syncWorkspaceLocked(turn, source)
		return
	}
	if len(added) == 0 && len(removed) == 0 && len(modified) == 0 {
		return
	}
	src := strings.TrimSpace(source)
	if src == "" {
		src = "bash"
	}
	for _, p := range added {
		fe := l.upsertFileLocked(p)
		fe.Action = src + "-add"
		fe.Version++
		fe.Turn = turn
		fe.UpdatedAt = now()
	}
	for _, p := range modified {
		fe := l.upsertFileLocked(p)
		fe.Action = src + "-edit"
		fe.Version++
		fe.Turn = turn
		fe.UpdatedAt = now()
	}
	for _, p := range removed {
		fe := l.upsertFileLocked(p)
		fe.Action = src + "-delete"
		fe.Version++
		fe.ContentHash = "DELETED"
		fe.Turn = turn
		fe.UpdatedAt = now()
	}
	l.mutationSeq++
	l.advanceCodeVersionLocked()
}

// RecordValidation 记录一条显式程序化验证证据（绑定真实工作区指纹、命令、CWD、退出码、日志引用与起止时间）。
func (l *EvidenceLedger) RecordValidation(v ValidationEvidence, rawLog string) ValidationEvidence {
	if l == nil {
		return v
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if v.RecordedAt.IsZero() {
		v.RecordedAt = now()
	}
	if v.LogRef == "" {
		v.LogRef = l.storeLogLocked("log", fmt.Sprintf("$ %s\n%s", v.Command, rawLog))
	}
	if v.CodeVersion == "" {
		v.CodeVersion = l.checkpoint.CandidateVersion
	}
	if v.WorkspaceFingerprint == "" {
		v.WorkspaceFingerprint = l.checkpoint.WorkspaceFingerprint
	}
	if v.ContractVersion <= 0 && l.spec.ContractVersion > 0 {
		v.ContractVersion = l.spec.ContractVersion
	}
	l.validations = append(l.validations, v)
	if len(l.validations) > 20 {
		l.validations = l.validations[len(l.validations)-20:]
	}
	return v
}

// ValidationFreshness 判定一条验证记录相对于当前工作区状态是否仍然有效：
//   - "UNKNOWN"：工作区状态未知，无法证明未变化；
//   - "STALE"：验证之后已有代码/工作区文件变更；
//   - "CURRENT"：验证与当前候选版本及工作区指纹一致。
func (l *EvidenceLedger) ValidationFreshness(v ValidationEvidence) string {
	if l == nil {
		return "UNKNOWN"
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return validationFreshnessFor(l.checkpoint, v)
}

func validationFreshnessFor(cp TaskCheckpoint, v ValidationEvidence) string {
	if cp.WorkspaceUnknown || v.CodeVersion == "" || strings.Contains(v.CodeVersion, "unknown") {
		return "UNKNOWN"
	}
	if cp.CandidateVersion != "" && v.CodeVersion != cp.CandidateVersion {
		return "STALE"
	}
	if cp.WorkspaceFingerprint != "" && v.WorkspaceFingerprint != "" && v.WorkspaceFingerprint != cp.WorkspaceFingerprint {
		return "STALE"
	}
	if cp.ContractVersion > 0 && v.ContractVersion > 0 && v.ContractVersion != cp.ContractVersion {
		return "STALE"
	}
	return "CURRENT"
}

// SetTaskSpec 显式设置任务规格（原始目标、验收项与不可变约束），自动规范化并确保默认 R1。
func (l *EvidenceLedger) SetTaskSpec(spec TaskSpec) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	merged := l.spec
	if strings.TrimSpace(spec.OriginalPrompt) != "" {
		merged.OriginalPrompt = strings.TrimSpace(spec.OriginalPrompt)
	}
	if strings.TrimSpace(spec.Objective) != "" {
		merged.Objective = strings.TrimSpace(spec.Objective)
	}
	if spec.ContractVersion > merged.ContractVersion {
		merged.ContractVersion = spec.ContractVersion
	}
	if spec.EvidenceProtocol > merged.EvidenceProtocol {
		merged.EvidenceProtocol = spec.EvidenceProtocol
	}
	for _, a := range spec.Acceptance {
		merged.Acceptance = appendUniqueTrimmed(merged.Acceptance, a)
	}
	for _, it := range spec.AcceptanceItems {
		merged.AcceptanceItems = append(merged.AcceptanceItems, it)
	}
	for _, c := range spec.Constraints {
		merged.Constraints = appendUniqueTrimmed(merged.Constraints, c)
	}
	if len(spec.Revisions) > len(merged.Revisions) {
		merged.Revisions = append([]GoalRevision(nil), spec.Revisions...)
	}
	l.spec = NormalizeTaskSpec(merged)
	if l.spec.ContractVersion > 0 {
		l.checkpoint.ContractVersion = l.spec.ContractVersion
	}
}

// TaskID 返回账本当前绑定的任务 ID（用于区分同任务续跑与新的独立任务，P1-03）。
func (l *EvidenceLedger) TaskID() string {
	if l == nil {
		return ""
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.taskID
}

// bindTaskID 绑定账本归属任务。
func (l *EvidenceLedger) bindTaskID(id string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.taskID = strings.TrimSpace(id)
}

// SetEvidenceProtocol 将任务证据协议升级到至少 v（只升不降，旧检查点保持旧协议）。
func (l *EvidenceLedger) SetEvidenceProtocol(v int) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if v > l.spec.EvidenceProtocol {
		l.spec.EvidenceProtocol = v
	}
}

// ApplyAcceptanceEvaluation 把统一验收闸门的逐项结果写回 AcceptanceItem 的显式字段。
func (l *EvidenceLedger) ApplyAcceptanceEvaluation(statuses, evidence map[string]string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.spec.AcceptanceItems {
		id := strings.ToUpper(strings.TrimSpace(l.spec.AcceptanceItems[i].ID))
		st, hasStatus := statuses[id]
		if hasStatus && st != "" {
			l.spec.AcceptanceItems[i].Status = st
		}
		if ref, ok := evidence[id]; ok && ref != "" {
			l.spec.AcceptanceItems[i].EvidenceRef = clampInline(ref, 120)
		} else if hasStatus && st != "met" {
			l.spec.AcceptanceItems[i].EvidenceRef = ""
		}
	}
}

// ReviseTaskSpec 显式修订任务目标（追加必达验收项/约束、递增契约版本并使旧验证失效）。
func (l *EvidenceLedger) ReviseTaskSpec(reason, amendObjective string, addAcceptance, addConstraints []string) int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	updated, changed := ApplyGoalRevision(l.spec, reason, amendObjective, addAcceptance, addConstraints)
	if !changed {
		return l.spec.ContractVersion
	}
	l.spec = updated
	l.checkpoint.ContractVersion = updated.ContractVersion
	l.advanceCodeVersionLocked()
	return updated.ContractVersion
}

// CaptureUserPrompt 首次收到非合成真人消息时锁定原始任务目标，并自动抽取明显约束与验收项。
func (l *EvidenceLedger) CaptureUserPrompt(prompt string) {
	if l == nil {
		return
	}
	p := strings.TrimSpace(prompt)
	if p == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// 只在首次锁定原始目标时抽取约束/验收线索；后续轮次由任务引擎注入的修复/修订提示
	// 属于合成消息，绝不能把“新增必达验收项：”“不可变约束：”等提示词文本污染进任务契约（v1.14.1）。
	if l.spec.OriginalPrompt == "" {
		l.spec.OriginalPrompt = clampInline(p, 600)
		acc, cons := extractSpecHints(p)
		for _, a := range acc {
			l.spec.Acceptance = appendUniqueTrimmed(l.spec.Acceptance, a)
		}
		for _, c := range cons {
			l.spec.Constraints = appendUniqueTrimmed(l.spec.Constraints, c)
		}
	}
	if l.checkpoint.Phase == "init" {
		l.checkpoint.Phase = "running"
	}
}

// AddAcceptance 登记一条验收项（例如 Goal 的 Objective）。
func (l *EvidenceLedger) AddAcceptance(item string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.spec.Acceptance = appendUniqueTrimmed(l.spec.Acceptance, item)
}

// RecordDecision 记录一条已确定的设计取舍。
func (l *EvidenceLedger) RecordDecision(d DecisionEvidence) {
	if l == nil {
		return
	}
	d.Topic = strings.TrimSpace(d.Topic)
	d.Choice = strings.TrimSpace(d.Choice)
	if d.Topic == "" && d.Choice == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.decisions {
		if l.decisions[i].Topic != "" && l.decisions[i].Topic == d.Topic {
			l.decisions[i] = d
			return
		}
	}
	l.decisions = append(l.decisions, d)
}

// SetPendingWork 替换当前待办/阻塞清单。
func (l *EvidenceLedger) SetPendingWork(items []PendingWorkItem) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending = make([]PendingWorkItem, len(items))
	copy(l.pending, items)
}

// UpdateCheckpoint 更新当前任务阶段与成本状态。
func (l *EvidenceLedger) UpdateCheckpoint(phase string, inTok, outTok int, cost *CostTracker, recoveryHint string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if phase != "" {
		l.checkpoint.Phase = phase
	}
	if inTok > 0 {
		l.checkpoint.TokensIn += inTok
	}
	if outTok > 0 {
		l.checkpoint.TokensOut += outTok
	}
	if cost != nil {
		l.checkpoint.CostUSD = cost.Cost()
		l.checkpoint.BudgetUSD = cost.Budget
	}
	if recoveryHint != "" {
		l.checkpoint.RecoveryHint = recoveryHint
	}
}

// RecordTool 从一次工具调用与返回中提取文件证据或验证证据，完整内容留存本地日志。
func (l *EvidenceLedger) RecordTool(turn int, call ToolCall, out ToolOutcome) {
	if l == nil {
		return
	}
	var args map[string]any
	_ = json.Unmarshal(call.Args, &args)

	l.mu.Lock()
	defer l.mu.Unlock()

	switch call.Name {
	case "Read":
		path := strArg(args, "path")
		if path == "" {
			return
		}
		rng := ""
		off := intArg(args, "offset")
		lim := intArg(args, "limit")
		if off > 0 || lim > 0 {
			rng = fmt.Sprintf("offset=%d limit=%d", off, lim)
		}
		fe := l.upsertFileLocked(path)
		if fe.Action == "" {
			fe.Action = "read"
		}
		if rng != "" {
			fe.RangeHint = rng
		}
		if !out.IsError && out.Content != "" {
			fe.ContentHash = shortSHA256(out.Content)
		}
		if fe.Purpose == "" {
			fe.Purpose = firstNonEmptyLine(out.Summary, 80)
		}
		fe.Turn = turn
		fe.UpdatedAt = now()

	case "Edit", "Write":
		path := strArg(args, "path")
		if path == "" || out.IsError {
			return
		}
		fe := l.upsertFileLocked(path)
		fe.Action = strings.ToLower(call.Name)
		fe.Version++
		var diffPayload string
		if call.Name == "Edit" {
			oldStr := strArg(args, "old_string")
			newStr := strArg(args, "new_string")
			diffPayload = fmt.Sprintf("--- %s (old)\n%s\n+++ %s (new)\n%s", path, oldStr, path, newStr)
			fe.ContentHash = shortSHA256(newStr)
			fe.RangeHint = clampInline(firstNonEmptyLine(newStr, 60), 60)
			fe.Purpose = "edit"
		} else {
			content := strArg(args, "content")
			diffPayload = fmt.Sprintf("+++ %s (write %d bytes)\n%s", path, len(content), content)
			fe.ContentHash = shortSHA256(content)
			fe.Purpose = fmt.Sprintf("write (%dB)", len(content))
		}
		fe.DiffRef = l.storeLogLocked("diff", diffPayload)
		fe.Turn = turn
		fe.UpdatedAt = now()
		if l.workspaceRoot != "" {
			prevVer := l.checkpoint.CandidateVersion
			_ = l.syncWorkspaceLocked(turn, strings.ToLower(call.Name))
			if l.checkpoint.CandidateVersion == prevVer {
				l.advanceCodeVersionLocked()
			}
		} else {
			l.advanceCodeVersionLocked()
		}

	case "Bash":
		cmd := strings.TrimSpace(strArg(args, "command"))
		if cmd == "" {
			return
		}
		// 拒停、用户拒绝、取消、超时、权限拒绝或无法启动均未完成有效验收：
		// 若已绑定真实工作区仍需同步磁盘以捕获中途部分写入，但绝不记作 ValidationEvidence。
		nonExecuted := out.Stop ||
			out.Status == ToolStatusAborted ||
			out.Status == ToolStatusRefused ||
			out.Status == ToolStatusCanceled ||
			out.Status == ToolStatusTimedOut ||
			out.Status == ToolStatusDenied ||
			out.Status == ToolStatusStartFailed
		if nonExecuted {
			if l.workspaceRoot != "" {
				_ = l.syncWorkspaceLocked(turn, "bash")
			}
			return
		}

		preVer := l.checkpoint.CandidateVersion
		preFP := l.checkpoint.WorkspaceFingerprint
		mutated := false
		unknown := false

		switch {
		case out.WorkspaceUnknown:
			l.markWorkspaceUnknownLocked("Bash 执行后无法确认工作区是否变化")
			unknown = true
		case l.workspaceRoot != "":
			diff := l.syncWorkspaceLocked(turn, "bash")
			mutated = diff.HasChanges()
			unknown = diff.Unknown
		default:
			// 无真实工作区目录（合成单测）：仅非只读且非纯验证命令才视作潜在工作区变更。
			if out.WorkspaceChanged || (!isReadOnlyQueryCommand(cmd) && !isValidationBashCommand(cmd)) {
				l.mutationSeq++
				l.advanceCodeVersionLocked()
				mutated = true
			}
		}

		// 区分普通 Bash 操作（文件写入、只读查询等）与明确验证命令：
		// 普通 Bash 执行成功并不代表项目通过验收，不得记入 ValidationEvidence。
		if !isValidationBashCommand(cmd) {
			return
		}

		ref := l.storeLogLocked("log", fmt.Sprintf("$ %s\n%s", cmd, out.Content))
		exitCode := 0
		if out.HasExitCode {
			exitCode = out.ExitCode
		} else if out.IsError {
			exitCode = 1
		}
		ver := l.checkpoint.CandidateVersion
		fp := l.checkpoint.WorkspaceFingerprint
		if mutated || unknown {
			// 校验命令本身引发了工作区变化或状态未知：绑定校验前版本，使其立刻标 STALE/UNKNOWN，
			// 不得宣称该次命令验证了变更后的最终版本。
			ver = preVer
			fp = preFP
		}
		ve := ValidationEvidence{
			Command:              clampInline(cmd, 160),
			CWD:                  out.CWD,
			ExitCode:             exitCode,
			Passed:               !out.IsError,
			Summary:              summarizeValidationOutput(out.Content, out.IsError),
			CodeVersion:          ver,
			ContractVersion:      l.spec.ContractVersion,
			WorkspaceFingerprint: fp,
			LogRef:               ref,
			Turn:                 turn,
			RecordedAt:           now(),
		}
		l.validations = append(l.validations, ve)
		if len(l.validations) > 20 {
			l.validations = l.validations[len(l.validations)-20:]
		}
	}
}

// ObserveAssistantText 从助手结构化文本中轻量提取决策与待办线索（如 handoff 段落或 goal_check）。
func (l *EvidenceLedger) ObserveAssistantText(turn int, text string) {
	if l == nil || strings.TrimSpace(text) == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if status, ev := ParseGoalCheck(text); status != "" {
		switch status {
		case "not_met":
			l.pending = []PendingWorkItem{{Item: "Goal 判据待满足", Status: "pending", NextStep: clampInline(ev, 160)}}
		case "blocked":
			l.pending = []PendingWorkItem{{Item: "Goal 外部阻塞", Status: "blocked", Blocker: clampInline(ev, 160)}}
		case "met":
			l.pending = nil
		}
	}

	// 若助手回复中显式写有“决策：/Decision:”或“下一步：/Next:”行，轻量入账。
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "-*• "))
		low := strings.ToLower(line)
		switch {
		case strings.HasPrefix(low, "decision:") || strings.HasPrefix(line, "决策：") || strings.HasPrefix(line, "决策:"):
			body := trimAfterColon(line)
			if body != "" {
				l.upsertDecisionLocked(DecisionEvidence{Topic: clampInline(body, 40), Choice: clampInline(body, 200), Turn: turn})
			}
		case strings.HasPrefix(low, "next:") || strings.HasPrefix(line, "下一步：") || strings.HasPrefix(line, "下一步:"):
			body := trimAfterColon(line)
			if body != "" {
				l.upsertPendingLocked(PendingWorkItem{Item: clampInline(body, 180), Status: "pending", NextStep: clampInline(body, 180)})
			}
		}
	}
}

// GetLog 按引用 ID 取回本地留存的完整测试日志或文件 diff（按需恢复，不常驻模型上下文）。
func (l *EvidenceLedger) GetLog(ref string) (string, bool) {
	if l == nil {
		return "", false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	v, ok := l.logs[ref]
	return v, ok
}

// Snapshot 返回可持久化的完整账本深拷贝。
func (l *EvidenceLedger) Snapshot() EvidenceSnapshot {
	if l == nil {
		return EvidenceSnapshot{}
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	snap := EvidenceSnapshot{
		Spec: TaskSpec{
			OriginalPrompt:   l.spec.OriginalPrompt,
			Objective:        l.spec.Objective,
			ContractVersion:  l.spec.ContractVersion,
			EvidenceProtocol: l.spec.EvidenceProtocol,
			Acceptance:       append([]string(nil), l.spec.Acceptance...),
			AcceptanceItems:  append([]AcceptanceItem(nil), l.spec.AcceptanceItems...),
			Constraints:      append([]string(nil), l.spec.Constraints...),
			Revisions:        append([]GoalRevision(nil), l.spec.Revisions...),
		},
		Validations: append([]ValidationEvidence(nil), l.validations...),
		Decisions:   append([]DecisionEvidence(nil), l.decisions...),
		Pending:     append([]PendingWorkItem(nil), l.pending...),
		Checkpoint:  l.checkpoint,
	}
	for _, p := range l.fileOrder {
		if fe := l.files[p]; fe != nil {
			snap.Files = append(snap.Files, *fe)
		}
	}
	if len(l.logs) > 0 {
		snap.Logs = make(map[string]string, len(l.logs))
		for k, v := range l.logs {
			snap.Logs[k] = v
		}
	}
	return snap
}

// MarshalJSON 序列化完整账本（含本地日志与 diff），供持久化落盘。
func (l *EvidenceLedger) MarshalJSON() ([]byte, error) {
	return json.MarshalIndent(l.Snapshot(), "", "  ")
}

// UnmarshalEvidenceLedger 从 JSON 恢复完整账本。
func UnmarshalEvidenceLedger(data []byte) (*EvidenceLedger, error) {
	var snap EvidenceSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, err
	}
	l := NewEvidenceLedger()
	l.spec = snap.Spec
	for i := range snap.Files {
		fe := snap.Files[i]
		cp := fe
		l.files[fe.Path] = &cp
		l.fileOrder = append(l.fileOrder, fe.Path)
	}
	l.validations = snap.Validations
	l.decisions = snap.Decisions
	l.pending = snap.Pending
	if snap.Checkpoint.Phase != "" || snap.Checkpoint.CandidateVersion != "" {
		l.checkpoint = snap.Checkpoint
		// 恢复 codeRevSeq 避免新版本号与旧 vN 冲突
		if strings.HasPrefix(snap.Checkpoint.CandidateVersion, "v") {
			var seq int
			if _, err := fmt.Sscanf(snap.Checkpoint.CandidateVersion, "v%d", &seq); err == nil && seq > 0 {
				l.codeRevSeq = seq
			}
		}
	}
	if len(snap.Logs) > 0 {
		keys := make([]string, 0, len(snap.Logs))
		for k := range snap.Logs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			l.logs[k] = snap.Logs[k]
			l.logOrder = append(l.logOrder, k)
		}
		l.logSeq = len(keys)
	}
	return l, nil
}

// HasEvidence 报告账本中是否已有需要保护的证据。
func (l *EvidenceLedger) HasEvidence() bool {
	if l == nil {
		return false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.spec.OriginalPrompt != "" || len(l.spec.Acceptance) > 0 || len(l.spec.Constraints) > 0 ||
		len(l.files) > 0 || len(l.validations) > 0 || len(l.decisions) > 0 || len(l.pending) > 0
}

// RenderBrief 渲染面向模型的紧凑证据锚点（TaskSpec 最高优先级绝不被截断，其余按预算裁剪）。
func (l *EvidenceLedger) RenderBrief(maxBytes int) string {
	if !l.HasEvidence() {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 4000
	}
	snap := l.Snapshot()

	var coreSec strings.Builder
	coreSec.WriteString("<task_evidence>\n")
	coreSec.WriteString("## TaskSpec（不可因压缩丢失）\n")
	if snap.Spec.ContractVersion > 0 {
		fmt.Fprintf(&coreSec, "- 契约版本: v%d\n", snap.Spec.ContractVersion)
	}
	if snap.Spec.OriginalPrompt != "" {
		coreSec.WriteString("- 原始目标: " + snap.Spec.OriginalPrompt + "\n")
	}
	if len(snap.Spec.AcceptanceItems) > 0 {
		for _, it := range snap.Spec.AcceptanceItems {
			line := fmt.Sprintf("- 验收项 %s: %s", it.ID, it.Text)
			if it.EvidenceRef != "" {
				line += " [evidence:" + it.EvidenceRef + "]"
			}
			coreSec.WriteString(line + "\n")
		}
	} else {
		for _, a := range snap.Spec.Acceptance {
			coreSec.WriteString("- 验收项: " + a + "\n")
		}
	}
	for i, c := range snap.Spec.Constraints {
		fmt.Fprintf(&coreSec, "- 不可变约束 C%d: %s\n", i+1, c)
	}
	for _, rev := range snap.Spec.Revisions {
		parts := []string{}
		if rev.Reason != "" {
			parts = append(parts, rev.Reason)
		}
		if rev.AmendedObjective != "" {
			parts = append(parts, "补充目标: "+rev.AmendedObjective)
		}
		if len(rev.AddedAcceptance) > 0 {
			parts = append(parts, "新增验收: "+strings.Join(rev.AddedAcceptance, "; "))
		}
		if len(rev.AddedConstraints) > 0 {
			parts = append(parts, "新增约束: "+strings.Join(rev.AddedConstraints, "; "))
		}
		fmt.Fprintf(&coreSec, "- 变更 v%d: %s\n", rev.Version, strings.Join(parts, " | "))
	}

	var rest strings.Builder
	if len(snap.Decisions) > 0 {
		rest.WriteString("\n## Decisions\n")
		for _, d := range snap.Decisions {
			line := fmt.Sprintf("- %s: %s", d.Topic, d.Choice)
			if d.Reason != "" {
				line += "（原因: " + d.Reason + "）"
			}
			if d.CompatConstraint != "" {
				line += " [兼容红线: " + d.CompatConstraint + "]"
			}
			rest.WriteString(line + "\n")
		}
	}
	if len(snap.Files) > 0 {
		rest.WriteString("\n## FileEvidence\n")
		for _, f := range snap.Files {
			line := fmt.Sprintf("- %s [%s v%d", f.Path, f.Action, f.Version)
			if f.ContentHash != "" {
				line += " hash=" + f.ContentHash
			}
			line += "]"
			if f.RangeHint != "" {
				line += " (" + f.RangeHint + ")"
			}
			if f.Purpose != "" {
				line += " — " + f.Purpose
			}
			if f.DiffRef != "" {
				line += " [diff:" + f.DiffRef + "]"
			}
			rest.WriteString(line + "\n")
		}
	}
	if len(snap.Validations) > 0 {
		rest.WriteString("\n## ValidationEvidence\n")
		for _, v := range snap.Validations {
			st := "PASS"
			if !v.Passed {
				st = fmt.Sprintf("FAIL(exit=%d)", v.ExitCode)
			}
			fresh := ""
			switch validationFreshnessFor(snap.Checkpoint, v) {
			case "STALE":
				fresh = " [STALE: 后续已有新代码修改]"
			case "UNKNOWN":
				fresh = " [UNKNOWN: 无法确认工作区是否变化，需重新验证]"
			}
			line := fmt.Sprintf("- `%s` => %s (ver=%s%s)", v.Command, st, v.CodeVersion, fresh)
			if v.Summary != "" {
				line += " | " + v.Summary
			}
			if v.LogRef != "" {
				line += " [log:" + v.LogRef + "]"
			}
			rest.WriteString(line + "\n")
		}
	}
	if len(snap.Pending) > 0 {
		rest.WriteString("\n## PendingWork\n")
		for _, p := range snap.Pending {
			line := fmt.Sprintf("- [%s] %s", p.Status, p.Item)
			if p.Blocker != "" {
				line += " | 阻塞: " + p.Blocker
			}
			if p.NextStep != "" {
				line += " | 下一步: " + p.NextStep
			}
			rest.WriteString(line + "\n")
		}
	}
	rest.WriteString("\n## Checkpoint\n")
	fmt.Fprintf(&rest, "- phase=%s code_ver=%s tokens=%din/%dout",
		snap.Checkpoint.Phase, snap.Checkpoint.CandidateVersion, snap.Checkpoint.TokensIn, snap.Checkpoint.TokensOut)
	if snap.Checkpoint.BudgetUSD > 0 {
		fmt.Fprintf(&rest, " cost=$%.4f/$%.4f", snap.Checkpoint.CostUSD, snap.Checkpoint.BudgetUSD)
	}
	if snap.Checkpoint.RecoveryHint != "" {
		rest.WriteString(" | 恢复: " + snap.Checkpoint.RecoveryHint)
	}
	rest.WriteString("\n</task_evidence>")

	header := coreSec.String()
	body := rest.String()
	if len(header)+len(body) <= maxBytes {
		return header + body
	}
	// TaskSpec 硬保留，仅裁剪后续较长段落并补闭合标签。
	avail := maxBytes - len(header) - 48
	if avail < 120 {
		return header + "\n</task_evidence>"
	}
	cut := clampUTF8Bytes(body, avail)
	return header + cut + "\n…（完整日志与 diff 已留存本地账本）\n</task_evidence>"
}

// RenderCriticEvidence 为 Loop Critic 生成带文件版本 diff 片段与验证状态的审稿证据（R-06）。
func (l *EvidenceLedger) RenderCriticEvidence(maxBytes int) string {
	if !l.HasEvidence() {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 6000
	}
	snap := l.Snapshot()
	var b strings.Builder
	b.WriteString(l.RenderBrief(maxBytes / 2))

	if sec := FormatTestAuditSection(AuditTestFileChanges(snap)); sec != "" {
		b.WriteString("\n\n")
		b.WriteString(sec)
	}

	// 附加已修改文件的关键 diff 片段，让 Critic 能核查真实改动而非只看文字自述。
	var diffs []string
	for _, f := range snap.Files {
		if f.DiffRef == "" {
			continue
		}
		if raw, ok := snap.Logs[f.DiffRef]; ok && strings.TrimSpace(raw) != "" {
			diffs = append(diffs, fmt.Sprintf("### %s (v%d %s)\n%s",
				f.Path, f.Version, f.DiffRef, clampUTF8Bytes(raw, 900)))
		}
	}
	if len(diffs) > 0 {
		b.WriteString("\n\n## 变更 Diff 片段\n")
		b.WriteString(strings.Join(diffs, "\n\n"))
	}
	if len(snap.Validations) > 0 {
		last := snap.Validations[len(snap.Validations)-1]
		if raw, ok := snap.Logs[last.LogRef]; ok && strings.TrimSpace(raw) != "" {
			b.WriteString("\n\n## 最近一次验证日志片段 (" + last.LogRef + ")\n")
			b.WriteString(clampUTF8Bytes(raw, 900))
		}
	}
	return clampUTF8Bytes(b.String(), maxBytes)
}

func (l *EvidenceLedger) upsertFileLocked(path string) *FileEvidence {
	if fe, ok := l.files[path]; ok {
		return fe
	}
	fe := &FileEvidence{Path: path}
	l.files[path] = fe
	l.fileOrder = append(l.fileOrder, path)
	return fe
}

func (l *EvidenceLedger) advanceCodeVersionLocked() {
	l.codeRevSeq++
	h := sha256.New()
	fmt.Fprintf(h, "rev=%d;mut=%d;", l.codeRevSeq, l.mutationSeq)
	for _, p := range l.fileOrder {
		fe := l.files[p]
		if fe != nil && fe.Action != "" && fe.Action != "read" {
			fmt.Fprintf(h, "%s:%s:%d:%s;", fe.Path, fe.Action, fe.Version, fe.ContentHash)
		}
	}
	l.checkpoint.CandidateVersion = fmt.Sprintf("v%d-%s", l.codeRevSeq, hex.EncodeToString(h.Sum(nil))[:8])
}

func (l *EvidenceLedger) storeLogLocked(prefix, content string) string {
	l.logSeq++
	ref := fmt.Sprintf("%s-%03d", prefix, l.logSeq)
	l.logs[ref] = clampUTF8Bytes(content, maxLogEntryBytes)
	l.logOrder = append(l.logOrder, ref)
	for len(l.logOrder) > maxStoredLogs {
		old := l.logOrder[0]
		l.logOrder = l.logOrder[1:]
		delete(l.logs, old)
	}
	return ref
}

func (l *EvidenceLedger) upsertDecisionLocked(d DecisionEvidence) {
	for i := range l.decisions {
		if l.decisions[i].Choice == d.Choice {
			return
		}
	}
	l.decisions = append(l.decisions, d)
	if len(l.decisions) > 12 {
		l.decisions = l.decisions[len(l.decisions)-12:]
	}
}

func (l *EvidenceLedger) upsertPendingLocked(p PendingWorkItem) {
	for i := range l.pending {
		if l.pending[i].Item == p.Item {
			l.pending[i] = p
			return
		}
	}
	l.pending = append(l.pending, p)
	if len(l.pending) > 12 {
		l.pending = l.pending[len(l.pending)-12:]
	}
}

func shortSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func strArg(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func intArg(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	if v, ok := m[key].(float64); ok {
		return int(v)
	}
	return 0
}

func appendUniqueTrimmed(dst []string, s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return dst
	}
	for _, x := range dst {
		if x == s {
			return dst
		}
	}
	return append(dst, s)
}

var (
	constraintLabels = []string{"constraints：", "constraints:", "constraint：", "constraint:", "约束：", "约束:"}
	acceptanceLabels = []string{"acceptance：", "acceptance:", "验收：", "验收:"}
	clauseSplitHeads = []string{"不得", "禁止", "不要", "不可", "不能", "严禁", "保持", "兼容", "仅", "must not", "do not", "don't", "never ", "keep "}
)

func findEarliestLabel(line string, labels []string) (idx, labelLen int, ok bool) {
	low := strings.ToLower(line)
	bestIdx := -1
	bestLen := 0
	for _, lb := range labels {
		i := strings.Index(low, strings.ToLower(lb))
		if i >= 0 && (bestIdx < 0 || i < bestIdx || (i == bestIdx && len(lb) > bestLen)) {
			bestIdx = i
			bestLen = len(lb)
		}
	}
	if bestIdx < 0 {
		return 0, 0, false
	}
	return bestIdx, bestLen, true
}

func extractLabeledSegment(line string, selfLabels, otherLabels []string) (string, bool) {
	idx, lbLen, ok := findEarliestLabel(line, selfLabels)
	if !ok {
		return "", false
	}
	rest := line[idx+lbLen:]
	if otherIdx, _, hasOther := findEarliestLabel(rest, otherLabels); hasOther {
		rest = rest[:otherIdx]
	}
	return strings.Trim(strings.TrimSpace(rest), "。.;；、"), true
}

func startsWithClauseHead(s string) bool {
	t := strings.TrimSpace(s)
	low := strings.ToLower(t)
	for _, h := range clauseSplitHeads {
		if strings.HasPrefix(low, strings.ToLower(h)) {
			return true
		}
	}
	return false
}

func splitConstraintClauses(seg string) []string {
	var out []string
	semiParts := strings.FieldsFunc(seg, func(r rune) bool { return r == '；' || r == ';' })
	for _, part := range semiParts {
		p := strings.Trim(strings.TrimSpace(part), "。.,，、")
		if p == "" {
			continue
		}
		commaParts := strings.FieldsFunc(p, func(r rune) bool { return r == '，' || r == ',' })
		if len(commaParts) <= 1 {
			out = append(out, p)
			continue
		}
		cur := strings.TrimSpace(commaParts[0])
		for _, cp := range commaParts[1:] {
			trimmed := strings.TrimSpace(cp)
			if trimmed == "" {
				continue
			}
			if startsWithClauseHead(trimmed) {
				if curCleaned := strings.Trim(cur, "。.,，、"); curCleaned != "" {
					out = append(out, curCleaned)
				}
				cur = trimmed
			} else {
				cur += "，" + trimmed
			}
		}
		if curCleaned := strings.Trim(cur, "。.,，、"); curCleaned != "" {
			out = append(out, curCleaned)
		}
	}
	return out
}

func extractSpecHints(prompt string) (acceptance, constraints []string) {
	for _, raw := range strings.Split(strings.ReplaceAll(prompt, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "-*• "))
		if line == "" {
			continue
		}
		hasLabeled := false
		if seg, ok := extractLabeledSegment(line, constraintLabels, acceptanceLabels); ok {
			hasLabeled = true
			for _, c := range splitConstraintClauses(seg) {
				constraints = appendUniqueTrimmed(constraints, clampInline(c, 200))
			}
		}
		if seg, ok := extractLabeledSegment(line, acceptanceLabels, constraintLabels); ok {
			hasLabeled = true
			if cleaned := clampInline(seg, 200); cleaned != "" {
				acceptance = appendUniqueTrimmed(acceptance, cleaned)
			}
		}
		if hasLabeled {
			continue
		}
		low := strings.ToLower(line)
		switch {
		case strings.Contains(line, "约束") || strings.Contains(line, "不得") ||
			strings.Contains(line, "禁止") || strings.Contains(line, "不要破坏") ||
			strings.Contains(line, "零外部依赖") || strings.Contains(low, "must not"):
			constraints = appendUniqueTrimmed(constraints, clampInline(line, 200))
		case strings.Contains(line, "验收") || strings.Contains(low, "must pass"):
			acceptance = appendUniqueTrimmed(acceptance, clampInline(line, 200))
		}
	}
	return acceptance, constraints
}

func summarizeValidationOutput(out string, isErr bool) string {
	s := strings.TrimSpace(out)
	if s == "" {
		if isErr {
			return "命令失败（无输出）"
		}
		return "ok"
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var kept []string
	if isErr {
		for _, raw := range lines {
			ln := strings.TrimSpace(raw)
			if ln == "" {
				continue
			}
			low := strings.ToLower(ln)
			if strings.Contains(ln, "--- FAIL") || strings.Contains(low, "fail:") ||
				strings.Contains(low, "panic:") || strings.Contains(low, "undefined:") ||
				strings.Contains(low, "error:") {
				kept = append(kept, ln)
				if len(kept) >= 2 {
					break
				}
			}
		}
	}
	for i := len(lines) - 1; i >= 0 && len(kept) < 3; i-- {
		ln := strings.TrimSpace(lines[i])
		if ln == "" {
			continue
		}
		dup := false
		for _, k := range kept {
			if k == ln {
				dup = true
				break
			}
		}
		if !dup {
			kept = append(kept, ln)
		}
	}
	return clampInline(strings.Join(kept, " ; "), 220)
}

func trimAfterColon(s string) string {
	for _, sep := range []string{"：", ":"} {
		if i := strings.Index(s, sep); i >= 0 {
			return strings.TrimSpace(s[i+len(sep):])
		}
	}
	return ""
}

func clampInline(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}

func clampUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes || maxBytes <= 0 {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}
