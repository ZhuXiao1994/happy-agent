package config

import (
	"path/filepath"
	"testing"
)

func TestModelCacheSaveLoadAndURLInvalidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models-cache.json")
	c := LoadModelCache(path)
	if _, ok := c.Get("openkodo", "https://api.openkodo.ai/v1"); ok {
		t.Fatal("空缓存不应命中")
	}

	c.Set("openkodo", "https://api.openkodo.ai/v1/", []string{"m1", "m2", "m1", " "})
	if err := SaveModelCache(path, c); err != nil {
		t.Fatalf("保存缓存失败: %v", err)
	}

	loaded := LoadModelCache(path)
	got, ok := loaded.Get("openkodo", "https://api.openkodo.ai/v1")
	if !ok || len(got) != 2 || got[0] != "m1" || got[1] != "m2" {
		t.Fatalf("加载缓存结果异常: ok=%v got=%v", ok, got)
	}

	// 同 URL 改名或按 URL 查找也能命中
	gotByURL, ok := loaded.Get("other-alias", "https://API.OPENKODO.AI/v1/")
	if !ok || len(gotByURL) != 2 {
		t.Fatalf("按归一化 URL 回退应命中: ok=%v got=%v", ok, gotByURL)
	}

	// 换了 baseURL 后旧缓存自动失效
	if _, ok := loaded.Get("openkodo", "https://new-gateway.example/v1"); ok {
		t.Fatal("baseURL 变更后不应返回旧缓存")
	}

	loaded.Delete("openkodo")
	if _, ok := loaded.Get("openkodo", "https://api.openkodo.ai/v1"); ok {
		t.Fatal("删除后不应再命中")
	}
}
