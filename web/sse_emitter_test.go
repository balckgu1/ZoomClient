// web/sse_emitter_test.go
//
// 校验工具事件携带 call id（供前端精确匹配结果），以及 is_error 透传。
package web

import "testing"

// TestSseEmitterToolEventsCarryID 工具调用/结果事件必须带 id，结果带 is_error。
func TestSseEmitterToolEventsCarryID(t *testing.T) {
	s := NewSession("t", "m")
	em := NewSseEmitter(s)

	em.EmitToolCall("call-1", "read_file", "{}")
	evt := <-s.EventCh
	d, ok := evt.Data.(map[string]string)
	if !ok {
		t.Fatalf("unexpected tool_call payload type %T", evt.Data)
	}
	if d["id"] != "call-1" || d["name"] != "read_file" {
		t.Fatalf("tool_call missing id/name: %+v", d)
	}

	em.EmitToolResult("call-1", "read_file", "ok", true)
	evt = <-s.EventCh
	d2, ok := evt.Data.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool_result payload type %T", evt.Data)
	}
	if d2["id"] != "call-1" {
		t.Fatalf("tool_result missing id: %+v", d2)
	}
	if d2["is_error"] != true {
		t.Fatalf("tool_result is_error not propagated: %+v", d2)
	}
}
