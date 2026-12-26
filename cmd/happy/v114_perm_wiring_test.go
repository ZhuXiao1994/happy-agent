package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

// TestV114_LiveSessionApprovalOrthogonality 验证 cmd/happy 层 M01/M04 接线：
// 1. 保存 Auto 档位后进入 Plan 强制 ReadOnly（写操作硬拒 0 弹窗）；退出 Plan 恢复保存的 Auto；
// 2. 保存 Ask 档位后在 default / loop / yolo 间切换（经显式 approvalOverride）不静默提权。
func TestV114_LiveSessionApprovalOrthogonality(t *testing.T) {
	root := t.TempDir()
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryGlobal})
	if err != nil {
		t.Fatal(err)
	}
	ap := &recordingApprover{choice: perm.ChoiceNo}
	gate := perm.NewGate(g, ap, perm.ModeBuild)

	var approvalOverride core.PermissionLevel
	live := &liveSession{mode: "build", boundary: "global"}
	live.permMode = func(mode string) {
		if approvalOverride != "" {
			applyPermModePreservingApproval(gate, g, mode)
			return
		}
		applyPermMode(gate, g, mode)
	}
	live.permApproval = func(level core.PermissionLevel) {
		approvalOverride = level
		if level == "" {
			applyPermMode(gate, g, live.Mode())
		} else {
			gate.SetApprovalLevel(perm.ApprovalLevel(level))
		}
	}

	// 保存 Auto → 进 Plan 强制只读 → 出 Plan 恢复 Auto
	live.SetApprovalLevel(core.PermAuto)
	live.SetMode("plan")
	if got := live.ApprovalLevel(); got != core.PermReadOnly {
		t.Fatalf("Plan 下 live.ApprovalLevel() 应为 read-only，实得 %q", got)
	}
	if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err == nil || len(ap.reqs) != 0 {
		t.Fatalf("Plan+saved Auto+Global 写操作必须硬拒且 0 弹窗，err=%v reqs=%d", err, len(ap.reqs))
	}
	live.SetMode("build")
	if got := live.ApprovalLevel(); got != core.PermAuto || gate.ApprovalLevel() != perm.LevelAuto {
		t.Fatalf("退出 Plan 后应恢复 saved Auto，live=%q gate=%q", got, gate.ApprovalLevel())
	}

	// 保存 Ask → 切到 loop 不得静默提权为 Auto
	live.SetApprovalLevel(core.PermAsk)
	live.SetMode("loop")
	if got := live.ApprovalLevel(); got != core.PermAsk || gate.ApprovalLevel() != perm.LevelAsk {
		t.Fatalf("显式 Ask 切到 loop 后不得静默提权，live=%q gate=%q", got, gate.ApprovalLevel())
	}
	if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err == nil || len(ap.reqs) != 1 || ap.reqs[0].MustApprove {
		t.Fatalf("Loop(Ask) 下工作区内写应触发普通审批（MustApprove=false），err=%v reqs=%+v", err, ap.reqs)
	}
}

