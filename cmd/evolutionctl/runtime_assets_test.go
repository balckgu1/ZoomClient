package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"zoomClient/evolution"
	"zoomClient/evolutionruntime"
	"zoomClient/model"
	"zoomClient/permission"
	"zoomClient/utils"
)

const (
	runtimeAssetsTestWebSearchSecret = "runtime-web-search-secret-29"
	runtimeAssetsTestModelSecret     = "runtime-model-secret-71"
)

type runtimeAssetsTestEnvironment struct {
	configDir  string
	modelsPath string
	workspace  string
	memoryDir  string
	tasksDir   string
	compactDir string
	skillRoot  string
}

func newRuntimeAssetsTestEnvironment(
	t *testing.T,
) runtimeAssetsTestEnvironment {
	t.Helper()
	t.Setenv("RUNTIME_ASSETS_TEST_SEARCH_KEY", runtimeAssetsTestWebSearchSecret)

	workspace := t.TempDir()
	configDir := filepath.Join(t.TempDir(), "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}

	skillRoot := filepath.Join(t.TempDir(), "skills")
	skillDir := filepath.Join(skillRoot, "runtime-alpha")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	skill := `---
name: runtime-alpha
description: Runtime assembly test skill.
---
# Instructions
Verify deterministic runtime assembly.
`
	if err := os.WriteFile(
		filepath.Join(skillDir, "SKILL.md"),
		[]byte(skill),
		0o600,
	); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	memoryDir := filepath.Join(workspace, "memory-not-created")
	tasksDir := filepath.Join(workspace, "tasks-not-created")
	compactDir := filepath.Join(workspace, "compact-not-created")
	config := fmt.Sprintf(`skills:
  dirs:
    - %s
tools:
  defaultBashTimeout: 17
memory:
  dir: %s
tasks:
  dir: %s
compact:
  contextLimit: 4096
  persistDir: %s
agentloop:
  todoRoundsThreshold: 4
websearch:
  provider: "brave"
  api_key: "${RUNTIME_ASSETS_TEST_SEARCH_KEY}"
  base_url: "http://127.0.0.1:1/v1"
  max_results: 5
  timeoutSeconds: 9
permission:
  mode: "auto"
  interactive: false
  denyRules:
    - tool: "run_bash"
      behavior: "deny"
      content: "blocked command"
  allowRules:
    - tool: "read_file"
      behavior: "allow"
      path: "/public"
`,
		strconv.Quote(skillRoot),
		strconv.Quote(memoryDir),
		strconv.Quote(tasksDir),
		strconv.Quote(compactDir),
	)
	if err := os.WriteFile(
		filepath.Join(configDir, "config.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatalf("write config: %v", err)
	}

	modelsPath := filepath.Join(configDir, "models.yaml")
	models := fmt.Sprintf(`models:
  - name: openai
    type: openai
    base_url: "http://127.0.0.1:1/v1"
    api_key: %s
    model_name: "runtime-test-model"
`, strconv.Quote(runtimeAssetsTestModelSecret))
	if err := os.WriteFile(modelsPath, []byte(models), 0o600); err != nil {
		t.Fatalf("write models: %v", err)
	}

	return runtimeAssetsTestEnvironment{
		configDir:  configDir,
		modelsPath: modelsPath,
		workspace:  workspace,
		memoryDir:  memoryDir,
		tasksDir:   tasksDir,
		compactDir: compactDir,
		skillRoot:  skillRoot,
	}
}

func runtimeAssetsTestAssertInvalid(t *testing.T, err error, forbidden ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want evolution.ErrInvalidConfig")
	}
	if !errors.Is(err, evolution.ErrInvalidConfig) {
		t.Fatalf("error = %v, want evolution.ErrInvalidConfig", err)
	}
	message := err.Error()
	if !strings.HasPrefix(message, evolution.ErrInvalidConfig.Error()+": ") {
		t.Fatalf("error = %q, want fixed ErrInvalidConfig detail", message)
	}
	for _, value := range forbidden {
		if value != "" && strings.Contains(message, value) {
			t.Fatalf("error leaked %q: %q", value, message)
		}
	}
}

func runtimeAssetsTestHasTool(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

func TestAssembleCLIRuntimeAssetsBuildsProductionAssetsAndProposer(t *testing.T) {
	env := newRuntimeAssetsTestEnvironment(t)
	bundle, err := assembleCLIRuntimeAssets(cliRuntimeAssetRequest{
		ConfigDir:      env.configDir,
		WorkspaceDir:   env.workspace,
		NeedBaseAssets: true,
		NeedProposer:   true,
	})
	if err != nil {
		t.Fatalf("assembleCLIRuntimeAssets() error = %v", err)
	}
	if bundle.BaseAssets == nil {
		t.Fatal("BaseAssets = nil")
	}
	if bundle.Proposer == nil {
		t.Fatal("Proposer = nil")
	}
	if bundle.BaseAssets.Preset == nil ||
		bundle.BaseAssets.Preset.Name != "openai" ||
		bundle.BaseAssets.Preset.ModelName != "runtime-test-model" {
		t.Fatalf("preset = %#v, want openai/runtime-test-model", bundle.BaseAssets.Preset)
	}
	metadata := bundle.Proposer.ProposerMetadata()
	if metadata.Model != "runtime-test-model" ||
		metadata.PromptVersion != "l2-proposer-v1" {
		t.Fatalf("ProposerMetadata() = %#v", metadata)
	}
	if snapshot := bundle.BaseAssets.PermitManager.Snapshot(); snapshot.Mode != permission.ModeAuto ||
		len(snapshot.DenyRules) != 1 ||
		len(snapshot.AllowRules) != 1 {
		t.Fatalf("permission snapshot = %#v", snapshot)
	}
	if bundle.BaseAssets.SkillRegistry == nil ||
		bundle.BaseAssets.SkillRegistry.Count() != 1 {
		t.Fatalf("skill registry = %#v, want one skill", bundle.BaseAssets.SkillRegistry)
	}
	if !runtimeAssetsTestHasTool(
		bundle.BaseAssets.ToolRegistry.GetAllNames(),
		"web_search",
	) {
		t.Fatal("web_search tool was not registered from expanded websearch.api_key")
	}

	baseSnapshot, err := bundle.BaseAssets.LoadBaseAssets(context.Background())
	if err != nil {
		t.Fatalf("LoadBaseAssets() error = %v", err)
	}
	if err := baseSnapshot.Fingerprint.Validate(); err != nil {
		t.Fatalf("BaseFingerprint.Validate() error = %v", err)
	}
	if baseSnapshot.Fingerprint.RuntimeSchemaSHA256 !=
		evolutionruntime.RuntimeSchemaSHA256 {
		t.Fatalf(
			"RuntimeSchemaSHA256 = %q, want %q",
			baseSnapshot.Fingerprint.RuntimeSchemaSHA256,
			evolutionruntime.RuntimeSchemaSHA256,
		)
	}
	if len(baseSnapshot.Assets) != 1 ||
		baseSnapshot.Assets[0].Kind != "skill" ||
		baseSnapshot.Assets[0].Name != "runtime-alpha" ||
		baseSnapshot.Assets[0].Size <= 0 {
		t.Fatalf("base assets = %#v, want runtime-alpha skill", baseSnapshot.Assets)
	}

	for name, path := range map[string]string{
		"memory":  env.memoryDir,
		"tasks":   env.tasksDir,
		"compact": env.compactDir,
	} {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s directory side effect: stat %q = %v", name, path, statErr)
		}
	}
}

func TestAssembleCLIRuntimeAssetsHonorsRequestedCollaborators(t *testing.T) {
	env := newRuntimeAssetsTestEnvironment(t)

	t.Run("base assets only leaves proposer nil", func(t *testing.T) {
		bundle, err := assembleCLIRuntimeAssets(cliRuntimeAssetRequest{
			ConfigDir:      env.configDir,
			WorkspaceDir:   env.workspace,
			NeedBaseAssets: true,
		})
		if err != nil {
			t.Fatalf("assembleCLIRuntimeAssets() error = %v", err)
		}
		if bundle.BaseAssets == nil {
			t.Fatal("BaseAssets = nil")
		}
		if bundle.Proposer != nil {
			t.Fatalf("Proposer = %#v, want nil", bundle.Proposer)
		}
	})

	t.Run("proposer only bypasses runtime config", func(t *testing.T) {
		configDir := filepath.Join(t.TempDir(), "proposer-config")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatalf("mkdir proposer config: %v", err)
		}
		models := `models:
  - name: openai
    type: openai
    base_url: "http://127.0.0.1:1/v1"
    api_key: "runtime-proposer-only-secret"
    model_name: "runtime-proposer-only-model"
`
		if err := os.WriteFile(
			filepath.Join(configDir, "models.yaml"),
			[]byte(models),
			0o600,
		); err != nil {
			t.Fatalf("write proposer models: %v", err)
		}
		if err := os.WriteFile(
			filepath.Join(configDir, "config.yaml"),
			[]byte("skills: [invalid-config-must-not-be-read\n"),
			0o600,
		); err != nil {
			t.Fatalf("write malformed unused config: %v", err)
		}

		bundle, err := assembleCLIRuntimeAssets(cliRuntimeAssetRequest{
			ConfigDir:      configDir,
			WorkspaceDir:   env.workspace,
			NeedProposer:   true,
			NeedBaseAssets: false,
		})
		if err != nil {
			t.Fatalf("assembleCLIRuntimeAssets() error = %v", err)
		}
		if bundle.BaseAssets != nil {
			t.Fatalf("BaseAssets = %#v, want nil", bundle.BaseAssets)
		}
		if bundle.Proposer == nil {
			t.Fatal("Proposer = nil")
		}
		metadata := bundle.Proposer.ProposerMetadata()
		if metadata.Model != "runtime-proposer-only-model" ||
			metadata.PromptVersion != "l2-proposer-v1" {
			t.Fatalf("ProposerMetadata() = %#v", metadata)
		}
	})

	t.Run("no requested assets performs no config read", func(t *testing.T) {
		bundle, err := assembleCLIRuntimeAssets(cliRuntimeAssetRequest{
			ConfigDir: filepath.Join(t.TempDir(), "missing-config"),
		})
		if err != nil {
			t.Fatalf("assembleCLIRuntimeAssets() error = %v", err)
		}
		if bundle.BaseAssets != nil || bundle.Proposer != nil {
			t.Fatalf("bundle = %#v, want zero bundle", bundle)
		}
	})
}

