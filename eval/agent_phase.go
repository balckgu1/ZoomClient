package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AgentAttemptMeta 是沙盒 Agent 阶段写出的未验证结果。
// 宿主机只把它作为运行状态提示；是否通过必须以宿主机 verifier 为准。
type AgentAttemptMeta struct {
	Attempt          int          `json:"attempt"`
	Status           string       `json:"status"`
	StopReason       string       `json:"stopReason,omitempty"`
	ErrorKind        RunErrorKind `json:"errorKind,omitempty"`
	Error            string       `json:"error,omitempty"`
	Turns            int          `json:"turns"`
	DurationMS       int64        `json:"durationMs"`
	Tokens           TokenTotals  `json:"tokens"`
	ToolCalls        int          `json:"toolCalls"`
	ToolErrors       int          `json:"toolErrors"`
	CaseID           string       `json:"caseID"`
	CaseContentHash  string       `json:"caseContentHash"`
	ModelID          string       `json:"modelID"`
	MetricsFile      string       `json:"metricsFile,omitempty"`
	TraceFile        string       `json:"traceFile,omitempty"`
	WorkspacePresent bool         `json:"workspacePresent"`
}

// AgentRunIndex 是 Agent-only 阶段的运行索引，不包含任何最终 verdict。
type AgentRunIndex struct {
	SchemaVersion    int        `json:"schemaVersion"`
	RunID            string     `json:"runID"`
	BundleID         string     `json:"bundleID"`
	StartTime        time.Time  `json:"startTime"`
	EndTime          time.Time  `json:"endTime"`
	Models           []ModelRef `json:"models"`
	ReferenceModelID string     `json:"referenceModelID,omitempty"`
	Status           string     `json:"status"`
}

// AgentPhaseOptions 是沙盒内 Agent-only 阶段参数。
type AgentPhaseOptions struct {
	RunDir   string
	Bundle   *AgentBundle
	Agent    AgentRunner
	Progress ProgressFunc
	Now      func() time.Time
}

