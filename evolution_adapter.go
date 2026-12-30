package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"zoomClient/evolution"
	"zoomClient/evolutionruntime"
	"zoomClient/experience"
	"zoomClient/logger"
	"zoomClient/model"
	"zoomClient/permission"
	"zoomClient/prompt"
	"zoomClient/skills"
	"zoomClient/tools"
	"zoomClient/utils"

	"go.uber.org/zap"
)

var errEvolutionSnapshotMismatch = errors.New("evolution snapshot mismatch")

type evolutionBaseAssetSource struct {
	skillRegistry *skills.SkillRegistry
	toolRegistry  *tools.ToolRegister
	permitManager *permission.Manager
	preset        *model.Preset
}

type evolutionRuntimeDeps struct {
	WorkspaceDir        string
	Experience          *experience.Service
	ExperienceProjectID string
	BaseAssets          evolution.BaseAssetSource
	Store               evolution.VersionStore
	KillSwitch          evolution.KillSwitch
	Clock               evolution.Clock
}

type evolutionWallClock struct{}

type evolutionPermissionRuleFingerprint = evolutionruntime.PermissionRuleFingerprint

type evolutionSnapshotSkillVerification struct {
	path     string
	manifest skills.SkillManifest
	body     string
}

func evolutionConfigFromRaw(raw utils.EvolutionConfig) evolution.Config {
	return evolution.Config{
		Mode:               evolution.Mode(raw.Mode),
		TrustedRunnerIDs:   raw.TrustedRunnerIDs,
		TrustedVerifierIDs: raw.TrustedVerifierIDs,
		Gate: evolution.GatePolicy{
			MinCases:          raw.Gate.MinCases,
			EpisodesPerCase:   raw.Gate.EpisodesPerCase,
			MinSuccessDelta:   raw.Gate.MinSuccessDelta,
			Confidence:        raw.Gate.Confidence,
			BootstrapSamples:  raw.Gate.BootstrapSamples,
			MaxTokenRatio:     raw.Gate.MaxTokenRatio,
			MaxWallTimeRatio:  raw.Gate.MaxWallTimeRatio,
			MaxToolCallsRatio: raw.Gate.MaxToolCallsRatio,
		},
	}
}

func prepareEvolutionRuntime(
	ctx context.Context,
	rawExperience utils.ExperienceConfig,
	rawEvolution utils.EvolutionConfig,
	deps evolutionRuntimeDeps,
) (evolution.RuntimeSnapshot, bool) {
	if !evolutionRuntimeModeEnabled(rawExperience, rawEvolution) {
		return evolution.RuntimeSnapshot{}, false
	}
	if deps.Experience == nil {
		logEvolutionWarning("invalid_config")
		return evolution.RuntimeSnapshot{}, false
	}
	switch deps.Experience.Mode() {
	case experience.ModeObserve, experience.ModeEnabled:
	default:
		logEvolutionWarning("experience_off")
		return evolution.RuntimeSnapshot{}, false
	}
	if deps.ExperienceProjectID == "" {
		logEvolutionWarning("invalid_config")
		return evolution.RuntimeSnapshot{}, false
	}
	if deps.BaseAssets == nil {
		logEvolutionWarning("invalid_config")
		return evolution.RuntimeSnapshot{}, false
	}

	dataRoot, err := experience.ResolveDataDir(deps.WorkspaceDir, rawExperience.Dir)
	if err != nil {
		logEvolutionWarning(evolutionWarningCategory(err, "io_failed"))
		return evolution.RuntimeSnapshot{}, false
	}

	store := deps.Store
	if store == nil {
		store = evolution.NewFileVersionStore(dataRoot)
	}
	killSwitch := deps.KillSwitch
	if killSwitch == nil {
		killSwitch = evolution.NewFileKillSwitch(dataRoot)
	}
	clock := deps.Clock
	if clock == nil {
		clock = evolutionWallClock{}
	}

	service, err := evolution.NewService(
		evolutionConfigFromRaw(rawEvolution),
		deps.ExperienceProjectID,
		evolution.ServiceDependencies{
			Store:      store,
			Experience: deps.Experience,
			BaseAssets: deps.BaseAssets,
			Clock:      clock,
			KillSwitch: killSwitch,
		},
	)
	if err != nil {
		logEvolutionWarning(evolutionWarningCategory(err, "invalid_config"))
		return evolution.RuntimeSnapshot{}, false
	}

	snapshot, err := evolution.PrepareRuntimeSnapshot(ctx, dataRoot, service)
	if err != nil {
		logEvolutionWarning(evolutionWarningCategory(err, "snapshot_failed"))
		return evolution.RuntimeSnapshot{}, false
	}
	return snapshot, true
}

