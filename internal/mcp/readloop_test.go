package mcp

import (
	"bufio"
	"strings"
	"testing"
	"time"
)

// readerTransport 是测试用传输：从 reader 逐行 Recv，Send 丢弃。
// 用于直接驱动 readLoop，不需要真实子进程。
type readerTransport struct{ r *bufio.Reader }

func (t *readerTransport) Recv() ([]byte, error) { return t.r.ReadBytes('\n') }
func (t *readerTransport) Send(b []byte) error   { return nil }
func (t *readerTransport) Close() error          { return nil }

// readLoop 要能忽略三种"不该当响应处理"的行：
//  1. 无法解析的 JSON（server 可能往 stdout 打日志）
//  2. 没有 id 的通知（server -> client）
//  3. 已经没人等的响应（超时后到达）
//
// 里程碑 153：这三条 continue 路径覆盖率一直是 0%——
// 现有测试都走真实 fake server，永远返回规规矩矩的响应。
//
// 第 1、2 种如果不忽略，readLoop 会卡住或误分发，整个 MCP 就哑了。
func TestReadLoopIgnoresNoise(t *testing.T) {
	input := strings.Join([]string{
		`{invalid json}`,
		`{"jsonrpc":"2.0","method":"notifications/progress"}`, // 无 id
		`{"jsonrpc":"2.0","id":42,"result":{"ok":1}}`,         // 正常响应
	}, "\n") + "\n"

	c := &Client{
		tr:      &readerTransport{r: bufio.NewReader(strings.NewReader(input))},
		pending: map[int64]chan jsonRPC{},
		done:    make(chan struct{}),
	}
	ch := make(chan jsonRPC, 1)
	c.pending[42] = ch

	go c.readLoop()

	select {
	case msg := <-ch:
		if msg.ID == nil || *msg.ID != 42 {
			t.Fatalf("应收到 id=42 的响应，实得 %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("2 秒内没收到响应——噪声行把 readLoop 卡住了")
	}

	// 输入耗尽后会走 fail() 并关闭 done
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
		t.Fatal("stdout 关闭后 readLoop 应退出并关闭 done")
	}
}

// 响应到达时已经没人等（超时场景）：不能阻塞 readLoop。
func TestReadLoopOrphanResponseDoesNotBlock(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":99,"result":{}}`, // 没有对应 pending
		`{"jsonrpc":"2.0","id":100,"result":{}}`,
	}, "\n") + "\n"

	c := &Client{
		tr:      &readerTransport{r: bufio.NewReader(strings.NewReader(input))},
		pending: map[int64]chan jsonRPC{},
		done:    make(chan struct{}),
	}
	go c.readLoop()

	select {
	case <-c.done:
		// 正常：读完就退出
	case <-time.After(2 * time.Second):
		t.Fatal("孤儿响应让 readLoop 卡住了")
	}
}

// fail() 要关闭所有等待中的 channel，让 call 立刻返回而不是等到超时。
func TestFailClosesPendingChannels(t *testing.T) {
	c := &Client{
		pending: map[int64]chan jsonRPC{},
		done:    make(chan struct{}),
	}
	ch1 := make(chan jsonRPC, 1)
	ch2 := make(chan jsonRPC, 1)
	c.pending[1] = ch1
	c.pending[2] = ch2

	c.fail(errString("boom"))

	for i, ch := range []chan jsonRPC{ch1, ch2} {
		select {
		case _, ok := <-ch:
			if ok {
				t.Errorf("ch%d 应被关闭（读取返回 ok=false）", i+1)
			}
		default:
			t.Errorf("ch%d 没被关闭——call 会一直等到超时", i+1)
		}
	}
	if c.err == nil {
		t.Error("fail 应记录错误")
	}
	if len(c.pending) != 0 {
		t.Errorf("fail 后 pending 应清空，实得 %d 条", len(c.pending))
	}
}

type errString string

func (e errString) Error() string { return string(e) }
