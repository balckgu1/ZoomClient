package evolutionruntime

import (
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"zoomClient/clients"
	"zoomClient/compact"
	"zoomClient/fsm"
	"zoomClient/logger"
	"zoomClient/permission"
	"zoomClient/skills"
	"zoomClient/tools"
	"zoomClient/utils"

	"go.uber.org/zap"
)

type runtimeTestChatClient struct{}

func (runtimeTestChatClient) Chat(
	string,
	[]clients.Message,
	[]tools.Tool,
	map[string]interface{},
) (*clients.ChatResponse, error) {
	return &clients.ChatResponse{}, nil
}

type runtimeTestAsker struct {
	allow bool
}

func (a *runtimeTestAsker) Ask(
	string,
	map[string]any,
	string,
) (bool, string) {
	return a.allow, "runtime test asker"
}

func TestBuildToolRegistryIsSafeWithNilLoggerAndPreservesDefaults(t *testing.T) {
	previousLogger := logger.Log
	logger.Log = nil
	t.Cleanup(func() {
		logger.Log = previousLogger
	})

	skillRegistry, err := skills.NewSkillRegistry(t.TempDir())
	if err != nil {
		t.Fatalf("skills.NewSkillRegistry: %v", err)
	}
	root := t.TempDir()
	cfg := &utils.Config{
		Memory: utils.MemoryConfig{
			Dir: filepath.Join(root, "memory"),
		},
		Tasks: utils.TasksConfig{
			Dir: filepath.Join(root, "tasks"),
		},
		Compact: utils.CompactConfig{
			PersistDir: filepath.Join(root, "compact"),
		},
	}
	permitManager := NewPermissionManager(cfg, nil)

	registry, todoManager, compactManager := BuildToolRegistry(
		cfg,
		runtimeTestChatClient{},
		"gpt-4.1-test",
		skillRegistry,
		&tools.ToolContext{},
		&fsm.State{},
		permitManager,
	)
	if registry == nil || todoManager == nil || compactManager == nil {
		t.Fatalf(
			"BuildToolRegistry returned nil: registry=%v todo=%v compact=%v",
			registry,
			todoManager,
			compactManager,
		)
	}

	expectedContextLimit := compact.ResolveContextLimit(0, "gpt-4.1-test")
	if expectedContextLimit <= 0 {
		t.Fatalf("ResolveContextLimit result = %d, want positive", expectedContextLimit)
	}
	if cfg.Compact.ContextLimit != expectedContextLimit {
		t.Fatalf(
			"cfg.Compact.ContextLimit = %d, want %d",
			cfg.Compact.ContextLimit,
			expectedContextLimit,
		)
	}
	if compactManager.Config.ContextLimit != expectedContextLimit {
		t.Fatalf(
			"compact manager ContextLimit = %d, want %d",
			compactManager.Config.ContextLimit,
			expectedContextLimit,
		)
	}
	if cfg.AgentLoop.TodoRoundsThreshold != 9 {
		t.Fatalf(
			"cfg.AgentLoop.TodoRoundsThreshold = %d, want 9",
			cfg.AgentLoop.TodoRoundsThreshold,
		)
	}

	gotNames := sortedRuntimeTestToolNames(registry.GetAllNames())
	wantNames := []string{
		"ask_user_question",
		"claim_task",
		"compact",
		"complete_task",
		"create_task",
		"delete_memory",
		"edit_file",
		"get_task",
		"glob_search",
		"grep_search",
		"list_directory",
		"list_tasks",
		"load_skill",
		"process_kill",
		"process_output",
		"read_file",
		"run_bash",
		"save_memory",
		"search_memory",
		"sub_task",
		"todo",
		"update_memory",
		"web_fetch",
		"write_file",
	}
	sort.Strings(wantNames)
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("registered tools = %#v, want %#v", gotNames, wantNames)
	}

	logger.Log = zap.NewNop()
	enabledRoot := t.TempDir()
	enabledConfig := &utils.Config{
		Memory: utils.MemoryConfig{
			Dir: filepath.Join(enabledRoot, "memory"),
		},
		Tasks: utils.TasksConfig{
			Dir: filepath.Join(enabledRoot, "tasks"),
		},
		Compact: utils.CompactConfig{
			ContextLimit: 4096,
			PersistDir:   filepath.Join(enabledRoot, "compact"),
		},
		AgentLoop: utils.AgentLoopConfig{
			TodoRoundsThreshold: 4,
		},
		WebSearch: utils.WebSearchConfig{
			Provider:       "brave",
			APIKey:         "test-web-search-key",
			MaxResults:     7,
			TimeoutSeconds: 12,
		},
	}
	enabledRegistry, _, enabledCompactManager := BuildToolRegistry(
		enabledConfig,
		runtimeTestChatClient{},
		"gpt-4.1-test",
		skillRegistry,
		&tools.ToolContext{},
		&fsm.State{},
		NewPermissionManager(enabledConfig, nil),
	)
	if enabledRegistry == nil || enabledCompactManager == nil {
		t.Fatalf("BuildToolRegistry with web_search returned nil")
	}
	if !runtimeTestHasTool(enabledRegistry, "web_search") {
		t.Fatalf("web_search was not registered when api_key is configured")
	}
	if enabledConfig.Compact.ContextLimit != 4096 ||
		enabledCompactManager.Config.ContextLimit != 4096 {
		t.Fatalf(
			"configured compact context limit changed: cfg=%d manager=%d",
			enabledConfig.Compact.ContextLimit,
			enabledCompactManager.Config.ContextLimit,
		)
	}
	if enabledConfig.AgentLoop.TodoRoundsThreshold != 4 {
		t.Fatalf(
			"configured TodoRoundsThreshold = %d, want 4",
			enabledConfig.AgentLoop.TodoRoundsThreshold,
		)
	}
}

func TestNewPermissionManagerUsesConfiguredPolicyAndAsker(t *testing.T) {
	cfg := &utils.Config{
		Permission: utils.PermissionConfig{
			Mode: "auto",
			DenyRules: []utils.PermissionRuleConfig{
				{
					Tool:     "run_bash",
					Behavior: "deny",
					Content:  "git push",
				},
			},
			AllowRules: []utils.PermissionRuleConfig{
				{
					Tool:     "read_file",
					Behavior: "allow",
					Path:     "/workspace",
				},
			},
		},
	}
	asker := &runtimeTestAsker{allow: true}
	manager := NewPermissionManager(cfg, asker)
	if manager == nil {
		t.Fatal("NewPermissionManager returned nil")
	}
	snapshot := manager.Snapshot()
	if snapshot.Mode != permission.ModeAuto {
		t.Fatalf("mode = %q, want %q", snapshot.Mode, permission.ModeAuto)
	}
	if !reflect.DeepEqual(
		snapshot.DenyRules,
		permission.BuildPermissionRules(cfg.Permission.DenyRules),
	) {
		t.Fatalf("deny rules = %#v", snapshot.DenyRules)
	}
	if !reflect.DeepEqual(
		snapshot.AllowRules,
		permission.BuildPermissionRules(cfg.Permission.AllowRules),
	) {
		t.Fatalf("allow rules = %#v", snapshot.AllowRules)
	}
	if manager.Asker != asker {
		t.Fatalf("manager asker = %#v, want supplied asker", manager.Asker)
	}
}

func sortedRuntimeTestToolNames(names []string) []string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	return sorted
}

func runtimeTestHasTool(registry *tools.ToolRegister, name string) bool {
	for _, registered := range registry.GetAllNames() {
		if registered == name {
			return true
		}
	}
	return false
}
