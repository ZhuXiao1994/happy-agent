// Package notify 提供零外部依赖的跨平台任务通知（Windows / macOS / Linux + 终端 OSC）。
//
// 设计原则（docs/design/22 §一）：
//   - 不被 internal/core import，仅由宿主层（TUI / Web / CLI）装配调用；
//   - 默认异步发送 + 5s 超时，绝不阻塞 Agent 主循环；
//   - 权限审批阻塞（KindApproval）不受最短耗时阈值限制，立即提醒；
//   - 支持 Web 浏览器通知自动去重（当活跃浏览器客户端已授权 Notification 时跳过 OS 弹窗）。
package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Kind 标识通知触发原因。
type Kind string

const (
	KindDone     Kind = "done"
	KindApproval Kind = "approval"
	KindError    Kind = "error"
	KindTest     Kind = "test"
)

// Channel 常量定义支持的通知通道。
const (
	ChannelAuto     = "auto"
	ChannelOS       = "os"
	ChannelTerminal = "terminal"
	ChannelFlash    = "flash"
	ChannelWeb      = "web"
	ChannelOff      = "off"
)

// Settings 是通知器的运行时配置（字段 JSON 标签直接供 Web API 使用）。
type Settings struct {
	Enabled    bool   `json:"enabled"`
	MinSeconds int    `json:"minSeconds"`
	OnDone     bool   `json:"onDone"`
	OnApproval bool   `json:"onApproval"`
	OnError    bool   `json:"onError"`
	Sound      bool   `json:"sound"`
	Channel    string `json:"channel"`
}

// DefaultSettings 返回默认通知配置。
func DefaultSettings() Settings {
	return Settings{
		Enabled:    true,
		MinSeconds: 10,
		OnDone:     true,
		OnApproval: true,
		OnError:    true,
		Sound:      true,
		Channel:    ChannelAuto,
	}
}

// Normalize 清洗配置字段，保证通道合法、阈值非负。
func (s Settings) Normalize() Settings {
	if s.MinSeconds < 0 {
		s.MinSeconds = 0
	}
	if s.MinSeconds > 3600 {
		s.MinSeconds = 3600
	}
	switch strings.ToLower(strings.TrimSpace(s.Channel)) {
	case ChannelAuto, ChannelOS, ChannelTerminal, ChannelFlash, ChannelWeb, ChannelOff:
		s.Channel = strings.ToLower(strings.TrimSpace(s.Channel))
	default:
		s.Channel = ChannelAuto
	}
	return s
}

// ValidChannel 判断通道字符串是否受支持。
func ValidChannel(ch string) bool {
	switch strings.ToLower(strings.TrimSpace(ch)) {
	case ChannelAuto, ChannelOS, ChannelTerminal, ChannelFlash, ChannelWeb, ChannelOff:
		return true
	default:
		return false
	}
}

// Event 描述一条待发送的通知事件。
type Event struct {
	Kind     Kind
	Title    string
	Body     string
	Duration time.Duration
	Force    bool // 为 true 时忽略 Enabled 与 MinSeconds 过滤（用于手动测试）
}

// osSenderFunc 便于单元测试替换平台原生通知发送器，不弹出真实系统弹窗。
type osSenderFunc func(ctx context.Context, ev Event, cfg Settings) (string, error)

const (
	sendTimeout = 5 * time.Second
	maxTitleLen = 120
	maxBodyLen  = 240
)

// ErrSuppressed 表示因配置关闭、未达阈值或已由 Web 端接管而跳过。
var ErrSuppressed = errors.New("notification suppressed")

// Notifier 负责按配置与平台能力派发通知。所有方法并发安全。
type Notifier struct {
	mu            sync.RWMutex
	cfg           Settings
	termW         io.Writer
	webSuppressed func() bool
	osSender      osSenderFunc
}

// New 创建通知器。
func New(cfg Settings) *Notifier {
	return &Notifier{
		cfg:      cfg.Normalize(),
		osSender: sendOS,
	}
}

// Settings 返回当前配置快照。
func (n *Notifier) Settings() Settings {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.cfg
}

// Update 更新运行时配置。
func (n *Notifier) Update(cfg Settings) {
	n.mu.Lock()
	n.cfg = cfg.Normalize()
	n.mu.Unlock()
}

