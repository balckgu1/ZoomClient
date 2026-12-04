package web

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"
	"zoomClient/clients"
	"zoomClient/compact"
	"zoomClient/fsm"
)

// Command 表示一条来自前端 HTTP 请求的上行命令
type Command struct {
	Action    string // "chat" | "clear" | "compact" | "exit" | "select_model" | "stop" | "set_workdir" | "activate_session" | "new_session"
	Message   string // chat 命令的消息内容
	ModelName string // select_model 命令的目标模型名
	WorkDir   string // set_workdir 命令的目标工作目录
	SessionID string // activate_session / new_session 命令的目标会话 ID
}

// Event 表示一条要推送给前端浏览器的 SSE 事件
type Event struct {
	CH   string `json:"ch"`   // "agent" | "system" | "phase"
	Data any    `json:"data"` // 事件负载
}

// Session 封装 Web 模式的一次 agent 会话
type Session struct {
	ID                string
	RecordID          string // 关联到 session.SessionRecord 的 ID
	State             *fsm.State
	Model             string
	IsNew             bool         // 标记是否为新建会话
	ExistingTitle     string       // 从已有会话加载时保留的原标题，用于后续保存时不被 "NewSession" 覆盖
	ExistingCreatedAt time.Time    // 从已有会话加载时保留的创建时间
	CmdCh             chan Command // 接收前端 HTTP POST 发来的命令，由 main 消费
	EventCh           chan Event   // 生产 sink：由 SseEmitter 等写入，RunEventHub 排空后 fan-out
	// SSE 订阅 hub：每个连接一个订阅通道，多标签页各自收全量事件；
	// 无订阅者时事件暂存 pending，供重连回放，避免生产者阻塞。
	subMu   sync.Mutex
	subs    map[chan Event]struct{}
	pending []Event
	Busy    atomic.Bool   // 标记 agentLoop 是否正在运行（供 /api/status 查询）
	// Processing 标记 REPL 是否正在处理任意命令（含 activate/new/clear/compact
	// 的阻塞记忆抽取）。Busy 只覆盖回合运行期， Processing 覆盖整个命令处理期，
	// 供 /api/status 让前端区分"真空闲"与"卡在命令里"，避免误判任务结束。
	Processing atomic.Bool
	stopMu sync.Mutex      // 保护 StopCh 的并发读写（REPL 重建 / HTTP handler 关闭）
	// StopCh 在每轮 chat 开始时重建，HTTP handler 收到 stop 时直接关闭以中断运行中的 agentLoop
	StopCh chan struct{}
	// 权限交互（模仿 ApiAsker 的 pending map 模式）
	permPending sync.Map // id -> chan permResponse
	permIDSeq   atomic.Int64
	// permAsks 保存待决授权的事件负载（id -> map[string]string），
	// 供 GET /api/status 回放：SSE 断线可能丢掉 permission_ask 事件，
	// 前端重连后据此恢复弹窗，否则后端会永久等待授权。
	permAsks sync.Map
	// 结构化提问（ask_user_question）交互：与权限交互同构，
	// 事件推送到前端弹窗，HTTP 回复写入对应通道
	questionPending sync.Map // id -> chan questionResponse
	questionIDSeq   atomic.Int64
	// questionAsks 保存待决提问的事件负载，用途与 permAsks 相同
	questionAsks sync.Map
	TurnCount       int          // 运行轮次
	workDirMu       sync.RWMutex // 保护 workDir 镜像的并发读写
	// workDir 当前工作目录镜像，供 GET /api/workdir 读取；
	// 实际切换在 REPL 循环中串行更新 toolCtx.WorkPath 后同步到此，避免 HTTP 读取与 REPL 写入竞争
	workDir string
	usageMu sync.RWMutex // 保护 usage 缓存的并发读写
	// usage 最近一次上下文占用快照缓存：由 SseEmitter 推送事件时同步写入，
	// GET /api/context-usage 只读缓存，避免 HTTP goroutine 直接读 agent 消息历史产生数据竞争
	usage compact.UsageSnapshot
}

