package core

// 本文件实现 v1.14.1 的统一验收判定闸门（P0-01 / P0-02）：
//   - Judge 自报 verdict 只是候选结论，PASS 必须通过程序级一致性校验；
//   - MUST（issues）、逐项 criteria、程序验证证据与 verdict 自相矛盾时，依据实际证据降级；
//   - 新版证据协议（EvidenceProtocol >= 2）要求 R1..Rn / C1..Cn 逐项覆盖，并要求需要程序验证的
//     条目具备当前版本真实 Check/工具验证证据（命令、退出码、版本、工作区指纹与日志引用）；
//   - 旧协议（历史检查点缺省为 0）只做防矛盾校验，绝不静默升级成新版证据级 PASS。
// 全程为确定性纯函数，不新增模型调用或新引擎。

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// currentEvidenceProtocol 是当前版本的任务契约证据协议版本。
const currentEvidenceProtocol = 2

// newTaskEvidenceProtocol 仅在真正的新任务上启用新证据协议；旧协议/同任务续跑返回 0（保留原协议）。
func newTaskEvidenceProtocol(newTask bool) int {
	if newTask {
		return currentEvidenceProtocol
	}
	return 0
}

// AcceptanceItem.Verification 的取值：显式区分程序化验证与人工/文档审查。
const (
	AcceptanceVerifyReview       = "review"
	AcceptanceVerifyProgrammatic = "programmatic"
)

// criteriaEntry 是 Judge criteria 单条解析结果。
type criteriaEntry struct {
	ID     string
	Status string // PASS | FAIL | UNKNOWN | BLOCKED
	Raw    string
	Refs   []string
}

// PassGateResult 是统一验收闸门的判定结果。
type PassGateResult struct {
	Verdict  string            // PASS | FAIL | UNKNOWN | BLOCKED
	Issues   []string          // 降级时保留的 MUST 问题（FAIL）
	Summary  string            // 降级后的总结/理由
	Statuses map[string]string // R#/C# -> met | unmet | unknown | blocked
	Evidence map[string]string // R#/C# -> 证据引用（log-ref 等）
}

var (
	criteriaIDRe     = regexp.MustCompile(`(?i)^([RC])\s*(\d+)\b`)
	criteriaRefRe    = regexp.MustCompile(`(?i)\[(?:log|evidence|diff)\s*[:：]\s*([^\]]+)\]`)
	criteriaStatuses = []struct {
		key string
		tok string
	}{
		{"FAIL", "FAIL"}, {"UNKNOWN", "UNKNOWN"}, {"BLOCKED", "BLOCKED"}, {"PASS", "PASS"},
		{"未通过", "FAIL"}, {"不通过", "FAIL"}, {"失败", "FAIL"}, {"未满足", "FAIL"},
		{"未验证", "UNKNOWN"}, {"未知", "UNKNOWN"}, {"证据不足", "UNKNOWN"},
		{"受阻", "BLOCKED"}, {"阻塞", "BLOCKED"},
		{"通过", "PASS"}, {"满足", "PASS"}, {"达标", "PASS"},
	}
)

// itemRequiresProgrammatic 判断一条验收项文本是否显式要求程序化验证（测试/构建/检查必须真实运行并通过）。
func itemRequiresProgrammatic(text string) bool {
	if requiredCommandHint(text) != "" {
		return true
	}
	low := strings.ToLower(text)
	if low == "" {
		return false
	}
	return programmaticRequirementPatterns[0].MatchString(text) ||
		programmaticRequirementPatterns[1].MatchString(text) ||
		programmaticRequirementPatterns[2].MatchString(text) ||
		programmaticRequirementPatterns[3].MatchString(text)
}

var programmaticRequirementPatterns = []*regexp.Regexp{
	// 运行/执行/跑 测试
	regexp.MustCompile(`(?i)(运行|执行|跑通|跑|run|running|execute)\s*[^\n。；;]{0,16}(测试|单测|单元测试|test|tests|test suite)`),
	// 测试/单测 必须(运行/通过)
	regexp.MustCompile(`(?i)(测试|单测|单元测试|tests?|test suite)\s*[^\n。；;]{0,12}(必须|需要|要|需|must|should|need to|has to)?\s*[^\n。；;]{0,8}(运行|执行|通过|全绿|pass|run)`),
	// 确保/保证/验证 测试/构建 通过
	regexp.MustCompile(`(?i)(ensure|make sure|确保|保证|验证)[^\n。；;]{0,24}(测试|单测|tests?|build|构建)[^\n。；;]{0,16}(通过|全绿|pass|succeed)`),
	// must run/pass tests
	regexp.MustCompile(`(?i)(must|should|need to)\s+(run|execute|pass|succeed)\s*[^\n。；;]{0,40}(tests?|go test|pytest|build|测试)`),
}

