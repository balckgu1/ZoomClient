//go:build !windows

// shell_pty_unix.go
//
// Unix PTY 会话：为交互式程序提供真实终端，同时沿用统一结束标记协议。
package tools

import (
	"context"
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
	cmd := exec.Command("bash", "--noprofile", "--norc")
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "PS1=", "PS2=", "PROMPT_COMMAND=", "TERM=dumb")

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("start pty shell: %w", err)
	}
	// 关闭回显，避免命令文本中的完成标记被回显后误判；raw 模式也避免
	// 终端对输出做额外换行转换。
	if _, err := term.MakeRaw(int(ptmx.Fd())); err != nil {
		_ = ptmx.Close()
		return nil, fmt.Errorf("configure pty: %w", err)
	}
	output := &streamBuffer{}
	session := &terminalSession{
		cmd: cmd, stdin: ptmx, output: output, done: make(chan struct{}),
	}
	session.closeFn = func() error {
		_ = ptmx.Close()
		return terminateCommand(cmd)
	}
	go func() { _, _ = io.Copy(output, ptmx) }()
	go func() {
		_ = cmd.Wait()
		close(session.done)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := session.Execute(ctx, "export PS1= PS2= PROMPT_COMMAND="); err != nil {
		_ = session.Close()
		return nil, fmt.Errorf("initialize pty shell: %w", err)
	}
	return session, nil
}
