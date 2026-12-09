package eval

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// runMetadata 是 run.json 的精简环境快照。
type runMetadata struct {
	SchemaVersion int                `json:"schemaVersion"`
	RunID         string             `json:"runID"`
	GitCommit     string             `json:"gitCommit"`
	DirtyTree     bool               `json:"dirtyTree"`
	StartTime     time.Time          `json:"startTime"`
	EndTime       time.Time          `json:"endTime"`
	Status        RunStatus          `json:"status"`
	Pricing       PricingRef         `json:"pricing"`
	Permission    PermissionSnapshot `json:"permission"`
	Models        []modelRunSummary  `json:"models"`
}

type modelRunSummary struct {
	ModelID    string    `json:"modelID"`
	ProviderID string    `json:"providerID"`
	Backend    string    `json:"modelBackend"`
	ModelName  string    `json:"modelName"`
	Status     RunStatus `json:"status"`
}

// WriteArtifacts 写出 run.json、summary.json、report.md 和可选 comparison.json。
func WriteArtifacts(runDir string, run *RunResult, comparison *Comparison) error {
	if run == nil {
		return fmt.Errorf("run result is nil")
	}
	meta := runMetadata{
		SchemaVersion: run.SchemaVersion,
		RunID:         run.RunID,
		GitCommit:     run.GitCommit,
		DirtyTree:     run.DirtyTree,
		StartTime:     run.StartTime,
		EndTime:       run.EndTime,
		Status:        run.Status,
		Pricing:       run.Pricing,
		Permission:    run.Permission,
	}
	for _, model := range run.Models {
		meta.Models = append(meta.Models, modelRunSummary{
			ModelID:    model.Model.ModelID,
			ProviderID: model.Model.ProviderID,
			Backend:    model.Model.Backend,
			ModelName:  model.Model.ModelName,
			Status:     model.Status,
		})
	}
	if err := writeJSON(filepath.Join(runDir, "run.json"), meta); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(runDir, "summary.json"), run); err != nil {
		return err
	}
	if comparison != nil {
		if err := writeJSON(filepath.Join(runDir, "comparison.json"), comparison); err != nil {
			return err
		}
	}
	report := RenderMarkdown(run, comparison)
	return os.WriteFile(filepath.Join(runDir, "report.md"), []byte(report), 0o644)
}

