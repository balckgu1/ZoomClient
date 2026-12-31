package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"zoomClient/evolution"

	"go.yaml.in/yaml/v3"
)

const (
	cliEvolutionDefaultMinCases          = 50
	cliEvolutionMaxMinCases              = 10000
	cliEvolutionDefaultEpisodesPerCase   = 5
	cliEvolutionMaxEpisodesPerCase       = 50
	cliEvolutionDefaultMinSuccessDelta   = 0.05
	cliEvolutionDefaultConfidence        = 0.95
	cliEvolutionDefaultBootstrapSamples  = 1000
	cliEvolutionMaxBootstrapSamples      = 10000
	cliEvolutionDefaultMaxTokenRatio     = 1.25
	cliEvolutionDefaultMaxWallTimeRatio  = 1.50
	cliEvolutionDefaultMaxToolCallsRatio = 1.25
)

var cliEvolutionTrustedIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

type cliRawEvolutionConfig struct {
	Mode               string
	TrustedRunnerIDs   []string
	TrustedVerifierIDs []string
	Gate               cliRawEvolutionGateConfig
}

type cliRawEvolutionGateConfig struct {
	MinCases          int
	EpisodesPerCase   int
	MinSuccessDelta   float64
	Confidence        float64
	BootstrapSamples  int
	MaxTokenRatio     float64
	MaxWallTimeRatio  float64
	MaxToolCallsRatio float64
}

func cliEvolutionConfigError(detail string) error {
	return fmt.Errorf("%w: %s", evolution.ErrInvalidConfig, detail)
}

func loadCLIEvolutionConfig(configDir string) (cliRawEvolutionConfig, error) {
	if configDir == "" {
		return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config dir")
	}
	data, err := os.ReadFile(filepath.Join(configDir, "config.yaml"))
	if err != nil {
		return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config read")
	}
	return decodeCLIEvolutionConfig(data)
}

func decodeCLIEvolutionConfig(data []byte) (cliRawEvolutionConfig, error) {
	var cfg cliRawEvolutionConfig

	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := dec.Decode(&root); err != nil {
		return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config yaml")
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config yaml trailing")
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 {
		return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config root")
	}
	rootMap := root.Content[0]
	if !isCLIEvolutionMapping(rootMap) {
		return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config root")
	}

	seenRoot := make(map[string]struct{})
	var evolutionNode *yaml.Node
	for i := 0; i < len(rootMap.Content); i += 2 {
		keyNode := rootMap.Content[i]
		valueNode := rootMap.Content[i+1]
		if !isCLIEvolutionStringNode(keyNode) {
			return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config root key")
		}
		key := keyNode.Value
		if _, duplicate := seenRoot[key]; duplicate {
			return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config duplicate key")
		}
		seenRoot[key] = struct{}{}
		if key == "evolution" {
			evolutionNode = valueNode
		}
	}
	if evolutionNode == nil || isCLIEvolutionNull(evolutionNode) {
		return cfg, nil
	}
	if !isCLIEvolutionMapping(evolutionNode) {
		return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config section")
	}

	seenEvolution := make(map[string]struct{})
	for i := 0; i < len(evolutionNode.Content); i += 2 {
		keyNode := evolutionNode.Content[i]
		valueNode := evolutionNode.Content[i+1]
		if !isCLIEvolutionStringNode(keyNode) {
			return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config section key")
		}
		key := keyNode.Value
		if _, duplicate := seenEvolution[key]; duplicate {
			return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config duplicate key")
		}
		seenEvolution[key] = struct{}{}

		switch key {
		case "mode":
			value, err := decodeCLIEvolutionString(valueNode)
			if err != nil {
				return cliRawEvolutionConfig{}, err
			}
			cfg.Mode = value
		case "trustedRunnerIds":
			values, err := decodeCLIEvolutionStringSequence(valueNode)
			if err != nil {
				return cliRawEvolutionConfig{}, err
			}
			cfg.TrustedRunnerIDs = values
		case "trustedVerifierIds":
			values, err := decodeCLIEvolutionStringSequence(valueNode)
			if err != nil {
				return cliRawEvolutionConfig{}, err
			}
			cfg.TrustedVerifierIDs = values
		case "gate":
			if isCLIEvolutionNull(valueNode) {
				continue
			}
			gate, err := decodeCLIEvolutionGateConfig(valueNode)
			if err != nil {
				return cliRawEvolutionConfig{}, err
			}
			cfg.Gate = gate
		default:
			return cliRawEvolutionConfig{}, cliEvolutionConfigError("evolution config unknown field")
		}
	}
	return cfg, nil
}

func decodeCLIEvolutionGateConfig(node *yaml.Node) (cliRawEvolutionGateConfig, error) {
	var gate cliRawEvolutionGateConfig
	if !isCLIEvolutionMapping(node) {
		return gate, cliEvolutionConfigError("evolution config gate section")
	}

	seen := make(map[string]struct{})
	for i := 0; i < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valueNode := node.Content[i+1]
		if !isCLIEvolutionStringNode(keyNode) {
			return gate, cliEvolutionConfigError("evolution config gate key")
		}
		key := keyNode.Value
		if _, duplicate := seen[key]; duplicate {
			return gate, cliEvolutionConfigError("evolution config duplicate key")
		}
		seen[key] = struct{}{}

		switch key {
		case "minCases":
			value, err := decodeCLIEvolutionInt(valueNode)
			if err != nil {
				return gate, err
			}
			gate.MinCases = value
		case "episodesPerCase":
			value, err := decodeCLIEvolutionInt(valueNode)
			if err != nil {
				return gate, err
			}
			gate.EpisodesPerCase = value
		case "minSuccessDelta":
			value, err := decodeCLIEvolutionFloat(valueNode)
			if err != nil {
				return gate, err
			}
			gate.MinSuccessDelta = value
		case "confidence":
			value, err := decodeCLIEvolutionFloat(valueNode)
			if err != nil {
				return gate, err
			}
			gate.Confidence = value
		case "bootstrapSamples":
			value, err := decodeCLIEvolutionInt(valueNode)
			if err != nil {
				return gate, err
			}
			gate.BootstrapSamples = value
		case "maxTokenRatio":
			value, err := decodeCLIEvolutionFloat(valueNode)
			if err != nil {
				return gate, err
			}
			gate.MaxTokenRatio = value
		case "maxWallTimeRatio":
			value, err := decodeCLIEvolutionFloat(valueNode)
			if err != nil {
				return gate, err
			}
			gate.MaxWallTimeRatio = value
		case "maxToolCallsRatio":
			value, err := decodeCLIEvolutionFloat(valueNode)
			if err != nil {
				return gate, err
			}
			gate.MaxToolCallsRatio = value
		default:
			return gate, cliEvolutionConfigError("evolution config gate unknown field")
		}
	}
	return gate, nil
}

