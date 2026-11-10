package policy

import "testing"

// isSignificant 不能把重要文件当噪音过滤掉。
//
// 里程碑 166：这个兜底机制的全部价值在于"改了什么都告诉用户"。
// 如果它把源码、配置、数据文件过滤掉，就等于没做。
func TestIsSignificantKeepsImportantFiles(t *testing.T) {
	important := []string{
		"/ws/main.go",
		"/ws/README.md",
		"/ws/config.toml",
		"/ws/src/index.js",
		"/ws/data.csv",
		"/ws/Dockerfile",
		"/ws/Makefile",
		"/ws/pkg/module.py",
		"/ws/.gitignore", // 点文件也是项目的一部分
		"/ws/deploy.yaml",
	}
	for _, p := range important {
		if !isSignificant(p) {
			t.Errorf("%q 被当成噪音过滤了——用户会以为它没被改动", p)
		}
	}
}

// 编译中间产物可以被过滤（它们会被大量重建，报告它们只是噪音）。
func TestIsSignificantFiltersBuildArtifacts(t *testing.T) {
	noise := []string{
		"/ws/build/foo.o",
		"/ws/build/foo.obj",
		"/ws/build/foo.pdb",
		"/ws/pkg/__pycache__/x.pyc",
	}
	for _, p := range noise {
		if isSignificant(p) {
			t.Errorf("%q 是构建产物，不该每次都报告", p)
		}
	}
}

// 截断要报出省略数。
func TestFilterSignificantReportsOmitted(t *testing.T) {
	var paths []string
	for i := 0; i < 50; i++ {
		paths = append(paths, "/ws/f"+string(rune('a'+i%26))+".go")
	}
	kept, omitted := filterSignificant(paths, 20)
	if len(kept) != 20 {
		t.Errorf("应保留 20 条，实得 %d", len(kept))
	}
	if omitted != 30 {
		t.Errorf("应报省略 30 条，实得 %d", omitted)
	}
}
