package tui

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"

	"happy-agent/internal/i18n"
	"happy-agent/internal/notify"
)

type notifyMockSession struct {
	*fakeSession
	settings notify.Settings
	testHits int
}

func (m *notifyMockSession) NotifySettings() notify.Settings { return m.settings }
func (m *notifyMockSession) SetNotifySettings(s notify.Settings) error {
	m.settings = s.Normalize()
	return nil
}
func (m *notifyMockSession) TestNotify(_ context.Context) (string, error) {
	m.testHits++
	return "mock-channel", nil
}

func TestREPLNotifyCommand(t *testing.T) {
	prev := string(i18n.Current())
	i18n.SetLang("zh")
	t.Cleanup(func() { i18n.SetLang(prev) })

	sess := &notifyMockSession{
		fakeSession: &fakeSession{mode: "default", boundary: "workspace"},
		settings:    notify.DefaultSettings(),
	}
	var out bytes.Buffer
	r := New(sess, "")
	r.interactive = false
	r.out = bufio.NewWriter(&out)
	r.in = bufio.NewReader(strings.NewReader(""))

	// 1) 无参查看状态
	_ = r.handleCommand("/notify")
	if !strings.Contains(out.String(), "auto") || !strings.Contains(out.String(), "10s") {
		t.Fatalf("expected status output, got %q", out.String())
	}

	// 2) 关闭 / 设置阈值 / 切通道 / 关声音
	out.Reset()
	_ = r.handleCommand("/notify off")
	if sess.settings.Enabled {
		t.Fatalf("expected Enabled=false after /notify off")
	}
	_ = r.handleCommand("/notify on")
	if !sess.settings.Enabled {
		t.Fatalf("expected Enabled=true after /notify on")
	}
	_ = r.handleCommand("/notify min 25")
	if sess.settings.MinSeconds != 25 {
		t.Fatalf("expected MinSeconds=25, got %d", sess.settings.MinSeconds)
	}
	_ = r.handleCommand("/notify channel flash")
	if sess.settings.Channel != notify.ChannelFlash {
		t.Fatalf("expected channel=flash, got %q", sess.settings.Channel)
	}
	_ = r.handleCommand("/notify sound off")
	if sess.settings.Sound {
		t.Fatalf("expected Sound=false")
	}

	// 3) 测试通知
	out.Reset()
	_ = r.handleCommand("/notify test")
	if sess.testHits != 1 || !strings.Contains(out.String(), "mock-channel") {
		t.Fatalf("expected test hit and mock-channel output, hits=%d out=%q", sess.testHits, out.String())
	}
}
