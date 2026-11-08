// Package style 定义绿色系主题（docs/07 §4.5）。
// 一律用语义名，换主题只改这一张表。
package style

// ANSI 256 色代码。Windows Terminal 支持真彩色，这些值在深/浅底终端都可读。
const (
	// User 是用户输入文字。
	User = "48"
	// Assistant 是 assistant 正文（近白灰；全绿正文刺眼）。
	Assistant = "252"
	// Tool 是工具卡片边框。
	Tool = "79"
	// ToolDone 是工具完成后的折叠态。
	ToolDone = "240"
	// Error 是错误。
	Error = "203"
	// Warn 是提示 / 越界授权。
	Warn = "214"
	// DiffAdd 是新增行。
	DiffAdd = "34"
	// DiffDel 是删除行。
	DiffDel = "131"
	// Pojia 是破甲注入的暗灰小字。
	Pojia = "243"
	// Yolo 是 yolo 警示（鲜红）。
	Yolo = "196"
	// Goal 是 goal 进度（浅绿）。
	Goal = "114"
	// Plan 是 plan 模式（灰绿）。
	Plan = "108"
	// Accent 是主强调绿（标题、关键项）。
	Accent = "78"
	// Muted 是次要信息。
	Muted = "244"
)

// enabled 由 Init 设置；不支持颜色时全部降级为纯文本。
var enabled = true

// Init 根据终端能力开关颜色。
func Init(noColor bool) { enabled = !noColor }

// FG 用前景色包裹文本。
func FG(code, s string) string {
	if !enabled || code == "" {
		return s
	}
	return "\x1b[38;5;" + code + "m" + s + "\x1b[0m"
}

// BG 用背景色包裹文本。
func BG(code, s string) string {
	if !enabled || code == "" {
		return s
	}
	return "\x1b[48;5;" + code + "m" + s + "\x1b[0m"
}

// Bold 加粗。
func Bold(s string) string {
	if !enabled {
		return s
	}
	return "\x1b[1m" + s + "\x1b[0m"
}

// Dim 变暗。
func Dim(s string) string {
	if !enabled {
		return s
	}
	return "\x1b[2m" + s + "\x1b[0m"
}
