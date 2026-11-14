package tui

import (
	"bytes"
	"regexp"
	"strconv"
	"testing"
)

// 把 ANSI 帧"播放"到字符网格，返回最终屏幕、光标行/列（1基）。
// 处理 H/f(定位)、A/B/C/D(上下左右移)、G(列)、K(清行尾)、\r、\n；其余 SGR 忽略。
//
// 这是里程碑 199/200 的关键测试基础设施：沙箱里 stdin 是管道、看不到真终端，
// 但渲染帧是纯字符串，可以精确播放出"光标最终落在哪个格子的哪个字符上"，
// 从而验证弹窗/输入行/状态栏的位置是否正确——不依赖截图或 OCR。
func playANSI(s string, H, W int) ([][]rune, int, int) {
	grid := make([][]rune, H)
	for i := range grid {
		grid[i] = []rune(spaces(W))
	}
	r, c := 0, 0
	i := 0
	for i < len(s) {
		ch := s[i]
		if ch == 0x1b {
			j := i + 1
			if j < len(s) && s[j] == '[' {
				k := j + 1
				for k < len(s) && !(s[k] >= '@' && s[k] <= 'z') {
					k++
				}
				if k < len(s) {
					seq := s[j+1 : k]
					f := s[k]
					n := 1
					if seq != "" {
						if v, e := strconv.Atoi(seq); e == nil {
							n = v
						}
					}
					switch f {
					case 'H', 'f':
						ps := regexp.MustCompile(`[;, ]`).Split(seq, -1)
						rr, cc := 1, 1
						if len(ps) >= 1 && ps[0] != "" {
							rr, _ = strconv.Atoi(ps[0])
						}
						if len(ps) >= 2 && ps[1] != "" {
							cc, _ = strconv.Atoi(ps[1])
						}
						r, c = rr-1, cc-1
					case 'A':
						r -= n
					case 'B':
						r += n
					case 'C':
						c += n
					case 'D':
						c -= n
					case 'G':
						c = n - 1
					case 'K':
						if r >= 0 && r < H {
							for x := c; x < W; x++ {
								if x >= 0 {
									grid[r][x] = ' '
								}
							}
						}
					}
					if r < 0 {
						r = 0
					}
					if r >= H {
						r = H - 1
					}
					if c < 0 {
						c = 0
					}
					if c >= W {
						c = W - 1
					}
					i = k + 1
					continue
				}
			}
			i += 2
			continue
		}
		switch ch {
		case '\r':
			c = 0
		case '\n':
			r++
			if r >= H {
				r = H - 1
			}
		default:
			if r >= 0 && r < H && c >= 0 && c < W {
				grid[r][c] = rune(ch)
			}
			c++
		}
		i++
	}
	return grid, r + 1, c + 1
}

func spaces(n int) string {
	b := make([]rune, n)
	for i := range b {
		b[i] = ' '
	}
	return string(b)
}

func rowContains(grid [][]rune, row int, sub string) bool {
	if row < 1 || row > len(grid) {
		return false
	}
	return regexp.MustCompile(regexp.QuoteMeta(sub)).MatchString(string(grid[row-1]))
}

// 主界面：光标必须落在输入行（含 "> 输入内容"），而不是状态栏。
func TestPlayFrame_MainCursorOnInput(t *testing.T) {
	var buf bytes.Buffer
	H, W := 20, 60
	s := newScreen(&buf, H, W)
	s.status = "STATUSBAR"
	s.appendLine("> 1+1=?")
	s.appendLine("2")
	s.input = []rune("hello world")
	s.Render()

	grid, cr, cc := playANSI(buf.String(), H, W)
	if !rowContains(grid, cr, "hello world") {
		t.Fatalf("主界面光标应落在输入行，实际行 %d 内容=%q", cr, string(grid[cr-1]))
	}
	if rowContains(grid, cr, "STATUSBAR") {
		t.Fatalf("光标不该落在状态栏")
	}
	_ = cc
}

// 输入弹窗：光标必须落在弹窗的输入行（含 "> 输入"），而不是 label 行或边框。
func TestPlayFrame_PromptCursorOnInput(t *testing.T) {
	var buf bytes.Buffer
	H, W := 20, 60
	s := newScreen(&buf, H, W)
	s.status = "BAR"
	s.prompt = &promptBox{title: "编辑字段", label: "base_url [当前: https://x]", input: []rune("https://abc")}
	s.Render()

	grid, cr, cc := playANSI(buf.String(), H, W)
	if !rowContains(grid, cr, "> https://abc") {
		t.Fatalf("弹窗光标应落在输入行，实际行 %d 内容=%q", cr, string(grid[cr-1]))
	}
	// 上一行应是 label（确保光标没停在 label 行）。
	if !rowContains(grid, cr-1, "base_url") {
		t.Fatalf("光标上一行应是 label，实际=%q", string(grid[cr-2]))
	}
	_ = cc
}
