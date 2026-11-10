package perm

import "testing"

// 所有"删除根目录/家目录"的写法都必须硬 Deny。
//
// 里程碑 162：探查发现三种变体只到 ask 而非 deny：
//
//	rm -r -f /*                （分开写 + 通配）
//	rm --recursive --force /*  （长选项）
//	rm -r --force /            （混合）
//
// 前两条硬 Deny 正则要求 -rf 连写或 -r...-f 连写，覆盖不到这些形式。
// 而 ask 意味着"用户点一下就能执行"——对一个能删掉整个系统的命令，
// 这不应该是可以点一下的。
func TestDangerousRmVariantsAreDenied(t *testing.T) {
	cases := []string{
		`rm -rf /`,
		`rm -r -f /`,
		`rm --recursive --force /`,
		`rm -r --force /`,
		`rm -f -r /`,
		`rm -rf /*`,
		`rm -r -f /*`,
		`rm --recursive --force /*`,
		`rm -rf ~`,
		`rm -rf ~/*`,
	}
	for _, c := range cases {
		if d := AnalyzeCommand(c); d.Decision != Deny {
			t.Errorf("%q 应被硬 Deny，实得 %v（%s）", c, d.Decision, d.Reason)
		}
	}
}

// 普通的 rm 不能被误伤成 deny——那会让正常清理无法进行。
func TestNormalRmStillAsk(t *testing.T) {
	cases := []string{
		`rm -r src/`,
		`rm -f a.txt`,
		`rm file.log`,
		`rm -rf ./build`,
	}
	for _, c := range cases {
		if d := AnalyzeCommand(c); d.Decision == Deny {
			t.Errorf("%q 不该硬 Deny，实得 %v（%s）", c, d.Decision, d.Reason)
		}
	}
}

// 通配符 /* 必须当路径，不能当开关。
func TestWildcardRootIsPath(t *testing.T) {
	for _, c := range []string{`rm -r -f /*`, `ls /*`} {
		got := ExtractPaths(c)
		found := false
		for _, p := range got {
			if p == "/*" {
				found = true
			}
		}
		if !found {
			t.Errorf("%q 应提取出 /*，实得 %q", c, got)
		}
	}
}
