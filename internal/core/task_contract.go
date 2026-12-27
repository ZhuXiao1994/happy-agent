package core

// 本文件实现 v1.14 阶段 B 的任务契约标准化、默认 R1、不可变约束与中途修订版本化逻辑。
// 独立于 checkpoint.go 与 loop.go，保持零外部依赖与所有旧 JSON schema 100% 向后兼容。

import (
	"fmt"
	"strings"
	"time"
)

// VerificationRequirement.Kind 取值：显式区分程序化验证种类，避免构建/检查冒充测试。
const (
	VerifyKindUnknown = "unknown"
	VerifyKindTest    = "test"
	VerifyKindBuild   = "build"
	VerifyKindCheck   = "check"
)

// VerificationRequirement 描述一条验收项的结构化程序化验证要求。
type VerificationRequirement struct {
	RawText       string   `json:"raw_text"`
	Kind          string   `json:"kind,omitempty"`
	Command       string   `json:"command,omitempty"`
	CommandFamily string   `json:"command_family,omitempty"`
	Root          string   `json:"root,omitempty"`
	Scope         []string `json:"scope,omitempty"`
	ExactCommand  bool     `json:"exact_command,omitempty"`
	RequireExit0  bool     `json:"require_exit0,omitempty"`
	RequireLogRef bool     `json:"require_log_ref,omitempty"`
}

// AcceptanceItem 描述单条必达验收项及其稳定 ID 与证据引用。
type AcceptanceItem struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Required bool   `json:"required"`
	// Verification 显式区分验证类型："programmatic"（必须真实运行测试/构建/检查）| "review"（人工/文档审查）。
	Verification string                    `json:"verification,omitempty"`
	Requirement  *VerificationRequirement  `json:"requirement,omitempty"`
	Requirements []VerificationRequirement `json:"requirements,omitempty"`
	Status       string                    `json:"status,omitempty"`       // "" | "met" | "unmet" | "unknown" | "blocked"
	EvidenceRef  string                    `json:"evidence_ref,omitempty"` // log_ref / diff_ref / review ref
}

// populateAcceptanceRequirements 为程序化验收项补齐结构化 Requirements 列表，并保持旧 Requirement 字段兼容。
func populateAcceptanceRequirements(it *AcceptanceItem) {
	if it == nil || it.Verification != AcceptanceVerifyProgrammatic {
		return
	}
	if len(it.Requirements) == 0 {
		if it.Requirement != nil {
			// 旧数据缺 Kind/Root 时从原始文本重新解析，恢复验证种类及被遗漏的并列命令。
			if strings.TrimSpace(it.Requirement.Kind) == "" && strings.TrimSpace(it.Requirement.Root) == "" && strings.TrimSpace(it.Text) != "" {
				it.Requirements = parseVerificationRequirements(it.Text)
			} else {
				req := *it.Requirement
				if strings.TrimSpace(req.Kind) == "" {
					req.Kind = inferRequirementKind(req)
				}
				it.Requirements = []VerificationRequirement{req}
			}
		} else {
			it.Requirements = parseVerificationRequirements(it.Text)
		}
	} else {
		for i := range it.Requirements {
			if strings.TrimSpace(it.Requirements[i].Kind) == "" {
				it.Requirements[i].Kind = inferRequirementKind(it.Requirements[i])
			}
		}
	}
	if len(it.Requirements) > 0 {
		r := it.Requirements[0]
		it.Requirement = &r
	}
}

