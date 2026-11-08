package main

import (
	"fmt"

	"bench/src"
)

func main() {
	n := src.Parse("42")
	fmt.Println(n)
}