// requiredCommandHint 从验收项文本中提取明确提到的命令族；未提及则返回空（任意当前有效验证均可）。
func requiredCommandHint(text string) string {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "go test"):
		return "go test"
	case strings.Contains(low, "pytest") || strings.Contains(low, "py.test"):
		return "pytest"
	case strings.Contains(low, "npm test") || strings.Contains(low, "npm run test"):
		return "npm"
	case strings.Contains(low, "pnpm test") || strings.Contains(low, "pnpm run test"):
		return "pnpm"
	case strings.Contains(low, "yarn test") || strings.Contains(low, "yarn run test"):
		return "yarn"
	case strings.Contains(low, "cargo test"):
		return "cargo test"
	case strings.Contains(low, "cargo build"):
		return "cargo build"
	case strings.Contains(low, "make test"):
		return "make test"
	case strings.Contains(low, "go build"):
		return "go build"
	case strings.Contains(low, "go vet"):
		return "go vet"
	case strings.Contains(low, "dotnet test"):
		return "dotnet test"
	case strings.Contains(low, "mvn test"):
		return "mvn"
	case strings.Contains(low, "gradle test"):
		return "gradle"
	}
	return ""
}

// classifyAcceptanceVerification 为验收项标注验证类型（显式字段，不依赖告警字符串前缀）。
func classifyAcceptanceVerification(text string) string {
	if itemRequiresProgrammatic(text) {
		return AcceptanceVerifyProgrammatic
	}
	return AcceptanceVerifyReview
}

// parseCriteriaEntry 解析单条 criteria，如 "R1: PASS [log:log-1]"、"C2：FAIL 原因"。
func parseCriteriaEntry(raw string) (criteriaEntry, bool) {
	s := strings.TrimSpace(raw)
	for _, p := range []string{"- ", "* ", "• ", "· "} {
		if strings.HasPrefix(s, p) {
			s = strings.TrimSpace(s[len(p):])
			break
		}
	}
	m := criteriaIDRe.FindStringSubmatchIndex(s)
	if m == nil {
		return criteriaEntry{}, false
	}
	id := strings.ToUpper(strings.ReplaceAll(s[m[2]:m[3]], " ", "") + strings.TrimSpace(s[m[4]:m[5]]))
	rest := strings.TrimSpace(s[m[1]:])
	rest = strings.TrimLeft(rest, ":：=-—> \t")
	status := ""
	for _, st := range criteriaStatuses {
		if strings.HasPrefix(strings.ToUpper(rest), strings.ToUpper(st.key)) {
			status = st.tok
			break
		}
	}
	if status == "" {
		return criteriaEntry{ID: id, Raw: raw}, false
	}
	var refs []string
	for _, rm := range criteriaRefRe.FindAllStringSubmatch(s, -1) {
		for _, part := range strings.Split(rm[1], "/") {
			if p := strings.TrimSpace(part); p != "" {
				refs = append(refs, p)
			}
		}
	}
	return criteriaEntry{ID: id, Status: status, Raw: raw, Refs: refs}, true
}

// parseCriteria 解析全部 criteria，返回按 ID 归并结果、非法条目与冲突 ID。
func parseCriteria(raw []string, known map[string]bool) (map[string]criteriaEntry, []string, []string) {
	entries := map[string]criteriaEntry{}
	var malformed, conflicts []string
	for _, item := range raw {
		ent, ok := parseCriteriaEntry(item)
		if !ok {
			malformed = append(malformed, item)
			continue
		}
		if !known[ent.ID] {
			malformed = append(malformed, fmt.Sprintf("%s（未解析的验收项 ID）", item))
			continue
		}
		if prev, exists := entries[ent.ID]; exists {
			if prev.Status != ent.Status {
				conflicts = append(conflicts, fmt.Sprintf("%s 同时出现 %s 与 %s", ent.ID, prev.Status, ent.Status))
				continue
			}
			if len(ent.Refs) > 0 {
				prev.Refs = append(prev.Refs, ent.Refs...)
				entries[ent.ID] = prev
			}
			continue
		}
		entries[ent.ID] = ent
	}
	return entries, malformed, conflicts
}

