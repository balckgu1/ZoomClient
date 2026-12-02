// web/handlers_session_test.go
//
// 针对会话管理接口新增语义的单元测试：
//   - GET /api/sessions/{id} 为纯只读，不得改动后端活跃会话状态；
//   - POST /api/sessions/{id}（激活）与 POST /api/sessions（新建）均以命令投递到 CmdCh，
//     由 REPL 循环串行执行，避免 HTTP goroutine 直接改写 agent 状态。
package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"go.uber.org/zap"

	"zoomClient/clients"
	"zoomClient/logger"
	"zoomClient/session"
	"zoomClient/utils"
)

// newSessionServer 构造一个带真实会话管理器（临时目录）的 Server，供会话接口测试。
// rec 非空时会先把该记录落盘，使 GET /api/sessions/{id} 可被加载。
func newSessionServer(t *testing.T, rec *session.SessionRecord) *Server {
	t.Helper()
	// session.Manager 的 Load/CreateSession 会写全局 logger.Log；测试中未初始化会空指针，置为 Nop。
	logger.Log = zap.NewNop()
	mgr, err := session.NewManager(t.TempDir(), nil, "test-model")
	if err != nil {
		t.Fatalf("init session manager: %v", err)
	}
	if rec != nil {
		if err := mgr.Save(rec); err != nil {
			t.Fatalf("save record: %v", err)
		}
	}
	return NewServer(ServerDeps{
		Session:    NewSession("test-session", "test-model"),
		SessionMgr: mgr,
		Config:     &utils.Config{},
	}, 0)
}

// savedRecord 构造一条非空会话记录（Save 会跳过空会话，故必须带消息）。
func savedRecord(id string) *session.SessionRecord {
	now := time.Now()
	return &session.SessionRecord{
		ID:        id,
		Title:     "Saved Session",
		CreatedAt: now,
		UpdatedAt: now,
		Model:     "test-model",
		TurnCount: 2,
		Messages:  []clients.Message{{Role: "user", Content: "hello"}},
	}
}

// TestHandleSessionByID_GET_ReadOnly 验证 GET 只返回磁盘记录、不修改后端活跃会话状态，也不投递命令。
func TestHandleSessionByID_GET_ReadOnly(t *testing.T) {
	rec := savedRecord("sess-get-1")
	srv := newSessionServer(t, rec)

	// 在活跃会话状态里放哨兵，GET 后应保持不变
	srv.session.State.Messages = []clients.Message{{Role: "user", Content: "SENTINEL"}}

	out := doJSON(t, srv, http.MethodGet, "/api/sessions/"+rec.ID, "")
	if out.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (body=%s)", out.Code, out.Body.String())
	}

	var resp session.SessionRecord
	if err := json.Unmarshal(out.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON body: %v", err)
	}
	if resp.ID != rec.ID || len(resp.Messages) != 1 || resp.Messages[0].Content != "hello" {
		t.Errorf("unexpected record body: %+v", resp)
	}

	// 活跃会话状态必须保持哨兵不变
	if len(srv.session.State.Messages) != 1 || srv.session.State.Messages[0].Content != "SENTINEL" {
		t.Errorf("GET must not mutate active session state, got %+v", srv.session.State.Messages)
	}

	// GET 不应投递任何命令
	select {
	case cmd := <-srv.session.CmdCh:
		t.Fatalf("GET must not enqueue commands, got %+v", cmd)
	default:
	}
}

// TestHandleSessionByID_POST_ActivateEnqueues 验证 POST 激活接口投递 activate_session 命令并返回 202。
func TestHandleSessionByID_POST_ActivateEnqueues(t *testing.T) {
	srv := newSessionServer(t, nil)

	out := doJSON(t, srv, http.MethodPost, "/api/sessions/abc-123", "")
	if out.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d (body=%s)", out.Code, out.Body.String())
	}

	select {
	case cmd := <-srv.session.CmdCh:
		if cmd.Action != "activate_session" {
			t.Errorf("expected action activate_session, got %s", cmd.Action)
		}
		if cmd.SessionID != "abc-123" {
			t.Errorf("expected session id abc-123, got %q", cmd.SessionID)
		}
	default:
		t.Fatal("expected an activate_session command, but channel was empty")
	}
}

// TestHandleSessions_POST_EnqueuesNewSession 验证新建会话接口投递 new_session 命令并返回记录元信息。
func TestHandleSessions_POST_EnqueuesNewSession(t *testing.T) {
	srv := newSessionServer(t, nil)

	out := doJSON(t, srv, http.MethodPost, "/api/sessions", "")
	if out.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d (body=%s)", out.Code, out.Body.String())
	}

	var meta session.SessionMeta
	if err := json.Unmarshal(out.Body.Bytes(), &meta); err != nil {
		t.Fatalf("invalid JSON body: %v", err)
	}
	if meta.ID == "" {
		t.Errorf("expected non-empty session id in meta: %+v", meta)
	}

	select {
	case cmd := <-srv.session.CmdCh:
		if cmd.Action != "new_session" {
			t.Errorf("expected action new_session, got %s", cmd.Action)
		}
		if cmd.SessionID != meta.ID {
			t.Errorf("expected session id %q, got %q", meta.ID, cmd.SessionID)
		}
	default:
		t.Fatal("expected a new_session command, but channel was empty")
	}
}
