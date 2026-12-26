package tui

import (
	"fmt"
	"strings"
	"time"

	"happy-agent/internal/i18n"
	"happy-agent/internal/tui/style"
)

// statusData 是底部固定状态栏需要展示的全部数据。
type statusData struct {
	Provider    string  // 供应商名（如 opendesign）
	Model       string  // 模型名（如 deepseek-v4.1-flash）
	Thinking    string  // 思考深度（如 high / off；未知则空）
	Mode        string  // 运行模式（plan/build/loop，兼容 default/yolo/goal）
	Approval    string  // 有效审批策略（read-only/ask/auto；空则省略后缀）
	Pojia       bool    // 破甲是否开启
	Workspace   string  // 当前工作区（basename 展示，如 happy-agent；空则不显示，T5）
	Boundary    string  // 权限边界（workspace / global；空则按 workspace 显示）
	TokPerSec   float64 // 最近一轮的吞吐（output tokens / 秒）
	ContextUsed int     // 当前上下文已用 token（最新一轮 input tokens）
	ContextMax  int     // 上下文窗口上限（0=未配置）
	CacheHitPct int     // 缓存命中率（0-100；-1 表示未知）
	Busy        bool    // 是否正在请求模型（true 时状态栏显示"⏳ 请求中…"）

	// 会话统计（对应 DSH「会话统计」面板）：累计轮次、步数、模型/工具用时、TTFT。
	Turns    int           // 用户轮次（发过几条用户消息）
	Steps    int           // 累计步数（各轮 TurnsRun 之和）
	ModelDur time.Duration // 累计模型用时（一轮墙钟 − 工具用时）
	ToolDur  time.Duration // 累计工具调用用时
	TTFT     time.Duration // 首 token 平均时延（TTFTTotal / TTFTCount）
	TTFTSeen bool          // 是否已有 TTFT 样本（决定是否展示）
}

// renderBottomBar 把 statusData 渲染成一行（不含换行、不含定位控制符）。
//
// 布局参考（单行，用 │ 分隔）：
//
//	opendesign · deepseek-v4.1-flash │ think:high │ 211 tok/s │ ctx 12.3k/64k (19%) │ 缓存 99%
//
// 全为默认/未知的段会被省略，避免空白噪音。
func renderBottomBar(d statusData) string {
	var segs []string

	// 请求中提示：放最前面，醒目橙黄，让用户知道模型正在跑。
	if d.Busy {
		segs = append(segs, style.FG(style.Warn, i18n.T("status.busy")))
	}

	// 供应商 · 模型
	var who []string
	if d.Provider != "" {
		who = append(who, style.FG(style.Accent, d.Provider))
	}
	if d.Model != "" {
		who = append(who, style.FG(style.User, d.Model))
	}
	if len(who) > 0 {
		segs = append(segs, strings.Join(who, style.FG(style.Muted, " · ")))
	}

	// 破甲状态：开=醒目色，关=灰。用 "破甲:开/关" 与 think:off 风格一致。
	if d.Pojia {
		segs = append(segs, style.FG(style.Pojia, i18n.T("status.pojia.on")))
	} else {
		segs = append(segs, style.FG(style.Muted, i18n.T("status.pojia.off")))
	}

	// 当前工作区（T5）：让用户随时看清"在哪个目录干活"。用文件夹图标 + 目录名。
	if d.Workspace != "" {
		segs = append(segs, style.FG(style.Accent, "📁 "+d.Workspace))
	}

	// 权限边界 + 有效审批策略：workspace=限制在当前目录，global=所有目录（越界写仍需确认）。
	permSuffix := ""
	switch d.Approval {
	case "read-only":
		permSuffix = "·只读"
	case "full":
		permSuffix = "·完全"
	case "auto":
		permSuffix = "·自动"
	case "ask":
		permSuffix = "·询问"
	}
	switch d.Boundary {
	case "global":
		segs = append(segs, style.FG(style.Warn, i18n.T("status.perm.global")+permSuffix))
	default:
		segs = append(segs, style.FG(style.Muted, i18n.T("status.perm.workspace")+permSuffix))
	}

	// 运行模式（plan / build / loop，兼容旧 default / yolo / goal）。
	switch d.Mode {
	case "plan":
		segs = append(segs, style.FG(style.Plan, "📝plan"))
	case "build":
		segs = append(segs, style.FG(style.Accent, "🔨build"))
	case "yolo":
		segs = append(segs, style.BG(style.Yolo, " yolo "))
	case "goal":
		segs = append(segs, style.FG(style.Goal, "🎯goal"))
	case "loop":
		segs = append(segs, style.FG(style.Plan, "🔁loop"))
	}

	// 思考深度
	if d.Thinking != "" {
		segs = append(segs, style.FG(style.Muted, i18n.T("status.thinking")+":")+style.FG(style.Goal, d.Thinking))
	}

	// 吞吐
	if d.TokPerSec > 0 {
		segs = append(segs, style.FG(style.Muted, fmt.Sprintf("%.0f tok/s", d.TokPerSec)))
	}

	// 上下文用量 / 占比
	if d.ContextUsed > 0 || d.ContextMax > 0 {
		used := humanTokens(d.ContextUsed)
		if d.ContextMax > 0 {
			pct := d.ContextUsed * 100 / d.ContextMax
			col := style.Muted
			if pct >= 85 {
				col = style.Error
			} else if pct >= 65 {
				col = style.Warn
			}
			segs = append(segs, style.FG(col,
				fmt.Sprintf("%s %s/%s (%d%%)", i18n.T("status.context"), used, humanTokens(d.ContextMax), pct)))
		} else {
			segs = append(segs, style.FG(style.Muted, i18n.T("status.context")+" "+used))
		}
	}

	// 缓存命中率
	if d.CacheHitPct >= 0 {
		segs = append(segs, style.FG(style.ToolDone, fmt.Sprintf("%s %d%%", i18n.T("status.cache"), d.CacheHitPct)))
	}

	if len(segs) == 0 {
		return ""
	}
	return strings.Join(segs, style.FG(style.Muted, " │ "))
}

