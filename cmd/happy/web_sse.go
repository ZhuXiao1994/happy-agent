package main

// SSE 事件总线、增量合并、吞吐率(tok/s)计量与 core.Event 翻译。

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"

	"happy-agent/internal/core"
)

// webEvent 是推给前端的一条事件。Data 统一用 map，便于合并文本增量。
type webEvent struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data,omitempty"`
}

type webClient struct {
	ch   chan []byte
	done chan struct{}
}

// publish 广播一条事件；正在执行的轮次同时记入 turnBuf，供刷新/重连后重放。
func (h *webHost) publish(ev webEvent) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running && recordable(ev.Type) {
		h.appendTurnBuf(ev)
	}
	for c := range h.clients {
		select {
		case c.ch <- b:
		default:
			delete(h.clients, c)
			close(c.done)
		}
	}
}

func recordable(t string) bool {
	switch t {
	case "state", "busy", "approval", "approval_done", "toast", "reset":
		return false
	}
	return true
}

func (h *webHost) appendTurnBuf(ev webEvent) {
	if n := len(h.turnBuf); n > 0 && ev.Type == "text_delta" {
		last := &h.turnBuf[n-1]
		if last.Type == "text_delta" && last.Data["turn"] == ev.Data["turn"] {
			merged := make(map[string]any, len(last.Data))
			for k, v := range last.Data {
				merged[k] = v
			}
			merged["delta"] = fmt.Sprint(last.Data["delta"]) + fmt.Sprint(ev.Data["delta"])
			last.Data = merged
			return
		}
	}
	if len(h.turnBuf) >= webTurnBufMax {
		h.turnBuf = append([]webEvent(nil), h.turnBuf[len(h.turnBuf)/2:]...)
	}
	h.turnBuf = append(h.turnBuf, ev)
}

