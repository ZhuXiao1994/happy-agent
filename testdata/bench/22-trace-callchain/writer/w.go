package writer

import "os"

func Write(path string, data []byte) {
	os.WriteFile(path, data, 0o644) // 错误被忽略
}
