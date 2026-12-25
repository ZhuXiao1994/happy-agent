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
	OriginalPrompt string   `json:"original_prompt"`
	Acceptance     []string `json:"acceptance,omitempty"`
	Constraints    []string `json:"constraints,omitempty"`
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
	Command     string    `json:"command"`
	CWD         string    `json:"cwd,omitempty"`
	ExitCode    int       `json:"exit_code"`
	Passed      bool      `json:"passed"`
	Summary     string    `json:"summary"`
	CodeVersion string    `json:"code_version"`
	LogRef      string    `json:"log_ref,omitempty"`
	Turn        int       `json:"turn"`
	RecordedAt  time.Time `json:"recorded_at"`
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
	Phase            string  `json:"phase"`
	CandidateVersion string  `json:"candidate_version"`
	TokensIn         int     `json:"tokens_in"`
	TokensOut        int     `json:"tokens_out"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
	BudgetUSD        float64 `json:"budget_usd,omitempty"`
	RecoveryHint     string  `json:"recovery_hint,omitempty"`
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
	mu          sync.RWMutex
	spec        TaskSpec
	files       map[string]*FileEvidence
	fileOrder   []string
	validations []ValidationEvidence
	decisions   []DecisionEvidence
	pending     []PendingWorkItem
	checkpoint  TaskCheckpoint
	logs        map[string]string
	logOrder    []string
	logSeq      int
	codeRevSeq  int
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
	l.files = map[string]*FileEvidence{}
	l.fileOrder = nil
	l.validations = nil
	l.decisions = nil
	l.pending = nil
	l.logs = map[string]string{}
	l.logOrder = nil
	l.logSeq = 0
	l.codeRevSeq = 0
	l.checkpoint = TaskCheckpoint{
		Phase:            "init",
		CandidateVersion: "v0",
		RecoveryHint:     "可按文件列表与 log_ref 复核最新状态并重跑验证命令",
	}
}

// SetTaskSpec 显式设置任务规格（原始目标、验收项与不可变约束）。
func (l *EvidenceLedger) SetTaskSpec(spec TaskSpec) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if strings.TrimSpace(spec.OriginalPrompt) != "" {
		l.spec.OriginalPrompt = strings.TrimSpace(spec.OriginalPrompt)
	}
	for _, a := range spec.Acceptance {
		l.spec.Acceptance = appendUniqueTrimmed(l.spec.Acceptance, a)
	}
	for _, c := range spec.Constraints {
		l.spec.Constraints = appendUniqueTrimmed(l.spec.Constraints, c)
	}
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
	if l.spec.OriginalPrompt == "" {
		l.spec.OriginalPrompt = clampInline(p, 600)
	}
	acc, cons := extractSpecHints(p)
	for _, a := range acc {
		l.spec.Acceptance = appendUniqueTrimmed(l.spec.Acceptance, a)
	}
	for _, c := range cons {
		l.spec.Constraints = appendUniqueTrimmed(l.spec.Constraints, c)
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
		l.advanceCodeVersionLocked()

	case "Bash":
		cmd := strings.TrimSpace(strArg(args, "command"))
		if cmd == "" {
			return
		}
		ref := l.storeLogLocked("log", fmt.Sprintf("$ %s\n%s", cmd, out.Content))
		exitCode := 0
		if out.HasExitCode {
			exitCode = out.ExitCode
		} else if out.IsError {
			exitCode = 1
		}
		ve := ValidationEvidence{
			Command:     clampInline(cmd, 160),
			ExitCode:    exitCode,
			Passed:      !out.IsError,
			Summary:     summarizeValidationOutput(out.Content, out.IsError),
			CodeVersion: l.checkpoint.CandidateVersion,
			LogRef:      ref,
			Turn:        turn,
			RecordedAt:  now(),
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
			OriginalPrompt: l.spec.OriginalPrompt,
			Acceptance:     append([]string(nil), l.spec.Acceptance...),
			Constraints:    append([]string(nil), l.spec.Constraints...),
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
	if snap.Spec.OriginalPrompt != "" {
		coreSec.WriteString("- 原始目标: " + snap.Spec.OriginalPrompt + "\n")
	}
	for _, a := range snap.Spec.Acceptance {
		coreSec.WriteString("- 验收项: " + a + "\n")
	}
	for _, c := range snap.Spec.Constraints {
		coreSec.WriteString("- 不可变约束: " + c + "\n")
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
		curVer := snap.Checkpoint.CandidateVersion
		for _, v := range snap.Validations {
			st := "PASS"
			if !v.Passed {
				st = fmt.Sprintf("FAIL(exit=%d)", v.ExitCode)
			}
			stale := ""
			if curVer != "" && v.CodeVersion != "" && v.CodeVersion != curVer {
				stale = " [STALE: 后续已有新代码修改]"
			}
			line := fmt.Sprintf("- `%s` => %s (ver=%s%s)", v.Command, st, v.CodeVersion, stale)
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
	fmt.Fprintf(h, "rev=%d;", l.codeRevSeq)
	for _, p := range l.fileOrder {
		fe := l.files[p]
		if fe != nil && (fe.Action == "edit" || fe.Action == "write") {
			fmt.Fprintf(h, "%s:%d:%s;", fe.Path, fe.Version, fe.ContentHash)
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

func extractSpecHints(prompt string) (acceptance, constraints []string) {
	for _, raw := range strings.Split(strings.ReplaceAll(prompt, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "-*• "))
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		switch {
		case strings.Contains(line, "约束") || strings.Contains(line, "不得") ||
			strings.Contains(line, "禁止") || strings.Contains(line, "不要破坏") ||
			strings.Contains(line, "零外部依赖") || strings.Contains(low, "must not") ||
			strings.Contains(low, "constraint:"):
			constraints = appendUniqueTrimmed(constraints, clampInline(line, 200))
		case strings.Contains(line, "验收") || strings.Contains(low, "acceptance:") ||
			strings.Contains(low, "must pass"):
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
	for i := len(lines) - 1; i >= 0 && len(kept) < 3; i-- {
		ln := strings.TrimSpace(lines[i])
		if ln != "" {
			kept = append([]string{ln}, kept...)
		}
	}
	return clampInline(strings.Join(kept, " ; "), 180)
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
