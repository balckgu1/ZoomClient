// Package tools implements the built-in agent tools.
//
// ShellManager 统一管理同步命令、持久 shell 会话与后台进程。
// 它把进程生命周期收敛到 ToolContext，避免工具调用结束后遗留子进程。
package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ShellRequest 描述一次 shell 调用。
type ShellRequest struct {
	Command    string
	SessionID  string // 非空时复用持久 shell
	TTY        bool   // Linux 下为持久会话分配 PTY
	Background bool   // true 时立即返回后台进程 ID
}

// ShellResult 是一次命令或一次后台进程快照。
type ShellResult struct {
	Output    string
	ExitCode  int
	TimedOut  bool
	ProcessID string
	Running   bool
}

// ShellManager 持有持久会话和后台进程。
type ShellManager struct {
	mu        sync.Mutex
	workDir   string
	sessions  map[string]*managedSession
	processes map[string]*BackgroundProcess
	closed    bool
}

type managedSession struct {
	session persistentSession
	tty     bool
}

// NewShellManager 为指定工作目录创建执行器。
func NewShellManager(workDir string) *ShellManager {
	return &ShellManager{
		workDir:   workDir,
		sessions:  make(map[string]*managedSession),
		processes: make(map[string]*BackgroundProcess),
	}
}

// shellManagerFor 延迟初始化 ToolContext 的执行器。
// 生产路径在创建 ToolContext 时显式初始化；延迟路径主要服务既有单元测试。
func shellManagerFor(toolCtx *ToolContext) *ShellManager {
	if toolCtx.ShellManager == nil {
		toolCtx.ShellManager = NewShellManager(toolCtx.WorkPath)
	}
	return toolCtx.ShellManager
}

// Run 执行同步命令或持久会话命令；后台任务请调用 StartBackground。
func (m *ShellManager) Run(ctx context.Context, req ShellRequest) ShellResult {
	if req.Background {
		return m.StartBackground(req.Command)
	}
	if req.SessionID == "" {
		return m.runSync(ctx, req.Command)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ShellResult{Output: "shell manager is closed", ExitCode: -1}
	}
	entry := m.sessions[req.SessionID]
	if entry != nil && entry.tty != req.TTY {
		m.mu.Unlock()
		return ShellResult{Output: "session already exists with a different tty mode", ExitCode: -1}
	}
	if entry == nil {
		session, err := newPersistentSession(m.workDir, req.TTY)
		if err != nil {
			m.mu.Unlock()
			return ShellResult{Output: err.Error(), ExitCode: -1}
		}
		entry = &managedSession{session: session, tty: req.TTY}
		m.sessions[req.SessionID] = entry
	}
	m.mu.Unlock()

	output, exitCode, err := entry.session.Execute(ctx, req.Command)
	result := ShellResult{Output: output, ExitCode: exitCode, TimedOut: errors.Is(err, context.DeadlineExceeded)}
	if err == nil {
		return result
	}
	if result.Output == "" {
		result.Output = err.Error()
	} else {
		result.Output += "\n" + err.Error()
	}

	// 超时或 shell 退出后，会话中的命令可能仍在运行，不能安全复用。
	m.mu.Lock()
	delete(m.sessions, req.SessionID)
	m.mu.Unlock()
	if closeErr := entry.session.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrProcessDone) {
		result.Output = joinOutput(result.Output, "close session: "+closeErr.Error())
	}
	return result
}

// runSync 执行一次性命令，并在任何退出路径保留输出。
func (m *ShellManager) runSync(ctx context.Context, command string) ShellResult {
	cmd := resolveShellWithContext(ctx, command)
	cmd.Dir = m.workDir
	prepareCommand(cmd)

	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	// 超时/取消时杀整个进程组，避免 shell 的子进程成为孤儿。
	cmd.Cancel = func() error { return terminateCommand(cmd) }
	// 后台孙进程持有管道时最多再等 2 秒，避免 CombinedOutput 类行为卡死。
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	result := ShellResult{Output: output.String(), ExitCode: exitCode}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		result.TimedOut = true
	case err != nil && cmd.ProcessState == nil:
		result.Output = joinOutput(result.Output, err.Error())
	case errors.Is(err, exec.ErrWaitDelay) && exitCode == 0:
		// 主命令已成功，只有后台子进程仍持有输出管道。
	default:
	}
	return result
}

