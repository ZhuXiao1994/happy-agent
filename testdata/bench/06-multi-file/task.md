把 server.go 里所有直接拼接 URL 的地方改成用 url.JoinPath。改完 go build ./... 和 go test ./... 都要通过。
