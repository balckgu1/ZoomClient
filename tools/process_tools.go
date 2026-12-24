// Package tools implements the built-in agent tools.
//
// 后台进程查询与终止工具，配合 run_bash(background=true) 使用。
package tools

import (
	"fmt"
	"time"
)

// ProcessOutputTool 读取后台进程输出，可选等待其结束。
type ProcessOutputTool struct{}

func (t ProcessOutputTool) Name() string { return "process_output" }

func (t ProcessOutputTool) Description() string {
	return "Read output from a background process started by run_bash. " +
		"Use wait_sec to wait for completion, or call repeatedly to poll a long-running service."
}

func (t ProcessOutputTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{
				"type": "string", "description": "Process ID returned by run_bash(background=true)",
			},
			"wait_sec": map[string]any{
				"type": "integer", "description": "Maximum seconds to wait for completion; 0 returns immediately",
			},
		},
		"required": []string{"id"},
	}
}

func (t ProcessOutputTool) Call(args map[string]any, toolCtx *ToolContext) ToolResult {
	id, ok := args["id"].(string)
	if !ok || id == "" {
		return ToolResult{Ok: false, IsError: true, Content: "Error: missing id parameter"}
	}
	wait := time.Duration(intArg(args, "wait_sec", 0)) * time.Second
	result, found := shellManagerFor(toolCtx).ProcessOutput(id, wait)
	if !found {
		return ToolResult{Ok: false, IsError: true, Content: fmt.Sprintf("Error: unknown process id %q", id)}
	}
	content := result.Output
	if result.Running {
		content = joinOutput(content, "[running=true]")
		return ToolResult{Ok: true, Content: content}
	}
	content = joinOutput(content, fmt.Sprintf("[running=false]\n[exit_code=%d]", result.ExitCode))
	isError := result.ExitCode != 0
	return ToolResult{Ok: !isError, IsError: isError, Content: content}
}

// ProcessKillTool 终止后台进程及其子进程。
type ProcessKillTool struct{}

func (t ProcessKillTool) Name() string { return "process_kill" }

func (t ProcessKillTool) Description() string {
	return "Kill a background process and its children using the ID returned by run_bash(background=true)."
}

func (t ProcessKillTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{
				"type": "string", "description": "Process ID returned by run_bash(background=true)",
			},
		},
		"required": []string{"id"},
	}
}

func (t ProcessKillTool) Call(args map[string]any, toolCtx *ToolContext) ToolResult {
	id, ok := args["id"].(string)
	if !ok || id == "" {
		return ToolResult{Ok: false, IsError: true, Content: "Error: missing id parameter"}
	}
	result, found := shellManagerFor(toolCtx).KillProcess(id)
	if !found {
		return ToolResult{Ok: false, IsError: true, Content: fmt.Sprintf("Error: unknown process id %q", id)}
	}
	if result.Running {
		return ToolResult{Ok: false, IsError: true, Content: "Error: process is still running after kill request\n" + result.Output}
	}
	content := joinOutput(result.Output, fmt.Sprintf("[killed=true]\n[exit_code=%d]", result.ExitCode))
	return ToolResult{Ok: true, Content: content}
}

// intArg 兼容 JSON 反序列化产生的 float64 与直接调用使用的 int。
func intArg(args map[string]any, key string, fallback int) int {
	switch value := args[key].(type) {
	case int:
		return value
	case int32:
		return int(value)
	case int64:
		return int(value)
	case float64:
		return int(value)
	case float32:
		return int(value)
	default:
		return fallback
	}
}