func TestAssembleCLIRuntimeAssetsRejectsModelConfiguration(t *testing.T) {
	cases := []struct {
		name       string
		missing    bool
		modelsYAML string
	}{
		{name: "missing models file", missing: true},
		{name: "empty models file"},
		{
			name: "invalid models yaml",
			modelsYAML: "models: [\n  - name: openai\n    api_key: " +
				runtimeAssetsTestModelSecret + "\n",
		},
		{
			name: "missing openai preset",
			modelsYAML: fmt.Sprintf(`models:
  - name: other
    type: openai
    api_key: %s
    model_name: "other-model"
`, strconv.Quote(runtimeAssetsTestModelSecret)),
		},
		{
			name: "empty model name",
			modelsYAML: fmt.Sprintf(`models:
  - name: openai
    type: openai
    api_key: %s
    model_name: ""
`, strconv.Quote(runtimeAssetsTestModelSecret)),
		},
		{
			name: "non-ollama empty api key",
			modelsYAML: `models:
  - name: openai
    type: openai
    api_key: ""
    model_name: "runtime-test-model"
`,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env := newRuntimeAssetsTestEnvironment(t)
			if testCase.missing {
				if err := os.Remove(env.modelsPath); err != nil {
					t.Fatalf("remove models: %v", err)
				}
			} else if err := os.WriteFile(
				env.modelsPath,
				[]byte(testCase.modelsYAML),
				0o600,
			); err != nil {
				t.Fatalf("write models: %v", err)
			}

			_, err := assembleCLIRuntimeAssets(cliRuntimeAssetRequest{
				ConfigDir:      env.configDir,
				WorkspaceDir:   env.workspace,
				NeedBaseAssets: true,
				NeedProposer:   true,
			})
			runtimeAssetsTestAssertInvalid(
				t,
				err,
				runtimeAssetsTestModelSecret,
				env.configDir,
				"models.yaml",
			)
		})
	}
}

