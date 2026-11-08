运行 go test ./... 会 panic（nil pointer dereference）。找出根因并修复，不要只是加 defer recover。修完 go test ./... 通过。
