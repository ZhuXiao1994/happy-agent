package main

import (
	"fmt"

	"bench/service"
)

func main() {
	s := service.New()
	s.Put("a", "1")
	v, _ := s.Lookup("a")
	fmt.Println(v)
}
