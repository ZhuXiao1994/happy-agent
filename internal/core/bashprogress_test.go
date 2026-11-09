package core

import "testing"

// Bash 成功执行应算进展，否则 agent 用 shell 探索会被误判为卡死。
// 真实缺陷：stall.note 的 default 分支把 Bash 一律计为无进展。
func TestStallTrackerBashIsProgress(t *testing.T) {
	st := newStallTracker()
	for i := 0; i < 20; i++ {
		progress := st.note("Bash", "输出了文件列表")
		if !progress {
			t.Fatalf("第 %d 次 Bash 成功执行不应被判为无进展", i+1)
		}
	}
	if st.stalled() {
		t.Fatal("连续 20 次成功的 Bash 调用不应判定为卡死")
	}
}

// 但失败的 Bash 仍应计为无进展。
func TestStallTrackerBashFailure(t *testing.T) {
	st := newStallTracker()
	for i := 0; i < 50; i++ {
		st.noteFailure()
	}
	if !st.stalled() {
		t.Fatal("连续失败应判定为卡死")
	}
}