func isCLIEvolutionMapping(node *yaml.Node) bool {
	return node != nil &&
		node.Kind == yaml.MappingNode &&
		node.Tag == "!!map" &&
		len(node.Content)%2 == 0
}

func isCLIEvolutionStringNode(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && node.Tag == "!!str"
}

func isCLIEvolutionNull(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && node.Tag == "!!null"
}

func decodeCLIEvolutionString(node *yaml.Node) (string, error) {
	if !isCLIEvolutionStringNode(node) {
		return "", cliEvolutionConfigError("evolution config string field")
	}
	var value string
	if err := node.Decode(&value); err != nil {
		return "", cliEvolutionConfigError("evolution config string field")
	}
	return value, nil
}

func decodeCLIEvolutionStringSequence(node *yaml.Node) ([]string, error) {
	if node == nil || node.Kind != yaml.SequenceNode || node.Tag != "!!seq" {
		return nil, cliEvolutionConfigError("evolution config id list")
	}
	values := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		if !isCLIEvolutionStringNode(item) {
			return nil, cliEvolutionConfigError("evolution config id list item")
		}
		var value string
		if err := item.Decode(&value); err != nil {
			return nil, cliEvolutionConfigError("evolution config id list item")
		}
		values = append(values, value)
	}
	return values, nil
}

func decodeCLIEvolutionInt(node *yaml.Node) (int, error) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		return 0, cliEvolutionConfigError("evolution config integer field")
	}
	var value int
	if err := node.Decode(&value); err != nil {
		return 0, cliEvolutionConfigError("evolution config integer field")
	}
	return value, nil
}

func decodeCLIEvolutionFloat(node *yaml.Node) (float64, error) {
	if node == nil ||
		node.Kind != yaml.ScalarNode ||
		(node.Tag != "!!float" && node.Tag != "!!int") {
		return 0, cliEvolutionConfigError("evolution config float field")
	}
	var value float64
	if err := node.Decode(&value); err != nil {
		return 0, cliEvolutionConfigError("evolution config float field")
	}
	return value, nil
}

