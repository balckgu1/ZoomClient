// web/handlers.go
//
// HTTP 请求处理器：上行命令（chat/clear/compact/exit）、权限回复、状态查询、SSE 事件流。
package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"zoomClient/clients"
	"zoomClient/model"
	"zoomClient/permission"
	"zoomClient/skills"
)

// handleSSE 建立 SSE 长连接，将 Session.EventCh 中的事件以 text/event-stream 格式推送。
func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // nginx 兼容

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// 每个连接订阅独立通道：多标签页各自收全量事件，互不瓜分。
	ch := s.session.Subscribe()
	defer s.session.Unsubscribe(ch)

	// 周期心跳：空闲时也没有事件可推，前端看门狗以"45s 无消息"判定半开连接
	// （WebView2 休眠恢复后 TCP 可能已死但 onerror 不触发），心跳保证它不误判。
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case evt := <-ch:
			b, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, "data: {\"ch\":\"system\",\"data\":{\"event\":\"ping\"}}\n\n")
			flusher.Flush()
		}
	}
}

// ─── 上行命令 ───

type chatRequest struct {
	Message string `json:"message"`
}

// handleChat 处理 POST /api/chat
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "message is empty"})
		return
	}
	if s.session.Busy.Load() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "agent is busy"})
		return
	}
	s.session.CmdCh <- Command{Action: "chat", Message: req.Message}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// handleClear 处理 POST /api/clear
func (s *Server) handleClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.session.CmdCh <- Command{Action: "clear"}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// handleCompact 处理 POST /api/compact
func (s *Server) handleCompact(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.session.CmdCh <- Command{Action: "compact"}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// handleExit 处理 POST /api/exit
func (s *Server) handleExit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.session.CmdCh <- Command{Action: "exit"}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// handleStop 处理 POST /api/stop —— 立即中断正在运行的 agentLoop。
// 直接关闭当前停止通道，不再经 CmdCh 排队：REPL 正阻塞在 agentLoop 里时也能即时生效。
func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.session.RequestStop()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// ─── 权限回复 ───

type permissionRequest struct {
	ID     string `json:"id"`
	Allow  bool   `json:"allow"`
	Reason string `json:"reason"`
}

// handlePermission 处理 POST /api/permission
func (s *Server) handlePermission(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req permissionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if req.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id is required"})
		return
	}
	s.session.ResolvePermission(req.ID, req.Allow, req.Reason)
	writeJSON(w, http.StatusOK, map[string]string{"status": "resolved"})
}

// ─── 结构化提问回复 ───

// questionAnswerRequest 前端提交的提问回答。
// cancelled=true 表示用户主动放弃回答，后端将收到取消错误而不是空答案。
type questionAnswerRequest struct {
	ID        string `json:"id"`
	Answer    string `json:"answer"`
	Cancelled bool   `json:"cancelled"`
}

// handleQuestion 处理 POST /api/question —— 回答 ask_user_question 的提问
func (s *Server) handleQuestion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req questionAnswerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if req.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id is required"})
		return
	}
	s.session.ResolveQuestion(req.ID, req.Answer, req.Cancelled)
	writeJSON(w, http.StatusOK, map[string]string{"status": "resolved"})
}

// ─── 状态查询 ───

// handleStatus 处理 GET /api/status。
// 除运行态快照外还携带待决授权/提问负载与当前会话记录 ID：
// 前端在 SSE 重连或页面重载后据此恢复 busy 状态与弹窗，
// 弥补广播非阻塞丢弃可能造成的一致性缺口。
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	perms, questions := s.session.PendingInteractions()
	if perms == nil {
		perms = []map[string]string{}
	}
	if questions == nil {
		questions = []map[string]string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"model":               s.session.Model,
		"turn_count":          s.session.State.TurnCount,
		"busy":                s.session.Busy.Load(),
		"processing":          s.session.Processing.Load(),
		"session_id":          s.session.ID,
		"record_id":           s.session.RecordID,
		"workdir":             s.session.WorkDir(),
		"permission_mode":     s.permissionMgr.GetMode(),
		"pending_permissions": perms,
		"pending_questions":   questions,
	})
}

// handleContextUsage 处理 GET /api/context-usage：返回最近一次上下文占用快照缓存。
// 缓存由 SseEmitter 推送 context_usage 事件时写入，此处只读，
// 避免 HTTP goroutine 直接读取 agent 消息历史与 agentLoop 产生数据竞争。
func (s *Server) handleContextUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, s.session.ContextUsage())
}

