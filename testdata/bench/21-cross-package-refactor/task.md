把 storage 包里的内存实现替换成文件实现：新增 FileStore 结构体（同样实现 Store 接口），把 data 存到 data.json。所有使用 MemoryStore 的地方改为 FileStore。改完 go build ./... 和 go test ./... 通过。
