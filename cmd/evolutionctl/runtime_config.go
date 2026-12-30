package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"zoomClient/evolution"
	"zoomClient/model"
	"zoomClient/utils"

	"go.yaml.in/yaml/v3"
)

func cliRuntimeConfigError(detail string) error {
	return fmt.Errorf("%w: %s", evolution.ErrInvalidConfig, detail)
}

// loadCLIRuntimeConfig reads only <configDir>/config.yaml using an isolated
// decoder. It never uses Viper or the process-wide utils config.
func loadCLIRuntimeConfig(configDir string) (utils.Config, error) {
	if configDir == "" {
		return utils.Config{}, cliRuntimeConfigError("runtime config dir")
	}
	data, err := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	if err != nil {
		return utils.Config{}, cliRuntimeConfigError("runtime config read")
	}
	return decodeCLIRuntimeConfig(data)
}

func decodeCLIRuntimeConfig(data []byte) (utils.Config, error) {
	cfg := utils.Config{
		Memory: utils.MemoryConfig{
			AutoExtractOnTurn: true,
		},
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := dec.Decode(&root); err != nil {
		return utils.Config{}, cliRuntimeConfigError("runtime config yaml")
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return utils.Config{}, cliRuntimeConfigError("runtime config yaml trailing")
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 {
		return utils.Config{}, cliRuntimeConfigError("runtime config root")
	}
	rootMap := root.Content[0]
	if !isCLIRuntimeMapping(rootMap) {
		return utils.Config{}, cliRuntimeConfigError("runtime config root")
	}

	seenRoot := make(map[string]struct{})
	for i := 0; i < len(rootMap.Content); i += 2 {
		keyNode := rootMap.Content[i]
		valueNode := rootMap.Content[i+1]
		if !isCLIRuntimeString(keyNode) {
			return utils.Config{}, cliRuntimeConfigError("runtime config root key")
		}
		key := keyNode.Value
		if _, duplicate := seenRoot[key]; duplicate {
			return utils.Config{}, cliRuntimeConfigError("runtime config duplicate key")
		}
		seenRoot[key] = struct{}{}

		if isCLIRuntimeNull(valueNode) {
			continue
		}
		switch key {
		case "skills":
			if err := decodeCLIRuntimeSkills(valueNode, &cfg.Skills); err != nil {
				return utils.Config{}, err
			}
		case "tools":
			if err := decodeCLIRuntimeTools(valueNode, &cfg.Tools); err != nil {
				return utils.Config{}, err
			}
		case "memory":
			if err := decodeCLIRuntimeMemory(valueNode, &cfg.Memory); err != nil {
				return utils.Config{}, err
			}
		case "tasks":
			if err := decodeCLIRuntimeTasks(valueNode, &cfg.Tasks); err != nil {
				return utils.Config{}, err
			}
		case "session":
			if err := decodeCLIRuntimeSession(valueNode, &cfg.Session); err != nil {
				return utils.Config{}, err
			}
		case "observability":
			if err := decodeCLIRuntimeObservability(
				valueNode,
				&cfg.Observability,
			); err != nil {
				return utils.Config{}, err
			}
		case "agentloop":
			if err := decodeCLIRuntimeAgentLoop(valueNode, &cfg.AgentLoop); err != nil {
				return utils.Config{}, err
			}
		case "compact":
			if err := decodeCLIRuntimeCompact(valueNode, &cfg.Compact); err != nil {
				return utils.Config{}, err
			}
		case "subagent":
			if err := decodeCLIRuntimeSubagent(valueNode, &cfg.Subagent); err != nil {
				return utils.Config{}, err
			}
		case "websearch":
			if err := decodeCLIRuntimeWebSearch(valueNode, &cfg.WebSearch); err != nil {
				return utils.Config{}, err
			}
		case "permission":
			if err := decodeCLIRuntimePermission(valueNode, &cfg.Permission); err != nil {
				return utils.Config{}, err
			}
		}
	}

	cfg.WebSearch.APIKey = model.ExpandSecret(cfg.WebSearch.APIKey)
	return cfg, nil
}

func decodeCLIRuntimeSkills(node *yaml.Node, out *utils.SkillsConfig) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config skills",
		func(key string, value *yaml.Node) error {
			switch key {
			case "dir":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.Dir = decoded
			case "dirs":
				decoded, err := decodeCLIRuntimeStringSequence(value)
				if err != nil {
					return err
				}
				out.Dirs = decoded
			default:
				return cliRuntimeConfigError("runtime config skills field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeTools(node *yaml.Node, out *utils.ToolsConfig) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config tools",
		func(key string, value *yaml.Node) error {
			switch key {
			case "defaultBashTimeout":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.DefaultBashTimeout = decoded
			default:
				return cliRuntimeConfigError("runtime config tools field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeMemory(node *yaml.Node, out *utils.MemoryConfig) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config memory",
		func(key string, value *yaml.Node) error {
			switch key {
			case "dir":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.Dir = decoded
			case "autoExtractOnTurn":
				decoded, err := decodeCLIRuntimeBool(value)
				if err != nil {
					return err
				}
				out.AutoExtractOnTurn = decoded
			default:
				return cliRuntimeConfigError("runtime config memory field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeTasks(node *yaml.Node, out *utils.TasksConfig) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config tasks",
		func(key string, value *yaml.Node) error {
			switch key {
			case "dir":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.Dir = decoded
			default:
				return cliRuntimeConfigError("runtime config tasks field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeSession(node *yaml.Node, out *utils.SessionConfig) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config session",
		func(key string, value *yaml.Node) error {
			switch key {
			case "dir":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.Dir = decoded
			default:
				return cliRuntimeConfigError("runtime config session field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeObservability(
	node *yaml.Node,
	out *utils.ObservabilityConfig,
) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config observability",
		func(key string, value *yaml.Node) error {
			if key != "metrics" {
				return cliRuntimeConfigError("runtime config observability field")
			}
			if isCLIRuntimeNull(value) {
				return nil
			}
			return decodeCLIRuntimeMetrics(value, &out.Metrics)
		},
	)
}

func decodeCLIRuntimeMetrics(node *yaml.Node, out *utils.MetricsConfig) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config metrics",
		func(key string, value *yaml.Node) error {
			switch key {
			case "enabled":
				decoded, err := decodeCLIRuntimeBool(value)
				if err != nil {
					return err
				}
				out.Enabled = decoded
			case "path":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.Path = decoded
			default:
				return cliRuntimeConfigError("runtime config metrics field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeAgentLoop(
	node *yaml.Node,
	out *utils.AgentLoopConfig,
) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config agentloop",
		func(key string, value *yaml.Node) error {
			switch key {
			case "maxTurns":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.MaxTurns = decoded
			case "todoRoundsThreshold":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.TodoRoundsThreshold = decoded
			case "maxTools":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.MaxTools = decoded
			case "sensitiveFiles":
				decoded, err := decodeCLIRuntimeStringSequence(value)
				if err != nil {
					return err
				}
				out.SensitiveFiles = decoded
			case "maxLLMRetries":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.MaxLLMRetries = decoded
			default:
				return cliRuntimeConfigError("runtime config agentloop field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeCompact(
	node *yaml.Node,
	out *utils.CompactConfig,
) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config compact",
		func(key string, value *yaml.Node) error {
			switch key {
			case "persistThreshold":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.PersistThreshold = decoded
			case "previewBytes":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.PreviewBytes = decoded
			case "keepRecentToolResults":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.KeepRecentToolResults = decoded
			case "contextLimit":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.ContextLimit = decoded
			case "persistDir":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.PersistDir = decoded
			default:
				return cliRuntimeConfigError("runtime config compact field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeSubagent(
	node *yaml.Node,
	out *utils.SubagentConfig,
) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config subagent",
		func(key string, value *yaml.Node) error {
			switch key {
			case "defaultMaxTurns":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.DefaultMaxTurns = decoded
			case "defaultSystemPrompt":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.DefaultSystemPrompt = decoded
			case "forkSubtaskPromptPrefix":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.ForkSubtaskPromptPrefix = decoded
			case "temperature":
				decoded, err := decodeCLIRuntimeFloat(value)
				if err != nil {
					return err
				}
				out.Temperature = decoded
			default:
				return cliRuntimeConfigError("runtime config subagent field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimeWebSearch(
	node *yaml.Node,
	out *utils.WebSearchConfig,
) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config websearch",
		func(key string, value *yaml.Node) error {
			switch key {
			case "provider":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.Provider = decoded
			case "api_key":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.APIKey = decoded
			case "base_url":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.BaseURL = decoded
			case "max_results":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.MaxResults = decoded
			case "timeoutSeconds":
				decoded, err := decodeCLIRuntimeInt(value)
				if err != nil {
					return err
				}
				out.TimeoutSeconds = decoded
			default:
				return cliRuntimeConfigError("runtime config websearch field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimePermission(
	node *yaml.Node,
	out *utils.PermissionConfig,
) error {
	return walkCLIRuntimeMapping(
		node,
		"runtime config permission",
		func(key string, value *yaml.Node) error {
			switch key {
			case "mode":
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				out.Mode = decoded
			case "interactive":
				decoded, err := decodeCLIRuntimeBool(value)
				if err != nil {
					return err
				}
				out.Interactive = decoded
			case "denyRules":
				decoded, err := decodeCLIRuntimePermissionRules(value)
				if err != nil {
					return err
				}
				out.DenyRules = decoded
			case "allowRules":
				decoded, err := decodeCLIRuntimePermissionRules(value)
				if err != nil {
					return err
				}
				out.AllowRules = decoded
			default:
				return cliRuntimeConfigError("runtime config permission field")
			}
			return nil
		},
	)
}

func decodeCLIRuntimePermissionRules(
	node *yaml.Node,
) ([]utils.PermissionRuleConfig, error) {
	if isCLIRuntimeNull(node) {
		return nil, nil
	}
	if node == nil || node.Kind != yaml.SequenceNode || node.Tag != "!!seq" {
		return nil, cliRuntimeConfigError("runtime config permission rules")
	}
	rules := make([]utils.PermissionRuleConfig, 0, len(node.Content))
	for _, item := range node.Content {
		var rule utils.PermissionRuleConfig
		err := walkCLIRuntimeMapping(
			item,
			"runtime config permission rule",
			func(key string, value *yaml.Node) error {
				var target *string
				switch key {
				case "tool":
					target = &rule.Tool
				case "behavior":
					target = &rule.Behavior
				case "path":
					target = &rule.Path
				case "content":
					target = &rule.Content
				default:
					return cliRuntimeConfigError("runtime config permission rule field")
				}
				decoded, err := decodeCLIRuntimeString(value)
				if err != nil {
					return err
				}
				*target = decoded
				return nil
			},
		)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

func walkCLIRuntimeMapping(
	node *yaml.Node,
	detail string,
	visit func(string, *yaml.Node) error,
) error {
	if !isCLIRuntimeMapping(node) {
		return cliRuntimeConfigError(detail)
	}
	seen := make(map[string]struct{})
	for i := 0; i < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valueNode := node.Content[i+1]
		if !isCLIRuntimeString(keyNode) {
			return cliRuntimeConfigError(detail + " key")
		}
		key := keyNode.Value
		if _, duplicate := seen[key]; duplicate {
			return cliRuntimeConfigError(detail + " duplicate key")
		}
		seen[key] = struct{}{}
		if err := visit(key, valueNode); err != nil {
			return err
		}
	}
	return nil
}

func isCLIRuntimeMapping(node *yaml.Node) bool {
	return node != nil &&
		node.Kind == yaml.MappingNode &&
		node.Tag == "!!map" &&
		len(node.Content)%2 == 0
}

func isCLIRuntimeString(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && node.Tag == "!!str"
}

func isCLIRuntimeNull(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && node.Tag == "!!null"
}

func decodeCLIRuntimeString(node *yaml.Node) (string, error) {
	if !isCLIRuntimeString(node) {
		return "", cliRuntimeConfigError("runtime config string field")
	}
	var value string
	if err := node.Decode(&value); err != nil {
		return "", cliRuntimeConfigError("runtime config string field")
	}
	return value, nil
}

func decodeCLIRuntimeStringSequence(node *yaml.Node) ([]string, error) {
	if isCLIRuntimeNull(node) {
		return nil, nil
	}
	if node == nil || node.Kind != yaml.SequenceNode || node.Tag != "!!seq" {
		return nil, cliRuntimeConfigError("runtime config string list")
	}
	values := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		value, err := decodeCLIRuntimeString(item)
		if err != nil {
			return nil, cliRuntimeConfigError("runtime config string list item")
		}
		values = append(values, value)
	}
	return values, nil
}

func decodeCLIRuntimeInt(node *yaml.Node) (int, error) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		return 0, cliRuntimeConfigError("runtime config integer field")
	}
	var value int
	if err := node.Decode(&value); err != nil {
		return 0, cliRuntimeConfigError("runtime config integer field")
	}
	return value, nil
}

func decodeCLIRuntimeBool(node *yaml.Node) (bool, error) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
		return false, cliRuntimeConfigError("runtime config boolean field")
	}
	var value bool
	if err := node.Decode(&value); err != nil {
		return false, cliRuntimeConfigError("runtime config boolean field")
	}
	return value, nil
}

func decodeCLIRuntimeFloat(node *yaml.Node) (float64, error) {
	if node == nil ||
		node.Kind != yaml.ScalarNode ||
		(node.Tag != "!!float" && node.Tag != "!!int") {
		return 0, cliRuntimeConfigError("runtime config float field")
	}
	var value float64
	if err := node.Decode(&value); err != nil ||
		math.IsNaN(value) ||
		math.IsInf(value, 0) {
		return 0, cliRuntimeConfigError("runtime config float field")
	}
	return value, nil
}