// eventSink 是 core.Event 的 Web 消费者（与 renderEvent / repl.EventSink 并列的第三条渲染路径）。
func (h *webHost) eventSink(e core.Event) {
	now := time.Now()
	var stepTPS float64
	h.mu.Lock()
	switch e.Kind {
	case core.EvTurnStarted:
		h.stepStart = now
	case core.EvToolStart:
		if h.toolActive == 0 {
			h.toolSpanStart = now
		}
		h.toolActive++
	case core.EvToolEnd:
		if h.toolActive > 0 {
			h.toolActive--
		}
		if h.toolActive == 0 && !h.toolSpanStart.IsZero() {
			h.turnToolDur += now.Sub(h.toolSpanStart)
			h.toolSpanStart = time.Time{}
			h.stepStart = now
		}
	case core.EvUsage:
		if e.Usage != nil {
			if e.Usage.OutputTokens > 0 && !h.stepStart.IsZero() {
				if dur := now.Sub(h.stepStart); dur > 15*time.Millisecond {
					stepTPS = round1(float64(e.Usage.OutputTokens) / dur.Seconds())
					h.tokPerSec = stepTPS
				}
			}
			if e.Usage.InputTokens > 0 {
				var stepCachePct int
				if e.Usage.CacheReadTokens > 0 {
					stepCachePct = core.CacheHitPercent(e.Usage.InputTokens, e.Usage.CacheReadTokens)
				} else if e.Usage.CacheHit {
					stepCachePct = 100
				}
				h.cacheHitPct = stepCachePct
				h.lastCacheRead = e.Usage.CacheReadTokens
				h.lastInputTokens = e.Usage.InputTokens
				h.turnInputTokens += e.Usage.InputTokens
				h.turnCacheRead += e.Usage.CacheReadTokens
			} else if e.Usage.CacheHit {
				h.cacheHitPct = 100
			}
		}
	}
	h.mu.Unlock()

	if ev, ok := webEventFromCore(e); ok {
		if ev.Type == "usage" && stepTPS > 0 {
			ev.Data["tokPerSec"] = stepTPS
		}
		h.publish(ev)
	}
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

// webEventFromCore 把 core.Event 翻译成前端事件。全部 12 种 Kind 都必须覆盖（web_test 断言）。
func webEventFromCore(e core.Event) (webEvent, bool) {
	text := ""
	if e.Text != nil {
		text = e.Text.Delta
	}
	switch e.Kind {
	case core.EvTurnStarted:
		return webEvent{"turn_started", map[string]any{"turn": e.Turn}}, true
	case core.EvTextDelta:
		return webEvent{"text_delta", map[string]any{"turn": e.Turn, "delta": text}}, true
	case core.EvTextDone:
		return webEvent{"text_done", map[string]any{"turn": e.Turn, "text": text}}, true
	case core.EvToolStart:
		if e.ToolStart == nil {
			return webEvent{}, false
		}
		return webEvent{"tool_start", map[string]any{
			"turn": e.Turn, "id": e.ToolStart.CallID, "name": e.ToolStart.Name, "args": e.ToolStart.Args,
		}}, true
	case core.EvToolEnd:
		if e.ToolEnd == nil {
			return webEvent{}, false
		}
		return webEvent{"tool_end", map[string]any{
			"turn": e.Turn, "id": e.ToolEnd.CallID, "name": e.ToolEnd.Name,
			"summary": e.ToolEnd.Summary, "isError": e.ToolEnd.IsError,
			"exitCode": e.ToolEnd.ExitCode, "content": clipWebContent(e.ToolEnd.Content),
		}}, true
	case core.EvUsage:
		if e.Usage == nil {
			return webEvent{}, false
		}
		d := map[string]any{
			"in":        e.Usage.InputTokens,
			"out":       e.Usage.OutputTokens,
			"cacheRead": e.Usage.CacheReadTokens,
			"cacheHit":  e.Usage.CacheHit || e.Usage.CacheReadTokens > 0,
		}
		if e.Usage.InputTokens > 0 {
			if e.Usage.CacheReadTokens > 0 {
				d["cacheHitPct"] = core.CacheHitPercent(e.Usage.InputTokens, e.Usage.CacheReadTokens)
			} else if e.Usage.CacheHit {
				d["cacheHitPct"] = 100
			} else {
				d["cacheHitPct"] = 0
			}
		} else if e.Usage.CacheHit {
			d["cacheHitPct"] = 100
		}
		return webEvent{"usage", d}, true
	case core.EvTurnFinished:
		d := map[string]any{}
		if e.Finished != nil {
			d["reason"] = e.Finished.Reason
			if e.Finished.VerifyStatus != "" {
				d["verifyStatus"] = string(e.Finished.VerifyStatus)
			}
			d["turns"] = e.Finished.TurnsRun
			d["in"] = e.Finished.InputTokens
			d["out"] = e.Finished.OutputTokens
		}
		return webEvent{"turn_finished", d}, true
	case core.EvError:
		msg := "未知错误"
		if e.Err != nil {
			msg = e.Err.Error()
		}
		return webEvent{"error", map[string]any{"message": msg}}, true
	case core.EvPojiaInjected:
		// 只报"发生了注入"，不把注入文本推给前端。
		return webEvent{"pojia", map[string]any{"turn": e.Turn}}, true
	case core.EvCompacted:
		return webEvent{"compacted", map[string]any{"summary": text}}, true
	case core.EvGoalProgress:
		return webEvent{"goal", map[string]any{"turn": e.Turn, "text": text}}, true
	case core.EvLoopProgress:
		if e.Loop == nil {
			return webEvent{}, false
		}
		return webEvent{"loop", map[string]any{
			"turn":      e.Turn,
			"phase":     e.Loop.Phase,
			"round":     e.Loop.Round,
			"maxRounds": e.Loop.MaxRounds,
			"verdict":   e.Loop.Verdict,
			"verified":  e.Loop.Verified,
			"summary":   e.Loop.Summary,
			"issues":    nonNil(e.Loop.Issues),
		}}, true
	}
	return webEvent{}, false
}

func clipWebContent(s string) string {
	if len(s) <= webToolContentMax {
		return s
	}
	cut := webToolContentMax
	for cut > 0 && (s[cut]&0xC0) == 0x80 { // 不切断 UTF-8 多字节字符
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n…（已截断，共 %d 字节，前端仅显示前 %d 字节）", len(s), cut)
}

func (h *webHost) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	c := &webClient{ch: make(chan []byte, webClientBuf), done: make(chan struct{})}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	replay := append([]webEvent(nil), h.turnBuf...)
	var approvals []map[string]any
	for _, id := range h.order {
		if pa := h.pending[id]; pa != nil {
			approvals = append(approvals, approvalData(pa))
		}
	}
	running := h.running
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if _, ok := h.clients[c]; ok {
			delete(h.clients, c)
			close(c.done)
		}
		if len(h.clients) == 0 {
			h.webNotifyReady = false
		}
		h.mu.Unlock()
	}()

	write := func(b []byte) bool {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	hello := map[string]any{"running": running, "approvals": approvals}
	hb, _ := json.Marshal(webEvent{"hello", hello})
	if !write(hb) {
		return
	}
	for _, ev := range replay {
		b, _ := json.Marshal(ev)
		if !write(b) {
			return
		}
	}
	ping := time.NewTicker(webPingInterval)
	defer ping.Stop()
	for {
		select {
		case b := <-c.ch:
			if !write(b) {
				return
			}
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		case <-c.done:
			return
		case <-r.Context().Done():
			return
		case <-h.quit:
			return
		}
	}
}
