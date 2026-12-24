//go:build !windows

// Package tools manages Unix process groups for persistent shell sessions.
//
// Unix 进程组管理：超时和后台 kill 需要覆盖 shell 的全部子进程。
package tools

import (
	"os"
	"os/exec"
	"syscall"
)

// prepareCommand 让 shell 成为独立进程组组长。
func prepareCommand(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// terminateCommand 杀整个进程组；进程已退出时返回 os.ErrProcessDone。
func terminateCommand(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return os.ErrProcessDone
	}
	return err
}
