package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"zoomClient/experience"

	"go.yaml.in/yaml/v3"
)

// cliRawExperienceConfig holds only the raw YAML experience fields. Numeric
// defaults and contract validation stay in experience.NewService.
type cliRawExperienceConfig struct {
	Mode           string
	Dir            string
	RetentionDays  int
	TopK           int
	MaxPromptBytes int
	ProjectID      string
}

func cliConfigError(detail string) error {
	return fmt.Errorf("%w: %s", experience.ErrInvalidConfig, detail)
}

// loadCLIExperienceConfig reads only <configDir>/config.yaml using an isolated
// YAML decoder. It never uses utils global configuration or Viper globals.
func loadCLIExperienceConfig(configDir string) (cliRawExperienceConfig, error) {
	if configDir == "" {
		return cliRawExperienceConfig{}, cliConfigError("config dir")
	}
	data, err := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	if err != nil {
		return cliRawExperienceConfig{}, cliConfigError("config read")
	}
	return decodeCLIExperienceConfig(data)
}

func decodeCLIExperienceConfig(data []byte) (cliRawExperienceConfig, error) {
	var cfg cliRawExperienceConfig

	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := dec.Decode(&root); err != nil {
		return cliRawExperienceConfig{}, cliConfigError("config yaml")
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return cliRawExperienceConfig{}, cliConfigError("config yaml trailing")
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 {
		return cliRawExperienceConfig{}, cliConfigError("config root")
	}
	rootMap := root.Content[0]
	if rootMap.Kind != yaml.MappingNode {
		return cliRawExperienceConfig{}, cliConfigError("config root")
	}

	seenRoot := make(map[string]struct{})
	var experienceNode *yaml.Node
	for i := 0; i+1 < len(rootMap.Content); i += 2 {
		keyNode := rootMap.Content[i]
		valueNode := rootMap.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode || keyNode.Tag != "!!str" {
			return cliRawExperienceConfig{}, cliConfigError("config root key")
		}
		key := keyNode.Value
		if _, dup := seenRoot[key]; dup {
			return cliRawExperienceConfig{}, cliConfigError("config duplicate key")
		}
		seenRoot[key] = struct{}{}
		if key == "experience" {
			experienceNode = valueNode
		}
	}
	if experienceNode == nil {
		return cfg, nil
	}
	if experienceNode.Tag == "!!null" {
		return cfg, nil
	}
	if experienceNode.Kind != yaml.MappingNode {
		return cliRawExperienceConfig{}, cliConfigError("experience section")
	}

	seenExperience := make(map[string]struct{})
	for i := 0; i+1 < len(experienceNode.Content); i += 2 {
		keyNode := experienceNode.Content[i]
		valueNode := experienceNode.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode || keyNode.Tag != "!!str" {
			return cliRawExperienceConfig{}, cliConfigError("experience key")
		}
		key := keyNode.Value
		if _, dup := seenExperience[key]; dup {
			return cliRawExperienceConfig{}, cliConfigError("experience duplicate key")
		}
		seenExperience[key] = struct{}{}

		switch key {
		case "mode":
			value, err := decodeYAMLString(valueNode)
			if err != nil {
				return cliRawExperienceConfig{}, err
			}
			cfg.Mode = value
		case "dir":
			value, err := decodeYAMLString(valueNode)
			if err != nil {
				return cliRawExperienceConfig{}, err
			}
			cfg.Dir = value
		case "retentionDays":
			value, err := decodeYAMLInt(valueNode)
			if err != nil {
				return cliRawExperienceConfig{}, err
			}
			cfg.RetentionDays = value
		case "topK":
			value, err := decodeYAMLInt(valueNode)
			if err != nil {
				return cliRawExperienceConfig{}, err
			}
			cfg.TopK = value
		case "maxPromptBytes":
			value, err := decodeYAMLInt(valueNode)
			if err != nil {
				return cliRawExperienceConfig{}, err
			}
			cfg.MaxPromptBytes = value
		case "projectId":
			value, err := decodeYAMLString(valueNode)
			if err != nil {
				return cliRawExperienceConfig{}, err
			}
			cfg.ProjectID = value
		default:
			return cliRawExperienceConfig{}, cliConfigError("experience unknown field")
		}
	}
	return cfg, nil
}

func decodeYAMLString(node *yaml.Node) (string, error) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", cliConfigError("experience string field")
	}
	var value string
	if err := node.Decode(&value); err != nil {
		return "", cliConfigError("experience string field")
	}
	return value, nil
}

func decodeYAMLInt(node *yaml.Node) (int, error) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		return 0, cliConfigError("experience integer field")
	}
	var value int
	if err := node.Decode(&value); err != nil {
		return 0, cliConfigError("experience integer field")
	}
	return value, nil
}

func (c cliRawExperienceConfig) effectiveMode() experience.Mode {
	switch strings.ToLower(strings.TrimSpace(c.Mode)) {
	case string(experience.ModeObserve):
		return experience.ModeObserve
	case string(experience.ModeEnabled):
		return experience.ModeEnabled
	default:
		return experience.ModeOff
	}
}

func (c cliRawExperienceConfig) toExperienceConfig(mode experience.Mode, projectID string) experience.Config {
	return experience.Config{
		Mode:           mode,
		Dir:            c.Dir,
		RetentionDays:  c.RetentionDays,
		TopK:           c.TopK,
		MaxPromptBytes: c.MaxPromptBytes,
		ProjectID:      projectID,
	}
}
