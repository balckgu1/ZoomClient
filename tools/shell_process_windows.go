//go:build windows

// shell_process_windows.go
//
// Windows 进程树管理：taskkill /T 用于覆盖 shell 的子进程。
package tools

import (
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
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	killer := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
	HideConsole(killer)
	if err := killer.Run(); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}
