package prompt

import (
	"strings"
	"testing"
)

// TestProfileHeadlessPrompt 验证 headless 移除人工确认并引导 submit。
func TestProfileHeadlessPrompt(t *testing.T) {
	builder := NewSystemPromptBuilder(nil, "", "m", "/app")
	builder.SetProfile(ProfileHeadless)
	text := builder.Build()

	for _, want := range []string{"no interactive user", "call submit", "timeout_sec", "session_id"} {
		if !strings.Contains(text, want) {
			t.Fatalf("headless prompt missing %q", want)
		}
	}
	for _, unwanted := range []string{"ask_user_question", "need explicit user confirmation"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("headless prompt should not contain %q", unwanted)
		}
	}
}

// TestProfileBenchmarkPrompt 验证 benchmark 放开全盘路径并保留防作弊约束。
func TestProfileBenchmarkPrompt(t *testing.T) {
	builder := NewSystemPromptBuilder(nil, "", "m", "/app")
	builder.SetProfile(ProfileBenchmark)
	text := builder.Build()

	for _, want := range []string{"full read/write access", "background=true", "hidden tests", "submit"} {
		if !strings.Contains(text, want) {
			t.Fatalf("benchmark prompt missing %q", want)
		}
	}
}

// TestDefaultProfileKeepsInteractiveGuidance 验证默认 profile 未被改变。
func TestDefaultProfileKeepsInteractiveGuidance(t *testing.T) {
	builder := NewSystemPromptBuilder(nil, "", "m", "/app")
	if text := builder.Build(); !strings.Contains(text, "ask_user_question") {
		t.Fatal("default prompt should keep ask_user_question guidance")
	}
}
