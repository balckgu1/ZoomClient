// web/sse_emitter.go
//
// SseEmitter 实现 emitter.Emitter 接口，将所有事件推送到 Session 的 EventCh，
// 由 SSE HTTP handler 消费并以 text/event-stream 格式推送给浏览器。
package web

import (
	"zoomClient/compact"
	"zoomClient/ctxinsight"
	"zoomClient/tools"
)

// SseEmitter 将 agent 事件转为 SSE 事件流。
type SseEmitter struct {
	session *Session
}

// NewSseEmitter 创建一个绑定到指定 Session 的 SseEmitter
func NewSseEmitter(s *Session) *SseEmitter {
	return &SseEmitter{session: s}
}

// emit 将事件推入 Session.EventCh
func (e *SseEmitter) emit(ch string, data any) {
	e.session.EventCh <- Event{CH: ch, Data: data}
}

// ─── 会话生命周期 ───
// EmitSessionStart 推送会话开始事件
func (e *SseEmitter) EmitSessionStart(model, logPath string) {
	e.emit("system", map[string]string{
		"event":    "ready",
		"model":    model,
		"log_path": logPath,
	})
}

func (e *SseEmitter) EmitSessionEnd(totalTurns int) {
	e.emit("system", map[string]any{
		"event":       "session_end",
		"total_turns": totalTurns,
	})
}

func (e *SseEmitter) EmitTurnSeparator() {
	// Web 模式不需要视觉分隔符，no-op
}

// ─── Agent 输出 ───

func (e *SseEmitter) EmitAssistant(text string) {
	e.emit("agent", map[string]string{
		"type":    "assistant",
		"content": text,
	})
}

func (e *SseEmitter) EmitReasoning(text string) {
	e.emit("agent", map[string]string{
		"type":    "reasoning",
		"content": text,
	})
}

// EmitDone 发送一次任务结束通知
func (e *SseEmitter) EmitDone() {
	e.emit("agent", map[string]string{
		"type": "done",
	})
}

// ─── 工具事件 ───

func (e *SseEmitter) EmitToolCall(id, name, argsPreview string, file *tools.FileOp) {
	data := map[string]any{
		"type": "tool_call",
		"id":   id,
		"name": name,
		"args": argsPreview,
	}
	// 写文件类调用附带结构化摘要：args 是截断预览，前端无法解析出完整参数
	if file != nil {
		data["file"] = file
	}
	e.emit("agent", data)
}

func (e *SseEmitter) EmitToolResult(id, name, content string, isError bool) {
	e.emit("agent", map[string]any{
		"type":     "tool_result",
		"id":       id,
		"name":     name,
		"content":  content,
		"is_error": isError,
	})
}

func (e *SseEmitter) EmitSubAgent(promptPreview string) {
	e.emit("agent", map[string]string{
		"type":   "sub_agent",
		"prompt": promptPreview,
	})
}

func (e *SseEmitter) EmitHookBlocked(toolName, reason string) {
	e.emit("agent", map[string]string{
		"type":   "hook_blocked",
		"tool":   toolName,
		"reason": reason,
	})
}

// ─── 计划 / 压缩 ───

// EmitTodoPanel 推送当前任务计划面板：content 为纯文本渲染（兼容旧逻辑），
// items 为结构化条目数组（含 id/content/status/progressLabel），驱动前端顶部进度条。
func (e *SseEmitter) EmitTodoPanel(rendered string, items []tools.PlanItem) {
	e.emit("agent", map[string]any{
		"type":    "todo_panel",
		"content": rendered,
		"items":   items,
	})
}

func (e *SseEmitter) EmitCompact(beforeBytes, afterBytes int) {
	e.emit("system", map[string]any{
		"event":        "compact",
		"before_bytes": beforeBytes,
		"after_bytes":  afterBytes,
	})
}

// EmitContextUsage 推送上下文窗口占用快照：先写入 Session 缓存供 GET /api/context-usage 读取，
// 再经 system 通道推送给前端右下角指示器实时刷新。
func (e *SseEmitter) EmitContextUsage(snap compact.UsageSnapshot) {
	e.session.SetContextUsage(snap)
	e.emit("system", map[string]any{
		"event": "context_usage",
		"usage": snap,
	})
}

// EmitContextTimeline 推送上下文洞察头部快照，
// 通知前端面板按 detailRev 增量刷新（GET 端点直读折叠器，不依赖此事件）。
func (e *SseEmitter) EmitContextTimeline(head ctxinsight.HeadSnapshot) {
	e.emit("system", map[string]any{
		"event": "context_timeline",
		"head":  head,
	})
}

func (e *SseEmitter) EmitError(scope, msg string) {
	e.emit("system", map[string]string{
		"event":   "error",
		"scope":   scope,
		"message": msg,
	})
}

func (e *SseEmitter) EmitInfo(msg string) {
	e.emit("system", map[string]string{
		"event":   "info",
		"message": msg,
	})
}

func (e *SseEmitter) EmitPhase(state string, meta map[string]string) {
	data := map[string]any{
		"state": state,
	}
	for k, v := range meta {
		data[k] = v
	}
	e.emit("phase", data)
}

func (e *SseEmitter) EmitSystem(event string, data map[string]string) {
	payload := map[string]any{
		"event": event,
	}
	for k, v := range data {
		payload[k] = v
	}
	e.emit("system", payload)
}

// EmitSessionRenamed 推送会话标题更新事件。
func (e *SseEmitter) EmitSessionRenamed(id, title string) {
	e.emit("system", map[string]string{
		"event": "session_renamed",
		"id":    id,
		"title": title,
	})
}
