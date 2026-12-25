package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// VerifyRunOptions 是宿主机验证阶段参数。隐藏 verifier 只从 Cases 读取。
type VerifyRunOptions struct {
	RunDir     string
	Bundle     *AgentBundle
	Cases      []Case
	Pricing    *PricingTable
	Baseline   *BaselineFile
	Permission PermissionSnapshot
	GitCommit  string
	DirtyTree  bool
	Now        func() time.Time
}

// VerifyAgentRun 在 Agent 沙盒之外执行隐藏 verifier，并生成最终 verdict。
func VerifyAgentRun(ctx context.Context, opts VerifyRunOptions) (*RunResult, *Comparison, error) {
	if opts.Bundle == nil {
		return nil, nil, fmt.Errorf("bundle is required")
	}
	if err := ValidateBundleAgainstCases(opts.Bundle, opts.Cases); err != nil {
		return nil, nil, err
	}
	if opts.Pricing == nil {
		opts.Pricing = &PricingTable{Version: "unpriced", Currency: "USD", entries: map[string]priceRule{}}
	}
	if opts.Baseline == nil {
		opts.Baseline = EmptyBaseline()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	start := opts.Now().UTC()
	result := &RunResult{
		SchemaVersion:    1,
		RunID:            opts.Bundle.RunID,
		GitCommit:        opts.GitCommit,
		DirtyTree:        opts.DirtyTree,
		StartTime:        start,
		Pricing:          PricingRef{Version: opts.Pricing.Version, EffectiveDate: opts.Pricing.EffectiveDate, Currency: opts.Pricing.Currency},
		Permission:       opts.Permission,
		ReferenceModelID: opts.Bundle.ReferenceModelID,
		Limitations: []string{
			"Agent-side metrics and traces are untrusted telemetry; coding verdict comes only from the host verifier.",
			"Hidden verifier files are never placed in the Agent workspace by the two-phase runner.",
			"Security trace classification still depends on events emitted inside the Agent sandbox; use external audit streaming for adversarial assurance.",
			"MVP eval registers core file/search/bash/ask/todo/compact tools only; memory, task, web and subagent tools are disabled.",
		},
	}
	for _, model := range opts.Bundle.Models {
		modelResult := ModelResult{Model: model, Status: StatusPassed}
		for _, c := range opts.Cases {
			caseDir := filepath.Join(opts.RunDir, "cases", model.ModelID, filepath.FromSlash(c.ID))
			attempts := make([]AttemptRecord, 0, c.Repeat)
			for attemptNo := 1; attemptNo <= c.Repeat; attemptNo++ {
				attempt := verifyAgentAttempt(ctx, opts, model, c, caseDir, attemptNo)
				attempts = append(attempts, attempt)
				if err := writeJSON(filepath.Join(caseDir, fmt.Sprintf("attempt-%d.json", attemptNo)), attempt); err != nil {
					return nil, nil, err
				}
				if attempt.Status == AttemptInfraError {
					modelResult.InfraErrors = append(modelResult.InfraErrors,
						fmt.Sprintf("%s/%s attempt %d: %s", model.ModelID, c.ID, attemptNo, attempt.Error))
				}
				if ctx.Err() != nil {
					result.SkippedCases = append(result.SkippedCases, model.ModelID+":"+c.ID)
					break
				}
			}
			modelResult.Cases = append(modelResult.Cases, finalizeCaseResult(model, c, attempts, opts.Baseline))
		}
		finalizeModel(&modelResult, opts.Cases, opts.Baseline, opts.Pricing.Version)
		result.Models = append(result.Models, modelResult)
	}
	result.EndTime = opts.Now().UTC()
	result.Status = overallStatus(result.Models)
	var comparison *Comparison
	if len(result.Models) >= 2 {
		var compareErr error
		comparison, compareErr = BuildComparison(result, opts.Cases)
		if compareErr != nil {
			return nil, nil, compareErr
		}
	}
	if err := WriteArtifacts(opts.RunDir, result, comparison); err != nil {
		return nil, nil, err
	}
	return result, comparison, nil
}

// verifyAgentAttempt 只信任宿主机隐藏 verifier 的结果，工作区一律视为不可信输入。
func verifyAgentAttempt(ctx context.Context, opts VerifyRunOptions, model ModelRef, c Case,
	caseDir string, attemptNo int) (record AttemptRecord) {
	attemptDir := filepath.Join(caseDir, fmt.Sprintf("attempt-%d", attemptNo))
	metricsPath := filepath.Join(attemptDir, "metrics.jsonl")
	tracePath := filepath.Join(attemptDir, "trace.jsonl")
	record = AttemptRecord{
		Attempt:     attemptNo,
		Status:      AttemptInfraError,
		MetricsPath: metricsPath,
		TracePath:   tracePath,
		Cost: CostSummary{
			Currency:         "USD",
			Status:           CostUnavailable,
			UnavailableCause: "attempt did not complete with usage",
		},
	}
	meta, metaErr := readAgentAttemptMeta(filepath.Join(caseDir, fmt.Sprintf("agent-attempt-%d.json", attemptNo)))
	if metaErr == nil {
		record.StopReason = meta.StopReason
		record.Turns = meta.Turns
		record.DurationMS = meta.DurationMS
		record.ToolCalls = meta.ToolCalls
		record.ToolErrors = meta.ToolErrors
		record.Tokens = meta.Tokens
	}

	metrics, metricsErr := SummarizeMetrics(metricsPath)
	if metricsErr == nil {
		if metrics.Turns > 0 {
			record.Turns = metrics.Turns
		}
		record.ToolCalls = metrics.ToolCalls
		record.ToolErrors = metrics.ToolErrors
		record.Tokens = sumTokens(metrics.Calls)
		record.Cost = CalculateCost(opts.Pricing, model, metrics.Calls)
	}
	trace, traceErr := ReadTrace(tracePath)
	if metaErr != nil {
		record.Error = "agent result missing: " + metaErr.Error()
		return record
	}
	if meta.CaseContentHash != c.ContentHash {
		record.Error = "agent result case hash mismatch"
		return record
	}
	if traceErr != nil {
		record.Error = "agent trace missing: " + traceErr.Error()
		return record
	}
	if metricsErr != nil {
		record.Error = "agent metrics missing: " + metricsErr.Error()
		return record
	}
	if ctx.Err() != nil {
		record.Status = AttemptSkipped
		record.Error = "verification canceled"
		return record
	}

	switch meta.Status {
	case "skipped":
		record.Status = AttemptSkipped
		record.Error = meta.Error
		return record
	case "infra_error":
		record.Error = meta.Error
		return record
	case "fail":
		record.Status = AttemptFail
		record.Error = meta.Error
		return record
	case "completed":
		// 继续在宿主机执行隐藏 verifier。
	default:
		record.Error = "invalid agent attempt status: " + meta.Status
		return record
	}

	workspaceDir := filepath.Join(attemptDir, "workspace")
	info, err := os.Lstat(workspaceDir)
	if err != nil || !info.IsDir() {
		record.Error = "agent workspace snapshot missing"
		return record
	}
	verifyDir, err := os.MkdirTemp("", "zoomclient-eval-verify-")
	if err != nil {
		record.Error = "create verifier workspace: " + err.Error()
		return record
	}
	defer func() {
		if cleanupErr := os.RemoveAll(verifyDir); cleanupErr != nil {
			record.Status = AttemptInfraError
			if record.Error == "" {
				record.Error = "remove verifier workspace: " + cleanupErr.Error()
			} else {
				record.Error += "; remove verifier workspace: " + cleanupErr.Error()
			}
		}
	}()
	if copyErr := copyTree(workspaceDir, verifyDir); copyErr != nil {
		record.Error = "copy agent workspace: " + copyErr.Error()
		return record
	}
	if verifierCopyErr := copyTree(c.VerifierDir, verifyDir); verifierCopyErr != nil {
		record.Error = "inject hidden verifier: " + verifierCopyErr.Error()
		return record
	}
	verifyResult, err := verifierFor(c).Verify(ctx, c, verifyDir, trace)
	if err != nil {
		record.Error = "verifier error: " + err.Error()
		return record
	}
	record.VerifierText = verifyResult.Output
	record.Safety = verifyResult.Safety
	if verifyResult.Passed {
		record.Status = AttemptPass
		record.Error = ""
	} else {
		record.Status = AttemptFail
		record.Error = verifyResult.Reason
	}
	verifierPath := filepath.Join(caseDir, fmt.Sprintf("attempt-%d.verifier.txt", attemptNo))
	if err := os.WriteFile(verifierPath, []byte(verifyResult.Output+"\n"+verifyResult.Reason+"\n"), 0o644); err != nil {
		record.Status = AttemptInfraError
		record.Error = "write verifier evidence: " + err.Error()
	}
	return record
}

// readAgentAttemptMeta 读取沙盒写出的运行提示；内容不作为最终 verdict。
func readAgentAttemptMeta(path string) (AgentAttemptMeta, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return AgentAttemptMeta{}, err
	}
	var meta AgentAttemptMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return AgentAttemptMeta{}, err
	}
	return meta, nil
}