// SetTerminalWriter 绑定 TUI 终端输出（仅在真实 TTY 下注入，用于 OSC 9 / BEL 提示）。
func (n *Notifier) SetTerminalWriter(w io.Writer) {
	n.mu.Lock()
	n.termW = w
	n.mu.Unlock()
}

// SetWebSuppressed 注入去重判断：当活跃浏览器页已授权 Notification API 时返回 true，
// 后端 OS 通道在 auto 模式下自动让路，避免前后端同时弹出两条重复通知。
func (n *Notifier) SetWebSuppressed(fn func() bool) {
	n.mu.Lock()
	n.webSuppressed = fn
	n.mu.Unlock()
}

// Notify 异步派发一条通知（永不阻塞调用方）。
func (n *Notifier) Notify(ev Event) {
	if n == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		_, _ = n.NotifySync(ctx, ev)
	}()
}

// NotifySync 同步发送一条通知，返回实际命中的通道名称（如 "windows-toast"、"osascript"、"notify-send"、"terminal-osc"、"web"）。
func (n *Notifier) NotifySync(ctx context.Context, ev Event) (string, error) {
	if n == nil {
		return "", ErrSuppressed
	}
	n.mu.RLock()
	cfg := n.cfg
	termW := n.termW
	webSup := n.webSuppressed
	sender := n.osSender
	n.mu.RUnlock()

	if !shouldDispatch(ev, cfg) {
		return "", ErrSuppressed
	}

	ev.Title = clipText(ev.Title, maxTitleLen)
	ev.Body = clipText(ev.Body, maxBodyLen)
	if ev.Title == "" {
		ev.Title = "happy-agent"
	}

	ch := cfg.Channel
	if ch == ChannelOff && !ev.Force {
		return "", ErrSuppressed
	}
	if ch == ChannelOff && ev.Force {
		ch = ChannelAuto
	}

	// Web 通道独占或 auto 模式下的前后端去重
	if ch == ChannelWeb {
		return "web", nil
	}
	if ch == ChannelAuto && !ev.Force && webSup != nil && webSup() {
		return "web", nil
	}

	// 纯终端通道
	if ch == ChannelTerminal {
		if termW == nil {
			return "", fmt.Errorf("terminal notification writer unavailable")
		}
		if err := writeTerminalNotification(termW, ev.Title, ev.Body, cfg.Sound); err != nil {
			return "", err
		}
		return "terminal-osc", nil
	}

	// OS 原生通道（auto / os / flash）
	if sender == nil {
		sender = sendOS
	}
	used, err := sender(ctx, ev, cfg)
	if err == nil {
		// TUI auto 模式下顺带补发静默 OSC 9（不重复响铃），兼容 SSH / Windows Terminal 标签页提示
		if ch == ChannelAuto && termW != nil {
			_ = writeTerminalNotification(termW, ev.Title, ev.Body, false)
		}
		return used, nil
	}

	// OS 通道失败（例如无桌面 Linux SSH 环境）时，auto 模式自动降级到终端 OSC
	if ch == ChannelAuto && termW != nil {
		if terr := writeTerminalNotification(termW, ev.Title, ev.Body, cfg.Sound); terr == nil {
			return "terminal-osc", nil
		}
	}
	return "", err
}

func shouldDispatch(ev Event, cfg Settings) bool {
	if ev.Force || ev.Kind == KindTest {
		return true
	}
	if !cfg.Enabled || cfg.Channel == ChannelOff {
		return false
	}
	switch ev.Kind {
	case KindApproval:
		// 审批阻塞必须立即通知，不受 MinSeconds 限制
		return cfg.OnApproval
	case KindDone:
		if !cfg.OnDone {
			return false
		}
		return ev.Duration >= time.Duration(cfg.MinSeconds)*time.Second
	case KindError:
		if !cfg.OnError {
			return false
		}
		return ev.Duration >= time.Duration(cfg.MinSeconds)*time.Second
	default:
		return true
	}
}

func clipText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	// 把换行/制表折叠成单空格，防止破坏终端 OSC 或单行通知展示
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-1]) + "…"
}
