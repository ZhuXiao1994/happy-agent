package openai

import "testing"

// 探针应能从网关私有的 metadata.context_limit 解析上下文窗口。
func TestParseModelCaps_MetadataContextLimit(t *testing.T) {
	body := []byte(`{"data":[
	  {"id":"deepseek-v4.1-flash","metadata":{"context_limit":1048000,"output_budget":128000}},
	  {"id":"glm-5.3-flash","metadata":{"context_limit":1000000}}
	]}`)
	caps, err := parseModelCaps(body)
	if err != nil {
		t.Fatalf("parse err: %v", err)
	}
	m := map[string]ModelCaps{}
	for _, c := range caps {
		m[c.ID] = c
	}
	if m["deepseek-v4.1-flash"].ContextLimit != 1048000 {
		t.Errorf("应解析 1048000，实得 %d", m["deepseek-v4.1-flash"].ContextLimit)
	}
	if m["deepseek-v4.1-flash"].OutputLimit != 128000 {
		t.Errorf("应解析输出 128000，实得 %d", m["deepseek-v4.1-flash"].OutputLimit)
	}
}

// 兼容多种字段名：context_window / context_length / max_context_length。
func TestParseModelCaps_AltFieldNames(t *testing.T) {
	body := []byte(`{"data":[
	  {"id":"a","metadata":{"context_window":128000}},
	  {"id":"b","context_length":64000},
	  {"id":"c","max_context_length":200000},
	  {"id":"d"}
	]}`)
	caps, _ := parseModelCaps(body)
	m := map[string]ModelCaps{}
	for _, c := range caps {
		m[c.ID] = c
	}
	if m["a"].ContextLimit != 128000 {
		t.Errorf("a context_window 解析失败: %d", m["a"].ContextLimit)
	}
	if m["b"].ContextLimit != 64000 {
		t.Errorf("b context_length 解析失败: %d", m["b"].ContextLimit)
	}
	if m["c"].ContextLimit != 200000 {
		t.Errorf("c max_context_length 解析失败: %d", m["c"].ContextLimit)
	}
	if m["d"].ContextLimit != 0 {
		t.Errorf("d 无该字段应为 0，实得 %d", m["d"].ContextLimit)
	}
}

// OpenRouter / openkodo 风格：context_length 在顶层，top_provider 下也有一份。
func TestParseModelCaps_TopProviderNested(t *testing.T) {
	body := []byte(`{"data":[
	  {"id":"openkodo-m","context_length":1000000,"top_provider":{"context_length":1000000,"max_completion_tokens":65536}},
	  {"id":"nested-only","top_provider":{"context_length":200000}}
	]}`)
	caps, err := parseModelCaps(body)
	if err != nil {
		t.Fatalf("parse err: %v", err)
	}
	m := map[string]ModelCaps{}
	for _, c := range caps {
		m[c.ID] = c
	}
	if m["openkodo-m"].ContextLimit != 1000000 {
		t.Errorf("openkodo-m 应解析 1000000，实得 %d", m["openkodo-m"].ContextLimit)
	}
	if m["nested-only"].ContextLimit != 200000 {
		t.Errorf("应兼容 top_provider.context_length，实得 %d", m["nested-only"].ContextLimit)
	}
}

// 纯字符串数组（无容量）应解析出 ID、ContextLimit=0，不报错。
func TestParseModelCaps_FlatArrayFallback(t *testing.T) {
	body := []byte(`["m1","m2"]`)
	caps, err := parseModelCaps(body)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(caps) != 2 || caps[0].ID != "m1" || caps[0].ContextLimit != 0 {
		t.Errorf("扁平数组回退失败: %+v", caps)
	}
}
