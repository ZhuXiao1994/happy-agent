package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// TestPhase3_SSECacheTokensPropagated 验证 OpenAI cached_tokens 与 DeepSeek prompt_cache_hit_tokens
// 均能完整透传到 core.ModelDelta.CacheRead。
func TestPhase3_SSECacheTokensPropagated(t *testing.T) {
	cases := []struct {
		name      string
		usageJSON string
		wantCache int
	}{
		{
			name:      "openai_prompt_tokens_details",
			usageJSON: `{"choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":100,"prompt_tokens_details":{"cached_tokens":750}}}`,
			wantCache: 750,
		},
		{
			name:      "deepseek_prompt_cache_hit_tokens",
			usageJSON: `{"choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":100,"prompt_cache_hit_tokens":640}}`,
			wantCache: 640,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: " + tc.usageJSON + "\n\n" +
				"data: [DONE]\n\n"

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, raw)
			}))
			defer srv.Close()

			m := llm.AsModel(New(srv.URL, "", "m"), "m")
			ch, err := m.Stream(context.Background(), core.ModelRequest{
				Model: "m", Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			gotCache := 0
			for d := range ch {
				if d.HasUsage {
					gotCache = d.CacheRead
				}
			}
			if gotCache != tc.wantCache {
				t.Fatalf("CacheRead=%d want %d", gotCache, tc.wantCache)
			}
		})
	}
}
