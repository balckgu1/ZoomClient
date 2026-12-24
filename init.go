package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"zoomClient/clients"
	"zoomClient/compact"
	"zoomClient/emitter"
	"zoomClient/fsm"
	"zoomClient/hook"
	"zoomClient/logger"
	"zoomClient/memory"
	"zoomClient/metrics"
	"zoomClient/model"
	"zoomClient/permission"
	"zoomClient/skills"
	"zoomClient/subagent"
	"zoomClient/task"
	"zoomClient/tools"
	"zoomClient/ui"
	"zoomClient/utils"
	"zoomClient/web"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// cliFlags 保存解析后的命令行标志。
type cliFlags struct {
	ModelType        string
	OutputMode       string
	ConfigDir        string
	WebPort          int
	WorkDir          string
	NoBrowser        bool   // NoBrowser 抑制 web 模式启动时自动打开浏览器（桌面端使用）
	ModelsCSV        string // eval 模式模型预设列表；空时回退到 -m
	ReferenceModel   string // 多模型横评参考模型 ID
	EvalCasesDir     string
	EvalRunsDir      string
	EvalBaselinePath string
	EvalPricingPath  string
	EvalBundleDir    string
	EvalPromote      bool
	EvalProgress     string        // eval 进度显示：auto/on/off
	Prompt           string        // 非空进入非交互单发模式，执行该 prompt 后退出
	MaxTurns         int           // 单发模式下 agent loop 最大轮次，0 表示用默认值
	PermissionMode   string        // 单发权限模式，默认 root
	Benchmark        bool          // 单发 benchmark：放开全盘路径与危险命令检查
	Timeout          time.Duration // 单发执行预算；0 时使用 8h 默认值
}

// parseFlags 解析 os.Args 中的命令行标志。
func parseFlags() cliFlags {
	return parseFlagsFrom(os.Args[1:])
}

// parseFlagsFrom 按给定参数解析标志。使用独立 FlagSet 而非全局 flag.CommandLine，
func parseFlagsFrom(args []string) cliFlags {
	var f cliFlags
	fs := flag.NewFlagSet(os.Args[0], flag.ExitOnError)
	fs.StringVar(&f.ModelType, "m", "openai", "Model preset name from config/models.yaml (e.g. openai | ollama | anthropic), default: openai")
	fs.StringVar(&f.OutputMode, "mode", "cli", "Output mode: cli | web | eval | eval-prepare | eval-agent | eval-verify")
	webAlias := fs.Bool("web", false, "Shorthand for -mode web (deprecated, use -mode web)")
	fs.StringVar(&f.ConfigDir, "config-dir", "", "Config directory path (default: ./config)")
	fs.StringVar(&f.WorkDir, "workdir", "", "Project working directory (default: current directory)")
	fs.IntVar(&f.WebPort, "port", 8080, "Web server port (web mode only)")
	fs.BoolVar(&f.NoBrowser, "no-browser", false, "Do not open browser on web mode startup")
	fs.StringVar(&f.ModelsCSV, "models", "", "Eval model preset list, comma separated (default: -m)")
	fs.StringVar(&f.ReferenceModel, "reference-model", "", "Eval comparison reference model ID (default: first model)")
	fs.StringVar(&f.EvalCasesDir, "eval-cases", "evals/cases", "Eval case directory")
	fs.StringVar(&f.EvalRunsDir, "eval-runs", ".eval/runs", "Eval run artifacts directory")
	fs.StringVar(&f.EvalBaselinePath, "eval-baseline", "evals/baseline.json", "Eval baseline path")
	fs.StringVar(&f.EvalPricingPath, "eval-pricing", "evals/pricing.yaml", "Eval pricing table path")
	fs.StringVar(&f.EvalBundleDir, "eval-bundle", "", "Agent bundle directory (eval-prepare output / eval-agent input / eval-verify input)")
	fs.BoolVar(&f.EvalPromote, "eval-promote", false, "Explicitly promote a complete passing run to baseline")
	fs.StringVar(&f.EvalProgress, "eval-progress", "auto", "Eval progress display: auto | on | off (also writes progress.jsonl in run dir)")
	fs.StringVar(&f.Prompt, "prompt", "", "Non-interactive one-shot: run this prompt and exit")
	fs.IntVar(&f.MaxTurns, "max-turns", 0, "Max agent loop turns in one-shot mode (0 = default 300)")
	fs.StringVar(&f.PermissionMode, "permission", "root", "Permission mode in one-shot: root | ask | deny")
	fs.BoolVar(&f.Benchmark, "benchmark", false, "Benchmark mode: full filesystem access, relaxed dangerous-command checks, explicit submit gate")
	fs.DurationVar(&f.Timeout, "timeout", 0, "One-shot execution budget (default 8h; e.g. 30m, 8h)")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}

	// 显式传入 -mode 时以 -mode 为准，否则 -web 等价于 -mode web。
	modeSet := false
	fs.Visit(func(fl *flag.Flag) {
		if fl.Name == "mode" {
			modeSet = true
		}
	})
	if *webAlias && !modeSet {
		f.OutputMode = "web"
	}
	return f
}

