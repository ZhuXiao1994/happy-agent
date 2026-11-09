package core

import "testing"

// G12：guard 内部 panic 时循环不能崩。
type panicGuard struct{}

func (p *panicGuard) ShouldRecover(string, int, string) (string, bool) { panic("guard 炸了") }
func (p *panicGuard) Refund(string)                                    {}
func (p *panicGuard) ShouldContinue(string, int, string) bool          { return false }
func (p *panicGuard) ContinueText() string                             { return "继续" }
func (p *panicGuard) ResetTurn(string)                                 {}

func TestG12_GuardPanicDoesNotCrash(t *testing.T) {
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "回答"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{
		Model: m, Tools: &stubRunner{outcomes: map[string]ToolOutcome{}},
		MaxTurns: 5, Guard: &panicGuard{},
	})
	done := make(chan bool, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- false
				return
			}
			done <- true
		}()
		s.Run(t.Context(), "hi")
	}()
	if !<-done {
		t.Fatal("G12：guard panic 让循环崩溃了（应按判据容错继续）")
	}
}