func TestAssembleCLIRuntimeAssetsRejectsNilModelPresets(t *testing.T) {
	validPreset := fmt.Sprintf(`  - name: openai
    type: openai
    api_key: %s
    model_name: "runtime-test-model"
`, strconv.Quote(runtimeAssetsTestModelSecret))
	cases := []struct {
		name       string
		modelsYAML string
	}{
		{
			name:       "null preset entry",
			modelsYAML: "models: [null]\n",
		},
		{
			name:       "null preset before valid entry",
			modelsYAML: "models:\n  - null\n" + validPreset,
		},
		{
			name:       "null preset after valid entry",
			modelsYAML: "models:\n" + validPreset + "  - null\n",
		},
		{
			name:       "null models value",
			modelsYAML: "models: null\n",
		},
		{
			name:       "scalar preset entry",
			modelsYAML: "models:\n  - openai\n",
		},
		{
			name:       "mapping models value",
			modelsYAML: "models:\n  name: openai\n",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env := newRuntimeAssetsTestEnvironment(t)
			if err := os.WriteFile(
				env.modelsPath,
				[]byte(testCase.modelsYAML),
				0o600,
			); err != nil {
				t.Fatalf("write models: %v", err)
			}

			var (
				err      error
				panicked bool
			)
			func() {
				defer func() {
					if recover() != nil {
						panicked = true
					}
				}()
				_, err = assembleCLIRuntimeAssets(cliRuntimeAssetRequest{
					ConfigDir:      env.configDir,
					WorkspaceDir:   env.workspace,
					NeedBaseAssets: true,
					NeedProposer:   true,
				})
			}()
			if panicked {
				t.Fatal("assembleCLIRuntimeAssets() panicked")
			}
			runtimeAssetsTestAssertInvalid(
				t,
				err,
				runtimeAssetsTestModelSecret,
				env.configDir,
				"models.yaml",
			)
		})
	}
}

