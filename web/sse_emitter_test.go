// web/sse_emitter_test.go
//
// 校验工具事件携带 call id（供前端精确匹配结果）、is_error 透传，
// 以及写文件类调用附带结构化文件摘要（args 预览被截断，前端依赖 file 字段）。
package web

import (
	"testing"

	"zoomClient/tools"
)

// TestSseEmitterToolEventsCarryID 工具调用/结果事件必须带 id，结果带 is_error。
func TestSseEmitterToolEventsCarryID(t *testing.T) {
	s := NewSession("t", "m")
	em := NewSseEmitter(s)

	em.EmitToolCall("call-1", "read_file", "{}", nil)
	evt := <-s.EventCh
	d, ok := evt.Data.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool_call payload type %T", evt.Data)
	}
	if d["id"] != "call-1" || d["name"] != "read_file" {
		t.Fatalf("tool_call missing id/name: %+v", d)
	}
	if _, hasFile := d["file"]; hasFile {
		t.Fatalf("non-file tool should not carry file summary: %+v", d)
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

// TestSseEmitterToolCallCarriesFileOp 写文件类调用必须附带结构化摘要，
// 即使 args 预览已被截断，前端也能据此渲染回合文件变更卡。
func TestSseEmitterToolCallCarriesFileOp(t *testing.T) {
	s := NewSession("t", "m")
	em := NewSseEmitter(s)

	file := &tools.FileOp{Path: "a/b.go", Lines: 3}
	em.EmitToolCall("call-2", "write_file", `{"filename":"a/b.go","content":"…`, file)
	evt := <-s.EventCh
	d, ok := evt.Data.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool_call payload type %T", evt.Data)
	}
	got, ok := d["file"].(*tools.FileOp)
	if !ok || got.Path != "a/b.go" || got.Lines != 3 {
		t.Fatalf("tool_call file summary missing or wrong: %+v", d["file"])
	}
}
