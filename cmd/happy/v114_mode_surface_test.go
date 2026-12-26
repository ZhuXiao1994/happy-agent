package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

// TestV114_WebModeAndApprovalConvergence 覆盖 M01–M04 & M15 Web 入口：
// - GET /api/state 返回 canonical mode (plan/build/loop), approval, savedApproval, loopRounds=5
// - POST /api/mode 支持 plan/build/loop 与旧别名 default/yolo/goal，不静默提权
// - POST /api/approval 独立切换 ask/auto，Plan 下保持 read-only 并在退出 Plan 后恢复
func TestV114_WebModeAndApprovalConvergence(t *testing.T) {
	ws := t.TempDir()
	g, _ := perm.NewGuard(perm.Policy{Root: ws, Boundary: perm.BoundaryWorkspace})
	ap := &recordingApprover{choice: perm.ChoiceNo}
	gate := perm.NewGate(g, ap, perm.ModeBuild)

	var approvalOverride core.PermissionLevel
	live := &liveSession{
		mode:          "build",
		savedApproval: core.PermAsk,
		boundary:      "workspace",
		loopMaxRounds: 5,
		wsRoot:        ws,
		grantedDirs:   g.GrantedDirs,
	}
	live.permMode = func(mode string) {
		if approvalOverride != "" {
			applyPermModePreservingApproval(gate, g, mode)
			return
		}
		applyPermMode(gate, g, mode)
	}
	live.permApproval = func(level core.PermissionLevel) {
		approvalOverride = level
		gate.SetApprovalLevel(perm.ApprovalLevel(level))
	}

	wh := newWebHost(live)
	h := wh.handler()

	// 1) Initial state: build + ask + workspace + loopRounds=5
	rec := doWebJSON(t, h, http.MethodGet, "/api/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state status=%d body=%s", rec.Code, rec.Body.String())
	}
	var st webState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != "build" || st.Approval != "ask" || st.SavedApproval != "ask" || st.Boundary != "workspace" || st.LoopRounds != 5 {
		t.Fatalf("unexpected initial state: %+v", st)
	}

	// 2) Switch Build(Ask) -> Loop: MUST preserve Ask
	rec = doWebJSON(t, h, http.MethodPost, "/api/mode", map[string]any{"mode": "loop", "loopRounds": 8})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/mode loop status=%d body=%s", rec.Code, rec.Body.String())
	}
	if live.CanonicalMode() != "loop" || live.ApprovalLevel() != core.PermAsk || live.LoopRounds() != 8 {
		t.Fatalf("Build(Ask)->Loop must preserve Ask: mode=%s app=%s rounds=%d", live.CanonicalMode(), live.ApprovalLevel(), live.LoopRounds())
	}

	// 3) Switch Approval to Auto independently; Enter Plan -> forced read-only; Exit Plan -> restores Auto
	rec = doWebJSON(t, h, http.MethodPost, "/api/approval", map[string]any{"approval": "auto"})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/approval auto status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doWebJSON(t, h, http.MethodPost, "/api/mode", map[string]any{"mode": "plan"})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/mode plan status=%d body=%s", rec.Code, rec.Body.String())
	}
	if live.ApprovalLevel() != core.PermReadOnly || live.SavedApprovalLevel() != core.PermAuto {
		t.Fatalf("Plan must force read-only while saving Auto: eff=%s saved=%s", live.ApprovalLevel(), live.SavedApprovalLevel())
	}
	if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err == nil || len(ap.reqs) != 0 {
		t.Fatalf("Plan+saved Auto write must hard-deny without asking: err=%v reqs=%d", err, len(ap.reqs))
	}
	rec = doWebJSON(t, h, http.MethodPost, "/api/mode", map[string]any{"mode": "build"})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/mode build status=%d body=%s", rec.Code, rec.Body.String())
	}
	if live.ApprovalLevel() != core.PermAuto {
		t.Fatalf("leaving Plan must restore Auto, got %s", live.ApprovalLevel())
	}

	// 4) Legacy aliases: default -> build(ask), yolo -> build(auto), goal -> loop(legacyGoal=true, preserves saved)
	doWebJSON(t, h, http.MethodPost, "/api/mode", map[string]any{"mode": "default"})
	if live.CanonicalMode() != "build" || live.ApprovalLevel() != core.PermAsk || live.LegacyGoal() {
		t.Fatalf("default alias mismatch: mode=%s app=%s legacyGoal=%v", live.CanonicalMode(), live.ApprovalLevel(), live.LegacyGoal())
	}
	doWebJSON(t, h, http.MethodPost, "/api/mode", map[string]any{"mode": "goal"})
	if live.CanonicalMode() != "loop" || !live.LegacyGoal() || live.ApprovalLevel() != core.PermAsk {
		t.Fatalf("goal alias must stay legacyGoal and preserve Ask: mode=%s legacy=%v app=%s", live.CanonicalMode(), live.LegacyGoal(), live.ApprovalLevel())
	}
	doWebJSON(t, h, http.MethodPost, "/api/mode", map[string]any{"mode": "yolo"})
	if live.CanonicalMode() != "build" || live.ApprovalLevel() != core.PermAuto || live.LegacyGoal() {
		t.Fatalf("yolo alias mismatch: mode=%s app=%s legacyGoal=%v", live.CanonicalMode(), live.ApprovalLevel(), live.LegacyGoal())
	}

	// 5) Loop rounds clamp to max 20
	doWebJSON(t, h, http.MethodPost, "/api/mode", map[string]any{"mode": "loop", "loopRounds": 99})
	if got := live.LoopRounds(); got != 20 {
		t.Fatalf("loop rounds must cap at 20, got %d", got)
	}
}

