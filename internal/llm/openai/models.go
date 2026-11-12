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

// modelEndpointCandidates 返回要尝试的模型列表端点（按优先级）。
//
// 里程碑 186：有些 OpenAI 兼容中转网关不实现标准 `{base}/models`，请求直接
// 断开（EOF）；有的只在去掉 /v1 的路径上提供。所以依次尝试：
//   - {base}/models            （标准）
//   - {base 去掉 /v1 后缀}/models（部分网关）
//
// base 本身若不以 /v1 结尾，第二个候选等于第一个，去重。
func modelEndpointCandidates(baseURL string) []string {
	base := strings.TrimRight(baseURL, "/")
	cands := []string{base + "/models"}
	// 去掉末尾的 /v1（或 /v1.0 等）再拼 /models。
	if trimmed := strings.TrimSuffix(base, "/v1"); trimmed != base {
		cands = append(cands, trimmed+"/models")
	}
	// 去重，保持顺序。
	seen := map[string]bool{}
	var out []string
	for _, c := range cands {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// ListModels 拉取一个 OpenAI 兼容端点的模型列表。
//
// 里程碑 185 起用于配置 provider 时选模型，避免手打模型名（手打正是此前
// model_not_found 的根源）。里程碑 186 增加：多端点 + 每端点重试，
// 以覆盖"某些网关不实现 /v1/models、会直接断开"的情况。
//
// 这是一个独立函数而不是 Client 方法：配置阶段 provider 还没存进 cfg，
// 调用方手里只有刚输入的 base_url + key，需要现拉。
func ListModels(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	var lastErr error
	for _, url := range modelEndpointCandidates(baseURL) {
		// 每个端点最多尝试 2 次（覆盖网络抖动 / 连接被瞬断）。
		for attempt := 0; attempt < 2; attempt++ {
			models, err := fetchModelsOnce(ctx, url, apiKey)
			if err == nil {
				return models, nil
			}
			lastErr = err
			// 鉴权错误换端点也没用，直接返回。
			if isAuthErr(err) {
				return nil, err
			}
			time.Sleep(200 * time.Millisecond) // 短暂退避
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("无法拉取模型列表")
	}
	return nil, lastErr
}

// authErr 标记鉴权类错误。
type authErr struct{ msg string }

func (e *authErr) Error() string { return e.msg }

func isAuthErr(err error) bool {
	_, ok := err.(*authErr)
	return ok
}

// fetchModelsOnce 对单个端点发一次请求并解析。
//
// 里程碑 202：单次超时从 20s 降到 8s。多数不实现 /models 的中转网关会直接
// 挂起/断开，"20s×2端点×2次=最坏 80s"让用户在编辑 provider 时干等太久。
// 8s 足够正常网关响应，不支持时快速失败、退回手输。
func fetchModelsOnce(ctx context.Context, url, apiKey string) ([]string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Accept", "application/json")

	// 与 chat 客户端共用同一套代理/超时配置（走 ProxyFromEnvironment，
	// 否则在需要代理的环境里拉列表会静默失败）。
	client := newHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &authErr{msg: fmt.Sprintf("鉴权失败（HTTP %d）：检查 api_key 是否正确", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateBody(string(body), 200))
	}
	return parseModelList(body)
}

// parseModelList 解析模型列表响应体。
// 兼容 OpenAI 的 {"data":[{"id":...}]} 与顶层数组 ["a","b"]。
func parseModelList(body []byte) ([]string, error) {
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
	return nil, fmt.Errorf("响应里没有找到模型列表：%s", truncateBody(string(body), 200))
}

// truncateBody 截断过长的响应体用于错误信息。
func truncateBody(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
