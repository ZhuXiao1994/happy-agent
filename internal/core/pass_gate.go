package core

// 本文件实现 v1.14.1 的统一验收判定闸门（P0-01 / P0-02 / P1-03 / P1-04）：
//   - Judge 自报 verdict 只是候选结论，PASS 必须通过程序级一致性校验；
//   - 明确要求的程序化命令保存为结构化 VerificationRequirement（命令、目录、作用域），
//     严禁以命令族子串匹配冒充全套通过，严禁 shell 命令链掩盖退出码；
//   - 同一验证要求与候选版本只取最新一次有效执行，最新失败绝不能被旧绿灯覆盖；
//   - 新版证据协议（EvidenceProtocol >= 2）要求 R1..Rn 与 C1..Cn 逐项覆盖，
//     仅有不可变约束（C#）时不得借空 criteria 绕过评价；
//   - 程序事实证据（Evidence）与模型自报引用（ClaimedRefs）严格分离，
//     绝不允许模型把真实日志引用覆盖为不存在的 log。
// 全程为确定性纯函数，不新增模型调用或新引擎。

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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
	Verdict     string              // PASS | FAIL | UNKNOWN | BLOCKED
	Issues      []string            // 降级时保留的 MUST 问题（FAIL）或未验证原因
	Warnings    []string            // 非阻塞诊断提示
	Summary     string              // 降级后的总结/理由
	Statuses    map[string]string   // R#/C# -> met | unmet | unknown | blocked
	Evidence    map[string]string   // R#/C# -> 经校验真实存在的证据引用（绝不包含伪造/缺失 ref）
	ClaimedRefs map[string][]string // R#/C# -> 模型自报的原始引用（仅供审计，不覆盖 Evidence）
}

type evidenceMatchState string

const (
	evidenceMissing   evidenceMatchState = "missing"
	evidencePassed    evidenceMatchState = "passed"
	evidenceFailed    evidenceMatchState = "failed"
	evidenceUncertain evidenceMatchState = "uncertain"
)

type evidenceMatchResult struct {
	State  evidenceMatchState
	LogRef string
	Reason string
}

