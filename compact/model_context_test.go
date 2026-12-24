package compact

import (
	"errors"
	"testing"
)

// TestContextLimitForModel 验证常见模型的保守上下文预算。
func TestContextLimitForModel(t *testing.T) {
	tests := []struct {
		model string
		want  int
	}{
		{"deepseek-chat", 358400},
		{"claude-sonnet-4", 560000},
		{"gemini-2.5-pro", 2800000},
		{"gpt-4.1", 2800000},
		{"unknown-model", 358400},
	}
	for _, tt := range tests {
		if got := ContextLimitForModel(tt.model); got != tt.want {
			t.Errorf("ContextLimitForModel(%q) = %d, want %d", tt.model, got, tt.want)
		}
	}
}

// TestResolveContextLimit 验证显式配置优先于模型推导。
func TestResolveContextLimit(t *testing.T) {
	if got := ResolveContextLimit(1234, "deepseek-chat"); got != 1234 {
		t.Fatalf("configured limit should win, got %d", got)
	}
	if got := ResolveContextLimit(0, "deepseek-chat"); got != 358400 {
		t.Fatalf("model limit = %d", got)
	}
}

// TestIsContextOverflowError 验证主流后端的 overflow 文案。
func TestIsContextOverflowError(t *testing.T) {
	for _, msg := range []string{
		"maximum context length is 128000 tokens",
		"context_length_exceeded",
		"Please reduce the length of the messages",
		"input is too long",
	} {
		if !IsContextOverflowError(errors.New(msg)) {
			t.Errorf("expected overflow for %q", msg)
		}
	}
	if IsContextOverflowError(errors.New("invalid api key")) {
		t.Fatal("non-overflow error misclassified")
	}
	if IsContextOverflowError(nil) {
		t.Fatal("nil error misclassified")
	}
}
