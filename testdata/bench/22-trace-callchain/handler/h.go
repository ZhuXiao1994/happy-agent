package handler

import "bench/writer"

func Handle(path string, data []byte) {
	writer.Write(path, data)
}