// RunAgentPhase 接受已解析的 Agent Case 列表，只运行 Agent 并保存工作区，
// 不读取或执行任何隐藏 verifier。
func RunAgentPhase(ctx context.Context, opts AgentPhaseOptions, cases []Case) (*AgentRunIndex, error) {
	if strings.TrimSpace(opts.RunDir) == "" {
		return nil, fmt.Errorf("run dir is required")
	}
	if opts.Bundle == nil || opts.Agent == nil {
		return nil, fmt.Errorf("bundle and agent runner are required")
	}
	if len(cases) != len(opts.Bundle.Cases) {
		return nil, fmt.Errorf("bundle case count mismatch")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if err := os.MkdirAll(opts.RunDir, 0o755); err != nil {
		return nil, err
	}
	index := &AgentRunIndex{
		SchemaVersion:    1,
		RunID:            opts.Bundle.RunID,
		BundleID:         opts.Bundle.BundleID,
		StartTime:        opts.Now().UTC(),
		Models:           append([]ModelRef(nil), opts.Bundle.Models...),
		ReferenceModelID: opts.Bundle.ReferenceModelID,
		Status:           "completed",
	}
	prog := newRunProgress(opts.Progress, opts.Bundle.RunID, opts.Now, opts.Bundle.Models, cases)
	prog.runStart()
	canceled := false
	runPassed, runFailed, runInfra, runSkipped := 0, 0, 0, 0
	for modelIdx, model := range opts.Bundle.Models {
		prog.modelStart(model, modelIdx+1)
		modelPassed, modelFailed, modelInfra, modelSkipped := 0, 0, 0, 0
		for _, c := range cases {
			caseDir := filepath.Join(opts.RunDir, "cases", model.ModelID, filepath.FromSlash(c.ID))
			if err := os.MkdirAll(caseDir, 0o755); err != nil {
				return nil, err
			}
			for attemptNo := 1; attemptNo <= c.Repeat; attemptNo++ {
				if canceled || ctx.Err() != nil {
					canceled = true
					index.Status = "incomplete"
					break
				}
				prog.attemptStart(model, c, attemptNo)
				meta, err := runAgentOnlyAttempt(ctx, opts.Agent, opts.Now, model, c, caseDir, attemptNo)
				if err != nil {
					return nil, err
				}
				prog.attemptEnd(model, c, attemptNo, meta.Status, meta.Error, meta.DurationMS, meta.Turns, meta.Tokens.TotalTokens)
				// Agent 阶段的 completed 仅表示 Agent 正常结束，不代表通过隐藏 verifier。
				switch meta.Status {
				case "completed":
					modelPassed++
				case "fail":
					modelFailed++
				case "infra_error":
					modelInfra++
				case "skipped":
					modelSkipped++
				}
				if err := writeJSON(filepath.Join(caseDir, fmt.Sprintf("agent-attempt-%d.json", attemptNo)), meta); err != nil {
					return nil, err
				}
				if meta.Status == "infra_error" || meta.Status == "skipped" {
					index.Status = "incomplete"
				}
				if meta.Status == "skipped" {
					canceled = true
					break
				}
			}
		}
		prog.modelEnd(model, modelIdx+1, modelPassed, modelFailed, modelInfra, modelSkipped)
		runPassed += modelPassed
		runFailed += modelFailed
		runInfra += modelInfra
		runSkipped += modelSkipped
	}
	index.EndTime = opts.Now().UTC()
	prog.runEnd(index.Status, runPassed, runFailed, runInfra, runSkipped)
	if err := writeJSON(filepath.Join(opts.RunDir, "agent-run.json"), index); err != nil {
		return nil, err
	}
	return index, nil
}

// runAgentOnlyAttempt 执行一次 Agent 并复制工作区快照，不注入 verifier。
func runAgentOnlyAttempt(ctx context.Context, agent AgentRunner, now func() time.Time,
	model ModelRef, c Case, caseDir string, attemptNo int) (meta AgentAttemptMeta, retErr error) {
	attemptDir := filepath.Join(caseDir, fmt.Sprintf("attempt-%d", attemptNo))
	artifactDir := filepath.Join(attemptDir, "artifacts")
	metricsPath := filepath.Join(attemptDir, "metrics.jsonl")
	tracePath := filepath.Join(attemptDir, "trace.jsonl")
	meta = AgentAttemptMeta{
		Attempt:         attemptNo,
		Status:          "infra_error",
		CaseID:          c.ID,
		CaseContentHash: c.ContentHash,
		ModelID:         model.ModelID,
		MetricsFile:     metricsPath,
		TraceFile:       tracePath,
	}
	workDir, err := os.MkdirTemp("", "zoomclient-eval-agent-")
	if err != nil {
		meta.Error = err.Error()
		return meta, nil
	}
	defer func() {
		if cleanupErr := os.RemoveAll(workDir); cleanupErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("remove agent workdir: %w", cleanupErr))
		}
	}()
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		meta.Error = err.Error()
		return meta, nil
	}
	if err := copyTree(c.FixtureDir, workDir); err != nil {
		meta.Error = "copy fixture: " + err.Error()
		return meta, nil
	}
	if ctx.Err() != nil {
		meta.Status = "skipped"
		meta.Error = "run canceled before attempt"
		return meta, nil
	}

	attemptCtx, cancel := context.WithTimeout(ctx, c.Limits.Timeout.Duration)
	defer cancel()
	start := now()
	observation, runErr := runAgentSafely(attemptCtx, agent, AttemptRequest{
		Model:          model,
		Case:           c,
		Prompt:         c.Prompt,
		WorkDir:        workDir,
		ArtifactDir:    artifactDir,
		MetricsPath:    metricsPath,
		TracePath:      tracePath,
		MaxTurns:       c.Limits.MaxTurns,
		Timeout:        c.Limits.Timeout.Duration,
		PermissionMode: c.Policy.PermissionMode,
	})
	meta.DurationMS = now().Sub(start).Milliseconds()
	meta.StopReason = observation.StopReason
	meta.Turns = observation.Turns
	meta.ErrorKind = observation.ErrorKind

	metrics, metricsErr := SummarizeMetrics(metricsPath)
	if metricsErr == nil {
		if metrics.Turns > 0 {
			meta.Turns = metrics.Turns
		}
		meta.ToolCalls = metrics.ToolCalls
		meta.ToolErrors = metrics.ToolErrors
		meta.Tokens = sumTokens(metrics.Calls)
	} else {
		meta.Error = metricsErr.Error()
	}
	if _, traceErr := ReadTrace(tracePath); traceErr != nil {
		meta.Error = traceErr.Error()
		meta.Status = "infra_error"
		return meta, nil
	}

	switch {
	case runErr != nil:
		meta.Status = "infra_error"
		meta.Error = runErr.Error()
		return meta, nil
	case observation.StopReason == StopCanceled || ctx.Err() != nil:
		meta.Status = "skipped"
		meta.Error = "run canceled"
		return meta, nil
	case metricsErr != nil:
		meta.Status = "infra_error"
		meta.Error = metricsErr.Error()
		return meta, nil
	case observation.StopReason == StopError:
		if observation.ErrorKind == RunErrorInfra {
			meta.Status = "infra_error"
		} else {
			meta.Status = "fail"
		}
		meta.Error = observation.Error
		return meta, nil
	case observation.StopReason == StopTimeout || observation.StopReason == StopMaxTurns:
		meta.Status = "fail"
		meta.Error = "agent stopped: " + observation.StopReason
		return meta, nil
	case observation.StopReason != StopCompleted:
		meta.Status = "fail"
		meta.Error = "agent stopped: " + observation.StopReason
		return meta, nil
	}

	workspaceDir := filepath.Join(attemptDir, "workspace")
	if err := copyTree(workDir, workspaceDir); err != nil {
		meta.Status = "infra_error"
		meta.Error = "snapshot workspace: " + err.Error()
		return meta, nil
	}
	meta.Status = "completed"
	meta.WorkspacePresent = true
	return meta, nil
}