var (
	criteriaIDRe     = regexp.MustCompile(`(?i)^([RC])\s*(\d+)\b`)
	criteriaRefRe    = regexp.MustCompile(`(?i)\[(?:log|evidence|diff)\s*[:：]\s*([^\]]+)\]`)
	backtickCodeRe   = regexp.MustCompile("`([^`]+)`")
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

var (
	genericTestRequirementRe  = regexp.MustCompile(`(?i)((运行|执行|跑通|跑|run|running|execute)\s*[^\n。；;]{0,16}(单元测试|单测|回归测试|集成测试|测试套件|测试|\bunit\s+tests?\b|\btest\s+suite\b|\btests?\b)|(单元测试|单测|回归测试|集成测试|测试套件|测试|\bunit\s+tests?\b|\btest\s+suite\b|\btests?\b)\s*[^\n。；;]{0,12}(必须|需要|要|需|must|should|need to|has to)?\s*[^\n。；;]{0,8}(运行|执行|通过|成功|全绿|pass|run|succeed)|(ensure|make sure|确保|保证|验证)[^\n。；;]{0,24}(单元测试|单测|回归测试|集成测试|测试套件|测试|\bunit\s+tests?\b|\btest\s+suite\b|\btests?\b)[^\n。；;]{0,16}(通过|成功|全绿|pass|succeed)|(must|should|need to)\s+(run|execute|pass|succeed)\s*[^\n。；;]{0,40}(\bunit\s+tests?\b|\btest\s+suite\b|\btests?\b|测试|单测|单元测试))`)
	genericBuildRequirementRe = regexp.MustCompile(`(?i)((运行|执行|\brun\b|\bexecute\b)\s*(编译构建|构建|编译|\bbuild\b)|(编译构建|构建|编译|\bbuild\b|\bcompile\b)\s*(必须|需要|要|需|must|should|need to|has to)?\s*(通过|成功|\bpass\b|\bsucceed\b|\bsucceeds\b)|(ensure|make sure|确保|保证|验证)[^\n。；;]{0,16}(编译构建|构建|编译|\bbuild\b|\bcompile\b)[^\n。；;]{0,12}(通过|成功|\bpass\b|\bsucceed\b))`)
	genericCheckRequirementRe = regexp.MustCompile(`(?i)((运行|执行|通过|\brun\b|\bexecute\b|\bpass\b)\s*[^\n。；;]{0,12}(静态检查|代码检查|类型检查|\bvet\b|\blint\b|\btypecheck\b)|(静态检查|代码检查|类型检查|\bvet\b|\blint\b|\btypecheck\b)[^\n。；;]{0,12}(必须|需要|要|需|must|should|need to|has to)?\s*(通过|成功|\bpass\b|\bsucceed\b|\bclean\b))`)
	ambiguousOrRe             = regexp.MustCompile(`(?i)(或者|或|任选|二选一|\bor\b|\beither\b)`)
	genericAllScopeRe         = regexp.MustCompile(`(?i)(全部|全量|全套|所有|完整|整个项目|\ball\b|\bfull\s+(?:test\s+)?suite\b|\bentire\b)`)
)

const genericScopeAll = "@all"

type commandPrefixDef struct {
	tokens []string
	family string
	kind   string
}

// knownCommandPrefixes 按长度降序排列，避免短前缀抢先匹配。
var knownCommandPrefixes = []commandPrefixDef{
	{tokens: []string{"python3", "-m", "pytest"}, family: "pytest", kind: VerifyKindTest},
	{tokens: []string{"python", "-m", "pytest"}, family: "pytest", kind: VerifyKindTest},
	{tokens: []string{"py", "-m", "pytest"}, family: "pytest", kind: VerifyKindTest},
	{tokens: []string{"npm", "run", "test"}, family: "npm test", kind: VerifyKindTest},
	{tokens: []string{"pnpm", "run", "test"}, family: "pnpm test", kind: VerifyKindTest},
	{tokens: []string{"yarn", "run", "test"}, family: "yarn test", kind: VerifyKindTest},
	{tokens: []string{"npm", "run", "build"}, family: "npm build", kind: VerifyKindBuild},
	{tokens: []string{"pnpm", "run", "build"}, family: "pnpm build", kind: VerifyKindBuild},
	{tokens: []string{"go", "test"}, family: "go test", kind: VerifyKindTest},
	{tokens: []string{"go", "build"}, family: "go build", kind: VerifyKindBuild},
	{tokens: []string{"go", "vet"}, family: "go vet", kind: VerifyKindCheck},
	{tokens: []string{"npm", "test"}, family: "npm test", kind: VerifyKindTest},
	{tokens: []string{"pnpm", "test"}, family: "pnpm test", kind: VerifyKindTest},
	{tokens: []string{"yarn", "test"}, family: "yarn test", kind: VerifyKindTest},
	{tokens: []string{"yarn", "build"}, family: "yarn build", kind: VerifyKindBuild},
	{tokens: []string{"cargo", "test"}, family: "cargo test", kind: VerifyKindTest},
	{tokens: []string{"cargo", "build"}, family: "cargo build", kind: VerifyKindBuild},
	{tokens: []string{"cargo", "check"}, family: "cargo check", kind: VerifyKindCheck},
	{tokens: []string{"cargo", "clippy"}, family: "cargo clippy", kind: VerifyKindCheck},
	{tokens: []string{"make", "test"}, family: "make test", kind: VerifyKindTest},
	{tokens: []string{"make", "build"}, family: "make build", kind: VerifyKindBuild},
	{tokens: []string{"dotnet", "test"}, family: "dotnet test", kind: VerifyKindTest},
	{tokens: []string{"dotnet", "build"}, family: "dotnet build", kind: VerifyKindBuild},
	{tokens: []string{"mvn", "test"}, family: "mvn test", kind: VerifyKindTest},
	{tokens: []string{"gradle", "test"}, family: "gradle test", kind: VerifyKindTest},
	{tokens: []string{"py.test"}, family: "pytest", kind: VerifyKindTest},
	{tokens: []string{"pytest"}, family: "pytest", kind: VerifyKindTest},
}

var proseStopWords = map[string]bool{
	"must": true, "should": true, "need": true, "needs": true, "has": true,
	"have": true, "and": true, "or": true, "to": true, "pass": true,
	"passes": true, "passed": true, "passing": true, "succeed": true,
	"succeeds": true, "succeeded": true, "run": true, "runs": true,
	"running": true, "is": true, "are": true, "be": true, "green": true,
	"with": true, "without": true, "then": true, "in": true, "on": true,
	"at": true, "for": true, "all": true, "that": true, "which": true,
	"before": true, "after": true, "when": true,
}

var goValueFlags = map[string]bool{
	"C": true, "run": true, "skip": true, "bench": true, "benchtime": true,
	"count": true, "cpu": true, "fuzz": true, "fuzztime": true,
	"fuzzminimizetime": true, "list": true, "parallel": true, "timeout": true,
	"tags": true, "mod": true, "o": true, "p": true, "exec": true,
	"gcflags": true, "ldflags": true, "asmflags": true, "covermode": true,
	"coverpkg": true, "coverprofile": true, "cpuprofile": true,
	"memprofile": true, "blockprofile": true, "mutexprofile": true,
	"trace": true, "vet": true, "outputdir": true, "shuffle": true,
}

var genericValueFlags = map[string]bool{
	"-run": true, "-skip": true, "-tags": true, "-timeout": true, "-count": true,
	"-C": true, "-bench": true, "-k": true, "-m": true, "-o": true, "-p": true,
	"--filter": true, "--package": true, "--test": true, "--project": true,
	"--config": true, "--marker": true, "--markers": true, "--ignore": true,
}

var goAllowedExtraBoolFlags = map[string]bool{
	"v": true, "race": true, "json": true, "failfast": true,
}

var goAllowedExtraValueFlags = map[string]bool{
	"timeout": true, "p": true, "parallel": true,
}

// itemRequiresProgrammatic 判断一条验收项文本是否显式要求程序化验证（测试/构建/检查必须真实运行并通过）。
func itemRequiresProgrammatic(text string) bool {
	reqs, ambiguous := extractExplicitCommands(text)
	if ambiguous || len(reqs) > 0 {
		return true
	}
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, pat := range programmaticRequirementPatterns {
		if pat.MatchString(text) {
			return true
		}
	}
	return len(inferGenericVerifyKinds(text)) > 0
}

// requiredCommandHint 从验收项文本中提取明确提到的命令族；未提及则返回空。
func requiredCommandHint(text string) string {
	reqs, _ := extractExplicitCommands(text)
	if len(reqs) > 0 {
		return reqs[0].CommandFamily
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

// classifyActualCommandKind 判断实际执行命令的验证种类（test / build / check / unknown）。
func classifyActualCommandKind(cmd string) string {
	c := strings.TrimSpace(cmd)
	if c == "" || hasShellControlOperators(c) {
		return VerifyKindUnknown
	}
	if parsed, ok := parseGoCommand(c); ok {
		switch parsed.subcmd {
		case "test":
			return VerifyKindTest
		case "build":
			return VerifyKindBuild
		case "vet":
			return VerifyKindCheck
		}
	}
	if toks := tokenizeCommand(c); len(toks) > 0 {
		if _, kind, _ := matchKnownPrefix(toks); kind != "" {
			return kind
		}
	}
	return VerifyKindUnknown
}

// inferGenericVerifyKinds 从无显式命令的程序化要求文本中推断明确的验证种类。
func inferGenericVerifyKinds(text string) []string {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return nil
	}
	var kinds []string
	if genericTestRequirementRe.MatchString(raw) {
		kinds = append(kinds, VerifyKindTest)
	}
	if genericBuildRequirementRe.MatchString(raw) {
		kinds = append(kinds, VerifyKindBuild)
	}
	if genericCheckRequirementRe.MatchString(raw) {
		kinds = append(kinds, VerifyKindCheck)
	}
	if len(kinds) > 1 && ambiguousOrRe.MatchString(raw) {
		return []string{VerifyKindUnknown}
	}
	return kinds
}

// inferRequirementKind 补齐单条 VerificationRequirement 的验证种类。
func inferRequirementKind(req VerificationRequirement) string {
	if strings.TrimSpace(req.Command) != "" {
		return classifyActualCommandKind(req.Command)
	}
	kinds := inferGenericVerifyKinds(req.RawText)
	if len(kinds) == 1 {
		return kinds[0]
	}
	return VerifyKindUnknown
}

// parseVerificationRequirements 把验收项文本解析为一条或多条并列（AND）结构化验证要求。
// 遇到歧义（如 OR / shell 命令链）或无法证明的种类时返回 Kind=unknown，宁可 UNKNOWN 不误放 PASS。
func parseVerificationRequirements(text string) []VerificationRequirement {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return nil
	}
	reqs, ambiguous := extractExplicitCommands(raw)
	if ambiguous {
		return []VerificationRequirement{{
			RawText:       raw,
			Kind:          VerifyKindUnknown,
			RequireExit0:  true,
			RequireLogRef: true,
		}}
	}
	if len(reqs) > 0 {
		for i := range reqs {
			reqs[i].RawText = raw
		}
		return reqs
	}
	kinds := inferGenericVerifyKinds(raw)
	if len(kinds) == 0 {
		return []VerificationRequirement{{
			RawText:       raw,
			Kind:          VerifyKindUnknown,
			RequireExit0:  true,
			RequireLogRef: true,
		}}
	}
	var genericScope []string
	if genericAllScopeRe.MatchString(raw) {
		genericScope = []string{genericScopeAll}
	}
	out := make([]VerificationRequirement, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, VerificationRequirement{
			RawText:       raw,
			Kind:          k,
			Scope:         append([]string(nil), genericScope...),
			RequireExit0:  true,
			RequireLogRef: true,
		})
	}
	return out
}

