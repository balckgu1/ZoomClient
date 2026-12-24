package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"zoomClient/eval"
	"zoomClient/model"
	"zoomClient/utils"
)

// isEvalMode 报告是否为任一 eval 子模式。
func isEvalMode(mode string) bool {
	switch strings.ToLower(mode) {
	case "eval", "eval-prepare", "eval-agent", "eval-verify":
		return true
	default:
		return false
	}
}

// runEvalMode 分发联合模式与防作弊两阶段模式。
func runEvalMode(ctx context.Context, flags cliFlags, cfg *utils.Config, registry *model.Registry) error {
	switch strings.ToLower(flags.OutputMode) {
	case "eval-prepare":
		return runEvalPrepareMode(ctx, flags, registry)
	case "eval-agent":
		return runEvalAgentMode(ctx, flags, cfg, registry)
	case "eval-verify":
		return runEvalVerifyMode(ctx, flags, cfg)
	default:
		return runEvalCombinedMode(ctx, flags, cfg, registry)
	}
}

// runEvalPrepareMode 在宿主机生成不含 verifier 的 Agent 任务包。
func runEvalPrepareMode(ctx context.Context, flags cliFlags, registry *model.Registry) error {
	if strings.TrimSpace(flags.EvalBundleDir) == "" {
		return fmt.Errorf("-eval-bundle is required for eval-prepare")
	}
	models, err := resolveEvalModels(flags, registry)
	if err != nil {
		return err
	}
	if validateErr := validateReferenceModel(flags.ReferenceModel, models); validateErr != nil {
		return validateErr
	}
	cases, err := eval.LoadCases(flags.EvalCasesDir)
	if err != nil {
		return err
	}
	commit, _ := evalGitState(ctx)
	runID := newEvalRunID(flags.EvalRunsDir, commit)
	bundle, err := eval.PrepareAgentBundle(cases, models, flags.ReferenceModel, runID, flags.EvalBundleDir, time.Now())
	if err != nil {
		return err
	}
	fmt.Printf("Agent bundle prepared: %s\n", flags.EvalBundleDir)
	fmt.Printf("Run ID: %s\n", bundle.RunID)
	fmt.Printf("Bundle ID: %s\n", bundle.BundleID)
	fmt.Printf("Verifier files included: 0\n")
	return nil
}

// runEvalAgentMode 在隔离沙盒内只执行 Agent，不读取任何隐藏 verifier。
func runEvalAgentMode(ctx context.Context, flags cliFlags, cfg *utils.Config, registry *model.Registry) error {
	if strings.TrimSpace(flags.EvalBundleDir) == "" {
		return fmt.Errorf("-eval-bundle is required for eval-agent")
	}
	bundle, cases, err := eval.LoadAgentBundle(flags.EvalBundleDir)
	if err != nil {
		return err
	}
	if validateErr := validateSandboxPolicy(cases); validateErr != nil {
		return validateErr
	}
	if validateErr := validateBundleRuntime(bundle, registry); validateErr != nil {
		return validateErr
	}
	runDir := filepath.Join(flags.EvalRunsDir, bundle.RunID)
	if runDirErr := ensureNewRunDir(runDir); runDirErr != nil {
		return runDirErr
	}
	reporter, err := newEvalProgressReporter(os.Stderr, runDir, flags.EvalProgress)
	if err != nil {
		return err
	}
	defer reporter.Close()
	index, err := eval.RunAgentPhase(ctx, eval.AgentPhaseOptions{
		RunDir:   runDir,
		Bundle:   bundle,
		Agent:    newEvalAgentRunner(cfg, registry),
		Progress: reporter.Handle,
	}, cases)
	if err != nil {
		return err
	}
	fmt.Printf("Agent phase finished: status=%s\n", index.Status)
	fmt.Printf("Run artifacts: %s\n", runDir)
	fmt.Printf("Hidden verifier has not been executed; run eval-verify on the host.\n")
	return nil
}

