package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// ListModels 拉取一个 OpenAI 兼容端点的模型列表（GET {baseURL}/models）。
//
// 里程碑 185：配置 provider 时不再手打模型名（手打正是此前 model_not_found
// 的根源——写成了 deepseek/deepseek-v4.1-flash 而网关只认 deepseek-v4.1-flash）。
// 改为从网关拉真实模型列表让人选。
//
// 这是一个独立函数而不是 Client 方法：配置阶段 provider 还没存进 cfg，
// 调用方手里只有刚输入的 base_url + key，需要现拉。
func ListModels(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	base := strings.TrimRight(baseURL, "/")
	url := base + "/models"

	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("鉴权失败（HTTP %d）：检查 api_key 是否正确", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateBody(string(body), 200))
	}

	// OpenAI 格式：{"data":[{"id":"..."}]}。也兼容顶层数组 ["a","b"]。
	var typed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &typed); err == nil && len(typed.Data) > 0 {
		out := make([]string, 0, len(typed.Data))
		for _, d := range typed.Data {
			if d.ID != "" {
				out = append(out, d.ID)
			}
		}
		sort.Strings(out)
		return out, nil
	}
	var flat []string
	if err := json.Unmarshal(body, &flat); err == nil && len(flat) > 0 {
		sort.Strings(flat)
		return flat, nil
	}
	return nil, fmt.Errorf("响应里没有找到模型列表（尝试 /models）：%s", truncateBody(string(body), 200))
}

// truncateBody 截断过长的响应体用于错误信息。
func truncateBody(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
