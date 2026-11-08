package bench

import "testing"

func TestService(t *testing.T) {
	s := NewService(NewStore())
	s.Save("a", "b")
}
