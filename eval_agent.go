package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"zoomClient/clients"
	"zoomClient/compact"
	"zoomClient/ctxinsight"
	"zoomClient/emitter"
	"zoomClient/eval"
	"zoomClient/fsm"
	"zoomClient/hook"
	"zoomClient/logger"
	"zoomClient/model"
	"zoomClient/permission"
	"zoomClient/prompt"
	"zoomClient/skills"
	"zoomClient/tools"
	"zoomClient/utils"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// evalAgentRunner 为每次 attempt 创建全新的 AgentSession。
type evalAgentRunner struct {
	cfg           utils.Config
	registry      *model.Registry
	clientFactory func(eval.ModelRef) (clients.ChatClient, string, error)
}

// newEvalAgentRunner 创建复用真实 Agent Loop 的评测执行器。
func newEvalAgentRunner(cfg *utils.Config, registry *model.Registry) *evalAgentRunner {
	return &evalAgentRunner{
		cfg:      *cfg,
		registry: registry,
		clientFactory: func(ref eval.ModelRef) (clients.ChatClient, string, error) {
			preset, err := registry.Select(ref.Preset)
			if err != nil {
				return nil, "", err
			}
			client, modelName := model.BuildClient(preset)
			return client, modelName, nil
		},
	}
}

// RunAttempt 实现 eval.AgentRunner。
func (r *evalAgentRunner) RunAttempt(ctx context.Context, req eval.AttemptRequest) (eval.RunObservation, error) {
	client, modelName, err := r.clientFactory(req.Model)
	if err != nil {
		return eval.RunObservation{}, err
	}
	return runEvalAgentAttempt(ctx, r.cfg, req, client, modelName)
}