func applyEvolutionRuntime(
	baseDirs []string,
	baseRegistry *skills.SkillRegistry,
	promptBuilder *prompt.SystemPromptBuilder,
	snapshot evolution.RuntimeSnapshot,
	valid bool,
) (*skills.SkillRegistry, string) {
	if !valid || evolutionSnapshotIsZero(snapshot) {
		clearEvolutionGuidance(promptBuilder)
		return baseRegistry, experiencePolicyVersion
	}
	if baseRegistry == nil {
		logEvolutionWarning("snapshot_failed")
		clearEvolutionGuidance(promptBuilder)
		return nil, experiencePolicyVersion
	}

	expectedSnapshotSkills, err := evolutionVerifySnapshotSkills(snapshot)
	if err != nil {
		logEvolutionWarning("snapshot_failed")
		clearEvolutionGuidance(promptBuilder)
		return baseRegistry, experiencePolicyVersion
	}

	dirs := make([]string, len(baseDirs), len(baseDirs)+1)
	copy(dirs, baseDirs)
	dirs = append(dirs, snapshot.SkillDir)

	registry, err := skills.NewSkillRegistryMulti(dirs)
	if err != nil {
		logEvolutionWarning(evolutionWarningCategory(err, "snapshot_failed"))
		clearEvolutionGuidance(promptBuilder)
		return baseRegistry, experiencePolicyVersion
	}
	actualSnapshotSkills, err := evolutionVerifySnapshotSkills(snapshot)
	if err != nil ||
		!evolutionRegistryMatchesVerifiedSnapshot(
			baseRegistry,
			registry,
			actualSnapshotSkills,
		) ||
		!reflect.DeepEqual(expectedSnapshotSkills, actualSnapshotSkills) {
		logEvolutionWarning("snapshot_failed")
		clearEvolutionGuidance(promptBuilder)
		return baseRegistry, experiencePolicyVersion
	}
	if promptBuilder != nil {
		promptBuilder.SetEvolutionGuidance(
			snapshot.VersionID,
			snapshot.PromptAssetSHA256,
			snapshot.PromptGuidance,
		)
	}
	return registry, snapshot.VersionID
}

