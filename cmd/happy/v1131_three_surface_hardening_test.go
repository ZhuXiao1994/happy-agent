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
	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

func TestV1131_ThreeSurfaceDriftPermissionAndCrossSessionIsolation(t *testing.T) {
	t.Run("permission_and_boundary_intersection_never_escalates", func(t *testing.T) {
		if got := intersectPermission(core.PermAuto, core.PermReadOnly); got != core.PermReadOnly {
			t.Fatalf("auto+read-only must clamp to read-only, got %s", got)
		}
		if got := intersectPermission(core.PermAuto, core.PermAsk); got != core.PermAsk {
			t.Fatalf("auto+ask must clamp to ask, got %s", got)
		}
		if got := intersectPermission(core.PermReadOnly, core.PermAuto); got != core.PermReadOnly {
			t.Fatalf("read-only+auto must stay read-only, got %s", got)
		}
		if got := intersectBoundary("workspace", "global"); got != "workspace" {
			t.Fatalf("workspace+global must stay workspace, got %s", got)
		}
		if got := intersectBoundary("global", "workspace"); got != "workspace" {
			t.Fatalf("global+workspace must clamp to workspace, got %s", got)
		}
	})

	t.Run("live_resume_enforces_cross_session_isolation_and_read_only_clamp", func(t *testing.T) {
		home := t.TempDir()
		ws := t.TempDir()
		target := filepath.Join(ws, "a.go")
		if err := os.WriteFile(target, []byte("package a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		st := session.NewStore(home, ws)
		if err := st.Ensure(ws); err != nil {
			t.Fatal(err)
		}
		wA, err := st.NewSession(ws, "m")
		if err != nil {
			t.Fatal(err)
		}
		wA.NoteTurn("session A")
		_ = wA.Close()

		wB, err := st.NewSession(ws, "m")
		if err != nil {
			t.Fatal(err)
		}
		wB.NoteTurn("session B")
		defer wB.Close()

		prof, _ := core.ExpandModePreset("goal", "workspace", true)
		l := core.NewEvidenceLedger()
		l.BindWorkspace(ws)
		cpA := core.DurableCheckpoint{
			TaskID: "task-a", SessionID: wA.ID(), WorkspaceRoot: ws, Profile: prof,
			Stage: core.StageCompleted, VerifyStatus: core.VerifyPass, Round: 1, MaxRounds: 2,
			GoalStatus: "met", GoalRound: 1,
			BestCandidate:        "old PASS",
			WorkspaceFingerprint: core.SnapshotWorkspace(ws).Fingerprint,
			Evidence:             l.Snapshot(),
			Check:                &core.CheckSpec{Command: "go test", CWD: ws},
		}
		cpAPath := checkpointFilePath(st.Dir, wA.ID())
		if err := core.SaveCheckpoint(cpAPath, cpA); err != nil {
			t.Fatal(err)
		}

		// 1) 会话 B 无前缀 InspectCheckpoint / ResumeTask 不得串入会话 A 的检查点
		liveB := &liveSession{
			sess: core.NewSession(core.LoopConfig{Model: &scriptedCoreModel{name: "m"}, Tools: testNoopTools{}, WorkspaceRoot: ws, SessionID: wB.ID()}),
			store: st, writer: wB, wsRoot: ws, mode: "default", boundary: "workspace",
			usageLedger: core.NewUsageLedger(),
		}
		if _, err := liveB.InspectCheckpoint(""); err == nil {
			t.Fatal("session B InspectCheckpoint(\"\") must not silently expose session A checkpoint")
		}
		if _, err := liveB.ResumeTask(context.Background(), wA.ID(), false, false); err == nil || !strings.Contains(err.Error(), "不一致") {
			t.Fatalf("session B must refuse hijacking session A checkpoint without switching, got %v", err)
		}

		// 2) TUI /resume-task 与 Web /api/checkpoint/resume 对漂移的已完成 PASS 均不得返回旧 PASS
		if err := os.WriteFile(target, []byte("package a // drifted\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		wAReopen, err := st.OpenSession(session.IndexEntry{ID: wA.ID(), File: wA.ID() + ".jsonl"})
		if err != nil {
			t.Fatal(err)
		}
		defer wAReopen.Close()
		var observedModes []string
		liveA := &liveSession{
			sess:        core.NewSession(core.LoopConfig{Model: &scriptedCoreModel{name: "m"}, Tools: testNoopTools{}, WorkspaceRoot: ws, SessionID: wA.ID()}),
			store:       st, writer: wAReopen, wsRoot: ws, mode: "plan", boundary: "workspace",
			usageLedger: core.NewUsageLedger(),
			permMode:    func(m string) { observedModes = append(observedModes, m) },
		}
		// TUI path with --allow-drift
		var tuiOut bytes.Buffer
		repl := tui.New(liveA, "")
		repl.SetIO(strings.NewReader("/resume-task --allow-drift\n"), &tuiOut)
		if err := repl.Loop(context.Background()); err != nil {
			t.Fatalf("TUI /resume-task failed: %v", err)
		}
		if strings.Contains(tuiOut.String(), "verify=PASS") {
			t.Fatalf("TUI --allow-drift must NOT return old PASS on drifted disk:\n%s", tuiOut.String())
		}
		if len(observedModes) == 0 || observedModes[0] != "plan" {
			t.Fatalf("auto checkpoint resumed under plan must clamp to plan, got %v", observedModes)
		}

		// 重新写回漂移后的已完成 PASS 供 Web 路径测试
		if err := core.SaveCheckpoint(cpAPath, cpA); err != nil {
			t.Fatal(err)
		}
		wh := newWebHost(liveA)
		rec := doWebJSON(t, wh.handler(), http.MethodPost, "/api/checkpoint/resume", map[string]any{"allowDrift": true})
		if rec.Code != http.StatusOK {
			t.Fatalf("Web resume status=%d body=%s", rec.Code, rec.Body.String())
		}
		var webResp struct {
			VerifyStatus string `json:"verifyStatus"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &webResp); err != nil {
			t.Fatal(err)
		}
		if webResp.VerifyStatus == string(core.VerifyPass) {
			t.Fatalf("Web allowDrift must NOT return old PASS on drifted disk: %+v", webResp)
		}
	})
}

type testNoopTools struct{}

func (testNoopTools) Specs() []core.ToolSpec         { return nil }
func (testNoopTools) SpecsReadOnly() []core.ToolSpec { return nil }
func (testNoopTools) Exec(_ context.Context, _ string, _ []byte) (core.ToolOutcome, bool) {
	return core.ToolOutcome{Content: "blocked", IsError: true, Status: core.ToolStatusDenied}, true
}