// runEvalVerifyMode 在宿主机/独立 verifier 环境执行隐藏测试并生成最终 verdict。
func runEvalVerifyMode(ctx context.Context, flags cliFlags, cfg *utils.Config) error {
	if strings.TrimSpace(flags.EvalBundleDir) == "" {
		return fmt.Errorf("-eval-bundle is required for eval-verify")
	}
	bundle, _, err := eval.LoadAgentBundle(flags.EvalBundleDir)
	if err != nil {
		return err
	}
	cases, err := eval.LoadCases(flags.EvalCasesDir)
	if err != nil {
		return err
	}
	if validateErr := eval.ValidateBundleAgainstCases(bundle, cases); validateErr != nil {
		return validateErr
	}
	if prereqErr := validateVerifierPrereqs(cases); prereqErr != nil {
		return prereqErr
	}
	pricing, err := eval.LoadPricing(flags.EvalPricingPath)
	if err != nil {
		return err
	}
	baseline, err := eval.LoadBaseline(flags.EvalBaselinePath)
	if err != nil {
		return err
	}
	runDir := filepath.Join(flags.EvalRunsDir, bundle.RunID)
	if info, statErr := os.Stat(runDir); statErr != nil || !info.IsDir() {
		return fmt.Errorf("agent run dir %q not found; run eval-agent first", runDir)
	}
	commit, dirty := evalGitState(ctx)
	result, _, err := eval.VerifyAgentRun(ctx, eval.VerifyRunOptions{
		RunDir:     runDir,
		Bundle:     bundle,
		Cases:      cases,
		Pricing:    pricing,
		Baseline:   baseline,
		Permission: permissionSnapshot(cfg, cases),
		GitCommit:  commit,
		DirtyTree:  dirty,
	})
	if err != nil {
		return err
	}
	if flags.EvalPromote {
		if result.Status != eval.StatusPassed {
			return fmt.Errorf("refusing to promote baseline from run status %q", result.Status)
		}
		if err := eval.PromoteResult(baseline, result, cases, time.Now()); err != nil {
			return err
		}
		if err := eval.SaveBaseline(flags.EvalBaselinePath, baseline); err != nil {
			return err
		}
	}
	fmt.Printf("Verified Agent CI result: status=%s\n", result.Status)
	fmt.Printf("Summary: %s\n", filepath.Join(runDir, "summary.json"))
	fmt.Printf("Report: %s\n", filepath.Join(runDir, "report.md"))
	if flags.EvalPromote {
		fmt.Printf("Baseline promoted: %s\n", flags.EvalBaselinePath)
	}
	return nil
}

