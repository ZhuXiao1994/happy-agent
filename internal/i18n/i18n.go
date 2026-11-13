// Package i18n 提供极简的界面文案国际化（零依赖）。
//
// 设计目标：让 TUI 界面文案支持中/英切换。不引入外部依赖，用内置字符串表。
//
// 用法：
//
//	i18n.T("status.thinking")   // 按当前语言返回文案
//	i18n.SetLang("en")           // 切英文
//
// 未登记的 key 原样返回（便于渐进式迁移：没抽的先显示 key 或原文）。
package i18n

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// Lang 是语言标识。
type Lang string

const (
	ZH Lang = "zh" // 中文（默认）
	EN Lang = "en" // English
)

var (
	mu   sync.RWMutex
	cur  = ZH
	dict = map[string]map[Lang]string{}
)

// register 登记一批 key 的多语言文案。
func register(entries map[string]map[Lang]string) {
	mu.Lock()
	defer mu.Unlock()
	for k, v := range entries {
		if dict[k] == nil {
			dict[k] = map[Lang]string{}
		}
		for lang, s := range v {
			dict[k][lang] = s
		}
	}
}

// SetLang 设置当前语言。无法识别时回退中文。
func SetLang(l string) {
	mu.Lock()
	defer mu.Unlock()
	switch strings.ToLower(strings.TrimSpace(l)) {
	case "en", "english", "en-us":
		cur = EN
	case "zh", "cn", "chinese", "zh-cn":
		cur = ZH
	default:
		cur = ZH
	}
}

// Current 返回当前语言。
func Current() Lang {
	mu.RLock()
	defer mu.RUnlock()
	return cur
}

// T 按当前语言取文案。未登记的 key 原样返回。
func T(key string) string {
	mu.RLock()
	defer mu.RUnlock()
	if m, ok := dict[key]; ok {
		if s, ok := m[cur]; ok {
			return s
		}
		// 缺当前语言时退回中文
		if s, ok := m[ZH]; ok {
			return s
		}
	}
	return key
}

// Tf 取文案并用 %s 等占位格式化（参数同 fmt.Sprintf）。
func Tf(key string, args ...any) string {
	return fmt.Sprintf(T(key), args...)
}

// LoadFromEnv 读取环境变量 HAPPY_LANG 初始化语言（供启动时调用）。
func LoadFromEnv() {
	if v := os.Getenv("HAPPY_LANG"); v != "" {
		SetLang(v)
	}
}
