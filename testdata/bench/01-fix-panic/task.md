src/parser.go 里的 Parse 函数在输入非法时会 panic。改成返回 error，并让 main.go 处理这个 error。改完运行 go build ./... 确保能编译。
