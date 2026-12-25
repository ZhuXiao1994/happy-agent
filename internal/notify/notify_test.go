package notify

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNotifierThresholdAndApprovalImmediate(t *testing.T) {
	n := New(DefaultSettings())
	var called []Event
	n.osSender = func(_ context.Context, ev Event, _ Settings) (string, error) {
		called = append(called, ev)
		return "mock-os", nil
	}

	// 完成耗时 3s < 默认 10s：不触发
	if ch, err := n.NotifySync(context.Background(), Event{
		Kind:     KindDone,
		Title:    "Done",
		Body:     "quick reply",
		Duration: 3 * time.Second,
	}); !errors.Is(err, ErrSuppressed) || ch != "" {
		t.Fatalf("short done should be suppressed, got ch=%q err=%v", ch, err)
	}

	// 完成耗时 12s >= 10s：触发
	if ch, err := n.NotifySync(context.Background(), Event{
		Kind:     KindDone,
		Title:    "Done",
		Body:     "long task",
		Duration: 12 * time.Second,
	}); err != nil || ch != "mock-os" {
		t.Fatalf("long done should fire, got ch=%q err=%v", ch, err)
	}

	// 权限审批耗时 0s：必须立即触发（不受 MinSeconds 限制）
	if ch, err := n.NotifySync(context.Background(), Event{
		Kind:     KindApproval,
		Title:    "Approval",
		Body:     "bash: rm -rf",
		Duration: 0,
	}); err != nil || ch != "mock-os" {
		t.Fatalf("approval should fire immediately, got ch=%q err=%v", ch, err)
	}

	if len(called) != 2 {
		t.Fatalf("expected 2 OS sends, got %d", len(called))
	}
}

func TestNotifierWebDeduplication(t *testing.T) {
	n := New(DefaultSettings())
	osCalls := 0
	n.osSender = func(_ context.Context, _ Event, _ Settings) (string, error) {
		osCalls++
		return "mock-os", nil
	}

	webActive := true
	n.SetWebSuppressed(func() bool { return webActive })

	// 活跃浏览器已接管通知：auto 模式跳过 OS 弹窗，返回 "web"
	ch, err := n.NotifySync(context.Background(), Event{Kind: KindApproval, Title: "Approve"})
	if err != nil || ch != "web" {
		t.Fatalf("expected web dedup, got ch=%q err=%v", ch, err)
	}
	if osCalls != 0 {
		t.Fatalf("OS sender should not be called when web handles notification")
	}

	// 浏览器断开后：自动回退 OS 弹窗
	webActive = false
	ch, err = n.NotifySync(context.Background(), Event{Kind: KindApproval, Title: "Approve"})
	if err != nil || ch != "mock-os" || osCalls != 1 {
		t.Fatalf("expected OS fallback after web disconnects, got ch=%q err=%v calls=%d", ch, err, osCalls)
	}

	// Force 测试模式不受 Web 去重抑制
	webActive = true
	ch, err = n.NotifySync(context.Background(), Event{Kind: KindTest, Title: "Test", Force: true})
	if err != nil || ch != "mock-os" || osCalls != 2 {
		t.Fatalf("expected forced test to hit OS sender, got ch=%q err=%v calls=%d", ch, err, osCalls)
	}
}

func TestNotifierTerminalFallbackAndSanitize(t *testing.T) {
	var buf bytes.Buffer
	n := New(DefaultSettings())
	n.SetTerminalWriter(&buf)
	n.osSender = func(_ context.Context, _ Event, _ Settings) (string, error) {
		return "", errors.New("no desktop")
	}

	// OS 失败时 auto 自动降级到 terminal-osc，并清除恶意控制字符
	ch, err := n.NotifySync(context.Background(), Event{
		Kind:  KindApproval,
		Title: "Happy\x1b[31mTitle",
		Body:  "Line1\n\x07Line2",
	})
	if err != nil || ch != "terminal-osc" {
		t.Fatalf("expected terminal-osc fallback, got ch=%q err=%v", ch, err)
	}
	out := buf.String()
	if !strings.HasPrefix(out, "\x1b]9;") {
		t.Fatalf("expected OSC 9 prefix, got %q", out)
	}
	if strings.Contains(out, "\x1b[31m") {
		t.Fatalf("control sequence was not sanitized: %q", out)
	}
}

func TestNotifierDisabledAndChannelOff(t *testing.T) {
	cfg := DefaultSettings()
	cfg.Enabled = false
	n := New(cfg)
	n.osSender = func(_ context.Context, _ Event, _ Settings) (string, error) {
		t.Fatalf("should not send when disabled")
		return "", nil
	}
	if _, err := n.NotifySync(context.Background(), Event{Kind: KindApproval, Title: "x"}); !errors.Is(err, ErrSuppressed) {
		t.Fatalf("expected ErrSuppressed when disabled, got %v", err)
	}
}
