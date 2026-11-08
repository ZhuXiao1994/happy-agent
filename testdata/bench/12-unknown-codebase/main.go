package main

import (
	"fmt"

	"bench/config"
)

func main() {
	m, err := config.Load("app.conf")
	if err != nil {
		fmt.Println("load failed")
		return
	}
	fmt.Println(config.Get(m, "port"))
}
