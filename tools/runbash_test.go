package tools

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestIsDangerousCommand_Normal(t *testing.T) {
	command := "ls"
	if isDangerousCommand(command) {
		t.Errorf("command %s should not be dangerous", command)
	}
}

func TestIsDangerousCommand_Dangerous(t *testing.T) {
	command := "shutdown"
	if !isDangerousCommand(command) {
		t.Errorf("command %s should be dangerous", command)
	}
}

func TestIsDangerousCommand_Mixed(t *testing.T) {
	command := "echo hello && shutdown /s"
	if !isDangerousCommand(command) {
		t.Errorf("command %s should be dangerous", command)
	}
}

func TestRunBashTool_Name(t *testing.T) {
	tool := RunBashTool{}
	if tool.Name() != "run_bash" {
		t.Errorf("tool name should be run_bash")
	}
}

func TestRunBashTool_Description(t *testing.T) {
	tool := RunBashTool{}
	if tool.Description() == "" {
		t.Errorf("tool description should not be empty")
	}
}

func TestRunBashTool_Parameters(t *testing.T) {
	tool := RunBashTool{}
	param := tool.Parameters()
	// parameters := map[string]any{
	// 	"type": "object",
	// 	"properties": map[string]any{
	// 		"command": map[string]any{
	// 			"type":        "string",
	// 			"description": "Command to execute",
	// 		},
	// 	},
	// 	"required": []string{"command"},
	// }
	if param == nil {
		t.Fatalf("tool parameters should not be nil")
	}
	if param["type"] != "object" {
		t.Errorf("tool parameters type should be object")
	}
	if param["properties"] == nil {
		t.Errorf("tool parameters properties should not be nil")
	}
	if param["required"] == nil {
		t.Errorf("tool parameters required should not be nil")
	}
	if param["properties"].(map[string]any)["command"] == nil {
		t.Errorf("tool parameters properties command should not be nil")
	}
	command_require := []string{"type", "description"}
	command_param := param["properties"].(map[string]any)["command"]
	for _, value := range command_require {
		if _, ok := command_param.(map[string]any)[value]; !ok {
			t.Errorf("tool parameters properties command %s should exist", value)
		}
	}
	param_require := []string{"command"}
	for _, value := range param_require {
		exists := false
		for _, param := range param["required"].([]string) {
			if param == value {
				exists = true
				break
			}
		}
		if !exists {
			t.Errorf("tool parameters required %s should exist", value)
		}
	}
}

func TestRunBashTool_Call_Normal(t *testing.T) {
	workDir := t.TempDir()
	tool := RunBashTool{}
	args := map[string]any{
		"command": "echo hello",
	}
	if isDangerousCommand(args["command"].(string)) {
		t.Errorf("tool should not be dangerous")
	}
	toolCtx := newTestContext(workDir)
	toolCtx.DefaultBashTimeout = 30 * time.Second
	result := tool.Call(args, toolCtx)
	if !result.Ok {
		t.Errorf("tool result should be ok")
	}
	if result.IsError {
		t.Errorf("tool result should not have error")
	}
}

// TestRunBashTool_Call_FailureKeepsOutput 验证失败时仍返回 stdout/stderr 和 exit code。
func TestRunBashTool_Call_FailureKeepsOutput(t *testing.T) {
	command := "echo out; echo err >&2; exit 7"
	if runtime.GOOS == "windows" {
		command = "echo out & echo err 1>&2 & exit 7"
	}
	ctx := newTestContext(t.TempDir())
	ctx.DefaultBashTimeout = 10 * time.Second
	result := (RunBashTool{}).Call(map[string]any{"command": command}, ctx)
	if result.Ok || !result.IsError {
		t.Fatalf("expected failure, got %+v", result)
	}
	if !strings.Contains(result.Content, "out") || !strings.Contains(result.Content, "err") {
		t.Fatalf("stdout/stderr missing: %q", result.Content)
	}
	if !strings.Contains(result.Content, "[exit_code=7]") {
		t.Fatalf("exit code missing: %q", result.Content)
	}
}