func (c cliRawEvolutionConfig) toEvolutionConfig() (evolution.Config, error) {
	if err := validateCLIEvolutionTrustedIDs(c.TrustedRunnerIDs); err != nil {
		return evolution.Config{}, err
	}
	if err := validateCLIEvolutionTrustedIDs(c.TrustedVerifierIDs); err != nil {
		return evolution.Config{}, err
	}

	if c.Gate.MinCases != 0 &&
		(c.Gate.MinCases < cliEvolutionDefaultMinCases ||
			c.Gate.MinCases > cliEvolutionMaxMinCases) {
		return evolution.Config{}, cliEvolutionConfigError("evolution gate min cases")
	}
	if c.Gate.EpisodesPerCase != 0 &&
		(c.Gate.EpisodesPerCase < cliEvolutionDefaultEpisodesPerCase ||
			c.Gate.EpisodesPerCase > cliEvolutionMaxEpisodesPerCase) {
		return evolution.Config{}, cliEvolutionConfigError("evolution gate episodes per case")
	}
	if !validCLIEvolutionBoundedFloat(
		c.Gate.MinSuccessDelta,
		cliEvolutionDefaultMinSuccessDelta,
		1,
		true,
	) {
		return evolution.Config{}, cliEvolutionConfigError("evolution gate success delta")
	}
	if !validCLIEvolutionBoundedFloat(
		c.Gate.Confidence,
		cliEvolutionDefaultConfidence,
		1,
		false,
	) {
		return evolution.Config{}, cliEvolutionConfigError("evolution gate confidence")
	}
	if c.Gate.BootstrapSamples != 0 &&
		(c.Gate.BootstrapSamples < cliEvolutionDefaultBootstrapSamples ||
			c.Gate.BootstrapSamples > cliEvolutionMaxBootstrapSamples) {
		return evolution.Config{}, cliEvolutionConfigError("evolution gate bootstrap samples")
	}
	if !validCLIEvolutionMaximum(c.Gate.MaxTokenRatio, cliEvolutionDefaultMaxTokenRatio) {
		return evolution.Config{}, cliEvolutionConfigError("evolution gate token ratio")
	}
	if !validCLIEvolutionMaximum(c.Gate.MaxWallTimeRatio, cliEvolutionDefaultMaxWallTimeRatio) {
		return evolution.Config{}, cliEvolutionConfigError("evolution gate wall time ratio")
	}
	if !validCLIEvolutionMaximum(c.Gate.MaxToolCallsRatio, cliEvolutionDefaultMaxToolCallsRatio) {
		return evolution.Config{}, cliEvolutionConfigError("evolution gate tool calls ratio")
	}

	return evolution.Config{
		Mode:               evolution.Mode(c.Mode),
		TrustedRunnerIDs:   c.TrustedRunnerIDs,
		TrustedVerifierIDs: c.TrustedVerifierIDs,
		Gate: evolution.GatePolicy{
			MinCases:          c.Gate.MinCases,
			EpisodesPerCase:   c.Gate.EpisodesPerCase,
			MinSuccessDelta:   c.Gate.MinSuccessDelta,
			Confidence:        c.Gate.Confidence,
			BootstrapSamples:  c.Gate.BootstrapSamples,
			MaxTokenRatio:     c.Gate.MaxTokenRatio,
			MaxWallTimeRatio:  c.Gate.MaxWallTimeRatio,
			MaxToolCallsRatio: c.Gate.MaxToolCallsRatio,
		},
	}, nil
}

func validateCLIEvolutionTrustedIDs(values []string) error {
	for _, value := range values {
		if !cliEvolutionTrustedIDRe.MatchString(strings.TrimSpace(value)) {
			return cliEvolutionConfigError("evolution trusted evaluator id")
		}
	}
	return nil
}

func validCLIEvolutionBoundedFloat(
	value, minimum, maximum float64,
	maxInclusive bool,
) bool {
	if value == 0 {
		return true
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value < minimum {
		return false
	}
	if maxInclusive {
		return value <= maximum
	}
	return value < maximum
}

func validCLIEvolutionMaximum(value, maximum float64) bool {
	if value == 0 {
		return true
	}
	return !math.IsNaN(value) &&
		!math.IsInf(value, 0) &&
		value > 0 &&
		value <= maximum
}