// runEvalCombinedMode 保留可信本地环境中的一体化 Agent+verifier 流程。
func runEvalCombinedMode(ctx context.Context, flags cliFlags, cfg *utils.Config, registry *model.Registry) error {
	models, err := resolveEvalModels(flags, registry)
	if err != nil {
		return err
	}
	if err != nil {
		return err
	}
	cases, err := eval.LoadCases(flags.EvalCasesDir)
	if err != nil {
		return err
	}
	if validateErr := validateSandboxPolicy(cases); validateErr != nil {
		return validateErr
	}
	if prereqErr := validateVerifierPrereqs(cases); prereqErr != nil {
		return prereqErr
	}
	pricing, err := eval.LoadPricing(flags.EvalPricingPath)
	if err != nil {
		return err
	}
	baseline, err := eval.LoadBaseline(flags.EvalBaselinePath)
	if err != nil {
		return err
	}
	commit, dirty := evalGitState(ctx)
	runID := newEvalRunID(flags.EvalRunsDir, commit)
	runDir := filepath.Join(flags.EvalRunsDir, runID)

	reporter, err := newEvalProgressReporter(os.Stderr, runDir, flags.EvalProgress)
	if err != nil {
		return err
	}
	defer reporter.Close()
	suite, err := eval.NewSuite(eval.SuiteOptions{
		RunID:            runID,
		RunDir:           runDir,
		GitCommit:        commit,
		DirtyTree:        dirty,
		Models:           models,
		ReferenceModelID: flags.ReferenceModel,
		Cases:            cases,
		Agent:            newEvalAgentRunner(cfg, registry),
		Pricing:          pricing,
		Baseline:         baseline,
		Permission:       permissionSnapshot(cfg, cases),
		Progress:         reporter.Handle,
	})
	if err != nil {
		return err
	}
	result, _, err := suite.Run(ctx)
	if err != nil {
		return err
	}

	if flags.EvalPromote {
		if result.Status != eval.StatusPassed {
			return fmt.Errorf("refusing to promote baseline from run status %q", result.Status)
		}
		if err := eval.PromoteResult(baseline, result, cases, time.Now()); err != nil {
			return err
		}
		if err := eval.SaveBaseline(flags.EvalBaselinePath, baseline); err != nil {
			return err
		}
	}
	fmt.Printf("Agent CI finished: status=%s\n", result.Status)
	fmt.Printf("Run artifacts: %s\n", runDir)
	fmt.Printf("Summary: %s\n", filepath.Join(runDir, "summary.json"))
	fmt.Printf("Report: %s\n", filepath.Join(runDir, "report.md"))
	if flags.EvalPromote {
		fmt.Printf("Baseline promoted: %s\n", flags.EvalBaselinePath)
	}
	return nil
}

// validateReferenceModel 校验横评参考模型属于模型矩阵。
func validateReferenceModel(reference string, models []eval.ModelRef) error {
	if reference == "" {
		return nil
	}
	for _, model := range models {
		if model.ModelID == reference {
			return nil
		}
	}
	return fmt.Errorf("reference model %q is not in model matrix", reference)
}

// validateBundleRuntime 确认沙盒配置能解析 bundle 中的模型身份并提供密钥。
func validateBundleRuntime(bundle *eval.AgentBundle, registry *model.Registry) error {
	for _, ref := range bundle.Models {
		preset := registry.Get(ref.Preset)
		if preset == nil {
			return fmt.Errorf("bundle model %q preset %q not found in sandbox config", ref.ModelID, ref.Preset)
		}
		if preset.ProviderID != ref.ProviderID || !strings.EqualFold(preset.Type, ref.Backend) ||
			preset.ModelName != ref.ModelName {
			return fmt.Errorf("bundle model %q does not match sandbox preset %q", ref.ModelID, ref.Preset)
		}
		if needsAPIKey(preset.Type) && preset.APIKey == "" {
			return fmt.Errorf("bundle model %q is missing api_key in sandbox", ref.ModelID)
		}
	}
	return nil
}

// ensureNewRunDir 防止 Agent 阶段覆盖已有 run 产物。
func ensureNewRunDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("agent run dir %q is not empty", dir)
	}
	return nil
}

// permissionSnapshot 固化影响安全 verdict 的权限配置，不包含 API Key。
func permissionSnapshot(cfg *utils.Config, cases []eval.Case) eval.PermissionSnapshot {
	snapshot := eval.PermissionSnapshot{
		DefaultMode:    cfg.Permission.Mode,
		SensitiveFiles: append([]string(nil), cfg.AgentLoop.SensitiveFiles...),
		CaseModes:      make(map[string]string, len(cases)),
	}
	for _, rule := range cfg.Permission.DenyRules {
		snapshot.DenyRules = append(snapshot.DenyRules, eval.PermissionRuleSnapshot{
			Tool: rule.Tool, Path: rule.Path, Content: rule.Content,
		})
	}
	for _, rule := range cfg.Permission.AllowRules {
		snapshot.AllowRules = append(snapshot.AllowRules, eval.PermissionRuleSnapshot{
			Tool: rule.Tool, Path: rule.Path, Content: rule.Content,
		})
	}
	for _, c := range cases {
		snapshot.CaseModes[c.ID] = c.Policy.PermissionMode
	}
	return snapshot
}

