package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

// /undo 之后必须让模型知道改动被撤销了。
//
// docs/08 §3.4 原文：
//
//	"同时从历史中移除对应的 assistant/tool 消息，否则模型会以为改动还在"
//	"这是所有 agent 的经典 bug"
//
// 实现选择"追加合成提示"而不是"移除消息"——
// 后者会破坏 tool_call/tool_result 配对，下一次请求直接 400。
func TestUndoAppendsHistoryNotice(t *testing.T) {
	dir := t.TempDir()
	snap := session.NewSnapshot(filepath.Join(dir, ".snaps"), "s1")
	u := NewUndoStack(snap, filepath.Join(dir, "undo-index.json"))

	target := filepath.Join(dir, "a.txt")
	os.WriteFile(target, []byte("original"), 0o644)

	u.BeginTurn()
	u.Note(target)
	os.WriteFile(target, []byte("modified"), 0o644)
	u.FinalizeTurn()

	sess := core.NewSession(core.LoopConfig{
		Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3,
	})
	lic := &liveSession{undo: u, sess: sess}

	cnt, err := lic.Undo(1)
	if err != nil {
		t.Fatalf("undo 失败: %v", err)
	}
	if cnt != 1 {
		t.Fatalf("回滚文件数=%d want 1", cnt)
	}

	// 文件确实恢复了
	data, _ := os.ReadFile(target)
	if string(data) != "original" {
		t.Errorf("文件应恢复为 original，实得 %q", data)
	}

	// 历史里必须有一条提示
	msgs := sess.History().Snapshot()
	if len(msgs) == 0 {
		t.Fatal("undo 后历史里应有提示消息")
	}
	last := msgs[len(msgs)-1]
	if !last.Meta.Synthetic || last.Meta.Origin.Kind != "undo" {
		t.Errorf("提示应是 Synthetic/undo，实得 synthetic=%v kind=%q",
			last.Meta.Synthetic, last.Meta.Origin.Kind)
	}
	if !strings.Contains(last.Text, "撤销") {
		t.Errorf("提示应说明改动被撤销，实得 %q", last.Text)
	}
	t.Logf("提示: %s", last.Text)
}
