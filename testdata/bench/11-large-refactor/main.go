package main

import (
	"fmt"

	"bench/pkg"
)

func main() {
	v, err := pkg.Find("missing")
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println(v)
}
