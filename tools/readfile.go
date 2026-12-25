// Package tools implements the built-in agent tools.
//
// read_file 工具：默认读取完整文件，也支持按行区间和行号读取，
// 便于大文件调试时只把相关片段放进上下文。
package tools

import (
	"fmt"
	"os"
	"strings"

	"go.uber.org/zap"
)

type ReadFileTool struct{}

func (t ReadFileTool) Name() string {
	return "read_file"
}

func (t ReadFileTool) Description() string {
	return "Read file content. Use offset/limit for large files and line_numbers=true when you need stable line references."
}

func (t ReadFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"filename": map[string]any{
				"type":        "string",
				"description": "File name to read content from",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "1-based first line to read; default 1",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum lines to read; 0 reads through end of file",
			},
			"line_numbers": map[string]any{
				"type":        "boolean",
				"description": "Prefix each returned line with its original 1-based line number",
			},
		},
		"required": []string{"filename"},
	}
}

func (t ReadFileTool) Call(args map[string]any, ToolCtx *ToolContext) ToolResult {
	filename, ok := args["filename"].(string)
	if !ok || filename == "" {
		return ToolResult{Ok: false, Content: "Error: missing filename parameter or filename parameter is not a string", IsError: true}
	}
	offset := intArg(args, "offset", 1)
	limit := intArg(args, "limit", 0)
	if offset < 1 {
		return ToolResult{Ok: false, IsError: true, Content: "Error: offset must be >= 1"}
	}
	if limit < 0 {
		return ToolResult{Ok: false, IsError: true, Content: "Error: limit must be >= 0"}
	}
	lineNumbers, _ := args["line_numbers"].(bool)

	targetPath, err := resolveToolPath(ToolCtx, filename)
	if err != nil {
		return ToolResult{Ok: false, Content: fmt.Sprintf("Error: %v", err), IsError: true}
	}
	if ToolCtx.Logger != nil {
		ToolCtx.Logger.Info("Reading file", zap.String("session", ToolCtx.SessionID), zap.String("filename", filename), zap.String("workdir", targetPath))
	}
	content, err := os.ReadFile(targetPath)
	if err != nil {
		return ToolResult{Ok: false, Content: fmt.Sprintf("Error: %v", err), IsError: true}
	}

	// 无分段参数时保持原有完整读取行为，避免改变既有调用方结果。
	if offset == 1 && limit == 0 && !lineNumbers {
		return ToolResult{Ok: true, Content: string(content), IsError: false}
	}

	lines := strings.Split(string(content), "\n")
	if offset > len(lines) {
		return ToolResult{
			Ok: false, IsError: true,
			Content: fmt.Sprintf("Error: offset %d exceeds file line count %d", offset, len(lines)),
		}
	}
	start := offset - 1
	end := len(lines)
	if limit > 0 && start+limit < end {
		end = start + limit
	}
	selected := lines[start:end]
	if lineNumbers {
		numbered := make([]string, len(selected))
		for i, line := range selected {
			numbered[i] = fmt.Sprintf("%6d\t%s", start+i+1, line)
		}
		selected = numbered
	}
	return ToolResult{Ok: true, Content: strings.Join(selected, "\n"), IsError: false}
}
