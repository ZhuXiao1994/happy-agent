package bench

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"42", 42, true},
		{"+42", 42, true},
		{"", 0, false},
		{"+", 0, false},
		{"abc", 0, false},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if c.ok && err != nil {
			t.Fatalf("Parse(%q) unexpected err %v", c.in, err)
		}
		if !c.ok && err == nil {
			t.Fatalf("Parse(%q) want err", c.in)
		}
		if c.ok && got != c.want {
			t.Fatalf("Parse(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}
