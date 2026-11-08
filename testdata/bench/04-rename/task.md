把 config.go 里的字段 TimeoutMS 重命名为 TimeoutMillis，并同步更新所有引用（包括测试）。改完运行 go build ./... 和 go test ./... 确认无残留。
