这个包里的函数都返回 error 但是没有包装上下文。给所有返回 error 的地方加上 fmt.Errorf 包装（用 %w），并在 main.go 里用 errors.Is 判断某个特定的哨兵错误。改完 go build ./... 和 go test ./... 通过。
