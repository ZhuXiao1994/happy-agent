package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
	"happy-agent/internal/policy"
	"happy-agent/internal/tools"
	"happy-agent/internal/tui"
)

type fixedApprover struct {
	choice perm.Choice
	calls  int
}

func (a *fixedApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	a.calls++
	return a.choice
}

type scriptedCoreModel struct {
	name  string
	calls int
	texts []string
}

func (m *scriptedCoreModel) Name() string {
	if m.name != "" {
		return m.name
	}
	return "scripted-model"
}

func (m *scriptedCoreModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	idx := m.calls
	m.calls++
	txt := "default reply"
	if idx < len(m.texts) {
		txt = m.texts[idx]
	}
	ch := make(chan core.ModelDelta, 3)
	ch <- core.ModelDelta{Text: txt}
	ch <- core.ModelDelta{HasUsage: true, UsageIn: 10, UsageOut: 5}
	ch <- core.ModelDelta{Stop: "stop"}
	close(ch)
	return ch, nil
}

// TestV113A_RealPermPolicyToolsBashCheckChain 通过真实 perm.Gate -> policy.Hook -> tools.Bash
// 验证：
// 1. 真实 Bash 非零退出码与实际 CWD 透传到 CheckResult（不压扁为 1）；
// 2. 需批准命令在 ChoiceStop 下返回 aborted 且零续跑、零 Judge 调用；
// 3. 需批准命令在 ChoiceNo 下返回 completed/UNKNOWN，不冒充失败也不冒充通过；
// 4. 只读权限档位下非只读校验命令返回 blocked/BLOCKED。
func TestV113A_RealPermPolicyToolsBashCheckChain(t *testing.T) {
	ws := t.TempDir()
	guard, err := perm.NewGuard(perm.Policy{Root: ws, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("real_bash_exit_code_and_cwd", func(t *testing.T) {
		gate := perm.NewGate(guard, &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop)
		reg := tools.NewRegistry()
		reg.Add(&tools.Bash{Root: ws, Timeout: 10 * time.Second})
		runner := tools.AsRunnerWithHook(reg, policy.NewHook(gate, nil, ws))

		cmd := "exit 7"
		if runtime.GOOS == "windows" {
			cmd = "exit 7"
		}
		res := core.ToolCheckRunner(runner)(context.Background(), core.CheckSpec{Command: cmd})
		if res.Status != core.CheckFailed || !res.Executed || res.Passed {
			t.Fatalf("want executed CheckFailed, got %+v", res)
		}
		if res.ExitCode != 7 {
			t.Fatalf("want real ExitCode=7, got %d (output=%q)", res.ExitCode, res.Output)
		}
		if !sameDir(res.CWD, ws) {
			t.Fatalf("want actual CWD=%q, got %q", ws, res.CWD)
		}
	})

	t.Run("must_approve_choice_stop_aborts_loop_with_zero_extra_calls", func(t *testing.T) {
		ap := &fixedApprover{choice: perm.ChoiceStop}
		gate := perm.NewGate(guard, ap, perm.ModeLoop)
		reg := tools.NewRegistry()
		reg.Add(&tools.Bash{Root: ws, Timeout: 10 * time.Second})
		runner := tools.AsRunnerWithHook(reg, policy.NewHook(gate, nil, ws))

		mainM := &scriptedCoreModel{name: "main", texts: []string{"draft v1", "unexpected refine"}}
		judgeM := &scriptedCoreModel{name: "judge", texts: []string{"<loop_review>\nverdict: PASS\n</loop_review>"}}
		sess := core.NewSession(core.LoopConfig{Model: mainM, JudgeModel: judgeM, Tools: runner})

		// git push 命中 confirmPatterns（TierMustApprove），触发审批框并被 ChoiceStop 拒停
		res, refined := sess.RunLoopRefine(context.Background(), "ship it", core.LoopRefineConfig{
			MaxRounds: 2,
			Check:     &core.CheckSpec{Command: "git push origin main", CWD: ws},
		})
		if res.Reason != "aborted" || res.VerifyStatus != core.VerifyUnknown {
			t.Fatalf("want aborted/UNKNOWN, got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		if ap.calls != 1 || mainM.calls != 1 || judgeM.calls != 0 || refined != 0 {
			t.Fatalf("want 1 approval, 1 main, 0 judge, 0 refined; got ap=%d main=%d judge=%d refined=%d",
				ap.calls, mainM.calls, judgeM.calls, refined)
		}
	})

	t.Run("must_approve_choice_no_marks_unknown_not_fail_or_pass", func(t *testing.T) {
		ap := &fixedApprover{choice: perm.ChoiceNo}
		gate := perm.NewGate(guard, ap, perm.ModeLoop)
		reg := tools.NewRegistry()
		reg.Add(&tools.Bash{Root: ws, Timeout: 10 * time.Second})
		runner := tools.AsRunnerWithHook(reg, policy.NewHook(gate, nil, ws))

		mainM := &scriptedCoreModel{name: "main", texts: []string{"draft v1", "unexpected refine"}}
		judgeM := &scriptedCoreModel{name: "judge", texts: []string{"<loop_review>\nverdict: PASS\n</loop_review>"}}
		sess := core.NewSession(core.LoopConfig{Model: mainM, JudgeModel: judgeM, Tools: runner})

		res, refined := sess.RunLoopRefine(context.Background(), "ship it", core.LoopRefineConfig{
			MaxRounds: 2,
			Check:     &core.CheckSpec{Command: "git push origin main", CWD: ws},
		})
		if res.Reason != "completed" || res.VerifyStatus != core.VerifyUnknown {
			t.Fatalf("want completed/UNKNOWN, got reason=%q verify=%q", res.Reason, res.VerifyStatus)
		}
		if ap.calls != 1 || mainM.calls != 1 || judgeM.calls != 0 || refined != 0 {
			t.Fatalf("want 1 approval, 1 main, 0 judge, 0 refined; got ap=%d main=%d judge=%d refined=%d",
				ap.calls, mainM.calls, judgeM.calls, refined)
		}
	})

	t.Run("readonly_level_returns_blocked", func(t *testing.T) {
		roGuard, err := perm.NewGuard(perm.Policy{Root: ws, Boundary: perm.BoundaryWorkspace, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		gate := perm.NewGate(roGuard, &fixedApprover{choice: perm.ChoiceYes}, perm.ModeLoop)
		gate.SetApprovalLevel(perm.LevelReadOnly)
		reg := tools.NewRegistry()
		reg.Add(&tools.Bash{Root: ws, Timeout: 10 * time.Second})
		runner := tools.AsRunnerWithHook(reg, policy.NewHook(gate, nil, ws))

		mainM := &scriptedCoreModel{name: "main", texts: []string{"draft v1", "unexpected refine"}}
		judgeM := &scriptedCoreModel{name: "judge", texts: []string{"<loop_review>\nverdict: PASS\n</loop_review>"}}
		sess := core.NewSession(core.LoopConfig{Model: mainM, JudgeModel: judgeM, Tools: runner})

		res, _ := sess.RunLoopRefine(context.Background(), "check", core.LoopRefineConfig{
			MaxRounds: 2,
			Check:     &core.CheckSpec{Command: "git push origin main", CWD: ws},
		})
		if res.Reason != "blocked" || res.VerifyStatus != core.VerifyBlocked || mainM.calls != 1 || judgeM.calls != 0 {
			t.Fatalf("want blocked/BLOCKED with 1 main / 0 judge, got reason=%q verify=%q main=%d judge=%d",
				res.Reason, res.VerifyStatus, mainM.calls, judgeM.calls)
		}
	})
}

func sameDir(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	if ra, err := filepath.EvalSymlinks(aa); err == nil {
		aa = ra
	}
	if rb, err := filepath.EvalSymlinks(bb); err == nil {
		bb = rb
	}
	return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
}

// TestV113A_WebAndTUIAndCLIStopReasonConsistency 验收真实 Web / TUI / CLI 入口对拒停原因的一致传播。
func TestV113A_WebAndTUIAndCLIStopReasonConsistency(t *testing.T) {
	// 1. CLI reasonText 覆盖 aborted 与 check-timeout
	if got := reasonText(&core.TurnResult{Reason: "aborted"}); !strings.Contains(got, "用户中止") {
		t.Fatalf("CLI reasonText(aborted) mismatch: %q", got)
	}
	if got := reasonText(&core.TurnResult{Reason: "check-timeout"}); !strings.Contains(got, "超时") {
		t.Fatalf("CLI reasonText(check-timeout) mismatch: %q", got)
	}

	// 2. Web 真实入口：liveSession(loop+check) + webHost(handleSend + handleApprove choice=stop)
	ws := t.TempDir()
	guard, err := perm.NewGuard(perm.Policy{Root: ws, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	mainM := &scriptedCoreModel{name: "main", texts: []string{"web draft v1", "unexpected refine"}}
	judgeM := &scriptedCoreModel{name: "judge", texts: []string{"<loop_review>\nverdict: PASS\n</loop_review>"}}

	live := &liveSession{
		mode:          "loop",
		boundary:      "workspace",
		loopMaxRounds: 2,
		loopCheckCmd:  "git push origin main",
		wsRoot:        ws,
		usageLedger:   core.NewUsageLedger(),
	}
	h := newWebHost(live)
	h.baseCtx = context.Background()

	gate := perm.NewGate(guard, h, perm.ModeLoop)
	reg := tools.NewRegistry()
	reg.Add(&tools.Bash{Root: ws, Timeout: 10 * time.Second})
	runner := tools.AsRunnerWithHook(reg, policy.NewHook(gate, nil, ws))
	live.sess = core.NewSession(core.LoopConfig{
		Model:      mainM,
		JudgeModel: judgeM,
		Tools:      runner,
		OnEvent:    h.eventSink,
	})

	// 订阅 SSE 事件通道
	client := &webClient{ch: make(chan []byte, 64), done: make(chan struct{})}
	h.mu.Lock()
	h.clients[client] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, client)
		h.mu.Unlock()
	}()

	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"text":"run loop check"}`))
	req.Host = "127.0.0.1:17789"
	rec := httptest.NewRecorder()
	h.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/send failed: %d %s", rec.Code, rec.Body.String())
	}

	var doneData map[string]any
	sawLoopAborted := false
	deadline := time.After(5 * time.Second)
	for doneData == nil {
		select {
		case raw := <-client.ch:
			var ev struct {
				Type string         `json:"type"`
				Data map[string]any `json:"data"`
			}
			if err := json.Unmarshal(raw, &ev); err != nil {
				t.Fatal(err)
			}
			switch ev.Type {
			case "approval":
				id, _ := ev.Data["id"].(string)
				body, _ := json.Marshal(map[string]string{"id": id, "choice": "stop"})
				apReq := httptest.NewRequest(http.MethodPost, "/api/approve", bytes.NewReader(body))
				apReq.Host = "127.0.0.1:17789"
				apRec := httptest.NewRecorder()
				h.handler().ServeHTTP(apRec, apReq)
				if apRec.Code != http.StatusOK {
					t.Fatalf("POST /api/approve failed: %d %s", apRec.Code, apRec.Body.String())
				}
			case "loop":
				if ev.Data["phase"] == "aborted" {
					sawLoopAborted = true
				}
			case "done":
				doneData = ev.Data
			}
		case <-deadline:
			t.Fatal("timed out waiting for web done event after stop")
		}
	}

	if doneData["reason"] != "aborted" {
		t.Fatalf("Web done reason want aborted, got %+v", doneData)
	}
	if doneData["verifyStatus"] != string(core.VerifyUnknown) {
		t.Fatalf("Web done verifyStatus want UNKNOWN, got %+v", doneData)
	}
	if !sawLoopAborted {
		t.Fatal("Web SSE did not emit loop phase=aborted")
	}
	if mainM.calls != 1 || judgeM.calls != 0 {
		t.Fatalf("Web loop continued after stop: main=%d judge=%d", mainM.calls, judgeM.calls)
	}

	// 3. TUI 真实入口：草稿先发出 EvTurnFinished(completed)，随后 check 拒停返回 Reason=aborted，
	// REPL 必须输出用户中止提示而不静默吞掉。
	var tuiBuf bytes.Buffer
	tuiGate := perm.NewGate(guard, &fixedApprover{choice: perm.ChoiceStop}, perm.ModeLoop)
	tuiRunner := tools.AsRunnerWithHook(reg, policy.NewHook(tuiGate, nil, ws))
	tuiMain := &scriptedCoreModel{name: "main", texts: []string{"tui draft v1", "unexpected refine"}}
	tuiJudge := &scriptedCoreModel{name: "judge", texts: []string{"<loop_review>\nverdict: PASS\n</loop_review>"}}
	tuiLive := &liveSession{
		mode:          "loop",
		boundary:      "workspace",
		loopMaxRounds: 2,
		loopCheckCmd:  "git push origin main",
		wsRoot:        ws,
		usageLedger:   core.NewUsageLedger(),
	}
	r := tui.New(tuiLive, "")
	r.SetIO(strings.NewReader("run tui loop\n"), &tuiBuf)
	tuiLive.sess = core.NewSession(core.LoopConfig{
		Model:      tuiMain,
		JudgeModel: tuiJudge,
		Tools:      tuiRunner,
		OnEvent:    r.EventSink(),
	})
	_ = os.Setenv("NO_COLOR", "1")
	if err := r.Loop(context.Background()); err != nil {
		t.Fatalf("TUI REPL loop error: %v", err)
	}
	outStr := tuiBuf.String()
	if !strings.Contains(outStr, "用户中止") && !strings.Contains(outStr, "user aborted") {
		t.Fatalf("TUI output missing aborted notice after check refuse-and-stop:\n%s", outStr)
	}
	if tuiMain.calls != 1 || tuiJudge.calls != 0 {
		t.Fatalf("TUI loop continued after stop: main=%d judge=%d", tuiMain.calls, tuiJudge.calls)
	}
}