func TestBuildCLIBaseAssetsSelectsPermissionAskerFromInteractive(t *testing.T) {
	cases := []struct {
		name        string
		interactive bool
		wantAllow   bool
	}{
		{
			name:        "non-interactive denies ask fallback",
			interactive: false,
			wantAllow:   false,
		},
		{
			name:        "interactive uses stdin asker",
			interactive: true,
			wantAllow:   true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			cfg := &utils.Config{
				Permission: utils.PermissionConfig{
					Mode:        string(permission.ModeDefault),
					Interactive: testCase.interactive,
				},
			}
			preset := &model.Preset{
				Name:      "openai",
				Type:      "ollama",
				BaseURL:   "http://127.0.0.1:1/v1",
				ModelName: "runtime-test-model",
			}
			client, modelName := model.BuildClient(preset)
			source := buildCLIBaseAssets(
				cfg,
				preset,
				client,
				modelName,
				t.TempDir(),
			)
			if source == nil || source.PermitManager == nil {
				t.Fatal("permission manager was not constructed")
			}

			if testCase.interactive {
				asker, ok := source.PermitManager.Asker.(*permission.StdinAsker)
				if !ok {
					t.Fatalf(
						"interactive asker = %T, want *permission.StdinAsker",
						source.PermitManager.Asker,
					)
				}
				asker.In = strings.NewReader("y\n")
				asker.Out = io.Discard
			} else if _, ok := source.PermitManager.Asker.(permission.DenyAsker); !ok {
				t.Fatalf(
					"non-interactive asker = %T, want permission.DenyAsker",
					source.PermitManager.Asker,
				)
			}

			allowed, _ := source.PermitManager.Decide(
				"run_bash",
				map[string]any{"command": "echo safe"},
			)
			if allowed != testCase.wantAllow {
				t.Fatalf(
					"permission decision allowed = %v, want %v",
					allowed,
					testCase.wantAllow,
				)
			}
		})
	}
}

func TestAssembleCLIRuntimeAssetsAllowsOllamaWithoutAPIKey(t *testing.T) {
	env := newRuntimeAssetsTestEnvironment(t)
	models := `models:
  - name: openai
    type: OLLAMA
    base_url: "http://127.0.0.1:1/v1"
    model_name: "runtime-local-model"
`
	if err := os.WriteFile(env.modelsPath, []byte(models), 0o600); err != nil {
		t.Fatalf("write ollama models: %v", err)
	}

	bundle, err := assembleCLIRuntimeAssets(cliRuntimeAssetRequest{
		ConfigDir:      env.configDir,
		WorkspaceDir:   env.workspace,
		NeedBaseAssets: true,
		NeedProposer:   true,
	})
	if err != nil {
		t.Fatalf("assembleCLIRuntimeAssets() error = %v", err)
	}
	if bundle.BaseAssets == nil || bundle.Proposer == nil {
		t.Fatalf("bundle = %#v, want BaseAssets and Proposer", bundle)
	}
	metadata := bundle.Proposer.ProposerMetadata()
	if metadata.Model != "runtime-local-model" ||
		metadata.PromptVersion != "l2-proposer-v1" {
		t.Fatalf("ProposerMetadata() = %#v", metadata)
	}
}

func TestLoadCLIRuntimeSkillsFallsBackToEmptyRegistry(t *testing.T) {
	registry := loadCLIRuntimeSkills([]string{string([]byte{0})})
	if registry == nil {
		t.Fatal("loadCLIRuntimeSkills() = nil, want empty registry")
	}
	if registry.Count() != 0 {
		t.Fatalf("skill count = %d, want 0", registry.Count())
	}
}
