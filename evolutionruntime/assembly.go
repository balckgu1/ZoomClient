// Package evolutionruntime provides deterministic runtime assembly and base
// asset fingerprinting for controlled evolution.
package evolutionruntime

import (
	"time"

	"zoomClient/clients"
	"zoomClient/compact"
	"zoomClient/fsm"
	"zoomClient/logger"
	"zoomClient/memory"
	"zoomClient/permission"
	"zoomClient/skills"
	"zoomClient/subagent"
	"zoomClient/task"
	"zoomClient/tools"
	"zoomClient/utils"

	"go.uber.org/zap"
)

// BuildToolRegistry constructs the production tool registry and its shared
// todo and compact managers.
func BuildToolRegistry(
	cfg *utils.Config,
	client clients.ChatClient,
	modelname string,
	skillRegistry *skills.SkillRegistry,
	toolCtx *tools.ToolContext,
	state *fsm.State,
	permitMgr *permission.Manager,
) (*tools.ToolRegister, *tools.TodoManager, *compact.CompactManager) {
	log := logger.Log

	cfg.Compact.ContextLimit = compact.ResolveContextLimit(cfg.Compact.ContextLimit, modelname)
	if cfg.AgentLoop.TodoRoundsThreshold <= 0 {
		cfg.AgentLoop.TodoRoundsThreshold = 9
	}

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
	registry.Register(tools.WebFetchTool{})

	registry.Register(tools.AskUserQuestionTool{})

	if cfg.WebSearch.APIKey != "" {
		registry.Register(tools.NewWebSearchTool(tools.WebSearchConfig{
			Provider:   cfg.WebSearch.Provider,
			APIKey:     cfg.WebSearch.APIKey,
			BaseURL:    cfg.WebSearch.BaseURL,
			MaxResults: cfg.WebSearch.MaxResults,
			Timeout:    time.Duration(cfg.WebSearch.TimeoutSeconds) * time.Second,
		}))
		if log != nil {
			log.Info("web_search enabled", zap.String("provider", cfg.WebSearch.Provider))
		}
	} else if log != nil {
		log.Info("web_search disabled: websearch.api_key is not configured")
	}

	registry.Register(skills.NewLoadSkillTool(skillRegistry))

	registry.Register(memory.NewSaveMemoryTool(cfg.Memory.Dir))
	registry.Register(memory.NewSearchMemoryTool(cfg.Memory.Dir))
	registry.Register(memory.NewUpdateMemoryTool(cfg.Memory.Dir))
	registry.Register(memory.NewDeleteMemoryTool(cfg.Memory.Dir))

	todoManager := tools.NewTodoManager()
	registry.Register(todoManager)

	taskManager := task.NewTaskManager(cfg.Tasks.Dir)
	registry.Register(task.NewCreateTaskTool(taskManager))
	registry.Register(task.NewListTasksTool(taskManager))
	registry.Register(task.NewGetTaskTool(taskManager))
	registry.Register(task.NewClaimTaskTool(taskManager))
	registry.Register(task.NewCompleteTaskTool(taskManager))

	compactManager := compact.NewCompactManager(compact.DefaultConfig(*cfg), client, modelname)
	registry.Register(compact.NewCompactTool(compactManager))

	options := map[string]interface{}{
		"temperature": cfg.Subagent.Temperature,
	}
	subAgent := subagent.NewSubAgent(
		client,
		modelname,
		cfg.Subagent.DefaultSystemPrompt,
		cfg.Subagent.ForkSubtaskPromptPrefix,
		subagent.BuildSubAgentRegistry(),
		toolCtx,
		cfg.Subagent.DefaultMaxTurns,
		options,
	)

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

	if subAgent.Registry != nil {
		subAgent.Registry.SetPermissionDecider(permitMgr.Decide)
	}

	if log != nil {
		log.Info("Registered tool list", zap.Any("tools", registry.GetAllNames()))
	}
	return registry, todoManager, compactManager
}

// NewPermissionManager constructs the production permission manager from the
// configured mode and rules.
func NewPermissionManager(
	cfg *utils.Config,
	asker permission.Asker,
) *permission.Manager {
	return permission.NewManager(
		permission.Mode(cfg.Permission.Mode),
		permission.BuildPermissionRules(cfg.Permission.DenyRules),
		permission.BuildPermissionRules(cfg.Permission.AllowRules),
		asker,
	)
}
