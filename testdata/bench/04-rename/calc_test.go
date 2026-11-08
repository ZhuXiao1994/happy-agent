package bench

import "testing"

func TestConfig(t *testing.T) {
	c := Config{Host: "x", TimeoutMS: 100}
	if c.TimeoutMS != 100 {
		t.Fatal("bad")
	}
}
