package skills

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSkillNameLen = 64

// validateSkillNameSpec 按 Agent Skills 开放标准校验 name 字段。
//
// 规范要求：1–64 字符，仅小写字母/数字/连字符（a-z 0-9 -），首尾不得为连字符，且不得出现连续连字符。
func validateSkillNameSpec(name string) error {
	if name == "" {
		return fmt.Errorf("name 为空")
	}
	if n := utf8.RuneCountInString(name); n > maxSkillNameLen {
		return fmt.Errorf("name 超长（%d > %d）", n, maxSkillNameLen)
	}
	if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		return fmt.Errorf("name 首尾不能是连字符")
	}
	if strings.Contains(name, "--") {
		return fmt.Errorf("name 不能含连续连字符 \"--\"")
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-':
		default:
			return fmt.Errorf("name 含非规范字符 %q（规范仅允许小写字母/数字/连字符）", r)
		}
	}
	return nil
}

// validateSkillName 校验 skill 的name 是否可以安全地进入 system prompt 目录段。
func validateSkillName(name string) error {
	if name == "" {
		return fmt.Errorf("名称为空")
	}
	if !utf8.ValidString(name) {
		return fmt.Errorf("名称不是合法 UTF-8")
	}
	if n := utf8.RuneCountInString(name); n > maxSkillNameLen {
		return fmt.Errorf("名称超长（%d > %d）", n, maxSkillNameLen)
	}

	for i, r := range name {
		// 首字符额外限制：不允许列表符号/隐藏前缀
		if i == 0 && (r == '.' || r == '-' || r == '_') {
			return fmt.Errorf("名称不能以 %q 开头", r)
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		switch r {
		case '.', '_', '-':
			continue
		}
		return fmt.Errorf("名称含非法字符 %q（仅允许字母/数字/. _ -）", r)
	}
	return nil
}

// sanitizeNameForPrompt 输出期兜底净化：
// 把任何不属于「字母/数字/. _ -」的字符替换为 '_'，并按 maxSkillNameLen 截断。
// 这是第二道防线——即便某个 skill 绕过了 validateSkillName 进入注册表，
// 拼进 system prompt 的名称也不可能带换行或冒号去伪造目录条目。
func sanitizeNameForPrompt(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
			continue
		}
		b.WriteRune('_')
	}
	out := b.String()
	if r := []rune(out); len(r) > maxSkillNameLen {
		out = string(r[:maxSkillNameLen])
	}
	if out == "" {
		out = "unnamed"
	}
	return out
}
