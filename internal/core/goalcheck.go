package core

import "strings"

// goalCheckFilter 从流式文本增量里剔除 <goal_check> ... </goal_check> 块。
//
// 为什么需要它：`<goal_check>` 是 goal 模式的内部协议，由 RunGoal 解析后
// 从 TurnResult.Final 里剥掉。但 UI 是**边流式边打印**的，
// 等 Final 被剥时内容早已显示在屏幕上。
//
// 难点：标签可能被任意切分到多个 delta 里（`<goal` + `_check>`），
// 所以不能简单地对每个 delta 做字符串替换，必须维护状态并在
// 不确定时**暂扣**尾部若干个字符。
type goalCheckFilter struct {
	inside  bool   // 当前是否在 goal_check 块内
	pending string // 暂扣的尾部（可能是半个标签）
}

const (
	gcOpen  = "<goal_check>"
	gcClose = "</goal_check>"
)

// filter 处理一个文本增量，返回应展示的部分。
func (f *goalCheckFilter) filter(delta string) string {
	buf := f.pending + delta
	f.pending = ""
	var out strings.Builder

	for {
		if f.inside {
			// 找结束标签
			i := strings.Index(buf, gcClose)
			if i < 0 {
				// 可能被切断：暂扣末尾 len(gcClose)-1 个字符
				keep := len(gcClose) - 1
				if len(buf) > keep {
					f.pending = buf[len(buf)-keep:]
				} else {
					f.pending = buf
				}
				return out.String()
			}
			buf = buf[i+len(gcClose):]
			f.inside = false
			continue
		}

		// 不在块内：找开始标签
		i := strings.Index(buf, gcOpen)
		if i < 0 {
			// 可能被切断：暂扣末尾 len(gcOpen)-1 个字符
			keep := len(gcOpen) - 1
			if len(buf) > keep {
				out.WriteString(buf[:len(buf)-keep])
				f.pending = buf[len(buf)-keep:]
			} else {
				f.pending = buf
			}
			return out.String()
		}
		out.WriteString(buf[:i])
		buf = buf[i+len(gcOpen):]
		f.inside = true
	}
}

// flush 在流结束时取出暂扣的剩余文本。
func (f *goalCheckFilter) flush() string {
	s := f.pending
	f.pending = ""
	if f.inside {
		// 块未闭合，剩余内容也属于 goal_check，不展示
		return ""
	}
	return s
}
