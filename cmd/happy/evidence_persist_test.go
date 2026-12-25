package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

// TestPhase2_LiveSessionPersistsEvidenceLedgerAndClears 验证：
// 1. liveSession.Run 结束后在本地 sessions/<id>.evidence.json 落盘完整证据账本；
// 2. ClearSession（/clear）同步清空内存账本，避免旧任务证据串台。
func TestPhase2_LiveSessionPersistsEvidenceLedgerAndClears(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatal(err)
	}

	m := &captureSystemModel{}
	sess := core.NewSession(core.LoopConfig{Model: m, Tools: noopRunner{}})
	live := &liveSession{
		sess:   sess,
		store:  st,
		wsRoot: ws,
		mode:   "default",
	}
	defer func() {
		live.mu.Lock()
		w := live.writer
		live.mu.Unlock()
		if w != nil {
			_ = w.Close()
		}
	}()

	res := live.Run(context.Background(), "改造订单模块\n约束：不得修改旧接口字段")
	if res.Reason != "completed" {
		t.Fatalf("期望 completed，实得 %q", res.Reason)
	}

	w := live.ensureWriter()
	evPath := filepath.Join(st.Dir, "sessions", w.ID()+".evidence.json")
	raw, err := os.ReadFile(evPath)
	if err != nil {
		t.Fatalf("应落盘本地证据账本 %s，实得错误: %v", evPath, err)
	}
	if !strings.Contains(string(raw), "不得修改旧接口字段") {
		t.Fatalf("落盘证据账本缺少不可变约束: %s", string(raw))
	}

	// /clear 应清空账本，不残留旧任务约束
	if err := live.ClearSession(); err != nil {
		t.Fatalf("ClearSession 失败: %v", err)
	}
	if live.sess.Ledger().HasEvidence() {
		t.Fatalf("ClearSession 后证据账本应被清空，实得: %+v", live.sess.Ledger().Snapshot())
	}
}