// ─── 会话管理 ───

// handleSessions 处理 /api/sessions 路由（GET 列表 / POST 新建）。
func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// 会话管理器不可用（数据目录不可写）时返回空列表而非 nil 指针崩溃，
		// 前端表现为"暂无历史会话"，对话功能仍可使用
		if s.sessionMgr == nil {
			writeJSON(w, http.StatusOK, []any{})
			return
		}
		metas, err := s.sessionMgr.List()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, metas)

	case http.MethodPost:
		if s.sessionMgr == nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session manager unavailable"})
			return
		}
		record := s.sessionMgr.CreateSession()
		// 新会话的重置动作交给 REPL 循环串行执行（与 chat 共用 CmdCh、FIFO 保证“先重置后对话”），
		// 避免 HTTP goroutine 直接改写 agent 状态与运行中的回合产生数据竞争。
		s.session.CmdCh <- Command{Action: "new_session", SessionID: record.ID}
		writeJSON(w, http.StatusCreated, record.ToMeta())

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleSessionByID 处理 /api/sessions/{id} 路由（GET/DELETE/PATCH）。
func (s *Server) handleSessionByID(w http.ResponseWriter, r *http.Request) {
	// 从路径中提取 id
	id := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "session id required"})
		return
	}

	switch r.Method {
	case http.MethodGet:
		if s.sessionMgr == nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session manager unavailable"})
			return
		}
		// 纯只读：仅返回磁盘记录供前端渲染，不改变后端活跃会话。
		// 切换活跃会话由 POST（activate）经 REPL 串行完成，避免读写竞态。
		record, err := s.sessionMgr.Load(id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, record)

	case http.MethodPost:
		// 激活会话：投递到 REPL 循环串行执行，FIFO 保证“先激活后发消息”的次序。
		if s.session == nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session unavailable"})
			return
		}
		s.session.CmdCh <- Command{Action: "activate_session", SessionID: id}
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})

	case http.MethodDelete:
		if s.sessionMgr == nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session manager unavailable"})
			return
		}
		if err := s.sessionMgr.Delete(id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		// 删除后活跃会话由前端随后触发的 activate/new 经 REPL 串行切换；
		// 这里不再直接改写 agent 状态，避免与运行中的回合产生竞争。
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	case http.MethodPatch:
		var req struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		if req.Title == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "title is required"})
			return
		}
		if err := s.sessionMgr.Rename(id, req.Title); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"id": id, "title": req.Title})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// ─── 模型管理 ───

