package pkg

import "testing"

func TestFind(t *testing.T) {
	if _, err := Find("a"); err != nil {
				t.Fatalf("unexpected: %v", err)
	}
}