// TestRunBashTool_Call_PerCommandTimeout 验证 timeout_sec 覆盖默认超时。
func TestRunBashTool_Call_PerCommandTimeout(t *testing.T) {
	command := "echo before-timeout; sleep 3"
	if runtime.GOOS == "windows" {
		command = "echo before-timeout & ping -n 4 127.0.0.1 >nul"
	}
	ctx := newTestContext(t.TempDir())
	ctx.DefaultBashTimeout = 30 * time.Second
	start := time.Now()
	result := (RunBashTool{}).Call(map[string]any{"command": command, "timeout_sec": 1}, ctx)
	if !result.IsError || !strings.Contains(result.Content, "[timed_out=true]") {
		t.Fatalf("expected timeout, got %+v", result)
	}
	if !strings.Contains(result.Content, "before-timeout") {
		t.Fatalf("partial output missing on timeout: %q", result.Content)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout not applied, elapsed=%s", elapsed)
	}
}

// TestRunBashTool_PersistentSession 验证 session_id 保留环境变量。
func TestRunBashTool_PersistentSession(t *testing.T) {
	ctx := newTestContext(t.TempDir())
	t.Cleanup(func() {
		if ctx.ShellManager != nil {
			if err := ctx.ShellManager.Close(); err != nil {
				t.Errorf("close shell manager: %v", err)
			}
		}
	})
	ctx.DefaultBashTimeout = 10 * time.Second
	tool := RunBashTool{}
	setCommand := "export ZOOMCLIENT_SESSION_TEST=persisted"
	readCommand := "echo $ZOOMCLIENT_SESSION_TEST"
	if runtime.GOOS == "windows" {
		setCommand = "set ZOOMCLIENT_SESSION_TEST=persisted"
		readCommand = "echo %ZOOMCLIENT_SESSION_TEST%"
	}
	first := tool.Call(map[string]any{"command": setCommand, "session_id": "test-session"}, ctx)
	if !first.Ok {
		t.Fatalf("set failed: %s", first.Content)
	}
	second := tool.Call(map[string]any{"command": readCommand, "session_id": "test-session"}, ctx)
	if !second.Ok || !strings.Contains(second.Content, "persisted") {
		t.Fatalf("persistent state lost: %+v", second)
	}
}

// TestRunBashTool_BackgroundProcess 验证后台进程查询。
func TestRunBashTool_BackgroundProcess(t *testing.T) {
	ctx := newTestContext(t.TempDir())
	t.Cleanup(func() {
		if ctx.ShellManager != nil {
			if err := ctx.ShellManager.Close(); err != nil {
				t.Errorf("close shell manager: %v", err)
			}
		}
	})
	tool := RunBashTool{}
	started := tool.Call(map[string]any{"command": "echo background-ok", "background": true}, ctx)
	if !started.Ok {
		t.Fatalf("background start failed: %s", started.Content)
	}
	fields := strings.Fields(started.Content)
	id := fields[len(fields)-1]
	output := (ProcessOutputTool{}).Call(map[string]any{"id": id, "wait_sec": 2}, ctx)
	if !output.Ok || !strings.Contains(output.Content, "background-ok") {
		t.Fatalf("background output = %+v", output)
	}
}

// TestRunBashTool_BackgroundKill 验证后台进程可被终止。
func TestRunBashTool_BackgroundKill(t *testing.T) {
	command := "sleep 10"
	if runtime.GOOS == "windows" {
		command = "ping -n 11 127.0.0.1 >nul"
	}
	ctx := newTestContext(t.TempDir())
	t.Cleanup(func() {
		if ctx.ShellManager != nil {
			if err := ctx.ShellManager.Close(); err != nil {
				t.Errorf("close shell manager: %v", err)
			}
		}
	})
	started := (RunBashTool{}).Call(map[string]any{"command": command, "background": true}, ctx)
	if !started.Ok {
		t.Fatalf("background start failed: %s", started.Content)
	}
	fields := strings.Fields(started.Content)
	id := fields[len(fields)-1]
	killed := (ProcessKillTool{}).Call(map[string]any{"id": id}, ctx)
	if !killed.Ok || !strings.Contains(killed.Content, "[killed=true]") {
		t.Fatalf("kill result = %+v", killed)
	}
}

// TestRunBashTool_BenchmarkSkipsDangerousCheck 验证显式 benchmark 模式跳过子串过滤。
func TestRunBashTool_BenchmarkSkipsDangerousCheck(t *testing.T) {
	ctx := newTestContext(t.TempDir())
	ctx.DisableDangerousCheck = true
	result := (RunBashTool{}).Call(map[string]any{"command": "echo shutdown"}, ctx)
	if !result.Ok || !strings.Contains(result.Content, "shutdown") {
		t.Fatalf("benchmark command blocked: %+v", result)
	}
}
