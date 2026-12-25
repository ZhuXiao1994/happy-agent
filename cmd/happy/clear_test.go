package main

import (
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

// 里程碑 221：/clear 的 liveSession 语义——内存历史、落盘记录、统计一起清，
// 会话 id/文件与 writer 不动；清完还能继续聊。
func TestLiveSessionClearSession(t *testing.T) {
	home := t.TempDir()
	ws := `C:\ws-clear-test`
	st := session.NewStore(home, ws)
	if err := st.Ensure(ws); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	w, err := st.NewSession(ws, "mock")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := w.Append(session.Record{T: "user", Text: "旧问题"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	w.NoteTurn("旧问题")

	sess := core.NewSession(core.LoopConfig{})
	sess.History().Append(core.Message{Role: core.RoleUser, Text: "旧问题"})
	sess.History().Append(core.Message{Role: core.RoleAssistant, Text: "旧回答"})

	l := &liveSession{
		sess: sess, writer: w, store: st,
		restoredHistory: true, goalObjective: "旧目标",
		statTurns: 3, statSteps: 7,
		statModelDur: time.Second, statToolDur: 2 * time.Second,
		statTTFTTotal: 4 * time.Second, statTTFTCount: 2, pendingSteps: 1,
	}
	if err := l.ClearSession(); err != nil {
		t.Fatalf("ClearSession: %v", err)
	}

	if got := sess.History().Len(); got != 0 {
		t.Errorf("清空后内存历史应为空，实得 %d 条", got)
	}
	recs, err := w.Records()
	if err != nil {
		t.Fatalf("Records: %v", err)
	}
	if len(recs) != 1 || recs[0].T != "meta" {
		t.Errorf("清空后 JSONL 应只剩 1 条 meta，实得 %+v", recs)
	}
	if l.restoredHistory {
		t.Error("清空后 restoredHistory 应为 false（writer 与空历史一致）")
	}
	if l.goalObjective != "" {
		t.Errorf("清空后 goal 目标应重置，实得 %q", l.goalObjective)
	}
	st2 := l.SessionStats()
	if st2.Turns != 0 || st2.Steps != 0 || st2.ModelDur != 0 || st2.ToolDur != 0 || st2.TTFTSeen {
		t.Errorf("清空后会话统计应全部归零，实得 %+v", st2)
	}

	// 索引立即反映 0 轮/无标题。
	entries, err := st.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("List: 1 条索引，实得 %d（%v）", len(entries), err)
	}
	if entries[0].Turns != 0 || entries[0].Title != "" {
		t.Errorf("清空后索引应为 0 轮/无标题，实得 %d/%q", entries[0].Turns, entries[0].Title)
	}

	// 清空是"原地"：同一个 writer 继续写，id 不变。
	if err := w.Append(session.Record{T: "user", Text: "新问题"}); err != nil {
		t.Fatalf("清空后继续 append: %v", err)
	}
	w.NoteTurn("新问题")
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	entries, _ = st.List()
	if entries[0].ID != w.ID() || entries[0].Turns != 1 || entries[0].Title != "新问题" {
		t.Errorf("清空后应继续使用同一会话并重新计数，实得 %+v", entries[0])
	}
}

// 没有 writer（未落盘）时 /clear 仍要清内存历史并成功返回。
func TestLiveSessionClearSessionWithoutWriter(t *testing.T) {
	sess := core.NewSession(core.LoopConfig{})
	sess.History().Append(core.Message{Role: core.RoleUser, Text: "旧问题"})
	l := &liveSession{sess: sess}

	if err := l.ClearSession(); err != nil {
		t.Fatalf("无 writer 的 ClearSession: %v", err)
	}
	if got := sess.History().Len(); got != 0 {
		t.Errorf("无 writer 时也应清空内存历史，实得 %d 条", got)
	}
}

// 记录清不掉（writer 已关闭）时必须报错，且不能只清内存造成半清状态。
func TestLiveSessionClearSessionWriterClosed(t *testing.T) {
	home := t.TempDir()
	ws := `C:\ws-clear-closed`
	st := session.NewStore(home, ws)
	w, err := st.NewSession(ws, "mock")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sess := core.NewSession(core.LoopConfig{})
	sess.History().Append(core.Message{Role: core.RoleUser, Text: "旧问题"})
	l := &liveSession{sess: sess, writer: w, store: st}

	if err := l.ClearSession(); err == nil {
		t.Fatal("writer 已关闭时 ClearSession 应返回错误")
	}
	if got := sess.History().Len(); got != 1 {
		t.Errorf("记录没清掉时不应清内存（避免半清状态），实得 %d 条", got)
	}
}
