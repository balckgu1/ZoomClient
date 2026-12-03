//go:build !windows

// exec_other.go
//
// 非 Windows 平台没有控制台窗口问题，HideConsole 为 no-op。
package tools

import "os/exec"

// HideConsole 非 Windows 平台无需处理，保留空实现统一调用点。
func HideConsole(cmd *exec.Cmd) {}
