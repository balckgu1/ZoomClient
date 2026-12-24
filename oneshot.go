//go:build !desktop

// oneshot.go
//
// 非交互单发模式：用 -prompt 直接执行一段指令到底后退出。
// 复用 eval 的真实 agent loop（runEvalAgentAttempt），跳过 REPL / Web。
// 用于 Harbor 等评测引擎将 ZoomClient 作为 Installed agent 调用，
// 也适用于 CI 与自动化脚本中的无头执行。
package main

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"zoomClient/clients"
	"zoomClient/eval"
	"zoomClient/logger"
	"zoomClient/model"
	"zoomClient/prompt"
	"zoomClient/utils"

	"go.uber.org/zap"
)

// runOneshot 以非交互方式执行单条 prompt，返回进程退出码。
// 成功（StopCompleted）返回 0；benchmark 下预算耗尽也返回 0，让 verifier 继续；其余真实错误返回非 0。
func runOneshot(ctx context.Context, flags cliFlags, cfg utils.Config, registry *model.Registry) int {
	client, modelName, err := resolveClient(registry, flags.ModelType)
	if err != nil {
		logger.Log.Error("oneshot: resolve client failed", zap.Error(err))
		return 2
	}

	workDir := flags.WorkDir
	if workDir == "" {
		workDir, err = os.Getwd()
		if err != nil {
			logger.Log.Error("oneshot: get cwd failed", zap.Error(err))
			return 2
		}
	}

	// 单发产物（trace / metrics）落到 workDir 下的 .oneshot 目录。
	artifactDir := filepath.Join(workDir, ".oneshot")
	maxTurns := flags.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 300
	}
	permMode := flags.PermissionMode
	if permMode == "" {
		permMode = "root"
	}
	timeout := flags.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Hour
	}
	profile := prompt.ProfileHeadless
	if flags.Benchmark {
		profile = prompt.ProfileBenchmark
	}

	req := eval.AttemptRequest{
		Model:          eval.ModelRef{ModelID: flags.ModelType, Preset: flags.ModelType},
		Prompt:         flags.Prompt,
		WorkDir:        workDir,
		ArtifactDir:    artifactDir,
		MetricsPath:    filepath.Join(artifactDir, "metrics.jsonl"),
		TracePath:      filepath.Join(artifactDir, "trace.jsonl"),
		MaxTurns:       maxTurns,
		Timeout:        timeout,
		PermissionMode: permMode,
		Profile:        profile,
	}

	obs := runEvalAgentAttemptWithClient(ctx, cfg, req, client, modelName)
	if obs.Error != "" {
		logger.Log.Error("oneshot: run failed",
			zap.String("stop_reason", obs.StopReason),
			zap.String("error", obs.Error))
		return 1
	}
	if obs.StopReason != eval.StopCompleted {
		// benchmark 的时间/轮次预算是正常终止，让 Harbor verifier 继续评分。
		if flags.Benchmark && (obs.StopReason == eval.StopMaxTurns || obs.StopReason == eval.StopTimeout) {
			logger.Log.Warn("oneshot: benchmark budget exhausted, allowing verifier to run",
				zap.String("stop_reason", obs.StopReason),
				zap.Int("turns", obs.Turns))
			return 0
		}
		logger.Log.Warn("oneshot: not completed",
			zap.String("stop_reason", obs.StopReason),
			zap.Int("turns", obs.Turns))
		return 1
	}
	logger.Log.Info("oneshot: completed", zap.Int("turns", obs.Turns))
	return 0
}

// runEvalAgentAttemptWithClient 用已构建的 client 调用真实 agent loop。
// 与 newEvalAgentRunner 的区别在于直接注入 client，无需再走 registry。
func runEvalAgentAttemptWithClient(ctx context.Context, cfg utils.Config,
	req eval.AttemptRequest, client clients.ChatClient, modelName string) eval.RunObservation {
	obs, err := runEvalAgentAttempt(ctx, cfg, req, client, modelName, nil)
	if err != nil {
		return eval.RunObservation{
			StopReason: eval.StopError,
			Error:      err.Error(),
			ErrorKind:  eval.RunErrorInfra,
		}
	}
	return obs
}