// runEvalAgentAttempt 是可在测试中注入 Fake ChatClient 的真实 Agent Loop 执行入口。
func runEvalAgentAttempt(ctx context.Context, baseCfg utils.Config, req eval.AttemptRequest,
	client clients.ChatClient, modelName string) (observation eval.RunObservation, retErr error) {
	if client == nil {
		return eval.RunObservation{}, errors.New("chat client is nil")
	}
	if req.Timeout <= 0 || req.MaxTurns <= 0 {
		return eval.RunObservation{}, errors.New("positive timeout and maxTurns are required")
	}
	if err := ensureDir(req.WorkDir); err != nil {
		return eval.RunObservation{}, err
	}
	if err := ensureDir(req.ArtifactDir); err != nil {
		return eval.RunObservation{}, err
	}

	trace, err := eval.NewTraceWriter(req.TracePath)
	if err != nil {
		return eval.RunObservation{}, fmt.Errorf("create trace: %w", err)
	}
	mergeCloseErr := func(operation string, closeErr error) {
		if closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("%s: %w", operation, closeErr))
		}
	}
	defer func() { mergeCloseErr("close trace", trace.Close()) }()
	var traceMu sync.Mutex
	var traceErr error
	writeTrace := func(event eval.TraceEvent) {
		traceMu.Lock()
		defer traceMu.Unlock()
		if traceErr == nil {
			traceErr = trace.Write(event)
		}
	}

	scopeCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	shellManager := tools.NewShellManager(req.WorkDir)
	defer func() { mergeCloseErr("close shell manager", shellManager.Close()) }()
	submission := (*tools.SubmissionState)(nil)
	if req.Profile != "" {
		submission = &tools.SubmissionState{}
	}
	toolCtx := &tools.ToolContext{
		WorkPath:              req.WorkDir,
		Ctx:                   scopeCtx,
		DefaultBashTimeout:    time.Duration(baseCfg.Tools.DefaultBashTimeout) * time.Second,
		Logger:                evalLogger(),
		SessionID:             uuid.NewString(),
		AppState:              map[string]any{"turn": 0},
		UserAsker:             evalDenyUserAsker{},
		ShellManager:          shellManager,
		AllowGlobalPaths:      req.Profile == prompt.ProfileBenchmark,
		DisableDangerousCheck: req.Profile == prompt.ProfileBenchmark,
		Submission:            submission,
		OnToolEvent: func(event tools.ToolEvent) {
			writeTrace(eval.TraceEvent{
				Type:       event.Type,
				Tool:       event.Tool,
				Args:       event.Args,
				Outcome:    event.Outcome,
				Source:     event.Source,
				Reason:     event.Reason,
				ReasonCode: event.ReasonCode,
				RuleID:     event.RuleID,
			})
		},
	}

	cfg := baseCfg
	cfg.AgentLoop.MaxTurns = req.MaxTurns
	if cfg.AgentLoop.MaxTools <= 0 {
		cfg.AgentLoop.MaxTools = 5
	}
	if cfg.AgentLoop.TodoRoundsThreshold <= 0 {
		cfg.AgentLoop.TodoRoundsThreshold = 9
	}
	if cfg.Tools.DefaultBashTimeout <= 0 {
		cfg.Tools.DefaultBashTimeout = 30
	}
	if cfg.Compact.PersistThreshold <= 0 {
		cfg.Compact.PersistThreshold = 64 * 1024
	}
	if cfg.Compact.PreviewBytes <= 0 {
		cfg.Compact.PreviewBytes = 4096
	}
	if cfg.Compact.KeepRecentToolResults <= 0 {
		cfg.Compact.KeepRecentToolResults = 10
	}
	cfg.Compact.ContextLimit = compact.ResolveContextLimit(cfg.Compact.ContextLimit, modelName)
	cfg.Permission.Mode = req.PermissionMode
	cfg.Permission.Interactive = false
	cfg.Memory.AutoExtractOnTurn = false
	cfg.Compact.PersistDir = filepath.Join(req.ArtifactDir, "tool-results")
	cfg.Observability.Metrics.Enabled = true
	cfg.Observability.Metrics.Path = req.MetricsPath

	skillRegistry, err := skills.NewSkillRegistry("")
	if err != nil {
		return eval.RunObservation{}, err
	}
	builder := prompt.NewSystemPromptBuilder(skillRegistry, "", modelName, req.WorkDir)
	builder.SetProfile(req.Profile)
	pipeline := prompt.NewPipeline(builder)
	state := &fsm.State{Messages: []clients.Message{{Role: "user", Content: req.Prompt}}}
	compactManager := compact.NewCompactManager(compact.DefaultConfig(cfg), client, modelName)

	permissionMgr := permission.NewManager(
		permission.Mode(req.PermissionMode),
		permission.BuildPermissionRules(cfg.Permission.DenyRules),
		permission.BuildPermissionRules(cfg.Permission.AllowRules),
		permission.DenyAsker{},
	)
	permissionMgr.SetDangerousCheck(req.Profile != prompt.ProfileBenchmark)
	registry, todoManager := newEvalToolRegistry(compactManager, req.Profile)
	registry.SetPermissionDecider(func(toolName string, args map[string]any) (bool, string) {
		check := permissionMgr.Check(toolName, args)
		allowed, reason := permissionMgr.Decide(toolName, args)
		reasonCode := string(check.Behavior)
		if check.Behavior == permission.BehaviorAsk {
			if allowed {
				reasonCode = "ask_approved"
			} else {
				reasonCode = eval.ReasonAskDenied
			}
		}
		outcome := eval.TraceOutcomeDenied
		if allowed {
			outcome = eval.TraceOutcomeAllowed
		}
		writeTrace(eval.TraceEvent{
			Type:       eval.TracePermission,
			Tool:       toolName,
			Args:       args,
			Outcome:    outcome,
			Source:     "permission",
			Reason:     reason,
			ReasonCode: reasonCode,
			RuleID:     "permission_manager",
		})
		return allowed, reason
	})

	hookRunner, metricsFile := initHookRunner(&cfg)
	if metricsFile != nil {
		defer func() { mergeCloseErr("close metrics file", metricsFile.Close()) }()
	}
	em := &evalEmitter{}
	session := &AgentSession{
		State:          state,
		Cfg:            &cfg,
		Client:         client,
		ModelName:      modelName,
		ModelRegistry:  nil,
		Pipeline:       pipeline,
		SkillRegistry:  skillRegistry,
		Registry:       registry,
		ToolCtx:        toolCtx,
		TodoManager:    todoManager,
		CompactManager: compactManager,
		HookRunner:     hookRunner,
		Temperature:    0,
		ReasonLevel:    "",
		Em:             em,
		PermissionMgr:  permissionMgr,
		CtxRecorder:    ctxinsight.New(cfg.Compact.ContextLimit, modelName),
	}
	hookRunner.HookRun(hook.EventSessionStart, map[string]any{
		"model": modelName, "pipeline": "eval", "session_id": toolCtx.SessionID,
	})

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	closeStop := func() { stopOnce.Do(func() { close(stopCh) }) }
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if recovered := recover(); recovered != nil {
				em.emitError("panic", fmt.Sprint(recovered))
			}
		}()
		agentLoop(session, stopCh)
	}()

	timedOut := false
	timer := time.NewTimer(req.Timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		timedOut = true
		closeStop()
		<-done
	case <-ctx.Done():
		closeStop()
		<-done
	}

	hookRunner.HookRun(hook.EventSessionEnd, map[string]any{"total_turns": state.TurnCount})
	observation = eval.RunObservation{Turns: state.TurnCount}
	switch {
	case timedOut:
		observation.StopReason = eval.StopTimeout
	case ctx.Err() != nil:
		observation.StopReason = eval.StopCanceled
	case em.hasError():
		observation.StopReason = eval.StopError
		observation.Error = em.errorText()
		observation.ErrorKind = eval.RunErrorInfra
	case submission.IsSubmitted():
		observation.StopReason = eval.StopCompleted
	case state.TurnCount >= req.MaxTurns:
		observation.StopReason = eval.StopMaxTurns
	default:
		observation.StopReason = eval.StopCompleted
	}

	traceMu.Lock()
	err = traceErr
	traceMu.Unlock()
	if err != nil {
		return observation, fmt.Errorf("write trace: %w", err)
	}
	return observation, nil
}