// TestV114_BuildHasZeroJudgeCallsAndLegacyGoalCheckpointStaysLegacy 覆盖 M02 & 旧检查点不静默升级 Judge。
func TestV114_BuildHasZeroJudgeCallsAndLegacyGoalCheckpointStaysLegacy(t *testing.T) {
	ws := t.TempDir()
	home := t.TempDir()
	model := &scriptedCoreModel{
		name:  "mock",
		texts: []string{"build answer"},
	}
	judge := &scriptedCoreModel{name: "judge-should-not-run"}
	sess := core.NewSession(core.LoopConfig{
		Model:         model,
		JudgeModel:    judge,
		Tools:         testNoopTools{},
		WorkspaceRoot: ws,
	})
	live := &liveSession{
		sess:          sess,
		mode:          "build",
		savedApproval: core.PermAsk,
		boundary:      "workspace",
		wsRoot:        ws,
		usageLedger:   core.NewUsageLedger(),
	}
	res := live.Run(context.Background(), "explain closures")
	if res.Reason != "completed" || judge.calls != 0 || model.calls != 1 {
		t.Fatalf("Build must run single Session.Run with 0 judge calls: reason=%s modelCalls=%d judgeCalls=%d", res.Reason, model.calls, judge.calls)
	}

	// 旧 goal 检查点恢复时保持 VerifierSelf，绝不静默升级为 Judge
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatal(err)
	}
	w, err := st.NewSession(ws, "mock")
	if err != nil {
		t.Fatal(err)
	}
	sid := w.ID()
	w.NoteTurn("old goal")
	_ = w.Close()

	goalProf, _ := core.ExpandModePreset("goal", "workspace", false)
	l := core.NewEvidenceLedger()
	l.BindWorkspace(ws)
	cp := core.DurableCheckpoint{
		TaskID: "legacy-goal-1", SessionID: sid, WorkspaceRoot: ws, Profile: goalProf,
		UserPrompt: "old goal", Objective: "old goal", Stage: core.StageAwaitingModel, Round: 1, MaxRounds: 3,
		WorkspaceFingerprint: core.SnapshotWorkspace(ws).Fingerprint, Evidence: l.Snapshot(),
	}
	cpPath := checkpointFilePath(st.Dir, sid)
	if err := core.SaveCheckpoint(cpPath, cp); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "noop.txt"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	goalModel := &scriptedCoreModel{
		name:  "mock",
		texts: []string{"all set\n<goal_check>\nstatus: met\nevidence: done\n</goal_check>"},
	}
	gsess := core.NewSession(core.LoopConfig{
		Model: goalModel, JudgeModel: judge, Tools: testNoopTools{}, WorkspaceRoot: ws, SessionID: sid,
	})
	_, cpAfter, rerr := runIterativeTask(context.Background(), gsess, iterativeTaskOptions{
		TaskID: cp.TaskID, SessionID: sid, WorkspaceRoot: ws, CheckpointPath: cpPath,
		ResumeFrom: &cp, AllowWorkspaceDrift: true,
	})
	if rerr != nil {
		t.Fatalf("legacy goal resume failed: %v", rerr)
	}
	if cpAfter.Profile.Verifier != core.VerifierSelf || judge.calls != 0 {
		t.Fatalf("legacy goal checkpoint must NOT upgrade to Judge: verifier=%s judgeCalls=%d", cpAfter.Profile.Verifier, judge.calls)
	}
}

