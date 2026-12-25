package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"happy-agent/internal/homedir"
)

// DefaultConfigPath 返回全局配置文件路径（与 Load 保持一致：数据根来自 homedir，
// 默认 ~/.happy，可被 homedir.Set 覆盖）。
func DefaultConfigPath() string {
	return filepath.Join(homedir.Get(), "config.toml")
}

// UpsertProvider 在配置文件中新增或更新 [providers.<name>] 段，并保留文件其它内容。
//
// 实现思路：不引入 TOML 依赖，只做行级文本处理——
//   - 定位 `[providers.<name>]` 段的起止行（下一个 `[` 开头的行为止）；
//   - 若已存在则替换该段内容，否则追加到文件末尾；
//   - 其它段落、注释、顶层键原样保留。
//
// setDefault 为 true 时同时把顶层 default_provider 改成 name（若已存在该行则改值，
// 否则在文件开头插入）。
//
// 写文件走"临时文件 + rename"，避免写一半崩溃损坏配置。
func UpsertProvider(path string, p ProviderConfig, setDefault bool) error {
	if p.Name == "" {
		return fmt.Errorf("provider 名字不能为空")
	}
	orig, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := splitLines(string(orig))

	block := renderProviderBlock(p)
	lines = replaceOrAppendSection(lines, "providers."+p.Name, block)

	if setDefault {
		lines = setTopLevelKey(lines, "default_provider", `"`+p.Name+`"`)
	}

	return writeFileAtomic(path, strings.Join(lines, "\n"))
}

// RemoveProvider 从配置文件中删除 [providers.<name>] 段，返回是否确实删除了。
func RemoveProvider(path string, name string) (bool, error) {
	orig, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	lines := splitLines(string(orig))
	target := "providers." + name
	start, end, ok := findSection(lines, target)
	if !ok {
		return false, nil
	}
	// 连同段尾的连续空行一起去掉，避免留一堆空行。
	for end < len(lines) && strings.TrimSpace(lines[end]) == "" {
		end++
	}
	out := append([]string{}, lines[:start]...)
	out = append(out, lines[end:]...)
	return true, writeFileAtomic(path, strings.Join(out, "\n"))
}

// SaveNotify 将 [notify] 段写入全局配置文件，保留其它所有段落与注释。
func SaveNotify(path string, n NotifyConfig) error {
	orig, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := splitLines(string(orig))
	ch := strings.ToLower(strings.TrimSpace(n.Channel))
	if ch == "" {
		ch = "auto"
	}
	minSec := n.MinSeconds
	if minSec < 0 {
		minSec = 0
	}
	block := []string{
		"[notify]",
		fmt.Sprintf("enabled = %t", n.Enabled),
		fmt.Sprintf("min_seconds = %d", minSec),
		fmt.Sprintf("on_done = %t", n.OnDone),
		fmt.Sprintf("on_approval = %t", n.OnApproval),
		fmt.Sprintf("on_error = %t", n.OnError),
		fmt.Sprintf("sound = %t", n.Sound),
		`channel = "` + ch + `"`,
	}
	lines = replaceOrAppendSection(lines, "notify", block)
	return writeFileAtomic(path, strings.Join(lines, "\n"))
}

// SaveRole 将 [roles.<role>] 段写入配置文件（provider / model / thinking），
// 若三个字段均为空则移除该段以恢复回落主模型，同时保留文件其它段落与注释。
func SaveRole(path, role string, rc RoleConfig) error {
	role = strings.ToLower(strings.TrimSpace(role))
	switch role {
	case "main", "explore", "summarizer", "judge":
	default:
		return fmt.Errorf("未知角色 %q（可用: main | explore | summarizer | judge）", role)
	}
	orig, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := splitLines(string(orig))
	target := "roles." + role

	prov := strings.TrimSpace(rc.Provider)
	mod := strings.TrimSpace(rc.Model)
	th := strings.ToLower(strings.TrimSpace(rc.Thinking))

	if prov == "" && mod == "" && th == "" {
		start, end, ok := findSection(lines, target)
		if !ok {
			return nil
		}
		for end < len(lines) && strings.TrimSpace(lines[end]) == "" {
			end++
		}
		out := append([]string{}, lines[:start]...)
		out = append(out, lines[end:]...)
		return writeFileAtomic(path, strings.Join(out, "\n"))
	}

	block := []string{"[" + target + "]"}
	if prov != "" {
		block = append(block, `provider = "`+prov+`"`)
	}
	if mod != "" {
		block = append(block, `model = "`+mod+`"`)
	}
	if th != "" {
		block = append(block, `thinking = "`+th+`"`)
	}
	lines = replaceOrAppendSection(lines, target, block)
	return writeFileAtomic(path, strings.Join(lines, "\n"))
}

