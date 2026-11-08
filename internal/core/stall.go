package core

// stallTracker 判定"是否有进展"（docs/02 T9, docs/11 §4.7）。
// 只看有进展的信号，不把"尝试"当进展。
type stallTracker struct {
	idle int
}

const stallThreshold = 10

// newStallTracker 创建追踪器。
func newStallTracker() *stallTracker { return &stallTracker{} }

// note 记录一次工具结果，返回本次是否为进展。
func (t *stallTracker) note(tool string, summary string) bool {
	switch tool {
	case "Read", "Edit", "Write":
		t.idle = 0
		return true
	case "Grep", "Glob":
		// 有匹配才算进展（summary 为空视为无匹配，见各工具约定）
		if summary != "" {
			t.idle = 0
			return true
		}
		t.idle++
		return false
	default:
		t.idle++
		return false
	}
}

// noteFailure 记录一次失败的工具调用（失败不算进展）。
func (t *stallTracker) noteFailure() {
	t.idle++
}

// stalled 表示连续无进展是否达到阈值。
func (t *stallTracker) stalled() bool {
	return t.idle >= stallThreshold
}
