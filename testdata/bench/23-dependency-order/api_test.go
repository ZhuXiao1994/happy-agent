package bench

import (
	"strings"
	"testing"
)

func TestMarshal(t *testing.T) {
	b, err := Marshal(User{Name: "a", Age: 30})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `"name":"a"`) {
		t.Fatalf("缺 name: %s", s)
	}
	if !strings.Contains(s, `"age":30`) {
		t.Fatalf("缺 age: %s", s)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	u := User{Name: "b", Age: 42}
	got := Load(Save(u))
	if got.Name != u.Name || got.Age != u.Age {
		t.Fatalf("往返丢失字段: %+v", got)
	}
}
