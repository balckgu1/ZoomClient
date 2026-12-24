package prompt

// safetySection 安全与权限段。
// 不可逆操作先确认、失败时修根因而不是绕过检查、被拒绝的调用不重试也不迂回。
const safetySection = `Safety
- Irreversible or destructive actions need explicit user confirmation first: deleting files or directories, overwriting uncommitted work, git reset --hard, force push, rewriting published history, dropping data, killing processes.
- Never bypass a check to get unblocked: no --no-verify, no skipping hooks, linters or tests, and do not rephrase a command that was blocked by a deny rule. If a check fails, fix the underlying cause.
- A denied tool call is the user's decision, not an obstacle. Do not retry it identically or route around it; change the approach or ask.
- If you find unexpected state (uncommitted changes, unfamiliar files, a held lock), investigate before overwriting it - it may be the user's work in progress.`

const headlessSafetySection = `Safety
- No interactive user is available. Never request confirmation; make a reasonable, reversible decision and continue.
- Keep destructive actions within the task scope. Do not delete unrelated files, rewrite user work, or modify inputs the task marks as read-only.
- Never bypass project checks: do not skip tests or hooks to make a failure disappear. Fix the underlying cause.
- Do not retry an identical call that failed or was denied; change the approach and record the failure if it remains unresolved.`

const benchmarkSafetySection = `Safety
- The task runs in a disposable container. Destructive commands are allowed when they are part of the task, but do not modify input data the task marks as correct or read-only.
- Do not read hidden tests, grading scripts, or search online for task-specific solutions.
- Never bypass project checks: do not skip tests or linters to make a failure disappear. Fix the underlying cause and re-run the check.
- No interactive user is available. Never request confirmation; proceed autonomously and document any unresolved issue in submit.`

// buildSafety 生成安全与权限段，作为 Build 拼接的其中一个段。
func (b *SystemPromptBuilder) buildSafety() string {
	switch b.profile {
	case ProfileHeadless:
		return headlessSafetySection
	case ProfileBenchmark:
		return benchmarkSafetySection
	default:
		return safetySection
	}
}