func evolutionVerifySnapshotSkills(
	snapshot evolution.RuntimeSnapshot,
) (map[string]evolutionSnapshotSkillVerification, error) {
	if snapshot.VersionID == "" ||
		snapshot.SkillDir == "" ||
		len(snapshot.ArtifactHashes) == 0 {
		return nil, errEvolutionSnapshotMismatch
	}

	expectedHashes := make([]string, 0, len(snapshot.ArtifactHashes))
	promptHashFound := snapshot.PromptAssetSHA256 == ""
	for _, hash := range snapshot.ArtifactHashes {
		if !promptHashFound && hash == snapshot.PromptAssetSHA256 {
			promptHashFound = true
			continue
		}
		expectedHashes = append(expectedHashes, hash)
	}
	if !promptHashFound {
		return nil, errEvolutionSnapshotMismatch
	}

	rootInfo, err := os.Lstat(snapshot.SkillDir)
	if err != nil ||
		rootInfo.Mode()&os.ModeSymlink != 0 ||
		!rootInfo.IsDir() {
		return nil, errEvolutionSnapshotMismatch
	}
	entries, err := os.ReadDir(snapshot.SkillDir)
	if err != nil {
		return nil, errEvolutionSnapshotMismatch
	}

	verified := make(
		map[string]evolutionSnapshotSkillVerification,
		len(entries),
	)
	actualHashes := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if err := skills.ValidateSkillName(name); err != nil {
			return nil, errEvolutionSnapshotMismatch
		}
		skillDir := filepath.Join(snapshot.SkillDir, name)
		skillInfo, err := os.Lstat(skillDir)
		if err != nil ||
			skillInfo.Mode()&os.ModeSymlink != 0 ||
			!skillInfo.IsDir() {
			return nil, errEvolutionSnapshotMismatch
		}
		children, err := os.ReadDir(skillDir)
		if err != nil ||
			len(children) != 1 ||
			children[0].Name() != "SKILL.md" {
			return nil, errEvolutionSnapshotMismatch
		}

		path := filepath.Join(skillDir, "SKILL.md")
		fileInfo, err := os.Lstat(path)
		if err != nil ||
			fileInfo.Mode()&os.ModeSymlink != 0 ||
			!fileInfo.Mode().IsRegular() {
			return nil, errEvolutionSnapshotMismatch
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, errEvolutionSnapshotMismatch
		}
		afterRead, err := os.Lstat(path)
		if err != nil ||
			afterRead.Mode()&os.ModeSymlink != 0 ||
			!os.SameFile(fileInfo, afterRead) {
			return nil, errEvolutionSnapshotMismatch
		}

		sum := sha256.Sum256(raw)
		actualHashes = append(actualHashes, hex.EncodeToString(sum[:]))
		manifest, body, err := skills.ParseSkillContent(string(raw))
		if err != nil || manifest.Name != name {
			return nil, errEvolutionSnapshotMismatch
		}
		verified[name] = evolutionSnapshotSkillVerification{
			path:     path,
			manifest: manifest,
			body:     body,
		}
	}

	sort.Strings(expectedHashes)
	sort.Strings(actualHashes)
	if !reflect.DeepEqual(actualHashes, expectedHashes) {
		return nil, errEvolutionSnapshotMismatch
	}
	return verified, nil
}

func evolutionRegistryMatchesVerifiedSnapshot(
	baseRegistry *skills.SkillRegistry,
	registry *skills.SkillRegistry,
	verified map[string]evolutionSnapshotSkillVerification,
) bool {
	if baseRegistry == nil || registry == nil {
		return false
	}

	expectedNames := make(map[string]struct{}, baseRegistry.Count()+len(verified))
	for _, name := range baseRegistry.Names() {
		expectedNames[name] = struct{}{}
	}
	for name := range verified {
		expectedNames[name] = struct{}{}
	}
	names := make([]string, 0, len(expectedNames))
	for name := range expectedNames {
		names = append(names, name)
	}
	sort.Strings(names)
	if !reflect.DeepEqual(registry.Names(), names) {
		return false
	}

	for _, name := range names {
		document, ok := registry.Get(name)
		if !ok {
			return false
		}
		if expected, isSnapshot := verified[name]; isSnapshot {
			if filepath.Clean(document.Path) != filepath.Clean(expected.path) ||
				document.Manifest.Name != name ||
				!reflect.DeepEqual(document.Manifest, expected.manifest) ||
				document.Body != expected.body {
				return false
			}
			continue
		}
		baseDocument, ok := baseRegistry.Get(name)
		if !ok || !reflect.DeepEqual(document, baseDocument) {
			return false
		}
	}
	return true
}

func evolutionRuntimeModeEnabled(
	rawExperience utils.ExperienceConfig,
	rawEvolution utils.EvolutionConfig,
) bool {
	if strings.ToLower(strings.TrimSpace(rawEvolution.Mode)) != string(evolution.ModeEvaluate) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(rawExperience.Mode)) {
	case string(experience.ModeObserve), string(experience.ModeEnabled):
		return true
	default:
		return false
	}
}

