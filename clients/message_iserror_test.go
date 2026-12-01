package clients

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestMessageIsErrorOmitEmpty 校验 IsError 字段 omitempty：false 不序列化、true 序列化，
// 确保新增字段不影响未出错消息的既有 payload。
func TestMessageIsErrorOmitEmpty(t *testing.T) {
	b, err := json.Marshal(Message{Role: "tool", Content: "x"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(b), "is_error") {
		t.Fatalf("expected is_error omitted when false, got %s", b)
	}

	b, err = json.Marshal(Message{Role: "tool", Content: "x", IsError: true})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(b), `"is_error":true`) {
		t.Fatalf("expected is_error:true present, got %s", b)
	}
}
