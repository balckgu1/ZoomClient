package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zoomClient/clients"
	"zoomClient/evolution"
	"zoomClient/experience"
)

const evoConfigTestSecret = "SENSITIVE_EVOLUTION_CONFIG_SENTINEL_42"

func evoConfigTestAssertInvalid(t *testing.T, err error, forbidden ...string) {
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
		if value == "" {
			continue
		}
		if strings.Contains(message, value) {
			t.Fatalf("error leaked %q: %q", value, message)
		}
	}
}

func evoConfigTestGate(mutate func(*cliRawEvolutionGateConfig)) cliRawEvolutionGateConfig {
	gate := cliRawEvolutionGateConfig{
		MinCases:          50,
		EpisodesPerCase:   5,
		MinSuccessDelta:   0.05,
		Confidence:        0.95,
		BootstrapSamples:  1000,
		MaxTokenRatio:     1.25,
		MaxWallTimeRatio:  1.50,
		MaxToolCallsRatio: 1.25,
	}
	if mutate != nil {
		mutate(&gate)
	}
	return gate
}

func evoConfigTestInvalidCfg(gate cliRawEvolutionGateConfig) cliRawEvolutionConfig {
	return cliRawEvolutionConfig{
		Mode:               evoConfigTestSecret,
		TrustedRunnerIDs:   []string{"runner.one"},
		TrustedVerifierIDs: []string{"verifier.one"},
		Gate:               gate,
	}
}

func evoConfigTestCaptureStderr(t *testing.T, fn func()) string {
	t.Helper()
	oldStderr := os.Stderr
	file, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	os.Stderr = file
	defer func() {
		os.Stderr = oldStderr
		if closeErr := file.Close(); closeErr != nil {
			t.Errorf("close stderr capture: %v", closeErr)
		}
	}()

	fn()
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek stderr capture: %v", err)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatalf("read stderr capture: %v", err)
	}
	return string(data)
}

func TestDecodeCLIEvolutionConfig_Valid(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want cliRawEvolutionConfig
	}{
		{
			name: "missing section",
			yaml: "experience:\n  mode: observe\nother:\n  nested: [1, 2]\n",
			want: cliRawEvolutionConfig{},
		},
		{
			name: "null section",
			yaml: "evolution: null\n",
			want: cliRawEvolutionConfig{},
		},
		{
			name: "empty section",
			yaml: "evolution: {}\n",
			want: cliRawEvolutionConfig{},
		},
		{
			name: "null gate and explicit empty ids",
			yaml: "evolution:\n  mode: \"evaluate\"\n  trustedRunnerIds: []\n  trustedVerifierIds: []\n  gate: null\n",
			want: cliRawEvolutionConfig{
				Mode:               "evaluate",
				TrustedRunnerIDs:   []string{},
				TrustedVerifierIDs: []string{},
			},
		},
		{
			name: "zero gate values",
			yaml: "evolution:\n  mode: \"disabled\"\n  gate:\n    minCases: 0\n    episodesPerCase: 0\n    minSuccessDelta: 0\n    confidence: 0\n    bootstrapSamples: 0\n    maxTokenRatio: 0\n    maxWallTimeRatio: 0\n    maxToolCallsRatio: 0\n",
			want: cliRawEvolutionConfig{
				Mode: "disabled",
				Gate: cliRawEvolutionGateConfig{},
			},
		},
		{
			name: "lower bounds and ignored sections",
			yaml: `experience:
  mode: observe
evolution:
  mode: "evaluate"
  trustedRunnerIds:
    - "runner.one"
    - " runner:two "
    - "A_B-9"
  trustedVerifierIds: ["verify_1"]
  gate:
    minCases: 50
    episodesPerCase: 5
    minSuccessDelta: 0.05
    confidence: 0.95
    bootstrapSamples: 1000
    maxTokenRatio: 1.25
    maxWallTimeRatio: 1.50
    maxToolCallsRatio: 1.25
observability:
  enabled: true
`,
			want: cliRawEvolutionConfig{
				Mode:               "evaluate",
				TrustedRunnerIDs:   []string{"runner.one", " runner:two ", "A_B-9"},
				TrustedVerifierIDs: []string{"verify_1"},
				Gate: cliRawEvolutionGateConfig{
					MinCases:          50,
					EpisodesPerCase:   5,
					MinSuccessDelta:   0.05,
					Confidence:        0.95,
					BootstrapSamples:  1000,
					MaxTokenRatio:     1.25,
					MaxWallTimeRatio:  1.50,
					MaxToolCallsRatio: 1.25,
				},
			},
		},
		{
			name: "single document markers and upper bounds",
			yaml: `---
evolution:
  mode: evaluate
  gate:
    minCases: 10000
    episodesPerCase: 50
    minSuccessDelta: 1
    confidence: 0.999999
    bootstrapSamples: 10000
    maxTokenRatio: 1.0
    maxWallTimeRatio: 1
    maxToolCallsRatio: 1.25
...
`,
			want: cliRawEvolutionConfig{
				Mode: "evaluate",
				Gate: cliRawEvolutionGateConfig{
					MinCases:          10000,
					EpisodesPerCase:   50,
					MinSuccessDelta:   1,
					Confidence:        0.999999,
					BootstrapSamples:  10000,
					MaxTokenRatio:     1.0,
					MaxWallTimeRatio:  1,
					MaxToolCallsRatio: 1.25,
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeCLIEvolutionConfig([]byte(tc.yaml))
			if err != nil {
				t.Fatalf("decodeCLIEvolutionConfig() error = %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("decodeCLIEvolutionConfig() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestDecodeCLIEvolutionConfig_Invalid(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "empty input",
			yaml: "",
		},
		{
			name: "multiple documents",
			yaml: "---\nevolution:\n  mode: evaluate\n---\nevolution:\n  mode: disabled\n",
		},
		{
			name: "multiple documents trailing empty document",
			yaml: "---\nevolution:\n  mode: evaluate\n---\n",
		},
		{
			name: "non mapping root",
			yaml: "- evolution\n- " + evoConfigTestSecret + "\n",
		},
		{
			name: "duplicate root evolution key",
			yaml: "evolution:\n  mode: evaluate\nevolution:\n  mode: " + evoConfigTestSecret + "\n",
		},
		{
			name: "duplicate ignored root key",
			yaml: "other:\n  value: 1\nother:\n  value: " + evoConfigTestSecret + "\n",
		},
		{
			name: "non string root key",
			yaml: "1: " + evoConfigTestSecret + "\n",
		},
		{
			name: "evolution sequence",
			yaml: "evolution:\n  - " + evoConfigTestSecret + "\n",
		},
		{
			name: "evolution scalar",
			yaml: "evolution: " + evoConfigTestSecret + "\n",
		},
		{
			name: "evolution duplicate key",
			yaml: "evolution:\n  mode: evaluate\n  mode: " + evoConfigTestSecret + "\n",
		},
		{
			name: "evolution non string key",
			yaml: "evolution:\n  1: " + evoConfigTestSecret + "\n",
		},
		{
			name: "evolution unknown field",
			yaml: "evolution:\n  " + evoConfigTestSecret + ": true\n",
		},
		{
			name: "mode gets integer",
			yaml: "evolution:\n  mode: 1\n",
		},
		{
			name: "mode gets null",
			yaml: "evolution:\n  mode: null\n",
		},
		{
			name: "mode gets sequence",
			yaml: "evolution:\n  mode: [" + evoConfigTestSecret + "]\n",
		},
		{
			name: "runner ids null",
			yaml: "evolution:\n  trustedRunnerIds: null\n  mode: " + evoConfigTestSecret + "\n",
		},
		{
			name: "runner ids scalar",
			yaml: "evolution:\n  trustedRunnerIds: " + evoConfigTestSecret + "\n",
		},
		{
			name: "runner ids map",
			yaml: "evolution:\n  trustedRunnerIds:\n    id: " + evoConfigTestSecret + "\n",
		},
		{
			name: "runner id item wrong type",
			yaml: "evolution:\n  trustedRunnerIds:\n    - runner-ok\n    - 7\n    - " + evoConfigTestSecret + "\n",
		},
		{
			name: "verifier ids scalar",
			yaml: "evolution:\n  trustedVerifierIds: " + evoConfigTestSecret + "\n",
		},
		{
			name: "verifier id item wrong type",
			yaml: "evolution:\n  trustedVerifierIds:\n    - true\n    - " + evoConfigTestSecret + "\n",
		},
		{
			name: "gate scalar",
			yaml: "evolution:\n  gate: " + evoConfigTestSecret + "\n",
		},
		{
			name: "gate sequence",
			yaml: "evolution:\n  gate:\n    - " + evoConfigTestSecret + "\n",
		},
		{
			name: "gate duplicate key",
			yaml: "evolution:\n  gate:\n    minCases: 50\n    minCases: 60 # " + evoConfigTestSecret + "\n",
		},
		{
			name: "gate non string key",
			yaml: "evolution:\n  gate:\n    1: " + evoConfigTestSecret + "\n",
		},
		{
			name: "gate unknown field",
			yaml: "evolution:\n  gate:\n    " + evoConfigTestSecret + ": 1\n",
		},
		{
			name: "integer field gets float",
			yaml: "evolution:\n  gate:\n    minCases: 50.0\n",
		},
		{
			name: "integer field gets string",
			yaml: "evolution:\n  gate:\n    episodesPerCase: \"" + evoConfigTestSecret + "\"\n",
		},
		{
			name: "integer field gets bool",
			yaml: "evolution:\n  gate:\n    bootstrapSamples: true\n",
		},
		{
			name: "integer field gets null",
			yaml: "evolution:\n  gate:\n    minCases: null\n",
		},
		{
			name: "float field gets string",
			yaml: "evolution:\n  gate:\n    minSuccessDelta: \"" + evoConfigTestSecret + "\"\n",
		},
		{
			name: "float field gets bool",
			yaml: "evolution:\n  gate:\n    confidence: false\n",
		},
		{
			name: "float field gets null",
			yaml: "evolution:\n  gate:\n    maxTokenRatio: null\n",
		},
		{
			name: "malformed yaml",
			yaml: "evolution:\n  mode: [" + evoConfigTestSecret + "\n",
		},
		{
			name: "trailing yaml",
			yaml: "evolution:\n  mode: evaluate\n...\n" + evoConfigTestSecret + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeCLIEvolutionConfig([]byte(tc.yaml))
			evoConfigTestAssertInvalid(t, err, evoConfigTestSecret, "config.yaml")
		})
	}
}

func TestDecodeCLIEvolutionConfig_NonFiniteFloatRejectedByConversion(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{name: "NaN", value: ".nan"},
		{name: "positive infinity", value: ".inf"},
		{name: "negative infinity", value: "-.inf"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := decodeCLIEvolutionConfig(
				[]byte("evolution:\n  gate:\n    confidence: " + tc.value + "\n"),
			)
			if err != nil {
				t.Fatalf("decodeCLIEvolutionConfig() error = %v", err)
			}
			_, err = raw.toEvolutionConfig()
			evoConfigTestAssertInvalid(t, err)
		})
	}
}

func TestCLIRawEvolutionConfigToEvolutionConfig_Valid(t *testing.T) {
	maxID := strings.Repeat("a", 128)
	upperGate := evoConfigTestGate(func(gate *cliRawEvolutionGateConfig) {
		gate.MinCases = 10000
		gate.EpisodesPerCase = 50
		gate.MinSuccessDelta = 1
		gate.Confidence = 0.999999
		gate.BootstrapSamples = 10000
	})
	tinyRatios := evoConfigTestGate(func(gate *cliRawEvolutionGateConfig) {
		gate.MaxTokenRatio = math.SmallestNonzeroFloat64
		gate.MaxWallTimeRatio = math.SmallestNonzeroFloat64
		gate.MaxToolCallsRatio = math.SmallestNonzeroFloat64
	})
	lowerRunnerIDs := []string{" runner.one ", "alpha", "runner.one"}
	lowerVerifierIDs := []string{"verify:one"}

	cases := []struct {
		name string
		cfg  cliRawEvolutionConfig
		want evolution.Config
	}{
		{
			name: "zero values stay service defaults",
			cfg:  cliRawEvolutionConfig{},
			want: evolution.Config{},
		},
		{
			name: "lower bounds and raw ids preserved",
			cfg: cliRawEvolutionConfig{
				Mode:               " PrOmOtE ",
				TrustedRunnerIDs:   lowerRunnerIDs,
				TrustedVerifierIDs: lowerVerifierIDs,
				Gate:               evoConfigTestGate(nil),
			},
			want: evolution.Config{
				Mode:               evolution.Mode(" PrOmOtE "),
				TrustedRunnerIDs:   lowerRunnerIDs,
				TrustedVerifierIDs: lowerVerifierIDs,
				Gate: evolution.GatePolicy{
					MinCases:          50,
					EpisodesPerCase:   5,
					MinSuccessDelta:   0.05,
					Confidence:        0.95,
					BootstrapSamples:  1000,
					MaxTokenRatio:     1.25,
					MaxWallTimeRatio:  1.50,
					MaxToolCallsRatio: 1.25,
				},
			},
		},
		{
			name: "maximum id length",
			cfg: cliRawEvolutionConfig{
				Mode:               "evaluate",
				TrustedRunnerIDs:   []string{maxID},
				TrustedVerifierIDs: []string{maxID},
			},
			want: evolution.Config{
				Mode:               "evaluate",
				TrustedRunnerIDs:   []string{maxID},
				TrustedVerifierIDs: []string{maxID},
			},
		},
		{
			name: "upper bounds",
			cfg: cliRawEvolutionConfig{
				Mode:               "evaluate",
				TrustedRunnerIDs:   []string{},
				TrustedVerifierIDs: []string{},
				Gate:               upperGate,
			},
			want: evolution.Config{
				Mode:               "evaluate",
				TrustedRunnerIDs:   []string{},
				TrustedVerifierIDs: []string{},
				Gate: evolution.GatePolicy{
					MinCases:          10000,
					EpisodesPerCase:   50,
					MinSuccessDelta:   1,
					Confidence:        0.999999,
					BootstrapSamples:  10000,
					MaxTokenRatio:     1.25,
					MaxWallTimeRatio:  1.50,
					MaxToolCallsRatio: 1.25,
				},
			},
		},
		{
			name: "positive ratios below defaults",
			cfg: cliRawEvolutionConfig{
				Gate: tinyRatios,
			},
			want: evolution.Config{
				Gate: evolution.GatePolicy{
					MinCases:          50,
					EpisodesPerCase:   5,
					MinSuccessDelta:   0.05,
					Confidence:        0.95,
					BootstrapSamples:  1000,
					MaxTokenRatio:     math.SmallestNonzeroFloat64,
					MaxWallTimeRatio:  math.SmallestNonzeroFloat64,
					MaxToolCallsRatio: math.SmallestNonzeroFloat64,
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.cfg.toEvolutionConfig()
			if err != nil {
				t.Fatalf("toEvolutionConfig() error = %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("toEvolutionConfig() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestCLIRawEvolutionConfigToEvolutionConfig_RejectsBounds(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*cliRawEvolutionGateConfig)
	}{
		{name: "minCases below", mutate: func(g *cliRawEvolutionGateConfig) { g.MinCases = 49 }},
		{name: "minCases above", mutate: func(g *cliRawEvolutionGateConfig) { g.MinCases = 10001 }},
		{name: "episodesPerCase below", mutate: func(g *cliRawEvolutionGateConfig) { g.EpisodesPerCase = 4 }},
		{name: "episodesPerCase above", mutate: func(g *cliRawEvolutionGateConfig) { g.EpisodesPerCase = 51 }},
		{name: "minSuccessDelta below", mutate: func(g *cliRawEvolutionGateConfig) { g.MinSuccessDelta = 0.049999 }},
		{name: "minSuccessDelta above", mutate: func(g *cliRawEvolutionGateConfig) { g.MinSuccessDelta = 1.000001 }},
		{name: "confidence below", mutate: func(g *cliRawEvolutionGateConfig) { g.Confidence = 0.949999 }},
		{name: "confidence at one", mutate: func(g *cliRawEvolutionGateConfig) { g.Confidence = 1 }},
		{name: "confidence above one", mutate: func(g *cliRawEvolutionGateConfig) { g.Confidence = 1.000001 }},
		{name: "bootstrapSamples below", mutate: func(g *cliRawEvolutionGateConfig) { g.BootstrapSamples = 999 }},
		{name: "bootstrapSamples above", mutate: func(g *cliRawEvolutionGateConfig) { g.BootstrapSamples = 10001 }},
		{name: "maxTokenRatio negative", mutate: func(g *cliRawEvolutionGateConfig) { g.MaxTokenRatio = -0.0001 }},
		{name: "maxTokenRatio above", mutate: func(g *cliRawEvolutionGateConfig) { g.MaxTokenRatio = 1.250001 }},
		{name: "maxWallTimeRatio negative", mutate: func(g *cliRawEvolutionGateConfig) { g.MaxWallTimeRatio = -0.0001 }},
		{name: "maxWallTimeRatio above", mutate: func(g *cliRawEvolutionGateConfig) { g.MaxWallTimeRatio = 1.500001 }},
		{name: "maxToolCallsRatio negative", mutate: func(g *cliRawEvolutionGateConfig) { g.MaxToolCallsRatio = -0.0001 }},
		{name: "maxToolCallsRatio above", mutate: func(g *cliRawEvolutionGateConfig) { g.MaxToolCallsRatio = 1.250001 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := evoConfigTestInvalidCfg(evoConfigTestGate(tc.mutate))
			got, err := cfg.toEvolutionConfig()
			evoConfigTestAssertInvalid(t, err, evoConfigTestSecret, "config.yaml")
			if !reflect.DeepEqual(got, evolution.Config{}) {
				t.Fatalf("toEvolutionConfig() = %#v, want zero config on error", got)
			}
		})
	}
}

func TestCLIRawEvolutionConfigToEvolutionConfig_RejectsInvalidIDs(t *testing.T) {
	longID := strings.Repeat("a", 129)
	cases := []struct {
		name      string
		cfg       cliRawEvolutionConfig
		forbidden []string
	}{
		{
			name: "runner empty",
			cfg: cliRawEvolutionConfig{
				Mode:             evoConfigTestSecret,
				TrustedRunnerIDs: []string{""},
			},
		},
		{
			name: "runner whitespace",
			cfg: cliRawEvolutionConfig{
				Mode:             evoConfigTestSecret,
				TrustedRunnerIDs: []string{" \t "},
			},
			forbidden: []string{"\t"},
		},
		{
			name: "runner illegal characters",
			cfg: cliRawEvolutionConfig{
				Mode:             "evaluate",
				TrustedRunnerIDs: []string{evoConfigTestSecret + "/bad"},
			},
		},
		{
			name: "runner too long",
			cfg: cliRawEvolutionConfig{
				Mode:             "evaluate",
				TrustedRunnerIDs: []string{longID},
			},
			forbidden: []string{longID},
		},
		{
			name: "verifier empty",
			cfg: cliRawEvolutionConfig{
				Mode:               evoConfigTestSecret,
				TrustedVerifierIDs: []string{""},
			},
		},
		{
			name: "verifier illegal characters",
			cfg: cliRawEvolutionConfig{
				Mode:               "evaluate",
				TrustedVerifierIDs: []string{"bad id " + evoConfigTestSecret},
			},
		},
		{
			name: "verifier too long",
			cfg: cliRawEvolutionConfig{
				Mode:               "evaluate",
				TrustedVerifierIDs: []string{longID},
			},
			forbidden: []string{longID},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forbidden := append([]string{evoConfigTestSecret, "config.yaml"}, tc.forbidden...)
			got, err := tc.cfg.toEvolutionConfig()
			evoConfigTestAssertInvalid(t, err, forbidden...)
			if !reflect.DeepEqual(got, evolution.Config{}) {
				t.Fatalf("toEvolutionConfig() = %#v, want zero config on error", got)
			}
		})
	}
}

func TestCLIRawEvolutionConfigToEvolutionConfig_RejectsNonFiniteFloats(t *testing.T) {
	fields := []struct {
		name string
		set  func(*cliRawEvolutionGateConfig, float64)
	}{
		{name: "minSuccessDelta", set: func(g *cliRawEvolutionGateConfig, v float64) { g.MinSuccessDelta = v }},
		{name: "confidence", set: func(g *cliRawEvolutionGateConfig, v float64) { g.Confidence = v }},
		{name: "maxTokenRatio", set: func(g *cliRawEvolutionGateConfig, v float64) { g.MaxTokenRatio = v }},
		{name: "maxWallTimeRatio", set: func(g *cliRawEvolutionGateConfig, v float64) { g.MaxWallTimeRatio = v }},
		{name: "maxToolCallsRatio", set: func(g *cliRawEvolutionGateConfig, v float64) { g.MaxToolCallsRatio = v }},
	}
	values := []struct {
		name  string
		value float64
	}{
		{name: "NaN", value: math.NaN()},
		{name: "positive infinity", value: math.Inf(1)},
		{name: "negative infinity", value: math.Inf(-1)},
	}

	for _, field := range fields {
		for _, value := range values {
			t.Run(field.name+"/"+value.name, func(t *testing.T) {
				cfg := evoConfigTestInvalidCfg(evoConfigTestGate(func(gate *cliRawEvolutionGateConfig) {
					field.set(gate, value.value)
				}))
				got, err := cfg.toEvolutionConfig()
				evoConfigTestAssertInvalid(t, err, evoConfigTestSecret, "config.yaml")
				if !reflect.DeepEqual(got, evolution.Config{}) {
					t.Fatalf("toEvolutionConfig() = %#v, want zero config on error", got)
				}
			})
		}
	}
}

func TestLoadCLIEvolutionConfig(t *testing.T) {
	t.Run("reads exact config file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "config-"+evoConfigTestSecret)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir config dir: %v", err)
		}
		body := `experience:
  mode: observe
evolution:
  mode: "evaluate"
  trustedRunnerIds: ["runner.one"]
  trustedVerifierIds: ["verifier.one"]
  gate:
    minCases: 50
    episodesPerCase: 5
    minSuccessDelta: 0.05
    confidence: 0.95
    bootstrapSamples: 1000
    maxTokenRatio: 1.25
    maxWallTimeRatio: 1.50
    maxToolCallsRatio: 1.25
`
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(body), 0o600); err != nil {
			t.Fatalf("write config.yaml: %v", err)
		}

		raw, err := loadCLIEvolutionConfig(dir)
		if err != nil {
			t.Fatalf("loadCLIEvolutionConfig() error = %v", err)
		}
		cfg, err := raw.toEvolutionConfig()
		if err != nil {
			t.Fatalf("toEvolutionConfig() error = %v", err)
		}
		if cfg.Mode != evolution.ModeEvaluate {
			t.Fatalf("mode = %q, want %q", cfg.Mode, evolution.ModeEvaluate)
		}
		if !reflect.DeepEqual(cfg.TrustedRunnerIDs, []string{"runner.one"}) ||
			!reflect.DeepEqual(cfg.TrustedVerifierIDs, []string{"verifier.one"}) {
			t.Fatalf("ids = (%v, %v), want runner.one and verifier.one", cfg.TrustedRunnerIDs, cfg.TrustedVerifierIDs)
		}
		if cfg.Gate.MinCases != 50 ||
			cfg.Gate.EpisodesPerCase != 5 ||
			cfg.Gate.MinSuccessDelta != 0.05 ||
			cfg.Gate.Confidence != 0.95 ||
			cfg.Gate.BootstrapSamples != 1000 ||
			cfg.Gate.MaxTokenRatio != 1.25 ||
			cfg.Gate.MaxWallTimeRatio != 1.50 ||
			cfg.Gate.MaxToolCallsRatio != 1.25 {
			t.Fatalf("gate = %#v, want configured boundary values", cfg.Gate)
		}
	})

	t.Run("missing file returns fixed read error", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "missing-"+evoConfigTestSecret)
		_, err := loadCLIEvolutionConfig(dir)
		evoConfigTestAssertInvalid(t, err, dir, filepath.Base(dir), evoConfigTestSecret, "config.yaml")
		want := evolution.ErrInvalidConfig.Error() + ": evolution config read"
		if err.Error() != want {
			t.Fatalf("error = %q, want %q", err.Error(), want)
		}
	})

	t.Run("empty config dir returns fixed error", func(t *testing.T) {
		_, err := loadCLIEvolutionConfig("")
		evoConfigTestAssertInvalid(t, err, "config.yaml")
		want := evolution.ErrInvalidConfig.Error() + ": evolution config dir"
		if err.Error() != want {
			t.Fatalf("error = %q, want %q", err.Error(), want)
		}
	})

	t.Run("read failure returns fixed read error", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "read-failure-"+evoConfigTestSecret)
		if err := os.MkdirAll(filepath.Join(dir, "config.yaml"), 0o700); err != nil {
			t.Fatalf("mkdir config.yaml directory: %v", err)
		}
		_, err := loadCLIEvolutionConfig(dir)
		evoConfigTestAssertInvalid(t, err, dir, filepath.Base(dir), evoConfigTestSecret, "config.yaml")
		want := evolution.ErrInvalidConfig.Error() + ": evolution config read"
		if err.Error() != want {
			t.Fatalf("error = %q, want %q", err.Error(), want)
		}
	})
}

