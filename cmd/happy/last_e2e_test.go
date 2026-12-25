//go:build e2e

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// /last 端到端（里程碑 215/216）：
//
// 在 A 项目聊一轮 → 到 B 项目执行 `/last 1` → 断言
//  1. 提示里明确"工作区 A → B"（顶栏欢迎页是启动时画的，不会跟着变）；
//  2. 之后的问题写进 A 的**同一条**会话记录（不是另开新会话）；
//  3. **模型拿到的 Working directory 就是 A**——工作区是真的切了，不只是状态栏显示。
func TestE2ELastSwitchesBackToProject(t *testing.T) {
	var mu sync.Mutex
	var modelDirs []string // 每次请求里模型看到的 Working directory
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isModelsProbe(r) {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if dir := workingDirIn(body); dir != "" {
			mu.Lock()
			modelDirs = append(modelDirs, dir)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好的\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer srv.Close()

	root, _ := os.Getwd()
	root = filepath.Dir(filepath.Dir(root))
	bin := filepath.Join(root, "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先 go build -o happy.exe ./cmd/happy: %v", err)
	}

	home := t.TempDir()
	wsA := t.TempDir()
	wsB := t.TempDir()
	run := func(ws, stdin string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "--workspace", ws, "--yolo")
		cmd.Env = append(os.Environ(),
			"HAPPY_BASE_URL="+srv.URL,
			"HAPPY_MODEL=mock",
			"HAPPY_TEST_HOME="+home,
			"NO_COLOR=1",
		)
		cmd.Stdin = strings.NewReader(stdin)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}

	// 1) A 项目聊一轮：产生一条"有内容"的会话。
	if out := run(wsA, "A 项目的问题\n/quit\n"); strings.Contains(out, "工作区已切换") {
		t.Fatalf("A 里不该发生切换\n输出:\n%s", out)
	}
	if users, files := countUserRecordsIn(t, home, wsA); users != 1 || files != 1 {
		t.Fatalf("A 应先有 1 个会话文件、1 条用户消息，实得 files=%d users=%d", files, users)
	}

	// 2) B 项目里 /last 1 → 切回 A，然后继续问一句。
	outB := run(wsB, "/last 1\nB 里追加的问题\n/quit\n")
	if !strings.Contains(outB, "工作区已切换") {
		t.Fatalf("输出里应有「工作区已切换」提示\n输出:\n%s", outB)
	}
	if !strings.Contains(outB, wsA) {
		t.Errorf("切换提示应带 A 的工作区 %s\n输出:\n%s", wsA, outB)
	}
	// 切换提示之后要回放那条会话最近的对话（用户要的顺序：先提示、再内容）。
	iSwitch := strings.Index(outB, "工作区已切换")
	iDialog := strings.Index(outB, "最近的对话")
	iFirstQ := strings.Index(outB, "A 项目的问题")
	if iDialog < 0 || iFirstQ < 0 {
		t.Fatalf("切换后应回放该会话的对话（表头/内容都没找到）\n输出:\n%s", outB)
	}
	if !(iSwitch < iDialog && iDialog < iFirstQ) {
		t.Errorf("顺序应为 切换提示(%d) → 回放表头(%d) → 对话内容(%d)\n输出:\n%s",
			iSwitch, iDialog, iFirstQ, outB)
	}

	// 3) 新问题必须落在 A 的同一条会话记录里（没有新文件）。
	usersA, filesA := countUserRecordsIn(t, home, wsA)
	if usersA != 2 {
		t.Errorf("A 的会话应有 2 条用户消息（切换后接着写），实得 %d", usersA)
	}
	if filesA != 1 {
		t.Errorf("A 不应被劈成多个会话文件，实得 %d 个", filesA)
	}
	// B 项目只应留下启动时那个空壳会话（没有内容）。
	if usersB, _ := countUserRecordsIn(t, home, wsB); usersB != 0 {
		t.Errorf("B 项目不该有带内容的会话，实得 %d 条用户消息", usersB)
	}

	// 4) 模型视角：切换后的那次请求，Working directory 必须是 A。
	mu.Lock()
	dirs := append([]string(nil), modelDirs...)
	mu.Unlock()
	if len(dirs) < 2 {
		t.Fatalf("应有至少 2 次模型请求（A 一轮 + B 切换后一轮），实得 %d：%v", len(dirs), dirs)
	}
	if !samePathForTest(dirs[0], wsA) {
		t.Errorf("A 那一轮的 Working directory 应为 %s，实得 %s", wsA, dirs[0])
	}
	if !samePathForTest(dirs[len(dirs)-1], wsA) {
		t.Errorf("/last 切回后模型看到的 Working directory 应为 A=%s，实得 %s（说明工作区没真的切）",
			wsA, dirs[len(dirs)-1])
	}
}

// workingDirIn 从请求体里挖出 system prompt 的 "Working directory: ..." 那一行。
//
// 请求体是 JSON，要递归找字符串值——直接正则会被路径里的反斜杠转义坑到。
func workingDirIn(body []byte) string {
	var v any
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	var walk func(any) string
	walk = func(x any) string {
		switch t := x.(type) {
		case string:
			const marker = "Working directory: "
			if i := strings.Index(t, marker); i >= 0 {
				rest := t[i+len(marker):]
				if j := strings.IndexByte(rest, '\n'); j >= 0 {
					rest = rest[:j]
				}
				return strings.TrimSpace(rest)
			}
		case []any:
			for _, e := range t {
				if s := walk(e); s != "" {
					return s
				}
			}
		case map[string]any:
			for _, e := range t {
				if s := walk(e); s != "" {
					return s
				}
			}
		}
		return ""
	}
	return walk(v)
}

// samePathForTest 比较两个路径是否同一目录（Windows 大小写不敏感）。
func samePathForTest(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// countUserRecordsIn 数某个工作区所有会话文件里的用户消息条数，并返回文件数。
func countUserRecordsIn(t *testing.T, home, workspace string) (users, files int) {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(home, "projects", "*"))
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	for _, dir := range dirs {
		metaRaw, merr := os.ReadFile(filepath.Join(dir, "meta.json"))
		if merr != nil {
			continue
		}
		var meta struct {
			Workspace string `json:"workspace"`
		}
		if json.Unmarshal(metaRaw, &meta) != nil {
			continue
		}
		if !strings.EqualFold(filepath.Clean(meta.Workspace), filepath.Clean(workspace)) {
			continue
		}
		sess, _ := filepath.Glob(filepath.Join(dir, "sessions", "*.jsonl"))
		for _, f := range sess {
			files++
			data, rerr := os.ReadFile(f)
			if rerr != nil {
				continue
			}
			for _, line := range strings.Split(string(data), "\n") {
				var rec struct {
					T    string `json:"t"`
					Text string `json:"text"`
				}
				if json.Unmarshal([]byte(line), &rec) == nil && rec.T == "user" &&
					strings.TrimSpace(rec.Text) != "" {
					users++
				}
			}
		}
	}
	return users, files
}