// statusToAcceptance 把 criteria 判定映射到 AcceptanceItem.Status 字段值。
func statusToAcceptance(s string) string {
	switch s {
	case "PASS":
		return "met"
	case "FAIL":
		return "unmet"
	case "UNKNOWN":
		return "unknown"
	case "BLOCKED":
		return "blocked"
	default:
		return "unknown"
	}
}

// programmaticEvidenceRef 返回满足程序化验证要求的当前版本真实证据引用；
// 只认真实 CheckResult 或当前版本 ValidationEvidence（含退出码、日志与新鲜度），不认模型口头引用。
func programmaticEvidenceRef(ev EvidenceSnapshot, check *CheckResult, hint string) (string, bool) {
	cp := ev.Checkpoint
	if cp.WorkspaceUnknown {
		return "", false
	}
	curVer := cp.CandidateVersion
	curFP := cp.WorkspaceFingerprint
	hint = strings.ToLower(strings.TrimSpace(hint))
	if check != nil && check.Passed && check.Executed {
		verOK := curVer == "" || check.CodeVersion == "" || check.CodeVersion == curVer
		fpOK := curFP == "" || check.WorkspaceFingerprint == "" || check.WorkspaceFingerprint == curFP
		cmdOK := hint == "" || strings.Contains(strings.ToLower(check.Command), hint)
		if verOK && fpOK && cmdOK {
			ref := strings.TrimSpace(check.LogRef)
			if ref == "" {
				ref = "check:" + check.Command
			}
			return ref, true
		}
	}
	for i := len(ev.Validations) - 1; i >= 0; i-- {
		v := ev.Validations[i]
		if !v.Passed || v.ExitCode != 0 || strings.TrimSpace(v.LogRef) == "" {
			continue
		}
		if hint != "" && !strings.Contains(strings.ToLower(v.Command), hint) {
			continue
		}
		if _, ok := ev.Logs[v.LogRef]; !ok {
			continue
		}
		if validationFreshnessFor(cp, v) != "CURRENT" {
			continue
		}
		return v.LogRef, true
	}
	return "", false
}

