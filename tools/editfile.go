// Package tools implements the built-in agent tools.
//
// edit_file 工具：兼容整文件覆盖，并支持 old_string/new_string 局部替换。
// 局部替换默认要求唯一匹配，避免模型误改多个位置。
package tools

import (
	"fmt"
	"os"
	"strings"

	"go.uber.org/zap"
)

type EditFileTool struct{}

func (t EditFileTool) Name() string {
	return "edit_file"
}

func (t EditFileTool) Description() string {
	return "Edit an existing file. Provide content to replace the whole file, or old_string + new_string for a targeted patch. " +
		"Targeted replacement must match exactly once unless replace_all=true."
}

func (t EditFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"filename": map[string]any{
				"type":        "string",
				"description": "File name to edit",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "Whole-file replacement content; do not combine with old_string",
			},
			"old_string": map[string]any{
				"type":        "string",
				"description": "Exact text to replace; include enough context to make it unique",
			},
			"new_string": map[string]any{
				"type":        "string",
				"description": "Replacement text; may be empty to delete old_string",
			},
			"replace_all": map[string]any{
				"type":        "boolean",
				"description": "Replace every occurrence instead of requiring a unique match",
			},
		},
		"required": []string{"filename"},
	}
}

func (t EditFileTool) Call(args map[string]any, ToolCtx *ToolContext) ToolResult {
	filename, ok := args["filename"].(string)
	if filename == "" || !ok {
		return ToolResult{Ok: false, Content: "Error: missing filename parameter or filename parameter is not a string", IsError: true}
	}

	rawOld, patchMode := args["old_string"]
	oldString, oldIsString := rawOld.(string)
	if patchMode && (!oldIsString || oldString == "") {
		return ToolResult{Ok: false, IsError: true, Content: "Error: old_string must be a non-empty string"}
	}
	newString, newIsString := args["new_string"].(string)
	if patchMode && !newIsString {
		return ToolResult{Ok: false, IsError: true, Content: "Error: new_string is required with old_string"}
	}
	content, contentIsString := args["content"].(string)
	if patchMode && contentIsString {
		return ToolResult{Ok: false, IsError: true, Content: "Error: content and old_string cannot be used together"}
	}
	if !patchMode && (!contentIsString || content == "") {
		return ToolResult{Ok: false, Content: "Error: missing content parameter or content parameter is not a string", IsError: true}
	}
	replaceAll, _ := args["replace_all"].(bool)

	targetPath, err := resolveToolPath(ToolCtx, filename)
	if err != nil {
		return ToolResult{Ok: false, Content: "Error: " + err.Error(), IsError: true}
	}
	if ToolCtx.Logger != nil {
		ToolCtx.Logger.Info("Editing file", zap.String("session", ToolCtx.SessionID), zap.String("filename", filename), zap.String("workdir", targetPath))
	}
	original, err := os.ReadFile(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ToolResult{
				Ok: false, IsError: true,
				Content: fmt.Sprintf("Error: file '%s' does not exist", filename),
			}
		}
		return ToolResult{Ok: false, Content: fmt.Sprintf("Error: %v", err), IsError: true}
	}

	updated := content
	replacements := 0
	if patchMode {
		replacements = strings.Count(string(original), oldString)
		if replacements == 0 {
			return ToolResult{Ok: false, IsError: true, Content: "Error: old_string not found in file"}
		}
		if replacements > 1 && !replaceAll {
			return ToolResult{
				Ok: false, IsError: true,
				Content: fmt.Sprintf("Error: old_string occurs %d times; add more context or set replace_all=true", replacements),
			}
		}
		if replaceAll {
			updated = strings.ReplaceAll(string(original), oldString, newString)
		} else {
			updated = strings.Replace(string(original), oldString, newString, 1)
		}
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		return ToolResult{Ok: false, Content: fmt.Sprintf("Error: %v", err), IsError: true}
	}
	if err := os.WriteFile(targetPath, []byte(updated), info.Mode().Perm()); err != nil {
		return ToolResult{Ok: false, Content: fmt.Sprintf("Error: %v", err), IsError: true}
	}
	if patchMode {
		return ToolResult{
			Ok: true, IsError: false,
			Content: fmt.Sprintf("Success: replaced %d occurrence(s) in %s, wrote %d bytes", replacements, targetPath, len(updated)),
		}
	}
	return ToolResult{
		Ok: true, IsError: false,
		Content: fmt.Sprintf("Success: wrote %d bytes to file %s", len(updated), targetPath),
	}
}