// TestV114_ResolveResumePermission 验证 CLI --resume-task 权限解析规则：
// - 未显式指定 CLI 权限/模式时保留检查点原授权（避免默认 default/ask 误降级 auto）；
// - 显式指定更严权限/模式（--approval ask / --plan / --mode default）时向下钳位；
// - 显式指定更宽权限（--approval auto）绝不将 ask/read-only 检查点提权。
func TestV114_ResolveResumePermission(t *testing.T) {
	cases := []struct {
		name     string
		cpPerm   core.PermissionLevel
		explicit bool
		curMode  string
		override core.PermissionLevel
		want     core.PermissionLevel
	}{
		{"unflagged_preserves_auto", core.PermAuto, false, "default", "", core.PermAuto},
		{"unflagged_preserves_ask", core.PermAsk, false, "default", "", core.PermAsk},
		{"unflagged_preserves_ro", core.PermReadOnly, false, "default", "", core.PermReadOnly},
		{"unflagged_empty_defaults_ask", "", false, "default", "", core.PermAsk},
		{"explicit_ask_clamps_auto", core.PermAuto, true, "default", core.PermAsk, core.PermAsk},
		{"explicit_default_mode_clamps_auto", core.PermAuto, true, "default", "", core.PermAsk},
		{"explicit_plan_clamps_auto", core.PermAuto, true, "plan", "", core.PermReadOnly},
		{"explicit_auto_never_escalates_ask", core.PermAsk, true, "yolo", core.PermAuto, core.PermAsk},
		{"explicit_auto_never_escalates_ro", core.PermReadOnly, true, "yolo", core.PermAuto, core.PermReadOnly},
	}
	for _, tc := range cases {
		if got := resolveResumePermission(tc.cpPerm, tc.explicit, tc.curMode, tc.override); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	// 边界始终与当前边界取交集（global checkpoint + 默认 workspace → workspace）
	if got := intersectBoundary("global", "workspace"); got != "workspace" {
		t.Fatalf("boundary intersection failed: got %q, want workspace", got)
	}
}

// TestV114_ResumeRespectsPersistentConfigClamping 真实 CLI 子进程反例：
// 持久配置显式收紧权限（approval = "ask" 或 mode = "default"）时，
// 即使不传任何 CLI mode/approval 参数，恢复旧 auto 检查点也必须服从新的 ask 策略。
func TestV114_ResumeRespectsPersistentConfigClamping(t *testing.T) {
	bin := buildTempHappyBinary(t)

	cases := []struct {
		name      string
		configTxt string
	}{
		{"config_explicit_approval_ask", "approval = \"ask\"\n"},
		{"config_explicit_mode_default", "mode = \"default\"\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			ws := t.TempDir()
			counterFile := filepath.Join(ws, "counter.txt")
			script := fmt.Sprintf(`package main
import "os"
func main() {
	b, _ := os.ReadFile(%q)
	_ = os.WriteFile(%q, append(b, '1'), 0600)
}
`, counterFile, counterFile)
			if err := os.WriteFile(filepath.Join(ws, "touch.go"), []byte(script), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.configTxt), 0o600); err != nil {
				t.Fatal(err)
			}

			st := session.NewStore(home, ws)
			if err := st.Ensure(ws); err != nil {
				t.Fatal(err)
			}
			w, err := st.NewSession(ws, "mock-model")
			if err != nil {
				t.Fatal(err)
			}
			sessID := w.ID()
			w.NoteTurn("run touch")
			_ = w.Close()

			prof, err := core.ExpandModePreset("goal", "workspace", false)
			if err != nil {
				t.Fatal(err)
			}
			l := core.NewEvidenceLedger()
			l.BindWorkspace(ws)
			cp := core.DurableCheckpoint{
				TaskID:               "task-clamp-" + tc.name,
				SessionID:            sessID,
				WorkspaceRoot:        ws,
				Profile:              prof,
				UserPrompt:           "run touch",
				Objective:            "run touch",
				Stage:                core.StageAwaitingModel,
				Round:                1,
				MaxRounds:            3,
				WorkspaceFingerprint: core.SnapshotWorkspace(ws).Fingerprint,
				Evidence:             l.Snapshot(),
			}
			cpPath := checkpointFilePath(st.Dir, sessID)
			if err := core.SaveCheckpoint(cpPath, cp); err != nil {
				t.Fatal(err)
			}

			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if writeModelsProbeIfRequested(w, r) {
					return
				}
				n := calls.Add(1)
				if n == 1 {
					writeSSEToolCall(w, "c1", "Bash", `{"command":"go run touch.go"}`, 10, 5)
					return
				}
				writeSSEText(w, "done\n<goal_check>\nstatus: met\nevidence: ok\n</goal_check>", 10, 5)
			}))
			defer srv.Close()

			cmd := exec.Command(bin, "--resume-task", cpPath, "--workspace", ws)
			cmd.Dir = ws
			var env []string
			for _, kv := range os.Environ() {
				if strings.HasPrefix(kv, "HAPPY_") {
					continue
				}
				env = append(env, kv)
			}
			cmd.Env = append(env,
				"HAPPY_TEST_HOME="+home,
				"HAPPY_BASE_URL="+srv.URL+"/v1",
				"HAPPY_MODEL=mock-model",
				"HAPPY_API_KEY=mock-key",
			)
			cmd.Stdin = strings.NewReader("n\n")
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			if err := cmd.Run(); err != nil {
				t.Fatalf("resume command failed: %v\n%s", err, out.String())
			}

			// counter 必须为 0：说明旧 auto 检查点被持久配置钳位为 ask，未静默放行工作区内非只读 Bash
			if data, _ := os.ReadFile(counterFile); len(data) != 0 {
				t.Fatalf("expected counter=0 when persistent config clamps auto->ask, got %q\n%s", string(data), out.String())
			}
			cpAfter, err := core.LoadCheckpoint(cpPath)
			if err != nil {
				t.Fatal(err)
			}
			if cpAfter.Profile.Permission != core.PermAsk {
				t.Fatalf("expected checkpoint permission clamped to ask, got %q\n%s", cpAfter.Profile.Permission, out.String())
			}
		})
	}
}

// TestV114_GrantedDirsVisibleInTUIAndWeb 验证「本目录允许」状态在 TUI /perm 与 Web /api/state 可见。
func TestV114_GrantedDirsVisibleInTUIAndWeb(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	g, err := perm.NewGuard(perm.Policy{Root: ws, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	g.GrantDir("pkg")

	live := &liveSession{
		mode:        "default",
		boundary:    "workspace",
		wsRoot:      ws,
		grantedDirs: g.GrantedDirs,
	}

	// TUI /perm
	var out bytes.Buffer
	repl := tui.New(live, "")
	repl.SetIO(strings.NewReader("/perm\n"), &out)
	if err := repl.Loop(context.Background()); err != nil {
		t.Fatalf("TUI /perm failed: %v", err)
	}
	if !strings.Contains(out.String(), "pkg") {
		t.Fatalf("TUI /perm 应展示已授权目录 pkg，实得:\n%s", out.String())
	}

	// Web /api/state
	wh := newWebHost(live)
	rec := doWebJSON(t, wh.handler(), http.MethodGet, "/api/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("Web /api/state status=%d body=%s", rec.Code, rec.Body.String())
	}
	var st struct {
		GrantedDirs []string `json:"grantedDirs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.GrantedDirs) != 1 || st.GrantedDirs[0] != "pkg" {
		t.Fatalf("Web /api/state grantedDirs 应为 [\"pkg\"]，实得 %+v", st.GrantedDirs)
	}
}