// splitLines 按 \n 切分，去掉可能的 \r（兼容 CRLF 输入）。
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

// findSection 找到 `[target]` 段的 [start,end) 行区间。end 为下一个段起点或文件末尾。
func findSection(lines []string, target string) (start, end int, ok bool) {
	header := "[" + target + "]"
	for i, ln := range lines {
		if strings.TrimSpace(ln) == header {
			start = i
			for j := i + 1; j < len(lines); j++ {
				t := strings.TrimSpace(lines[j])
				if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
					return i, j, true
				}
			}
			return i, len(lines), true
		}
	}
	return 0, 0, false
}

// replaceOrAppendSection 用 block 替换（或追加）名为 target 的段。
func replaceOrAppendSection(lines []string, target string, block []string) []string {
	if start, end, ok := findSection(lines, target); ok {
		// 段后如果跟空行，保留一个分隔。
		out := append([]string{}, lines[:start]...)
		out = append(out, block...)
		// 跳过原有的段内容与其后的空行
		for end < len(lines) && strings.TrimSpace(lines[end]) == "" {
			end++
		}
		if end < len(lines) {
			out = append(out, "")
			out = append(out, lines[end:]...)
		}
		return out
	}
	// 追加到末尾：确保前面有一个空行分隔。
	out := append([]string{}, lines...)
	if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
		out = append(out, "")
	}
	return append(out, block...)
}

// setTopLevelKey 设置顶层 key=value（在第一个 `[` 段之前）。存在则替换，不存在则插到最前。
func setTopLevelKey(lines []string, key, val string) []string {
	// 顶层行 = 第一个 [ 段之前的所有行。
	topEnd := len(lines)
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			topEnd = i
			break
		}
	}
	prefix := key + " = "
	for i := 0; i < topEnd; i++ {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, key) {
			// 精确匹配 key（避免 default_provider_x 误伤）
			rest := strings.TrimSpace(strings.TrimPrefix(t, key))
			if strings.HasPrefix(rest, "=") {
				lines[i] = prefix + val
				return lines
			}
		}
	}
	// 不存在：插到最前面（顶层键习惯放最前）。
	out := append([]string{prefix + val}, lines...)
	return out
}

// renderProviderBlock 生成 [providers.<name>] 段（含首行段头）。
func renderProviderBlock(p ProviderConfig) []string {
	kind := p.Kind
	if kind == "" {
		kind = "openai"
	}
	b := []string{
		"[providers." + p.Name + "]",
		`kind = "` + kind + `"`,
	}
	if p.BaseURL != "" {
		b = append(b, `base_url = "`+p.BaseURL+`"`)
	}
	if p.Model != "" {
		b = append(b, `model = "`+p.Model+`"`)
	}
	if p.APIKeyEnv != "" {
		b = append(b, `api_key_env = "`+p.APIKeyEnv+`"`)
	}
	if p.APIKey != "" {
		b = append(b, `api_key = "`+p.APIKey+`"`)
	}
	if p.ContextSize > 0 {
		b = append(b, fmt.Sprintf("context_window = %d", p.ContextSize))
	}
	if p.PriceInPerM > 0 {
		b = append(b, "price_in_per_m = "+strconv.FormatFloat(p.PriceInPerM, 'f', -1, 64))
	}
	if p.PriceOutPerM > 0 {
		b = append(b, "price_out_per_m = "+strconv.FormatFloat(p.PriceOutPerM, 'f', -1, 64))
	}
	if p.PriceCacheReadPerM > 0 {
		b = append(b, "price_cache_read_per_m = "+strconv.FormatFloat(p.PriceCacheReadPerM, 'f', -1, 64))
	}
	if p.Disabled {
		b = append(b, `disabled = true`)
	}
	return b
}

// writeFileAtomic 写到临时文件再 rename，保证不出现半截配置。
// writeFileAtomic 先写 <path>.tmp 再 rename，避免写一半崩溃留下坏配置。
//
// Windows 上 rename 偶尔会因为杀毒/索引服务正占用目标文件而失败
// （门禁里见过一次：TestUpsertProviderReplaces 偶发红、单独跑必绿）。
// rename 是幂等操作，这里退避重试几次把它压下去；仍失败才把错误往上抛。
func writeFileAtomic(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content+"\n"), 0o600); err != nil {
		return err
	}
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		time.Sleep(time.Duration(10*(attempt+1)) * time.Millisecond)
	}
	return err
}
