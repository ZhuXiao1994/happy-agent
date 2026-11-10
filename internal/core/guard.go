package core

// 破甲的守卫调用封装与"人工优先"判定（里程碑 141 从 loop.go 拆出）。
//
// 为什么拆：docs/01 §? 规定 loop.go 不超过 500 行——超了就是职责没拆对。
// 实测这个文件在里程碑 ~100 之后涨到 543 行，CI 的 Loop size limit 检查
// 一直处于"会失败"的状态（本地没跑过 CI）。
//
// 这几块（guard 的 panic 保护、G9 人工优先判定）与主循环的推进逻辑无关，
// 是可以独立理解、独立测试的辅助函数，所以单独成文件。
// 否则 UI 显示"开"但拒答恢复并不生效。
func (s *Session) SetGuard(g Guard) {
	s.cfg.Guard = g
}

// guardRecover 带 panic 保护的 ShouldRecover（docs/12 §5 G12）。
// guard 是可选插件，它出问题不该让主循环崩掉——否则一个辅助功能能拖垮核心。
func guardRecover(g Guard, sessionID string, turn int, text string) (msg string, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			msg, ok = "", false
		}
	}()
	return g.ShouldRecover(sessionID, turn, text)
}

// guardShouldContinue 带 panic 保护的 ShouldContinue。
func guardShouldContinue(g Guard, sessionID string, turn int, reason string) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			ok = false
		}
	}()
	return g.ShouldContinue(sessionID, turn, reason)
}

// guardText 带 panic 保护地读取 ContinueText。
func guardText(g Guard) (s string) {
	defer func() {
		if r := recover(); r != nil {
			s = ""
		}
	}()
	return g.ContinueText()
}

// guardReset 带 panic 保护的 ResetTurn。
func guardReset(g Guard, sessionID string) {
	defer func() { _ = recover() }()
	g.ResetTurn(sessionID)
}

// hasHumanMessageThisTurn 判断本次 turn 里是否出现过真人消息（非 Synthetic）。
//
// 用途：G9「人工优先」——真实用户中途发话后，破甲的自动注入应当退让，
// 否则会覆盖人的意图。Synthetic 是我们自己注入的通知，不算。
func (s *Session) hasHumanMessageThisTurn() bool {
	msgs := s.history.Snapshot()
	// 从后往前找：最近一条 Synthetic user（我们的注入）之后，是否还有真人 user
	lastSynthetic := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser && msgs[i].Meta.Synthetic {
			lastSynthetic = i
			break
		}
	}
	if lastSynthetic < 0 {
		return false // 没注入过，谈不上"注入后被人工打断"
	}
	for j := lastSynthetic + 1; j < len(msgs); j++ {
		if msgs[j].Role == RoleUser && !msgs[j].Meta.Synthetic {
			return true
		}
	}
	return false
}
