//go:build !windows

// shell_pty_unix_test.go
//
// 验证 Linux/macOS 下的 PTY 持久会话可用。
package tools

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestShellManagerPTYSession 验证 tty=true 会话可执行命令并保留状态。
func TestShellManagerPTYSession(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	manager := NewShellManager(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Errorf("close shell manager: %v", err)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := manager.Run(ctx, ShellRequest{
		Command: "export PTY_TEST=ok; printf pty-ready", SessionID: "pty", TTY: true,
	})
	if result.ExitCode != 0 || !strings.Contains(result.Output, "pty-ready") {
		t.Fatalf("pty command failed: %+v", result)
	}
	result = manager.Run(ctx, ShellRequest{
		Command: "printf $PTY_TEST", SessionID: "pty", TTY: true,
	})
	if result.ExitCode != 0 || strings.TrimSpace(result.Output) != "ok" {
		t.Fatalf("pty state lost: %+v", result)
	}
}