// TestV114_TUIPermAndModeAliases 验证 TUI /perm ask|auto 与 /mode 兼容别名输出。
func TestV114_TUIPermAndModeAliases(t *testing.T) {
	ws := t.TempDir()
	g, _ := perm.NewGuard(perm.Policy{Root: ws, Boundary: perm.BoundaryWorkspace})
	live := &liveSession{
		mode:          "build",
		savedApproval: core.PermAsk,
		boundary:      "workspace",
		wsRoot:        ws,
		grantedDirs:   g.GrantedDirs,
	}
	var out bytes.Buffer
	repl := tui.New(live, "")
	repl.SetIO(strings.NewReader("/perm auto\n/perm\n/mode default\n/mode yolo\n/quit\n"), &out)
	if err := repl.Loop(context.Background()); err != nil {
		t.Fatalf("TUI loop failed: %v", err)
	}
	txt := out.String()
	if !strings.Contains(txt, "审批策略已设为: auto") || !strings.Contains(txt, "当前审批策略: auto") {
		t.Fatalf("TUI /perm auto should update and show approval strategy:\n%s", txt)
	}
	if !strings.Contains(txt, "Build · Ask") || !strings.Contains(txt, "Build · Auto") {
		t.Fatalf("TUI /mode default/yolo should show legacy alias notes:\n%s", txt)
	}
}

func TestV114_FullApprovalSurfaceAndClamp(t *testing.T) {
	// 1. intersectPermission 严守绝不提权：auto 检查点 + full 参数仍钳位为 auto
	if got := intersectPermission(core.PermAuto, core.PermFull); got != core.PermAuto {
		t.Fatalf("auto checkpoint must not escalate to full: got %q", got)
	}
	if got := intersectPermission(core.PermFull, core.PermAuto); got != core.PermAuto {
		t.Fatalf("full checkpoint with explicit auto must clamp to auto: got %q", got)
	}

	// 2. Web POST /api/approval {"approval":"full"} + GET /api/state
	ws := t.TempDir()
	g, _ := perm.NewGuard(perm.Policy{Root: ws, Boundary: perm.BoundaryGlobal})
	gate := perm.NewGate(g, &recordingApprover{choice: perm.ChoiceNo}, perm.ModeBuild)
	live := &liveSession{
		mode:          "build",
		savedApproval: core.PermAsk,
		boundary:      "global",
		wsRoot:        ws,
		grantedDirs:   g.GrantedDirs,
		permApproval: func(level core.PermissionLevel) {
			gate.SetApprovalLevel(perm.ApprovalLevel(level))
		},
	}
	wh := newWebHost(live)
	rec := doWebJSON(t, wh.handler(), http.MethodPost, "/api/approval", map[string]any{"approval": "full"})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/approval full status=%d body=%s", rec.Code, rec.Body.String())
	}
	if live.ApprovalLevel() != core.PermFull || gate.ApprovalLevel() != perm.LevelFull {
		t.Fatalf("expected live & gate level full, got live=%q gate=%q", live.ApprovalLevel(), gate.ApprovalLevel())
	}
	stRec := doWebJSON(t, wh.handler(), http.MethodGet, "/api/state", nil)
	var st struct {
		Approval      string `json:"approval"`
		SavedApproval string `json:"savedApproval"`
	}
	if err := json.Unmarshal(stRec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Approval != "full" || st.SavedApproval != "full" {
		t.Fatalf("GET /api/state expected full/full, got %+v", st)
	}

	// 3. TUI /perm full
	var out bytes.Buffer
	repl := tui.New(live, "")
	repl.SetIO(strings.NewReader("/perm full\n/perm\n/quit\n"), &out)
	if err := repl.Loop(context.Background()); err != nil {
		t.Fatalf("TUI /perm full failed: %v", err)
	}
	if !strings.Contains(out.String(), "审批策略已设为: full") || !strings.Contains(out.String(), "仅本会话生效") {
		t.Fatalf("TUI /perm full output mismatch:\n%s", out.String())
	}
}
