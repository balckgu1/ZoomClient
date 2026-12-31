package main

// 本文件实现各输出模式（web / cli）的 REPL 运行循环：
// runWebREPL 驱动 web 服务与消息分发，runCLIREPL 驱动逐行 CLI 前端。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"zoomClient/clients"
	"zoomClient/logger"
	"zoomClient/session"
	"zoomClient/tools"
	"zoomClient/ui"
	"zoomClient/web"

	"go.uber.org/zap"
)

// isStopChClosed 报告 stop 通道是否已被关闭（用户主动中断了本轮生成）。
// nil 通道视为未中断。用于回合结束时决定是否跳过同步记忆抽取。
func isStopChClosed(stopCh <-chan struct{}) bool {
	if stopCh == nil {
		return false
	}
	select {
	case <-stopCh:
		return true
	default:
		return false
	}
}

// activateWebSession 将 web 会话切换到指定 id：从磁盘加载（未落盘的新会话按空会话处理），
// 串行落到 agent 真实状态 s.State 上，并同步 web 会话镜像与上下文洞察快照。
func activateWebSession(s *AgentSession, ws *web.Session, mgr *session.Manager, srv *web.Server, id string) {
	if id == "" || mgr == nil {
		return
	}
	// 切换走当前会话前，同步抽取未处理的增量记忆窗口（阻塞），避免记忆丢失
	s.runMemoryExtraction(false)

	record, err := mgr.Load(id)
	if err == nil {
		s.State.Messages = record.Messages
		s.State.TurnCount = record.TurnCount
		s.SessionRecordID = record.ID
		s.IsNewSession = false
		s.cachedTitle = record.Title
		ws.RecordID = record.ID
		ws.IsNew = false
		ws.ExistingTitle = record.Title
		ws.ExistingCreatedAt = record.CreatedAt
		restoreCtxTimeline(s, mgr, record.ID, s.Cfg.Compact.ContextLimit)
		s.Em.EmitInfo(fmt.Sprintf("已切换到会话：%s", record.Title))
	} else {
		// 未落盘的空会话（如新建后未发消息）或已失效 id：按空会话激活
		s.State.Messages = nil
		s.State.TurnCount = 0
		s.SessionRecordID = id
		s.IsNewSession = true
		s.cachedTitle = ""
		ws.RecordID = id
		ws.IsNew = true
		ws.ExistingTitle = ""
		ws.ExistingCreatedAt = time.Time{}
		restoreCtxTimeline(s, mgr, id, s.Cfg.Compact.ContextLimit)
		s.Em.EmitInfo("已切换到新会话")
	}
	// 消息序列已整体替换：把记忆游标对齐到新序列末尾，避免把落盘历史当增量重抽
	if s.MemoryExtractor != nil {
		s.MemoryExtractor.PrimeCursor(s.State.Messages)
	}
	srv.PushTimelineHead()
}

// newWebSession 将 web 会话切换为给定 id 的全新空会话（镜像 CLI 的 /session new）。
func newWebSession(s *AgentSession, ws *web.Session, srv *web.Server, id string) {
	if id == "" {
		return
	}
	// 丢弃当前消息序列前，同步抽取未处理的增量窗口（阻塞），避免记忆丢失
	s.runMemoryExtraction(false)
	s.State.Messages = nil
	s.State.TurnCount = 0
	s.SessionRecordID = id
	s.IsNewSession = true
	s.cachedTitle = ""
	ws.RecordID = id
	ws.IsNew = true
	ws.ExistingTitle = ""
	ws.ExistingCreatedAt = time.Time{}
	if s.CtxRecorder != nil {
		s.CtxRecorder.Reset()
	}
	// 空会话序列重置：同步对齐记忆游标，避免残留游标指向旧序列造成误抽
	if s.MemoryExtractor != nil {
		s.MemoryExtractor.PrimeCursor(s.State.Messages)
	}
	srv.PushTimelineHead()
	s.Em.EmitInfo("已新建会话")
}

