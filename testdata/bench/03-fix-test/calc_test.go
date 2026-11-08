package bench

import "testing"

func TestAvg(t *testing.T) {
	got := Avg([]int{1, 2, 3, 4})
	if got != 2 {
		t.Fatalf("Avg = %d, want 2", got)
	}
	// 空输入不应崩溃
	if Avg(nil) != 0 {
		t.Fatal("Avg(nil) 应为 0")
	}
}
