//go:build windows

// exec_windows.go
//
// Windows 下隐藏子进程控制台窗口：GUI（windowsgui）程序启动控制台子进程时，
// 系统会为其新建一个控制台窗口，表现为界面上"闪一下 cmd 框"。
package tools

import (
	"os/exec"
	"syscall"
)

// createNoWindow 对应 Win32 CREATE_NO_WINDOW 标志：不为控制台子进程创建窗口。
const createNoWindow = 0x08000000

// HideConsole 设置子进程属性，使其启动时不弹出控制台窗口。
// 适用于 git、cmd /C 等短生命周期命令，输出仍可通过管道正常捕获。
func HideConsole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}
