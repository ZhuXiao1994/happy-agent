package main

import "bench/handler"

func main() {
	handler.Handle("output.txt", []byte("hello"))
}
