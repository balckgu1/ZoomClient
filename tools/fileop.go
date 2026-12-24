// tools/fileop.go
//
// 写文件类工具调用的结构化文件摘要提取。
// SSE 的 tool_call 事件只携带截断后的参数预览（formatArgsPreview），前端无法从中
// 可靠解析 JSON；因此在发射事件时就从完整参数提取 path/lines，随事件附带下发，
// 供前端"回合文件变更卡"实时渲染（口径与前端 lib/changes.ts 的 extractFileOp 一致）。
package tools

import "strings"

// FileOp 单个写文件类调用的摘要：目标路径与写入内容行数。
type FileOp struct {
	Path  string `json:"path"`
	Lines int    `json:"lines"`
}

// ExtractFileOp 从 write_file / edit_file 的完整参数中提取文件摘要。
// 其它工具、缺少路径或路径类型不符时返回 nil（宁缺毋错，不计入变更汇总）。
// 行数为整文件写入语义：去掉一个尾换行后按 \n 计数；无 content 参数时为 0。
func ExtractFileOp(name string, args map[string]interface{}) *FileOp {
	if name != "write_file" && name != "edit_file" {
		return nil
	}
	var path string
	for _, key := range []string{"filename", "path", "file"} {
		if s, ok := args[key].(string); ok && s != "" {
			path = s
			break
		}
	}
	if path == "" {
		return nil
	}
	lines := 0
	if content, ok := args["content"].(string); ok && content != "" {
		lines = strings.Count(strings.TrimSuffix(content, "\n"), "\n") + 1
	}
	return &FileOp{Path: path, Lines: lines}
}
