package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// paramHint 从工具的 JSON Schema 生成"参数清单"提示。
//
// 动机（docs/03 §5）：错误信息应当包含<下一步建议>。
// 缺少必填参数时，光说"缺少 path"没用——模型需要知道**正确的参数名和类型**。
// 把 schema 里的参数直接列出来，模型下一步就能自纠正。
func paramHint(schema json.RawMessage) string {
	var s struct {
		Properties map[string]struct {
			Type        string `json:"type"`
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(schema, &s); err != nil || len(s.Properties) == 0 {
		return ""
	}
	req := map[string]bool{}
	for _, r := range s.Required {
		req[r] = true
	}

	names := make([]string, 0, len(s.Properties))
	for n := range s.Properties {
		names = append(names, n)
	}
	sort.Strings(names)

	var parts []string
	for _, n := range names {
		p := s.Properties[n]
		kind := p.Type
		if kind == "" {
			kind = "any"
		}
		tag := "可选"
		if req[n] {
			tag = "必填"
		}
		parts = append(parts, fmt.Sprintf("%s(%s,%s)", n, tag, kind))
	}
	return "本工具参数: " + strings.Join(parts, ", ")
}

// missingParam 生成"缺少参数 + 完整参数清单"的错误信息。
func missingParam(schema json.RawMessage, name string) string {
	if h := paramHint(schema); h != "" {
		return fmt.Sprintf("缺少 %s 参数。%s", name, h)
	}
	return "缺少 " + name + " 参数。"
}