func requiresFullSuiteScope(req VerificationRequirement) bool {
	for _, s := range req.Scope {
		if strings.TrimSpace(s) == genericScopeAll || normalizeGoPackage(s) == "./..." {
			return true
		}
	}
	return strings.TrimSpace(req.Command) == "" && len(req.Scope) == 0 && genericAllScopeRe.MatchString(req.RawText)
}

// parseVerificationRequirement 保留旧单一要求解析接口，返回第一条结构化要求。
func parseVerificationRequirement(text string) *VerificationRequirement {
	reqs := parseVerificationRequirements(text)
	if len(reqs) == 0 {
		return nil
	}
	r := reqs[0]
	return &r
}

func effectiveItemRequirements(it AcceptanceItem) []VerificationRequirement {
	if len(it.Requirements) > 0 {
		out := make([]VerificationRequirement, len(it.Requirements))
		copy(out, it.Requirements)
		for i := range out {
			if strings.TrimSpace(out[i].Kind) == "" {
				out[i].Kind = inferRequirementKind(out[i])
			}
		}
		return out
	}
	if it.Requirement != nil {
		if strings.TrimSpace(it.Requirement.Kind) == "" && strings.TrimSpace(it.Requirement.Root) == "" && strings.TrimSpace(it.Text) != "" {
			return parseVerificationRequirements(it.Text)
		}
		r := *it.Requirement
		if strings.TrimSpace(r.Kind) == "" {
			r.Kind = inferRequirementKind(r)
		}
		return []VerificationRequirement{r}
	}
	return parseVerificationRequirements(it.Text)
}

func requirementLabel(vr VerificationRequirement) string {
	if cmd := strings.TrimSpace(vr.Command); cmd != "" {
		return "`" + cmd + "`"
	}
	if k := strings.TrimSpace(vr.Kind); k != "" {
		return k
	}
	return VerifyKindUnknown
}

func verificationRequirementFromCheck(c CheckResult) VerificationRequirement {
	cmd := strings.TrimSpace(c.Command)
	req := VerificationRequirement{
		RawText:       cmd,
		Kind:          classifyActualCommandKind(cmd),
		Command:       cmd,
		Root:          strings.TrimSpace(c.CWD),
		ExactCommand:  cmd != "",
		RequireExit0:  true,
		RequireLogRef: true,
	}
	if parsed, ok := parseGoCommand(cmd); ok {
		req.CommandFamily = "go " + parsed.subcmd
		req.Scope = parsed.packages
	} else if toks := tokenizeCommand(cmd); len(toks) > 0 {
		if fam, _, _ := matchKnownPrefix(toks); fam != "" {
			req.CommandFamily = fam
		}
	}
	return req
}

func hasShellControlOperators(cmd string) bool {
	for _, op := range []string{"&&", "||", ";", "|", "&", "`", "$(", "\n", "\r", ">", "<"} {
		if strings.Contains(cmd, op) {
			return true
		}
	}
	return false
}

// tokenizeCommand 按空白与简单单/双引号切分命令 token（非泛语言 shell 解析器）。
func tokenizeCommand(s string) []string {
	var out []string
	var cur strings.Builder
	inToken := false
	var quote rune
	flush := func() {
		if inToken {
			out = append(out, cur.String())
			cur.Reset()
			inToken = false
		}
	}
	for _, r := range s {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			inToken = true
			continue
		}
		if unicode.IsSpace(r) {
			flush()
			continue
		}
		cur.WriteRune(r)
		inToken = true
	}
	flush()
	return out
}

func normBinToken(tok string) string {
	b := strings.ToLower(strings.TrimSpace(tok))
	if strings.ContainsAny(b, `/\`) {
		b = strings.ToLower(filepath.Base(strings.ReplaceAll(b, `\`, `/`)))
	}
	return strings.TrimSuffix(b, ".exe")
}

func matchKnownPrefix(tokens []string) (family, kind string, consumed int) {
	if len(tokens) == 0 {
		return "", "", 0
	}
	for _, def := range knownCommandPrefixes {
		if len(tokens) < len(def.tokens) {
			continue
		}
		ok := true
		for i, want := range def.tokens {
			got := strings.ToLower(tokens[i])
			if i == 0 {
				got = normBinToken(tokens[i])
			}
			if got != want {
				ok = false
				break
			}
		}
		if ok {
			return def.family, def.kind, len(def.tokens)
		}
	}
	return "", "", 0
}

func isASCIIOnly(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

func isWordBoundaryChar(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' && r != '.'
}

type extractedCmdSpan struct {
	req   VerificationRequirement
	start int
	end   int
}

func shellSplitContainsKnownCommand(cmd string) bool {
	replacer := strings.NewReplacer(
		"&&", "\n", "||", "\n", "$(", "\n",
		";", "\n", "|", "\n", "&", "\n",
		"`", "\n", ">", "\n", "<", "\n", "\r", "\n",
	)
	for _, seg := range strings.Split(replacer.Replace(cmd), "\n") {
		toks := tokenizeCommand(strings.TrimSpace(seg))
		for i := 0; i < len(toks); i++ {
			if fam, _, _ := matchKnownPrefix(toks[i:]); fam != "" {
				return true
			}
		}
	}
	return false
}

