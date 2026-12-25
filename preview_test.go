// preview_test.go
//
// formatArgsPreview 的码点安全截断回归测试：
// 旧实现按字节切 120，会把中文等多字节字符切成乱码；现按码点截断。
package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestFormatArgsPreviewRuneSafe 超长中文参数截断后仍是合法 UTF-8，且长度为 120 码点 + 省略号。
func TestFormatArgsPreviewRuneSafe(t *testing.T) {
	args := map[string]interface{}{"content": strings.Repeat("中", 200)}
	s := formatArgsPreview(args)
	if !utf8.ValidString(s) {
		t.Fatal("预览含非法 UTF-8（多字节字符被切半）")
	}
	r := []rune(s)
	if len(r) != 121 {
		t.Fatalf("期望 120 码点 + 省略号，实际 %d", len(r))
	}
	if r[120] != '…' {
		t.Fatalf("末位应为省略号，实际 %q", r[120])
	}
}

// TestFormatArgsPreviewShort 空参数返回空串；短参数完整保留。
func TestFormatArgsPreviewShort(t *testing.T) {
	if got := formatArgsPreview(map[string]interface{}{}); got != "" {
		t.Fatalf("空参数应为空串，实际 %q", got)
	}
	if got := formatArgsPreview(map[string]interface{}{"filename": "a"}); got != `{"filename":"a"}` {
		t.Fatalf("短参数应完整保留，实际 %q", got)
	}
}
