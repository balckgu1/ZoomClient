package main

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"zoomClient/clients"
	"zoomClient/ctxinsight"
	"zoomClient/fsm"
	"zoomClient/hook"
	"zoomClient/logger"
	"zoomClient/memory"
	"zoomClient/model"
	"zoomClient/prompt"
	"zoomClient/session"
	"zoomClient/skills"
	"zoomClient/tools"
	"zoomClient/utils"
	"zoomClient/web"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// desktopDataDir 桌面端用户可写数据根目录（如 %LOCALAPPDATA%\ZoomClient）。
// 由 desktop_main.go 在 runApp 前赋值；为空表示 CLI/Web 模式，沿用 cwd 相对路径。
var desktopDataDir string

// fatalHandler 致命错误钩子：桌面端弹原生对话框后退出，避免 windowsgui 下无声崩溃。
// 为空时回退到 logger.Fatal（CLI 行为）。
var fatalHandler func(msg string)

// appFatal 报告启动期致命错误。桌面端经 fatalHandler 可视化，CLI 走 logger.Fatal。
func appFatal(msg string) {
	if fatalHandler != nil {
		fatalHandler(msg)
		return
	}
	logger.Log.Fatal(msg)
}

const startupSkillLoadFailedCategory = "skill_load_failed"

func loadStartupSkillRegistry(log *zap.Logger, dirs []string) *skills.SkillRegistry {
	registry, err := skills.NewSkillRegistryMulti(dirs)
	if err == nil {
		return registry
	}
	if log != nil {
		log.Warn(
			"skill load failed",
			zap.String("category", startupSkillLoadFailedCategory),
		)
	}
	registry, err = skills.NewSkillRegistry("")
	if err != nil && log != nil {
		log.Warn(
			"skill registry fallback failed",
			zap.String("category", startupSkillLoadFailedCategory),
		)
	}
	return registry
}

