package eval

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// CallUsage 是一次 LLM 调用的归一化用量。
type CallUsage struct {
	PromptTokens          int `json:"promptTokens"`
	CompletionTokens      int `json:"completionTokens"`
	TotalTokens           int `json:"totalTokens"`
	PromptCacheHitTokens  int `json:"promptCacheHitTokens"`
	PromptCacheMissTokens int `json:"promptCacheMissTokens"`
	HasUsage              bool
}

// MetricsSummary 是 attempt 指标 JSONL 的只读归约。
type MetricsSummary struct {
	LLMCalls   int
	ToolCalls  int
	ToolErrors int
	Turns      int
	LatencyMS  int64
	Calls      []CallUsage
}

type metricsLine struct {
	Event  string         `json:"event"`
	Fields map[string]any `json:"fields"`
}

// SummarizeMetrics 读取一次 attempt 的 metrics.jsonl。
// 文件不存在视为指标缺失；调用方应将其记录为基础设施错误。
func SummarizeMetrics(path string) (summary MetricsSummary, retErr error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return MetricsSummary{}, fmt.Errorf("metrics file not found: %s", path)
		}
		return MetricsSummary{}, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close metrics file: %w", closeErr)
		}
	}()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var raw metricsLine
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			return MetricsSummary{}, fmt.Errorf("parse metrics line: %w", err)
		}
		switch raw.Event {
		case "llm_call":
			summary.LLMCalls++
			summary.Calls = append(summary.Calls, parseUsage(raw.Fields["usage"]))
			summary.LatencyMS += intField(raw.Fields, "latency_ms")
		case "tool_call":
			summary.ToolCalls++
			if value, ok := raw.Fields["is_error"].(bool); ok && value {
				summary.ToolErrors++
			}
		case "session_end":
			summary.Turns = int(intField(raw.Fields, "total_turns"))
		}
	}
	if err := scanner.Err(); err != nil {
		return MetricsSummary{}, err
	}
	return summary, nil
}

// parseUsage 把 metrics JSON 中的 usage 对象转换为归一化结构。
// 输入 JSON 数字为 float64，因此逐字段转换并判空。
func parseUsage(raw any) CallUsage {
	m, ok := raw.(map[string]any)
	if !ok {
		return CallUsage{}
	}
	// usage 字段存在即表示后端显式返回了用量；零值也是有效数据。
	usage := CallUsage{
		PromptTokens:          int(numberField(m, "prompt_tokens")),
		CompletionTokens:      int(numberField(m, "completion_tokens")),
		TotalTokens:           int(numberField(m, "total_tokens")),
		PromptCacheHitTokens:  int(numberField(m, "prompt_cache_hit_tokens")),
		PromptCacheMissTokens: int(numberField(m, "prompt_cache_miss_tokens")),
		HasUsage:              true,
	}
	return usage
}

// intField 读取 JSON 数字或整数型字段。
func intField(fields map[string]any, key string) int64 {
	if fields == nil {
		return 0
	}
	return numberField(fields, key)
}

// numberField 将 json.Number、float64、int 等值统一为 int64。
func numberField(fields map[string]any, key string) int64 {
	value, ok := fields[key]
	if !ok {
		return 0
	}
	switch v := value.(type) {
	case float64:
		return int64(v)
	case float32:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case json.Number:
		n, err := v.Int64()
		if err == nil {
			return n
		}
		return 0
	default:
		return 0
	}
}
