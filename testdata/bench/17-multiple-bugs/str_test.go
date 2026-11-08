package bench

import "testing"

func TestUpper(t *testing.T) {
	if got := Upper("abc"); got != "ABC" {
		t.Fatalf("Upper = %q, want ABC", got)
	}
}

func TestLength(t *testing.T) {
	if got := Length("abc"); got != 3 {
		t.Fatalf("Length = %d, want 3", got)
	}
}

func TestReverse(t *testing.T) {
	if got := Reverse("abc"); got != "cba" {
		t.Fatalf("Reverse = %q, want cba", got)
	}
}
