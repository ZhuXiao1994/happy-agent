package openai

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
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
		// 里程碑 208：有些网关（如 amr-link）的 /models 端点连接层抖动，
		// 单次会偶发 EOF / 断连（HTTP/2 下更频繁），但重试几次就能 200。
		// 所以这里多给几次机会（4 次），配合下面 fetchModelsOnce 用的 HTTP/1.1
		// 客户端，把"偶发 EOF"吃掉；只有连续失败才判定该端点不可用。
		for attempt := 0; attempt < 4; attempt++ {
			models, err := fetchModelsOnce(ctx, url, apiKey)
			if err == nil {
				return models, nil
			}
			lastErr = err
			// 鉴权错误换端点/重试也没用，直接返回。
			if isAuthErr(err) {
				return nil, err
			}
			// 拿到明确 404：该端点确实不存在，别再重试，直接试下一个候选。
			if isNotFoundErr(err) {
				break
			}
			time.Sleep(150 * time.Millisecond) // 短暂退避后再试
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("无法拉取模型列表")
	}
	return nil, lastErr
}

// notFoundErr 标记 404（端点不存在）。
type notFoundErr struct {
	url  string
	body string
}

func (e *notFoundErr) Error() string {
	return fmt.Sprintf("HTTP 404（端点不存在）：%s %s", e.url, e.body)
}

func isNotFoundErr(err error) bool {
	_, ok := err.(*notFoundErr)
	return ok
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
	body, err := fetchModelsBody(ctx, url, apiKey)
	if err != nil {
		return nil, err
	}
	return parseModelList(body)
}

// newModelsHTTPClient 是专给 /models 用的 client：与 newHTTPClient 同款
// 代理/超时，但禁用 HTTP/2（ForceAttemptHTTP2=false 且清空 TLSNextProto），
// 让请求走 HTTP/1.1，避开网关在 h2 下偶发的 stream EOF。
func newModelsHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{}, // 禁用 h2
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &http.Client{Transport: tr}
}

// ModelCaps 是单个模型的容量信息（从网关 /models 探测）。
type ModelCaps struct {
	ID           string
	ContextLimit int // 上下文窗口上限；0 表示网关未提供
	OutputLimit  int // 输出上限；0 表示未知
}

// FetchModelCaps 拉取模型列表并同时解析每个模型的上下文容量。
//
// 背景：OpenAI 标准 /models 只返回 id/object/created/owned_by，**不含** context
// 窗口大小——这个数只能靠手配（默认 64000）或硬编码，导致底栏占比失真。
// 实测部分网关（如 amr-link/vela）在模型对象里带了 metadata.context_limit。
// 这是网关私有约定，字段名各异，故这里尽量兼容多种写法：
//
//	metadata.context_limit / metadata.context_window / metadata.context_length
//	顶层 context_length / context_window / max_context_length
//
// 拿不到就留 0（调用方回退默认），绝不因解析失败报错。
//
// 返回值保持网关原顺序（不做 sort），因为调用方可能要与另一份列表对齐。
func FetchModelCaps(ctx context.Context, baseURL, apiKey string) ([]ModelCaps, error) {
	var lastErr error
	for _, url := range modelEndpointCandidates(baseURL) {
		for attempt := 0; attempt < 4; attempt++ {
			caps, err := fetchModelCapsOnce(ctx, url, apiKey)
			if err == nil {
				return caps, nil
			}
			lastErr = err
			if isAuthErr(err) {
				return nil, err
			}
			if isNotFoundErr(err) {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("无法拉取模型列表")
	}
	return nil, lastErr
}

// fetchModelCapsOnce 对单个端点发一次请求，解析为 ModelCaps 列表。
func fetchModelCapsOnce(ctx context.Context, url, apiKey string) ([]ModelCaps, error) {
	body, err := fetchModelsBody(ctx, url, apiKey)
	if err != nil {
		return nil, err
	}
	return parseModelCaps(body)
}

// parseModelCaps 从 /models 响应体解析出 id + 上下文容量。
func parseModelCaps(body []byte) ([]ModelCaps, error) {
	var typed struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &typed); err != nil || len(typed.Data) == 0 {
		// 退回纯字符串数组：没有容量信息。
		var flat []string
		if e := json.Unmarshal(body, &flat); e == nil && len(flat) > 0 {
			out := make([]ModelCaps, 0, len(flat))
			for _, id := range flat {
				out = append(out, ModelCaps{ID: id})
			}
			return out, nil
		}
		return nil, fmt.Errorf("响应里没有找到模型列表：%s", truncateBody(string(body), 200))
	}
	out := make([]ModelCaps, 0, len(typed.Data))
	for _, obj := range typed.Data {
		var id string
		if raw, ok := obj["id"]; ok {
			_ = json.Unmarshal(raw, &id)
		}
		if id == "" {
			continue
		}
		out = append(out, ModelCaps{
			ID:           id,
			ContextLimit: extractContextLimit(obj),
			OutputLimit:  extractOutputLimit(obj),
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("响应里没有有效模型：%s", truncateBody(string(body), 200))
	}
	return out, nil
}

// extractContextLimit 尽力从模型对象里找上下文窗口大小（多字段兼容）。
func extractContextLimit(obj map[string]json.RawMessage) int {
	// 优先查 metadata / top_provider 子对象（OpenRouter 风格会带 top_provider）。
	for _, nested := range []string{"metadata", "top_provider"} {
		if raw, ok := obj[nested]; ok {
			var sub map[string]json.RawMessage
			if json.Unmarshal(raw, &sub) == nil {
				for _, k := range []string{"context_limit", "context_window", "context_length", "max_context_length"} {
					if v := intFromRaw(sub[k]); v > 0 {
						return v
					}
				}
			}
		}
	}
	// 再看顶层字段。
	for _, k := range []string{"context_limit", "context_window", "context_length", "max_context_length"} {
		if v := intFromRaw(obj[k]); v > 0 {
			return v
		}
	}
	return 0
}

// extractOutputLimit 找输出上限。
func extractOutputLimit(obj map[string]json.RawMessage) int {
	if raw, ok := obj["metadata"]; ok {
		var meta map[string]json.RawMessage
		if json.Unmarshal(raw, &meta) == nil {
			for _, k := range []string{"output_budget", "max_output_tokens", "output_limit"} {
				if v := intFromRaw(meta[k]); v > 0 {
					return v
				}
			}
		}
	}
	for _, k := range []string{"max_output_tokens", "output_limit"} {
		if v := intFromRaw(obj[k]); v > 0 {
			return v
		}
	}
	return 0
}

// intFromRaw 把 JSON 数字（可能是 int 或 float）转成 int；无法解析返回 0。
func intFromRaw(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var i int
	if json.Unmarshal(raw, &i) == nil {
		return i
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return int(f)
	}
	return 0
}

// fetchModelsBody 发请求拿到 /models 的原始响应体（供 ListModels 与
// FetchModelCaps 共用同一套请求/鉴权/错误处理）。
func fetchModelsBody(ctx context.Context, url, apiKey string) ([]byte, error) {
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

	client := newModelsHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &authErr{msg: fmt.Sprintf("鉴权失败（HTTP %d）：检查 api_key 是否正确", resp.StatusCode)}
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, &notFoundErr{url: url, body: truncateBody(string(body), 120)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateBody(string(body), 200))
	}
	return body, nil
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