// GoalRevision 记录一次来自用户的显式目标修订，用于版本化追踪并使旧 PASS 失效。
type GoalRevision struct {
	Version          int       `json:"version"`
	Reason           string    `json:"reason,omitempty"`
	AmendedObjective string    `json:"amended_objective,omitempty"`
	AddedAcceptance  []string  `json:"added_acceptance,omitempty"`
	AddedConstraints []string  `json:"added_constraints,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// NormalizeTaskSpec 规范化任务契约并确保：
//  1. OriginalPrompt 完整保留（不被摘要替代）；
//  2. Objective 缺失时默认等于 OriginalPrompt；
//  3. 只要存在目标或原文，AcceptanceItems 至少包含 R1（Required=true），避免空清单误判 PASS；
//  4. 已有条目 ID / Status / EvidenceRef 原样保留，Constraints 去重保序。
func NormalizeTaskSpec(spec TaskSpec) TaskSpec {
	spec.OriginalPrompt = strings.TrimSpace(spec.OriginalPrompt)
	spec.Objective = strings.TrimSpace(spec.Objective)
	if spec.Objective == "" && spec.OriginalPrompt != "" {
		spec.Objective = spec.OriginalPrompt
	}

	// 去重 Constraints
	var cleanCons []string
	for _, c := range spec.Constraints {
		cleanCons = appendUniqueTrimmed(cleanCons, c)
	}
	spec.Constraints = cleanCons

	// 以已有 AcceptanceItems 为起点建立索引，保留 ID / Status / EvidenceRef
	existingByText := make(map[string]AcceptanceItem, len(spec.AcceptanceItems))
	items := make([]AcceptanceItem, 0, len(spec.AcceptanceItems)+len(spec.Acceptance)+1)
	seen := make(map[string]bool, len(spec.AcceptanceItems)+len(spec.Acceptance)+1)
	nextIdx := 1

	updateNextIdx := func(id string) {
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(strings.ToUpper(id)), "R%d", &n); err == nil && n >= nextIdx {
			nextIdx = n + 1
		}
	}
	for _, it := range spec.AcceptanceItems {
		txt := strings.TrimSpace(it.Text)
		if txt == "" {
			continue
		}
		it.Text = txt
		if strings.TrimSpace(it.ID) == "" {
			it.ID = fmt.Sprintf("R%d", nextIdx)
			nextIdx++
		} else {
			updateNextIdx(it.ID)
		}
		if !it.Required {
			it.Required = true
		}
		if strings.TrimSpace(it.Verification) == "" {
			it.Verification = classifyAcceptanceVerification(txt)
		}
		populateAcceptanceRequirements(&it)
		existingByText[txt] = it
		if !seen[txt] {
			seen[txt] = true
			items = append(items, it)
		}
	}

	// 确保 Objective 默认作为 R1 存在（若尚未收录任何条目）
	if spec.Objective != "" && !seen[spec.Objective] {
		r1 := AcceptanceItem{
			ID:           fmt.Sprintf("R%d", nextIdx),
			Text:         spec.Objective,
			Required:     true,
			Verification: classifyAcceptanceVerification(spec.Objective),
		}
		populateAcceptanceRequirements(&r1)
		if len(items) == 0 {
			r1.ID = "R1"
			if nextIdx <= 1 {
				nextIdx = 2
			}
			items = append(items, r1)
		} else {
			// 把缺失的 Objective 补在前面并保持已有项 ID 不变
			if existing, ok := existingByText[spec.Objective]; ok {
				r1 = existing
			} else {
				nextIdx++
			}
			items = append([]AcceptanceItem{r1}, items...)
		}
		seen[spec.Objective] = true
	}

	// 合并 Acceptance 纯文本列表中的其余唯一条目
	for _, raw := range spec.Acceptance {
		txt := strings.TrimSpace(raw)
		if txt == "" || seen[txt] {
			continue
		}
		seen[txt] = true
		it := AcceptanceItem{
			ID:           fmt.Sprintf("R%d", nextIdx),
			Text:         txt,
			Required:     true,
			Verification: classifyAcceptanceVerification(txt),
		}
		populateAcceptanceRequirements(&it)
		items = append(items, it)
		nextIdx++
	}

	spec.AcceptanceItems = items
	cleanAcc := make([]string, 0, len(items))
	for _, it := range items {
		cleanAcc = append(cleanAcc, it.Text)
	}
	spec.Acceptance = cleanAcc

	// 默认版本号为 1（仅在有实际契约内容时）
	if spec.ContractVersion <= 0 && (spec.OriginalPrompt != "" || spec.Objective != "" || len(spec.Acceptance) > 0 || len(spec.Constraints) > 0) {
		spec.ContractVersion = 1
	}
	return spec
}

// ApplyGoalRevision 应用一次来自用户的显式目标修订：
//   - 绝不删除或弱化 OriginalPrompt 或既有验收项/约束；
//   - 递增 ContractVersion 并记录 GoalRevision；
//   - 返回更新后的 TaskSpec 以及是否实际发生了变更。
func ApplyGoalRevision(spec TaskSpec, reason, amendObjective string, addAcceptance, addConstraints []string) (TaskSpec, bool) {
	reason = strings.TrimSpace(reason)
	amendObjective = strings.TrimSpace(amendObjective)

	var addedAcc []string
	var addedCons []string
	for _, a := range addAcceptance {
		addedAcc = appendUniqueTrimmed(addedAcc, a)
	}
	for _, c := range addConstraints {
		addedCons = appendUniqueTrimmed(addedCons, c)
	}
	if amendObjective == "" && len(addedAcc) == 0 && len(addedCons) == 0 {
		return spec, false
	}

	spec = NormalizeTaskSpec(spec)
	if spec.ContractVersion <= 0 {
		spec.ContractVersion = 1
	}
	spec.ContractVersion++

	nextIdx := 1
	for _, it := range spec.AcceptanceItems {
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(strings.ToUpper(it.ID)), "R%d", &n); err == nil && n >= nextIdx {
			nextIdx = n + 1
		}
	}
	hasAcc := func(txt string) bool {
		for _, it := range spec.AcceptanceItems {
			if it.Text == txt {
				return true
			}
		}
		return false
	}

	var recAddedAcc []string
	if amendObjective != "" && !hasAcc(amendObjective) {
		it := AcceptanceItem{
			ID:           fmt.Sprintf("R%d", nextIdx),
			Text:         amendObjective,
			Required:     true,
			Verification: classifyAcceptanceVerification(amendObjective),
		}
		populateAcceptanceRequirements(&it)
		spec.AcceptanceItems = append(spec.AcceptanceItems, it)
		spec.Acceptance = append(spec.Acceptance, amendObjective)
		nextIdx++
	}
	for _, a := range addedAcc {
		if hasAcc(a) {
			continue
		}
		it := AcceptanceItem{
			ID:           fmt.Sprintf("R%d", nextIdx),
			Text:         a,
			Required:     true,
			Verification: classifyAcceptanceVerification(a),
		}
		populateAcceptanceRequirements(&it)
		spec.AcceptanceItems = append(spec.AcceptanceItems, it)
		spec.Acceptance = append(spec.Acceptance, a)
		recAddedAcc = append(recAddedAcc, a)
		nextIdx++
	}

	var recAddedCons []string
	prevConsLen := len(spec.Constraints)
	for _, c := range addedCons {
		before := len(spec.Constraints)
		spec.Constraints = appendUniqueTrimmed(spec.Constraints, c)
		if len(spec.Constraints) > before {
			recAddedCons = append(recAddedCons, c)
		}
	}
	_ = prevConsLen

	spec.Revisions = append(spec.Revisions, GoalRevision{
		Version:          spec.ContractVersion,
		Reason:           reason,
		AmendedObjective: amendObjective,
		AddedAcceptance:  recAddedAcc,
		AddedConstraints: recAddedCons,
		UpdatedAt:        now(),
	})
	return spec, true
}

// buildGoalRevisionPrompt 为恢复后需要执行的新目标修订生成清晰的提示词。
func buildGoalRevisionPrompt(spec TaskSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "用户显式修订了任务目标（契约版本 v%d）。原有目标与约束保持有效，旧版 PASS 已失效，请按最新契约完成实现并重新验证。\n", spec.ContractVersion)
	if len(spec.Revisions) > 0 {
		last := spec.Revisions[len(spec.Revisions)-1]
		if last.Reason != "" {
			fmt.Fprintf(&b, "修订原因：%s\n", last.Reason)
		}
		if last.AmendedObjective != "" {
			fmt.Fprintf(&b, "补充目标：%s\n", last.AmendedObjective)
		}
		if len(last.AddedAcceptance) > 0 {
			b.WriteString("新增必达验收项：\n")
			for _, a := range last.AddedAcceptance {
				fmt.Fprintf(&b, "- %s\n", a)
			}
		}
		if len(last.AddedConstraints) > 0 {
			b.WriteString("新增不可变约束：\n")
			for _, c := range last.AddedConstraints {
				fmt.Fprintf(&b, "- %s\n", c)
			}
		}
	}
	b.WriteString("\n最新验收清单：\n")
	for _, it := range spec.AcceptanceItems {
		fmt.Fprintf(&b, "- %s: %s\n", it.ID, it.Text)
	}
	if len(spec.Constraints) > 0 {
		b.WriteString("\n不可变约束：\n")
		for i, c := range spec.Constraints {
			fmt.Fprintf(&b, "- C%d: %s\n", i+1, c)
		}
	}
	return b.String()
}
