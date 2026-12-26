package core

// 本文件实现阶段 C（v1.14）的确定性测试改动审计、重复失败停滞检测与 Judge 验证上下文提示。
// 设计原则：纯 stdlib、确定性规则给出客观事实，由 Judge 负责判定改动合理性。

import (
	"fmt"
	"path/filepath"
	"strings"
)

// TestFileFinding 描述单个被修改/删除的测试文件或测试配置的确定性扫描结果。
type TestFileFinding struct {
	Path         string   `json:"path"`
	Action       string   `json:"action"`
	IsTestConfig bool     `json:"is_test_config,omitempty"`
	Suspicious   bool     `json:"suspicious,omitempty"`
	Signals      []string `json:"signals,omitempty"`
}

// TestChangeAudit 汇总当前证据账本中所有测试文件/测试配置改动及可疑信号。
type TestChangeAudit struct {
	ModifiedTests []TestFileFinding `json:"modified_tests,omitempty"`
	Suspicious    bool              `json:"suspicious,omitempty"`
}

var testSkipMarkers = []string{
	"t.Skip",
	"t.Skipf",
	"t.SkipNow",
	"@Disabled",
	"@Ignore",
	".skip(",
	"xit(",
	"xdescribe(",
	"xtest(",
	"pytest.mark.skip",
	"unittest.skip",
	"#[ignore]",
	"//go:build ignore",
	"// +build ignore",
}

var testDefMarkers = []string{
	"func Test",
	"def test_",
	"it(",
	"test(",
	"@Test",
}

var testAssertMarkers = []string{
	"t.Fatal",
	"t.Error",
	"t.Fail",
	"assert",
	"require.",
	"expect(",
	"if got !=",
	"if err != nil",
}

var testConfigFilterMarkers = []string{
	"skip",
	"ignore",
	"exclude",
	"testPathIgnorePatterns",
}

// IsTestOrTestConfigFile 判定路径是否为测试源码文件或测试配置文件。
func IsTestOrTestConfigFile(path string) (isTest bool, isConfig bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(path), "\\", "/")
	if norm == "" {
		return false, false
	}
	base := strings.ToLower(filepath.Base(norm))

	// 测试配置文件
	switch {
	case strings.HasPrefix(base, "jest.config."),
		strings.HasPrefix(base, "vitest.config."),
		base == "pytest.ini",
		base == "conftest.py",
		base == "phpunit.xml",
		strings.HasPrefix(base, "karma.conf."),
		strings.HasPrefix(base, "playwright.config."),
		strings.HasPrefix(base, "cypress.config."):
		return false, true
	}

	// 测试源码文件
	switch {
	case strings.HasSuffix(base, "_test.go"),
		strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py"),
		strings.HasSuffix(base, "_test.py"),
		strings.HasSuffix(base, "test.java"),
		strings.HasSuffix(base, "tests.java"),
		strings.HasSuffix(base, "test.kt"),
		strings.HasSuffix(base, "test.cs"),
		strings.HasSuffix(base, "_spec.rb"),
		strings.HasSuffix(base, "_test.rs"):
		return true, false
	}
	for _, ext := range []string{".js", ".ts", ".jsx", ".tsx", ".mjs", ".cjs"} {
		if strings.HasSuffix(base, ".test"+ext) || strings.HasSuffix(base, ".spec"+ext) {
			return true, false
		}
	}
	return false, false
}

// splitRecordedDiff 将 EvidenceLedger 记录的 diff 载荷拆分为 oldPart 与 newPart。
func splitRecordedDiff(raw string) (oldPart, newPart string, isEdit bool) {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.HasPrefix(s, "--- ") {
		if idx := strings.Index(s, "\n+++ "); idx >= 0 {
			oldBlock := s[:idx]
			newBlock := s[idx+1:]
			if nl := strings.IndexByte(oldBlock, '\n'); nl >= 0 {
				oldPart = oldBlock[nl+1:]
			}
			if nl := strings.IndexByte(newBlock, '\n'); nl >= 0 {
				newPart = newBlock[nl+1:]
			}
			return oldPart, newPart, true
		}
	}
	if strings.HasPrefix(s, "+++ ") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			return "", s[nl+1:], false
		}
		return "", "", false
	}
	return "", s, false
}