// barSegments 把状态栏拆成两组：identity（身份/设置类）、metrics（用量/统计类）。
// 宽度足够时并成一行，不足时分两行。
func barSegments(d statusData) (identity, metrics []string) {
	// —— 身份/设置组 ——
	if d.Busy {
		identity = append(identity, style.FG(style.Warn, i18n.T("status.busy")))
	}
	var who []string
	if d.Provider != "" {
		who = append(who, style.FG(style.Accent, d.Provider))
	}
	if d.Model != "" {
		who = append(who, style.FG(style.User, d.Model))
	}
	if len(who) > 0 {
		identity = append(identity, strings.Join(who, style.FG(style.Muted, " · ")))
	}
	if d.Pojia {
		identity = append(identity, style.FG(style.Pojia, i18n.T("status.pojia.on")))
	} else {
		identity = append(identity, style.FG(style.Muted, i18n.T("status.pojia.off")))
	}
	// 当前工作区（T5）。
	if d.Workspace != "" {
		identity = append(identity, style.FG(style.Accent, "📁 "+d.Workspace))
	}
	permSuffix := ""
	switch d.Approval {
	case "read-only":
		permSuffix = "·只读"
	case "full":
		permSuffix = "·完全"
	case "auto":
		permSuffix = "·自动"
	case "ask":
		permSuffix = "·询问"
	}
	switch d.Boundary {
	case "global":
		identity = append(identity, style.FG(style.Warn, i18n.T("status.perm.global")+permSuffix))
	default:
		identity = append(identity, style.FG(style.Muted, i18n.T("status.perm.workspace")+permSuffix))
	}
	switch d.Mode {
	case "plan":
		identity = append(identity, style.FG(style.Plan, "📝plan"))
	case "build":
		identity = append(identity, style.FG(style.Accent, "🔨build"))
	case "yolo":
		identity = append(identity, style.BG(style.Yolo, " yolo "))
	case "goal":
		identity = append(identity, style.FG(style.Goal, "🎯goal"))
	case "loop":
		identity = append(identity, style.FG(style.Plan, "🔁loop"))
	}
	if d.Thinking != "" {
		identity = append(identity, style.FG(style.Muted, i18n.T("status.thinking")+":")+style.FG(style.Goal, d.Thinking))
	}

	// —— 用量/统计组 ——
	if d.TokPerSec > 0 {
		metrics = append(metrics, style.FG(style.Muted, fmt.Sprintf("%.0f tok/s", d.TokPerSec)))
	}
	if d.ContextUsed > 0 || d.ContextMax > 0 {
		used := humanTokens(d.ContextUsed)
		if d.ContextMax > 0 {
			pct := d.ContextUsed * 100 / d.ContextMax
			col := style.Muted
			if pct >= 85 {
				col = style.Error
			} else if pct >= 65 {
				col = style.Warn
			}
			// 同时显示"已用 token"与"窗口上限/占比"。
			metrics = append(metrics, style.FG(col,
				fmt.Sprintf("%s %s/%s (%d%%)", i18n.T("status.context"), used, humanTokens(d.ContextMax), pct)))
		} else {
			metrics = append(metrics, style.FG(style.Muted, i18n.T("status.context")+" "+used))
		}
	}
	if d.CacheHitPct >= 0 {
		metrics = append(metrics, style.FG(style.ToolDone, fmt.Sprintf("%s %d%%", i18n.T("status.cache"), d.CacheHitPct)))
	}
	// 会话统计：轮/步、模型用时、工具用时、TTFT（有样本才显示）。
	if d.Turns > 0 || d.Steps > 0 {
		metrics = append(metrics, style.FG(style.Muted,
			fmt.Sprintf("%s %d%s %d%s", i18n.T("status.turns"), d.Turns, i18n.T("status.turn_unit"),
				d.Steps, i18n.T("status.step_unit"))))
	}
	if d.ModelDur > 0 {
		metrics = append(metrics, style.FG(style.Muted,
			i18n.T("status.model_time")+" "+fmtDuration(d.ModelDur)))
	}
	if d.ToolDur > 0 {
		metrics = append(metrics, style.FG(style.Muted,
			i18n.T("status.tool_time")+" "+fmtDuration(d.ToolDur)))
	}
	if d.TTFTSeen && d.TTFT > 0 {
		metrics = append(metrics, style.FG(style.Muted,
			i18n.T("status.ttft")+" "+fmtDurationShort(d.TTFT)))
	}
	return identity, metrics
}