func isCoveredByte(pos int, covered [][2]int) (int, bool) {
	for _, r := range covered {
		if pos >= r[0] && pos < r[1] {
			return r[1], true
		}
	}
	return 0, false
}

func extractExplicitCommands(text string) ([]VerificationRequirement, bool) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return nil, false
	}
	var spans []extractedCmdSpan
	var covered [][2]int
	ambiguous := false

	// 1) 优先提取反引号包裹的显式命令；若含 shell 控制符且包含已知命令，则标为歧义（fail closed）。
	for _, m := range backtickCodeRe.FindAllStringSubmatchIndex(raw, -1) {
		covered = append(covered, [2]int{m[0], m[1]})
		inner := strings.TrimSpace(raw[m[2]:m[3]])
		if inner == "" {
			continue
		}
		if hasShellControlOperators(inner) {
			if shellSplitContainsKnownCommand(inner) {
				ambiguous = true
			}
			continue
		}
		toks := tokenizeCommand(inner)
		if fam, kind, _ := matchKnownPrefix(toks); fam != "" {
			canon := strings.Join(toks, " ")
			req := VerificationRequirement{
				Command:       canon,
				CommandFamily: fam,
				Kind:          kind,
				ExactCommand:  true,
				RequireExit0:  true,
				RequireLogRef: true,
			}
			if parsed, ok := parseGoCommand(canon); ok {
				req.Scope = parsed.packages
			}
			spans = append(spans, extractedCmdSpan{req: req, start: m[0], end: m[1]})
		}
	}

	// 2) 在反引号覆盖区间之外扫描裸露的已知命令前缀，收集全部并列显式命令。
	for i := 0; i < len(raw); {
		if next, inCov := isCoveredByte(i, covered); inCov {
			i = next
			continue
		}
		r, size := utf8.DecodeRuneInString(raw[i:])
		if i > 0 {
			prev, _ := utf8.DecodeLastRuneInString(raw[:i])
			if !isWordBoundaryChar(prev) {
				i += size
				continue
			}
		}
		if r > unicode.MaxASCII {
			i += size
			continue
		}
		toks, ends := scanCommandTokensWithSpan(raw[i:])
		if len(toks) == 0 {
			i += size
			continue
		}
		fam, kind, prefixLen := matchKnownPrefix(toks)
		if fam == "" {
			i += size
			continue
		}
		kept := make([]string, 0, len(toks))
		kept = append(kept, toks[:prefixLen]...)
		endByte := ends[prefixLen-1]
		expectVal := false
		for j := prefixLen; j < len(toks); j++ {
			tok := toks[j]
			if expectVal {
				kept = append(kept, tok)
				endByte = ends[j]
				expectVal = false
				continue
			}
			low := strings.ToLower(tok)
			if proseStopWords[low] {
				break
			}
			kept = append(kept, tok)
			endByte = ends[j]
			if genericValueFlags[tok] || (strings.HasPrefix(tok, "-") && !strings.Contains(tok, "=") && goValueFlags[strings.TrimLeft(tok, "-")]) {
				expectVal = true
			}
		}
		look := strings.TrimLeft(raw[i+endByte:], " \t")
		for _, op := range []string{"&&", "||", "|", "$(", ">", "<"} {
			if strings.HasPrefix(look, op) {
				ambiguous = true
				break
			}
		}
		canon := strings.Join(kept, " ")
		req := VerificationRequirement{
			Command:       canon,
			CommandFamily: fam,
			Kind:          kind,
			ExactCommand:  true,
			RequireExit0:  true,
			RequireLogRef: true,
		}
		if parsed, ok := parseGoCommand(canon); ok {
			req.Scope = parsed.packages
		}
		spans = append(spans, extractedCmdSpan{req: req, start: i, end: i + endByte})
		i += endByte
	}

	sort.Slice(spans, func(i, j int) bool {
		return spans[i].start < spans[j].start
	})
	if ambiguous {
		return nil, true
	}
	// 相邻显式命令之间若出现 OR 连接词，则不自动猜测 OR/AND，直接 fail closed。
	for k := 0; k+1 < len(spans); k++ {
		if spans[k].end <= spans[k+1].start {
			between := raw[spans[k].end:spans[k+1].start]
			if ambiguousOrRe.MatchString(between) {
				return nil, true
			}
		}
	}
	out := make([]VerificationRequirement, 0, len(spans))
	seen := make(map[string]bool, len(spans))
	for _, sp := range spans {
		if seen[sp.req.Command] {
			continue
		}
		seen[sp.req.Command] = true
		out = append(out, sp.req)
	}
	return out, false
}

// scanCommandTokensWithSpan 从文本开头扫描连续的 ASCII 命令 token 及其结束字节偏移，遇到标点/shell 元字符或非 ASCII 字符停止。
func scanCommandTokensWithSpan(s string) ([]string, []int) {
	var out []string
	var ends []int
	var cur strings.Builder
	inToken := false
	flush := func(end int) {
		if inToken {
			out = append(out, cur.String())
			ends = append(ends, end)
			cur.Reset()
			inToken = false
		}
	}
	for idx, r := range s {
		if r > unicode.MaxASCII {
			flush(idx)
			break
		}
		if strings.ContainsRune(";。，,`\")]}\n\r|&><", r) {
			flush(idx)
			break
		}
		if unicode.IsSpace(r) {
			flush(idx)
			continue
		}
		cur.WriteRune(r)
		inToken = true
	}
	flush(len(s))
	return out, ends
}

type parsedGoCmd struct {
	subcmd   string
	flags    map[string]string // canonical flag name -> value ("true" for boolean flags)
	packages []string
}

func parseGoCommand(cmd string) (parsedGoCmd, bool) {
	c := strings.TrimSpace(cmd)
	if c == "" || hasShellControlOperators(c) {
		return parsedGoCmd{}, false
	}
	toks := tokenizeCommand(c)
	if len(toks) < 2 || normBinToken(toks[0]) != "go" {
		return parsedGoCmd{}, false
	}
	sub := strings.ToLower(toks[1])
	if sub != "test" && sub != "build" && sub != "vet" {
		return parsedGoCmd{}, false
	}
	res := parsedGoCmd{
		subcmd: sub,
		flags:  map[string]string{},
	}
	afterDoubleDash := false
	for i := 2; i < len(toks); i++ {
		tok := toks[i]
		if !afterDoubleDash && tok == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash || !strings.HasPrefix(tok, "-") || tok == "-" {
			res.packages = append(res.packages, tok)
			continue
		}
		rawFlag := strings.TrimLeft(tok, "-")
		if rawFlag == "" {
			res.packages = append(res.packages, tok)
			continue
		}
		name, val, hasEq := strings.Cut(rawFlag, "=")
		if hasEq {
			res.flags[name] = val
			continue
		}
		if goValueFlags[name] && i+1 < len(toks) {
			i++
			res.flags[name] = toks[i]
			continue
		}
		res.flags[name] = "true"
	}
	return res, true
}

