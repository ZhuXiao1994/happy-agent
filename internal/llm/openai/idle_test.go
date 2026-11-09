package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// 服务端发一部分后卡住不动：应被空闲看门狗打断，而不是无限挂起。
func TestStreamIdleWatchdog(t *testing.T) {
	if testing.Short() {
		t.Skip("慢测试")
	}
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"开始\"}}]}\n\n")
		if fl != nil {
			fl.Flush()
		}
		// 之后一直挂住（受测试控制）
		<-release
	}))
	defer srv.Close()
	defer close(release)

	c := New(srv.URL, "", "m")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ch, err := c.Stream(ctx, llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}

	var text string
	deadline := time.After(120 * time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for d := range ch {
			if d.Err != nil {
				// 看门狗关掉 body 后会读到错误
				return
			}
			text += d.Text
		}
	}()

	select {
	case <-done:
		t.Logf("流已结束（收到 %q）", text)
	case <-deadline:
		t.Fatal("看门狗未生效：流挂起超过 120 秒")
	}
}