func TestCLIEvolutionConfig_DoesNotWriteStderrOrLeakPath(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "stderr-"+evoConfigTestSecret)
	var loadErr, decodeErr, convertErr error

	stderr := evoConfigTestCaptureStderr(t, func() {
		_, loadErr = loadCLIEvolutionConfig(missingDir)
		_, decodeErr = decodeCLIEvolutionConfig(
			[]byte("evolution:\n  " + evoConfigTestSecret + ": true\n"),
		)
		_, convertErr = (cliRawEvolutionConfig{
			TrustedRunnerIDs: []string{evoConfigTestSecret + "/bad"},
		}).toEvolutionConfig()
	})

	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	evoConfigTestAssertInvalid(t, loadErr, missingDir, filepath.Base(missingDir), evoConfigTestSecret, "config.yaml")
	evoConfigTestAssertInvalid(t, decodeErr, evoConfigTestSecret, "config.yaml")
	evoConfigTestAssertInvalid(t, convertErr, evoConfigTestSecret, "config.yaml")
}

const (
	evolveCLITestProjectID  = "project-evolve-cli-roundtrip"
	evolveCLITestRunnerID   = "runner-safe"
	evolveCLITestVerifierID = "verifier-safe"
	evolveCLITestPolicySHA  = "fcda6ef2502cc79d7260debb8a6ffed9d5b653760c45c20c1d7f332db8ea6ed2"
)

type evolveCLITestClock struct {
	now time.Time
}

func (c evolveCLITestClock) Now() time.Time {
	return c.now
}

type evolveCLITestProposer struct {
	model         string
	promptVersion string
	variant       string
	err           error
}

func (p evolveCLITestProposer) ProposerMetadata() evolution.ProposerMetadata {
	return evolution.ProposerMetadata{
		Model:         p.model,
		PromptVersion: p.promptVersion,
	}
}

func (p evolveCLITestProposer) Propose(
	_ context.Context,
	_ evolution.ProposalRequest,
) (evolution.Candidate, error) {
	if p.err != nil {
		return evolution.Candidate{}, p.err
	}
	variant := p.variant
	if variant == "" {
		variant = "default"
	}
	return evolution.Candidate{
		ProposerModel:         p.model,
		ProposerPromptVersion: p.promptVersion,
		Diagnosis:             "Apply verified " + variant + " guidance.",
		ExpectedEffect:        "Improve deterministic task completion.",
		Artifacts: []evolution.Artifact{{
			Kind:    evolution.ArtifactPromptGuidance,
			Name:    "prompt-guidance",
			Content: "Check results carefully for " + variant + ".\n",
		}},
	}, nil
}

type evolveCLITestBaseSource struct {
	snapshot evolution.BaseAssetSnapshot
}

func (s evolveCLITestBaseSource) LoadBaseAssets(
	_ context.Context,
) (evolution.BaseAssetSnapshot, error) {
	return s.snapshot, nil
}

type evolveCLITestDevSource struct {
	snapshot evolution.DevDatasetSnapshot
}

func (s evolveCLITestDevSource) LoadDevDataset(
	_ context.Context,
	_, _ string,
) (evolution.DevDatasetSnapshot, error) {
	return s.snapshot, nil
}

type evolveCLITestFailingStore struct {
	evolution.VersionStore
	activeErr error
}

type evolveCLITestKillSwitch struct {
	active bool
	err    error
}

func (k evolveCLITestKillSwitch) Active() (bool, error) {
	return k.active, k.err
}

func (s evolveCLITestFailingStore) Active(
	_ context.Context,
	_ string,
) (evolution.ActiveManifest, error) {
	return evolution.ActiveManifest{}, s.activeErr
}

type evolveCLITestFixture struct {
	env        evoTestEnv
	clock      evolveCLITestClock
	evidenceID string
	base       evolution.BaseAssetSnapshot
	dev        evolution.DevDatasetSnapshot
}

func evolveCLITestNewFixture(t *testing.T) *evolveCLITestFixture {
	t.Helper()
	env := evoTestNewEnv(t)
	fixture := &evolveCLITestFixture{
		env:   env,
		clock: evolveCLITestClock{now: env.now},
		base: evolution.BaseAssetSnapshot{
			Fingerprint: evolution.BaseFingerprint{
				BasePromptSHA256:       evolveCLITestHash("base-prompt"),
				BaseSkillsSHA256:       evolveCLITestHash("base-skills"),
				ToolSchemaSHA256:       evolveCLITestHash("tool-schema"),
				PermissionPolicySHA256: evolveCLITestHash("permission-policy"),
				ModelIdentitySHA256:    evolveCLITestHash("model-identity"),
				RuntimeSchemaSHA256:    evolveCLITestHash("runtime-schema"),
			},
			Assets: []evolution.PublicAssetInfo{{
				Kind:   "prompt",
				Name:   "core",
				SHA256: evolveCLITestHash("base-prompt-asset"),
				Size:   512,
			}},
		},
		dev: evolution.DevDatasetSnapshot{
			Ref: evolution.DatasetRef{
				ID:        "dev-evolve",
				Version:   "v1",
				Role:      evolution.DatasetDev,
				SHA256:    evolveCLITestHash("dev-dataset"),
				CaseCount: 1,
			},
			Cases: []evolution.DevCaseView{{
				CaseID:          "case-001",
				TaskClass:       "coding",
				PublicTask:      "Fix parser edge cases.",
				PublicTestNames: []string{"TestParser"},
				FailureCodes:    []string{},
			}},
		},
	}
	if got := evolution.GatePolicySHA256(evolveCLITestGatePolicy()); got != evolveCLITestPolicySHA {
		t.Fatalf("test gate policy sha = %q, want %q", got, evolveCLITestPolicySHA)
	}
	evolveCLITestWriteConfig(t, fixture)

	service, err := experience.NewService(
		evolveCLITestExperienceConfig(env.dataDir),
		experience.Dependencies{
			WorkspaceDir: env.workspace,
			Clock:        fixture.clock,
		},
	)
	if err != nil {
		t.Fatalf("experience.NewService: %v", err)
	}
	record, err := service.Capture(
		context.Background(),
		evoTestCaptureInput(
			"evt_evolve_cli_0001",
			"coding",
			"Fix parser edge cases.",
		),
	)
	if err != nil {
		t.Fatalf("experience.Service.Capture: %v", err)
	}
	fixture.evidenceID = record.ID
	return fixture
}

func evolveCLITestHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func evolveCLITestGatePolicy() evolution.GatePolicy {
	return evolution.GatePolicy{
		MinCases:           50,
		EpisodesPerCase:    5,
		MinSuccessDelta:    0.05,
		Confidence:         0.95,
		BootstrapSamples:   1000,
		MaxTokenRatio:      1.25,
		MaxWallTimeRatio:   1.50,
		MaxToolCallsRatio:  1.25,
		TrustedRunnerIDs:   []string{evolveCLITestRunnerID},
		TrustedVerifierIDs: []string{evolveCLITestVerifierID},
	}
}

func evolveCLITestExperienceConfig(dataDir string) experience.Config {
	return experience.Config{
		Mode:           experience.ModeObserve,
		Dir:            dataDir,
		RetentionDays:  30,
		TopK:           3,
		MaxPromptBytes: 2048,
		ProjectID:      evolveCLITestProjectID,
	}
}

func evolveCLITestWriteConfig(t *testing.T, fixture *evolveCLITestFixture) {
	t.Helper()
	body := fmt.Sprintf(`experience:
  mode: "observe"
  dir: %q
  retentionDays: 30
  topK: 3
  maxPromptBytes: 2048
  projectId: %q
evolution:
  mode: "evaluate"
  trustedRunnerIds: [%q]
  trustedVerifierIds: [%q]
  gate:
    minCases: 50
    episodesPerCase: 5
    minSuccessDelta: 0.05
    confidence: 0.95
    bootstrapSamples: 1000
    maxTokenRatio: 1.25
    maxWallTimeRatio: 1.50
    maxToolCallsRatio: 1.25
`,
		fixture.env.dataDir,
		evolveCLITestProjectID,
		evolveCLITestRunnerID,
		evolveCLITestVerifierID,
	)
	evoTestWriteFile(
		t,
		filepath.Join(fixture.env.configDir, "config.yaml"),
		body,
	)
}

func evolveCLITestWriteModeConfig(
	t *testing.T,
	env evoTestEnv,
	evolutionMode string,
	experienceMode string,
) {
	t.Helper()
	body := fmt.Sprintf(`experience:
  mode: %s
  dir: %s
  retentionDays: 30
  topK: 3
  maxPromptBytes: 2048
  projectId: %s
evolution:
  mode: %s
`,
		strconv.Quote(experienceMode),
		strconv.Quote(env.dataDir),
		strconv.Quote(evolveCLITestProjectID),
		strconv.Quote(evolutionMode),
	)
	evoTestWriteFile(
		t,
		filepath.Join(env.configDir, "config.yaml"),
		body,
	)
}

func evolveCLITestWriteRuntimeConfig(
	t *testing.T,
	fixture *evolveCLITestFixture,
	skillRoot string,
) (string, string, string) {
	t.Helper()
	memoryDir := filepath.Join(fixture.env.workspace, "memory-not-created")
	tasksDir := filepath.Join(fixture.env.workspace, "tasks-not-created")
	compactDir := filepath.Join(fixture.env.workspace, "compact-not-created")
	body := fmt.Sprintf(`skills:
  dirs:
    - %s
tools:
  defaultBashTimeout: 17
memory:
  dir: %s
  autoExtractOnTurn: false
tasks:
  dir: %s
compact:
  contextLimit: 4096
  persistDir: %s
agentloop:
  todoRoundsThreshold: 4
permission:
  mode: "auto"
  interactive: false
experience:
  mode: "observe"
  dir: %s
  retentionDays: 30
  topK: 3
  maxPromptBytes: 2048
  projectId: %s
evolution:
  mode: "evaluate"
  trustedRunnerIds: [%s]
  trustedVerifierIds: [%s]
  gate:
    minCases: 50
    episodesPerCase: 5
    minSuccessDelta: 0.05
    confidence: 0.95
    bootstrapSamples: 1000
    maxTokenRatio: 1.25
    maxWallTimeRatio: 1.50
    maxToolCallsRatio: 1.25
`,
		strconv.Quote(skillRoot),
		strconv.Quote(memoryDir),
		strconv.Quote(tasksDir),
		strconv.Quote(compactDir),
		strconv.Quote(fixture.env.dataDir),
		strconv.Quote(evolveCLITestProjectID),
		strconv.Quote(evolveCLITestRunnerID),
		strconv.Quote(evolveCLITestVerifierID),
	)
	evoTestWriteFile(
		t,
		filepath.Join(fixture.env.configDir, "config.yaml"),
		body,
	)
	return memoryDir, tasksDir, compactDir
}

func evolveCLITestWriteDevManifest(
	t *testing.T,
	env evoTestEnv,
) {
	t.Helper()
	manifest := `{
  "manifest_version": 1,
  "id": "dev-evolve",
  "version": "v1",
  "role": "dev",
  "case_count": 1,
  "cases": [
    {
      "case_id": "case-001",
      "task_class": "coding",
      "public_task": "Fix parser edge cases.",
      "public_test_names": ["TestParser"],
      "failure_codes": []
    }
  ]
}`
	evoTestWriteFile(
		t,
		filepath.Join(
			env.dataDir,
			"controlled-evolution",
			"datasets",
			"dev-evolve",
			"v1",
			"manifest.json",
		),
		manifest,
	)
}

func evolveCLITestRawCandidateJSON(
	request evolution.ProposalRequest,
) ([]byte, error) {
	if len(request.Evidence) == 0 {
		return nil, errors.New("proposal request has no evidence")
	}
	candidate := evolution.Candidate{
		SchemaVersion:         1,
		ID:                    "cand_" + evolveCLITestHash("forged-id"),
		ProjectIDHash:         request.ProjectIDHash,
		CreatedAt:             time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC),
		ParentVersionID:       request.ParentVersionID,
		ProposerModel:         "placeholder-model",
		ProposerPromptVersion: "",
		ProposalRequestSHA256: evolveCLITestHash("forged-request"),
		EvidenceIDs:           []string{request.Evidence[0].ID},
		Diagnosis:             "Apply verified runtime assembly guidance.",
		ExpectedEffect:        "Improve deterministic task completion.",
		Artifacts: []evolution.Artifact{{
			Kind:    evolution.ArtifactPromptGuidance,
			Name:    "prompt-guidance",
			Content: "Check results carefully.\n",
			SHA256:  evolveCLITestHash("forged-artifact"),
			Size:    999,
		}},
		CandidateFingerprint: evolution.CandidateFingerprint{
			Base:             request.BaseFingerprint,
			DevDatasetSHA256: evolveCLITestHash("forged-dev"),
		},
		ContentSHA256: evolveCLITestHash("forged-content"),
	}
	return json.Marshal(candidate)
}

func (f *evolveCLITestFixture) proposalDraft() evolution.ProposalDraft {
	return evolution.ProposalDraft{
		EvidenceIDs:       []string{f.evidenceID},
		DevDatasetID:      f.dev.Ref.ID,
		DevDatasetVersion: f.dev.Ref.Version,
	}
}

func (f *evolveCLITestFixture) evolveDeps(
	proposer evolution.Proposer,
) evolveCLIDeps {
	return evolveCLIDeps{
		WorkspaceDir: f.env.workspace,
		Now:          func() time.Time { return f.env.now },
		ServiceDependencies: evolution.ServiceDependencies{
			Proposer:    proposer,
			DevDatasets: evolveCLITestDevSource{snapshot: f.dev},
			BaseAssets:  evolveCLITestBaseSource{snapshot: f.base},
		},
	}
}

func evolveCLITestDirectService(
	t *testing.T,
	fixture *evolveCLITestFixture,
	proposer evolution.Proposer,
) *evolution.Service {
	t.Helper()
	experienceService, err := experience.NewService(
		evolveCLITestExperienceConfig(fixture.env.dataDir),
		experience.Dependencies{
			WorkspaceDir: fixture.env.workspace,
			Clock:        fixture.clock,
		},
	)
	if err != nil {
		t.Fatalf("experience.NewService: %v", err)
	}
	service, err := evolution.NewService(
		evolution.Config{
			Mode: evolution.ModeEvaluate,
			Gate: evolveCLITestGatePolicy(),
		},
		evolveCLITestProjectID,
		evolution.ServiceDependencies{
			Store:       evolution.NewFileVersionStore(fixture.env.dataDir),
			Experience:  experienceService,
			Proposer:    proposer,
			DevDatasets: evolveCLITestDevSource{snapshot: fixture.dev},
			BaseAssets:  evolveCLITestBaseSource{snapshot: fixture.base},
			Clock:       fixture.clock,
			KillSwitch:  evolution.NewFileKillSwitch(fixture.env.dataDir),
		},
	)
	if err != nil {
		t.Fatalf("evolution.NewService: %v", err)
	}
	return service
}

func evolveCLITestSeedPublishedVersion(
	t *testing.T,
	fixture *evolveCLITestFixture,
	variant string,
) (string, evolution.ActiveManifest) {
	t.Helper()
	ctx := context.Background()
	service := evolveCLITestDirectService(t, fixture, evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       variant,
	})
	candidate, err := service.Propose(ctx, fixture.proposalDraft())
	if err != nil {
		t.Fatalf("seed Propose(%q): %v", variant, err)
	}
	promotion := evolveCLITestRunnerReport(
		t,
		fixture,
		candidate,
		evolution.ReportPromotion,
		"",
	)
	if _, err = service.ImportReport(ctx, promotion); err != nil {
		t.Fatalf("seed ImportReport(%q): %v", variant, err)
	}
	gate, err := service.GateRawReport(ctx, promotion.ContentSHA256)
	if err != nil {
		t.Fatalf("seed GateRawReport(%q): %v", variant, err)
	}
	if gate.VersionID == "" {
		t.Fatalf("seed gate(%q) did not create a version", variant)
	}
	final := evolveCLITestRunnerReport(
		t,
		fixture,
		candidate,
		evolution.ReportFinal,
		gate.VersionID,
	)
	if _, err = service.ConfirmFinal(ctx, final, gate.VersionID); err != nil {
		t.Fatalf("seed ConfirmFinal(%q): %v", variant, err)
	}
	manifest, err := service.Publish(
		ctx,
		gate.VersionID,
		candidate.ParentVersionID,
		gate.VersionID,
	)
	if err != nil {
		t.Fatalf("seed Publish(%q): %v", variant, err)
	}
	if manifest.ActiveVersionID != gate.VersionID {
		t.Fatalf(
			"seed active version = %q, want %q",
			manifest.ActiveVersionID,
			gate.VersionID,
		)
	}
	return gate.VersionID, manifest
}

type evolveCLITestRunnerReportContent struct {
	SchemaVersion        int                            `json:"schema_version"`
	Kind                 evolution.ReportKind           `json:"kind"`
	ProjectIDHash        string                         `json:"project_id_sha256"`
	CandidateID          string                         `json:"candidate_id"`
	CandidateSHA256      string                         `json:"candidate_sha256"`
	ParentVersionID      string                         `json:"parent_version_id"`
	TargetVersionID      string                         `json:"target_version_id"`
	Dataset              evolution.DatasetRef           `json:"dataset"`
	PolicySHA256         string                         `json:"policy_sha256"`
	CandidateFingerprint evolution.CandidateFingerprint `json:"candidate_fingerprint"`
	Runner               evolution.RunnerInfo           `json:"runner"`
	Verifier             evolution.VerifierInfo         `json:"verifier"`
	CreatedAt            time.Time                      `json:"created_at"`
	Cases                []evolution.CaseReport         `json:"cases"`
}

