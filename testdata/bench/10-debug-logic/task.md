counter.go 的 Increment 在多并发下结果不对（测试偶发失败）。找出根因并修复。修完跑 go test -count=5 ./... 确认稳定。
