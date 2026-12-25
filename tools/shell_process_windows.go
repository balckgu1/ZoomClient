//go:build windows

// Package tools manages Windows process trees for persistent shell sessions.
//
// Windows 进程树管理：taskkill /T 用于覆盖 shell 的子进程。
package tools

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const createNewProcessGroup = 0x00000200

// prepareCommand 创建独立进程组并保留 HideConsole 标志。
func prepareCommand(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNewProcessGroup
}

// terminateCommand 优先杀进程树，失败时退化为直接 Kill。
func terminateCommand(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil || cmd.ProcessState != nil {
		return os.ErrProcessDone
	}
	killer := exec.CommandContext(context.Background(), "taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
	HideConsole(killer)
	if err := killer.Run(); err != nil {
		if cmd.ProcessState != nil {
			return os.ErrProcessDone
		}
		if killErr := cmd.Process.Kill(); killErr != nil {
			if cmd.ProcessState != nil {
				return os.ErrProcessDone
			}
			return killErr
		}
	}
	return nil
}