// renderBarLines 返回状态栏的 1~2 行文本（不含换行符）。
// 宽度足够放下一行就一行；否则拆成 identity / metrics 两行。
func renderBarLines(d statusData, width int) []string {
	identity, metrics := barSegments(d)
	sep := style.FG(style.Muted, " │ ")
	one := append(append([]string{}, identity...), metrics...)
	if len(one) == 0 {
		return nil
	}
	single := strings.Join(one, sep)
	// width<=0 未知宽度：保守用一行（由上层截断）。
	if width <= 0 {
		return []string{single}
	}
	if displayWidthANSI(single) <= width {
		return []string{single}
	}
	// 两行：identity 一行，metrics 一行（各行空则省略）。
	var out []string
	if len(identity) > 0 {
		out = append(out, strings.Join(identity, sep))
	}
	if len(metrics) > 0 {
		out = append(out, strings.Join(metrics, sep))
	}
	if len(out) == 0 {
		return []string{single}
	}
	return out
}

// displayWidthANSI 计算含 ANSI SGR 字符串的显示宽度（SGR 不计宽）。
func displayWidthANSI(s string) int {
	w := 0
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		if rs[i] == 0x1b && i+1 < len(rs) && rs[i+1] == '[' {
			j := i + 2
			for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
				j++
			}
			if j < len(rs) {
				j++
			}
			i = j - 1
			continue
		}
		if isWide(rs[i]) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

// fmtDuration 把时长格式化成 "750分55秒" 风格（分/秒；不足 1 分只显示秒）。
func fmtDuration(d time.Duration) string {
	total := int(d.Seconds())
	if total < 60 {
		return fmt.Sprintf("%d秒", total)
	}
	return fmt.Sprintf("%d分%d秒", total/60, total%60)
}

// fmtDurationShort 把时长格式化成紧凑形式（TTFT 用）：<1s 用 "0.4秒"，否则 "4.6秒"。
func fmtDurationShort(d time.Duration) string {
	sec := d.Seconds()
	if sec < 10 {
		return fmt.Sprintf("%.1f秒", sec)
	}
	return fmt.Sprintf("%.0f秒", sec)
}

// humanTokens 把 token 数格式化成 1.2k / 3.4M 这样的紧凑形式。
func humanTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		if n >= 10_000 {
			return fmt.Sprintf("%.0fk", float64(n)/1_000)
		}
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// updateFromResult 用一轮的结果更新状态栏里的动态部分。
// 由 REPL 在每轮结束后调用（事件 sink 与 Run 返回时都有数据）。
func (s *statusData) updateFromResult(inTokens, outTokens int, cacheHit bool, dur time.Duration) {
	s.ContextUsed = inTokens
	if dur > 0 && outTokens > 0 {
		s.TokPerSec = float64(outTokens) / dur.Seconds()
	}
	if cacheHit {
		s.CacheHitPct = 100
	} else {
		s.CacheHitPct = 0
	}
}

// updateFromResultPct 用一轮的结果与真实缓存命中率百分比（0-100；<0 表示未知）更新状态栏。
func (s *statusData) updateFromResultPct(inTokens, outTokens, cacheHitPct int, dur time.Duration) {
	s.ContextUsed = inTokens
	if dur > 0 && outTokens > 0 {
		s.TokPerSec = float64(outTokens) / dur.Seconds()
	}
	if cacheHitPct >= 0 {
		if cacheHitPct > 100 {
			cacheHitPct = 100
		}
		s.CacheHitPct = cacheHitPct
	} else if inTokens > 0 {
		s.CacheHitPct = 0
	}
}

// truncateANSI 按终端显示宽度截断一段含 ANSI SGR 的字符串，避免超宽折行。
//
// SGR 序列（\x1b[...m）整段保留且不计宽度；其它字符按 displayWidth 累加，
// 超过 maxWidth 即停止，末尾补 \x1b[0m 复位颜色。maxWidth<=0 表示不截断。
func truncateANSI(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return s
	}
	var b strings.Builder
	w := 0
	sawANSI := false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == 0x1b && i+1 < len(rs) && rs[i+1] == '[' {
			// 拷贝整段 CSI 序列直到终止字母（@-~）。
			j := i + 2
			for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
				j++
			}
			if j < len(rs) {
				j++ // 含终止字符
			}
			b.WriteString(string(rs[i:j]))
			sawANSI = true
			i = j - 1
			continue
		}
		rw := 1
		if isWide(r) {
			rw = 2
		}
		if w+rw > maxWidth {
			if sawANSI {
				b.WriteString("\x1b[0m") // 截断在有色区段时补复位
			}
			return b.String()
		}
		b.WriteRune(r)
		w += rw
	}
	return b.String()
}
