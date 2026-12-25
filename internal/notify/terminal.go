package notify

import (
	"fmt"
	"io"
	"strings"
)

// sanitizeOSC 移除全部 C0/C1 控制字符，避免恶意模型输出向终端注入额外转义序列。
func sanitizeOSC(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// writeTerminalNotification 发送 OSC 9 桌面终端通知（Windows Terminal / iTerm2 / ConEmu 等支持，
// 且可穿透 SSH 会话），并在 sound=true 时附带 BEL。
func writeTerminalNotification(w io.Writer, title, body string, sound bool) error {
	if w == nil {
		return fmt.Errorf("nil terminal writer")
	}
	msg := sanitizeOSC(title)
	if b := sanitizeOSC(body); b != "" {
		if msg != "" {
			msg += ": " + b
		} else {
			msg = b
		}
	}
	if msg == "" {
		msg = "happy-agent"
	}
	// OSC 9 使用 ST (\x1b\\) 结束，避免被终端误当作额外 BEL
	seq := "\x1b]9;" + msg + "\x1b\\"
	if sound {
		seq += "\x07"
	}
	_, err := io.WriteString(w, seq)
	return err
}
