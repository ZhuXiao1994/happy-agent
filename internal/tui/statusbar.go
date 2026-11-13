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
	Provider    string // 供应商名（如 opendesign）
	Model       string // 模型名（如 deepseek-v4.1-flash）
	Thinking    string // 思考深度（如 high / off；未知则空）
	Mode        string // 运行模式（plan/default/yolo/goal；default 不显示）
	Pojia       bool   // 破甲是否开启
	Boundary    string // 权限边界（workspace / global；空则按 workspace 显示）
	TokPerSec   float64 // 最近一轮的吞吐（output tokens / 秒）
	ContextUsed int     // 当前上下文已用 token（最新一轮 input tokens）
	ContextMax  int     // 上下文窗口上限（0=未配置）
	CacheHitPct int     // 缓存命中率（0-100；-1 表示未知）
	Busy        bool    // 是否正在请求模型（true 时状态栏显示"⏳ 请求中…"）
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

	// 权限边界：workspace=限制在当前目录（灰，常态）；global=所有目录（橙，需醒目）。
	// 始终显示，让用户随时看清当前写入范围，不必去翻 /perm。
	switch d.Boundary {
	case "global":
		segs = append(segs, style.FG(style.Warn, i18n.T("status.perm.global")))
	default:
		segs = append(segs, style.FG(style.Muted, i18n.T("status.perm.workspace")))
	}

	// 运行模式（default 是常态，不显示以省空间；其它模式醒目标出）。
	switch d.Mode {
	case "plan":
		segs = append(segs, style.FG(style.Plan, "📝plan"))
	case "yolo":
		segs = append(segs, style.BG(style.Yolo, " yolo "))
	case "goal":
		segs = append(segs, style.FG(style.Goal, "🎯goal"))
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
