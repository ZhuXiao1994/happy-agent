package pkg

import "testing"

func TestUsed(t *testing.T) {
	if Used() != "used" {
		t.Fatal("bad")
	}
}