func evolveCLITestRunnerReportSHA(
	t *testing.T,
	report evolution.RunnerReport,
) string {
	t.Helper()
	encoded, err := json.Marshal(evolveCLITestRunnerReportContent{
		SchemaVersion:        report.SchemaVersion,
		Kind:                 report.Kind,
		ProjectIDHash:        report.ProjectIDHash,
		CandidateID:          report.CandidateID,
		CandidateSHA256:      report.CandidateSHA256,
		ParentVersionID:      report.ParentVersionID,
		TargetVersionID:      report.TargetVersionID,
		Dataset:              report.Dataset,
		PolicySHA256:         report.PolicySHA256,
		CandidateFingerprint: report.CandidateFingerprint,
		Runner:               report.Runner,
		Verifier:             report.Verifier,
		CreatedAt:            report.CreatedAt,
		Cases:                report.Cases,
	})
	if err != nil {
		t.Fatalf("marshal runner report content: %v", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func evolveCLITestCases() []evolution.CaseReport {
	cases := make([]evolution.CaseReport, 0, 50)
	for i := 1; i <= 50; i++ {
		arm := func(successes int) evolution.ArmCaseSummary {
			return evolution.ArmCaseSummary{
				Episodes:       5,
				Successes:      successes,
				MeanTokens:     100,
				MeanWallTimeMs: 1000,
				MeanToolCalls:  2,
			}
		}
		cases = append(cases, evolution.CaseReport{
			CaseID:    fmt.Sprintf("case-%03d", i),
			TaskClass: "coding",
			B0:        arm(0),
			BPrev:     arm(0),
			Candidate: arm(5),
		})
	}
	return cases
}

func evolveCLITestIsolation(seed string) evolution.IsolationAttestation {
	return evolution.IsolationAttestation{
		Verified:                    true,
		Provider:                    "isolated-provider",
		ProviderVersion:             "1.0.0",
		ControlRootOutsideWorkspace: true,
		AgentCannotReadControl:      true,
		VerifierIsolated:            true,
		EvidenceSHA256:              evolveCLITestHash(seed),
	}
}

func evolveCLITestRunnerReport(
	t *testing.T,
	fixture *evolveCLITestFixture,
	candidate evolution.Candidate,
	kind evolution.ReportKind,
	targetVersionID string,
) evolution.RunnerReport {
	t.Helper()
	role := evolution.DatasetPromo
	datasetID := "promo-holdout"
	datasetDigest := evolveCLITestHash("promo-holdout-dataset")
	if kind == evolution.ReportFinal {
		role = evolution.DatasetFinal
		datasetID = "final-holdout"
		datasetDigest = evolveCLITestHash("final-holdout-dataset")
	}
	report := evolution.RunnerReport{
		SchemaVersion:   1,
		Kind:            kind,
		ProjectIDHash:   experience.HashProjectID(evolveCLITestProjectID),
		CandidateID:     candidate.ID,
		CandidateSHA256: candidate.ContentSHA256,
		ParentVersionID: candidate.ParentVersionID,
		TargetVersionID: targetVersionID,
		Dataset: evolution.DatasetRef{
			ID:        datasetID,
			Version:   "2026.12",
			Role:      role,
			SHA256:    datasetDigest,
			CaseCount: 50,
		},
		PolicySHA256:         evolveCLITestPolicySHA,
		CandidateFingerprint: candidate.CandidateFingerprint,
		Runner: evolution.RunnerInfo{
			ID:           evolveCLITestRunnerID,
			Version:      "1.0.0",
			BinarySHA256: evolveCLITestHash("runner-binary"),
			Isolation:    evolveCLITestIsolation("runner-isolation"),
		},
		Verifier: evolution.VerifierInfo{
			ID:           evolveCLITestVerifierID,
			Version:      "1.0.0",
			BinarySHA256: evolveCLITestHash("verifier-binary"),
			Isolation:    evolveCLITestIsolation("verifier-isolation"),
		},
		CreatedAt: fixture.env.now,
		Cases:     evolveCLITestCases(),
	}
	report.ContentSHA256 = evolveCLITestRunnerReportSHA(t, report)
	if err := evolution.ValidateRunnerReport(report); err != nil {
		t.Fatalf("invalid runner report fixture: %v", err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal runner report fixture: %v", err)
	}
	if _, err := evolution.DecodeRunnerReport(encoded); err != nil {
		t.Fatalf("decode strict runner report fixture: %v", err)
	}
	return report
}

func evolveCLITestWriteJSON(
	t *testing.T,
	fixture *evolveCLITestFixture,
	name string,
	value any,
) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	return evoTestFile(t, fixture.env, name, string(encoded))
}

func evolveCLITestRunEvolve(
	t *testing.T,
	deps evolveCLIDeps,
	stdin string,
	args ...string,
) evoTestRunResult {
	t.Helper()
	var stdout bytes.Buffer
	exit := runEvolveCLI(
		args,
		strings.NewReader(stdin),
		&stdout,
		deps,
	)
	return evolveCLITestDecodeResult(
		t,
		exit,
		stdout.String(),
		"",
	)
}

func evolveCLITestRunTopLevel(
	t *testing.T,
	deps evolutionCLIDeps,
	stdin string,
	args ...string,
) evoTestRunResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	exit := runEvolutionCLI(
		args,
		strings.NewReader(stdin),
		&stdout,
		&stderr,
		deps,
	)
	return evolveCLITestDecodeResult(
		t,
		exit,
		stdout.String(),
		stderr.String(),
	)
}

func evolveCLITestDecodeResult(
	t *testing.T,
	exit int,
	stdout, stderr string,
) evoTestRunResult {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout missing trailing newline: %q", stdout)
	}
	if strings.Count(stdout, "\n") != 1 {
		t.Fatalf("stdout must be one JSON object on one line: %q", stdout)
	}
	trimmed := strings.TrimSuffix(stdout, "\n")
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		t.Fatalf("stdout is not one JSON object: %q", stdout)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(trimmed)); err != nil {
		t.Fatalf("stdout contains invalid JSON: %v: %q", err, stdout)
	}
	if compact.String() != trimmed {
		t.Fatalf("stdout is not compact JSON: %q", stdout)
	}

	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	var envelope map[string]any
	if err := decoder.Decode(&envelope); err != nil {
		t.Fatalf("decode stdout envelope: %v: %q", err, stdout)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		t.Fatalf("stdout contains trailing JSON data: err=%v stdout=%q", err, stdout)
	}
	return evoTestRunResult{
		exit:   exit,
		stdout: stdout,
		stderr: stderr,
		env:    envelope,
	}
}

func evolveCLITestString(
	t *testing.T,
	values map[string]any,
	key string,
) string {
	t.Helper()
	value, ok := values[key].(string)
	if !ok {
		t.Fatalf("%s = %#v, want string", key, values[key])
	}
	return value
}

func evolveCLITestBool(
	t *testing.T,
	values map[string]any,
	key string,
) bool {
	t.Helper()
	value, ok := values[key].(bool)
	if !ok {
		t.Fatalf("%s = %#v, want bool", key, values[key])
	}
	return value
}

func evolveCLITestGeneration(
	t *testing.T,
	values map[string]any,
) int64 {
	t.Helper()
	const key = "generation"
	number, ok := values[key].(json.Number)
	if !ok {
		t.Fatalf("%s = %#v, want JSON number", key, values[key])
	}
	value, err := number.Int64()
	if err != nil {
		t.Fatalf("%s = %q, want integer: %v", key, number.String(), err)
	}
	return value
}

func evolveCLITestStrings(
	t *testing.T,
	values map[string]any,
	key string,
) []string {
	t.Helper()
	raw, ok := values[key].([]any)
	if !ok {
		t.Fatalf("%s = %#v, want string array", key, values[key])
	}
	result := make([]string, len(raw))
	for i, value := range raw {
		text, ok := value.(string)
		if !ok {
			t.Fatalf("%s[%d] = %#v, want string", key, i, value)
		}
		result[i] = text
	}
	return result
}

func evolveCLITestPrepareVersionViaCLI(
	t *testing.T,
	fixture *evolveCLITestFixture,
	proposer evolution.Proposer,
	variant string,
) string {
	t.Helper()
	deps := fixture.evolveDeps(proposer)
	configDir := fixture.env.configDir
	draftPath := evolveCLITestWriteJSON(
		t,
		fixture,
		"approval-draft.json",
		fixture.proposalDraft(),
	)
	proposal := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"propose",
		"--file", draftPath,
		"--config-dir", configDir,
	)
	proposalData := evoTestAssertSuccess(t, proposal, "evolve.propose", 0)
	candidateID := evolveCLITestString(t, proposalData, "candidate_id")
	if got := evolveCLITestString(t, proposalData, "parent_version_id"); got == "base" {
		t.Fatalf("%s proposal parent = base, want seeded active parent", variant)
	}

	store := evolution.NewFileVersionStore(fixture.env.dataDir)
	candidate, err := store.LoadCandidate(
		context.Background(),
		experience.HashProjectID(evolveCLITestProjectID),
		candidateID,
	)
	if err != nil {
		t.Fatalf("load candidate %q: %v", candidateID, err)
	}
	candidateBytes, err := json.Marshal(candidate)
	if err != nil {
		t.Fatalf("marshal candidate: %v", err)
	}
	if _, err := evolution.DecodeFinalizedCandidate(candidateBytes); err != nil {
		t.Fatalf("strict finalized candidate: %v", err)
	}
	candidatePath := evoTestFile(
		t,
		fixture.env,
		"approval-candidate.json",
		string(candidateBytes),
	)
	validation := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"validate",
		"--file", candidatePath,
		"--config-dir", configDir,
	)
	evoTestAssertSuccess(t, validation, "evolve.validate", 0)

	promotion := evolveCLITestRunnerReport(
		t,
		fixture,
		candidate,
		evolution.ReportPromotion,
		"",
	)
	promotionPath := evolveCLITestWriteJSON(
		t,
		fixture,
		"approval-promotion.json",
		promotion,
	)
	imported := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"import-report",
		"--file", promotionPath,
		"--config-dir", configDir,
	)
	importData := evoTestAssertSuccess(t, imported, "evolve.import-report", 0)
	rawSHA := evolveCLITestString(t, importData, "raw_sha256")
	if rawSHA != promotion.ContentSHA256 {
		t.Fatalf("raw sha = %q, want %q", rawSHA, promotion.ContentSHA256)
	}
	gate := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"gate",
		"--raw-report", rawSHA,
		"--config-dir", configDir,
	)
	gateData := evoTestAssertSuccess(t, gate, "evolve.gate", 0)
	versionID := evolveCLITestString(t, gateData, "version_id")
	if got := evolveCLITestString(t, gateData, "decision"); got != "promote" {
		t.Fatalf("%s gate decision = %q, want promote", variant, got)
	}

	final := evolveCLITestRunnerReport(
		t,
		fixture,
		candidate,
		evolution.ReportFinal,
		versionID,
	)
	finalPath := evolveCLITestWriteJSON(
		t,
		fixture,
		"approval-final.json",
		final,
	)
	confirmed := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"confirm-final",
		"--file", finalPath,
		"--expected-version", versionID,
		"--config-dir", configDir,
	)
	confirmData := evoTestAssertSuccess(
		t,
		confirmed,
		"evolve.confirm-final",
		0,
	)
	if got := evolveCLITestString(t, confirmData, "decision"); got != "promote" {
		t.Fatalf("%s final decision = %q, want promote", variant, got)
	}
	return versionID
}

func TestEvolveCLI_StableJSONAndExitCodes(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	deps := fixture.env.deps()
	evoTestWriteFile(
		t,
		filepath.Join(fixture.env.configDir, "models.yaml"),
		`models:
  - name: openai
    type: ollama
    base_url: "http://127.0.0.1:1/v1"
    model_name: "stable-status-model"
`,
	)
	corruptRawSHA := strings.Repeat("a", 64)
	corruptPath := filepath.Join(
		fixture.env.dataDir,
		"controlled-evolution",
		"projects",
		experience.HashProjectID(evolveCLITestProjectID),
		"raw-reports",
		corruptRawSHA+".json",
	)
	invalidCandidate := evoTestFile(t, fixture.env, "invalid-candidate.json", "{}")
	missingConfig := filepath.Join(fixture.env.base, "missing-config")

	cases := []struct {
		name        string
		args        []string
		prepare     func(*testing.T)
		exit        int
		command     string
		success     bool
		failureCode string
		failureMsg  string
	}{
		{
			name: "success",
			args: []string{
				"evolve", "status",
				"--config-dir", fixture.env.configDir,
			},
			exit:    0,
			command: "evolve.status",
			success: true,
		},
		{
			name:        "missing subcommand",
			args:        []string{"evolve"},
			exit:        2,
			command:     "evolve",
			failureCode: "invalid_arguments",
			failureMsg:  "invalid command arguments",
		},
		{
			name:        "unknown subcommand",
			args:        []string{"evolve", "not-a-command"},
			exit:        2,
			command:     "evolve",
			failureCode: "invalid_arguments",
			failureMsg:  "invalid command arguments",
		},
		{
			name: "recognized command malformed flags",
			args: []string{
				"evolve", "status",
				"--config-dir", fixture.env.configDir,
				"--not-a-flag", "value",
			},
			exit:        2,
			command:     "evolve.status",
			failureCode: "invalid_arguments",
			failureMsg:  "invalid command arguments",
		},
		{
			name: "invalid config",
			args: []string{
				"evolve", "status",
				"--config-dir", missingConfig,
			},
			exit:        2,
			command:     "evolve.status",
			failureCode: "invalid_config",
			failureMsg:  "configuration rejected",
		},
		{
			name: "corrupt store",
			prepare: func(t *testing.T) {
				evoTestWriteFile(t, corruptPath, "{not valid json")
			},
			args: []string{
				"evolve", "gate",
				"--raw-report", corruptRawSHA,
				"--config-dir", fixture.env.configDir,
			},
			exit:        3,
			command:     "evolve.gate",
			failureCode: "corrupt_store",
			failureMsg:  "store corrupt",
		},
		{
			name: "invalid candidate",
			args: []string{
				"evolve", "validate",
				"--file", invalidCandidate,
				"--config-dir", fixture.env.configDir,
			},
			exit:        4,
			command:     "evolve.validate",
			failureCode: "invalid_candidate",
			failureMsg:  "invalid candidate",
		},
	}

	seenExits := make(map[int]bool)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.prepare != nil {
				tc.prepare(t)
			}
			result := evolveCLITestRunTopLevel(
				t,
				deps,
				"",
				tc.args...,
			)
			if result.stderr != "" {
				t.Fatalf("stderr = %q, want empty", result.stderr)
			}
			if tc.success {
				evoTestAssertSuccess(t, result, tc.command, tc.exit)
			} else {
				evoTestAssertFailure(
					t,
					result,
					tc.command,
					tc.failureCode,
					tc.failureMsg,
					tc.exit,
				)
			}
			seenExits[result.exit] = true
		})
	}
	for _, exit := range []int{0, 2, 3, 4} {
		if !seenExits[exit] {
			t.Fatalf("exit codes = %v, missing %d", seenExits, exit)
		}
	}
}

func TestEvolveCLI_PublishRequiresExplicitApproval(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	baselineID, baselineManifest := evolveCLITestSeedPublishedVersion(
		t,
		fixture,
		"approval-baseline",
	)
	if baselineManifest.Generation != 1 ||
		baselineManifest.ActiveVersionID != baselineID ||
		baselineManifest.PreviousGoodVersionID != "" {
		t.Fatalf("baseline manifest = %#v", baselineManifest)
	}

	proposer := evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       "approval-candidate",
	}
	publishableID := evolveCLITestPrepareVersionViaCLI(
		t,
		fixture,
		proposer,
		"approval-candidate",
	)
	deps := fixture.evolveDeps(proposer)
	store := evolution.NewFileVersionStore(fixture.env.dataDir)
	projectHash := experience.HashProjectID(evolveCLITestProjectID)
	beforePublish, err := store.Active(context.Background(), projectHash)
	if err != nil {
		t.Fatalf("read active before publish: %v", err)
	}
	if beforePublish.Generation != 1 ||
		beforePublish.ActiveVersionID != baselineID {
		t.Fatalf("active before publish = %#v", beforePublish)
	}

	assertActiveUnchanged := func(t *testing.T, want evolution.ActiveManifest) {
		t.Helper()
		got, activeErr := store.Active(context.Background(), projectHash)
		if activeErr != nil {
			t.Fatalf("read active: %v", activeErr)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("active state changed:\ngot  %#v\nwant %#v", got, want)
		}
	}

	t.Run("publish omitted approval", func(t *testing.T) {
		result := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"publish",
			"--version", publishableID,
			"--expected-parent", baselineID,
			"--config-dir", fixture.env.configDir,
		)
		evoTestAssertFailure(
			t,
			result,
			"evolve.publish",
			"invalid_candidate",
			"invalid candidate",
			4,
		)
		assertActiveUnchanged(t, beforePublish)
	})

	t.Run("publish mismatched approval", func(t *testing.T) {
		result := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"publish",
			"--version", publishableID,
			"--expected-parent", baselineID,
			"--approve", baselineID,
			"--config-dir", fixture.env.configDir,
		)
		evoTestAssertFailure(
			t,
			result,
			"evolve.publish",
			"invalid_candidate",
			"invalid candidate",
			4,
		)
		assertActiveUnchanged(t, beforePublish)
	})

	published := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"publish",
		"--version", publishableID,
		"--expected-parent", baselineID,
		"--approve", publishableID,
		"--config-dir", fixture.env.configDir,
	)
	publishedData := evoTestAssertSuccess(t, published, "evolve.publish", 0)
	if got := evolveCLITestGeneration(t, publishedData); got != 2 {
		t.Fatalf("publish generation = %d, want 2", got)
	}
	if got := evolveCLITestString(t, publishedData, "active_version_id"); got != publishableID {
		t.Fatalf("publish active = %q, want %q", got, publishableID)
	}
	if got := evolveCLITestString(t, publishedData, "previous_good_version_id"); got != baselineID {
		t.Fatalf("publish previous = %q, want %q", got, baselineID)
	}
	activeV2, err := store.Active(context.Background(), projectHash)
	if err != nil {
		t.Fatalf("read active after publish: %v", err)
	}

	t.Run("rollback omitted approval", func(t *testing.T) {
		result := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"rollback",
			"--expected-active", publishableID,
			"--config-dir", fixture.env.configDir,
		)
		evoTestAssertFailure(
			t,
			result,
			"evolve.rollback",
			"invalid_candidate",
			"invalid candidate",
			4,
		)
		assertActiveUnchanged(t, activeV2)
	})

	t.Run("rollback mismatched approval", func(t *testing.T) {
		wrongApproval := "ver_" + strings.Repeat("0", 64)
		result := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"rollback",
			"--expected-active", publishableID,
			"--approve", wrongApproval,
			"--config-dir", fixture.env.configDir,
		)
		evoTestAssertFailure(
			t,
			result,
			"evolve.rollback",
			"invalid_candidate",
			"invalid candidate",
			4,
		)
		assertActiveUnchanged(t, activeV2)
	})

	t.Run("rollback stale expected active", func(t *testing.T) {
		result := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"rollback",
			"--expected-active", baselineID,
			"--approve", publishableID,
			"--config-dir", fixture.env.configDir,
		)
		evoTestAssertFailure(
			t,
			result,
			"evolve.rollback",
			"cas_conflict",
			"cas conflict",
			3,
		)
		assertActiveUnchanged(t, activeV2)
	})

	rolledBack := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"rollback",
		"--expected-active", publishableID,
		"--approve", baselineID,
		"--config-dir", fixture.env.configDir,
	)
	rollbackData := evoTestAssertSuccess(t, rolledBack, "evolve.rollback", 0)
	if got := evolveCLITestGeneration(t, rollbackData); got != 3 {
		t.Fatalf("rollback generation = %d, want 3", got)
	}
	if got := evolveCLITestString(t, rollbackData, "active_version_id"); got != baselineID {
		t.Fatalf("rollback active = %q, want %q", got, baselineID)
	}
	if got := evolveCLITestString(t, rollbackData, "previous_good_version_id"); got != "" {
		t.Fatalf("rollback previous = %q, want empty", got)
	}
	finalActive, err := store.Active(context.Background(), projectHash)
	if err != nil {
		t.Fatalf("read active after rollback: %v", err)
	}
	if finalActive.Generation != 3 ||
		finalActive.ActiveVersionID != baselineID ||
		finalActive.PreviousGoodVersionID != "" {
		t.Fatalf("active after rollback = %#v", finalActive)
	}
}