// NewStopCh 创建本轮的新停止通道（REPL 每轮 chat 调用）。
// 返回的通道即本轮的中断信号，随每次 chat 重建，避免上一轮残留的关闭状态误伤新回合。
func (s *Session) NewStopCh() chan struct{} {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()
	s.StopCh = make(chan struct{})
	return s.StopCh
}

// RequestStop 立即关闭当前停止通道（HTTP handler 直接调用，不再经 CmdCh 排队）。
// 关闭后 agentLoop 在下一个安全点返回，实现"停止按钮"即时生效。
func (s *Session) RequestStop() {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()
	if s.StopCh == nil {
		return
	}
	select {
	case <-s.StopCh:
		// 已关闭，幂等
	default:
		close(s.StopCh)
	}
}

type permResponse struct {
	ok     bool
	reason string
}

// NewSession 创建一个 Web 模式的 Session
func NewSession(id, model string) *Session {
	return &Session{
		ID:      id,
		Model:   model,
		State:   &fsm.State{Messages: []clients.Message{}, TurnCount: 0},
		CmdCh:   make(chan Command, 16),
		EventCh: make(chan Event, 256),
		subs:    make(map[chan Event]struct{}),
	}
}

// Subscribe 注册一个 SSE 订阅者，返回其专属事件通道（buffered 256）。
// 注册时先把断线间隙积压的 pending 事件非阻塞回放给该订阅者，避免重连丢事件。
func (s *Session) Subscribe() chan Event {
	ch := make(chan Event, 256)
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for _, evt := range s.pending {
		select {
		case ch <- evt:
		default:
		}
	}
	s.pending = nil
	s.subs[ch] = struct{}{}
	return ch
}

// Unsubscribe 注销订阅者（锁内删除，不 close，避免与 broadcast 竞争）。
func (s *Session) Unsubscribe(ch chan Event) {
	s.subMu.Lock()
	delete(s.subs, ch)
	s.subMu.Unlock()
}

// broadcast 非阻塞地把事件分发给所有订阅者；订阅者缓冲满则丢弃（不阻塞生产）。
// 无订阅者时把事件存入 pending（上限 256，丢最旧），供下次 Subscribe 回放。
func (s *Session) broadcast(evt Event) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	if len(s.subs) == 0 {
		s.pending = append(s.pending, evt)
		if len(s.pending) > 256 {
			s.pending = s.pending[len(s.pending)-256:]
		}
		return
	}
	for ch := range s.subs {
		select {
		case ch <- evt:
		default:
		}
	}
}

// RunEventHub 持续排空 EventCh 并 fan-out 到各订阅者，使生产者（agentLoop）
// 不会因无人消费而阻塞。ctx 取消时退出。
func (s *Session) RunEventHub(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case evt := <-s.EventCh:
			s.broadcast(evt)
		}
	}
}

// 权限交互，供 WebAsker 使用

// RequestPermission 推送权限询问事件并返回 requestID
// 调用方随后通过 WaitForPermission 阻塞等待回复
func (s *Session) RequestPermission(toolName string, argsJSON string, reason string) string {
	id := s.permIDSeq.Add(1)
	reqID := "web_perm_" + itoa(id)
	ch := make(chan permResponse, 1)
	s.permPending.Store(reqID, ch)

	payload := map[string]string{
		"event":  "permission_ask",
		"id":     reqID,
		"tool":   toolName,
		"args":   argsJSON,
		"reason": reason,
	}
	s.permAsks.Store(reqID, payload)
	s.EventCh <- Event{CH: "system", Data: payload}
	return reqID
}

// WaitForPermission 阻塞等待权限回复，返回 (allow, denyReason)
func (s *Session) WaitForPermission(reqID string) (bool, string) {
	v, ok := s.permPending.Load(reqID)
	if !ok {
		return false, "permission request not found"
	}
	ch := v.(chan permResponse)
	defer s.permPending.Delete(reqID)
	defer s.permAsks.Delete(reqID)

	resp, ok := <-ch
	if !ok {
		return false, "permission channel closed"
	}
	return resp.ok, resp.reason
}