// initEmitter 根据输出模式创建相应的发射器和可选会话。
// CLI 模式返回 ui.Renderer，供 runCLIREPL 渲染与读取输入。
func initEmitter(outputMode string) (emitter.Emitter, *ui.Renderer, *web.Session) {
	log := logger.Log
	switch strings.ToLower(outputMode) {
	case "web":
		sess := web.NewSession(uuid.NewString(), "")
		return web.NewSseEmitter(sess), nil, sess
	case "cli", "":
		view := ui.New()
		return view, view, nil
	default:
		log.Fatal("Unsupported output mode", zap.String("--mode", outputMode))
		return nil, nil, nil
	}
}

// initClient 从注册表选中预设并构建首个 ChatClient
func initClient(reg *model.Registry, name string, em emitter.Emitter) (clients.ChatClient, string) {
	client, modelname, err := resolveClient(reg, name)
	if err != nil {
		if em != nil {
			em.EmitError("config", err.Error())
		}
		appFatal(err.Error())
		return nil, ""
	}
	logger.Log.Info("Model backend has been selected",
		zap.String("preset", name),
		zap.String("model", modelname),
	)
	return client, modelname
}

// resolveClient 校验预设并构建客户端，返回可读错误
func resolveClient(reg *model.Registry, name string) (clients.ChatClient, string, error) {
	if reg == nil || len(reg.List()) == 0 {
		return nil, "", fmt.Errorf("no model presets found: please create config/models.yaml (see config/models.yaml.example)")
	}

	preset, err := reg.Select(name)
	if err != nil {
		return nil, "", fmt.Errorf("model preset %q not found; available: %s", name, presetNames(reg))
	}

	// 非本地后端必须有密钥：缺失时直接报错，避免首次请求才暴露鉴权失败
	if needsAPIKey(preset.Type) && preset.APIKey == "" {
		return nil, "", fmt.Errorf("model preset %q is missing api_key; set it via ${VAR} + ~/.zoomclient/credentials.yaml or /setmode", name)
	}
	if preset.ModelName == "" {
		return nil, "", fmt.Errorf("model preset %q is missing model_name", name)
	}

	client, modelname := model.BuildClient(preset)
	return client, modelname, nil
}

// needsAPIKey 判断该后端类型是否需要 API Key
func needsAPIKey(modelType string) bool {
	return strings.ToLower(modelType) != "ollama"
}