// runApp 按 flags 装配并运行整个 agent 应用，ctx 取消时优雅退出。
func runApp(ctx context.Context, flags cliFlags) {
	// 初始化日志：桌面端写入用户可写数据目录，避免 cwd 无写权限导致启动失败
	if desktopDataDir != "" {
		logger.InitWithDir(filepath.Join(desktopDataDir, "logs"))
	} else {
		logger.Init()
	}
	defer logger.Sync()
	log := logger.Log

	// 加载配置
	utils.InitConfigWithDir(flags.ConfigDir)
	cfg := utils.GetConfig()

	// 桌面端把全部可写数据目录重定位到用户目录：
	// 双击/快捷方式启动时 cwd 不可控且可能无写权限，相对路径会导致运行期崩溃
	if desktopDataDir != "" {
		cfg.Session.Dir = filepath.Join(desktopDataDir, "sessions")
		cfg.Memory.Dir = filepath.Join(desktopDataDir, "memory")
		cfg.Tasks.Dir = filepath.Join(desktopDataDir, "tasks")
		cfg.Compact.PersistDir = filepath.Join(desktopDataDir, "task_outputs", "tool-results")
		if cfg.Observability.Metrics.Enabled {
			cfg.Observability.Metrics.Path = filepath.Join(desktopDataDir, "logs", "metrics.jsonl")
		}
	}

	// 初始化模型注册表（模型后端唯一来源：config/models.yaml）
	configDir := flags.ConfigDir
	if configDir == "" {
		configDir = "./config"
	}
	modelRegistry := model.NewRegistry(configDir + "/models.yaml")

	// 非交互单发模式：-prompt 非空时直接执行后退出，不启动 UI/REPL。
	if flags.Prompt != "" {
		os.Exit(runOneshot(ctx, flags, *cfg, modelRegistry))
	}

	// eval 系列模式不启动 UI/REPL，直接进入 Agent CI 编排。
	if isEvalMode(flags.OutputMode) {
		if err := runEvalMode(ctx, flags, cfg, modelRegistry); err != nil {
			appFatal("Eval failed: " + err.Error())
		}
		return
	}

	// 初始化发射器与 UI
	em, view, webSess := initEmitter(flags.OutputMode)

	// 按 -m 选中的预设构建首个客户端；预设缺失时给出清晰报错
	client, modelname := initClient(modelRegistry, flags.ModelType, em)
	if webSess != nil {
		webSess.Model = modelname
	}

	// 构建工具上下文
	workDir := flags.WorkDir
	var err error
	if workDir == "" {
		workDir, err = os.Getwd()
		if err != nil {
			appFatal("Failed to get working directory: " + err.Error())
			return
		}
	} else {
		workDir, err = filepath.Abs(workDir)
		if err != nil {
			appFatal("Failed to parse working directory to absolute path: " + err.Error())
			return
		}
		// 检查目录是否存在
		if info, err := os.Stat(workDir); err != nil || !info.IsDir() {
			appFatal("Invalid work directory: " + workDir)
			return
		}
	}
	expService, expProjectID := initializeExperienceService(workDir, cfg.Experience)

	toolCtx := &tools.ToolContext{
		WorkPath:           workDir,
		Ctx:                ctx,
		DefaultBashTimeout: time.Duration(cfg.Tools.DefaultBashTimeout) * time.Second,
		Logger:             log.Named("tool"),
		SessionID:          uuid.NewString(),
		AppState:           map[string]any{"turn": 0},
		ShellManager:       tools.NewShellManager(workDir),
	}
	defer func() {
		if closeErr := toolCtx.ShellManager.Close(); closeErr != nil {
			log.Warn("Close shell manager failed", zap.Error(closeErr))
		}
	}()

	// 结构化提问通道：Web 模式通过 SSE 弹窗交互，CLI 模式通过标准输入交互
	if webSess != nil {
		toolCtx.UserAsker = web.NewWebQuestionAsker(webSess)
	} else {
		toolCtx.UserAsker = &tools.StdinUserAsker{}
	}

	// 加载基础 skill（支持个人级 + 项目级多目录，后者覆盖前者同名 skill）
	baseSkillDirs := cfg.Skills.ResolveDirs()
	baseSkillRegistry := loadStartupSkillRegistry(log, baseSkillDirs)

	// 初始化会话状态
	state := &fsm.State{Messages: []clients.Message{}, TurnCount: 0}

	// 权限系统
	permitMgr := initPermissionManager(flags.OutputMode, cfg, webSess)
	log.Info("Permission system has been enabled",
		zap.String("Mode", string(permitMgr.GetMode())),
		zap.Int("Deny rules", len(cfg.Permission.DenyRules)),
		zap.Int("Allow rules", len(cfg.Permission.AllowRules)),
	)

	// 注册工具与子代理
	registry, todoManager, compactManager := initTools(cfg, client, modelname, baseSkillRegistry, toolCtx, state, permitMgr)
	registry.SetPermissionDecider(permitMgr.Decide)

	var selectedModelPreset *model.Preset
	if modelRegistry != nil {
		selectedModelPreset = modelRegistry.Get(flags.ModelType)
	}
	source := &evolutionBaseAssetSource{
		skillRegistry: baseSkillRegistry,
		toolRegistry:  registry,
		permitManager: permitMgr,
		preset:        selectedModelPreset,
	}
	snapshot, snapshotValid := prepareEvolutionRuntime(ctx, cfg.Experience, cfg.Evolution, evolutionRuntimeDeps{
		WorkspaceDir:        workDir,
		Experience:          expService,
		ExperienceProjectID: expProjectID,
		BaseAssets:          source,
	})
	finalSkillRegistry, policyVersion := applyEvolutionRuntime(
		baseSkillDirs,
		baseSkillRegistry,
		nil,
		snapshot,
		snapshotValid,
	)

	// 构建系统提示词流水线
	promptBuilder := prompt.NewSystemPromptBuilder(finalSkillRegistry, cfg.Memory.Dir, modelname, toolCtx.WorkPath)
	pipeline := prompt.NewPipeline(promptBuilder)
	if snapshotValid && policyVersion != experiencePolicyVersion {
		promptBuilder.SetEvolutionGuidance(
			snapshot.VersionID,
			snapshot.PromptAssetSHA256,
			snapshot.PromptGuidance,
		)
	}
	log.Info("MessagePipeline initialized")

	registry.Register(skills.NewLoadSkillTool(finalSkillRegistry))

	// 钩子系统
	hookRunner, metricsFile := initHookRunner(cfg)
	if metricsFile != nil {
		defer func() {
			if err := metricsFile.Close(); err != nil {
				log.Warn("metrics file close failed", zap.Error(err))
			}
		}()
	}
	log.Info("Hook system has been enabled")

	// 组装会话并启动
	sess := &AgentSession{
		State:          state,
		Cfg:            cfg,
		Client:         client,
		ModelName:      modelname,
		ModelRegistry:  modelRegistry,
		Pipeline:       pipeline,
		Registry:       registry,
		ToolCtx:        toolCtx,
		SkillRegistry:  finalSkillRegistry,
		TodoManager:    todoManager,
		CompactManager: compactManager,
		HookRunner:     hookRunner,
		Em:             em,
		PermissionMgr:  permitMgr,
		Temperature:    0.7,
		ReasonLevel:    "high",
		CtxRecorder:    ctxinsight.New(cfg.Compact.ContextLimit, modelname),

		Experience:          expService,
		ExperienceProjectID: expProjectID,
		PolicyVersion:       policyVersion,
	}

	// Per-turn 同步增量记忆抽取器：回合结束时内联阻塞执行，跑完才结束该轮
	if cfg.Memory.AutoExtractOnTurn && cfg.Memory.Dir != "" {
		sess.MemoryExtractor = memory.NewExtractor(cfg.Memory.Dir, em)
		log.Info("Per-turn memory extraction enabled (synchronous)")
	}

	// hook1: 会话开始时
	hookRunner.HookRun(hook.EventSessionStart, map[string]any{"model": modelname, "pipeline": "active", "session_id": toolCtx.SessionID})
	if em != nil {
		em.EmitSessionStart(modelname, logger.LogFilePath)
	}
	log.Info("Agent REPL start")

	// 初始化会话管理器
	var sessMgr *session.Manager
	sessMgr, serr := session.NewManager(cfg.Session.Dir, client, modelname)
	if serr != nil {
		log.Warn("Session manager init failed, history disabled", zap.Error(serr))
	} else {
		initialRecord := sessMgr.CreateSession()
		sess.SessionMgr = sessMgr
		sess.SessionRecordID = initialRecord.ID
		sess.IsNewSession = true
		log.Info("Session history enabled", zap.String("dir", cfg.Session.Dir))
		// Web 模式：同时将记录 ID 绑定到 Web 会话
		if webSess != nil {
			webSess.RecordID = initialRecord.ID
		}
	}

	// 按模式运行 REPL
	switch flags.OutputMode {
	case "web":
		runWebREPL(ctx, sess, webSess, flags.WebPort, sessMgr, flags.NoBrowser)
	default:
		runCLIREPL(sess, view)
	}

	// 会话清理
	log.Info("Agent REPL End", zap.Int("total_turns", state.TurnCount))
	if em != nil {
		em.EmitSessionEnd(state.TurnCount)
	}
	hookRunner.HookRun(hook.EventSessionEnd, map[string]any{"total_turns": state.TurnCount})
}
