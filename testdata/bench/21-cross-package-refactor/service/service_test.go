package service

import "testing"

func TestPutLookup(t *testing.T) {
	s := New()
	if err := s.Put("k", "v"); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Lookup("k")
	if !ok || got != "v" {
		t.Fatalf("got %q ok=%v", got, ok)
	}
}