func TestEvolveCLI_RedactsSensitiveErrors(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	const (
		secretSentinel   = "EVOLVE_CLI_SENSITIVE_SECRET_5f8a3d"
		reportSentinel   = "EVOLVE_CLI_REPORT_SENTINEL_4c7e"
		artifactSentinel = "EVOLVE_CLI_ARTIFACT_SENTINEL_9b2d"
		rawErrorSentinel = "EVOLVE_CLI_UNDERLYING_RAW_ERROR_TEXT"
	)
	absolutePath := filepath.Join(
		fixture.env.base,
		"private",
		"report-artifact-"+secretSentinel+".json",
	)
	injected := fmt.Errorf(
		"%w: secret=%s path=%s report=%s artifact=%s raw=%s",
		evolution.ErrIO,
		secretSentinel,
		absolutePath,
		reportSentinel,
		artifactSentinel,
		rawErrorSentinel,
	)
	forbidden := []string{
		secretSentinel,
		absolutePath,
		reportSentinel,
		artifactSentinel,
		rawErrorSentinel,
		injected.Error(),
	}

	t.Run("store error", func(t *testing.T) {
		deps := evolveCLIDeps{
			WorkspaceDir: fixture.env.workspace,
			Now:          func() time.Time { return fixture.env.now },
			Store: evolveCLITestFailingStore{
				activeErr: injected,
			},
			ServiceDependencies: evolution.ServiceDependencies{
				BaseAssets: evolveCLITestBaseSource{snapshot: fixture.base},
			},
		}
		result := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"status",
			"--config-dir", fixture.env.configDir,
		)
		evoTestAssertFailure(
			t,
			result,
			"evolve.status",
			"io_error",
			"store io failed",
			3,
		)
		evoTestAssertNoLeak(t, result, forbidden...)
	})

	t.Run("proposer error", func(t *testing.T) {
		deps := fixture.evolveDeps(evolveCLITestProposer{
			model:         "test-model",
			promptVersion: "prompt-v1",
			variant:       "redaction",
			err:           injected,
		})
		draftPath := evolveCLITestWriteJSON(
			t,
			fixture,
			"redaction-draft.json",
			fixture.proposalDraft(),
		)
		result := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"propose",
			"--file", draftPath,
			"--config-dir", fixture.env.configDir,
		)
		evoTestAssertFailure(
			t,
			result,
			"evolve.propose",
			"io_error",
			"store io failed",
			3,
		)
		evoTestAssertNoLeak(t, result, forbidden...)
	})
}

func TestEvolveCLI_NoWebWriteSurface(t *testing.T) {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(
		filepath.Join(filepath.Dir(currentFile), "..", ".."),
	)
	webRoot := filepath.Join(repoRoot, "web")
	if info, err := os.Stat(webRoot); err != nil || !info.IsDir() {
		t.Fatalf("web source root unavailable: info=%v err=%v", info, err)
	}

	forbiddenWebSurface := []string{"evolve", "evolution"}
	inspectedWebSources := 0
	err := filepath.WalkDir(
		webRoot,
		func(path string, entry iofs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				switch entry.Name() {
				case "node_modules", "dist", ".git":
					if path != webRoot {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if strings.HasSuffix(entry.Name(), "_test.go") ||
				strings.Contains(entry.Name(), ".test.") {
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".go", ".ts", ".tsx", ".js", ".jsx":
			default:
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			inspectedWebSources++
			lower := strings.ToLower(string(data))
			relative, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				relative = path
			}
			for _, token := range forbiddenWebSurface {
				if strings.Contains(lower, token) {
					return fmt.Errorf(
						"web source %s contains forbidden %q surface",
						filepath.ToSlash(relative),
						token,
					)
				}
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("inspect web source: %v", err)
	}
	if inspectedWebSources == 0 {
		t.Fatal("inspected zero web source files")
	}

	cliRoot := filepath.Join(repoRoot, "cmd", "evolutionctl")
	mainSourceBytes, err := os.ReadFile(filepath.Join(cliRoot, "main.go"))
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if !strings.Contains(string(mainSourceBytes), "runEvolveCLI(") {
		t.Fatal("CLI dispatch surface does not route evolve through runEvolveCLI")
	}
	forbiddenCLIWebTokens := []string{
		"net/http",
		"handlefunc",
		"http.handler",
		"http.request",
		"http.responsewriter",
		"zoomclient/web",
	}
	inspectedCLISources := 0
	err = filepath.WalkDir(
		cliRoot,
		func(path string, entry iofs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() ||
				strings.HasSuffix(entry.Name(), "_test.go") ||
				filepath.Ext(entry.Name()) != ".go" {
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			inspectedCLISources++
			lower := strings.ToLower(string(data))
			for _, token := range forbiddenCLIWebTokens {
				if strings.Contains(lower, token) {
					return fmt.Errorf(
						"CLI source %s contains forbidden web surface %q",
						filepath.Base(path),
						token,
					)
				}
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("inspect CLI source: %v", err)
	}
	if inspectedCLISources == 0 {
		t.Fatal("inspected zero CLI source files")
	}
}

func TestEvolveCLI_RoundTripCandidateReportPublishRollback(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	ctx := context.Background()
	firstID, firstManifest := evolveCLITestSeedPublishedVersion(
		t,
		fixture,
		"roundtrip-seed-one",
	)
	if firstManifest.Generation != 1 ||
		firstManifest.ActiveVersionID != firstID ||
		firstManifest.PreviousGoodVersionID != "" {
		t.Fatalf("first seed manifest = %#v", firstManifest)
	}
	secondID, secondManifest := evolveCLITestSeedPublishedVersion(
		t,
		fixture,
		"roundtrip-seed-two",
	)
	if secondManifest.Generation != 2 ||
		secondManifest.ActiveVersionID != secondID ||
		secondManifest.PreviousGoodVersionID != firstID {
		t.Fatalf("second seed manifest = %#v", secondManifest)
	}

	proposer := evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       "roundtrip-candidate",
	}
	deps := fixture.evolveDeps(proposer)
	configDir := fixture.env.configDir
	store := evolution.NewFileVersionStore(fixture.env.dataDir)
	projectHash := experience.HashProjectID(evolveCLITestProjectID)
	var (
		commands []string
		exits    []int
		outputs  []string
	)
	recordSuccess := func(
		t *testing.T,
		result evoTestRunResult,
		wantCommand string,
	) map[string]any {
		t.Helper()
		data := evoTestAssertSuccess(t, result, wantCommand, 0)
		commands = append(commands, wantCommand)
		exits = append(exits, result.exit)
		outputs = append(outputs, result.stdout)
		return data
	}

	draftPath := evolveCLITestWriteJSON(
		t,
		fixture,
		"roundtrip-draft.json",
		fixture.proposalDraft(),
	)
	proposalData := recordSuccess(
		t,
		evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"propose",
			"--file", draftPath,
			"--config-dir", configDir,
		),
		"evolve.propose",
	)
	evoTestAssertKeys(
		t,
		proposalData,
		"candidate_id",
		"content_sha256",
		"parent_version_id",
	)
	candidateID := evolveCLITestString(t, proposalData, "candidate_id")
	candidateSHA := evolveCLITestString(t, proposalData, "content_sha256")
	if parent := evolveCLITestString(t, proposalData, "parent_version_id"); parent != secondID {
		t.Fatalf("proposal parent = %q, want %q", parent, secondID)
	}
	candidate, err := store.LoadCandidate(ctx, projectHash, candidateID)
	if err != nil {
		t.Fatalf("load durable candidate: %v", err)
	}
	if candidate.ContentSHA256 != candidateSHA ||
		candidate.ParentVersionID != secondID ||
		candidate.CandidateFingerprint.Base != fixture.base.Fingerprint ||
		candidate.CandidateFingerprint.DevDatasetSHA256 != fixture.dev.Ref.SHA256 ||
		!reflect.DeepEqual(candidate.EvidenceIDs, []string{fixture.evidenceID}) {
		t.Fatalf("stored candidate = %#v", candidate)
	}
	candidateBytes, err := json.Marshal(candidate)
	if err != nil {
		t.Fatalf("marshal candidate: %v", err)
	}
	if _, decodeErr := evolution.DecodeFinalizedCandidate(candidateBytes); decodeErr != nil {
		t.Fatalf("candidate is not strict finalized JSON: %v", decodeErr)
	}
	candidatePath := evoTestFile(
		t,
		fixture.env,
		"roundtrip-candidate.json",
		string(candidateBytes),
	)

	validationData := recordSuccess(
		t,
		evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"validate",
			"--file", candidatePath,
			"--config-dir", configDir,
		),
		"evolve.validate",
	)
	evoTestAssertKeys(
		t,
		validationData,
		"valid",
		"candidate_id",
		"content_sha256",
	)
	if !evolveCLITestBool(t, validationData, "valid") ||
		evolveCLITestString(t, validationData, "candidate_id") != candidateID ||
		evolveCLITestString(t, validationData, "content_sha256") != candidateSHA {
		t.Fatalf("validation projection = %#v", validationData)
	}

	promotion := evolveCLITestRunnerReport(
		t,
		fixture,
		candidate,
		evolution.ReportPromotion,
		"",
	)
	promotionPath := evolveCLITestWriteJSON(
		t,
		fixture,
		"roundtrip-promotion.json",
		promotion,
	)
	importData := recordSuccess(
		t,
		evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"import-report",
			"--file", promotionPath,
			"--config-dir", configDir,
		),
		"evolve.import-report",
	)
	evoTestAssertKeys(t, importData, "raw_sha256")
	rawSHA := evolveCLITestString(t, importData, "raw_sha256")
	if rawSHA != promotion.ContentSHA256 {
		t.Fatalf("import raw sha = %q, want %q", rawSHA, promotion.ContentSHA256)
	}
	storedRaw, err := store.LoadRawReport(ctx, projectHash, rawSHA)
	if err != nil {
		t.Fatalf("load durable raw report: %v", err)
	}
	if !reflect.DeepEqual(storedRaw, promotion) {
		t.Fatalf("stored raw report differs from fixture:\ngot  %#v\nwant %#v", storedRaw, promotion)
	}

	gateData := recordSuccess(
		t,
		evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"gate",
			"--raw-report", rawSHA,
			"--config-dir", configDir,
		),
		"evolve.gate",
	)
	evoTestAssertKeys(
		t,
		gateData,
		"report_id",
		"decision",
		"reason_codes",
		"version_id",
	)
	if evolveCLITestString(t, gateData, "decision") != "promote" ||
		!reflect.DeepEqual(evolveCLITestStrings(t, gateData, "reason_codes"), []string{"ok"}) {
		t.Fatalf("gate projection = %#v", gateData)
	}
	versionID := evolveCLITestString(t, gateData, "version_id")
	if !strings.HasPrefix(versionID, "ver_") || len(versionID) != 68 {
		t.Fatalf("gate version id = %q", versionID)
	}
	version, err := store.LoadVersion(ctx, projectHash, versionID)
	if err != nil {
		t.Fatalf("load durable version: %v", err)
	}
	if version.ID != versionID ||
		version.CandidateID != candidateID ||
		version.CandidateSHA256 != candidateSHA ||
		version.ParentVersionID != secondID ||
		version.PolicySHA256 != evolveCLITestPolicySHA ||
		!reflect.DeepEqual(
			version.CandidateFingerprint,
			candidate.CandidateFingerprint,
		) {
		t.Fatalf("durable version = %#v", version)
	}

	final := evolveCLITestRunnerReport(
		t,
		fixture,
		candidate,
		evolution.ReportFinal,
		versionID,
	)
	finalPath := evolveCLITestWriteJSON(
		t,
		fixture,
		"roundtrip-final.json",
		final,
	)
	confirmData := recordSuccess(
		t,
		evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"confirm-final",
			"--file", finalPath,
			"--expected-version", versionID,
			"--config-dir", configDir,
		),
		"evolve.confirm-final",
	)
	evoTestAssertKeys(t, confirmData, "report_id", "decision", "reason_codes")
	if evolveCLITestString(t, confirmData, "decision") != "promote" ||
		!reflect.DeepEqual(evolveCLITestStrings(t, confirmData, "reason_codes"), []string{"ok"}) {
		t.Fatalf("confirm-final projection = %#v", confirmData)
	}
	finalReportID := evolveCLITestString(t, confirmData, "report_id")
	finalReports, err := store.FindReports(ctx, projectHash, evolution.ReportFilter{
		Kind:            evolution.ReportFinal,
		CandidateID:     candidateID,
		TargetVersionID: versionID,
	})
	if err != nil {
		t.Fatalf("find durable final report: %v", err)
	}
	if len(finalReports) != 1 ||
		finalReports[0].ID != finalReportID ||
		finalReports[0].Raw.Kind != evolution.ReportFinal ||
		finalReports[0].Raw.Dataset.Role != evolution.DatasetFinal ||
		finalReports[0].Raw.TargetVersionID != versionID ||
		finalReports[0].Raw.CandidateFingerprint != candidate.CandidateFingerprint {
		t.Fatalf("durable final reports = %#v", finalReports)
	}

	publishData := recordSuccess(
		t,
		evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"publish",
			"--version", versionID,
			"--expected-parent", secondID,
			"--approve", versionID,
			"--config-dir", configDir,
		),
		"evolve.publish",
	)
	evoTestAssertKeys(
		t,
		publishData,
		"generation",
		"active_version_id",
		"previous_good_version_id",
	)
	if evolveCLITestGeneration(t, publishData) != 3 ||
		evolveCLITestString(t, publishData, "active_version_id") != versionID ||
		evolveCLITestString(t, publishData, "previous_good_version_id") != secondID {
		t.Fatalf("publish projection = %#v", publishData)
	}
	activeAfterPublish, err := store.Active(ctx, projectHash)
	if err != nil {
		t.Fatalf("read durable active after publish: %v", err)
	}
	if activeAfterPublish.Generation != 3 ||
		activeAfterPublish.ActiveVersionID != versionID ||
		activeAfterPublish.PreviousGoodVersionID != secondID {
		t.Fatalf("active after publish = %#v", activeAfterPublish)
	}

	rollbackData := recordSuccess(
		t,
		evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"rollback",
			"--expected-active", versionID,
			"--approve", secondID,
			"--config-dir", configDir,
		),
		"evolve.rollback",
	)
	evoTestAssertKeys(
		t,
		rollbackData,
		"generation",
		"active_version_id",
		"previous_good_version_id",
	)
	if evolveCLITestGeneration(t, rollbackData) != 4 ||
		evolveCLITestString(t, rollbackData, "active_version_id") != secondID ||
		evolveCLITestString(t, rollbackData, "previous_good_version_id") != firstID {
		t.Fatalf("rollback projection = %#v", rollbackData)
	}
	activeAfterRollback, err := store.Active(ctx, projectHash)
	if err != nil {
		t.Fatalf("read durable active after rollback: %v", err)
	}
	if activeAfterRollback.Generation != 4 ||
		activeAfterRollback.ActiveVersionID != secondID ||
		activeAfterRollback.PreviousGoodVersionID != firstID {
		t.Fatalf("active after rollback = %#v", activeAfterRollback)
	}

	statusData := recordSuccess(
		t,
		evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"status",
			"--config-dir", configDir,
		),
		"evolve.status",
	)
	evoTestAssertKeys(
		t,
		statusData,
		"effective",
		"kill_switch",
		"active_version_id",
		"previous_good_version_id",
		"generation",
		"stale",
		"reason_codes",
		"corrupt",
		"lock_busy",
	)
	effective, ok := statusData["effective"].(map[string]any)
	if !ok {
		t.Fatalf("status effective = %#v", statusData["effective"])
	}
	evoTestAssertKeys(t, effective, "mode", "reason_code")
	if evolveCLITestString(t, effective, "mode") != "evaluate" ||
		evolveCLITestString(t, effective, "reason_code") != "ok" ||
		evolveCLITestBool(t, statusData, "kill_switch") ||
		evolveCLITestString(t, statusData, "active_version_id") != secondID ||
		evolveCLITestString(t, statusData, "previous_good_version_id") != firstID ||
		evolveCLITestGeneration(t, statusData) != 4 ||
		evolveCLITestBool(t, statusData, "stale") ||
		len(evolveCLITestStrings(t, statusData, "reason_codes")) != 0 ||
		evolveCLITestBool(t, statusData, "corrupt") ||
		evolveCLITestBool(t, statusData, "lock_busy") {
		t.Fatalf("status projection = %#v", statusData)
	}

	wantCommands := []string{
		"evolve.propose",
		"evolve.validate",
		"evolve.import-report",
		"evolve.gate",
		"evolve.confirm-final",
		"evolve.publish",
		"evolve.rollback",
		"evolve.status",
	}
	wantExits := []int{0, 0, 0, 0, 0, 0, 0, 0}
	if !reflect.DeepEqual(commands, wantCommands) {
		t.Fatalf("command order = %v, want %v", commands, wantCommands)
	}
	if !reflect.DeepEqual(exits, wantExits) {
		t.Fatalf("exit codes = %v, want %v", exits, wantExits)
	}
	combined := strings.Join(outputs, "")
	for _, forbidden := range []string{
		fixture.env.base,
		"Apply verified roundtrip-candidate guidance.",
		"Check results carefully for roundtrip-candidate.",
	} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("roundtrip output leaked %q", forbidden)
		}
	}
}

