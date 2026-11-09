package core

// stallTracker 判定"是否有进展"（docs/02 T9, docs/11 §4.7）。
// 只看有进展的信号，不把"尝试"当进展。
type stallTracker struct {
	idle     int // 连续无工具层进展的轮次
	attempts int // 连续工具调用次数（无论成败）
}

const stallThreshold = 10

// 即使没有"文件层"进展，只要模型在持续尝试不同命令，就不应判定卡死。
// 但无限尝试也要有上限，否则会烧钱。
const stallAttemptCeiling = 40

// newStallTracker 创建追踪器。
func newStallTracker() *stallTracker { return &stallTracker{} }

// note 记录一次工具结果，返回本次是否为进展。
func (t *stallTracker) note(tool string, summary string) bool {
	switch tool {
	case "Read", "Edit", "Write":
		t.idle = 0
		t.attempts = 0
		return true
	case "Bash":
		// 成功的 Bash 调用算进展。
		// 真实缺陷：此前 Bash 落到 default 分支，一律计为无进展——
		// agent 用 shell 分析二进制/列目录（真正有效的探索）会被误判为卡死。
		// 失败的调用走 noteFailure，仍计无进展，所以不会掩盖真卡住的场景。
		if summary != "" {
			t.idle = 0
			t.attempts = 0
			return true
		}
		t.idle++
		t.attempts++
		return false
	case "Grep", "Glob":
		// 有匹配才算进展（summary 为空视为无匹配，见各工具约定）
		if summary != "" {
			t.idle = 0
			t.attempts = 0
			return true
		}
		t.idle++
		t.attempts++
		return false
	default:
		t.idle++
		t.attempts++
		return false
	}
}

// noteFailure 记录一次失败的工具调用（失败不算进展，但算"尝试"）。
func (t *stallTracker) noteFailure() {
	t.idle++
	t.attempts++
}

// stalled 表示连续无进展是否达到阈值。
//
// 关键区分（真实基准暴露的问题）：
//   - 模型在"探索环境"时会连续失败（比如没装 gcc 就跑 -race，反复换命令试）
//     这不是卡死，杀掉它会误伤正常工作。
//   - 只有"长时间无进展 **且** 尝试次数也很多"才是真的原地打转。
//
// 所以：idle 达阈值 且 attempts 达上限 才判定卡死。
func (t *stallTracker) stalled() bool {
	return t.idle >= stallThreshold && t.attempts >= stallAttemptCeiling
}

// reset 在"这一轮不算失败"时清零（例如截断续写、进度恢复）。
func (t *stallTracker) reset() {
	t.idle = 0
	t.attempts = 0
}