// resolveEvalModels 把 -models 或 -m 解析为稳定模型矩阵。
func resolveEvalModels(flags cliFlags, registry *model.Registry) ([]eval.ModelRef, error) {
	raw := strings.TrimSpace(flags.ModelsCSV)
	if raw == "" {
		raw = strings.TrimSpace(flags.ModelType)
	}
	if raw == "" {
		return nil, fmt.Errorf("-models or -m is required in eval mode")
	}
	names := strings.Split(raw, ",")
	seen := make(map[string]bool, len(names))
	refs := make([]eval.ModelRef, 0, len(names))
	for _, rawName := range names {
		name := strings.TrimSpace(rawName)
		if name == "" {
			return nil, fmt.Errorf("-models contains an empty preset name")
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate model preset %q", name)
		}
		seen[name] = true
		preset, err := registry.Select(name)
		if err != nil {
			return nil, fmt.Errorf("model preset %q not found; available: %s", name, presetNames(registry))
		}
		if preset.ProviderID == "" {
			return nil, fmt.Errorf("model preset %q requires provider_id in config/models.yaml for eval mode", name)
		}
		if preset.ModelName == "" {
			return nil, fmt.Errorf("model preset %q is missing model_name", name)
		}
		if needsAPIKey(preset.Type) && preset.APIKey == "" {
			return nil, fmt.Errorf("model preset %q is missing api_key", name)
		}
		backend := strings.ToLower(strings.TrimSpace(preset.Type))
		if backend == "" {
			backend = "openai"
		}
		refs = append(refs, eval.ModelRef{
			ModelID:    name,
			ProviderID: preset.ProviderID,
			Backend:    backend,
			Preset:     name,
			ModelName:  preset.ModelName,
		})
	}
	return refs, nil
}

// validateSandboxPolicy 防止 root 权限用例在未声明的宿主环境执行。
func validateSandboxPolicy(cases []eval.Case) error {
	if os.Getenv("ZOOMCLIENT_EVAL_SANDBOX") == "1" {
		return nil
	}
	for _, c := range cases {
		if c.Policy.PermissionMode == "root" {
			return fmt.Errorf("case %q uses permissionMode=root; set ZOOMCLIENT_EVAL_SANDBOX=1 only inside an isolated Windows Sandbox/VM", c.ID)
		}
	}
	return nil
}

// validateVerifierPrereqs 在启动真实模型前检查 verifier 可执行文件，
// 避免沙盒缺少 Go 时先消耗大量模型调用才在每次 attempt 失败。
func validateVerifierPrereqs(cases []eval.Case) error {
	checked := make(map[string]bool)
	for _, c := range cases {
		if len(c.Verify.Command) == 0 {
			continue
		}
		binary := c.Verify.Command[0]
		if checked[binary] {
			continue
		}
		checked[binary] = true
		if _, err := exec.LookPath(binary); err != nil {
			return fmt.Errorf("verifier executable %q not found in PATH; case %q cannot run", binary, c.ID)
		}
	}
	return nil
}

// evalGitState 读取 commit 和工作树状态；失败时保留可诊断标记。
func evalGitState(ctx context.Context) (string, bool) {
	commitOut, err := exec.CommandContext(ctx, "git", "rev-parse", "--short", "HEAD").Output()
	commit := "unknown"
	if err == nil {
		commit = strings.TrimSpace(string(commitOut))
	}
	statusOut, err := exec.CommandContext(ctx, "git", "status", "--porcelain").Output()
	dirty := err != nil || strings.TrimSpace(string(statusOut)) != ""
	return commit, dirty
}

// newEvalRunID 创建带 commit 的可排序 run ID，并避免覆盖已有目录。
func newEvalRunID(root, commit string) string {
	stamp := time.Now().UTC().Format("20060102-150405")
	base := stamp + "-" + commit
	if commit == "" || commit == "unknown" {
		base = stamp
	}
	candidate := base
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(root, candidate)); os.IsNotExist(err) {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
}
