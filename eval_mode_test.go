package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"zoomClient/eval"
	"zoomClient/model"
)

// TestResolveEvalModels 覆盖模型矩阵、provider_id 和错误提示。
func TestResolveEvalModels(t *testing.T) {
	dir := t.TempDir()
	modelsPath := filepath.Join(dir, "models.yaml")
	yaml := `models:
  - name: alpha
    type: openai
    api_key: test
    model_name: gpt-a
    provider_id: provider-a
  - name: beta
    type: ollama
    model_name: local-b
    provider_id: provider-b
  - name: noprovider
    type: ollama
    model_name: local-c
`
	if err := os.WriteFile(modelsPath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	registry := model.NewRegistry(modelsPath)
	flags := cliFlags{ModelsCSV: "alpha,beta"}
	refs, err := resolveEvalModels(flags, registry)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[0].ProviderID != "provider-a" || refs[1].Backend != "ollama" {
		t.Fatalf("refs = %+v", refs)
	}

	if _, err := resolveEvalModels(cliFlags{ModelsCSV: "noprovider"}, registry); err == nil || !strings.Contains(err.Error(), "provider_id") {
		t.Fatalf("missing provider error = %v", err)
	}
	if _, err := resolveEvalModels(cliFlags{ModelsCSV: "alpha,alpha"}, registry); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate error = %v", err)
	}
}

// TestValidateSandboxPolicy 确保 root 用例必须显式声明隔离环境。
func TestValidateSandboxPolicy(t *testing.T) {
	cases := []eval.Case{{ID: "coding/root", Policy: eval.Policy{PermissionMode: "root"}}}
	t.Setenv("ZOOMCLIENT_EVAL_SANDBOX", "")
	if err := validateSandboxPolicy(cases); err == nil || !strings.Contains(err.Error(), "SANDBOX") {
		t.Fatalf("error = %v", err)
	}
	t.Setenv("ZOOMCLIENT_EVAL_SANDBOX", "1")
	if err := validateSandboxPolicy(cases); err != nil {
		t.Fatalf("sandbox error = %v", err)
	}
	t.Setenv("ZOOMCLIENT_EVAL_SANDBOX", "")
	nonRoot := []eval.Case{{ID: "coding/auto", Policy: eval.Policy{PermissionMode: "auto"}}}
	if err := validateSandboxPolicy(nonRoot); err != nil {
		t.Fatalf("non-root error = %v", err)
	}
}

// TestIsEvalMode 覆盖联合模式和两阶段模式识别。
func TestIsEvalMode(t *testing.T) {
	for _, mode := range []string{"eval", "eval-prepare", "eval-agent", "eval-verify", "EVAL-AGENT"} {
		if !isEvalMode(mode) {
			t.Fatalf("mode %q should be eval mode", mode)
		}
	}
	for _, mode := range []string{"cli", "web", "evalx"} {
		if isEvalMode(mode) {
			t.Fatalf("mode %q should not be eval mode", mode)
		}
	}
}

// TestValidateVerifierPrereqs 确保缺少 Go 等 verifier 时在模型调用前失败。
func TestValidateVerifierPrereqs(t *testing.T) {
	okCases := []eval.Case{{ID: "coding/ok", Verify: eval.VerifySpec{Command: []string{"go", "version"}}}}
	if err := validateVerifierPrereqs(okCases); err != nil {
		if _, lookErr := exec.LookPath("go"); lookErr == nil {
			t.Fatalf("go available but prereq failed: %v", err)
		}
	}
	badCases := []eval.Case{{ID: "coding/bad", Verify: eval.VerifySpec{Command: []string{"definitely-missing-eval-binary"}}}}
	if err := validateVerifierPrereqs(badCases); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v, want missing executable", err)
	}
}

// TestNewEvalRunIDDoesNotOverwrite 覆盖同名 run 目录递增。
func TestNewEvalRunIDDoesNotOverwrite(t *testing.T) {
	root := t.TempDir()
	first := newEvalRunID(root, "abc1234")
	if err := os.MkdirAll(filepath.Join(root, first), 0o755); err != nil {
		t.Fatal(err)
	}
	second := newEvalRunID(root, "abc1234")
	if second == first || !strings.HasPrefix(second, first) {
		t.Fatalf("first=%q second=%q", first, second)
	}
}
