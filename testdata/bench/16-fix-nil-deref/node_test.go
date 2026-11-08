package bench

import "testing"

func TestSum(t *testing.T) {
	// 空链表
	if got := Sum(nil); got != 0 {
		t.Fatalf("Sum(nil) = %d, want 0", got)
	}
	// 单节点
	if got := Sum(&Node{Value: 5}); got != 5 {
		t.Fatalf("got %d", got)
	}
	// 三节点
	n := &Node{Value: 1, Next: &Node{Value: 2, Next: &Node{Value: 3}}}
	if got := Sum(n); got != 6 {
		t.Fatalf("got %d", got)
	}
}