func TestEvolveCLI_ProductionProposeAssembly(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	skillRoot := filepath.Join(t.TempDir(), "skills")
	evoTestWriteFile(
		t,
		filepath.Join(skillRoot, "propose-skill", "SKILL.md"),
		`---
name: propose-skill
description: Production propose assembly test skill.
---
# Instructions
Verify deterministic proposals.
`,
	)
	evolveCLITestWriteDevManifest(t, fixture.env)
	memoryDir, tasksDir, compactDir := evolveCLITestWriteRuntimeConfig(
		t,
		fixture,
		skillRoot,
	)

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(
		writer http.ResponseWriter,
		request *http.Request,
	) {
		requests.Add(1)
		if request.URL.Path != "/chat/completions" {
			http.NotFound(writer, request)
			return
		}
		var chatRequest clients.OpenAIChatRequest
		if err := json.NewDecoder(request.Body).Decode(&chatRequest); err != nil {
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		if len(chatRequest.Messages) != 2 {
			http.Error(writer, "invalid message count", http.StatusBadRequest)
			return
		}
		content, ok := chatRequest.Messages[1].Content.(string)
		if !ok || chatRequest.Messages[1].Role != "user" {
			http.Error(writer, "invalid proposal message", http.StatusBadRequest)
			return
		}
		var proposalRequest evolution.ProposalRequest
		if err := json.Unmarshal([]byte(content), &proposalRequest); err != nil {
			http.Error(writer, "invalid proposal request", http.StatusBadRequest)
			return
		}
		candidateJSON, err := evolveCLITestRawCandidateJSON(proposalRequest)
		if err != nil {
			http.Error(writer, "candidate fixture", http.StatusInternalServerError)
			return
		}
		response := clients.OpenAIChatResponse{
			ID:      "chatcmpl-evolve-cli-test",
			Model:   chatRequest.Model,
			Created: fixture.env.now.Unix(),
			Choices: []clients.OpenAIChoice{{
				Index:        0,
				FinishReason: "stop",
				Message: clients.OpenAIMessage{
					Role:    "assistant",
					Content: string(candidateJSON),
				},
			}},
		}
		writer.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(writer).Encode(response); err != nil {
			http.Error(writer, "response encode", http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	evoTestWriteFile(
		t,
		filepath.Join(fixture.env.configDir, "models.yaml"),
		fmt.Sprintf(`models:
  - name: openai
    type: openai
    base_url: %s
    api_key: "production-propose-test-key"
    model_name: "runtime-propose-model"
`, strconv.Quote(server.URL)),
	)

	experienceService, err := experience.NewService(
		evolveCLITestExperienceConfig(fixture.env.dataDir),
		experience.Dependencies{
			WorkspaceDir: fixture.env.workspace,
			Clock:        fixture.clock,
		},
	)
	if err != nil {
		t.Fatalf("experience.NewService: %v", err)
	}
	store := evolution.NewFileVersionStore(fixture.env.dataDir)
	deps := evolveCLIDeps{
		WorkspaceDir: fixture.env.workspace,
		Store:        store,
		Experience:   experienceService,
		Clock:        fixture.clock,
	}
	draftPath := evolveCLITestWriteJSON(
		t,
		fixture,
		"production-propose-draft.json",
		fixture.proposalDraft(),
	)
	flags, ok := parseEvolveCLIFlags("propose", []string{
		"--file", draftPath,
		"--config-dir", fixture.env.configDir,
	})
	if !ok {
		t.Fatal("parseEvolveCLIFlags(propose) failed")
	}

	session, fail := setupEvolveCLISession(
		"propose",
		fixture.env.configDir,
		deps,
	)
	if fail != nil {
		t.Fatalf("setupEvolveCLISession(propose) = %#v", *fail)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("runtime assembly made %d model requests, want 0", got)
	}
	result := runEvolvePropose(session, flags, strings.NewReader(""))
	if result.failure != nil {
		t.Fatalf("runEvolvePropose() failure = %#v", *result.failure)
	}
	proposal, ok := result.data.(evolveProposeData)
	if !ok {
		t.Fatalf("runEvolvePropose() data = %#v", result.data)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("proposal made %d model requests, want 1", got)
	}

	candidate, err := store.LoadCandidate(
		context.Background(),
		experience.HashProjectID(evolveCLITestProjectID),
		proposal.CandidateID,
	)
	if err != nil {
		t.Fatalf("LoadCandidate: %v", err)
	}
	if candidate.ProposerModel != "runtime-propose-model" ||
		candidate.ProposerPromptVersion != "l2-proposer-v1" {
		t.Fatalf(
			"proposer identity = (%q, %q)",
			candidate.ProposerModel,
			candidate.ProposerPromptVersion,
		)
	}
	fingerprint := candidate.CandidateFingerprint.Base
	if fingerprint.BasePromptSHA256 == "" ||
		fingerprint.BaseSkillsSHA256 == "" ||
		fingerprint.ToolSchemaSHA256 == "" ||
		fingerprint.PermissionPolicySHA256 == "" ||
		fingerprint.ModelIdentitySHA256 == "" ||
		fingerprint.RuntimeSchemaSHA256 == "" ||
		candidate.CandidateFingerprint.DevDatasetSHA256 == "" {
		t.Fatalf("candidate fingerprints = %#v", candidate.CandidateFingerprint)
	}
	if candidate.ParentVersionID != "base" ||
		!candidate.CreatedAt.Equal(fixture.env.now) {
		t.Fatalf(
			"candidate parent/time = (%q, %s)",
			candidate.ParentVersionID,
			candidate.CreatedAt,
		)
	}
	for _, path := range []string{memoryDir, tasksDir, compactDir} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("runtime assembly created %q: %v", path, err)
		}
	}
}

func TestEvolveCLI_NonEvaluateModesDoNotLoadRuntimeAssets(t *testing.T) {
	cases := []struct {
		name           string
		evolutionMode  string
		experienceMode string
		statusReason   string
		failureCode    string
		failureMessage string
	}{
		{
			name:           "disabled",
			evolutionMode:  "disabled",
			experienceMode: "observe",
			statusReason:   "experience_off",
			failureCode:    "disabled",
			failureMessage: "evolution disabled",
		},
		{
			name:           "promote",
			evolutionMode:  "promote",
			experienceMode: "observe",
			statusReason:   "automatic_promotion_unavailable",
			failureCode:    "automatic_promotion_unavailable",
			failureMessage: "automatic promotion unavailable",
		},
		{
			name:           "unknown",
			evolutionMode:  "unrecognized",
			experienceMode: "observe",
			statusReason:   "invalid_config",
			failureCode:    "invalid_config",
			failureMessage: "configuration rejected",
		},
		{
			name:           "experience off",
			evolutionMode:  "evaluate",
			experienceMode: "off",
			statusReason:   "experience_off",
			failureCode:    "disabled",
			failureMessage: "evolution disabled",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env := evoTestNewEnv(t)
			evolveCLITestWriteModeConfig(
				t,
				env,
				testCase.evolutionMode,
				testCase.experienceMode,
			)
			deps := evolveCLIDeps{
				WorkspaceDir: env.workspace,
				Now:          func() time.Time { return env.now },
			}

			status := evolveCLITestRunEvolve(
				t,
				deps,
				"",
				"evolve",
				"status",
				"--config-dir",
				env.configDir,
			)
			statusData := evoTestAssertSuccess(
				t,
				status,
				"evolve.status",
				0,
			)
			effective, ok := statusData["effective"].(map[string]any)
			if !ok ||
				evolveCLITestString(t, effective, "mode") != "disabled" ||
				evolveCLITestString(t, effective, "reason_code") !=
					testCase.statusReason {
				t.Fatalf("status effective = %#v", effective)
			}

			proposal := evolveCLITestRunEvolve(
				t,
				deps,
				"",
				"evolve",
				"propose",
				"--file",
				filepath.Join(env.base, "not-read.json"),
				"--config-dir",
				env.configDir,
			)
			evoTestAssertFailure(
				t,
				proposal,
				"evolve.propose",
				testCase.failureCode,
				testCase.failureMessage,
				2,
			)

			modelsPath := filepath.Join(env.configDir, "models.yaml")
			if _, err := os.Lstat(modelsPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("models.yaml exists or failed lookup: %v", err)
			}
			controlledPath := filepath.Join(
				env.dataDir,
				"controlled-evolution",
			)
			if _, err := os.Lstat(controlledPath); !errors.Is(
				err,
				os.ErrNotExist,
			) {
				t.Fatalf(
					"controlled-evolution exists or failed lookup: %v",
					err,
				)
			}
		})
	}
}

func TestEvolveCLI_KillSwitchPrecedesExperienceOff(t *testing.T) {
	env := evoTestNewEnv(t)
	evolveCLITestWriteModeConfig(t, env, "evaluate", "off")
	missingWorkspace := filepath.Join(env.base, "workspace-not-resolved")

	t.Run("active kill switch", func(t *testing.T) {
		deps := evolveCLIDeps{
			WorkspaceDir: missingWorkspace,
			ServiceDependencies: evolution.ServiceDependencies{
				KillSwitch: evolveCLITestKillSwitch{active: true},
			},
		}
		status := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"status",
			"--config-dir",
			env.configDir,
		)
		data := evoTestAssertSuccess(t, status, "evolve.status", 0)
		effective, ok := data["effective"].(map[string]any)
		if !ok ||
			evolveCLITestString(t, effective, "mode") != "disabled" ||
			evolveCLITestString(t, effective, "reason_code") != "kill_switch" ||
			!evolveCLITestBool(t, data, "kill_switch") {
			t.Fatalf("status data = %#v", data)
		}
		proposal := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"propose",
			"--file",
			filepath.Join(env.base, "not-read.json"),
			"--config-dir",
			env.configDir,
		)
		evoTestAssertFailure(
			t,
			proposal,
			"evolve.propose",
			"kill_switch",
			"kill switch active",
			2,
		)
	})

	t.Run("inactive kill switch then experience off", func(t *testing.T) {
		deps := evolveCLIDeps{
			WorkspaceDir: missingWorkspace,
			ServiceDependencies: evolution.ServiceDependencies{
				KillSwitch: evolveCLITestKillSwitch{active: false},
			},
		}
		status := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"status",
			"--config-dir",
			env.configDir,
		)
		data := evoTestAssertSuccess(t, status, "evolve.status", 0)
		effective, ok := data["effective"].(map[string]any)
		if !ok ||
			evolveCLITestString(t, effective, "reason_code") !=
				"experience_off" ||
			evolveCLITestBool(t, data, "kill_switch") {
			t.Fatalf("status data = %#v", data)
		}
		proposal := evolveCLITestRunEvolve(
			t,
			deps,
			"",
			"evolve",
			"propose",
			"--file",
			filepath.Join(env.base, "not-read.json"),
			"--config-dir",
			env.configDir,
		)
		evoTestAssertFailure(
			t,
			proposal,
			"evolve.propose",
			"disabled",
			"evolution disabled",
			2,
		)
	})
}

