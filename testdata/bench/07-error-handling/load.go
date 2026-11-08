package bench

import "os"

func LoadConfig(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}
