package tui

import (
	"strings"
	"testing"

	"happy-agent/internal/tui/style"
)

func TestRenderWelcome(t *testing.T) {
	out := RenderWelcome(WelcomeInfo{
		Workspace: `C:\work\proj`,
		Branch:    "main",
		Changes:   "2 个改动",
		Model:     "deepseek-chat",
		LastInfo:  "修 bug",
	})
	if !strings.Contains(out, "happy agent") {
		t.Fatal("应含标题")
	}
	if !strings.Contains(out, "C:\\work\\proj") {
		t.Fatal("应含工作区")
	}
	if !strings.Contains(out, "main") {
		t.Fatal("应含分支")
	}
}

func TestRenderWelcomeNoColor(t *testing.T) {
	style.Init(true)
	defer style.Init(false)
	out := RenderWelcome(WelcomeInfo{Workspace: "/p", Model: "m"})
	if strings.Contains(out, "\x1b[") {
		t.Fatal("禁用颜色后不应含 ANSI 转义")
	}
}

func TestRenderStatusDefaultEmpty(t *testing.T) {
	// 默认态全部省略
	if got := RenderStatus("default", "workspace", "off", "", 0, 200); got != "" {
		t.Fatalf("默认态应为空，实得 %q", got)
	}
}

func TestRenderStatusPlan(t *testing.T) {
	style.Init(true)
	out := RenderStatus("plan", "workspace", "off", "", 0, 200)
	if !strings.Contains(out, "plan") {
		t.Fatalf("应显示 plan: %q", out)
	}
}

func TestRenderStatusYolo(t *testing.T) {
	style.Init(true)
	out := RenderStatus("yolo", "workspace", "off", "", 0, 200)
	if !strings.Contains(out, "yolo") {
		t.Fatalf("应显示 yolo: %q", out)
	}
}

func TestRenderStatusGoal(t *testing.T) {
	style.Init(true)
	out := RenderStatus("goal", "workspace", "off", "", 12, 200)
	if !strings.Contains(out, "12/200") {
		t.Fatalf("应显示进度: %q", out)
	}
}

func TestRenderStatusGlobal(t *testing.T) {
	style.Init(true)
	out := RenderStatus("default", "global", "off", "", 0, 200)
	if !strings.Contains(out, "global") {
		t.Fatalf("应显示 global 边界: %q", out)
	}
}

func TestRenderStatusModel(t *testing.T) {
	style.Init(true)
	out := RenderStatus("default", "workspace", "off", "deepseek-chat", 0, 200)
	if !strings.Contains(out, "deepseek-chat") {
		t.Fatalf("应显示模型: %q", out)
	}
}

func TestDisplayWidth(t *testing.T) {
	if displayWidth("abc") != 3 {
		t.Fatal("ASCII 宽度应为字符数")
	}
	if displayWidth("中文") != 4 {
		t.Fatal("CJK 每字宽 2")
	}
	if displayWidth("a中") != 3 {
		t.Fatal("混合宽度计算错误")
	}
}

func TestPadRight(t *testing.T) {
	got := padRight("中", 4)
	if displayWidth(got) != 4 {
		t.Fatalf("补齐后宽度应为 4，实得 %d (%q)", displayWidth(got), got)
	}
}
