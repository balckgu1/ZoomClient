// Package tools implements the built-in agent tools.
//
// 持久 shell 会话：通过随机结束标记判断命令完成并读取 exit code。
// 管道模式跨平台可用；PTY 模式由平台文件提供。
package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// persistentSession 是一个可连续执行命令的 shell。
type persistentSession interface {
	Execute(ctx context.Context, command string) (output string, exitCode int, err error)
	Close() error
}

// newPersistentSession 按平台和 tty 请求创建持久会话。
func newPersistentSession(workDir string, tty bool) (persistentSession, error) {
	if tty && runtime.GOOS != "windows" {
		return newPTYSession(workDir)
	}
	return newPipeSession(workDir)
}

// terminalSession 用统一的标记协议驱动管道或 PTY 终端。
type terminalSession struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.Writer
	output  *streamBuffer
	done    chan struct{}
	closeFn func() error
	windows bool
}

// newPipeSession 创建不分配 PTY 的持久 shell。
func newPipeSession(workDir string) (persistentSession, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(context.Background(), "cmd.exe", "/Q")
	} else {
		cmd = exec.CommandContext(context.Background(), "bash", "--noprofile", "--norc")
	}
	cmd.Dir = workDir
	HideConsole(cmd)
	prepareCommand(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	output := &streamBuffer{}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	session := &terminalSession{
		cmd: cmd, stdin: stdin, output: output, done: make(chan struct{}),
		windows: runtime.GOOS == "windows",
	}
	session.closeFn = func() error { return terminateCommand(cmd) }
	go func() {
		if _, copyErr := io.Copy(output, stdout); copyErr != nil {
			output.recordError(fmt.Errorf("copy shell stdout: %w", copyErr))
		}
	}()
	go func() {
		if _, copyErr := io.Copy(output, stderr); copyErr != nil {
			output.recordError(fmt.Errorf("copy shell stderr: %w", copyErr))
		}
	}()
	go func() {
		if waitErr := cmd.Wait(); waitErr != nil {
			output.recordError(fmt.Errorf("persistent shell exited: %w", waitErr))
		}
		close(session.done)
	}()
	return session, nil
}

// Execute 在持久 shell 中执行一条命令。
// 命令后追加随机标记，避免把用户输出误判为完成信号。
func (s *terminalSession) Execute(ctx context.Context, command string) (string, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	select {
	case <-s.done:
		return "", -1, errors.New("persistent shell has exited")
	default:
	}

	token := strings.ReplaceAll(uuid.NewString(), "-", "")
	marker := "__ZOOMCLIENT_" + token + "__:"
	payload := command + "\nprintf '\\n" + marker + "%d\\n' $?\n"
	if s.windows {
		payload = command + "\r\necho " + marker + "%errorlevel%\r\n"
	}

	s.output.Reset()
	if _, err := io.WriteString(s.stdin, payload); err != nil {
		return "", -1, fmt.Errorf("write to persistent shell: %w", err)
	}
	data, found := s.output.WaitFor(marker, s.done, ctx)
	if !found {
		if streamErr := s.output.Err(); streamErr != nil {
			return normalizeTerminalOutput(data), -1, streamErr
		}
		if ctx.Err() != nil {
			return normalizeTerminalOutput(data), -1, ctx.Err()
		}
		return normalizeTerminalOutput(data), -1, errors.New("persistent shell exited before command completion")
	}

	// PTY 首次执行时输入命令会被终端回显，标记可能出现两次；取最后一次
	// 才是 shell 真正执行 printf/echo 产生的完成标记。
	idx := strings.LastIndex(data, marker)
	if idx < 0 {
		return normalizeTerminalOutput(data), -1, errors.New("persistent shell completion marker not found")
	}
	output := normalizeTerminalOutput(data[:idx])
	remainder := data[idx+len(marker):]
	lineEnd := strings.IndexAny(remainder, "\r\n")
	if lineEnd >= 0 {
		remainder = remainder[:lineEnd]
	}
	exitCode, err := strconv.Atoi(strings.TrimSpace(remainder))
	if err != nil {
		return output, -1, fmt.Errorf("invalid persistent shell exit code %q", remainder)
	}
	return output, exitCode, nil
}

// Close 终止 shell 及其进程组。
func (s *terminalSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closeFn != nil {
		return s.closeFn()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		return s.cmd.Process.Kill()
	}
	return nil
}

func normalizeTerminalOutput(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// streamBuffer 累积 shell 输出并支持按标记等待。
type streamBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
	err error
}

func (b *streamBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *streamBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func (b *streamBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *streamBuffer) recordError(err error) {
	if err == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err == nil {
		b.err = err
	}
}

func (b *streamBuffer) Err() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}

// WaitFor 等待完成标记、shell 退出或 context 取消。
func (b *streamBuffer) WaitFor(marker string, done <-chan struct{}, ctx context.Context) (string, bool) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if strings.Contains(b.String(), marker) {
			return b.String(), true
		}
		select {
		case <-done:
			return b.String(), strings.Contains(b.String(), marker)
		case <-ctx.Done():
			return b.String(), false
		case <-ticker.C:
		}
	}
}
