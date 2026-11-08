package core

import "testing"

// 探索环境时连续失败但次数不多，不应判定卡死
func TestStallNotTriggeredWhileExploring(t *testing.T) {
	s := newStallTracker()
	for i := 0; i < 15; i++ {
		s.noteFailure()
	}
	if s.stalled() {
		t.Fatal("尝试次数未达上限时不应判定卡死（避免误伤环境探测）")
	}
}

// 反复失败到上限才算真的原地打转
func TestStallTriggersAfterAttemptCeiling(t *testing.T) {
	s := newStallTracker()
	for i := 0; i < 50; i++ {
		s.noteFailure()
	}
	if !s.stalled() {
		t.Fatal("超过尝试上限应判定卡死")
	}
}

// 纯无进展 + 足够尝试应触发
func TestStallTriggersOnPureIdle(t *testing.T) {
	s := newStallTracker()
	for i := 0; i < 45; i++ {
		s.note("Bash", "")
	}
	if !s.stalled() {
		t.Fatal("长时间无进展且尝试多次应触发")
	}
}

// 有进展时重置
func TestStallResetsOnProgress(t *testing.T) {
	s := newStallTracker()
	for i := 0; i < 50; i++ {
		s.noteFailure()
	}
	s.note("Read", "ok")
	if s.stalled() {
		t.Fatal("有进展后应立即重置")
	}
}
