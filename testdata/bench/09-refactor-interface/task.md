把 storage.go 里的具体类型 Store 改成定义一个接口 Storage（含 Get/Set 方法），并让 Store 实现它。所有使用点改为依赖接口。改完 go build ./... 和 go test ./... 通过。