func normalizeGoPackage(p string) string {
	n := strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`)
	if n == "" || n == "." || n == "./" {
		return "."
	}
	for strings.HasSuffix(n, "/") {
		n = strings.TrimSuffix(n, "/")
	}
	if n == "" {
		return "."
	}
	return n
}

func stripDotSlash(p string) string {
	return strings.TrimPrefix(p, "./")
}

func isRelativeGoPattern(p string) bool {
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "/") || (len(p) >= 2 && p[1] == ':') {
		return false
	}
	if p == ".." || strings.HasPrefix(p, "../") {
		return false
	}
	return true
}

func goPatternCovers(actual, required string) bool {
	a := normalizeGoPackage(actual)
	r := normalizeGoPackage(required)
	if a == r || stripDotSlash(a) == stripDotSlash(r) {
		return true
	}
	if a == "./..." {
		return isRelativeGoPattern(r)
	}
	if strings.HasSuffix(a, "/...") {
		prefix := stripDotSlash(strings.TrimSuffix(a, "/..."))
		rn := stripDotSlash(r)
		if rn == prefix || strings.HasPrefix(rn, prefix+"/") {
			return true
		}
	}
	return false
}

func goPackagesCover(reqPkgs, actPkgs []string) bool {
	if len(reqPkgs) == 0 {
		reqPkgs = []string{"."}
	}
	if len(actPkgs) == 0 {
		actPkgs = []string{"."}
	}
	for _, r := range reqPkgs {
		covered := false
		for _, a := range actPkgs {
			if goPatternCovers(a, r) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

func canonicalizeNonGoTokens(cmd string) ([]string, bool) {
	c := strings.TrimSpace(cmd)
	if c == "" || hasShellControlOperators(c) {
		return nil, false
	}
	toks := tokenizeCommand(c)
	if len(toks) == 0 {
		return nil, false
	}
	fam, _, consumed := matchKnownPrefix(toks)
	if fam != "" {
		canon := strings.Fields(fam)
		rest := toks[consumed:]
		out := make([]string, 0, len(canon)+len(rest))
		out = append(out, canon...)
		out = append(out, rest...)
		return out, true
	}
	return toks, true
}

func isAllowedExtraGoFlag(name, val string) bool {
	if goAllowedExtraBoolFlags[name] {
		return true
	}
	if goAllowedExtraValueFlags[name] {
		return strings.TrimSpace(val) != ""
	}
	if name == "count" {
		n, err := strconv.Atoi(strings.TrimSpace(val))
		return err == nil && n >= 1
	}
	return false
}

func commandMatchesRequirement(req VerificationRequirement, actualCmd, actualCWD, workspaceRoot string) (bool, string) {
	actualCmd = strings.TrimSpace(actualCmd)
	if actualCmd == "" {
		return false, "命令为空"
	}
	if hasShellControlOperators(actualCmd) {
		return false, "命令含 shell 控制/管道/重定向操作符，无法确认退出码或作用域未被掩盖"
	}

	// 执行目录校验
	expectedRoot := strings.TrimSpace(req.Root)
	if expectedRoot == "" {
		expectedRoot = strings.TrimSpace(workspaceRoot)
	}
	if strings.TrimSpace(req.Root) != "" {
		if strings.TrimSpace(actualCWD) == "" {
			return false, "缺少实际执行目录 CWD，无法核对要求根目录"
		}
		if !sameWorkspacePath(req.Root, actualCWD) {
			return false, fmt.Sprintf("执行目录 %s 与要求目录 %s 不一致", actualCWD, req.Root)
		}
	} else if expectedRoot != "" && strings.TrimSpace(actualCWD) != "" {
		if !sameWorkspacePath(expectedRoot, actualCWD) {
			return false, fmt.Sprintf("执行目录 %s 与工作区根目录 %s 不一致", actualCWD, expectedRoot)
		}
	}

	// 通用程序化要求（未指定精确命令）：必须显式匹配验证种类，严禁构建/检查冒充测试。
	if strings.TrimSpace(req.Command) == "" {
		reqKind := strings.TrimSpace(req.Kind)
		if reqKind == "" || reqKind == VerifyKindUnknown {
			return false, "验证要求类型不明确（unknown），无法证明实际命令满足要求"
		}
		actKind := classifyActualCommandKind(actualCmd)
		if actKind != reqKind {
			return false, fmt.Sprintf("实际命令 `%s` 类型为 %s，不能满足 %s 验证要求", actualCmd, actKind, reqKind)
		}
		if actGo, ok := parseGoCommand(actualCmd); ok {
			if _, has := actGo.flags["C"]; has {
				return false, "命令包含 -C 切换目录，无法确认作用域"
			}
			if _, has := actGo.flags["list"]; has {
				return false, "命令包含 -list，未真实执行测试"
			}
			if _, has := actGo.flags["c"]; has {
				return false, "命令包含 -c，仅编译未运行测试"
			}
			if _, has := actGo.flags["n"]; has {
				return false, "命令包含 -n，仅打印未实际执行"
			}
			if cnt, has := actGo.flags["count"]; has {
				if n, err := strconv.Atoi(strings.TrimSpace(cnt)); err == nil && n == 0 {
					return false, "命令包含 -count=0，未实际执行"
				}
			}
			if reqKind == VerifyKindTest {
				for _, narrow := range []string{"run", "skip", "short"} {
					if _, has := actGo.flags[narrow]; has {
						return false, fmt.Sprintf("命令包含 -%s 缩小了测试范围", narrow)
					}
				}
			}
		}
		if requiresFullSuiteScope(req) {
			actGo, isGo := parseGoCommand(actualCmd)
			if !isGo {
				return false, fmt.Sprintf("要求全量范围验证，但非 Go 命令 `%s` 无法证明覆盖全项目；请显式配置验证命令（如 --check）", actualCmd)
			}
			if !goPackagesCover([]string{"./..."}, actGo.packages) {
				return false, fmt.Sprintf("要求全量范围验证，但实际范围 %v 未覆盖全模块 ./...", actGo.packages)
			}
		}
		return true, ""
	}

	// Go 命令精确作用域/参数等价校验
	if reqGo, isReqGo := parseGoCommand(req.Command); isReqGo {
		actGo, isActGo := parseGoCommand(actualCmd)
		if !isActGo {
			return false, fmt.Sprintf("实际命令 `%s` 与要求的 `%s` 不一致", actualCmd, req.Command)
		}
		if actGo.subcmd != reqGo.subcmd {
			return false, fmt.Sprintf("子命令 `go %s` 与要求的 `go %s` 不一致", actGo.subcmd, reqGo.subcmd)
		}
		for _, forbidden := range []string{"C", "list", "c", "n"} {
			if _, inReq := reqGo.flags[forbidden]; !inReq {
				if _, inAct := actGo.flags[forbidden]; inAct {
					return false, fmt.Sprintf("实际命令新增了改变作用域/跳过执行的标志 -%s", forbidden)
				}
			}
		}
		if _, inReq := reqGo.flags["count"]; !inReq {
			if cnt, inAct := actGo.flags["count"]; inAct {
				if n, err := strconv.Atoi(strings.TrimSpace(cnt)); err != nil || n < 1 {
					return false, fmt.Sprintf("实际命令的 -count=%s 无效或跳过执行", cnt)
				}
			}
		}
		for name, wantVal := range reqGo.flags {
			gotVal, ok := actGo.flags[name]
			if !ok || gotVal != wantVal {
				return false, fmt.Sprintf("缺少或改变了要求标志 -%s", name)
			}
		}
		for name, gotVal := range actGo.flags {
			if _, inReq := reqGo.flags[name]; inReq {
				continue
			}
			if !isAllowedExtraGoFlag(name, gotVal) {
				return false, fmt.Sprintf("实际命令新增了可能缩小范围或改变行为的标志 -%s", name)
			}
		}
		reqScope := req.Scope
		if len(reqScope) == 0 {
			reqScope = reqGo.packages
		}
		if !goPackagesCover(reqScope, actGo.packages) {
			return false, fmt.Sprintf("测试范围 %v 未完整覆盖要求范围 %v", actGo.packages, reqScope)
		}
		return true, ""
	}

	// 非 Go 显式命令：严格规范化 token 全等（无法证明等价即拒绝）
	reqToks, okReq := canonicalizeNonGoTokens(req.Command)
	actToks, okAct := canonicalizeNonGoTokens(actualCmd)
	if !okReq || !okAct || len(reqToks) != len(actToks) {
		return false, fmt.Sprintf("实际命令 `%s` 与要求命令 `%s` 不等价", actualCmd, req.Command)
	}
	for i := range reqToks {
		if reqToks[i] != actToks[i] {
			return false, fmt.Sprintf("实际命令 `%s` 与要求命令 `%s` 不等价", actualCmd, req.Command)
		}
	}
	return true, ""
}

// logIndicatesNoTestsRun 检查测试日志是否表明没有实际运行任何测试。
func logIndicatesNoTestsRun(logText string) bool {
	if strings.TrimSpace(logText) == "" {
		return false
	}
	low := strings.ToLower(logText)
	if strings.Contains(low, "collected 0 items") || strings.Contains(low, "no tests ran in") {
		return true
	}
	if strings.Contains(low, "[no tests to run]") || strings.Contains(low, "testing: warning: no tests to run") {
		for _, raw := range strings.Split(strings.ReplaceAll(logText, "\r\n", "\n"), "\n") {
			ln := strings.TrimSpace(raw)
			if strings.Contains(ln, "--- PASS:") {
				return false
			}
			if (strings.HasPrefix(ln, "ok ") || strings.HasPrefix(ln, "ok\t")) &&
				!strings.Contains(strings.ToLower(ln), "[no tests to run]") {
				return false
			}
		}
		return true
	}
	return false
}

// selectProgrammaticEvidence 统一完成验证要求匹配与“最新有效结果”选择（P0-01 / P0-02）。
// 规则：
//   - 按时间倒序扫描，跳过 STALE 记录与不匹配当前要求（命令/目录/作用域）的记录；
//   - 命中最新一条匹配记录后立即按该条决定，绝不越过新失败回退到旧绿灯；
//   - 日志缺失、工作区未知或零测试执行均判 uncertain（UNKNOWN）。
func selectProgrammaticEvidence(ev EvidenceSnapshot, check *CheckResult, req VerificationRequirement) evidenceMatchResult {
	cp := ev.Checkpoint
	if cp.WorkspaceUnknown {
		return evidenceMatchResult{State: evidenceUncertain, Reason: "工作区状态未知，无法确认验证有效性"}
	}

	records := make([]ValidationEvidence, len(ev.Validations), len(ev.Validations)+1)
	copy(records, ev.Validations)
	if check != nil && check.Executed && !isCheckRepresentedInValidations(*check, records) {
		records = append(records, ValidationEvidence{
			Command:              check.Command,
			CWD:                  check.CWD,
			ExitCode:             check.ExitCode,
			Passed:               check.Passed,
			ExplicitCheck:        true,
			CodeVersion:          check.CodeVersion,
			ContractVersion:      cp.ContractVersion,
			WorkspaceFingerprint: check.WorkspaceFingerprint,
			LogRef:               check.LogRef,
		})
	}

	for i := len(records) - 1; i >= 0; i-- {
		v := records[i]
		fresh := validationFreshnessFor(cp, v)
		if fresh == "STALE" {
			continue
		}
		ok, why := commandMatchesRequirement(req, v.Command, v.CWD, cp.WorkspaceRoot)
		if !ok {
			_ = why
			continue
		}
		logRef := strings.TrimSpace(v.LogRef)
		if fresh == "UNKNOWN" {
			return evidenceMatchResult{State: evidenceUncertain, LogRef: logRef, Reason: "验证记录对应工作区状态未知"}
		}
		if !v.Passed || v.ExitCode != 0 {
			return evidenceMatchResult{
				State:  evidenceFailed,
				LogRef: logRef,
				Reason: fmt.Sprintf("最新匹配验证 `%s` 失败（exit=%d）", v.Command, v.ExitCode),
			}
		}
		if logRef == "" {
			return evidenceMatchResult{
				State:  evidenceUncertain,
				Reason: fmt.Sprintf("最新匹配验证 `%s` 缺少日志引用", v.Command),
			}
		}
		logText, exists := ev.Logs[logRef]
		if !exists {
			return evidenceMatchResult{
				State:  evidenceUncertain,
				Reason: fmt.Sprintf("最新匹配验证 `%s` 指向的日志 %s 不存在", v.Command, logRef),
			}
		}
		if (req.Kind == "" || req.Kind == VerifyKindTest) && logIndicatesNoTestsRun(logText) {
			return evidenceMatchResult{
				State:  evidenceUncertain,
				LogRef: logRef,
				Reason: fmt.Sprintf("最新匹配验证 `%s` 未实际运行任何测试（no tests to run）", v.Command),
			}
		}
		return evidenceMatchResult{State: evidencePassed, LogRef: logRef}
	}
	return evidenceMatchResult{State: evidenceMissing, Reason: "未找到匹配当前要求与版本的真实执行记录"}
}

func isCheckRepresentedInValidations(c CheckResult, vals []ValidationEvidence) bool {
	cRef := strings.TrimSpace(c.LogRef)
	for _, v := range vals {
		if cRef != "" && strings.TrimSpace(v.LogRef) == cRef {
			return true
		}
		if v.ExplicitCheck &&
			strings.TrimSpace(v.Command) == strings.TrimSpace(c.Command) &&
			v.CodeVersion == c.CodeVersion &&
			v.WorkspaceFingerprint == c.WorkspaceFingerprint &&
			v.Passed == c.Passed &&
			v.ExitCode == c.ExitCode {
			return true
		}
	}
	return false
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

// refExistsInEvidence 检查单条引用是否真实存在于账本日志或文件 diff 中（不接受悬空 ValidationEvidence.LogRef）。
func refExistsInEvidence(ref string, ev EvidenceSnapshot) bool {
	if _, ok := ev.Logs[ref]; ok {
		return true
	}
	for _, f := range ev.Files {
		if f.DiffRef == ref {
			return true
		}
	}
	return false
}

// EvaluatePassGate 对 Judge 自报 PASS 做确定性校验，返回最终判定。
// spec 会先规范化（旧数据缺 AcceptanceItems 时补齐默认 R1），但不修改入参。
func EvaluatePassGate(spec TaskSpec, rev LoopReview, ev EvidenceSnapshot, check *CheckResult) PassGateResult {
	res := PassGateResult{
		Statuses:    map[string]string{},
		Evidence:    map[string]string{},
		ClaimedRefs: map[string][]string{},
	}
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
		return finishPassGate(res, spec, nil, nil, nil)
	}

	// 2) 解析逐项 criteria。
	entries, malformed, conflicts := parseCriteria(rev.Criteria, known)
	for id, ent := range entries {
		if len(ent.Refs) > 0 {
			res.ClaimedRefs[id] = append([]string(nil), ent.Refs...)
		}
	}
	if len(conflicts) > 0 {
		res.Verdict = "UNKNOWN"
		res.Issues = conflicts
		res.Summary = "criteria 存在自相矛盾：同一验收项给出冲突状态，不能 PASS"
		return finishPassGate(res, spec, entries, nil, nil)
	}
	if strict && len(malformed) > 0 {
		res.Verdict = "UNKNOWN"
		res.Issues = append([]string(nil), malformed...)
		res.Summary = "criteria 含非法或未解析的验收项结果，不能 PASS"
		return finishPassGate(res, spec, entries, nil, nil)
	}
	if !strict {
		// 旧协议：只对可解析条目的明确失败/未知做降级，不做覆盖与证据协议校验。
		res.Verdict, res.Issues = aggregateEntryFailures(entries, itemsByID, spec)
		if res.Verdict != "PASS" {
			res.Summary = firstNonEmptyText(strings.Join(res.Issues, "；"), "旧协议 criteria 与 PASS 不一致，降级")
		}
		verified := map[string]string{}
		for id, ent := range entries {
			if len(ent.Refs) > 0 {
				var okRefs []string
				for _, r := range ent.Refs {
					if refExistsInEvidence(r, ev) {
						okRefs = append(okRefs, r)
					}
				}
				if len(okRefs) > 0 {
					verified[id] = strings.Join(okRefs, "/")
				}
			}
		}
		return finishPassGate(res, spec, entries, verified, nil)
	}

	// 3) 新版协议：收集全部降级理由，优先级 FAIL > BLOCKED > UNKNOWN。
	verdict := "PASS"
	var issues []string
	var warnings []string
	forcedStatuses := map[string]string{}
	verifiedEvidence := map[string]string{}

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
	forceStatus := func(id, st string) {
		if forcedStatuses[id] == "unmet" {
			return
		}
		forcedStatuses[id] = st
	}

	if v, entryIssues := aggregateEntryFailures(entries, itemsByID, spec); v != "PASS" {
		mergeVerdict(v)
		issues = append(issues, entryIssues...)
	}

	var progItems []AcceptanceItem
	progSet := map[string]bool{}
	for _, it := range spec.AcceptanceItems {
		if !it.Required {
			continue
		}
		if it.Verification == AcceptanceVerifyProgrammatic || itemRequiresProgrammatic(it.Text) {
			id := strings.ToUpper(strings.TrimSpace(it.ID))
			progItems = append(progItems, it)
			progSet[id] = true
		}
	}

	// 逐项覆盖（P1-03）：
	//   - 只要给出 criteria，必须完整覆盖全部必达 R# 与全部 C#；
	//   - 未给出任何 criteria 时，只有“无显式验收项、无不可变约束、无程序验证要求”的纯审查任务可 PASS。
	if len(rev.Criteria) > 0 {
		var missing []string
		for _, it := range spec.AcceptanceItems {
			id := strings.ToUpper(strings.TrimSpace(it.ID))
			if it.Required && entries[id].Status == "" {
				missing = append(missing, id)
				forceStatus(id, "unknown")
			}
		}
		for i := range spec.Constraints {
			id := fmt.Sprintf("C%d", i+1)
			if entries[id].Status == "" {
				missing = append(missing, id)
				forceStatus(id, "unknown")
			}
		}
		if len(missing) > 0 {
			mergeVerdict("UNKNOWN")
			issues = append(issues, "criteria 未逐项覆盖必达验收项/不可变约束："+strings.Join(missing, ", "))
		}
	} else if explicitAcceptance || len(spec.Constraints) > 0 || len(progItems) > 0 {
		mergeVerdict("UNKNOWN")
		var reasons []string
		if explicitAcceptance {
			reasons = append(reasons, "显式验收项")
		}
		if len(spec.Constraints) > 0 {
			reasons = append(reasons, "不可变约束")
		}
		if len(progItems) > 0 {
			reasons = append(reasons, "程序化验证要求")
		}
		issues = append(issues, fmt.Sprintf("任务含%s，但 Judge 未给出逐项 criteria 覆盖", strings.Join(reasons, "/")))
	}

	// 4) 程序化验证要求：逐条匹配（AND）验证种类/命令/目录/作用域并取最新有效结果（P0-01 / P0-02）。
	for _, it := range progItems {
		id := strings.ToUpper(strings.TrimSpace(it.ID))
		reqs := effectiveItemRequirements(it)
		if len(reqs) == 0 {
			mergeVerdict("UNKNOWN")
			forceStatus(id, "unknown")
			issues = append(issues, fmt.Sprintf("验收项 %s 明确要求程序化验证，但缺少可判定的结构化要求", it.ID))
			continue
		}
		allPassed := true
		var itemRefs []string
		seenRef := map[string]bool{}
		for _, vr := range reqs {
			match := selectProgrammaticEvidence(ev, check, vr)
			if match.LogRef != "" {
				if _, exists := ev.Logs[match.LogRef]; exists && !seenRef[match.LogRef] {
					seenRef[match.LogRef] = true
					itemRefs = append(itemRefs, match.LogRef)
				}
			}
			label := requirementLabel(vr)
			switch match.State {
			case evidencePassed:
				// 仅保留程序级验证通过的真实日志引用。
			case evidenceFailed:
				allPassed = false
				mergeVerdict("FAIL")
				forceStatus(id, "unmet")
				issues = append(issues, fmt.Sprintf("验收项 %s 程序化验证（%s）未通过：%s", it.ID, label, match.Reason))
			default:
				allPassed = false
				mergeVerdict("UNKNOWN")
				forceStatus(id, "unknown")
				issues = append(issues, fmt.Sprintf("验收项 %s 明确要求程序化验证（%s），但缺少有效且匹配当前要求的执行证据：%s", it.ID, label, match.Reason))
			}
		}
		if len(itemRefs) > 0 && (allPassed || len(reqs) == 1) {
			verifiedEvidence[id] = strings.Join(itemRefs, "/")
		}
	}

	// 若任务显式配置了 Check，其最新匹配结果也必须通过。
	if check != nil {
		if !check.Executed {
			mergeVerdict("UNKNOWN")
			issues = append(issues, "已配置程序化检查，但当前 Check 未实际执行")
		} else {
			chkReq := verificationRequirementFromCheck(*check)
			chkMatch := selectProgrammaticEvidence(ev, check, chkReq)
			switch chkMatch.State {
			case evidencePassed:
			case evidenceFailed:
				mergeVerdict("FAIL")
				issues = append(issues, fmt.Sprintf("已配置程序化检查未通过：%s", chkMatch.Reason))
			default:
				mergeVerdict("UNKNOWN")
				issues = append(issues, fmt.Sprintf("已配置程序化检查证据不足：%s", chkMatch.Reason))
			}
		}
	}

	// 5) 严格校验 Judge 引用存在性（P1-04）：
	//    不再因存在程序验证而跳过；模型引用绝不覆盖程序事实证据 verifiedEvidence。
	for _, id := range sortedCriteriaIDs(entries) {
		ent := entries[id]
		if len(ent.Refs) == 0 {
			continue
		}
		var badRefs, goodRefs []string
		for _, r := range ent.Refs {
			if refExistsInEvidence(r, ev) {
				goodRefs = append(goodRefs, r)
			} else {
				badRefs = append(badRefs, r)
			}
		}
		if len(badRefs) > 0 && ent.Status == "PASS" {
			mergeVerdict("UNKNOWN")
			forceStatus(id, "unknown")
			msg := fmt.Sprintf("验收项 %s 引用了不存在的证据：%s", id, strings.Join(badRefs, "/"))
			issues = append(issues, msg)
			warnings = append(warnings, msg)
		}
		// 仅非程序化条目可使用通过存在性校验的 Judge 引用。
		if !progSet[id] && len(badRefs) == 0 && len(goodRefs) > 0 {
			verifiedEvidence[id] = strings.Join(goodRefs, "/")
		}
	}

	res.Warnings = warnings
	if verdict != "PASS" {
		res.Verdict = verdict
		res.Issues = issues
		res.Summary = firstNonEmptyText(strings.Join(issues, "；"), "验收证据与 PASS 不一致，降级")
	}
	return finishPassGate(res, spec, entries, verifiedEvidence, forcedStatuses)
}

// aggregateEntryFailures 把 criteria 中已知验收项/约束的 FAIL/UNKNOWN/BLOCKED 汇总为降级结论。
func aggregateEntryFailures(entries map[string]criteriaEntry, items map[string]AcceptanceItem, spec TaskSpec) (string, []string) {
	verdict := "PASS"
	var issues []string
	constraintSet := map[string]bool{}
	for i := range spec.Constraints {
		constraintSet[fmt.Sprintf("C%d", i+1)] = true
	}
	ids := sortedCriteriaIDs(entries)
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

// finishPassGate 填充验收项状态字段与经校验的真实证据引用（绝不使用模型自报引用覆盖）。
func finishPassGate(res PassGateResult, spec TaskSpec, entries map[string]criteriaEntry, verifiedEvidence, forcedStatuses map[string]string) PassGateResult {
	for id, ref := range verifiedEvidence {
		if ref != "" {
			res.Evidence[id] = ref
		}
	}
	for _, it := range spec.AcceptanceItems {
		id := strings.ToUpper(strings.TrimSpace(it.ID))
		status := ""
		if st, ok := forcedStatuses[id]; ok && st != "" {
			status = st
		} else if ent, ok := entries[id]; ok {
			status = statusToAcceptance(ent.Status)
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
		if st, ok := forcedStatuses[id]; ok && st != "" {
			res.Statuses[id] = st
		} else if ent, ok := entries[id]; ok {
			res.Statuses[id] = statusToAcceptance(ent.Status)
		} else if res.Verdict != "PASS" {
			res.Statuses[id] = "unknown"
		}
	}
	return res
}
