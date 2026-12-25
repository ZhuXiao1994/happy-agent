package tui

import (
	"encoding/json"
	"strconv"
	"strings"
)

// 工具调用的终端展示（里程碑 206）。
//
// 真实反馈：TUI 里一个 Bash 调用只显示 "● Bash" / "✓ Bash 完成"，
// 用户看不到**到底执行了什么命令**，也就无法判断该不该信任/要不要中止。
// 单次任务路径（cmd/happy 的 renderEvent）同样如此。
//
// 事件里其实带着完整信息：core.ToolStartInfo.Args 是原始 JSON 参数，
// core.ToolEndInfo.Content 是工具返回文本。这里只做"显示层"的提取，
// 不改变模型看到的内容：
//   - 开始：工具名 + 一行目标（Bash 命令 / 文件路径 / 匹配模式）；
//   - 结束：摘要（已有）+ 有限行输出预览（Bash 与失败结果）。
//
// 预览必须**有上限**：工具输出动辄几百行，全量打印会淹掉对话，
// 也违背 docs/03 §4「工具输出是上下文爆炸的主要来源」。
const (
	// toolArgMaxRunes 是开始行里目标文本的上限（超出截断）。
	toolArgMaxRunes = 160
	// toolPreviewMaxLines 是结束行下方最多展示的输出行数（含省略提示行）。
	toolPreviewMaxLines = 3
	// toolPreviewLineRunes 是单行预览的上限（超长单行不铺满整个终端历史）。
	toolPreviewLineRunes = 200
)

// ToolArgsSummary 从工具调用参数里抽出"给人看的一行"。
//
// 参数是模型给的原始 JSON；不同工具取不同字段。外部工具（MCP）的参数
// 结构由外部进程定义，这里不猜，返回空串（只显示工具名）。
func ToolArgsSummary(name, rawArgs string) string {
	if rawArgs == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(rawArgs), &m); err != nil {
		return ""
	}
	get := func(k string) string {
		if v, ok := m[k].(string); ok {
			return v
		}
		return ""
	}
	switch name {
	case "Bash":
		cmd := clipOneLine(get("command"), toolArgMaxRunes)
		if cmd == "" {
			return ""
		}
		return "$ " + cmd
	case "Read", "Edit", "Write":
		return clipOneLine(get("path"), toolArgMaxRunes)
	case "Glob":
		return clipOneLine(get("pattern"), toolArgMaxRunes)
	case "Grep":
		pattern := clipOneLine(get("pattern"), toolArgMaxRunes)
		if path := clipOneLine(get("path"), toolArgMaxRunes); path != "" {
			return pattern + "  (" + path + ")"
		}
		return pattern
	}
	return ""
}

// ToolOutputPreview 返回工具结果下方要展示的有限预览行。
//
// 只对两类结果展示：
//   - Bash：任何结果（命令的 stdout/stderr 是"它做了什么"的直接证据）；
//   - 其它工具的失败结果：错误正文通常比 "错误" 两个字有用得多。
//
// 成功且非 Bash 的结果（如 Read 的文件正文）不预览——那是模型的工作材料，
// 不是用户需要逐行读的东西。
func ToolOutputPreview(name, content string, isError bool) []string {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	if name != "Bash" && !isError {
		return nil
	}
	// 权限拒绝的正文与摘要重复（摘要已是 "权限拒绝 · 原因"），不再预览。
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "权限拒绝") || strings.HasPrefix(trimmed, "用户拒绝并停止") {
		return nil
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	raw := strings.Split(content, "\n")
	lines := make([]string, 0, len(raw))
	for _, l := range raw {
		if strings.TrimSpace(l) == "" {
			continue // 跳过空行，省终端空间
		}
		// tools.Bash 在"成功但无输出"时返回这句占位；它不是输出，别当预览打出来。
		if strings.TrimSpace(l) == "(命令成功，无输出)" {
			continue
		}
		lines = append(lines, clipOneLine(l, toolPreviewLineRunes))
	}
	if len(lines) == 0 {
		return nil
	}
	// 最多显示 toolPreviewMaxLines 行；被截掉时把最后一行换成省略说明。
	if len(lines) > toolPreviewMaxLines {
		shown := lines[:toolPreviewMaxLines-1]
		return append(shown, "…（共 "+strconv.Itoa(len(lines))+" 行输出）")
	}
	return lines
}

// clipOneLine 把可能多行/超长的文本压成一行并截断。
func clipOneLine(s string, max int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}
