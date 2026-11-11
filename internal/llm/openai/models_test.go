package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 标准 OpenAI 格式 {"data":[{"id":...}]}：解析出 id 并排序。
func TestListModelsOpenAIFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("应请求 /v1/models，实得 %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("应带 Authorization 头，实得 %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"object":"list","data":[{"id":"b-model"},{"id":"a-model"},{"id":"c-model"}]}`))
	}))
	defer srv.Close()

	got, err := ListModels(context.Background(), srv.URL+"/v1", "sk-test")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a-model", "b-model", "c-model"}
	if len(got) != len(want) {
		t.Fatalf("应有 %d 个模型，实得 %v", len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 个应为 %q，实得 %q", i, want[i], got[i])
		}
	}
}

// 顶层数组格式也能解析。
func TestListModelsFlatArray(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`["m2","m1"]`))
	}))
	defer srv.Close()

	got, err := ListModels(context.Background(), srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "m1" || got[1] != "m2" {
		t.Errorf("应解析并排序为 [m1 m2]，实得 %v", got)
	}
}

// 401 应返回明确的鉴权错误。
func TestListModelsUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := ListModels(context.Background(), srv.URL, "bad")
	if err == nil {
		t.Fatal("401 应返回错误")
	}
}

// 无模型列表的响应应报错（不静默返回空）。
func TestListModelsNoModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"foo":"bar"}`))
	}))
	defer srv.Close()

	_, err := ListModels(context.Background(), srv.URL, "")
	if err == nil {
		t.Fatal("没有模型列表应报错")
	}
}