// runWebREPL 启动 web 服务器并运行 web 模式的 REPL 循环。noBrowser 为 true 时跳过自动打开浏览器（桌面壳自带窗口）。
func runWebREPL(ctx context.Context, s *AgentSession, webSess *web.Session, webPort int, sessMgr *session.Manager, noBrowser bool) {
	log := logger.Log
	// 让 Web 会话与 agent 循环共享同一个 State 指针：二者原本是不同对象，
	// 导致 /api/status 读取与实际 agent 状态脱节。共享后所有会话状态读写落在同一处。
	webSess.State = s.State
	// 初始化工作目录镜像，使 GET /api/workdir 立即可返回当前目录
	webSess.SetWorkDir(s.ToolCtx.WorkPath)
	// 通过依赖注入创建 Web Server，聚合会话、模型、工具上下文、权限与提示词管道等后端能力
	webServer := web.NewServer(web.ServerDeps{
		Session:       webSess,
		SessionMgr:    sessMgr,
		ModelRegistry: s.ModelRegistry,
		SkillRegistry: s.SkillRegistry,
		ToolCtx:       s.ToolCtx,
		PermissionMgr: s.PermissionMgr,
		Pipeline:      s.Pipeline,
		Config:        s.Cfg,
		Recorder:      s.CtxRecorder,
	}, webPort)
	// 运行 HTTP 服务器
	go func() {
		log.Info("Web server starting", zap.String("addr", webServer.Addr()))
		if err := webServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("Web server error", zap.Error(err))
		}
	}()
	// 启动 SSE fan-out hub：排空 EventCh 并分发到各连接，避免无人消费时阻塞 agentLoop
	go webSess.RunEventHub(ctx)
	// 启动时推送一次上下文占用快照：前端首屏指示器与 GET /api/context-usage 缓存立即可用
	emitContextUsageWeb(s, s.Pipeline.BuildSystemPrompt(), s.Registry.GetAll())
	// 短暂延迟后打开浏览器（桌面壳模式跳过）
	if !noBrowser {
		go func() {
			time.Sleep(500 * time.Millisecond)
			url := webServer.Addr()
			var cmd *exec.Cmd
			switch runtime.GOOS {
			case "windows":
				cmd = exec.Command("cmd", "/c", "start", url)
			case "darwin":
				cmd = exec.Command("open", url)
			default:
				cmd = exec.Command("xdg-open", url)
			}
			tools.HideConsole(cmd)
			if err := cmd.Start(); err != nil {
				logger.Log.Warn("Failed to open browser", zap.String("url", url), zap.Error(err))
			}
		}()
	}
	log.Info("Web UI available at", zap.String("url", webServer.Addr()))

	// Web REPL 循环：从 CmdCh 读取命令，并支持 ctx 取消
	for {
		select {
		case <-ctx.Done():
			log.Info("Received interrupt signal, shutting down web server...")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := webServer.Shutdown(shutdownCtx); err != nil {
				log.Warn("Web server shutdown error", zap.Error(err))
			}
			cancel()
			return

		case cmd, ok := <-webSess.CmdCh:
			if !ok {
				log.Info("Web session CmdCh closed")
				return
			}
			// 标记命令处理开始：覆盖 activate/new/clear/compact 的阻塞记忆抽取
			webSess.Processing.Store(true)
			switch cmd.Action {
			case "chat":
				// 将agent状态设置为忙碌
				webSess.Busy.Store(true)

				// 推送一次思考事件到前端
				s.Em.EmitPhase("thinking", nil)

				// 追加用户消息到会话消息中
				s.CtxRecorder.RecordUserMessage(cmd.Message)
				s.State.Messages = append(s.State.Messages, clients.Message{Role: "user", Content: cmd.Message})
				prepareExperienceReminder(ctx, s, cmd.Message)
				// 为本轮生成创建一个新的停止通道（随每轮重建，避免残留关闭状态误伤新回合）
				stopCh := webSess.NewStopCh()
				agentLoop(s, stopCh)
				// 每轮结束后同步执行记忆抽取，跑完才结束该轮。用户主动中断时跳过抽取
				if !isStopChClosed(stopCh) {
					s.runMemoryExtraction(true)
				}
				webSess.Busy.Store(false)
				s.Em.EmitDone()

				// 每轮结束后保存会话
				title := webSess.ExistingTitle
				if title == "" || title == "NewSession" {
					title = "NewSession"
				}
				createdAt := time.Now()
				if !webSess.ExistingCreatedAt.IsZero() {
					createdAt = webSess.ExistingCreatedAt
				}
				record := &session.SessionRecord{
					ID:        webSess.RecordID,
					Title:     title,
					CreatedAt: createdAt,
					UpdatedAt: time.Now(),
					Model:     s.ModelName,
					WorkDir:   webSess.WorkDir(),
					TurnCount: s.State.TurnCount,
					Messages:  s.State.Messages,
				}
				// 会话管理器不可用（数据目录不可写等）时跳过持久化，避免 nil 指针崩溃
				if sessMgr != nil {
					if err := sessMgr.Save(record); err != nil {
						log.Warn("save session failed", zap.Error(err))
					}
				}
				// 上下文洞察快照随会话一并落盘
				saveCtxTimeline(s, sessMgr, webSess.RecordID)

				// 仅为新会话（非从磁盘加载的）生成标题
				if webSess.IsNew && sessMgr != nil {
					webSess.IsNew = false
					go func() {
						generatedTitle, err := sessMgr.GenerateTitle(record)
						if err != nil {
							log.Warn("generate title failed", zap.Error(err))
							return
						}
						if generatedTitle != "" {
							record.Title = generatedTitle
							webSess.ExistingTitle = generatedTitle
							if serr := sessMgr.Save(record); serr != nil {
								log.Warn("save title failed", zap.Error(serr))
							}
							// 通过 SSE 推送标题更新
							if sseEm, ok := s.Em.(*web.SseEmitter); ok {
								sseEm.EmitSessionRenamed(record.ID, generatedTitle)
							}
						}
					}()
				}

			case "select_model":
				prevModel := s.ModelName
				if err := s.SwitchModel(cmd.ModelName); err != nil {
					s.Em.EmitError("model", fmt.Sprintf("switch failed: %s", err.Error()))
				} else {
					s.CtxRecorder.RecordModelSwitch(prevModel, s.ModelName)
					s.Em.EmitInfo(fmt.Sprintf("Switched to model %q (%s)", cmd.ModelName, s.ModelName))
					if webSess != nil {
						webSess.Model = s.ModelName
					}
				}

			case "set_workdir":
				// 切换工作目录：在 REPL 循环内串行执行，与 agentLoop 对 WorkPath 的读取互斥，避免数据竞争
				absDir, absErr := filepath.Abs(cmd.WorkDir)
				if absErr != nil {
					s.Em.EmitError("workdir", fmt.Sprintf("invalid path %q: %s", cmd.WorkDir, absErr.Error()))
					break
				}
				info, statErr := os.Stat(absDir)
				if statErr != nil || !info.IsDir() {
					s.Em.EmitError("workdir", fmt.Sprintf("not a valid directory: %s", absDir))
					break
				}
				// 更新工具沙箱根目录，并热更新系统提示词中的工作目录
				s.ToolCtx.WorkPath = absDir
				if s.Pipeline != nil {
					s.Pipeline.UpdateWorkDir(absDir)
				}
				webSess.SetWorkDir(absDir)
				log.Info("Working directory switched", zap.String("workdir", absDir))
				s.Em.EmitInfo(fmt.Sprintf("Working directory switched to %s", absDir))
				// 推送专用事件，便于前端可靠地同步工作目录状态（而非解析提示文本）
				if sseEm, ok := s.Em.(*web.SseEmitter); ok {
					sseEm.EmitSystem("workdir_changed", map[string]string{"path": absDir})
				}

			case "activate_session":
				// 激活指定会话：从磁盘加载（或按空会话处理未落盘的新会话），
				// 串行落到 agent 真实状态，避免 HTTP goroutine 直接改写造成竞态。
				activateWebSession(s, webSess, sessMgr, webServer, cmd.SessionID)

			case "new_session":
				// 新建空会话：重置 agent 状态与回退到新 record id。
				newWebSession(s, webSess, webServer, cmd.SessionID)

			default:
				// 先复位 Processing，避免 exit 路径提前 return 时残留处理中状态
				webSess.Processing.Store(false)
				if handleSessionCommand(cmd.Action, s) {
					shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					if err := webServer.Shutdown(shutdownCtx); err != nil {
						log.Warn("Web server shutdown error", zap.Error(err))
					}
					cancel()
					return
				}
			}
			webSess.Processing.Store(false)
		}
	}
}

