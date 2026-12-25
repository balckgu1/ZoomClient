//go:build !windows

// Package tools manages Unix PTY sessions for persistent shell commands.
//
// Unix PTY 会话：为交互式程序提供真实终端，同时沿用统一结束标记协议。
package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// newPTYSession 启动 bash 并关闭终端回显，避免把输入命令误当命令输出。
func newPTYSession(workDir string) (persistentSession, error) {
	cmd := exec.CommandContext(context.Background(), "bash", "--noprofile", "--norc")
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "PS1=", "PS2=", "PROMPT_COMMAND=", "TERM=dumb")

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("start pty shell: %w", err)
	}
	// 关闭回显，避免命令文本中的完成标记被回显后误判；raw 模式也避免
	// 终端对输出做额外换行转换。
	if _, err := term.MakeRaw(int(ptmx.Fd())); err != nil {
		if closeErr := ptmx.Close(); closeErr != nil {
			return nil, errors.Join(
				fmt.Errorf("configure pty: %w", err),
				fmt.Errorf("close pty: %w", closeErr),
			)
		}
		return nil, fmt.Errorf("configure pty: %w", err)
	}
	output := &streamBuffer{}
	session := &terminalSession{
		cmd: cmd, stdin: ptmx, output: output, done: make(chan struct{}),
	}
	session.closeFn = func() error {
		var closeErrors []error
		if closeErr := ptmx.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			closeErrors = append(closeErrors, fmt.Errorf("close pty: %w", closeErr))
		}
		if terminateErr := terminateCommand(cmd); terminateErr != nil && !errors.Is(terminateErr, os.ErrProcessDone) {
			closeErrors = append(closeErrors, fmt.Errorf("terminate pty shell: %w", terminateErr))
		}
		return errors.Join(closeErrors...)
	}
	go func() {
		if _, copyErr := io.Copy(output, ptmx); copyErr != nil {
			output.recordError(fmt.Errorf("copy pty output: %w", copyErr))
		}
	}()
	go func() {
		if waitErr := cmd.Wait(); waitErr != nil {
			output.recordError(fmt.Errorf("pty shell exited: %w", waitErr))
		}
		close(session.done)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := session.Execute(ctx, "export PS1= PS2= PROMPT_COMMAND="); err != nil {
		if closeErr := session.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrProcessDone) {
			return nil, errors.Join(
				fmt.Errorf("initialize pty shell: %w", err),
				fmt.Errorf("close pty shell: %w", closeErr),
			)
		}
		return nil, fmt.Errorf("initialize pty shell: %w", err)
	}
	return session, nil
}