func TestEvolveCLI_ModelSetupFailuresMapToFixedInvalidConfig(t *testing.T) {
	const modelSecret = "EVOLVE_CLI_MODEL_SECRET_SENTINEL"
	cases := []struct {
		name       string
		modelsYAML string
		success    bool
	}{
		{name: "missing"},
		{name: "empty", modelsYAML: ""},
		{
			name: "missing openai preset",
			modelsYAML: `models:
  - name: other
    type: openai
    base_url: "http://127.0.0.1:1"
    api_key: "key"
    model_name: "model"
`,
		},
		{
			name: "empty model name",
			modelsYAML: `models:
  - name: openai
    type: openai
    base_url: "http://127.0.0.1:1"
    api_key: "key"
    model_name: ""
`,
		},
		{
			name: "empty non ollama api key",
			modelsYAML: fmt.Sprintf(`models:
  - name: openai
    type: openai
    base_url: "http://127.0.0.1:1/%s"
    api_key: ""
    model_name: "model"
`, modelSecret),
		},
		{
			name: "ollama without api key",
			modelsYAML: `models:
  - name: openai
    type: OLLAMA
    base_url: "http://127.0.0.1:1"
    model_name: "ollama-model"
`,
			success: true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := evolveCLITestNewFixture(t)
			memoryDir, tasksDir, compactDir := evolveCLITestWriteRuntimeConfig(
				t,
				fixture,
				filepath.Join(t.TempDir(), "missing-skills"),
			)
			if testCase.modelsYAML != "" ||
				testCase.name == "empty" {
				evoTestWriteFile(
					t,
					filepath.Join(fixture.env.configDir, "models.yaml"),
					testCase.modelsYAML,
				)
			}
			experienceService, err := experience.NewService(
				evolveCLITestExperienceConfig(fixture.env.dataDir),
				experience.Dependencies{
					WorkspaceDir: fixture.env.workspace,
					Clock:        fixture.clock,
				},
			)
			if err != nil {
				t.Fatalf("experience.NewService: %v", err)
			}
			deps := evolveCLIDeps{
				WorkspaceDir: fixture.env.workspace,
				Store:        evolution.NewFileVersionStore(fixture.env.dataDir),
				Experience:   experienceService,
				Clock:        fixture.clock,
			}
			result := evolveCLITestRunEvolve(
				t,
				deps,
				"",
				"evolve",
				"status",
				"--config-dir",
				fixture.env.configDir,
			)
			if testCase.success {
				evoTestAssertSuccess(t, result, "evolve.status", 0)
			} else {
				evoTestAssertFailure(
					t,
					result,
					"evolve.status",
					"invalid_config",
					"configuration rejected",
					2,
				)
				evoTestAssertNoLeak(
					t,
					result,
					fixture.env.configDir,
					"models.yaml",
					modelSecret,
				)
			}
			for _, path := range []string{memoryDir, tasksDir, compactDir} {
				if _, err := os.Lstat(path); !errors.Is(
					err,
					os.ErrNotExist,
				) {
					t.Fatalf("runtime setup created %q: %v", path, err)
				}
			}
		})
	}
}

func TestEvolveCLI_InjectedDependenciesBypassRuntimeConfig(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	experienceService, err := experience.NewService(
		evolveCLITestExperienceConfig(fixture.env.dataDir),
		experience.Dependencies{
			WorkspaceDir: fixture.env.workspace,
			Clock:        fixture.clock,
		},
	)
	if err != nil {
		t.Fatalf("experience.NewService: %v", err)
	}
	store := evolution.NewFileVersionStore(fixture.env.dataDir)
	proposer := evolveCLITestProposer{
		model:         "injected-model",
		promptVersion: "l2-proposer-v1",
		variant:       "injected",
	}
	deps := evolveCLIDeps{
		WorkspaceDir: fixture.env.workspace,
		Store:        store,
		Experience:   experienceService,
		Clock:        fixture.clock,
		ServiceDependencies: evolution.ServiceDependencies{
			Proposer:    proposer,
			DevDatasets: evolveCLITestDevSource{snapshot: fixture.dev},
			BaseAssets:  evolveCLITestBaseSource{snapshot: fixture.base},
			KillSwitch:  evolveCLITestKillSwitch{active: false},
		},
	}
	draftPath := evolveCLITestWriteJSON(
		t,
		fixture,
		"injected-propose-draft.json",
		fixture.proposalDraft(),
	)
	result := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"propose",
		"--file",
		draftPath,
		"--config-dir",
		fixture.env.configDir,
	)
	data := evoTestAssertSuccess(t, result, "evolve.propose", 0)
	candidateID := evolveCLITestString(t, data, "candidate_id")
	candidate, err := store.LoadCandidate(
		context.Background(),
		experience.HashProjectID(evolveCLITestProjectID),
		candidateID,
	)
	if err != nil {
		t.Fatalf("LoadCandidate: %v", err)
	}
	if candidate.ProposerModel != "injected-model" ||
		candidate.ProposerPromptVersion != "l2-proposer-v1" ||
		candidate.CandidateFingerprint.Base != fixture.base.Fingerprint {
		t.Fatalf("injected candidate = %#v", candidate)
	}
	_, err = os.Lstat(filepath.Join(fixture.env.configDir, "models.yaml"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("models.yaml lookup = %v, want not exist", err)
	}
}

func TestEvolveCLI_ValidateDoesNotRequireBaseAssets(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	experienceService, err := experience.NewService(
		evolveCLITestExperienceConfig(fixture.env.dataDir),
		experience.Dependencies{
			WorkspaceDir: fixture.env.workspace,
			Clock:        fixture.clock,
		},
	)
	if err != nil {
		t.Fatalf("experience.NewService: %v", err)
	}
	deps := evolveCLIDeps{
		WorkspaceDir: fixture.env.workspace,
		Store:        evolution.NewFileVersionStore(fixture.env.dataDir),
		Experience:   experienceService,
		Clock:        fixture.clock,
		ServiceDependencies: evolution.ServiceDependencies{
			KillSwitch: evolveCLITestKillSwitch{active: false},
		},
	}
	invalidPath := evoTestFile(t, fixture.env, "empty-candidate.json", "{}")
	result := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"validate",
		"--file",
		invalidPath,
		"--config-dir",
		fixture.env.configDir,
	)
	evoTestAssertFailure(
		t,
		result,
		"evolve.validate",
		"invalid_candidate",
		"invalid candidate",
		4,
	)
	_, err = os.Lstat(filepath.Join(fixture.env.configDir, "models.yaml"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("models.yaml lookup = %v, want not exist", err)
	}
}

type evolveCLITestErrorReader struct{}

func (evolveCLITestErrorReader) Read([]byte) (int, error) {
	return 0, errors.New("injected input read error")
}

type evolveCLITestCountingReader struct {
	remaining int64
	consumed  int64
}

func (r *evolveCLITestCountingReader) Read(buffer []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	size := int64(len(buffer))
	if size > r.remaining {
		size = r.remaining
	}
	r.remaining -= size
	r.consumed += size
	return int(size), nil
}

func evolveCLITestNestedJSON(kind string, depth int) []byte {
	switch kind {
	case "object":
		return []byte(
			strings.Repeat(`{"nested":`, depth) +
				"0" +
				strings.Repeat("}", depth),
		)
	case "array":
		return []byte(
			strings.Repeat("[", depth) +
				"0" +
				strings.Repeat("]", depth),
		)
	default:
		panic("unsupported nested JSON kind: " + kind)
	}
}

func evolveCLITestPadJSON(
	t *testing.T,
	data []byte,
	size int,
) []byte {
	t.Helper()
	if len(data) > size {
		t.Fatalf("JSON size = %d, exceeds target %d", len(data), size)
	}
	padded := make([]byte, 0, size)
	padded = append(padded, data...)
	padded = append(padded, bytes.Repeat([]byte{' '}, size-len(data))...)
	return padded
}

func evolveCLITestAddUnknownJSONField(data []byte) []byte {
	trimmed := bytes.TrimSpace(data)
	result := make([]byte, 0, len(trimmed)+len(`,"unknown_field":true}`))
	result = append(result, trimmed[:len(trimmed)-1]...)
	result = append(result, []byte(`,"unknown_field":true}`)...)
	return result
}

func evolveCLITestSchemaValidCommandInput(
	t *testing.T,
	command string,
) (evolveCLIDeps, string, []byte, []string) {
	t.Helper()
	fixture := evolveCLITestNewFixture(t)
	proposer := evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       "schema-valid-" + command,
	}
	deps := fixture.evolveDeps(proposer)
	encode := func(name string, value any) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		return data
	}

	if command == "propose" {
		return deps,
			fixture.env.configDir,
			encode("proposal draft", fixture.proposalDraft()),
			nil
	}

	ctx := context.Background()
	service := evolveCLITestDirectService(t, fixture, proposer)
	candidate, err := service.Propose(ctx, fixture.proposalDraft())
	if err != nil {
		t.Fatalf("Propose for %s input: %v", command, err)
	}

	switch command {
	case "validate":
		return deps,
			fixture.env.configDir,
			encode("candidate", candidate),
			nil
	case "import-report":
		promotion := evolveCLITestRunnerReport(
			t,
			fixture,
			candidate,
			evolution.ReportPromotion,
			"",
		)
		return deps,
			fixture.env.configDir,
			encode("promotion report", promotion),
			nil
	case "confirm-final":
		promotion := evolveCLITestRunnerReport(
			t,
			fixture,
			candidate,
			evolution.ReportPromotion,
			"",
		)
		if _, err := service.ImportReport(ctx, promotion); err != nil {
			t.Fatalf("ImportReport for confirm-final input: %v", err)
		}
		gate, err := service.GateRawReport(ctx, promotion.ContentSHA256)
		if err != nil {
			t.Fatalf("GateRawReport for confirm-final input: %v", err)
		}
		if gate.VersionID == "" {
			t.Fatal("GateRawReport did not create a version for confirm-final input")
		}
		final := evolveCLITestRunnerReport(
			t,
			fixture,
			candidate,
			evolution.ReportFinal,
			gate.VersionID,
		)
		return deps,
			fixture.env.configDir,
			encode("final report", final),
			[]string{"--expected-version", gate.VersionID}
	default:
		t.Fatalf("unsupported L2 command %q", command)
		return evolveCLIDeps{}, "", nil, nil
	}
}

func TestReadEvolveCLIInput_BoundsFileAndStdin(t *testing.T) {
	limits := []struct {
		name     string
		maxBytes int64
	}{
		{name: "candidate", maxBytes: maxCandidateJSONBytes},
		{name: "report", maxBytes: maxRawReportJSONBytes},
	}

	for _, limit := range limits {
		t.Run(limit.name, func(t *testing.T) {
			for _, source := range []string{"file", "stdin"} {
				for _, sizeCase := range []struct {
					name         string
					size         int64
					wantTooLarge bool
				}{
					{name: "exact", size: limit.maxBytes},
					{name: "max plus one", size: limit.maxBytes + 1, wantTooLarge: true},
				} {
					t.Run(source+"/"+sizeCase.name, func(t *testing.T) {
						data := bytes.Repeat([]byte{'x'}, int(sizeCase.size))
						path := "-"
						var stdin io.Reader = bytes.NewReader(data)
						if source == "file" {
							path = filepath.Join(t.TempDir(), "input.json")
							if err := os.WriteFile(path, data, 0o600); err != nil {
								t.Fatalf("write input: %v", err)
							}
							stdin = nil
						}

						got, err := readEvolveCLIInput(
							path,
							stdin,
							limit.maxBytes,
						)
						if sizeCase.wantTooLarge {
							if !errors.Is(err, errEvolveCLIInputTooLarge) {
								t.Fatalf(
									"readEvolveCLIInput() error = %v, want oversized input error",
									err,
								)
							}
							if got != nil {
								t.Fatalf(
									"readEvolveCLIInput() data length = %d, want nil",
									len(got),
								)
							}
							return
						}
						if err != nil {
							t.Fatalf("readEvolveCLIInput() error = %v", err)
						}
						if !bytes.Equal(got, data) {
							t.Fatalf(
								"readEvolveCLIInput() returned %d bytes, want %d",
								len(got),
								len(data),
							)
						}
					})
				}
			}

			t.Run("stdin/does not consume past max plus one", func(t *testing.T) {
				reader := &evolveCLITestCountingReader{
					remaining: limit.maxBytes + 2,
				}
				_, err := readEvolveCLIInput(
					"-",
					reader,
					limit.maxBytes,
				)
				if !errors.Is(err, errEvolveCLIInputTooLarge) {
					t.Fatalf(
						"readEvolveCLIInput() error = %v, want oversized input error",
						err,
					)
				}
				if reader.consumed != limit.maxBytes+1 {
					t.Fatalf(
						"reader consumed %d bytes, want %d",
						reader.consumed,
						limit.maxBytes+1,
					)
				}
				if reader.remaining != 1 {
					t.Fatalf(
						"reader remaining = %d, want 1",
						reader.remaining,
					)
				}
			})
		})
	}
}

func TestEvolveCLI_L2SchemaValidInputByteBounds(t *testing.T) {
	commands := []struct {
		name     string
		maxBytes int
	}{
		{name: "propose", maxBytes: maxCandidateJSONBytes},
		{name: "validate", maxBytes: maxCandidateJSONBytes},
		{name: "import-report", maxBytes: maxRawReportJSONBytes},
		{name: "confirm-final", maxBytes: maxRawReportJSONBytes},
	}

	for _, command := range commands {
		command := command
		for _, source := range []string{"file", "stdin"} {
			source := source
			t.Run(command.name+"/"+source, func(t *testing.T) {
				deps, configDir, payload, extraArgs :=
					evolveCLITestSchemaValidCommandInput(t, command.name)
				exact := evolveCLITestPadJSON(
					t,
					payload,
					command.maxBytes,
				)
				overLimit := evolveCLITestPadJSON(
					t,
					payload,
					command.maxBytes+1,
				)

				run := func(
					t *testing.T,
					name string,
					data []byte,
				) evoTestRunResult {
					t.Helper()
					path := "-"
					stdin := ""
					if source == "file" {
						path = filepath.Join(
							t.TempDir(),
							name+".json",
						)
						if err := os.WriteFile(path, data, 0o600); err != nil {
							t.Fatalf("write %s input: %v", name, err)
						}
					} else {
						stdin = string(data)
					}
					args := []string{
						"evolve",
						command.name,
						"--file", path,
						"--config-dir", configDir,
					}
					args = append(args, extraArgs...)
					return evolveCLITestRunEvolve(
						t,
						deps,
						stdin,
						args...,
					)
				}

				exactResult := run(t, "exact", exact)
				evoTestAssertSuccess(
					t,
					exactResult,
					"evolve."+command.name,
					0,
				)

				overLimitResult := run(t, "over-limit", overLimit)
				evoTestAssertFailure(
					t,
					overLimitResult,
					"evolve."+command.name,
					"invalid_candidate",
					"invalid candidate",
					4,
				)
			})
		}
	}
}