// handleModels 处理 /api/models 路由（GET 列表 / POST 新增）。
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// 列表接口绝不回传明文 API Key：前端只需要"是否已设置 + 掩码"做展示。
		// 明文一旦进入响应体，任何能读到该响应的页面都能取走全部密钥。
		presets := s.modelRegistry.List()
		views := make([]modelPresetView, 0, len(presets))
		for _, p := range presets {
			views = append(views, newModelPresetView(p))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"models": views,
			"active": s.modelRegistry.Active(),
		})
	case http.MethodPost:
		var req struct {
			Name      string `json:"name"`
			Type      string `json:"type"`
			BaseURL   string `json:"base_url"`
			APIKey    string `json:"api_key"`
			ModelName string `json:"model_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		if req.Name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
			return
		}
		if req.ModelName == "" {
			req.ModelName = req.Name
		}
		if req.Type == "" {
			req.Type = "openai"
		}
		preset := &model.Preset{
			Name:      req.Name,
			Type:      req.Type,
			BaseURL:   req.BaseURL,
			APIKey:    req.APIKey,
			ModelName: req.ModelName,
		}
		s.modelRegistry.Add(preset)
		writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// modelPresetView 是 GET /api/models 的响应视图。
//
// 与 model.Preset 的关键区别是不含明文 API Key，只给出"是否已设置"与掩码：
// 前端据此提示"已保存的密钥"，用户不重新输入就不会改动密钥。
type modelPresetView struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	BaseURL      string `json:"base_url,omitempty"`
	APIKeySet    bool   `json:"api_key_set"`
	APIKeyMasked string `json:"api_key_masked,omitempty"`
	ModelName    string `json:"model_name"`
}

// newModelPresetView 把预设转换为可安全返回给前端的视图。
func newModelPresetView(p *model.Preset) modelPresetView {
	return modelPresetView{
		Name:         p.Name,
		Type:         p.Type,
		BaseURL:      p.BaseURL,
		APIKeySet:    p.APIKey != "",
		APIKeyMasked: maskAPIKey(p.APIKey),
		ModelName:    p.ModelName,
	}
}

// maskAPIKey 生成密钥掩码：保留前 3 位与后 4 位，足够让用户认出是哪把密钥，
// 又不足以还原。长度不足时整体打码，避免"掩码"本身泄露短密钥。
func maskAPIKey(key string) string {
	if key == "" {
		return ""
	}
	runes := []rune(key)
	if len(runes) <= 8 {
		return "****"
	}
	return string(runes[:3]) + "…" + string(runes[len(runes)-4:])
}

// handleSelectModel 处理 POST /api/model/select
func (s *Server) handleSelectModel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if req.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	s.session.CmdCh <- Command{Action: "select_model", ModelName: req.Name}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// handleModelByID 处理 DELETE / PUT /api/models/{name}
func (s *Server) handleModelByID(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/api/models/")
	// 如果路径正好是 /api/models/test，交给 handleModelTest 处理
	if name == "test" {
		s.handleModelTest(w, r)
		return
	}
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model name required"})
		return
	}

	switch r.Method {
	case http.MethodDelete:
		if err := s.modelRegistry.Remove(name); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	case http.MethodPut:
		var req struct {
			Name      string `json:"name"`
			Type      string `json:"type"`
			BaseURL   string `json:"base_url"`
			APIKey    string `json:"api_key"`
			ModelName string `json:"model_name"`
			APIKeyRef string `json:"-"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		if req.ModelName == "" {
			req.ModelName = req.Name
		}
		if req.Type == "" {
			req.Type = "openai"
		}
		// API Key 留空表示"沿用已保存的密钥"。更新接口是整体替换语义，
		// 若不在这里回填，前端一次"只改模型名"的保存就会把密钥清空。
		if req.APIKey == "" {
			if old := s.modelRegistry.Get(name); old != nil {
				req.APIKey = old.APIKey
				req.APIKeyRef = old.APIKeyRef
			}
		}
		// 移除旧预设并添加更新后的预设
		_ = s.modelRegistry.Remove(name)
		preset := &model.Preset{
			Name:      name,
			Type:      req.Type,
			BaseURL:   req.BaseURL,
			APIKey:    req.APIKey,
			ModelName: req.ModelName,
			APIKeyRef: req.APIKeyRef,
		}
		s.modelRegistry.Add(preset)
		writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleModelTest 处理 POST /api/models/test —— 测试模型连通性
func (s *Server) handleModelTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name      string `json:"name"`
		Type      string `json:"type"`
		BaseURL   string `json:"base_url"`
		APIKey    string `json:"api_key"`
		ModelName string `json:"model_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}

	// 编辑已有模型时前端不再回传明文密钥，只带模型名：这里按名称回填已保存的配置，
	// 让"测试连通性"无需用户重新输入密钥也能验证。
	if req.Name != "" && req.Name != "_test_" {
		if saved := s.modelRegistry.Get(req.Name); saved != nil {
			if req.APIKey == "" {
				req.APIKey = saved.APIKey
			}
			if req.BaseURL == "" {
				req.BaseURL = saved.BaseURL
			}
			if req.Type == "" {
				req.Type = saved.Type
			}
			if req.ModelName == "" {
				req.ModelName = saved.ModelName
			}
		}
	}

	preset := &model.Preset{
		Name:      "_test_",
		Type:      req.Type,
		BaseURL:   req.BaseURL,
		APIKey:    req.APIKey,
		ModelName: req.ModelName,
	}
	client, modelName := model.BuildClient(preset)

	// 发送一条最小消息测试连通性
	_, err := client.Chat(modelName, []clients.Message{
		{Role: "user", Content: "hi"},
	}, nil, nil)
	if err != nil {
		msg := fmt.Sprintf("Connection failed: %v", err)
		// 对常见网络错误给出更友好的提示
		errStr := err.Error()
		if strings.Contains(errStr, "no such host") || strings.Contains(errStr, "dial tcp") && strings.Contains(errStr, "lookup") {
			msg += " | Hint: DNS resolution failed — the API endpoint may not be accessible from your network. Try using a VPN, proxy, or an alternative endpoint."
		} else if strings.Contains(errStr, "timeout") || strings.Contains(errStr, "deadline exceeded") {
			msg += " | Hint: Request timed out — check your network connection or increase the timeout."
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "error",
			"message": msg,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"message": "Connection successful",
	})
}

// ─── 工作目录管理 ───

// handleWorkDir 处理 /api/workdir：GET 查询当前工作目录，POST 请求切换工作目录。
//
// 切换动作通过 CmdCh 投递给 REPL 循环串行执行：REPL 会校验目录有效性，
// 并同步更新 toolCtx.WorkPath 与系统提示词管道，最后经 SSE 反馈结果。
// 这样做可保证与 agentLoop 对工作目录的读取互斥，避免数据竞争。
func (s *Server) handleWorkDir(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"path": s.session.WorkDir()})

	case http.MethodPost:
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		path := strings.TrimSpace(req.Path)
		if path == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
			return
		}
		s.session.CmdCh <- Command{Action: "set_workdir", WorkDir: path}
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// ─── 技能目录 ───

// skillsResponse GET /api/skills 的响应体。
type skillsResponse struct {
	Skills []skills.SkillManifest `json:"skills"`
	Count  int                    `json:"count"`
}

// handleSkills 处理 GET /api/skills：列出全部已加载的 skill 元信息。
//
// 前端在输入框键入 "/" 时用该目录渲染扩展框，用户选中后以对话消息的形式
// 触发模型调用 load_skill 工具载入完整技能正文，因此这里只需返回展示字段。
// skill 属于可选能力：注册表未注入或目录为空时返回空列表，而不是错误。
func (s *Server) handleSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	resp := skillsResponse{Skills: []skills.SkillManifest{}}
	if s.skillRegistry != nil {
		resp.Skills = s.skillRegistry.Manifests()
		resp.Count = len(resp.Skills)
	}
	writeJSON(w, http.StatusOK, resp)
}

// ─── 权限配置管理 ───

// permissionConfigResponse 权限配置的对外 JSON 响应体。
type permissionConfigResponse struct {
	Mode        permission.Mode   `json:"mode"`
	Interactive bool              `json:"interactive"`
	DenyRules   []permission.Rule `json:"deny_rules"`
	AllowRules  []permission.Rule `json:"allow_rules"`
}

// handlePermissionConfig 处理 /api/permission/config：
// GET 返回当前权限配置快照，PUT 在运行时更新模式与 deny/allow 规则。
//
// permission.Manager 内部以读写锁保护，故此处可直接同步更新并立即返回最新快照，
// 无需经过 REPL 循环。
func (s *Server) handlePermissionConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.buildPermissionConfigResponse())

	case http.MethodPut:
		var req struct {
			Mode       string            `json:"mode"`
			DenyRules  []permission.Rule `json:"deny_rules"`
			AllowRules []permission.Rule `json:"allow_rules"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
			return
		}
		// 模式为空时保持不变；非空时由 SetMode 校验（非法值回退到 default）
		if strings.TrimSpace(req.Mode) != "" {
			s.permissionMgr.SetMode(permission.Mode(strings.TrimSpace(req.Mode)))
		}
		// 规范化规则行为：deny 列表统一为 deny，allow 列表统一为 allow，
		// 与 Check 中"按列表归属决定行为"的语义保持一致
		deny := normalizeRules(req.DenyRules, permission.BehaviorDeny)
		allow := normalizeRules(req.AllowRules, permission.BehaviorAllow)
		s.permissionMgr.UpdateRules(deny, allow)

		writeJSON(w, http.StatusOK, s.buildPermissionConfigResponse())

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// buildPermissionConfigResponse 基于权限管理器快照与全局配置组装响应体。
func (s *Server) buildPermissionConfigResponse() permissionConfigResponse {
	snap := s.permissionMgr.Snapshot()
	interactive := false
	if s.config != nil {
		interactive = s.config.Permission.Interactive
	}
	return permissionConfigResponse{
		Mode:        snap.Mode,
		Interactive: interactive,
		DenyRules:   snap.DenyRules,
		AllowRules:  snap.AllowRules,
	}
}

// normalizeRules 拷贝规则列表并强制其行为字段与所属列表语义一致，
// 同时去除首尾空白，避免前端传入空值或错误的 behavior 影响判定。
func normalizeRules(rules []permission.Rule, behavior permission.Behavior) []permission.Rule {
	out := make([]permission.Rule, 0, len(rules))
	for _, r := range rules {
		out = append(out, permission.Rule{
			Tool:     strings.TrimSpace(r.Tool),
			Behavior: behavior,
			Path:     strings.TrimSpace(r.Path),
			Content:  strings.TrimSpace(r.Content),
		})
	}
	return out
}

// ─── 辅助函数 ───

// writeJSON 将数据序列化为 JSON 写入响应。
func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}