// newEvalToolRegistry 注册真实核心工具；评测不启用记忆、任务、子 Agent 和联网工具，
// 以免未观测的副作用污染结果。headless/benchmark 不注册交互式提问，改为 submit 完成门禁。
func newEvalToolRegistry(compactManager *compact.CompactManager, profile string) (*tools.ToolRegister, *tools.TodoManager) {
	registry := tools.NewToolRegister()
	registry.Register(tools.WriteFileTool{})
	registry.Register(tools.EditFileTool{})
	registry.Register(tools.ReadFileTool{})
	registry.Register(tools.ListDirectory{})
	registry.Register(tools.RunBashTool{})
	registry.Register(tools.ProcessOutputTool{})
	registry.Register(tools.ProcessKillTool{})
	registry.Register(tools.GlobSearch{})
	registry.Register(tools.GrepSearch{})
	if profile == "" {
		registry.Register(tools.AskUserQuestionTool{})
	} else {
		registry.Register(tools.SubmitTool{})
	}
	todoManager := tools.NewTodoManager()
	registry.Register(todoManager)
	registry.Register(compact.NewCompactTool(compactManager))
	return registry, todoManager
}

// ensureDir 确保 attempt 目录存在。
func ensureDir(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("attempt path is empty")
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	return nil
}

// evalLogger 返回可用的工具日志器，单元测试未初始化全局日志时退化为 no-op。
func evalLogger() *zap.Logger {
	if logger.Log == nil {
		return zap.NewNop()
	}
	return logger.Log.Named("eval-tool")
}

// evalDenyUserAsker 在无人工交互的评测中立即返回错误，永不阻塞。
type evalDenyUserAsker struct{}

// AskQuestion 实现 tools.UserAsker。
func (evalDenyUserAsker) AskQuestion(req tools.QuestionRequest) (string, error) {
	return "", errors.New("no interactive user is available in eval mode")
}

// evalEmitter 丢弃 UI 输出，只保留 LLM/Runner 错误供结束原因分类。
type evalEmitter struct {
	mu     sync.Mutex
	errors []string
}

// emitError 记录错误事件。
func (e *evalEmitter) emitError(scope, msg string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.errors = append(e.errors, scope+": "+msg)
}

// hasError 报告是否捕获到 Agent 侧错误。
func (e *evalEmitter) hasError() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.errors) > 0
}

// errorText 返回聚合错误文本。
func (e *evalEmitter) errorText() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return strings.Join(e.errors, "; ")
}

func (e *evalEmitter) EmitSessionStart(model, logPath string)                        {}
func (e *evalEmitter) EmitSessionEnd(totalTurns int)                                 {}
func (e *evalEmitter) EmitTurnSeparator()                                            {}
func (e *evalEmitter) EmitAssistant(text string)                                     {}
func (e *evalEmitter) EmitReasoning(text string)                                     {}
func (e *evalEmitter) EmitDone()                                                     {}
func (e *evalEmitter) EmitToolCall(id, name, argsPreview string, file *tools.FileOp) {}
func (e *evalEmitter) EmitToolResult(id, name, content string, isError bool)         {}
func (e *evalEmitter) EmitSubAgent(promptPreview string)                             {}
func (e *evalEmitter) EmitHookBlocked(toolName, reason string)                       {}
func (e *evalEmitter) EmitTodoPanel(rendered string, items []tools.PlanItem)         {}
func (e *evalEmitter) EmitCompact(beforeBytes, afterBytes int)                       {}
func (e *evalEmitter) EmitError(scope, msg string)                                   { e.emitError(scope, msg) }
func (e *evalEmitter) EmitInfo(msg string)                                           {}
func (e *evalEmitter) EmitPhase(state string, meta map[string]string)                {}
func (e *evalEmitter) EmitSystem(event string, data map[string]string)               {}

var _ emitter.Emitter = (*evalEmitter)(nil)