func refsExistInEvidence(refs []string, ev EvidenceSnapshot) bool {
	if len(refs) == 0 {
		return true
	}
	for _, ref := range refs {
		if _, ok := ev.Logs[ref]; ok {
			continue
		}
		found := false
		for _, v := range ev.Validations {
			if v.LogRef == ref {
				found = true
				break
			}
		}
		if !found {
			for _, f := range ev.Files {
				if f.DiffRef == ref {
					found = true
					break
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// EvaluatePassGate 对 Judge 自报 PASS 做确定性校验，返回最终判定。
// spec 会先规范化（旧数据缺 AcceptanceItems 时补齐默认 R1），但不修改入参。
func EvaluatePassGate(spec TaskSpec, rev LoopReview, ev EvidenceSnapshot, check *CheckResult) PassGateResult {
	res := PassGateResult{Statuses: map[string]string{}, Evidence: map[string]string{}}
	if rev.Verdict != "PASS" {
		res.Verdict = rev.Verdict
		return res
	}
	res.Verdict = "PASS"
	spec = NormalizeTaskSpec(spec)
	strict := spec.EvidenceProtocol >= currentEvidenceProtocol

	known := map[string]bool{}
	itemsByID := map[string]AcceptanceItem{}
	explicitAcceptance := false
	for _, it := range spec.AcceptanceItems {
		id := strings.ToUpper(strings.TrimSpace(it.ID))
		known[id] = true
		itemsByID[id] = it
		implicit := id == "R1" && (strings.TrimSpace(it.Text) == strings.TrimSpace(spec.Objective) ||
			strings.TrimSpace(it.Text) == strings.TrimSpace(spec.OriginalPrompt))
		if !implicit {
			explicitAcceptance = true
		}
	}
	for i := range spec.Constraints {
		known[fmt.Sprintf("C%d", i+1)] = true
	}

	// 1) PASS 与非空 MUST（issues）不能同时成立；问题必须保留并进入下一轮修复。
	if must := nonEmptyTrimmed(rev.Issues); len(must) > 0 {
		res.Verdict = "FAIL"
		res.Issues = must
		res.Summary = "审稿判定为 PASS，但仍列出必须修复的问题（MUST），按实际证据降级为 FAIL"
		return finishPassGate(res, spec, nil)
	}

	// 2) 解析逐项 criteria。
	entries, malformed, conflicts := parseCriteria(rev.Criteria, known)
	if len(conflicts) > 0 {
		res.Verdict = "UNKNOWN"
		res.Issues = conflicts
		res.Summary = "criteria 存在自相矛盾：同一验收项给出冲突状态，不能 PASS"
		return finishPassGate(res, spec, entries)
	}
	if strict && len(malformed) > 0 {
		res.Verdict = "UNKNOWN"
		res.Issues = append([]string(nil), malformed...)
		res.Summary = "criteria 含非法或未解析的验收项结果，不能 PASS"
		return finishPassGate(res, spec, entries)
	}
	if !strict {
		// 旧协议：只对可解析条目的明确失败/未知做降级，不做覆盖与证据协议校验。
		res.Verdict, res.Issues = aggregateEntryFailures(entries, itemsByID, spec)
		if res.Verdict != "PASS" {
			res.Summary = firstNonEmptyText(strings.Join(res.Issues, "；"), "旧协议 criteria 与 PASS 不一致，降级")
		}
		return finishPassGate(res, spec, entries)
	}

	// 3) 逐项结果、覆盖与程序化证据（新版协议）：收集全部降级理由，
	//    优先级 FAIL > BLOCKED > UNKNOWN，任何一项不满足都不能 PASS。
	verdict := "PASS"
	var issues []string
	mergeVerdict := func(v string) {
		switch v {
		case "FAIL":
			verdict = "FAIL"
		case "BLOCKED":
			if verdict == "PASS" || verdict == "UNKNOWN" {
				verdict = "BLOCKED"
			}
		case "UNKNOWN":
			if verdict == "PASS" {
				verdict = "UNKNOWN"
			}
		}
	}
	if v, entryIssues := aggregateEntryFailures(entries, itemsByID, spec); v != "PASS" {
		mergeVerdict(v)
		issues = append(issues, entryIssues...)
	}

	// 逐项覆盖：Judge 给出 criteria 时必须完整覆盖 R1..Rn 与 C1..Cn；
	// 未给出任何 criteria 时，只有“无显式验收项且无程序验证要求”的纯审查任务可由 verdict 级 PASS 覆盖。
	if len(rev.Criteria) > 0 {
		var missing []string
		for _, it := range spec.AcceptanceItems {
			id := strings.ToUpper(strings.TrimSpace(it.ID))
			if it.Required && entries[id].Status == "" {
				missing = append(missing, id)
			}
		}
		for i := range spec.Constraints {
			id := fmt.Sprintf("C%d", i+1)
			if entries[id].Status == "" {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			mergeVerdict("UNKNOWN")
			issues = append(issues, "criteria 未逐项覆盖必达验收项/不可变约束："+strings.Join(missing, ", "))
		}
	} else if explicitAcceptance {
		mergeVerdict("UNKNOWN")
		issues = append(issues, "任务含显式验收项，但 Judge 未给出逐项 criteria 覆盖")
	}

	// 程序化验证要求：必须存在当前版本真实 Check 或 ValidationEvidence。
	var progItems []AcceptanceItem
	for _, it := range spec.AcceptanceItems {
		if !it.Required {
			continue
		}
		if it.Verification == AcceptanceVerifyProgrammatic || itemRequiresProgrammatic(it.Text) {
			progItems = append(progItems, it)
		}
	}
	anyProgEvidence := false
	for _, it := range progItems {
		hint := requiredCommandHint(it.Text)
		if ref, ok := programmaticEvidenceRef(ev, check, hint); ok {
			anyProgEvidence = true
			res.Evidence[strings.ToUpper(strings.TrimSpace(it.ID))] = ref
			continue
		}
		mergeVerdict("UNKNOWN")
		issues = append(issues, fmt.Sprintf("验收项 %s 明确要求程序化验证，但缺少当前版本真实执行证据（命令/退出码/版本/日志）", it.ID))
	}
	if check != nil {
		if _, ok := programmaticEvidenceRef(ev, check, ""); ok {
			anyProgEvidence = true
		} else {
			mergeVerdict("UNKNOWN")
			issues = append(issues, "已配置程序化检查，但当前没有通过且绑定当前版本的 Check 证据")
		}
	}
	if verdict != "PASS" {
		res.Verdict = verdict
		res.Issues = issues
		res.Summary = firstNonEmptyText(strings.Join(issues, "；"), "验收证据与 PASS 不一致，降级")
		return finishPassGate(res, spec, entries)
	}

	// 6) 纯审查任务（无程序验证要求/证据）若引用 log/evidence/diff，必须真实存在。
	if !anyProgEvidence && len(progItems) == 0 {
		for _, id := range sortedCriteriaIDs(entries) {
			ent := entries[id]
			if ent.Status != "PASS" || len(ent.Refs) == 0 {
				continue
			}
			if !refsExistInEvidence(ent.Refs, ev) {
				res.Verdict = "UNKNOWN"
				res.Issues = append(res.Issues, fmt.Sprintf("验收项 %s 引用了不存在的证据：%s", id, strings.Join(ent.Refs, "/")))
			}
		}
		if res.Verdict != "PASS" {
			res.Summary = "Judge 引用的证据在本地账本中不存在，不能 PASS"
			return finishPassGate(res, spec, entries)
		}
	}

	return finishPassGate(res, spec, entries)
}

// aggregateEntryFailures 把 criteria 中已知验收项/约束的 FAIL/UNKNOWN/BLOCKED 汇总为降级结论。
func aggregateEntryFailures(entries map[string]criteriaEntry, items map[string]AcceptanceItem, spec TaskSpec) (string, []string) {
	verdict := "PASS"
	var issues []string
	constraintSet := map[string]bool{}
	for i := range spec.Constraints {
		constraintSet[fmt.Sprintf("C%d", i+1)] = true
	}
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	downgrade := func(v string) {
		switch v {
		case "FAIL":
			verdict = "FAIL"
		case "BLOCKED":
			if verdict == "PASS" || verdict == "UNKNOWN" {
				verdict = "BLOCKED"
			}
		case "UNKNOWN":
			if verdict == "PASS" {
				verdict = "UNKNOWN"
			}
		}
	}
	for _, id := range ids {
		ent := entries[id]
		if ent.Status == "PASS" {
			continue
		}
		// 只有必达验收项与不可变约束的状态才影响总判定。
		if it, ok := items[id]; ok {
			if !it.Required {
				continue
			}
			downgrade(ent.Status)
			issues = append(issues, fmt.Sprintf("必达验收项 %s 判定为 %s：%s", id, ent.Status, ent.Raw))
			continue
		}
		if constraintSet[id] {
			downgrade(ent.Status)
			issues = append(issues, fmt.Sprintf("不可变约束 %s 判定为 %s：%s", id, ent.Status, ent.Raw))
		}
	}
	return verdict, issues
}

func sortedCriteriaIDs(entries map[string]criteriaEntry) []string {
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func nonEmptyTrimmed(in []string) []string {
	var out []string
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// finishPassGate 填充验收项状态字段（AcceptanceItem.Status / EvidenceRef）。
func finishPassGate(res PassGateResult, spec TaskSpec, entries map[string]criteriaEntry) PassGateResult {
	for _, it := range spec.AcceptanceItems {
		id := strings.ToUpper(strings.TrimSpace(it.ID))
		status := ""
		if ent, ok := entries[id]; ok {
			status = statusToAcceptance(ent.Status)
			if len(ent.Refs) > 0 {
				res.Evidence[id] = strings.Join(ent.Refs, "/")
			}
		}
		if status == "" {
			if res.Verdict == "PASS" {
				status = "met"
			} else {
				status = "unknown"
			}
		}
		res.Statuses[id] = status
	}
	for i := range spec.Constraints {
		id := fmt.Sprintf("C%d", i+1)
		if ent, ok := entries[id]; ok {
			res.Statuses[id] = statusToAcceptance(ent.Status)
		}
	}
	return res
}
