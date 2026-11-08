三个文件互相依赖，需要一起改：① model.go 里 User 增加 Age 字段 ② repo.go 的 Save 要写入 Age ③ api.go 返回的 JSON 要包含 age。改完 go build ./... 和 go test ./... 通过。