// runCLIREPL 运行 CLI 模式的 REPL 循环，从 stdin 读取输入。
func runCLIREPL(s *AgentSession, view *ui.Renderer) {
	defer view.Close()
	for {
		input, ok := view.PromptUser()
		if !ok {
			s.Em.EmitInfo("EOF, exiting...")
			break
		}
		if input == "" {
			continue
		}
		// 斜杠命令处理
		if strings.HasPrefix(input, "/") {
			if handleSlashCommand(input, s) {
				break // 退出（/exit）
			}
			continue
		}
		// 追加用户消息并运行 agentLoop
		s.CtxRecorder.RecordUserMessage(input)
		s.State.Messages = append(s.State.Messages, clients.Message{Role: "user", Content: input})
		prepareExperienceReminder(context.Background(), s, input)
		agentLoop(s, nil)
		// 每轮结束后同步执行记忆抽取（阻塞），随后补发 done（api/Tauri 模式需要真实 done 事件）
		s.runMemoryExtraction(true)
		s.Em.EmitDone()

		// 每轮结束后保存会话
		if s.SessionMgr != nil {
			record := &session.SessionRecord{
				ID:        s.SessionRecordID,
				Title:     "NewSession",
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
				Model:     s.ModelName,
				WorkDir:   s.ToolCtx.WorkPath,
				TurnCount: s.State.TurnCount,
				Messages:  s.State.Messages,
			}
			if err := s.SessionMgr.Save(record); err != nil {
				logger.Log.Warn("save session failed", zap.Error(err))
			}
			// 上下文洞察快照随会话一并落盘
			saveCtxTimeline(s, s.SessionMgr, s.SessionRecordID)
			// 为新会话生成标题（异步）
			if s.IsNewSession {
				s.IsNewSession = false
				go func() {
					generatedTitle, err := s.SessionMgr.GenerateTitle(record)
					if err != nil {
						logger.Log.Warn("generate title failed", zap.Error(err))
						return
					}
					if generatedTitle != "" {
						record.Title = generatedTitle
						if serr := s.SessionMgr.Save(record); serr != nil {
							logger.Log.Warn("save title failed", zap.Error(serr))
						}
						s.Em.EmitInfo(fmt.Sprintf("Session title: %s", generatedTitle))
					}
				}()
			}
		}

		s.Em.EmitTurnSeparator()
	}
}