// ResolvePermission 由 HTTP handler 调用，写入权限回复
func (s *Session) ResolvePermission(id string, ok bool, reason string) {
	if v, loaded := s.permPending.Load(id); loaded {
		v.(chan permResponse) <- permResponse{ok: ok, reason: reason}
	}
}

// 结构化提问交互，供 WebQuestionAsker 使用

// questionResponse 用户对一次提问的回答。
type questionResponse struct {
	answer    string
	cancelled bool
}

// RequestQuestion 推送 user_question 事件并返回请求 ID 与等待回答的通道。
// options 以 JSON 字符串下发，避免不同 SSE 客户端对数组字段解析不一致。
func (s *Session) RequestQuestion(question, header string, options []string) (string, chan questionResponse) {
	id := s.questionIDSeq.Add(1)
	reqID := "web_question_" + itoa(id)
	ch := make(chan questionResponse, 1)
	s.questionPending.Store(reqID, ch)

	optionsJSON, err := json.Marshal(options)
	if err != nil {
		// []string 序列化不会失败；兜底成空数组，保证事件结构稳定
		optionsJSON = []byte("[]")
	}
	payload := map[string]string{
		"event":    "user_question",
		"id":       reqID,
		"question": question,
		"header":   header,
		"options":  string(optionsJSON),
	}
	s.questionAsks.Store(reqID, payload)
	s.EventCh <- Event{CH: "system", Data: payload}
	return reqID, ch
}

// ResolveQuestion 由 HTTP handler 调用，写入用户回答；重复回复被忽略（非阻塞写入）。
func (s *Session) ResolveQuestion(id, answer string, cancelled bool) {
	v, ok := s.questionPending.Load(id)
	if !ok {
		return
	}
	ch, ok := v.(chan questionResponse)
	if !ok {
		return
	}
	select {
	case ch <- questionResponse{answer: answer, cancelled: cancelled}:
	default:
	}
}

// DropQuestion 清理指定提问的等待通道（超时或取消时调用）。
func (s *Session) DropQuestion(id string) {
	s.questionPending.Delete(id)
	s.questionAsks.Delete(id)
}

// PendingInteractions 返回当前待决的授权与提问事件负载（与 SSE 推送的 data 同构）。
// 供 GET /api/status 携带：SSE 广播在订阅者缓冲满时非阻塞丢弃，前端断线/重载后
// 据此恢复弹窗与运行态，避免后端永久等待一个前端从未看到的询问。
func (s *Session) PendingInteractions() (perms []map[string]string, questions []map[string]string) {
	s.permAsks.Range(func(_, v any) bool {
		if m, ok := v.(map[string]string); ok {
			perms = append(perms, m)
		}
		return true
	})
	s.questionAsks.Range(func(_, v any) bool {
		if m, ok := v.(map[string]string); ok {
			questions = append(questions, m)
		}
		return true
	})
	return perms, questions
}

// WorkDir 返回当前工作目录镜像（读锁保护）
func (s *Session) WorkDir() string {
	s.workDirMu.RLock()
	defer s.workDirMu.RUnlock()
	return s.workDir
}

// SetWorkDir 更新工作目录镜像（写锁保护），由 REPL 在成功切换后调用
func (s *Session) SetWorkDir(dir string) {
	s.workDirMu.Lock()
	defer s.workDirMu.Unlock()
	s.workDir = dir
}

// SetContextUsage 缓存最新的上下文占用快照（写锁保护），由 SseEmitter 推送事件时调用
func (s *Session) SetContextUsage(u compact.UsageSnapshot) {
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	s.usage = u
}

// ContextUsage 返回缓存的上下文占用快照（读锁保护）；从未写入时返回零值
func (s *Session) ContextUsage() compact.UsageSnapshot {
	s.usageMu.RLock()
	defer s.usageMu.RUnlock()
	return s.usage
}

// itoa 简单的 int64 → string，避免 import strconv
func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
