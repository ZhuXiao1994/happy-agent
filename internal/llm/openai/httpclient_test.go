package openai

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// HTTP client 必须带超时保护。
//
// 真实缺陷：原实现用 http.DefaultClient（零超时）。
// 服务端接受连接后挂起时，程序会无限期卡住且毫无提示。
func TestHTTPClientHasTimeouts(t *testing.T) {
	c := New("http://example.invalid", "", "m")
	if c.HTTP == nil {
		t.Fatal("HTTP client 未初始化")
	}
	// 不能用 http.DefaultClient
	if c.HTTP == http.DefaultClient {
		t.Fatal("不应使用 http.DefaultClient（零超时）")
	}
	tr, ok := c.HTTP.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport 类型异常: %T", c.HTTP.Transport)
	}
	if tr.ResponseHeaderTimeout <= 0 {
		t.Error("ResponseHeaderTimeout 未设置：服务端连上不说话会无限挂起")
	}
	if tr.DialContext == nil {
		t.Error("DialContext 未设置：建连阶段无超时")
	}
	t.Logf("ResponseHeaderTimeout=%v TLSHandshakeTimeout=%v", tr.ResponseHeaderTimeout, tr.TLSHandshakeTimeout)
}

// 服务端建立连接后不发任何 header：应被 ResponseHeaderTimeout 打断。
func TestHeaderTimeoutAbortsSilentServer(t *testing.T) {
	if testing.Short() {
		t.Skip("慢测试")
	}
	release := make(chan struct{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// 读掉请求但永不回复
		buf := make([]byte, 4096)
		conn.Read(buf)
		<-release
	}()
	defer close(release)

	// 直接构造带短超时的 client
	c := New("http://"+ln.Addr().String(), "", "m")
	tr := c.HTTP.Transport.(*http.Transport)
	tr.ResponseHeaderTimeout = 300 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	start := time.Now()
	_, err = c.Stream(ctx, llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("服务端不回应时应返回错误")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("应在超时附近返回，实际 %v", elapsed)
	}
	t.Logf("耗时 %v，错误: %v", elapsed, err)
}
