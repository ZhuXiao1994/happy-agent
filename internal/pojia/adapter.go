package pojia

import "happy-agent/internal/core"

// AsGuard 把 pojia.Guard 适配成 core.Guard（core 不依赖 pojia）。
func AsGuard(g *Guard) core.Guard { return &guardAdapter{g: g} }

type guardAdapter struct {
	g *Guard
}

func (a *guardAdapter) ShouldRecover(sessionID string, turn int, assistantText string) (string, bool) {
	form, ok := a.g.ShouldRecover(sessionID, turn, assistantText)
	if !ok {
		return "", false
	}
	return RecoverText(form), true
}

func (a *guardAdapter) Refund(sessionID string) {
	a.g.RefundRecover(sessionID)
}

func (a *guardAdapter) ShouldContinue(sessionID string, turn int, reason string) bool {
	return a.g.ShouldContinue(sessionID, turn, reason)
}

func (a *guardAdapter) ContinueText() string { return ContinueText() }

func (a *guardAdapter) ResetTurn(sessionID string) {
	a.g.ResetTurn(sessionID)
}
