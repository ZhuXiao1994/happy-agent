package core

import (
	"context"
	"testing"
)

func TestV112CheckRefuseAndStopDoesNotContinue(t *testing.T) {
	m := &scriptedModel{replies: []scriptedReply{{text: "initial draft"}, {text: "unexpected continuation after stop"}}}
	tools := noopTools{exec: func(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
		return ToolOutcome{Content: "user refused and stopped", IsError: true, Stop: true}, true
	}}
	s := NewSession(LoopConfig{Model: m, Tools: tools})
	r, _ := s.RunLoopRefine(context.Background(), "fixture", LoopRefineConfig{MaxRounds: 1, Check: &CheckSpec{Command: "synthetic check"}})
	if r.Reason != "aborted" || len(m.reqs) != 1 {
		t.Fatalf("want aborted after 1 main call; result=%s model calls=%d", r.Reason, len(m.reqs))
	}
}
