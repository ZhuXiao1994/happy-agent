package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// docs/03 §5：缺少必填参数时，错误信息要给出完整参数清单，
// 让模型下一步能自纠正，而不是只说"缺少 path"。
func TestMissingParamGivesHint(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name   string
		tool   interface{ Schema() json.RawMessage }
		exec   func(args []byte) Result
		expect []string
	}{
		{
			name: "Read", tool: &Read{Root: dir},
			exec:   func(a []byte) Result { return (&Read{Root: dir}).Exec(context.Background(), a) },
			expect: []string{"缺少 path", "path(必填", "offset(可选", "limit(可选"},
		},
		{
			name: "Grep", tool: &Grep{Root: dir},
			exec:   func(a []byte) Result { return (&Grep{Root: dir}).Exec(context.Background(), a) },
			expect: []string{"缺少 pattern", "pattern(必填"},
		},
		{
			name: "Bash", tool: &Bash{Root: dir},
			exec:   func(a []byte) Result { return (&Bash{Root: dir}).Exec(context.Background(), a) },
			expect: []string{"缺少 command", "command(必填"},
		},
	}
	for _, c := range cases {
		res := c.exec([]byte(`{}`))
		if !res.IsError {
			t.Errorf("%s：空参数应报错", c.name)
			continue
		}
		for _, exp := range c.expect {
			if !strings.Contains(res.Content, exp) {
				t.Errorf("%s：错误信息应含 %q，实得 %q", c.name, exp, res.Content)
			}
		}
		t.Logf("%s → %s", c.name, res.Content)
	}
}
