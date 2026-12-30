package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"zoomClient/evolution"
	"zoomClient/utils"
)

func runtimeConfigTestAssertInvalid(t *testing.T, err error, forbidden ...string) {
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

func TestLoadCLIRuntimeConfigParsesRuntimeFields(t *testing.T) {
	const expandedSearchKey = "runtime-expanded-web-search-key"
	t.Setenv("RUNTIME_CONFIG_TEST_API_KEY", expandedSearchKey)

	configDir := filepath.Join(t.TempDir(), "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	config := `evolution:
  mode: evaluate
experience:
  mode: enabled
skills:
  dir: "/legacy-skills"
  dirs:
    - "/skills-a"
    - "/skills-b"
tools:
  defaultBashTimeout: 45
memory:
  dir: "/runtime-memory"
  autoExtractOnTurn: false
tasks:
  dir: "/runtime-tasks"
session:
  dir: "/runtime-session"
observability:
  metrics:
    enabled: true
    path: "/runtime-metrics.jsonl"
agentloop:
  maxTurns: 21
  todoRoundsThreshold: 4
  maxTools: 7
  sensitiveFiles: [".env", "secret.txt"]
  maxLLMRetries: 2
compact:
  persistThreshold: 1234
  previewBytes: 234
  keepRecentToolResults: 3
  contextLimit: 4567
  persistDir: "/runtime-compact"
subagent:
  defaultMaxTurns: 11
  defaultSystemPrompt: "system prompt"
  forkSubtaskPromptPrefix: "fork: "
  temperature: 0.25
websearch:
  provider: "brave"
  api_key: "${RUNTIME_CONFIG_TEST_API_KEY}"
  base_url: "https://search.example/v1"
  max_results: 8
  timeoutSeconds: 19
permission:
  mode: "auto"
  interactive: true
  denyRules:
    - tool: "run_bash"
      behavior: "deny"
      path: "/deny"
      content: "git push"
  allowRules:
    - tool: "read_file"
      behavior: "allow"
      path: "/allow"
      content: "safe"
unrelated:
  value: "ignored"
`
	if err := os.WriteFile(
		filepath.Join(configDir, "config.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatalf("write config: %v", err)
	}

	got, err := loadCLIRuntimeConfig(configDir)
	if err != nil {
		t.Fatalf("loadCLIRuntimeConfig() error = %v", err)
	}
	want := utils.Config{
		Skills: utils.SkillsConfig{
			Dir:  "/legacy-skills",
			Dirs: []string{"/skills-a", "/skills-b"},
		},
		Tools: utils.ToolsConfig{
			DefaultBashTimeout: 45,
		},
		Memory: utils.MemoryConfig{
			Dir:               "/runtime-memory",
			AutoExtractOnTurn: false,
		},
		Tasks: utils.TasksConfig{
			Dir: "/runtime-tasks",
		},
		Session: utils.SessionConfig{
			Dir: "/runtime-session",
		},
		Observability: utils.ObservabilityConfig{
			Metrics: utils.MetricsConfig{
				Enabled: true,
				Path:    "/runtime-metrics.jsonl",
			},
		},
		AgentLoop: utils.AgentLoopConfig{
			MaxTurns:            21,
			TodoRoundsThreshold: 4,
			MaxTools:            7,
			SensitiveFiles:      []string{".env", "secret.txt"},
			MaxLLMRetries:       2,
		},
		Compact: utils.CompactConfig{
			PersistThreshold:      1234,
			PreviewBytes:          234,
			KeepRecentToolResults: 3,
			ContextLimit:          4567,
			PersistDir:            "/runtime-compact",
		},
		Subagent: utils.SubagentConfig{
			DefaultMaxTurns:         11,
			DefaultSystemPrompt:     "system prompt",
			ForkSubtaskPromptPrefix: "fork: ",
			Temperature:             0.25,
		},
		WebSearch: utils.WebSearchConfig{
			Provider:       "brave",
			APIKey:         expandedSearchKey,
			BaseURL:        "https://search.example/v1",
			MaxResults:     8,
			TimeoutSeconds: 19,
		},
		Permission: utils.PermissionConfig{
			Mode:        "auto",
			Interactive: true,
			DenyRules: []utils.PermissionRuleConfig{
				{
					Tool:     "run_bash",
					Behavior: "deny",
					Path:     "/deny",
					Content:  "git push",
				},
			},
			AllowRules: []utils.PermissionRuleConfig{
				{
					Tool:     "read_file",
					Behavior: "allow",
					Path:     "/allow",
					Content:  "safe",
				},
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("loadCLIRuntimeConfig() = %#v, want %#v", got, want)
	}
	if gotDirs := got.Skills.ResolveDirs(); !reflect.DeepEqual(
		gotDirs,
		[]string{"/skills-a", "/skills-b"},
	) {
		t.Fatalf("ResolveDirs() = %#v, want configured dirs", gotDirs)
	}
}

func TestDecodeCLIRuntimeConfigDefaultsAndSkillPrecedence(t *testing.T) {
	cases := []struct {
		name     string
		yaml     string
		wantAuto bool
		wantDirs []string
	}{
		{
			name: "omitted memory flag defaults true and dir is fallback",
			yaml: `memory:
  dir: "/memory"
skills:
  dir: "/single-skill-dir"
`,
			wantAuto: true,
			wantDirs: []string{"/single-skill-dir"},
		},
		{
			name: "explicit false overrides and non-empty dirs wins",
			yaml: `memory:
  autoExtractOnTurn: false
skills:
  dir: "/legacy"
  dirs: ["/first", "/second"]
`,
			wantAuto: false,
			wantDirs: []string{"/first", "/second"},
		},
		{
			name: "null dirs falls back to dir",
			yaml: `skills:
  dir: "/fallback"
  dirs: null
`,
			wantAuto: true,
			wantDirs: []string{"/fallback"},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := decodeCLIRuntimeConfig([]byte(testCase.yaml))
			if err != nil {
				t.Fatalf("decodeCLIRuntimeConfig() error = %v", err)
			}
			if got.Memory.AutoExtractOnTurn != testCase.wantAuto {
				t.Fatalf(
					"AutoExtractOnTurn = %v, want %v",
					got.Memory.AutoExtractOnTurn,
					testCase.wantAuto,
				)
			}
			if dirs := got.Skills.ResolveDirs(); !reflect.DeepEqual(
				dirs,
				testCase.wantDirs,
			) {
				t.Fatalf("ResolveDirs() = %#v, want %#v", dirs, testCase.wantDirs)
			}
		})
	}
}

func TestLoadCLIRuntimeConfigErrorsAreFixed(t *testing.T) {
	const secret = "RUNTIME_CONFIG_ERROR_SECRET_73"
	cases := []struct {
		name    string
		missing bool
		config  string
	}{
		{name: "missing file", missing: true},
		{name: "empty file"},
		{
			name:   "malformed yaml",
			config: "skills:\n  dirs: [" + secret + "\n",
		},
		{
			name: "multiple documents",
			config: `skills: {}
---
skills: {}
`,
		},
		{
			name: "duplicate root key",
			config: `skills: {}
skills: {}
`,
		},
		{
			name:   "duplicate nested key",
			config: "skills:\n  dir: \"/one\"\n  dir: \"" + secret + "\"\n",
		},
		{
			name:   "unknown known-section field",
			config: "memory:\n  " + secret + ": true\n",
		},
		{
			name:   "wrong scalar type",
			config: "permission:\n  interactive: \"" + secret + "\"\n",
		},
		{
			name:   "non-finite float",
			config: "subagent:\n  temperature: .nan\n",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			configDir := filepath.Join(t.TempDir(), "config-"+secret)
			if err := os.MkdirAll(configDir, 0o700); err != nil {
				t.Fatalf("mkdir config dir: %v", err)
			}
			if !testCase.missing {
				if err := os.WriteFile(
					filepath.Join(configDir, "config.yaml"),
					[]byte(testCase.config),
					0o600,
				); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}

			_, err := loadCLIRuntimeConfig(configDir)
			runtimeConfigTestAssertInvalid(
				t,
				err,
				secret,
				configDir,
				"config.yaml",
			)
		})
	}
}