// presetNames 返回注册表中所有预设名，用于错误提示。
func presetNames(reg *model.Registry) string {
	names := make([]string, 0, len(reg.List()))
	for _, p := range reg.List() {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

// initTools 创建工具注册表并注册所有工具。
func initTools(cfg *utils.Config, client clients.ChatClient, modelname string,
	skillregistry *skills.SkillRegistry, toolCtx *tools.ToolContext, state *fsm.State,
	permitMgr *permission.Manager) (*tools.ToolRegister, *tools.TodoManager, *compact.CompactManager) {

	// 日志记录器
	log := logger.Log

	// 未显式配置时按模型窗口设置压缩阈值，避免 0 导致每轮压缩或阈值过小。
	cfg.Compact.ContextLimit = compact.ResolveContextLimit(cfg.Compact.ContextLimit, modelname)
	if cfg.AgentLoop.TodoRoundsThreshold <= 0 {
		cfg.AgentLoop.TodoRoundsThreshold = 9
	}

	registry := tools.NewToolRegister()

	// 注册基础工具
	registry.Register(tools.WriteFileTool{})
	registry.Register(tools.EditFileTool{})
	registry.Register(tools.ReadFileTool{})
	registry.Register(tools.ListDirectory{})
	registry.Register(tools.RunBashTool{})
	registry.Register(tools.ProcessOutputTool{})
	registry.Register(tools.ProcessKillTool{})
	registry.Register(tools.GlobSearch{})
	registry.Register(tools.GrepSearch{})
	registry.Register(tools.WebFetchTool{})

	// 注册结构化提问工具：提问通道已由 main 注入 ToolContext
	registry.Register(tools.AskUserQuestionTool{})

	// 注册 web_search：未配置 API Key 时不注册，避免向模型暴露不可用的能力
	if cfg.WebSearch.APIKey != "" {
		registry.Register(tools.NewWebSearchTool(tools.WebSearchConfig{
			Provider:   cfg.WebSearch.Provider,
			APIKey:     cfg.WebSearch.APIKey,
			BaseURL:    cfg.WebSearch.BaseURL,
			MaxResults: cfg.WebSearch.MaxResults,
			Timeout:    time.Duration(cfg.WebSearch.TimeoutSeconds) * time.Second,
		}))
		log.Info("web_search enabled", zap.String("provider", cfg.WebSearch.Provider))
	} else {
		log.Info("web_search disabled: websearch.api_key is not configured")
	}

	// 注册 load_skills 工具
	registry.Register(skills.NewLoadSkillTool(skillregistry))

	// 注册记忆工具
	registry.Register(memory.NewSaveMemoryTool(cfg.Memory.Dir))
	registry.Register(memory.NewSearchMemoryTool(cfg.Memory.Dir))
	registry.Register(memory.NewUpdateMemoryTool(cfg.Memory.Dir))
	registry.Register(memory.NewDeleteMemoryTool(cfg.Memory.Dir))

	// 实例化并注册待办管理器
	todoManager := tools.NewTodoManager()
	registry.Register(todoManager)

	// 实例化并注册任务管理器
	taskManager := task.NewTaskManager(cfg.Tasks.Dir)
	registry.Register(task.NewCreateTaskTool(taskManager))
	registry.Register(task.NewListTasksTool(taskManager))
	registry.Register(task.NewGetTaskTool(taskManager))
	registry.Register(task.NewClaimTaskTool(taskManager))
	registry.Register(task.NewCompleteTaskTool(taskManager))

	// 实例化并注册压缩管理器
	compactManager := compact.NewCompactManager(compact.DefaultConfig(*cfg), client, modelname)
	registry.Register(compact.NewCompactTool(compactManager))

	// 创建子代理并注册子任务工具
	options := map[string]interface{}{
		"temperature": cfg.Subagent.Temperature,
	}
	subAgent := subagent.NewSubAgent(client, modelname, cfg.Subagent.DefaultSystemPrompt, cfg.Subagent.ForkSubtaskPromptPrefix,
		subagent.BuildSubAgentRegistry(), toolCtx, cfg.Subagent.DefaultMaxTurns, options)

	subAgentRunner := func(prompt string, parentMessages []clients.Message) (string, error) {
		if parentMessages == nil {
			return subAgent.Run(prompt)
		}
		return subAgent.RunWithFork(prompt, parentMessages)
	}
	parentMessagesProvider := func() []clients.Message {
		return state.Messages
	}
	registry.Register(subagent.NewTaskTool(subAgentRunner, parentMessagesProvider))

	// 与子代理的独立注册表共享权限策略
	if subAgent.Registry != nil {
		subAgent.Registry.SetPermissionDecider(permitMgr.Decide)
	}

	log.Info("Registered tool list", zap.Any("tools", registry.GetAllNames()))
	return registry, todoManager, compactManager
}

// initPermissionManager 根据输出模式创建权限管理器。
func initPermissionManager(outputMode string, cfg *utils.Config, webSess *web.Session) *permission.Manager {
	var asker permission.Asker
	switch outputMode {
	case "web":
		// Web 模式创建一个新的 asker
		asker = web.NewWebAsker(webSess)
	default:
		// CLI 模式使用 StdinAsker 进行终端文本交互
		asker = permission.NewStdinAsker()
	}
	return permission.NewManager(
		permission.Mode(cfg.Permission.Mode),
		permission.BuildPermissionRules(cfg.Permission.DenyRules),
		permission.BuildPermissionRules(cfg.Permission.AllowRules),
		asker,
	)
}

// defaultMetricsPath 指标 JSONL 默认输出路径
const defaultMetricsPath = "logs/metrics.jsonl"

// openMetricsFile 打开指标 JSONL 输出文件（目录不存在时自动创建）。
// path 为空时使用默认路径；返回实际使用的路径供日志输出。
func openMetricsFile(path string) (*os.File, string, error) {
	if path == "" {
		path = defaultMetricsPath
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, path, err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, path, err
	}
	return f, path, nil
}

// initHookRunner 构建 hook Runner；启用指标采集时一并创建采集器并最先注册，
// 返回写句柄（未启用或打开失败时为 nil），由调用方在退出时关闭。
func initHookRunner(cfg *utils.Config) (*hook.Runner, io.WriteCloser) {
	log := logger.Log
	// 构建新的 hook runner 实例
	runner := hook.NewRunner()

	// 指标采集（可选）：纯观察者，必须先于业务 handler 注册，
	// 否则业务 handler 返回 Block/Retry 时 Runner 短路会跳过采集造成漏记
	var metricsWC io.WriteCloser
	if mcfg := cfg.Observability.Metrics; mcfg.Enabled {
		f, path, err := openMetricsFile(mcfg.Path)
		if err != nil {
			log.Warn("Metrics collector disabled", zap.String("path", path), zap.Error(err))
		} else {
			metricsWC = f
			metrics.NewCollector(f).Register(runner)
			log.Info("Metrics collector enabled", zap.String("path", path))
		}
	}

	// 注册会话开始的 hooks
	runner.HookRegister(hook.EventSessionStart, hook.OnSessionStart)

	// 注册 LLM 调用相关的 hooks（聊天前后 + 错误重试）
	runner.HookRegister(hook.EventPreChat, hook.PreChatAuditLog)
	runner.HookRegister(hook.EventPostChat, hook.PostChatValidate)
	runner.HookRegister(hook.EventLLMError, hook.OnLLMErrorRetry)

	// 注册工具使用的 hooks
	runner.HookRegister(hook.EventPreToolUse, hook.PreToolBlockDangerous)
	runner.HookRegister(hook.EventPreToolUse, hook.PreToolRateLimit)
	runner.HookRegister(hook.EventPreToolUse, hook.PreToolSensitiveFileGuard)

	// 注册工具使用完成与错误的 hooks
	runner.HookRegister(hook.EventPostToolUse, hook.PostToolAuditLog)
	runner.HookRegister(hook.EventToolError, hook.OnToolErrorRecovery)

	// 注册会话结束的 hooks
	runner.HookRegister(hook.EventSessionEnd, hook.OnSessionEnd)
	return runner, metricsWC
}

// buildAsker 在触发询问时根据配置选择交互方式。
//   - interactive=true + CLI mode   → StdinAsker（终端文本交互）
//   - interactive=false             → DenyAsker（安全默认值）
func buildAsker(interactive bool, apiMode bool, w io.Writer) permission.Asker {
	if !interactive {
		return permission.DenyAsker{}
	}
	return permission.NewStdinAsker()
}
