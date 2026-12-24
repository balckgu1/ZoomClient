// Package tools implements the built-in agent tools.
//
// submit 工具：headless 模式下由模型显式声明任务完成，并记录验证证据。
package tools

import (
	"strings"
	"sync"
)

// SubmissionState 记录一次 submit 调用，供 Agent Loop 判断是否可以结束。
type SubmissionState struct {
	mu           sync.RWMutex
	submitted    bool
	Summary      string
	Verification string
}

// Record 保存完成声明。
func (s *SubmissionState) Record(summary, verification string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submitted = true
	s.Summary = summary
	s.Verification = verification
}

// IsSubmitted 报告模型是否已显式提交。
func (s *SubmissionState) IsSubmitted() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.submitted
}

// SubmitTool 显式结束 headless 任务。
type SubmitTool struct{}

func (t SubmitTool) Name() string { return "submit" }

func (t SubmitTool) Description() string {
	return "Submit the completed task and stop the agent loop. Call only after running the strongest available verification. " +
		"Include what changed and the exact checks you ran; if anything remains unverified, state it explicitly."
}

func (t SubmitTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"summary": map[string]any{
				"type": "string", "description": "Concise summary of the completed work",
			},
			"verification": map[string]any{
				"type": "string", "description": "Commands/checks run and their observed results",
			},
		},
		"required": []string{"summary", "verification"},
	}
}

func (t SubmitTool) Call(args map[string]any, toolCtx *ToolContext) ToolResult {
	if toolCtx.Submission == nil {
		return ToolResult{Ok: false, IsError: true, Content: "Error: submit is not available in this session"}
	}
	summary, _ := args["summary"].(string)
	verification, _ := args["verification"].(string)
	if strings.TrimSpace(summary) == "" || strings.TrimSpace(verification) == "" {
		return ToolResult{Ok: false, IsError: true, Content: "Error: summary and verification are required"}
	}
	toolCtx.Submission.Record(strings.TrimSpace(summary), strings.TrimSpace(verification))
	return ToolResult{Ok: true, Content: "Submission recorded; the agent loop will stop."}
}
