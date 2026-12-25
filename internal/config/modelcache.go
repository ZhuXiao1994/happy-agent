package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"happy-agent/internal/homedir"
)

// ModelCacheEntry 记录单个供应商缓存的模型列表（由设置/拉取/探针时写入，
// 供 Web 与 TUI 切换模型时零延迟读取，不再每次点开都阻塞请求网关）。
type ModelCacheEntry struct {
	BaseURL   string   `json:"base_url"`
	Models    []string `json:"models"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

// ModelCache 持久化在 ~/.happy/models-cache.json。
type ModelCache struct {
	Providers map[string]ModelCacheEntry `json:"providers"`
}

// DefaultModelCachePath 返回模型列表缓存文件路径（跟随 homedir，测试可隔离）。
func DefaultModelCachePath() string {
	return filepath.Join(homedir.Get(), "models-cache.json")
}

// LoadModelCache 读取磁盘缓存；文件不存在或损坏时返回空缓存，不阻断启动。
func LoadModelCache(path string) *ModelCache {
	c := &ModelCache{Providers: map[string]ModelCacheEntry{}}
	if path == "" {
		return c
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	var parsed ModelCache
	if err := json.Unmarshal(data, &parsed); err != nil || parsed.Providers == nil {
		return c
	}
	c.Providers = parsed.Providers
	return c
}

// SaveModelCache 原子写回磁盘缓存。
func SaveModelCache(path string, c *ModelCache) error {
	if path == "" || c == nil {
		return nil
	}
	if c.Providers == nil {
		c.Providers = map[string]ModelCacheEntry{}
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, string(data))
}

func normalizeCacheURL(u string) string {
	return strings.TrimRight(strings.TrimSpace(strings.ToLower(u)), "/")
}

func cleanModelList(models []string) []string {
	seen := make(map[string]bool, len(models))
	out := make([]string, 0, len(models))
	for _, m := range models {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// Get 读取指定供应商的缓存模型列表。
// 优先按供应商名匹配（若传入 baseURL 则校验地址未变更）；未命中时按 baseURL 回退匹配。
func (c *ModelCache) Get(providerName, baseURL string) ([]string, bool) {
	if c == nil || len(c.Providers) == 0 {
		return nil, false
	}
	wantURL := normalizeCacheURL(baseURL)
	if providerName != "" {
		if e, ok := c.Providers[providerName]; ok && len(e.Models) > 0 {
			if wantURL == "" || normalizeCacheURL(e.BaseURL) == wantURL {
				cp := make([]string, len(e.Models))
				copy(cp, e.Models)
				return cp, true
			}
		}
	}
	if wantURL != "" {
		for _, e := range c.Providers {
			if len(e.Models) > 0 && normalizeCacheURL(e.BaseURL) == wantURL {
				cp := make([]string, len(e.Models))
				copy(cp, e.Models)
				return cp, true
			}
		}
	}
	return nil, false
}

// Set 写入或更新某供应商的模型缓存。
func (c *ModelCache) Set(providerName, baseURL string, models []string) {
	if c == nil {
		return
	}
	cleaned := cleanModelList(models)
	if len(cleaned) == 0 {
		return
	}
	if c.Providers == nil {
		c.Providers = map[string]ModelCacheEntry{}
	}
	key := strings.TrimSpace(providerName)
	if key == "" {
		key = normalizeCacheURL(baseURL)
	}
	if key == "" {
		return
	}
	c.Providers[key] = ModelCacheEntry{
		BaseURL:   strings.TrimSpace(baseURL),
		Models:    cleaned,
		UpdatedAt: time.Now().Format(time.RFC3339),
	}
}

// Delete 移除某供应商的模型缓存。
func (c *ModelCache) Delete(providerName string) {
	if c == nil || c.Providers == nil {
		return
	}
	delete(c.Providers, providerName)
}