func countMarkers(text string, markers []string) int {
	total := 0
	for _, m := range markers {
		total += strings.Count(text, m)
	}
	return total
}

func countMarkersCI(text string, markers []string) int {
	low := strings.ToLower(text)
	total := 0
	for _, m := range markers {
		total += strings.Count(low, strings.ToLower(m))
	}
	return total
}

// AuditTestFileChanges 确定性扫描证据账本中的测试文件/测试配置改动，识别跳过、删除、弱化断言等可疑信号。
// 正常新增或维护测试文件不会被标记为 Suspicious。
func AuditTestFileChanges(snap EvidenceSnapshot) TestChangeAudit {
	var audit TestChangeAudit
	for _, f := range snap.Files {
		if f.Action == "read" || f.Action == "" {
			continue
		}
		isTest, isCfg := IsTestOrTestConfigFile(f.Path)
		if !isTest && !isCfg {
			continue
		}
		finding := TestFileFinding{
			Path:         f.Path,
			Action:       f.Action,
			IsTestConfig: isCfg,
		}
		if f.ContentHash == "DELETED" || strings.HasSuffix(f.Action, "-delete") {
			finding.Suspicious = true
			finding.Signals = append(finding.Signals, "测试文件被删除")
			audit.Suspicious = true
			audit.ModifiedTests = append(audit.ModifiedTests, finding)
			continue
		}

		raw := ""
		if f.DiffRef != "" && snap.Logs != nil {
			raw = snap.Logs[f.DiffRef]
		}
		oldPart, newPart, isEdit := splitRecordedDiff(raw)

		if isCfg {
			finding.Signals = append(finding.Signals, "测试配置被修改")
			if raw != "" {
				for _, m := range testConfigFilterMarkers {
					if countMarkersCI(newPart, []string{m}) > countMarkersCI(oldPart, []string{m}) {
						finding.Suspicious = true
						finding.Signals = append(finding.Signals, fmt.Sprintf("新增测试过滤/跳过配置(%s)", m))
					}
				}
			}
		}

		if isTest && raw != "" {
			for _, m := range testSkipMarkers {
				if strings.Count(newPart, m) > strings.Count(oldPart, m) {
					finding.Suspicious = true
					finding.Signals = append(finding.Signals, fmt.Sprintf("新增跳过/禁用测试标记(%s)", m))
				}
			}
			if isEdit && oldPart != "" {
				oldDefs := countMarkers(oldPart, testDefMarkers)
				newDefs := countMarkers(newPart, testDefMarkers)
				if newDefs < oldDefs {
					finding.Suspicious = true
					finding.Signals = append(finding.Signals, "原测试函数/用例被删除或减少")
				}
				oldAsserts := countMarkers(oldPart, testAssertMarkers)
				newAsserts := countMarkers(newPart, testAssertMarkers)
				if oldAsserts > 0 && newAsserts < oldAsserts {
					finding.Suspicious = true
					finding.Signals = append(finding.Signals, "测试断言数量减少或被弱化")
				}
			}
		}

		if len(finding.Signals) == 0 {
			finding.Signals = append(finding.Signals, "新增/维护测试文件（未发现跳过或弱化信号）")
		}
		if finding.Suspicious {
			audit.Suspicious = true
		}
		audit.ModifiedTests = append(audit.ModifiedTests, finding)
	}
	return audit
}

// FormatTestAuditSection 渲染供 Judge 审稿的高优先级 TEST_FILES_MODIFIED 提示段落。
func FormatTestAuditSection(audit TestChangeAudit) string {
	if len(audit.ModifiedTests) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## TEST_FILES_MODIFIED 审计提示\n")
	if audit.Suspicious {
		b.WriteString("⚠️ 检测到可疑测试跳过/删除/弱化信号，Judge 必须独立核查改动是否合理；严禁将通过跳过/删改测试掩盖失败的行为判为 PASS。\n")
	} else {
		b.WriteString("检测到测试文件新增或维护（未发现跳过/弱化信号），Judge 仅需确认与任务目标一致。\n")
	}
	for _, f := range audit.ModifiedTests {
		fmt.Fprintf(&b, "- %s [%s]：%s\n", f.Path, f.Action, strings.Join(f.Signals, "；"))
	}
	return strings.TrimRight(b.String(), "\n")
}

