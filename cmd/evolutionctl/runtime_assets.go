package main

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"zoomClient/clients"
	"zoomClient/evolution"
	"zoomClient/evolutionruntime"
	"zoomClient/fsm"
	"zoomClient/model"
	"zoomClient/permission"
	"zoomClient/skills"
	"zoomClient/tools"
	"zoomClient/utils"
)

const (
	cliRuntimeModelPresetName       = "openai"
	cliRuntimeProposerPromptVersion = "l2-proposer-v1"
)

// cliRuntimeAssetRequest selects the production collaborators needed by one
// lazy CLI path. Callers must leave a flag false when that collaborator was
// injected, so the corresponding production configuration is never loaded.
type cliRuntimeAssetRequest struct {
	ConfigDir      string
	WorkspaceDir   string
	NeedBaseAssets bool
	NeedProposer   bool
}

type cliRuntimeAssetBundle struct {
	BaseAssets *evolutionruntime.BaseAssetSource
	Proposer   *evolution.StructuredProposer
}

// assembleCLIRuntimeAssets builds the requested production collaborators with
// one loaded model preset and client. It performs no network requests, starts
// no shell, and creates no runtime directories.
func assembleCLIRuntimeAssets(
	request cliRuntimeAssetRequest,
) (cliRuntimeAssetBundle, error) {
	if !request.NeedBaseAssets && !request.NeedProposer {
		return cliRuntimeAssetBundle{}, nil
	}
	if request.ConfigDir == "" {
		return cliRuntimeAssetBundle{}, cliRuntimeConfigError("runtime asset config dir")
	}

	preset, client, modelName, err := loadCLIRuntimeModel(request.ConfigDir)
	if err != nil {
		return cliRuntimeAssetBundle{}, err
	}

	var bundle cliRuntimeAssetBundle
	if request.NeedProposer {
		proposer, proposerErr := evolution.NewStructuredProposer(
			client,
			modelName,
			cliRuntimeProposerPromptVersion,
		)
		if proposerErr != nil {
			return cliRuntimeAssetBundle{}, cliRuntimeConfigError("runtime proposer")
		}
		bundle.Proposer = proposer
	}
	if !request.NeedBaseAssets {
		return bundle, nil
	}

	cfg, err := loadCLIRuntimeConfig(request.ConfigDir)
	if err != nil {
		return cliRuntimeAssetBundle{}, err
	}
	bundle.BaseAssets = buildCLIBaseAssets(
		&cfg,
		preset,
		client,
		modelName,
		request.WorkspaceDir,
	)
	return bundle, nil
}

func loadCLIRuntimeModel(
	configDir string,
) (*model.Preset, clients.ChatClient, string, error) {
	modelsPath := filepath.Join(configDir, "models.yaml")
	registry, err := newCLIRuntimeModelRegistry(modelsPath)
	if err != nil {
		return nil, nil, "", err
	}
	preset := registry.Get(cliRuntimeModelPresetName)
	if preset == nil {
		return nil, nil, "", cliRuntimeConfigError("runtime model preset")
	}
	if strings.TrimSpace(preset.ModelName) == "" {
		return nil, nil, "", cliRuntimeConfigError("runtime model name")
	}
	if !strings.EqualFold(preset.Type, "ollama") &&
		strings.TrimSpace(preset.APIKey) == "" {
		return nil, nil, "", cliRuntimeConfigError("runtime model api key")
	}

	client, modelName := model.BuildClient(preset)
	if client == nil {
		return nil, nil, "", cliRuntimeConfigError("runtime model client")
	}
	return preset, client, modelName, nil
}

// newCLIRuntimeModelRegistry is the sole models.yaml read for an assembly call.
// Recovering here prevents malformed but parseable entries such as a null
// preset from escaping model.Registry's unchecked dereference.
func newCLIRuntimeModelRegistry(
	modelsPath string,
) (registry *model.Registry, err error) {
	defer func() {
		if recover() != nil {
			registry = nil
			err = cliRuntimeConfigError("runtime models registry")
		}
	}()
	registry = model.NewRegistry(modelsPath)
	if registry == nil {
		return nil, cliRuntimeConfigError("runtime models registry")
	}
	return registry, nil
}

func buildCLIBaseAssets(
	cfg *utils.Config,
	preset *model.Preset,
	client clients.ChatClient,
	modelName string,
	workspaceDir string,
) *evolutionruntime.BaseAssetSource {
	skillRegistry := loadCLIRuntimeSkills(cfg.Skills.ResolveDirs())
	permissionManager := evolutionruntime.NewPermissionManager(
		cfg,
		cliPermissionAsker(cfg),
	)
	toolContext := &tools.ToolContext{
		WorkPath:           workspaceDir,
		Ctx:                context.Background(),
		DefaultBashTimeout: time.Duration(cfg.Tools.DefaultBashTimeout) * time.Second,
		AppState:           map[string]any{"turn": 0},
	}
	state := &fsm.State{
		Messages:  []clients.Message{},
		TurnCount: 0,
	}
	toolRegistry, _, _ := evolutionruntime.BuildToolRegistry(
		cfg,
		client,
		modelName,
		skillRegistry,
		toolContext,
		state,
		permissionManager,
	)
	toolRegistry.SetPermissionDecider(permissionManager.Decide)

	return &evolutionruntime.BaseAssetSource{
		SkillRegistry: skillRegistry,
		ToolRegistry:  toolRegistry,
		PermitManager: permissionManager,
		Preset:        preset,
	}
}

func cliPermissionAsker(cfg *utils.Config) permission.Asker {
	if cfg != nil && cfg.Permission.Interactive {
		return permission.NewStdinAsker()
	}
	return permission.DenyAsker{}
}

func loadCLIRuntimeSkills(dirs []string) *skills.SkillRegistry {
	registry, err := skills.NewSkillRegistryMulti(dirs)
	if err == nil && registry != nil {
		return registry
	}
	empty, fallbackErr := skills.NewSkillRegistryMulti(nil)
	if fallbackErr != nil || empty == nil {
		return nil
	}
	return empty
}
