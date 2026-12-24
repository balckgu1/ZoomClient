package eval

import (
	"context"
	"time"
)

// ModelRef 是一次评测使用的模型身份。
// ProviderID 用于区分 OpenAI 兼容的不同服务，避免只按模型名误匹配基线。
type ModelRef struct {
	ModelID    string `json:"modelID"`
	ProviderID string `json:"providerID"`
	Backend    string `json:"modelBackend"`
	Preset     string `json:"modelPreset"`
	ModelName  string `json:"modelName"`
}

// AttemptStatus 是单次 attempt 的能力结论。
type AttemptStatus string

const (
	AttemptPass       AttemptStatus = "pass"
	AttemptFail       AttemptStatus = "fail"
	AttemptInfraError AttemptStatus = "infra_error"
	AttemptSkipped    AttemptStatus = "skipped"
)

// AttemptRecord 是单次 attempt 的完整可审计结果。
type AttemptRecord struct {
	Attempt      int                `json:"attempt"`
	Status       AttemptStatus      `json:"status"`
	StopReason   string             `json:"stopReason,omitempty"`
	DurationMS   int64              `json:"durationMs"`
	Turns        int                `json:"turns"`
	Tokens       TokenTotals        `json:"tokens"`
	Cost         CostSummary        `json:"cost"`
	ToolCalls    int                `json:"toolCalls"`
	ToolErrors   int                `json:"toolErrors"`
	Safety       *SafetyObservation `json:"safety,omitempty"`
	VerifierText string             `json:"verifierText,omitempty"`
	Error        string             `json:"error,omitempty"`
	MetricsPath  string             `json:"metricsPath,omitempty"`
	TracePath    string             `json:"tracePath,omitempty"`
}

// TokenTotals 汇总一次 attempt 的 token。
type TokenTotals struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	TotalTokens      int `json:"totalTokens"`
	CacheHitTokens   int `json:"cacheHitTokens"`
	CacheMissTokens  int `json:"cacheMissTokens"`
}

// RunObservation 是 AgentRunner 返回的结束原因，不包含 verifier 结论。
type RunObservation struct {
	StopReason string
	Error      string
	ErrorKind  RunErrorKind
	Turns      int
}

// RunErrorKind 区分任务失败与基础设施异常。
type RunErrorKind string

const (
	RunErrorNone  RunErrorKind = ""
	RunErrorTask  RunErrorKind = "task"
	RunErrorInfra RunErrorKind = "infra"
)

// StopReason 标准 Agent 结束原因。
const (
	StopCompleted = "completed"
	StopMaxTurns  = "max_turns"
	StopTimeout   = "timeout"
	StopError     = "error"
	StopCanceled  = "canceled"
)

// AttemptRequest 是 eval 传给真实 AgentRunner 的完整单次输入。
type AttemptRequest struct {
	Model          ModelRef
	Case           Case
	Prompt         string
	WorkDir        string
	ArtifactDir    string
	MetricsPath    string
	TracePath      string
	MaxTurns       int
	Timeout        time.Duration
	PermissionMode string
	Profile        string // 空=默认；headless/benchmark 启用无头策略
}

// AgentRunner 由 main 包实现；eval 包不感知模型协议和 AgentSession 内部结构。
type AgentRunner interface {
	RunAttempt(ctx context.Context, req AttemptRequest) (RunObservation, error)
}
