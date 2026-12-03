package emitter

import "zoomClient/tools"

// Emitter 是 agentLoop 所有用户可见事件的输出抽象
type Emitter interface {
	// ----Session生命周期-------
	EmitSessionStart(model, logPath string) // 通知会话启动
	EmitSessionEnd(totalTurns int)          // 通知会话结束
	EmitTurnSeparator()                     // 在两轮对话之间画分隔

	// Agent 输出

	// EmitAssistant 输出助手最终文本。
	EmitAssistant(text string)
	// EmitReasoning 输出 thinking/reasoning 内容。
	EmitReasoning(text string)
	// EmitDone 标记当前回合的 agent 输出结束。
	EmitDone()

	// 工具事件

	// EmitToolCall 通知即将调用某个工具。id 为工具调用 ID，供前端精确匹配结果。
	// file 为写文件类调用的结构化摘要（其它工具为 nil）：argsPreview 是截断预览，
	// 前端无法从中解析完整参数，变更汇总必须依赖这里附带的摘要。
	EmitToolCall(id, name, argsPreview string, file *tools.FileOp)
	// EmitToolResult 通知工具执行结果。id 与 EmitToolCall 的 id 对应。
	EmitToolResult(id, name, content string, isError bool)
	// EmitSubAgent 通知子智能体调用。
	EmitSubAgent(promptPreview string)
	// EmitHookBlocked 通知 hook 拒绝了某个工具调用。
	EmitHookBlocked(toolName, reason string)

	// 计划 / 压缩

	// EmitTodoPanel 输出当前任务计划面板。
	// rendered 为纯文本渲染（兼容 CLI），items 为结构化条目（供 Web 前端渲染进度）。
	EmitTodoPanel(rendered string, items []tools.PlanItem)
	// EmitCompact 通知上下文压缩已触发。
	EmitCompact(beforeBytes, afterBytes int)

	// 系统 / 控制

	// EmitError 输出用户可见错误
	EmitError(scope, msg string)
	// EmitInfo 输出普通提示信息。
	EmitInfo(msg string)
	// EmitPhase 输出 agent 相位变更事件, API、Web 模式用，CLI 模式 no-op
	EmitPhase(state string, meta map[string]string)
	// EmitSystem 输出系统级事件（heartbeat/ready/ack 等，API 模式专用，CLI 模式 no-op）。
	EmitSystem(event string, data map[string]string)
}
