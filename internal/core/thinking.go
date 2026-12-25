package core

import "strings"

// ThinkingLevels 是全局唯一的思考深度合法档位表（P2-01）。
// CLI、TUI、Web 与持久化加载必须共用此定义，避免各端校验分叉。
var ThinkingLevels = []string{"off", "low", "medium", "high", "max"}

// IsValidThinkingLevel 判断非空字符串是否为合法思考深度档位。
func IsValidThinkingLevel(s string) bool {
	switch s {
	case "off", "low", "medium", "high", "max":
		return true
	}
	return false
}

// NormalizeThinkingLevel 规范化并校验思考深度；空串表示未设置，非法值回落为空串。
func NormalizeThinkingLevel(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	if IsValidThinkingLevel(v) {
		return v
	}
	return ""
}
