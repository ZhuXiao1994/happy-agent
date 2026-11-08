package tools

import (
	"fmt"
	"strings"
)

// truncate 统一输出截断（docs/03 §4）。保留头尾并给出可操作的提示。
type truncateMode int

const (
	truncHead truncateMode = iota
	truncTail
	truncHeadTail
)

func truncate(s string, mode truncateMode, limitLines int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= limitLines {
		return s
	}
	switch mode {
	case truncTail:
		kept := lines[len(lines)-limitLines:]
		return fmt.Sprintf("... [省略前 %d 行]\n%s", len(lines)-limitLines, strings.Join(kept, "\n"))
	case truncHead:
		kept := lines[:limitLines]
		return fmt.Sprintf("%s\n... [省略后 %d 行，用更精确的 pattern 缩小范围]", strings.Join(kept, "\n"), len(lines)-limitLines)
	default: // HeadTail
		head := limitLines / 3
		tail := limitLines - head
		if head < 1 {
			head = 1
		}
		a := lines[:head]
		b := lines[len(lines)-tail:]
		return fmt.Sprintf("%s\n... [省略中间 %d 行] ...\n%s",
			strings.Join(a, "\n"), len(lines)-head-tail, strings.Join(b, "\n"))
	}
}

// snippet 把长文本压成一行摘要（工具卡用）。
func snippet(s string, max int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
