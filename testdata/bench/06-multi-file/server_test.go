package bench

import "testing"

func TestUserURL(t *testing.T) {
	got := UserURL("http://x", "1")
	if got != "http://x/users/1" {
		t.Fatalf("got %q", got)
	}
}

func TestPostURL(t *testing.T) {
	got := PostURL("http://x", "2")
	if got != "http://x/posts/2" {
		t.Fatalf("got %q", got)
	}
}