// StartBackground 启动独立后台进程并立即返回句柄。
func (m *ShellManager) StartBackground(command string) ShellResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ShellResult{Output: "shell manager is closed", ExitCode: -1}
	}

	cmd := resolveShellWithContext(context.Background(), command)
	cmd.Dir = m.workDir
	prepareCommand(cmd)
	output := &lockedBuffer{}
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return ShellResult{Output: err.Error(), ExitCode: -1}
	}

	id := "proc_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	process := &BackgroundProcess{
		ID: id, cmd: cmd, output: output, done: make(chan struct{}), exitCode: -1,
	}
	m.processes[id] = process
	go process.wait()
	return ShellResult{ProcessID: id, Running: true, ExitCode: 0}
}

// ProcessOutput 返回后台进程当前输出；wait 大于零时最多等待其退出。
func (m *ShellManager) ProcessOutput(id string, wait time.Duration) (ShellResult, bool) {
	m.mu.Lock()
	process, ok := m.processes[id]
	m.mu.Unlock()
	if !ok {
		return ShellResult{}, false
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-process.done:
		case <-timer.C:
		}
		timer.Stop()
	}
	return process.snapshot(), true
}

// KillProcess 终止后台进程及其子进程。
func (m *ShellManager) KillProcess(id string) (ShellResult, bool) {
	m.mu.Lock()
	process, ok := m.processes[id]
	m.mu.Unlock()
	if !ok {
		return ShellResult{}, false
	}
	var terminateErr error
	select {
	case <-process.done:
	default:
		terminateErr = terminateCommand(process.cmd)
	}
	select {
	case <-process.done:
	case <-time.After(3 * time.Second):
	}
	result := process.snapshot()
	if terminateErr != nil && !errors.Is(terminateErr, os.ErrProcessDone) {
		result.Output = joinOutput(result.Output, "terminate process: "+terminateErr.Error())
	}
	return result, true
}

// Close 关闭全部持久会话并终止全部后台进程。
func (m *ShellManager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	sessions := make([]*managedSession, 0, len(m.sessions))
	for _, entry := range m.sessions {
		sessions = append(sessions, entry)
	}
	processes := make([]*BackgroundProcess, 0, len(m.processes))
	for _, process := range m.processes {
		processes = append(processes, process)
	}
	m.sessions = make(map[string]*managedSession)
	m.processes = make(map[string]*BackgroundProcess)
	m.mu.Unlock()

	var closeErrors []error
	for _, entry := range sessions {
		if closeErr := entry.session.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrProcessDone) {
			closeErrors = append(closeErrors, fmt.Errorf("close session: %w", closeErr))
		}
	}
	for _, process := range processes {
		select {
		case <-process.done:
			continue
		default:
		}
		if terminateErr := terminateCommand(process.cmd); terminateErr != nil && !errors.Is(terminateErr, os.ErrProcessDone) {
			closeErrors = append(closeErrors, fmt.Errorf("terminate process: %w", terminateErr))
		}
	}
	return errors.Join(closeErrors...)
}

// BackgroundProcess 是后台进程的可查询句柄。
type BackgroundProcess struct {
	ID       string
	cmd      *exec.Cmd
	output   *lockedBuffer
	done     chan struct{}
	mu       sync.Mutex
	exitCode int
}

func (p *BackgroundProcess) wait() {
	err := p.cmd.Wait()
	exitCode := -1
	if p.cmd.ProcessState != nil {
		exitCode = p.cmd.ProcessState.ExitCode()
	}
	if err != nil && p.cmd.ProcessState == nil {
		p.output.WriteString(err.Error())
	}
	p.mu.Lock()
	p.exitCode = exitCode
	p.mu.Unlock()
	close(p.done)
}

func (p *BackgroundProcess) snapshot() ShellResult {
	running := true
	select {
	case <-p.done:
		running = false
	default:
	}
	p.mu.Lock()
	exitCode := p.exitCode
	p.mu.Unlock()
	return ShellResult{
		Output: p.output.String(), ExitCode: exitCode, ProcessID: p.ID, Running: running,
	}
}

// lockedBuffer 是并发安全的输出缓冲区。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) WriteString(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _ = b.buf.WriteString(s)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func joinOutput(output, extra string) string {
	if output == "" {
		return extra
	}
	if extra == "" {
		return output
	}
	return strings.TrimSuffix(output, "\n") + "\n" + extra
}

// formatShellResult 将命令输出和机器可读退出状态一起返回给模型。
func formatShellResult(result ShellResult) ToolResult {
	content := result.Output
	if result.ProcessID != "" && result.Running && result.ExitCode == 0 && content == "" {
		return ToolResult{Ok: true, Content: "Background process started: " + result.ProcessID}
	}
	content = joinOutput(content, fmt.Sprintf("[exit_code=%d]", result.ExitCode))
	if result.TimedOut {
		content += "\n[timed_out=true]"
	}
	isError := result.TimedOut || result.ExitCode != 0
	return ToolResult{Ok: !isError, IsError: isError, Content: content}
}
