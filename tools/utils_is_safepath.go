package tools

import (
	"fmt"
	"path/filepath"
	"strings"
)

// resolveToolPath 按 ToolContext 的安全策略解析路径。
// 默认仍限制在 workdir；显式 benchmark 模式允许访问容器内完整文件系统。
func resolveToolPath(toolCtx *ToolContext, filename string) (string, error) {
	if toolCtx == nil {
		return "", fmt.Errorf("tool context is nil")
	}
	if toolCtx.AllowGlobalPaths {
		if filepath.IsAbs(filename) {
			return filepath.Clean(filename), nil
		}
		target, err := filepath.Abs(filepath.Join(toolCtx.WorkPath, filename))
		if err != nil {
			return "", fmt.Errorf("failed to resolve path: %v", err)
		}
		return target, nil
	}
	return isSafePath(toolCtx.WorkPath, filename)
}

// isSafePath 验证 filename 解析后的绝对路径是否在 workpath 工作区目录内。
// 返回规范化后的绝对路径
func isSafePath(workpath string, filename string) (string, error) {
	// 规范化工作目录为绝对路径
	cleanWorkpath, err := filepath.Abs(filepath.Clean(workpath))
	if err != nil {
		return "", fmt.Errorf("failed to resolve work directory: %v", err)
	}

	// 将 filename 解析为绝对路径
	var targetPath string
	if filepath.IsAbs(filename) {
		targetPath = filepath.Clean(filename)
	} else {
		targetPath = filepath.Clean(filepath.Join(cleanWorkpath, filename))
	}

	// 检查目标路径是否在工作区内
	if targetPath != cleanWorkpath && !strings.HasPrefix(targetPath, cleanWorkpath+string(filepath.Separator)) {
		return "", fmt.Errorf("path escape: %q is not within the work directory %q", targetPath, cleanWorkpath)
	}

	return targetPath, nil
}
