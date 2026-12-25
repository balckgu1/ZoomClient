// Package compact estimates model context windows and detects overflow errors.
//
// 模型上下文窗口估算与 overflow 错误识别。
// CompactConfig.ContextLimit 使用字节估算，与现有 EstimateSize 口径一致。
package compact

import "strings"

// ContextLimitForModel 返回适合模型的自动压缩阈值。
// 采用 4 字符/token 的保守估算，并预留 30% 给系统提示、工具定义和本轮输出。
func ContextLimitForModel(model string) int {
	windowTokens := 128000
	lowered := strings.ToLower(model)
	switch {
	case strings.Contains(lowered, "gemini"):
		windowTokens = 1000000
	case strings.Contains(lowered, "claude"):
		windowTokens = 200000
	case strings.Contains(lowered, "gpt-4.1"):
		windowTokens = 1000000
	}
	return int(float64(windowTokens) * 4 * 0.7)
}

// ResolveContextLimit 优先使用显式配置，未配置时按模型窗口推导。
func ResolveContextLimit(configured int, model string) int {
	if configured > 0 {
		return configured
	}
	return ContextLimitForModel(model)
}

// IsContextOverflowError 识别各 OpenAI 兼容/模型后端的上下文超限错误。
func IsContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	patterns := []string{
		"context_length_exceeded",
		"context length",
		"context window",
		"maximum context",
		"too many tokens",
		"token limit",
		"reduce the length",
		"input is too long",
		"prompt is too long",
		"token count exceeds",
		"exceeds the maximum",
		"maximum number of tokens",
		"context overflow",
	}
	for _, pattern := range patterns {
		if strings.Contains(message, pattern) {
			return true
		}
	}
	return false
}