func evolutionSnapshotIsZero(snapshot evolution.RuntimeSnapshot) bool {
	return snapshot.VersionID == "" &&
		snapshot.ProjectIDHash == "" &&
		snapshot.PromptGuidance == "" &&
		snapshot.PromptAssetSHA256 == "" &&
		snapshot.SkillDir == "" &&
		len(snapshot.ArtifactHashes) == 0
}

func clearEvolutionGuidance(builder *prompt.SystemPromptBuilder) {
	if builder != nil {
		builder.SetEvolutionGuidance("", "", "")
	}
}

func (evolutionWallClock) Now() time.Time {
	return time.Now().UTC()
}

func evolutionWarningCategory(err error, fallback string) string {
	switch {
	case errors.Is(err, experience.ErrScopeRejected):
		return "scope_rejected"
	case errors.Is(err, evolution.ErrKillSwitch),
		errors.Is(err, experience.ErrKillSwitch):
		return "kill_switch"
	case errors.Is(err, evolution.ErrStale):
		return "stale"
	case errors.Is(err, evolution.ErrCorruptStore),
		errors.Is(err, experience.ErrCorruptStore):
		return "store_corrupt"
	case errors.Is(err, evolution.ErrStoreBusy),
		errors.Is(err, experience.ErrStoreBusy):
		return "store_busy"
	case errors.Is(err, evolution.ErrNotFound),
		errors.Is(err, experience.ErrNotFound):
		return "not_found"
	case errors.Is(err, evolution.ErrInvalidConfig),
		errors.Is(err, experience.ErrInvalidConfig):
		return "invalid_config"
	case errors.Is(err, evolution.ErrDisabled),
		errors.Is(err, experience.ErrDisabled):
		return "experience_off"
	case errors.Is(err, evolution.ErrIO),
		errors.Is(err, experience.ErrIO):
		return "io_failed"
	default:
		if fallback == "" {
			return "internal_error"
		}
		return fallback
	}
}

func logEvolutionWarning(category string) {
	switch category {
	case "invalid_config",
		"experience_off",
		"kill_switch",
		"stale",
		"store_corrupt",
		"store_busy",
		"io_failed",
		"not_found",
		"scope_rejected",
		"snapshot_failed",
		"internal_error":
	default:
		category = "internal_error"
	}
	if logger.Log == nil {
		return
	}
	logger.Log.Warn("evolution warning", zap.String("category", category))
}

func buildBaseFingerprint(
	ctx context.Context,
	skillRegistry *skills.SkillRegistry,
	toolRegistry *tools.ToolRegister,
	permitManager *permission.Manager,
	preset *model.Preset,
) (evolution.BaseFingerprint, []evolution.PublicAssetInfo, error) {
	return evolutionruntime.BuildBaseFingerprint(
		ctx,
		skillRegistry,
		toolRegistry,
		permitManager,
		preset,
	)
}

func (s *evolutionBaseAssetSource) LoadBaseAssets(
	ctx context.Context,
) (evolution.BaseAssetSnapshot, error) {
	var shared *evolutionruntime.BaseAssetSource
	if s != nil {
		shared = &evolutionruntime.BaseAssetSource{
			SkillRegistry: s.skillRegistry,
			ToolRegistry:  s.toolRegistry,
			PermitManager: s.permitManager,
			Preset:        s.preset,
		}
	}
	return shared.LoadBaseAssets(ctx)
}

func evolutionPermissionPolicySHA256(manager *permission.Manager) (string, error) {
	return evolutionruntime.PermissionPolicySHA256(manager)
}

func evolutionPermissionRulesFingerprint(
	rules []permission.Rule,
) []evolutionPermissionRuleFingerprint {
	return evolutionruntime.PermissionRulesFingerprint(rules)
}

func evolutionRedactPermissionCredentialValues(value string) string {
	return evolutionruntime.RedactPermissionCredentialValues(value)
}

func evolutionModelIdentitySHA256(preset *model.Preset) (string, error) {
	return evolutionruntime.ModelIdentitySHA256(preset)
}
