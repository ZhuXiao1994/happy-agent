package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// 里程碑 222：上下文窗口应通过网关 /models 元数据探针获取，而不是写死 64000。
func TestProbeContextWindowFromModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/models") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[
		  {"id":"m1","context_length":1000000},
		  {"id":"m2","metadata":{"context_window":131072}}
		]}`)
	}))
	defer srv.Close()

	if got := probeContextWindow(srv.URL, "k", "m1"); got != 1000000 {
		t.Errorf("m1 应探到 1000000，实得 %d", got)
	}
	if got := probeContextWindow(srv.URL, "k", "m2"); got != 131072 {
		t.Errorf("m2 应探到 131072，实得 %d", got)
	}
	if got := probeContextWindow(srv.URL, "k", "missing-model"); got != 0 {
		t.Errorf("模型不在列表里应返回 0，实得 %d", got)
	}
}

// 网关不支持 /models 或出错：探针静默返回 0，不 panic 不阻塞太久。
func TestProbeContextWindowFailureReturnsZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	if got := probeContextWindow(srv.URL, "k", "m"); got != 0 {
		t.Errorf("探针失败应返回 0，实得 %d", got)
	}
	if got := probeContextWindow("", "k", "m"); got != 0 {
		t.Errorf("空 baseURL 应返回 0，实得 %d", got)
	}
	if got := probeContextWindow(srv.URL, "k", ""); got != 0 {
		t.Errorf("空 model 应返回 0，实得 %d", got)
	}
}

// provider 配置里已有上下文窗口时直接采用，不再发探针请求；
// 为 0（未知）时才现场探测。
func TestResolveProviderContextSizeUsesConfigured(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"m","context_length":777777}]}`)
	}))
	defer srv.Close()

	if got := resolveProviderContextSize(123456, srv.URL, "k", "m"); got != 123456 {
		t.Errorf("已有配置值应直接用 123456，实得 %d", got)
	}
	if n := atomic.LoadInt32(&hits); n != 0 {
		t.Errorf("已有配置值时不应发探针请求，实际发了 %d 次", n)
	}

	if got := resolveProviderContextSize(0, srv.URL, "k", "m"); got != 777777 {
		t.Errorf("未知时应探针得到 777777，实得 %d", got)
	}
	if n := atomic.LoadInt32(&hits); n == 0 {
		t.Error("未知时应发探针请求")
	}
}
