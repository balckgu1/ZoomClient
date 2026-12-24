// Package tools implements the built-in agent tools.
//
// run_bash 工具：同步命令、持久 shell、PTY 与后台进程的统一入口。
// 所有退出路径都保留 stdout/stderr 和 exit code，便于模型根据真实报错迭代。
package tools

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"go.uber.org/zap"
)

type RunBashTool struct{}

func isDangerousCommand(command string) bool {
	// 通用危险命令
	dangerous := []string{"shutdown", "reboot"}

	// 平台特定危险命令
	if runtime.GOOS == "windows" {
		dangerous = append(dangerous,
			"format ",    // 格式化磁盘
			"del /f",     // 强制删除
			"rmdir /s",   // 递归删除目录
			"diskpart",   // 磁盘分区工具
			"reg delete", // 删除注册表
		)
	} else {
		dangerous = append(dangerous,
			"rm -rf /", // 递归强制删除根目录
			"sudo",     // 提权
			"> /dev/",  // 写入块设备
			"mkfs.",    // 格式化文件系统
		)
	}

	lowered := strings.ToLower(command)
	for _, d := range dangerous {
		if strings.Contains(lowered, d) {
			return true
		}
	}
	return false
}

func (t RunBashTool) Name() string {
	return "run_bash"
}

func (t RunBashTool) Description() string {
	if runtime.GOOS == "windows" {
		return "Execute a command via cmd.exe. Supports timeout_sec, persistent session_id, and background processes. "
	}
	return "Execute a command via bash. Supports timeout_sec, persistent session_id, optional PTY, and background processes. "
}

func (t RunBashTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "Command to execute",
			},
			"timeout_sec": map[string]any{
				"type":        "integer",
				"description": "Timeout for this command in seconds; 0 uses the configured default",
			},
			"session_id": map[string]any{
				"type":        "string",
				"description": "Optional persistent shell ID; cwd, environment variables, and shell state survive across calls",
			},
			"tty": map[string]any{
				"type":        "boolean",
				"description": "Allocate a PTY for the persistent session on Linux; requires session_id",
			},
			"background": map[string]any{
				"type":        "boolean",
				"description": "Start a detached background process and return its ID; inspect with process_output and stop with process_kill",
			},
		},
		"required": []string{"command"},
	}
}

// resolveShellWithContext 根据当前操作系统构建合适的 shell 执行命令。
// Windows：chcp 65001 将控制台代码页切换为 UTF-8，避免中文 GBK 乱码。
// Linux/macOS：直接使用 bash -c。
func resolveShellWithContext(ctx context.Context, command string) *exec.Cmd {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", "chcp 65001 >nul 2>&1 && "+command)
	} else {
		cmd = exec.CommandContext(ctx, "bash", "-c", command)
	}
	HideConsole(cmd)
	return cmd
}

func (t RunBashTool) Call(args map[string]any, toolCtx *ToolContext) ToolResult {
	command, ok := args["command"].(string)
	if command == "" || !ok {
		return ToolResult{Ok: false, Content: "Error: command parameter is missing or not a string", IsError: true}
	}
	if !toolCtx.DisableDangerousCheck && isDangerousCommand(command) {
		return ToolResult{Ok: false, Content: "Error: dangerous command detected", IsError: true}
	}

	sessionID, _ := args["session_id"].(string)
	sessionID = strings.TrimSpace(sessionID)
	tty, _ := args["tty"].(bool)
	background, _ := args["background"].(bool)
	if tty && sessionID == "" {
		return ToolResult{Ok: false, IsError: true, Content: "Error: tty=true requires session_id"}
	}
	if background && sessionID != "" {
		return ToolResult{Ok: false, IsError: true, Content: "Error: background and session_id cannot be used together"}
	}

	timeout := toolCtx.DefaultBashTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	timeoutSec := intArg(args, "timeout_sec", 0)
	if timeoutSec < 0 {
		return ToolResult{Ok: false, IsError: true, Content: "Error: timeout_sec must be non-negative"}
	}
	if timeoutSec > 0 {
		timeout = time.Duration(timeoutSec) * time.Second
	}

	execCtx := context.Background()
	if toolCtx.Ctx != nil {
		execCtx = toolCtx.Ctx
	}
	execCtx, cancel := context.WithTimeout(execCtx, timeout)
	defer cancel()

	if toolCtx.Logger != nil {
		toolCtx.Logger.Info("Executing command",
			zap.String("session", toolCtx.SessionID),
			zap.String("workdir", toolCtx.WorkPath),
			zap.String("command", command),
			zap.String("session_id", sessionID),
			zap.Bool("background", background),
			zap.Duration("timeout", timeout))
	}
	result := shellManagerFor(toolCtx).Run(execCtx, ShellRequest{
		Command: command, SessionID: sessionID, TTY: tty, Background: background,
	})
	return formatShellResult(result)
}