func TestEvolveCLI_L2InputExactlyAtLimitAccepted(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	proposer := evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       "exact-limit",
	}
	deps := fixture.evolveDeps(proposer)
	ctx := context.Background()
	service := evolveCLITestDirectService(t, fixture, proposer)
	candidate, err := service.Propose(ctx, fixture.proposalDraft())
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}

	candidateJSON, err := json.Marshal(candidate)
	if err != nil {
		t.Fatalf("marshal candidate: %v", err)
	}
	candidateJSON = evolveCLITestPadJSON(
		t,
		candidateJSON,
		maxCandidateJSONBytes,
	)
	candidatePath := filepath.Join(t.TempDir(), "candidate-at-limit.json")
	if writeErr := os.WriteFile(candidatePath, candidateJSON, 0o600); writeErr != nil {
		t.Fatalf("write candidate input: %v", writeErr)
	}

	for _, input := range []struct {
		name  string
		path  string
		stdin string
	}{
		{name: "file", path: candidatePath},
		{name: "stdin with --file -", path: "-", stdin: string(candidateJSON)},
	} {
		t.Run("candidate/"+input.name, func(t *testing.T) {
			result := evolveCLITestRunEvolve(
				t,
				deps,
				input.stdin,
				"evolve",
				"validate",
				"--file", input.path,
				"--config-dir", fixture.env.configDir,
			)
			evoTestAssertSuccess(t, result, "evolve.validate", 0)
		})
	}

	promotion := evolveCLITestRunnerReport(
		t,
		fixture,
		candidate,
		evolution.ReportPromotion,
		"",
	)
	reportJSON, err := json.Marshal(promotion)
	if err != nil {
		t.Fatalf("marshal promotion report: %v", err)
	}
	reportJSON = evolveCLITestPadJSON(
		t,
		reportJSON,
		maxRawReportJSONBytes,
	)
	reportPath := filepath.Join(t.TempDir(), "report-at-limit.json")
	if err := os.WriteFile(reportPath, reportJSON, 0o600); err != nil {
		t.Fatalf("write report input: %v", err)
	}

	for _, input := range []struct {
		name  string
		path  string
		stdin string
	}{
		{name: "file", path: reportPath},
		{name: "stdin with --file -", path: "-", stdin: string(reportJSON)},
	} {
		t.Run("report/"+input.name, func(t *testing.T) {
			result := evolveCLITestRunEvolve(
				t,
				deps,
				input.stdin,
				"evolve",
				"import-report",
				"--file", input.path,
				"--config-dir", fixture.env.configDir,
			)
			evoTestAssertSuccess(t, result, "evolve.import-report", 0)
		})
	}
}

func TestEvolveCLI_L2InputOverLimitAndUnavailable(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	deps := fixture.evolveDeps(evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       "over-limit",
	})
	expectedVersion := "ver_" + strings.Repeat("0", 64)

	commands := []struct {
		name     string
		maxBytes int64
	}{
		{name: "propose", maxBytes: maxCandidateJSONBytes},
		{name: "validate", maxBytes: maxCandidateJSONBytes},
		{name: "import-report", maxBytes: maxRawReportJSONBytes},
		{name: "confirm-final", maxBytes: maxRawReportJSONBytes},
	}

	for _, command := range commands {
		t.Run(command.name, func(t *testing.T) {
			oversized := append(
				[]byte("{}"),
				bytes.Repeat([]byte{' '}, int(command.maxBytes)-1)...,
			)
			oversizedPath := filepath.Join(t.TempDir(), "oversized.json")
			if err := os.WriteFile(oversizedPath, oversized, 0o600); err != nil {
				t.Fatalf("write oversized input: %v", err)
			}

			commandArgs := func(path string) []string {
				args := []string{
					"evolve",
					command.name,
					"--file", path,
					"--config-dir", fixture.env.configDir,
				}
				if command.name == "confirm-final" {
					args = append(args, "--expected-version", expectedVersion)
				}
				return args
			}

			fileResult := evolveCLITestRunEvolve(
				t,
				deps,
				"",
				commandArgs(oversizedPath)...,
			)
			evoTestAssertFailure(
				t,
				fileResult,
				"evolve."+command.name,
				"invalid_candidate",
				"invalid candidate",
				4,
			)

			stdinResult := evolveCLITestRunEvolve(
				t,
				deps,
				string(oversized),
				commandArgs("-")...,
			)
			evoTestAssertFailure(
				t,
				stdinResult,
				"evolve."+command.name,
				"invalid_candidate",
				"invalid candidate",
				4,
			)

			missingPath := filepath.Join(t.TempDir(), "missing.json")
			missingResult := evolveCLITestRunEvolve(
				t,
				deps,
				"",
				commandArgs(missingPath)...,
			)
			evoTestAssertFailure(
				t,
				missingResult,
				"evolve."+command.name,
				"invalid_arguments",
				"invalid command arguments",
				2,
			)
		})
	}

	t.Run("stdin read error remains invalid arguments", func(t *testing.T) {
		var stdout bytes.Buffer
		exit := runEvolveCLI(
			[]string{
				"evolve",
				"validate",
				"--file", "-",
				"--config-dir", fixture.env.configDir,
			},
			evolveCLITestErrorReader{},
			&stdout,
			deps,
		)
		result := evolveCLITestDecodeResult(
			t,
			exit,
			stdout.String(),
			"",
		)
		evoTestAssertFailure(
			t,
			result,
			"evolve.validate",
			"invalid_arguments",
			"invalid command arguments",
			2,
		)
	})
}

func TestEvolveCLI_L2InputReadFailures(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	deps := fixture.evolveDeps(evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       "read-failure",
	})
	expectedVersion := "ver_" + strings.Repeat("0", 64)

	for _, command := range []string{
		"propose",
		"validate",
		"import-report",
		"confirm-final",
	} {
		command := command
		t.Run(command, func(t *testing.T) {
			commandArgs := func(path string) []string {
				args := []string{
					"evolve",
					command,
					"--file", path,
					"--config-dir", fixture.env.configDir,
				}
				if command == "confirm-final" {
					args = append(args, "--expected-version", expectedVersion)
				}
				return args
			}
			assertInvalidArguments := func(
				t *testing.T,
				result evoTestRunResult,
			) {
				t.Helper()
				evoTestAssertFailure(
					t,
					result,
					"evolve."+command,
					"invalid_arguments",
					"invalid command arguments",
					2,
				)
			}

			t.Run("missing file open failure", func(t *testing.T) {
				missingPath := filepath.Join(t.TempDir(), "missing.json")
				result := evolveCLITestRunEvolve(
					t,
					deps,
					"",
					commandArgs(missingPath)...,
				)
				assertInvalidArguments(t, result)
			})

			t.Run("directory read failure after open", func(t *testing.T) {
				directory := t.TempDir()
				probe, err := os.Open(directory)
				if err != nil {
					t.Fatalf("open directory for read-failure precondition: %v", err)
				}
				_, readErr := probe.Read(make([]byte, 1))
				closeErr := probe.Close()
				if readErr == nil {
					t.Fatal("directory read unexpectedly succeeded")
				}
				if closeErr != nil {
					t.Fatalf("close directory probe: %v", closeErr)
				}

				result := evolveCLITestRunEvolve(
					t,
					deps,
					"",
					commandArgs(directory)...,
				)
				assertInvalidArguments(t, result)
			})

			t.Run("stdin read failure", func(t *testing.T) {
				var stdout bytes.Buffer
				exit := runEvolveCLI(
					commandArgs("-"),
					evolveCLITestErrorReader{},
					&stdout,
					deps,
				)
				result := evolveCLITestDecodeResult(
					t,
					exit,
					stdout.String(),
					"",
				)
				assertInvalidArguments(t, result)
			})
		})
	}
}

func TestInspectEvolveStrictJSON_DepthBoundary(t *testing.T) {
	for _, kind := range []string{"object", "array"} {
		t.Run(kind, func(t *testing.T) {
			keys, err := inspectEvolveStrictJSON(
				evolveCLITestNestedJSON(kind, maxJSONDepth),
			)
			if err != nil {
				t.Fatalf(
					"depth %d rejected: %v",
					maxJSONDepth,
					err,
				)
			}
			if kind == "object" {
				if _, ok := keys["nested"]; !ok {
					t.Fatalf("root keys = %#v, want nested", keys)
				}
			}

			if _, err := inspectEvolveStrictJSON(
				evolveCLITestNestedJSON(kind, maxJSONDepth+1),
			); err == nil {
				t.Fatalf("depth %d accepted", maxJSONDepth+1)
			}
		})
	}
}

func TestInspectEvolveStrictJSON_RejectsStrictJSONViolations(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{name: "empty", data: []byte{}},
		{name: "invalid JSON", data: []byte(`{"nested":`)},
		{
			name: "invalid UTF-8",
			data: []byte{'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'},
		},
		{
			name: "duplicate root key",
			data: []byte(`{"duplicate":0,"duplicate":1}`),
		},
		{
			name: "duplicate nested key",
			data: []byte(`{"nested":{"duplicate":0,"duplicate":1}}`),
		},
		{
			name: "duplicate key inside array",
			data: []byte(`[{"duplicate":0,"duplicate":1}]`),
		},
		{
			name: "trailing object",
			data: []byte(`{"nested":0}{"second":1}`),
		},
		{
			name: "trailing scalar",
			data: []byte(`[] true`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := inspectEvolveStrictJSON(tc.data); err == nil {
				t.Fatal("inspectEvolveStrictJSON() accepted invalid input")
			}
		})
	}
}

func TestEvolveCLI_L2StrictJSONRejection(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	proposer := evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       "strict-json",
	}
	deps := fixture.evolveDeps(proposer)
	ctx := context.Background()
	service := evolveCLITestDirectService(t, fixture, proposer)
	candidate, err := service.Propose(ctx, fixture.proposalDraft())
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}

	marshal := func(name string, value any) []byte {
		t.Helper()
		data, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			t.Fatalf("marshal %s: %v", name, marshalErr)
		}
		return data
	}
	targetVersion := "ver_" + strings.Repeat("a", 64)
	payloads := []struct {
		command   string
		validJSON []byte
	}{
		{
			command:   "propose",
			validJSON: marshal("proposal draft", fixture.proposalDraft()),
		},
		{
			command:   "validate",
			validJSON: marshal("candidate", candidate),
		},
		{
			command: "import-report",
			validJSON: marshal(
				"promotion report",
				evolveCLITestRunnerReport(
					t,
					fixture,
					candidate,
					evolution.ReportPromotion,
					"",
				),
			),
		},
		{
			command: "confirm-final",
			validJSON: marshal(
				"final report",
				evolveCLITestRunnerReport(
					t,
					fixture,
					candidate,
					evolution.ReportFinal,
					targetVersion,
				),
			),
		},
	}

	for _, payload := range payloads {
		command := payload.command
		validJSON := payload.validJSON
		t.Run(command, func(t *testing.T) {
			trailing := append(
				append([]byte(nil), validJSON...),
				[]byte("\n{}")...,
			)
			cases := []struct {
				name string
				data []byte
			}{
				{
					name: "malformed JSON",
					data: []byte(`{"incomplete":`),
				},
				{
					name: "duplicate key",
					data: []byte(`{"duplicate":0,"duplicate":1}`),
				},
				{
					name: "unknown field",
					data: evolveCLITestAddUnknownJSONField(validJSON),
				},
				{name: "trailing JSON", data: trailing},
				{
					name: "invalid UTF-8",
					data: []byte{
						'{', '"', 'x', '"', ':', '"', 0xff, '"', '}',
					},
				},
				{
					name: "depth 65",
					data: evolveCLITestNestedJSON(
						"object",
						maxJSONDepth+1,
					),
				},
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					args := []string{
						"evolve",
						command,
						"--file", "-",
						"--config-dir", fixture.env.configDir,
					}
					if command == "confirm-final" {
						args = append(
							args,
							"--expected-version",
							targetVersion,
						)
					}
					result := evolveCLITestRunEvolve(
						t,
						deps,
						string(tc.data),
						args...,
					)
					evoTestAssertFailure(
						t,
						result,
						"evolve."+command,
						"invalid_candidate",
						"invalid candidate",
						4,
					)
				})
			}
		})
	}
}

func TestMapEvolveCLIError_TypedEvolutionClasses(t *testing.T) {
	ctx := context.Background()
	proposer := evolveCLITestProposer{
		model:         "test-model",
		promptVersion: "prompt-v1",
		variant:       "typed-error-mapping",
	}

	t.Run("final confirmation failed", func(t *testing.T) {
		fixture := evolveCLITestNewFixture(t)
		service := evolveCLITestDirectService(t, fixture, proposer)
		candidate, err := service.Propose(ctx, fixture.proposalDraft())
		if err != nil {
			t.Fatalf("Propose: %v", err)
		}
		promotion := evolveCLITestRunnerReport(
			t,
			fixture,
			candidate,
			evolution.ReportPromotion,
			"",
		)
		if _, importErr := service.ImportReport(ctx, promotion); importErr != nil {
			t.Fatalf("ImportReport: %v", importErr)
		}
		gate, err := service.GateRawReport(ctx, promotion.ContentSHA256)
		if err != nil {
			t.Fatalf("GateRawReport: %v", err)
		}

		_, err = service.Publish(
			ctx,
			gate.VersionID,
			candidate.ParentVersionID,
			gate.VersionID,
		)
		if err == nil {
			t.Fatal("Publish without final confirmation succeeded")
		}
		if got := evolution.ClassifyError(err); got != evolution.ErrorClassFinalConfirmationFailed {
			t.Fatalf(
				"ClassifyError(%v) = %d, want final confirmation failed",
				err,
				got,
			)
		}
		if got := mapEvolveCLIError(err); got != cliFailureFinalConfirmationFailed {
			t.Fatalf(
				"mapEvolveCLIError(%v) = %+v, want %+v",
				err,
				got,
				cliFailureFinalConfirmationFailed,
			)
		}
	})

	t.Run("stale evidence", func(t *testing.T) {
		fixture := evolveCLITestNewFixture(t)
		fixture.clock.now = fixture.clock.now.Add(31 * 24 * time.Hour)
		service := evolveCLITestDirectService(t, fixture, proposer)

		_, err := service.Propose(ctx, fixture.proposalDraft())
		if err == nil {
			t.Fatal("Propose with expired evidence succeeded")
		}
		if got := evolution.ClassifyError(err); got != evolution.ErrorClassStaleEvidence {
			t.Fatalf(
				"ClassifyError(%v) = %d, want stale evidence",
				err,
				got,
			)
		}
		if got := mapEvolveCLIError(err); got != cliFailureStaleEvidence {
			t.Fatalf(
				"mapEvolveCLIError(%v) = %+v, want %+v",
				err,
				got,
				cliFailureStaleEvidence,
			)
		}
	})
}

func TestEvolveCLIFixedFailureCodes(t *testing.T) {
	tests := []struct {
		name string
		got  cliFailure
		want cliFailure
	}{
		{
			name: "untrusted evaluator",
			got:  cliFailureUntrustedEvaluator,
			want: cliFailure{
				code:    "untrusted_evaluator",
				message: "untrusted evaluator",
				exit:    4,
			},
		},
		{
			name: "dataset role mismatch",
			got:  cliFailureDatasetRoleMismatch,
			want: cliFailure{
				code:    "dataset_role_mismatch",
				message: "dataset role mismatch",
				exit:    4,
			},
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.got != testCase.want {
				t.Fatalf(
					"fixed failure = %+v, want %+v",
					testCase.got,
					testCase.want,
				)
			}
		})
	}
}

func TestMapEvolveCLIError_IgnoresContractLikeText(t *testing.T) {
	contractLike := errors.New(
		"final_confirmation_failed final confirmation failed " +
			"automatic_promotion_unavailable automatic promotion unavailable " +
			"stale_evidence untrusted_evaluator untrusted evaluator " +
			"dataset_role_mismatch dataset role mismatch",
	)
	if got := mapEvolveCLIError(contractLike); got != cliFailureInternal {
		t.Fatalf(
			"mapEvolveCLIError(%q) = %+v, want %+v",
			contractLike,
			got,
			cliFailureInternal,
		)
	}

	ordinaryStale := fmt.Errorf("stale_evidence: %w", evolution.ErrStale)
	if got := mapEvolveCLIError(ordinaryStale); got != cliFailureStale {
		t.Fatalf(
			"mapEvolveCLIError(%q) = %+v, want %+v",
			ordinaryStale,
			got,
			cliFailureStale,
		)
	}
}
