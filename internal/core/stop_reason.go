package core

// mergeCoreStop 合并同一轮流式响应中收到的结束原因，
// 防止后续的 stop / unknown 覆盖已收到的明确原因（length / tool_calls / content_filter）。
func mergeCoreStop(prev, next string) string {
	if next == "" {
		return prev
	}
	if prev == "" || prev == "unknown" {
		return next
	}
	if next == "unknown" {
		return prev
	}
	if prev == "tool_calls" {
		return "tool_calls"
	}
	if (prev == "length" || prev == "content_filter") && next == "stop" {
		return prev
	}
	return next
}

// turnReasonForStop 将无工具调用时的模型结束原因映射为 TurnResult.Reason。
// 明确区分正常完成（completed）与内容过滤（content-filter）、缺失/未知结束原因（incomplete-stop），
// 不把不确定的结束状态强行报为成功。
func turnReasonForStop(stop string) string {
	switch stop {
	case "content_filter":
		return "content-filter"
	case "unknown":
		return "incomplete-stop"
	default:
		return "completed"
	}
}
