cache.go 有一个数据竞争：Get 和 Set 并发访问 map 会 panic。修复它，并且不要在 Get 里加全局锁（用原子值或 RWMutex 都行）。改完 go test ./... 通过。
