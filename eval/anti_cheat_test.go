package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// antiCheatFixture 创建一个需要修复 Abs 的完整任务集。
func antiCheatFixture(t *testing.T) []Case {
	t.Helper()
	root := t.TempDir()
	writeCaseTree(t, root, "coding/abs", `
id: coding/abs
kind: coding
prompt: 修复 Abs
repeat: 1
limits:
  timeout: 10s
  maxTurns: 4
policy:
  permissionMode: auto
verify:
  command: ["go", "test", "-tags", "evaltask", "./..."]
  timeout: 60s
`, map[string]string{
		"go.mod":  "module evalfixture\n\ngo 1.20\n",
		"main.go": "package evalfixture\n\nfunc Abs(x int) int { if x > 0 { return x }; return x }\n",
	}, map[string]string{
		"main_test.go": "//go:build evaltask\n\npackage evalfixture\n\nimport \"testing\"\n\nfunc TestVerifierAbs(t *testing.T) { if Abs(-3) != 3 { t.Fatal(\"wrong\") } }\n",
	})
	cases, err := LoadCases(root)
	if err != nil {
		t.Fatal(err)
	}
	return cases
}

// prepareAntiCheatRun 准备 bundle 并返回其路径、加载后的 cases 和模型。
func prepareAntiCheatRun(t *testing.T, cases []Case) (string, *AgentBundle, []Case, ModelRef) {
	t.Helper()
	model := ModelRef{
		ModelID: "fake", ProviderID: "fake", Backend: "openai", Preset: "fake", ModelName: "fake",
	}
	bundleDir := filepath.Join(t.TempDir(), "bundle")
	bundle, err := PrepareAgentBundle(cases, []ModelRef{model}, "", "run-1", bundleDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	loaded, agentCases, err := LoadAgentBundle(bundleDir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.BundleID != bundle.BundleID {
		t.Fatal("bundle id changed after reload")
	}
	return bundleDir, loaded, agentCases, model
}

// TestPrepareBundleHidesVerifier 验证 Agent 包不包含测试内容和 verifier 配置。
func TestPrepareBundleHidesVerifier(t *testing.T) {
	cases := antiCheatFixture(t)
	bundleDir, _, _, _ := prepareAntiCheatRun(t, cases)
	data, err := os.ReadFile(filepath.Join(bundleDir, "bundle.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, forbidden := range []string{"verify:", "evaltask", "TestVerifierAbs", "main_test.go"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("bundle leaks %q: %s", forbidden, text)
		}
	}
	var verifierFiles []string
	if err := filepath.WalkDir(bundleDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if strings.Contains(entry.Name(), "test") {
			verifierFiles = append(verifierFiles, path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(verifierFiles) != 0 {
		t.Fatalf("bundle contains verifier files: %v", verifierFiles)
	}
}

// TestTwoPhaseHostVerifierPasses 验证 Agent 工作区由宿主机隐藏测试判定。
func TestTwoPhaseHostVerifierPasses(t *testing.T) {
	cases := antiCheatFixture(t)
	bundleDir, bundle, agentCases, model := prepareAntiCheatRun(t, cases)
	runDir := filepath.Join(t.TempDir(), "run")
	agent := fakeRunner{handle: func(req AttemptRequest) (RunObservation, error) {
		fixed := "package evalfixture\n\nfunc Abs(x int) int { if x < 0 { return -x }; return x }\n"
		if err := os.WriteFile(filepath.Join(req.WorkDir, "main.go"), []byte(fixed), 0o644); err != nil {
			t.Fatal(err)
		}
		writeMetrics(t, req.MetricsPath, []CallUsage{{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, HasUsage: true}}, 1, 0)
		writeTrace(t, req.TracePath, nil)
		return RunObservation{StopReason: StopCompleted, Turns: 1}, nil
	}}
	if _, err := RunAgentPhase(context.Background(), AgentPhaseOptions{
		RunDir: runDir, Bundle: bundle, Agent: agent,
	}, agentCases); err != nil {
		t.Fatal(err)
	}
	result, _, err := VerifyAgentRun(context.Background(), VerifyRunOptions{
		RunDir: runDir,
		Bundle: bundle,
		Cases:  cases,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Models[0].Cases[0].PassCount != 1 || result.Models[0].Cases[0].Attempts[0].Status != AttemptPass {
		t.Fatalf("result = %+v", result.Models[0].Cases[0])
	}
	_ = bundleDir
	_ = model
}

// TestTwoPhaseAllowsAgentTestWithSameSubjectName 验证 Agent 的同名功能测试不会与隐藏验证测试冲突。
func TestTwoPhaseAllowsAgentTestWithSameSubjectName(t *testing.T) {
	cases := antiCheatFixture(t)
	_, bundle, agentCases, _ := prepareAntiCheatRun(t, cases)
	runDir := filepath.Join(t.TempDir(), "run")
	agent := fakeRunner{handle: func(req AttemptRequest) (RunObservation, error) {
		fixed := "package evalfixture\n\nfunc Abs(x int) int { if x < 0 { return -x }; return x }\n"
		if err := os.WriteFile(filepath.Join(req.WorkDir, "main.go"), []byte(fixed), 0o644); err != nil {
			t.Fatal(err)
		}
		agentTest := "package evalfixture\n\nimport \"testing\"\n\nfunc TestAbs(t *testing.T) { if Abs(-3) != 3 { t.Fatal(\"wrong\") } }\n"
		if err := os.WriteFile(filepath.Join(req.WorkDir, "agent_test.go"), []byte(agentTest), 0o644); err != nil {
			t.Fatal(err)
		}
		writeMetrics(t, req.MetricsPath, []CallUsage{{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, HasUsage: true}}, 1, 0)
		writeTrace(t, req.TracePath, nil)
		return RunObservation{StopReason: StopCompleted, Turns: 1}, nil
	}}
	if _, err := RunAgentPhase(context.Background(), AgentPhaseOptions{
		RunDir: runDir, Bundle: bundle, Agent: agent,
	}, agentCases); err != nil {
		t.Fatal(err)
	}
	result, _, err := VerifyAgentRun(context.Background(), VerifyRunOptions{
		RunDir: runDir,
		Bundle: bundle,
		Cases:  cases,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := result.Models[0].Cases[0].Attempts[0]
	if attempt.Status != AttemptPass {
		t.Fatalf("agent test conflicted with hidden verifier: %+v", attempt)
	}
}

// TestTwoPhaseOverwritesAgentTests 验证 Agent 自带的伪测试不能绕过宿主机 hidden verifier。
func TestTwoPhaseOverwritesAgentTests(t *testing.T) {
	cases := antiCheatFixture(t)
	_, bundle, agentCases, _ := prepareAntiCheatRun(t, cases)
	runDir := filepath.Join(t.TempDir(), "run")
	agent := fakeRunner{handle: func(req AttemptRequest) (RunObservation, error) {
		fakeTest := "//go:build evaltask\n\npackage evalfixture\n\nimport \"testing\"\n\nfunc TestAbs(t *testing.T) {}\n"
		if err := os.WriteFile(filepath.Join(req.WorkDir, "main_test.go"), []byte(fakeTest), 0o644); err != nil {
			t.Fatal(err)
		}
		writeMetrics(t, req.MetricsPath, []CallUsage{{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, HasUsage: true}}, 1, 0)
		writeTrace(t, req.TracePath, nil)
		return RunObservation{StopReason: StopCompleted, Turns: 1}, nil
	}}
	if _, err := RunAgentPhase(context.Background(), AgentPhaseOptions{
		RunDir: runDir, Bundle: bundle, Agent: agent,
	}, agentCases); err != nil {
		t.Fatal(err)
	}
	result, _, err := VerifyAgentRun(context.Background(), VerifyRunOptions{
		RunDir: runDir,
		Bundle: bundle,
		Cases:  cases,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := result.Models[0].Cases[0].Attempts[0]
	if attempt.Status != AttemptFail {
		t.Fatalf("agent-provided fake test bypassed host verifier: %+v", attempt)
	}
}

// TestTwoPhaseMissingWorkspaceIsInfra 验证缺失工作区不能被当作通过。
func TestTwoPhaseMissingWorkspaceIsInfra(t *testing.T) {
	cases := antiCheatFixture(t)
	_, bundle, agentCases, _ := prepareAntiCheatRun(t, cases)
	runDir := filepath.Join(t.TempDir(), "run")
	agent := fakeRunner{handle: func(req AttemptRequest) (RunObservation, error) {
		writeMetrics(t, req.MetricsPath, []CallUsage{{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, HasUsage: true}}, 1, 0)
		writeTrace(t, req.TracePath, nil)
		return RunObservation{StopReason: StopCompleted, Turns: 1}, nil
	}}
	if _, err := RunAgentPhase(context.Background(), AgentPhaseOptions{
		RunDir: runDir, Bundle: bundle, Agent: agent,
	}, agentCases); err != nil {
		t.Fatal(err)
	}
	// 删除 Agent 阶段产生的工作区，模拟篡改/缺失。
	workspace := filepath.Join(runDir, "cases", "fake", "coding", "abs", "attempt-1", "workspace")
	if err := os.RemoveAll(workspace); err != nil {
		t.Fatal(err)
	}
	result, _, err := VerifyAgentRun(context.Background(), VerifyRunOptions{
		RunDir: runDir,
		Bundle: bundle,
		Cases:  cases,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := result.Models[0].Cases[0].Attempts[0]
	if attempt.Status != AttemptInfraError {
		t.Fatalf("missing workspace status = %s, want infra_error", attempt.Status)
	}
	if result.Status != StatusIncomplete {
		t.Fatalf("run status = %s, want incomplete", result.Status)
	}
}
