package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildEnvBlockIncluded(t *testing.T) {
	out := Build(Env{
		CWD: "/p", OS: "linux", Arch: "amd64",
		BuildEnv: "Go 已安装，但默认 GOCACHE 不可写。",
	})
	if !strings.Contains(out, "<build_env>") {
		t.Fatal("有 BuildEnv 时应注入 <build_env> 块")
	}
	if !strings.Contains(out, "GOCACHE 不可写") {
		t.Fatal("应含探测到的提示内容")
	}
}

func TestBuildEnvBlockOmittedWhenEmpty(t *testing.T) {
	out := Build(Env{CWD: "/p", OS: "linux", Arch: "amd64"})
	if strings.Contains(out, "<build_env>") {
		t.Fatal("无 BuildEnv 时不应出现空块")
	}
}

func TestBuildEnvOrder(t *testing.T) {
	out := Build(Env{
		CWD: "/p", OS: "linux", Arch: "amd64",
		BuildEnv: "MARKER_BUILD_ENV",
	})
	envIdx := strings.Index(out, "<env>")
	buildIdx := strings.Index(out, "MARKER_BUILD_ENV")
	if envIdx < 0 || buildIdx < 0 {
		t.Fatal("两段都应存在")
	}
	if buildIdx < envIdx {
		t.Fatal("build_env 应在 env 之后")
	}
}

func TestDetectBuildEnvNoGoMod(t *testing.T) {
	dir := t.TempDir()
	// 没有 go.mod 时不应提 Go 相关提示
	out := DetectBuildEnv(dir)
	if strings.Contains(out, "GOCACHE") {
		t.Fatalf("非 Go 项目不应提 GOCACHE: %s", out)
	}
}

func TestDetectBuildEnvGoProject(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.21\n"), 0o644)
	// 结果取决于本机环境；只验证不 panic 且不含空行
	out := DetectBuildEnv(dir)
	for _, line := range strings.Split(out, "\n") {
		if line != "" && strings.TrimSpace(line) == "" {
			t.Fatal("不应产生纯空白行")
		}
	}
}

func TestIsWritableDir(t *testing.T) {
	dir := t.TempDir()
	if !isWritableDir(dir) {
		t.Fatal("临时目录应可写")
	}
	if isWritableDir("") {
		t.Fatal("空路径应返回 false")
	}
}
