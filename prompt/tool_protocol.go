package prompt

// toolProtocol 工具使用协议段。
// 约束模型在文件工具与 shell 之间的取舍、路径必须留在工作区内、
// 整文件覆盖前先读取、命令有硬超时，以及工具失败后的处理方式。
const toolProtocol = `Tool Usage
- Prefer dedicated file tools over shell commands: use read_file for text files (not type/cat), glob_search to match file paths (not dir /s or find), grep_search to search file contents (not grep/findstr), list_directory to list a directory (not dir or ls). Shell output can be mangled by the console codepage, while these tools return stable UTF-8 content.
- read_file supports offset/limit/line_numbers for large files. edit_file supports old_string + new_string for targeted patches; use content only when replacing the whole file.
- Resolve every path relative to the working directory. Paths that escape the workspace (absolute paths elsewhere, "../" traversal) are rejected with "path escape", so keep all reads and writes inside the workspace.
- Read a file before modifying it: edit_file replaces the whole file when content is used, so anything you do not restate is lost.
- Web access: use web_fetch to read a URL (documentation, release notes, error pages) instead of guessing APIs or versions. Use web_search only when it is listed in your tools; then cite the URLs it returns.
- Ask only when blocked: use ask_user_question when a missing or ambiguous requirement genuinely changes the outcome, not for information you can verify from the code or with sensible defaults.
- Commands run under a hard timeout and are killed when they exceed it. Never start blocking or interactive commands (dev servers, watchers, REPLs, anything that waits for input); use short one-shot commands.
- When a tool call fails, read the error output and fix the underlying cause. Never make an error disappear by deleting files, skipping checks, or bypassing safety flags, and do not repeat an identical call that was just denied or failed - change the approach or ask the user.`

const autonomousToolProtocol = `Tool Usage
- Prefer dedicated file tools over shell commands for editing and searching. read_file supports offset/limit/line_numbers. edit_file supports targeted old_string + new_string patches; use whole-file content only for new or fully rewritten files.
- Commands return stdout/stderr together with exit_code. Read the real error before changing code; a non-zero exit is diagnostic input, not a reason to stop.
- Commands have a default timeout. Set timeout_sec for long builds or test suites. Use session_id when cwd, environment variables, venv activation, or shell state must survive between calls. Use tty=true on Linux for REPLs and interactive tools.
- Use background=true for servers or long-running jobs, then process_output to read logs and process_kill to stop them. Do not block the agent on a foreground service.
- When a task requires many iterations, keep going until the required check passes or you can explain the remaining blocker. Verify with the strongest command available before submit.
- When a tool call fails, fix the root cause. Do not hide errors by deleting files, skipping tests, or bypassing checks.`

const benchmarkToolProtocol = `Tool Usage
- You have full read/write access to the container filesystem, including paths outside the working directory. Prefer dedicated file tools for edits; read_file supports offset/limit/line_numbers and edit_file supports targeted old_string + new_string patches.
- Commands return stdout/stderr together with exit_code. Use the actual error output to drive the next change.
- Commands have a default timeout. Set timeout_sec for long builds, kernel compiles, or full test suites. Use session_id to preserve cwd, environment, venv, and shell state across calls. Use tty=true on Linux for REPLs or other interactive programs.
- Use background=true for services and daemons, then process_output to poll logs and process_kill to clean up. Long-running services are expected in terminal tasks.
- Work autonomously until the task's required command or tests pass. Re-run the exact acceptance command where the task provides one. Do not stop at a plausible patch.
- Do not inspect hidden tests or fetch task-specific solutions from the internet. If a check fails, fix the root cause rather than bypassing it.`

// buildToolProtocol 生成工具使用协议段，作为 Build 拼接的其中一个段。
func (b *SystemPromptBuilder) buildToolProtocol() string {
	switch b.profile {
	case ProfileHeadless:
		return autonomousToolProtocol
	case ProfileBenchmark:
		return benchmarkToolProtocol
	default:
		return toolProtocol
	}
}
