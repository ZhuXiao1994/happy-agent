package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestV114_ExplicitModeAndApprovalFlags(t *testing.T) {
	t.Run("defaults_are_not_explicit", func(t *testing.T) {
		cfg := defaults()
		if cfg.ModeExplicit || cfg.ApprovalExplicit {
			t.Fatalf("默认值不应标记为 explicit: ModeExplicit=%v ApprovalExplicit=%v", cfg.ModeExplicit, cfg.ApprovalExplicit)
		}
		if cfg.Mode != "default" || cfg.Approval != "" {
			t.Fatalf("默认值异常: Mode=%q Approval=%q", cfg.Mode, cfg.Approval)
		}
	})

	t.Run("file_mode_and_approval_mark_explicit", func(t *testing.T) {
		dir := t.TempDir()
		p1 := filepath.Join(dir, "mode.toml")
		if err := os.WriteFile(p1, []byte("mode = \"default\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c1 := defaults()
		if err := applyFile(c1, p1); err != nil {
			t.Fatal(err)
		}
		if !c1.ModeExplicit || c1.Mode != "default" {
			t.Fatalf("配置文件显式 mode=\"default\" 必须置 ModeExplicit=true，实得 %+v", c1)
		}
		if c1.ApprovalExplicit {
			t.Fatal("未写 approval 时 ApprovalExplicit 应为 false")
		}

		p2 := filepath.Join(dir, "approval.toml")
		if err := os.WriteFile(p2, []byte("[modes]\napproval = \"ask\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c2 := defaults()
		if err := applyFile(c2, p2); err != nil {
			t.Fatal(err)
		}
		if !c2.ApprovalExplicit || c2.Approval != "ask" {
			t.Fatalf("配置文件显式 [modes].approval=\"ask\" 必须置 ApprovalExplicit=true，实得 %+v", c2)
		}
		if c2.ModeExplicit {
			t.Fatal("未写 mode 时 ModeExplicit 应为 false")
		}

		p3 := filepath.Join(dir, "top_approval.toml")
		if err := os.WriteFile(p3, []byte("approval = \"ask\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c3 := defaults()
		if err := applyFile(c3, p3); err != nil {
			t.Fatal(err)
		}
		if !c3.ApprovalExplicit || c3.Approval != "ask" {
			t.Fatalf("配置文件顶层 approval=\"ask\" 必须置 ApprovalExplicit=true，实得 %+v", c3)
		}
	})

	t.Run("env_marks_explicit", func(t *testing.T) {
		cfg := defaults()
		applyEnv(cfg, func(k string) string {
			switch k {
			case "HAPPY_MODE":
				return "default"
			case "HAPPY_APPROVAL":
				return "ask"
			}
			return ""
		})
		if !cfg.ModeExplicit || !cfg.ApprovalExplicit || cfg.Approval != "ask" {
			t.Fatalf("环境变量 HAPPY_MODE / HAPPY_APPROVAL 必须标记 explicit，实得 ModeExplicit=%v ApprovalExplicit=%v Approval=%q",
				cfg.ModeExplicit, cfg.ApprovalExplicit, cfg.Approval)
		}
	})
}