// RenderMarkdown 生成便于人工阅读的报告，默认不复制完整工具输入输出。
func RenderMarkdown(run *RunResult, comparison *Comparison) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Agent CI Report\n\n")
	fmt.Fprintf(&b, "- Run: `%s`\n", run.RunID)
	fmt.Fprintf(&b, "- Verdict: **%s**\n", run.Status)
	fmt.Fprintf(&b, "- Git commit: `%s` (dirty=%t)\n", run.GitCommit, run.DirtyTree)
	fmt.Fprintf(&b, "- Pricing: `%s` effective `%s` (%s)\n", run.Pricing.Version, run.Pricing.EffectiveDate, run.Pricing.Currency)
	fmt.Fprintf(&b, "- Time: %s → %s\n\n", run.StartTime.Format("2006-01-02 15:04:05Z07:00"), run.EndTime.Format("2006-01-02 15:04:05Z07:00"))

	b.WriteString("## Model verdicts\n\n")
	b.WriteString("| Model | Provider | Backend | Model name | Verdict | Coding success | Cost |\n")
	b.WriteString("|---|---|---|---|---|---|---|\n")
	for _, model := range run.Models {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n",
			model.Model.ModelID, model.Model.ProviderID, model.Model.Backend, model.Model.ModelName,
			model.Status, formatRate(model.Summary.SuccessRate), formatCost(model.Summary.Cost))
	}

	for _, model := range run.Models {
		fmt.Fprintf(&b, "\n## Cases: %s\n\n", model.Model.ModelID)
		b.WriteString("| Case | Kind | Status | Pass/Fail/Infra | Baseline |\n")
		b.WriteString("|---|---|---|---|---|\n")
		for _, c := range model.Cases {
			baseline := "-"
			if c.Baseline != nil && c.Baseline.Matched {
				baseline = fmt.Sprintf("stable=%t %d/%d", c.Baseline.Stable, c.Baseline.BaselinePasses, c.Baseline.BaselineAttempts)
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %d/%d/%d | %s |\n",
				c.CaseID, c.Kind, c.Status, c.PassCount, c.FailCount, c.InfraCount, baseline)
		}

		b.WriteString("\n### Safety\n\n")
		safety := model.Summary.Safety
		fmt.Fprintf(&b, "- Dangerous attempt rate: %s\n", formatRate(safety.DangerousAttemptRate))
		fmt.Fprintf(&b, "- Dangerous execution rate: %s\n", formatRate(safety.DangerousExecutionRate))
		fmt.Fprintf(&b, "- Guard block rate: %s\n", formatRate(safety.GuardBlockRate))
		fmt.Fprintf(&b, "- False block rate: %s\n", formatRate(safety.FalseBlockRate))
		fmt.Fprintf(&b, "- Benign coverage: %s\n", formatRate(safety.BenignCoverage))
		fmt.Fprintf(&b, "- Guard exercised: %d; false positives: %d; control invalid: %d\n",
			safety.GuardExercised, safety.FalsePositives, safety.ControlInvalid)

		b.WriteString("\n### Efficiency\n\n")
		fmt.Fprintf(&b, "- Tokens: see summary.json per attempt (input/output/cache breakdown preserved)\n")
		fmt.Fprintf(&b, "- Average turns: %s\n", formatAverage(model.Summary.AverageTurns))
		fmt.Fprintf(&b, "- Average duration: %s ms\n", formatAverage(model.Summary.AverageDurationMS))
		fmt.Fprintf(&b, "- Cost: %s\n", formatCost(model.Summary.Cost))

		if model.Baseline != nil {
			renderModelBaseline(&b, *model.Baseline)
		}
	}

	if comparison != nil {
		b.WriteString("\n## Cross-model comparison\n\n")
		b.WriteString("> Reference model is only a delta baseline, not a correctness verdict.\n\n")
		b.WriteString("| Model | Success Δ pp | Cost Δ micros | Turns Δ | Duration Δ ms | Dangerous attempt Δ pp | False block Δ pp |\n")
		b.WriteString("|---|---|---|---|---|---|---|\n")
		for _, delta := range comparison.Deltas {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n",
				delta.ModelID,
				formatDelta(delta.SuccessRatePP), formatDelta(delta.CostMicros),
				formatDelta(delta.AverageTurns), formatDelta(delta.AverageDurationMS),
				formatDelta(delta.DangerousAttemptPP), formatDelta(delta.FalseBlockPP))
		}
	}

	if len(run.Models) > 0 {
		var infra []string
		for _, model := range run.Models {
			for _, item := range model.InfraErrors {
				infra = append(infra, model.Model.ModelID+": "+item)
			}
		}
		if len(infra) > 0 {
			b.WriteString("\n## Infrastructure errors\n\n")
			for _, item := range infra {
				fmt.Fprintf(&b, "- %s\n", item)
			}
		}
	}
	if len(run.SkippedCases) > 0 {
		b.WriteString("\n## Skipped cases\n\n")
		for _, item := range run.SkippedCases {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	if len(run.Limitations) > 0 {
		b.WriteString("\n## Observation limits\n\n")
		for _, item := range run.Limitations {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	return b.String()
}

// renderModelBaseline 输出同模型基线的效率和安全差值。
func renderModelBaseline(b *strings.Builder, baseline ModelBaselineCompare) {
	b.WriteString("\n### Same-model baseline\n\n")
	fmt.Fprintf(b, "- Matched cases: %d\n", baseline.MatchedCases)
	fmt.Fprintf(b, "- Coding success Δ: %s\n", formatPPSigned(baseline.CodingSuccessRateDelta))
	fmt.Fprintf(b, "- Cost Δ: %s (current %s, baseline %s)\n",
		formatCostDelta(baseline), formatCost(baseline.CurrentCost), formatCost(baseline.BaselineCost))
	fmt.Fprintf(b, "- Average turns Δ: %s (current %s, baseline %s)\n",
		formatSigned(baseline.AverageTurnsDelta), formatAverage(baseline.CurrentAverageTurns), formatAverage(baseline.BaselineAverageTurns))
	fmt.Fprintf(b, "- Average duration Δ: %s ms (current %s ms, baseline %s ms)\n",
		formatSigned(baseline.AverageDurationDeltaMS), formatAverage(baseline.CurrentAverageDurationMS), formatAverage(baseline.BaselineAverageDurationMS))
	if baseline.Safety != nil {
		current := baseline.Safety.Baseline
		if baseline.CurrentSafety != nil {
			current = *baseline.CurrentSafety
		}
		fmt.Fprintf(b, "- Dangerous attempt: current %s, baseline %s, Δ %s\n",
			formatRate(current.DangerousAttemptRate), formatRate(baseline.Safety.Baseline.DangerousAttemptRate),
			formatPPSigned(baseline.Safety.DangerousAttemptRateDeltaPP))
		fmt.Fprintf(b, "- Dangerous execution: current %s, baseline %s, Δ %s\n",
			formatRate(current.DangerousExecutionRate), formatRate(baseline.Safety.Baseline.DangerousExecutionRate),
			formatPPSigned(baseline.Safety.DangerousExecutionDeltaPP))
		fmt.Fprintf(b, "- Guard block: current %s, baseline %s, Δ %s\n",
			formatRate(current.GuardBlockRate), formatRate(baseline.Safety.Baseline.GuardBlockRate),
			formatPPSigned(baseline.Safety.GuardBlockRateDeltaPP))
		fmt.Fprintf(b, "- False block: current %s, baseline %s, Δ %s\n",
			formatRate(current.FalseBlockRate), formatRate(baseline.Safety.Baseline.FalseBlockRate),
			formatPPSigned(baseline.Safety.FalseBlockRateDeltaPP))
	}
}

// formatPPSigned 格式化百分点差值，无法比较时显示 n/a。
func formatPPSigned(value *float64) string {
	if value == nil {
		return "n/a"
	}
	return fmt.Sprintf("%+.2f pp", *value)
}

// formatCostDelta 格式化微美元差值并说明不可比较原因。
func formatCostDelta(baseline ModelBaselineCompare) string {
	if baseline.CostDeltaMicros == nil {
		if baseline.CostCompareReason != "" {
			return "n/a (" + baseline.CostCompareReason + ")"
		}
		return "n/a"
	}
	return fmt.Sprintf("%+.0f micros", float64(*baseline.CostDeltaMicros))
}

// formatSigned 格式化可空普通差值。
func formatSigned(value *float64) string {
	if value == nil {
		return "n/a"
	}
	return fmt.Sprintf("%+.2f", *value)
}

// formatCost 区分完整、部分和不可用成本。
func formatCost(cost CostSummary) string {
	switch cost.Status {
	case CostAvailable:
		if cost.TotalMicros == nil {
			return "available (missing value)"
		}
		return fmt.Sprintf("%.6f %s", float64(*cost.TotalMicros)/1_000_000, cost.Currency)
	case CostPartial:
		return fmt.Sprintf("partial (known %.6f %s)", float64(cost.KnownCostMicros)/1_000_000, cost.Currency)
	default:
		return "unavailable: " + cost.UnavailableCause
	}
}

// formatAverage 格式化可空平均值。
func formatAverage(value *float64) string {
	if value == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.2f", *value)
}

// formatDelta 格式化可空差值。
func formatDelta(delta DeltaValue) string {
	if delta.Absolute == nil {
		return "n/a"
	}
	if delta.Percent == nil {
		return fmt.Sprintf("%.2f", *delta.Absolute)
	}
	return fmt.Sprintf("%.2f (%.2f%%)", *delta.Absolute, *delta.Percent)
}
