load.go 里 loadConfig 忽略了 os.ReadFile 的错误。改成正确返回 error，调用方要能区分「文件不存在」和「其他错误」。改完 go build ./... 和 go test ./... 通过。