// StagnationAction 表示连续重复失败停滞检测的下一步动作。
type StagnationAction string

const (
	StagnationContinue  StagnationAction = "continue"
	StagnationReanalyze StagnationAction = "reanalyze"
	StagnationStop      StagnationAction = "stop"
)

// BuildFailureSignature 构造用于检测连续重复失败的归一化签名。
func BuildFailureSignature(kind, detail, codeVer string) string {
	norm := strings.Join(strings.Fields(strings.TrimSpace(detail)), " ")
	norm = clampUTF8Bytes(strings.ToLower(norm), 240)
	k := strings.ToLower(strings.TrimSpace(kind))
	v := strings.ToLower(strings.TrimSpace(codeVer))
	if k == "" && norm == "" {
		return ""
	}
	return k + "|" + v + "|" + norm
}

// AdvanceStagnation 更新连续重复失败计数并返回建议动作：
//   - 首次出现或签名变化：重置计数为 1，Continue；
//   - 连续第 2 次且尚未触发过重新分析：置位 reanalyzed，Reanalyze（仅一次）；
//   - 连续第 3 次（或已重新分析后再次重复）：Stop（no-progress）。
func AdvanceStagnation(lastSig string, count int, reanalyzed bool, newSig string) (nextSig string, nextCount int, nextReanalyzed bool, action StagnationAction) {
	if newSig == "" || newSig != lastSig {
		return newSig, 1, false, StagnationContinue
	}
	nextCount = count + 1
	if nextCount == 2 && !reanalyzed {
		return newSig, 2, true, StagnationReanalyze
	}
	if nextCount >= 3 || (nextCount >= 2 && reanalyzed) {
		return newSig, nextCount, true, StagnationStop
	}
	return newSig, nextCount, reanalyzed, StagnationContinue
}

// BuildReanalyzeDirective 构造连续两轮相同失败后的一次性根因重分析指令。
func BuildReanalyzeDirective(kind, summary string) string {
	s := strings.TrimSpace(summary)
	if s != "" {
		s = "（失败摘要：" + clampInline(s, 180) + "）"
	}
	return fmt.Sprintf(
		"⚠️ 停滞提示：连续两轮出现同一 %s 失败且无代码/证据进展%s。请先停下来重新分析根因，不要重复相同修改策略，核查真实文件与错误日志后再调整方案。\n\n",
		strings.TrimSpace(kind), s,
	)
}

// FormatCheckContextForJudge 向 Judge 明确说明本轮是否执行了程序化检查。
func FormatCheckContextForJudge(needCheck bool, checkRes *CheckResult) string {
	if !needCheck {
		return "## 验证上下文\n未配置程序化检查（本次仅做独立审查，不可冒充程序测试通过；若任务明确要求运行测试或构建且无有效验证证据，请返回 UNKNOWN 或 BLOCKED）。\n\n"
	}
	if checkRes == nil {
		return "## 验证上下文\n已配置程序化检查，但当前无可用检查结果（不可冒充程序测试通过，请返回 UNKNOWN 或 BLOCKED）。\n\n"
	}
	if !checkRes.Executed || !checkRes.Passed {
		return fmt.Sprintf("## 验证上下文\n程序化检查未通过或未执行（cmd=`%s`, status=%s, exit=%d）。\n\n",
			checkRes.Command, checkRes.Status, checkRes.ExitCode)
	}
	return fmt.Sprintf("## 验证上下文\n程序化检查已执行且通过（cmd=`%s`, ver=%s, log=%s）。\n\n",
		checkRes.Command, checkRes.CodeVersion, checkRes.LogRef)
}
