package main

import (
	"context"
	"errors"
	"strings"

	"zoomClient/experience"
	"zoomClient/logger"
	"zoomClient/prompt"
	"zoomClient/utils"

	"go.uber.org/zap"
)

const (
	experiencePolicyVersion         = "l1-v1"
	experienceDefaultMaxPromptBytes = 2048
)

// experienceConfigFromRaw converts the raw YAML config into the experience
// package config without validating numeric, directory, or ProjectID contract
// values here. Only mode normalization happens at this boundary so off/unknown
// values can be short-circuited before any resolution or filesystem work.
func experienceConfigFromRaw(raw utils.ExperienceConfig) experience.Config {
	return experience.Config{
		Mode:           resolveExperienceAdapterMode(raw.Mode),
		Dir:            raw.Dir,
		RetentionDays:  raw.RetentionDays,
		TopK:           raw.TopK,
		MaxPromptBytes: raw.MaxPromptBytes,
		ProjectID:      raw.ProjectID,
	}
}

func resolveExperienceAdapterMode(raw string) experience.Mode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(experience.ModeObserve):
		return experience.ModeObserve
	case string(experience.ModeEnabled):
		return experience.ModeEnabled
	default:
		return experience.ModeOff
	}
}

// initializeExperienceService builds the L1 service for application startup.
// Off/unknown modes construct the no-op service directly and never resolve a
// ProjectID or inspect Git, paths, files, or the kill switch. Observe/enabled
// resolve the ProjectID first and then construct the service. Any startup
// configuration, scope, or resolution error is logged only as a fixed category
// and leaves the service nil so the base Agent continues normally.
func initializeExperienceService(workspaceDir string, raw utils.ExperienceConfig) (*experience.Service, string) {
	cfg := experienceConfigFromRaw(raw)
	if cfg.Mode != experience.ModeObserve && cfg.Mode != experience.ModeEnabled {
		svc, err := experience.NewService(cfg, experience.Dependencies{})
		if err != nil {
			logExperienceWarning("init_failed")
			return nil, ""
		}
		return svc, ""
	}

	projectID, err := experience.ResolveProjectID(workspaceDir, cfg.ProjectID)
	if err != nil {
		logExperienceWarning(experienceWarningCategory(err, "init_failed"))
		return nil, ""
	}
	cfg.ProjectID = projectID

	svc, err := experience.NewService(cfg, experience.Dependencies{WorkspaceDir: workspaceDir})
	if err != nil {
		logExperienceWarning(experienceWarningCategory(err, "init_failed"))
		return nil, ""
	}
	return svc, projectID
}

func experienceWarningCategory(err error, fallback string) string {
	switch {
	case errors.Is(err, experience.ErrCorruptStore):
		return "store_corrupt"
	case errors.Is(err, experience.ErrStoreBusy):
		return "store_busy"
	case errors.Is(err, experience.ErrScopeRejected):
		return "scope_rejected"
	case errors.Is(err, experience.ErrKillSwitch):
		return "kill_switch"
	case errors.Is(err, experience.ErrInvalidQuery):
		return "query_invalid"
	case errors.Is(err, experience.ErrIO):
		return "io_failed"
	case errors.Is(err, experience.ErrInvalidConfig):
		return "invalid_config"
	case errors.Is(err, experience.ErrNotFound):
		return "not_found"
	case errors.Is(err, experience.ErrIDConflict):
		return "id_conflict"
	case errors.Is(err, experience.ErrInvalidCapture):
		return "invalid_capture"
	case errors.Is(err, experience.ErrSensitiveData):
		return "sensitive_data"
	case errors.Is(err, experience.ErrDisabled):
		return "disabled"
	default:
		if fallback == "" {
			return "internal_error"
		}
		return fallback
	}
}

// logExperienceWarning emits only a fixed event name and a fixed category.
// It never receives or logs raw errors, task text, hits, paths, IDs, or secrets.
func logExperienceWarning(category string) {
	if logger.Log == nil {
		return
	}
	if category == "" {
		category = "internal_error"
	}
	logger.Log.Warn("experience warning", zap.String("category", category))
}

// prepareExperienceReminder runs before agentLoop and injects at most one
// OneShot experience reminder for enabled mode. Off, observe, nil inputs,
// empty hits, and Recall/Render failures never alter the base payload.
func prepareExperienceReminder(ctx context.Context, s *AgentSession, taskText string) {
	if ctx == nil || s == nil || s.Experience == nil || s.Pipeline == nil {
		return
	}
	if s.Experience.Mode() != experience.ModeEnabled {
		return
	}

	hits, err := s.Experience.Recall(ctx, experience.Query{
		ProjectID: s.ExperienceProjectID,
		Query:     taskText,
	})
	if err != nil {
		logExperienceWarning(experienceWarningCategory(err, "recall_failed"))
		return
	}
	if len(hits) == 0 {
		return
	}

	maxPromptBytes := experienceDefaultMaxPromptBytes
	if s.Cfg != nil && s.Cfg.Experience.MaxPromptBytes != 0 {
		maxPromptBytes = s.Cfg.Experience.MaxPromptBytes
	}
	rendered := experience.RenderPromptSection(hits, maxPromptBytes)
	if rendered == "" {
		return
	}

	s.Pipeline.AddReminder(prompt.Reminder{
		Content: rendered,
		Source:  "experience",
		OneShot: true,
	})
}
