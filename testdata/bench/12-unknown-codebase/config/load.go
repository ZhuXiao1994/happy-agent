package config

import "os"

func Load(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(data)), nil
}

func Get(m map[string]string, key string) string {
	return m[key]
}
