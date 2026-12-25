//go:build windows

// Package tools manages persistent shell sessions on Windows.
//
// Windows 当前使用持久管道；不引入 ConPTY 依赖。
package tools

// newPTYSession 保留统一入口，实际由 newPersistentSession 在 Windows 选择管道。
func newPTYSession(workDir string) (persistentSession, error) {
	return newPipeSession(workDir)
}
