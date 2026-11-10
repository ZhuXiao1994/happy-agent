package core

import "regexp"

// RedactSecrets 把文本里形似密钥的片段打码。
//
// 为什么放在 core（里程碑 174）：有两处需要它，而且都是"会被用户分享出去"的地方：
//   - provider 错误转述（internal/llm/openai）：401 响应体会回显 api key
//   - 崩溃日志（cmd/happy）：panic 值可能带着含 key 的 error，
//     而日志末尾明确写着"反馈问题时请附上这个文件"
//
// 里程碑 172 只在 openai 包内做了一份，崩溃日志那条路没覆盖到——
// 又是"多路径只改一条"。放到 core 是为了两边共用同一份规则。
//
// 只打码**明显的密钥形态**，避免误伤正常文本：
//   - sk- 开头、至少 8 个字符
//   - "api key: xxx" / "api_key=xxx" / "Authorization: Bearer xxx" 后面跟的长串
func RedactSecrets(s string) string {
	s = skPattern.ReplaceAllString(s, "sk-****")
	s = apiKeyPattern.ReplaceAllString(s, "${1}****")
	return s
}

var (
	skPattern     = regexp.MustCompile(`sk-[A-Za-z0-9_\-]{8,}`)
	apiKeyPattern = regexp.MustCompile(`(?i)((?:api[_ ]?key|token|authorization)["'\s:=]*(?:bearer\s+)?)([A-Za-z0-9_\-\.]{12,})`)
)
