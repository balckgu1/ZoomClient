package evolution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"zoomClient/experience"
)

const (
	maxPublicTaskBytes        = 64 << 10
	maxPublicListValueBytes   = 256
	maxExperienceSummary      = 512
	maxFinalAnswerDigest      = 2048
	maxLessonText             = 512
	maxProposalDevCases       = 10000
	maxProposalCaseListValues = 1024
	maxProposalPublicAssets   = 4096
	maxProposalRequestBytes   = 8 << 20
)

var (
	publicTaskClassRe          = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	publicPathFreeIdentifierRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	publicAssetNameRe          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	hiddenProposalMarkers      = []string{
		"d_promo/private/",
		"d_final/private/",
		"hidden-verifier.py",
		"hidden_tests/private_cases.json",
		"private_cases.json",
		"tools.toolregister",
		"tools/toolregister",
		"subagent.subagent",
		"subagent/subagent",
		"raw_tool_output",
		"reasoningcontent",
		"reasoning_content",
	}
)

// ProposalDraft is the only caller-supplied Propose input. All visible content
// is reloaded from the bound project and typed sources by Service.
type ProposalDraft struct {
	EvidenceIDs       []string `json:"evidence_ids"`
	DevDatasetID      string   `json:"dev_dataset_id"`
	DevDatasetVersion string   `json:"dev_dataset_version"`
}

// DevDatasetSnapshot is a strongly typed dev-only source result.
type DevDatasetSnapshot struct {
	Ref   DatasetRef
	Cases []DevCaseView
}

// DevDatasetSource reloads a dev dataset reference and its public case views.
type DevDatasetSource interface {
	LoadDevDataset(ctx context.Context, id, version string) (DevDatasetSnapshot, error)
}

// BaseAssetSnapshot contains current base fingerprints and public asset info.
type BaseAssetSnapshot struct {
	Fingerprint BaseFingerprint
	Assets      []PublicAssetInfo
}

// BaseAssetSource reloads current base asset metadata and fingerprints.
type BaseAssetSource interface {
	LoadBaseAssets(ctx context.Context) (BaseAssetSnapshot, error)
}

// ExperienceReader is the narrow L1 capability consumed by evolution.Service.
// *experience.Service satisfies it directly.
type ExperienceReader interface {
	Get(ctx context.Context, projectID string, ids []string) ([]experience.Record, error)
	Mode() experience.Mode
}

type controlPlaneExperienceReader interface {
	InspectRecords(
		ctx context.Context,
		projectID string,
		ids []string,
	) ([]experience.Record, error)
}

type controlPlaneEvidenceUnavailableError struct {
	err error
}

func (e *controlPlaneEvidenceUnavailableError) Error() string {
	return e.err.Error()
}

func (e *controlPlaneEvidenceUnavailableError) Unwrap() error {
	return e.err
}

// Clock supplies deterministic time to the Service.
type Clock interface {
	Now() time.Time
}

// KillSwitch reports whether forward evolution mutations are blocked.
type KillSwitch interface {
	Active() (bool, error)
}

// ServiceDependencies are the injectable collaborators of Service.
type ServiceDependencies struct {
	Store       VersionStore
	Experience  ExperienceReader
	Proposer    Proposer
	DevDatasets DevDatasetSource
	BaseAssets  BaseAssetSource
	Clock       Clock
	KillSwitch  KillSwitch
}

// Service is bound to one validated project identity and rebuilds every
// Proposer-visible input on each call.
type Service struct {
	cfg                   Config // Canonical configured values, including reserved promote provenance.
	configuredModeUnknown bool   // Whether the configured input was unrecognized and normalized to disabled.
	mode                  Mode   // Fail-closed runtime mode.
	projectID             string
	projectHash           string
	store                 VersionStore
	experience            ExperienceReader
	proposer              Proposer
	devDatasets           DevDatasetSource
	baseAssets            BaseAssetSource
	clock                 Clock
	killSwitch            KillSwitch
}

// NewService constructs a project-bound Service. Disabled, unknown, and
// reserved promote modes are runtime no-ops for forward mutations while
// retaining injected dependencies for explicit recovery and diagnostic APIs.
// A configured promote mode remains canonical in cfg for EffectiveMode.
func NewService(
	cfg Config,
	projectID string,
	deps ServiceDependencies,
) (*Service, error) {
	normalized, err := normalizeEvolutionConfig(cfg)
	if err != nil {
		return nil, err
	}
	configuredMode, configuredModeValid := normalizeConfiguredModeWithValidity(
		normalized.Mode,
	)
	normalized.Mode = configuredMode
	service := &Service{
		cfg:                   normalized,
		configuredModeUnknown: !configuredModeValid,
		mode:                  ModeDisabled,
		store:                 deps.Store,
		experience:            deps.Experience,
		proposer:              deps.Proposer,
		devDatasets:           deps.DevDatasets,
		baseAssets:            deps.BaseAssets,
		clock:                 deps.Clock,
		killSwitch:            deps.KillSwitch,
	}
	if configuredMode != ModeEvaluate {
		if validateEvolutionProjectID(projectID) == nil {
			service.projectID = projectID
			service.projectHash = experience.HashProjectID(projectID)
		}
		return service, nil
	}
	if err := validateEvolutionProjectID(projectID); err != nil {
		return nil, err
	}
	service.mode = ModeEvaluate
	service.projectID = projectID
	service.projectHash = experience.HashProjectID(projectID)
	return service, nil
}

func normalizeConfiguredModeWithValidity(mode Mode) (Mode, bool) {
	switch Mode(strings.ToLower(strings.TrimSpace(string(mode)))) {
	case ModeDisabled:
		return ModeDisabled, true
	case ModeEvaluate:
		return ModeEvaluate, true
	case ModePromote:
		return ModePromote, true
	default:
		return ModeDisabled, false
	}
}

func validateEvolutionProjectID(projectID string) error {
	if projectID == "" || !utf8.ValidString(projectID) || len(projectID) > maxIdentifierBytes ||
		strings.EqualFold(projectID, "all") || strings.EqualFold(projectID, "global") ||
		containsSecret(projectID) || containsForbiddenBoundary(projectID) {
		return fmt.Errorf("%w: project id", ErrInvalidConfig)
	}
	for _, r := range projectID {
		if r == 0 || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: project id", ErrInvalidConfig)
		}
		switch r {
		case '*', '?', '[', ']', '{', '}':
			return fmt.Errorf("%w: project id", ErrInvalidConfig)
		}
	}
	return nil
}

const (
	effectiveModeReasonOK                            = "ok"
	effectiveModeReasonExperienceOff                 = "experience_off"
	effectiveModeReasonKillSwitch                    = "kill_switch"
	effectiveModeReasonAutomaticPromotionUnavailable = "automatic_promotion_unavailable"
	effectiveModeReasonInvalidConfig                 = "invalid_config"
)

// EffectiveMode reports the fail-closed runtime mode and its fixed reason code.
// Configured mode classifications are returned as data; context and dependency
// failures return fixed errors, except an active kill switch, which is itself a
// valid fail-closed result.
func (s *Service) EffectiveMode(
	ctx context.Context,
) (EffectiveMode, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return EffectiveMode{}, err
	}
	if s == nil {
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonInvalidConfig,
		}, fmt.Errorf("%w: effective mode service", ErrInvalidConfig)
	}
	if s.configuredModeUnknown {
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonInvalidConfig,
		}, nil
	}
	switch s.cfg.Mode {
	case ModeDisabled:
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonExperienceOff,
		}, nil
	case ModePromote:
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonAutomaticPromotionUnavailable,
		}, nil
	case ModeEvaluate:
	default:
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonInvalidConfig,
		}, nil
	}

	if s.killSwitch == nil {
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonKillSwitch,
		}, fmt.Errorf("%w: kill switch dependency", ErrInvalidConfig)
	}
	active, err := s.killSwitch.Active()
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EffectiveMode{}, contextErr
	}
	if contextErr := mapContextError(err); contextErr != nil {
		return EffectiveMode{}, contextErr
	}
	if err != nil {
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonKillSwitch,
		}, fmt.Errorf("%w: evolution kill switch", ErrKillSwitch)
	}
	if active {
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonKillSwitch,
		}, nil
	}

	if s.experience == nil {
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonInvalidConfig,
		}, fmt.Errorf("%w: experience dependency", ErrInvalidConfig)
	}
	mode := s.experience.Mode()
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EffectiveMode{}, contextErr
	}
	switch mode {
	case experience.ModeObserve, experience.ModeEnabled:
		return EffectiveMode{
			Mode:       ModeEvaluate,
			ReasonCode: effectiveModeReasonOK,
		}, nil
	case experience.ModeOff:
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonExperienceOff,
		}, nil
	default:
		return EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: effectiveModeReasonInvalidConfig,
		}, fmt.Errorf("%w: experience mode", ErrInvalidConfig)
	}
}

// Propose reloads project-visible inputs, calls the Proposer once, replaces all
// server-owned Candidate fields, rechecks active parent/evidence, and delegates
// the final parent CAS to VersionStore.SaveCandidate.
func (s *Service) Propose(
	ctx context.Context,
	draft ProposalDraft,
) (Candidate, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	if s == nil || s.mode != ModeEvaluate {
		return Candidate{}, fmt.Errorf("%w: propose disabled", ErrDisabled)
	}
	if err := s.requireProposeDependencies(); err != nil {
		return Candidate{}, err
	}
	if err := s.checkExperienceMode(ctx); err != nil {
		return Candidate{}, err
	}
	proposerMetadata, err := validateProposerIdentity(s.proposer)
	if err != nil {
		return Candidate{}, err
	}
	if err = s.checkKillSwitch(ctx); err != nil {
		return Candidate{}, err
	}

	normalized, err := normalizeProposalDraft(draft)
	if err != nil {
		return Candidate{}, err
	}
	now, err := s.currentTime()
	if err != nil {
		return Candidate{}, err
	}
	baseSnapshot, err := s.loadBaseSnapshot(ctx)
	if err != nil {
		return Candidate{}, err
	}
	parentVersionID, activeVersion, err := s.loadActiveVersion(ctx, true)
	if err != nil {
		return Candidate{}, err
	}
	evidence, err := s.loadEvidence(ctx, normalized.EvidenceIDs, now, false)
	if err != nil {
		return Candidate{}, err
	}
	devSnapshot, err := s.loadDevSnapshot(
		ctx,
		normalized.DevDatasetID,
		normalized.DevDatasetVersion,
	)
	if err != nil {
		return Candidate{}, err
	}

	request := ProposalRequest{
		ProjectIDHash:   s.projectHash,
		ParentVersionID: parentVersionID,
		Evidence:        evidence,
		DevCases:        devSnapshot.Cases,
		BaseFingerprint: baseSnapshot.Fingerprint,
		BaseAssets:      baseSnapshot.Assets,
		ActiveVersion:   activeVersion,
	}
	if err = validateProposalRequestShape(request); err != nil {
		return Candidate{}, err
	}
	requestSHA, err := proposalRequestSHA256(request)
	if err != nil {
		return Candidate{}, err
	}
	if err = checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	if err = s.checkKillSwitch(ctx); err != nil {
		return Candidate{}, err
	}

	raw, err := s.proposer.Propose(ctx, cloneProposalRequest(request))
	if err != nil {
		if contextErr := checkExecutionContext(ctx); contextErr != nil {
			return Candidate{}, contextErr
		}
		return Candidate{}, sanitizeProposerError(err)
	}
	if err = checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	if err = validateCandidateProposerMetadata(proposerMetadata, raw); err != nil {
		return Candidate{}, err
	}

	candidate, err := FinalizeCandidate(Candidate{
		SchemaVersion:         candidateSchemaVersion,
		ProjectIDHash:         s.projectHash,
		CreatedAt:             now,
		ParentVersionID:       request.ParentVersionID,
		ProposerModel:         raw.ProposerModel,
		ProposerPromptVersion: raw.ProposerPromptVersion,
		ProposalRequestSHA256: requestSHA,
		EvidenceIDs:           append([]string(nil), normalized.EvidenceIDs...),
		Diagnosis:             raw.Diagnosis,
		ExpectedEffect:        raw.ExpectedEffect,
		Artifacts:             raw.Artifacts,
		CandidateFingerprint: CandidateFingerprint{
			Base:             request.BaseFingerprint,
			DevDatasetSHA256: devSnapshot.Ref.SHA256,
		},
	})
	if err != nil {
		return Candidate{}, err
	}
	if err = ValidateCandidate(candidate); err != nil {
		return Candidate{}, err
	}

	if err = checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	if err = s.checkKillSwitch(ctx); err != nil {
		return Candidate{}, err
	}
	currentParent, _, err := s.loadActiveVersion(ctx, false)
	if err != nil {
		return Candidate{}, err
	}
	if currentParent != request.ParentVersionID {
		return Candidate{}, fmt.Errorf("%w: active parent changed", ErrStale)
	}
	preSaveNow, err := s.currentTime()
	if err != nil {
		return Candidate{}, err
	}
	recheckedEvidence, err := s.loadEvidence(
		ctx,
		normalized.EvidenceIDs,
		preSaveNow,
		true,
	)
	if err != nil {
		return Candidate{}, err
	}
	if !reflect.DeepEqual(recheckedEvidence, evidence) {
		return Candidate{}, classifyError(
			fmt.Errorf("%w: evidence changed", ErrStale),
			ErrorClassStaleEvidence,
		)
	}
	recheckedBase, err := s.loadBaseSnapshot(ctx)
	if err != nil {
		return Candidate{}, err
	}
	if !reflect.DeepEqual(recheckedBase, baseSnapshot) {
		return Candidate{}, fmt.Errorf("%w: base assets changed", ErrStale)
	}
	recheckedDev, err := s.loadDevSnapshot(
		ctx,
		normalized.DevDatasetID,
		normalized.DevDatasetVersion,
	)
	if err != nil {
		return Candidate{}, err
	}
	if !reflect.DeepEqual(recheckedDev, devSnapshot) {
		return Candidate{}, fmt.Errorf("%w: dev dataset changed", ErrStale)
	}
	if err := checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return Candidate{}, err
	}
	saveErr := s.store.SaveCandidate(ctx, s.projectHash, candidate)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return Candidate{}, contextErr
	}
	if saveErr != nil {
		return Candidate{}, mapVersionStoreError("save candidate", saveErr)
	}
	return candidate, nil
}

// ValidateCandidate is the Service-level counterpart to the package-level
// ValidateCandidate primitive. It first verifies the finalized object, then
// requires the bound project, current active parent, and active same-project
// evidence.
func (s *Service) ValidateCandidate(ctx context.Context, candidate Candidate) error {
	if err := checkExecutionContext(ctx); err != nil {
		return err
	}
	if s == nil || s.mode != ModeEvaluate {
		return fmt.Errorf("%w: validate disabled", ErrDisabled)
	}
	if err := s.checkExperienceMode(ctx); err != nil {
		return err
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return err
	}
	if s.store == nil || s.clock == nil {
		return fmt.Errorf("%w: validation dependency", ErrInvalidConfig)
	}
	if err := ValidateCandidate(candidate); err != nil {
		return err
	}
	if candidate.ProjectIDHash != s.projectHash {
		return fmt.Errorf("%w: candidate project", ErrInvalidCandidate)
	}
	now, err := s.currentTime()
	if err != nil {
		return err
	}
	parentVersionID, _, err := s.loadActiveVersion(ctx, false)
	if err != nil {
		return err
	}
	if candidate.ParentVersionID != parentVersionID {
		return fmt.Errorf("%w: candidate parent", ErrStale)
	}
	if _, err := s.loadEvidence(ctx, candidate.EvidenceIDs, now, false); err != nil {
		return err
	}
	return nil
}

// GateRawReport loads one imported promotion report, computes its deterministic
// gate decision, and persists the stored evaluation report. A promoted report
// also materializes its content-addressed Version.
func (s *Service) GateRawReport(
	ctx context.Context,
	rawSHA256 string,
) (GateResult, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return GateResult{}, err
	}
	if s == nil || s.mode != ModeEvaluate {
		return GateResult{}, fmt.Errorf("%w: gate raw report disabled", ErrDisabled)
	}
	if err := s.requireGateDependencies(); err != nil {
		return GateResult{}, err
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return GateResult{}, err
	}
	if !isLowerHexSHA256(rawSHA256) {
		return GateResult{}, fmt.Errorf("%w: raw report sha", ErrInvalidCandidate)
	}

	report, err := s.store.LoadRawReport(ctx, s.projectHash, rawSHA256)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return GateResult{}, contextErr
	}
	if err != nil {
		return GateResult{}, mapVersionStoreError("load raw report", err)
	}
	if report.ContentSHA256 != rawSHA256 ||
		report.ProjectIDHash != s.projectHash {
		return GateResult{}, fmt.Errorf("%w: raw report identity", ErrInvalidCandidate)
	}
	if err = ValidateRunnerReport(report); err != nil {
		return GateResult{}, fmt.Errorf("%w: raw report", ErrInvalidCandidate)
	}
	if report.Kind != ReportPromotion {
		return GateResult{}, fmt.Errorf(
			"%w: promotion report required",
			ErrInvalidCandidate,
		)
	}

	decision := Decide(report, s.cfg.Gate)
	if err = s.checkKillSwitch(ctx); err != nil {
		return GateResult{}, err
	}
	now, err := s.currentTime()
	if err != nil {
		return GateResult{}, err
	}
	if err = checkExecutionContext(ctx); err != nil {
		return GateResult{}, err
	}
	stored, err := newGateEvaluationReport(
		s.projectHash,
		report,
		decision,
		now,
	)
	if err != nil {
		return GateResult{}, err
	}

	saveErr := s.store.SaveReport(ctx, s.projectHash, stored)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return GateResult{}, contextErr
	}
	if saveErr != nil {
		return GateResult{}, mapVersionStoreError("save report", saveErr)
	}
	result := GateResult{Report: stored}
	if decision.Decision != "promote" {
		return result, nil
	}
	version, err := s.CreateVersion(ctx, stored)
	if err != nil {
		return GateResult{}, err
	}
	result.VersionID = version.ID
	return result, nil
}

// CreateVersion turns one verified promote evaluation report into its
// immutable content-addressed Version.
func (s *Service) CreateVersion(
	ctx context.Context,
	report EvaluationReport,
) (Version, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return Version{}, err
	}
	if s == nil || s.mode != ModeEvaluate {
		return Version{}, fmt.Errorf("%w: create version disabled", ErrDisabled)
	}
	if err := s.requireGateDependencies(); err != nil {
		return Version{}, err
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return Version{}, err
	}
	if report.Decision.Decision != "promote" {
		return Version{}, fmt.Errorf("%w: promotion required", ErrGateNotPromoted)
	}
	if report.ProjectIDHash != s.projectHash ||
		report.Raw.ProjectIDHash != s.projectHash ||
		report.Raw.Kind != ReportPromotion {
		return Version{}, fmt.Errorf(
			"%w: promotion report identity",
			ErrInvalidCandidate,
		)
	}
	if err := validateEvaluationReportObject(report); err != nil {
		return Version{}, fmt.Errorf(
			"%w: evaluation report",
			ErrInvalidCandidate,
		)
	}
	expectedDecision := Decide(report.Raw, s.cfg.Gate)
	if expectedDecision.Decision != "promote" {
		return Version{}, fmt.Errorf(
			"%w: promotion did not verify",
			ErrGateNotPromoted,
		)
	}
	if !reflect.DeepEqual(expectedDecision, report.Decision) {
		return Version{}, fmt.Errorf(
			"%w: promotion decision mismatch",
			ErrInvalidCandidate,
		)
	}

	candidate, err := s.loadCandidateForPromotion(
		ctx,
		report.Raw.CandidateID,
	)
	if err != nil {
		return Version{}, err
	}
	if candidate.ProjectIDHash != s.projectHash ||
		candidate.ID != report.Raw.CandidateID ||
		candidate.ContentSHA256 != report.Raw.CandidateSHA256 ||
		candidate.ParentVersionID != report.Raw.ParentVersionID ||
		!reflect.DeepEqual(
			candidate.CandidateFingerprint,
			report.Raw.CandidateFingerprint,
		) {
		return Version{}, fmt.Errorf(
			"%w: promotion candidate reference",
			ErrInvalidCandidate,
		)
	}
	artifacts := make([]ArtifactRef, 0, len(candidate.Artifacts))
	for _, artifact := range candidate.Artifacts {
		artifacts = append(artifacts, ArtifactRef{
			Kind:   artifact.Kind,
			Name:   artifact.Name,
			SHA256: artifact.SHA256,
			Size:   artifact.Size,
		})
	}

	now, err := s.currentTime()
	if err != nil {
		return Version{}, err
	}
	if err = checkExecutionContext(ctx); err != nil {
		return Version{}, err
	}
	version := Version{
		SchemaVersion:        versionStoreSchemaVersion,
		ProjectIDHash:        s.projectHash,
		ParentVersionID:      candidate.ParentVersionID,
		CandidateID:          candidate.ID,
		CandidateSHA256:      candidate.ContentSHA256,
		Artifacts:            artifacts,
		CandidateFingerprint: candidate.CandidateFingerprint,
		PromotionReportID:    report.ID,
		PolicySHA256:         report.Raw.PolicySHA256,
		CreatedAt:            now,
	}
	version.ContentSHA256, err = versionContentSHA(version)
	if err != nil {
		return Version{}, fmt.Errorf("%w: version content", ErrInvalidCandidate)
	}
	version.ID = versionIDPrefix + version.ContentSHA256
	if err := validateVersionObject(version); err != nil {
		return Version{}, fmt.Errorf("%w: version", ErrInvalidCandidate)
	}

	if err := checkExecutionContext(ctx); err != nil {
		return Version{}, err
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return Version{}, err
	}
	saveErr := s.store.SaveVersion(ctx, s.projectHash, version)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return Version{}, contextErr
	}
	if saveErr != nil {
		return Version{}, mapVersionStoreError("save version", saveErr)
	}
	return version, nil
}

// ConfirmFinal performs lookup-first, single-use confirmation of one final
// holdout report. Repeated dependency keys return the stored result unchanged.
func (s *Service) ConfirmFinal(
	ctx context.Context,
	report RunnerReport,
	expectedVersionID string,
) (EvaluationReport, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return EvaluationReport{}, err
	}
	if s == nil || s.mode != ModeEvaluate {
		return EvaluationReport{}, fmt.Errorf("%w: confirm final disabled", ErrDisabled)
	}
	if err := s.requireGateDependencies(); err != nil {
		return EvaluationReport{}, err
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return EvaluationReport{}, err
	}
	if report.Kind != ReportFinal ||
		report.Dataset.Role != DatasetFinal ||
		report.TargetVersionID != expectedVersionID {
		return EvaluationReport{}, fmt.Errorf(
			"%w: final report identity",
			ErrInvalidCandidate,
		)
	}
	if err := ValidateRunnerReport(report); err != nil {
		return EvaluationReport{}, fmt.Errorf("%w: final report", ErrInvalidCandidate)
	}
	if report.ProjectIDHash != s.projectHash {
		return EvaluationReport{}, fmt.Errorf("%w: final report project", ErrInvalidCandidate)
	}

	filter := finalReportDependencyFilter(report, expectedVersionID)
	existing, err := s.store.FindReports(ctx, s.projectHash, filter)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EvaluationReport{}, contextErr
	}
	if err != nil {
		return EvaluationReport{}, mapVersionStoreError("find final reports", err)
	}
	stored, found, err := selectConfirmedFinalReport(
		existing,
		s.projectHash,
		filter,
		expectedVersionID,
	)
	if err != nil {
		return EvaluationReport{}, err
	}
	if found {
		return stored, nil
	}

	if err = s.checkKillSwitch(ctx); err != nil {
		return EvaluationReport{}, err
	}
	now, err := s.currentTime()
	if err != nil {
		return EvaluationReport{}, err
	}
	if err = checkExecutionContext(ctx); err != nil {
		return EvaluationReport{}, err
	}
	stored, err = newGateEvaluationReport(
		s.projectHash,
		report,
		Decide(report, s.cfg.Gate),
		now,
	)
	if err != nil {
		return EvaluationReport{}, err
	}

	saveRawErr := s.store.SaveRawReport(ctx, s.projectHash, report)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EvaluationReport{}, contextErr
	}
	if saveRawErr != nil {
		return EvaluationReport{}, mapVersionStoreError("save raw report", saveRawErr)
	}
	if err = s.checkKillSwitch(ctx); err != nil {
		return EvaluationReport{}, err
	}
	saveReportErr := s.store.SaveReport(ctx, s.projectHash, stored)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EvaluationReport{}, contextErr
	}
	if saveReportErr != nil {
		if contextErr := mapContextError(saveReportErr); contextErr != nil {
			return EvaluationReport{}, contextErr
		}
		if errors.Is(saveReportErr, ErrIDConflict) {
			existing, err = s.store.FindReports(ctx, s.projectHash, filter)
			if contextErr := checkExecutionContext(ctx); contextErr != nil {
				return EvaluationReport{}, contextErr
			}
			if err != nil {
				return EvaluationReport{}, mapVersionStoreError(
					"find final reports after conflict",
					err,
				)
			}
			stored, found, err = selectConfirmedFinalReport(
				existing,
				s.projectHash,
				filter,
				expectedVersionID,
			)
			if err != nil {
				return EvaluationReport{}, err
			}
			if !found {
				return EvaluationReport{}, fmt.Errorf(
					"%w: conflicting final report missing",
					ErrCorruptStore,
				)
			}
			return stored, nil
		}
		return EvaluationReport{}, mapVersionStoreError("save report", saveReportErr)
	}
	return stored, nil
}

// Publish validates one fully confirmed version and atomically moves the
// project's active pointer through VersionStore.Publish.
func (s *Service) Publish(
	ctx context.Context,
	versionID, expectedParentVersionID, approveVersionID string,
) (ActiveManifest, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if s == nil {
		return ActiveManifest{}, fmt.Errorf(
			"%w: publish dependency",
			ErrInvalidConfig,
		)
	}
	if s.mode != ModeEvaluate || s.cfg.Mode != ModeEvaluate {
		return ActiveManifest{}, fmt.Errorf("%w: publish disabled", ErrDisabled)
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if err := s.checkExperienceMode(ctx); err != nil {
		return ActiveManifest{}, err
	}

	if err := validateVersionID(versionID); err != nil {
		return ActiveManifest{}, fmt.Errorf(
			"%w: publish version",
			ErrInvalidCandidate,
		)
	}
	if !parentVersionRe.MatchString(expectedParentVersionID) {
		return ActiveManifest{}, fmt.Errorf(
			"%w: publish parent",
			ErrInvalidCandidate,
		)
	}
	if approveVersionID != versionID {
		return ActiveManifest{}, fmt.Errorf(
			"%w: publish approval",
			ErrInvalidCandidate,
		)
	}

	version, err := s.loadPublishVersion(ctx, versionID)
	if err != nil {
		return ActiveManifest{}, err
	}
	if version.ParentVersionID != expectedParentVersionID {
		return ActiveManifest{}, fmt.Errorf(
			"%w: publish parent",
			ErrCASConflict,
		)
	}

	promotion, err := s.loadPublishPromotionReport(ctx, version)
	if err != nil {
		return ActiveManifest{}, err
	}
	candidate, err := s.loadCandidateForPromotion(ctx, version.CandidateID)
	if err != nil {
		return ActiveManifest{}, err
	}
	if err = validatePublishCandidateVersion(version, candidate); err != nil {
		return ActiveManifest{}, err
	}
	final, err := s.loadPublishFinalReport(ctx, version)
	if err != nil {
		return ActiveManifest{}, err
	}
	if err = s.validatePublishVersionGraph(
		ctx,
		version,
		candidate,
		promotion,
		final,
	); err != nil {
		return ActiveManifest{}, err
	}

	policySHA256 := GatePolicySHA256(s.cfg.Gate)
	if err = recheckPublishGateReport(
		promotion,
		s.cfg.Gate,
		policySHA256,
	); err != nil {
		return ActiveManifest{}, err
	}
	if err = recheckPublishGateReport(
		final,
		s.cfg.Gate,
		policySHA256,
	); err != nil {
		return ActiveManifest{}, err
	}

	if s.clock == nil {
		return ActiveManifest{}, fmt.Errorf(
			"%w: publish dependency",
			ErrInvalidConfig,
		)
	}
	if err = checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	now, err := s.currentTime()
	if err != nil {
		return ActiveManifest{}, err
	}
	if err = checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if _, err = s.loadEvidence(
		ctx,
		candidate.EvidenceIDs,
		now,
		true,
	); err != nil {
		return ActiveManifest{}, err
	}

	stale, err := s.CheckStale(ctx, versionID)
	if err != nil {
		return ActiveManifest{}, err
	}
	if stale.Stale {
		return ActiveManifest{}, fmt.Errorf(
			"%w: publish version",
			ErrStale,
		)
	}
	if version.PolicySHA256 != policySHA256 {
		return ActiveManifest{}, fmt.Errorf(
			"%w: publish policy",
			ErrStale,
		)
	}

	if err := s.checkKillSwitch(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if err := s.checkExperienceMode(ctx); err != nil {
		return ActiveManifest{}, err
	}
	manifest, publishErr := s.store.Publish(
		ctx,
		s.projectHash,
		expectedParentVersionID,
		versionID,
	)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return ActiveManifest{}, contextErr
	}
	if publishErr != nil {
		return ActiveManifest{}, mapVersionStoreError(
			"publish version",
			publishErr,
		)
	}
	return manifest, nil
}

// Rollback atomically restores the active manifest's previous-good version
// only when the target graph, current dependencies, and referenced evidence
// remain fresh. A positively observed active kill switch enables this recovery
// transition; without it, rollback requires evaluate mode and live experience.
func (s *Service) Rollback(
	ctx context.Context,
	expectedActiveVersionID, approveVersionID string,
) (ActiveManifest, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if s == nil {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback dependency",
			ErrInvalidConfig,
		)
	}
	if err := validateVersionID(expectedActiveVersionID); err != nil {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback expected active version",
			ErrInvalidCandidate,
		)
	}
	if err := validateVersionID(approveVersionID); err != nil {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback approval",
			ErrInvalidCandidate,
		)
	}

	killSwitchActive, err := s.observeRollbackKillSwitch(ctx)
	if err != nil {
		return ActiveManifest{}, err
	}
	if !killSwitchActive {
		if err = s.requireRollbackMode(ctx); err != nil {
			return ActiveManifest{}, err
		}
	}
	if err = s.requireRollbackDependencies(); err != nil {
		return ActiveManifest{}, err
	}

	active, err := s.loadRollbackActiveManifest(ctx)
	if err != nil {
		return ActiveManifest{}, err
	}
	if expectedActiveVersionID != active.ActiveVersionID {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback active version",
			ErrCASConflict,
		)
	}
	if active.PreviousGoodVersionID == "" ||
		active.PreviousGoodVersionID == storeBaseParentVersionID {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback previous good version",
			ErrNotFound,
		)
	}
	if approveVersionID != active.PreviousGoodVersionID {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback approval",
			ErrInvalidCandidate,
		)
	}

	targetVersionID := active.PreviousGoodVersionID
	graph, err := s.loadStaleVersionGraph(ctx, targetVersionID)
	if err != nil {
		return ActiveManifest{}, err
	}
	if err = checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if graph.version.ID != targetVersionID ||
		graph.version.ProjectIDHash != s.projectHash {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback target version",
			ErrCorruptStore,
		)
	}
	if err = s.checkCandidateEvidenceFreshness(ctx, graph.candidate); err != nil {
		if errors.Is(err, ErrStale) {
			return ActiveManifest{}, preserveErrorClass(
				err,
				fmt.Errorf(
					"%w: rollback evidence",
					ErrStale,
				),
			)
		}
		return ActiveManifest{}, err
	}

	baseSnapshot, err := s.loadBaseSnapshot(ctx)
	if err != nil {
		return ActiveManifest{}, err
	}

	baseReasons := make(map[string]struct{})
	compareStaleBase(
		baseReasons,
		graph.candidate.CandidateFingerprint.Base,
		baseSnapshot.Fingerprint,
	)
	compareStaleBase(
		baseReasons,
		graph.version.CandidateFingerprint.Base,
		baseSnapshot.Fingerprint,
	)
	compareStaleBase(
		baseReasons,
		graph.dependencies.Base,
		baseSnapshot.Fingerprint,
	)
	if len(baseReasons) != 0 {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback base dependencies",
			ErrStale,
		)
	}

	sharedReasons := make(map[string]struct{})
	compareStaleSharedDependencies(
		sharedReasons,
		graph.dependencies,
		active.Dependencies,
	)
	if len(sharedReasons) != 0 {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback shared dependencies",
			ErrStale,
		)
	}

	currentPolicySHA256 := GatePolicySHA256(s.cfg.Gate)
	if graph.version.PolicySHA256 != currentPolicySHA256 ||
		graph.dependencies.PolicySHA256 != currentPolicySHA256 ||
		active.Dependencies.PolicySHA256 != currentPolicySHA256 {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback policy",
			ErrStale,
		)
	}

	if err = checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if err = recheckPublishGateReport(
		graph.promotion,
		s.cfg.Gate,
		currentPolicySHA256,
	); err != nil {
		return ActiveManifest{}, err
	}
	if err = recheckPublishGateReport(
		graph.final,
		s.cfg.Gate,
		currentPolicySHA256,
	); err != nil {
		return ActiveManifest{}, err
	}
	finalKillSwitchActive, err := s.observeRollbackKillSwitch(ctx)
	if err != nil {
		return ActiveManifest{}, err
	}
	if !finalKillSwitchActive {
		if s.mode != ModeEvaluate || s.cfg.Mode != ModeEvaluate {
			return ActiveManifest{}, fmt.Errorf(
				"%w: rollback disabled",
				ErrDisabled,
			)
		}
		if err := s.checkExperienceMode(ctx); err != nil {
			return ActiveManifest{}, err
		}
	}
	if err := checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}

	manifest, rollbackErr := s.store.Rollback(
		ctx,
		s.projectHash,
		expectedActiveVersionID,
	)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return ActiveManifest{}, contextErr
	}
	if rollbackErr != nil {
		return ActiveManifest{}, mapVersionStoreError(
			"rollback version",
			rollbackErr,
		)
	}
	return manifest, nil
}

func (s *Service) observeRollbackKillSwitch(
	ctx context.Context,
) (bool, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return false, err
	}
	if s.killSwitch == nil {
		return false, fmt.Errorf(
			"%w: rollback kill switch",
			ErrInvalidConfig,
		)
	}
	active, err := s.killSwitch.Active()
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return false, contextErr
	}
	if err != nil {
		return false, fmt.Errorf(
			"%w: rollback kill switch",
			ErrKillSwitch,
		)
	}
	return active, nil
}

func (s *Service) requireRollbackMode(ctx context.Context) error {
	if err := checkExecutionContext(ctx); err != nil {
		return err
	}
	if s.mode != ModeEvaluate || s.cfg.Mode != ModeEvaluate {
		return fmt.Errorf("%w: rollback disabled", ErrDisabled)
	}
	return s.checkExperienceMode(ctx)
}

func (s *Service) requireRollbackDependencies() error {
	if validateEvolutionProjectID(s.projectID) != nil ||
		!isLowerHexSHA256(s.projectHash) || s.store == nil ||
		s.baseAssets == nil || s.experience == nil || s.clock == nil {
		return fmt.Errorf("%w: rollback dependency", ErrInvalidConfig)
	}
	return nil
}

func (s *Service) loadRollbackActiveManifest(
	ctx context.Context,
) (ActiveManifest, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	manifest, err := s.store.Active(ctx, s.projectHash)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return ActiveManifest{}, contextErr
	}
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ActiveManifest{}, fmt.Errorf(
				"%w: rollback active manifest",
				ErrNotFound,
			)
		}
		return ActiveManifest{}, mapVersionStoreError(
			"rollback active manifest",
			err,
		)
	}

	// "base" is never a valid rollback target. Validate all other manifest
	// fields so a structurally valid manifest still reports NotFound later
	// instead of being mistaken for corruption.
	if manifest.PreviousGoodVersionID == storeBaseParentVersionID {
		originalContentSHA, originalErr := activeManifestContentSHA(manifest)
		normalized := manifest
		normalized.PreviousGoodVersionID = ""
		contentSHA, shaErr := activeManifestContentSHA(normalized)
		if originalErr == nil && shaErr == nil &&
			manifest.ContentSHA256 == originalContentSHA {
			normalized.ContentSHA256 = contentSHA
			if validateActiveManifestObject(normalized) == nil {
				return normalized, nil
			}
		}
	}
	if err := validateActiveManifestObject(manifest); err != nil {
		return ActiveManifest{}, mapVersionStoreError(
			"rollback active manifest",
			err,
		)
	}
	if manifest.ProjectIDHash != s.projectHash {
		return ActiveManifest{}, fmt.Errorf(
			"%w: rollback active manifest project",
			ErrCorruptStore,
		)
	}
	return manifest, nil
}

func selectConfirmedFinalReport(
	existing []EvaluationReport,
	projectHash string,
	filter ReportFilter,
	expectedVersionID string,
) (EvaluationReport, bool, error) {
	if len(existing) > 1 {
		return EvaluationReport{}, false, fmt.Errorf(
			"%w: duplicate final reports",
			ErrCorruptStore,
		)
	}
	if len(existing) == 0 {
		return EvaluationReport{}, false, nil
	}
	stored := existing[0]
	if err := validateEvaluationReportObject(stored); err != nil ||
		stored.ProjectIDHash != projectHash ||
		!reportMatchesFilter(stored, filter) ||
		stored.Raw.TargetVersionID != expectedVersionID ||
		stored.Raw.Dataset.Role != DatasetFinal {
		return EvaluationReport{}, false, fmt.Errorf(
			"%w: stored final report",
			ErrCorruptStore,
		)
	}
	return stored, true, nil
}

func newGateEvaluationReport(
	projectHash string,
	raw RunnerReport,
	decision GateDecision,
	now time.Time,
) (EvaluationReport, error) {
	stored := EvaluationReport{
		SchemaVersion: versionStoreSchemaVersion,
		ProjectIDHash: projectHash,
		Raw:           raw,
		RawSHA256:     raw.ContentSHA256,
		Decision:      decision,
		CreatedAt:     now,
	}
	stored.ID = evaluationReportIDPrefix + sha256Hex(
		[]byte(stored.RawSHA256+storeReportIDHashSeparator+decision.ContentSHA256),
	)
	contentSHA, err := evaluationReportContentSHA(stored)
	if err != nil {
		return EvaluationReport{}, fmt.Errorf(
			"%w: evaluation report content",
			ErrInvalidCandidate,
		)
	}
	stored.ContentSHA256 = contentSHA
	return stored, nil
}

func (s *Service) loadPublishVersion(
	ctx context.Context,
	versionID string,
) (Version, error) {
	loader, ok := s.store.(interface {
		LoadVersion(
			ctx context.Context,
			projectHash, versionID string,
		) (Version, error)
	})
	if !ok {
		return Version{}, fmt.Errorf(
			"%w: publish version loader unavailable",
			ErrInvalidConfig,
		)
	}
	version, err := loader.LoadVersion(ctx, s.projectHash, versionID)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return Version{}, contextErr
	}
	if err != nil {
		return Version{}, mapVersionStoreError("load publish version", err)
	}
	if err := validateVersionObject(version); err != nil {
		return Version{}, mapVersionStoreError("validate publish version", err)
	}
	if version.ProjectIDHash != s.projectHash || version.ID != versionID {
		return Version{}, fmt.Errorf(
			"%w: publish version identity",
			ErrCorruptStore,
		)
	}
	return version, nil
}

func (s *Service) loadPublishPromotionReport(
	ctx context.Context,
	version Version,
) (EvaluationReport, error) {
	fingerprint := version.CandidateFingerprint
	reports, err := s.store.FindReports(ctx, s.projectHash, ReportFilter{
		Kind:                 ReportPromotion,
		CandidateID:          version.CandidateID,
		PolicySHA256:         version.PolicySHA256,
		CandidateFingerprint: &fingerprint,
	})
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EvaluationReport{}, contextErr
	}
	if err != nil {
		return EvaluationReport{}, mapVersionStoreError(
			"find publish promotion report",
			err,
		)
	}

	matches := make([]EvaluationReport, 0, 1)
	for _, report := range reports {
		if err := validateEvaluationReportObject(report); err != nil {
			return EvaluationReport{}, mapVersionStoreError(
				"validate publish promotion report",
				err,
			)
		}
		if !publishPromotionReportMatches(
			report,
			s.projectHash,
			version,
		) {
			if report.ID == version.PromotionReportID {
				return EvaluationReport{}, fmt.Errorf(
					"%w: publish promotion report identity",
					ErrCorruptStore,
				)
			}
			continue
		}
		matches = append(matches, report)
	}
	if len(matches) == 0 {
		return EvaluationReport{}, fmt.Errorf(
			"%w: publish promotion report",
			ErrNotFound,
		)
	}
	if len(matches) > 1 {
		return EvaluationReport{}, fmt.Errorf(
			"%w: publish promotion report",
			ErrCorruptStore,
		)
	}
	if matches[0].Decision.Decision != "promote" {
		return EvaluationReport{}, fmt.Errorf(
			"%w: publish promotion report",
			ErrGateNotPromoted,
		)
	}
	return matches[0], nil
}

func (s *Service) loadPublishFinalReport(
	ctx context.Context,
	version Version,
) (EvaluationReport, error) {
	fingerprint := version.CandidateFingerprint
	reports, err := s.store.FindReports(ctx, s.projectHash, ReportFilter{
		Kind:                 ReportFinal,
		CandidateID:          version.CandidateID,
		TargetVersionID:      version.ID,
		PolicySHA256:         version.PolicySHA256,
		CandidateFingerprint: &fingerprint,
	})
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EvaluationReport{}, contextErr
	}
	if err != nil {
		return EvaluationReport{}, mapVersionStoreError(
			"find publish final report",
			err,
		)
	}

	matches := make([]EvaluationReport, 0, 1)
	for _, report := range reports {
		if err := validateEvaluationReportObject(report); err != nil {
			return EvaluationReport{}, mapVersionStoreError(
				"validate publish final report",
				err,
			)
		}
		if publishFinalReportMatches(report, s.projectHash, version) {
			matches = append(matches, report)
		}
	}
	if len(matches) == 0 {
		return EvaluationReport{}, publishFinalConfirmationError()
	}
	if len(matches) > 1 {
		return EvaluationReport{}, fmt.Errorf(
			"%w: publish final report",
			ErrIDConflict,
		)
	}
	if matches[0].Decision.Decision != "promote" {
		return EvaluationReport{}, publishFinalConfirmationError()
	}
	return matches[0], nil
}

func publishFinalConfirmationError() error {
	return classifyError(
		fmt.Errorf("%w: final_confirmation_failed", ErrGateNotPromoted),
		ErrorClassFinalConfirmationFailed,
	)
}

func publishPromotionReportMatches(
	report EvaluationReport,
	projectHash string,
	version Version,
) bool {
	raw := report.Raw
	return report.ID == version.PromotionReportID &&
		report.ProjectIDHash == projectHash &&
		raw.ProjectIDHash == projectHash &&
		raw.Kind == ReportPromotion &&
		raw.CandidateID == version.CandidateID &&
		raw.CandidateSHA256 == version.CandidateSHA256 &&
		raw.ParentVersionID == version.ParentVersionID &&
		raw.TargetVersionID == "" &&
		raw.PolicySHA256 == version.PolicySHA256 &&
		reflect.DeepEqual(
			raw.CandidateFingerprint,
			version.CandidateFingerprint,
		) &&
		raw.Dataset.Role == DatasetPromo
}

func publishFinalReportMatches(
	report EvaluationReport,
	projectHash string,
	version Version,
) bool {
	raw := report.Raw
	return report.ProjectIDHash == projectHash &&
		raw.ProjectIDHash == projectHash &&
		raw.Kind == ReportFinal &&
		raw.CandidateID == version.CandidateID &&
		raw.CandidateSHA256 == version.CandidateSHA256 &&
		raw.ParentVersionID == version.ParentVersionID &&
		raw.TargetVersionID == version.ID &&
		raw.PolicySHA256 == version.PolicySHA256 &&
		reflect.DeepEqual(
			raw.CandidateFingerprint,
			version.CandidateFingerprint,
		) &&
		raw.Dataset.Role == DatasetFinal
}

func validatePublishCandidateVersion(
	version Version,
	candidate Candidate,
) error {
	if candidate.ProjectIDHash != version.ProjectIDHash ||
		candidate.ID != version.CandidateID ||
		candidate.ContentSHA256 != version.CandidateSHA256 ||
		candidate.ParentVersionID != version.ParentVersionID ||
		!reflect.DeepEqual(
			candidate.CandidateFingerprint,
			version.CandidateFingerprint,
		) {
		return fmt.Errorf(
			"%w: publish version candidate",
			ErrCorruptStore,
		)
	}
	artifacts := make([]ArtifactRef, 0, len(candidate.Artifacts))
	for _, artifact := range candidate.Artifacts {
		artifacts = append(artifacts, ArtifactRef{
			Kind:   artifact.Kind,
			Name:   artifact.Name,
			SHA256: artifact.SHA256,
			Size:   artifact.Size,
		})
	}
	if !reflect.DeepEqual(version.Artifacts, artifacts) {
		return fmt.Errorf(
			"%w: publish version artifacts",
			ErrCorruptStore,
		)
	}
	return nil
}

func (s *Service) validatePublishVersionGraph(
	ctx context.Context,
	version Version,
	candidate Candidate,
	promotion, final EvaluationReport,
) error {
	if !publishPromotionReportMatches(
		promotion,
		s.projectHash,
		version,
	) || !publishFinalReportMatches(
		final,
		s.projectHash,
		version,
	) ||
		promotion.Raw.CandidateID != candidate.ID ||
		promotion.Raw.CandidateSHA256 != candidate.ContentSHA256 ||
		promotion.Raw.ParentVersionID != candidate.ParentVersionID ||
		final.Raw.CandidateID != candidate.ID ||
		final.Raw.CandidateSHA256 != candidate.ContentSHA256 ||
		final.Raw.ParentVersionID != candidate.ParentVersionID {
		return fmt.Errorf(
			"%w: publish version graph",
			ErrCorruptStore,
		)
	}
	dependencies := ActiveDependencies{
		Base:                  candidate.CandidateFingerprint.Base,
		DevDatasetSHA256:      candidate.CandidateFingerprint.DevDatasetSHA256,
		PromoDatasetSHA256:    promotion.Raw.Dataset.SHA256,
		FinalDatasetSHA256:    final.Raw.Dataset.SHA256,
		PolicySHA256:          version.PolicySHA256,
		PromotionReportSHA256: promotion.ContentSHA256,
		FinalReportSHA256:     final.ContentSHA256,
	}
	if err := validateActiveDependencies(dependencies); err != nil {
		return mapVersionStoreError("validate publish dependencies", err)
	}
	if version.ParentVersionID == storeBaseParentVersionID {
		return nil
	}
	_, err := s.loadStaleVersionGraph(ctx, version.ParentVersionID)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return contextErr
	}
	if err != nil {
		return mapVersionStoreError("publish parent graph", err)
	}
	return nil
}

func recheckPublishGateReport(
	report EvaluationReport,
	policy GatePolicy,
	policySHA256 string,
) error {
	if report.Raw.PolicySHA256 != policySHA256 ||
		report.Decision.PolicySHA256 != policySHA256 {
		return fmt.Errorf("%w: publish policy", ErrStale)
	}
	if err := validatePromotedReport(report); err != nil {
		return err
	}
	raw := report.Raw
	if !containsGateTrustedID(policy.TrustedRunnerIDs, raw.Runner.ID) ||
		!containsGateTrustedID(policy.TrustedVerifierIDs, raw.Verifier.ID) {
		return fmt.Errorf(
			"%w: untrusted evaluator",
			ErrGateNotPromoted,
		)
	}
	expected := Decide(raw, policy)
	if expected.Decision != "promote" {
		return fmt.Errorf(
			"%w: report gate decision",
			ErrGateNotPromoted,
		)
	}
	if !reflect.DeepEqual(expected, report.Decision) {
		return fmt.Errorf(
			"%w: stored gate decision",
			ErrCorruptStore,
		)
	}
	return nil
}

func (s *Service) loadCandidateForPromotion(
	ctx context.Context,
	candidateID string,
) (Candidate, error) {
	loader, ok := s.store.(interface {
		LoadCandidate(
			ctx context.Context,
			projectHash, candidateID string,
		) (Candidate, error)
	})
	if !ok {
		return Candidate{}, fmt.Errorf(
			"%w: candidate loader unavailable",
			ErrInvalidConfig,
		)
	}
	candidate, err := loader.LoadCandidate(ctx, s.projectHash, candidateID)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return Candidate{}, contextErr
	}
	if err != nil {
		return Candidate{}, mapVersionStoreError("load candidate", err)
	}
	if err := ValidateCandidate(candidate); err != nil {
		return Candidate{}, fmt.Errorf("%w: stored candidate", ErrInvalidCandidate)
	}
	return candidate, nil
}

func (s *Service) checkExperienceMode(ctx context.Context) error {
	if err := checkExecutionContext(ctx); err != nil {
		return err
	}
	if s.experience == nil {
		return fmt.Errorf("%w: experience dependency", ErrInvalidConfig)
	}
	mode := s.experience.Mode()
	if err := checkExecutionContext(ctx); err != nil {
		return err
	}
	switch mode {
	case experience.ModeObserve, experience.ModeEnabled:
		return nil
	default:
		return fmt.Errorf("%w: experience mode off", ErrDisabled)
	}
}

func (s *Service) checkKillSwitch(ctx context.Context) error {
	if err := checkExecutionContext(ctx); err != nil {
		return err
	}
	if s.killSwitch == nil {
		return fmt.Errorf("%w: kill switch dependency", ErrInvalidConfig)
	}
	active, err := s.killSwitch.Active()
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return contextErr
	}
	if err != nil || active {
		return fmt.Errorf("%w: evolution kill switch", ErrKillSwitch)
	}
	return nil
}

func (s *Service) requireProposeDependencies() error {
	if s.store == nil || s.experience == nil || s.proposer == nil ||
		s.devDatasets == nil || s.baseAssets == nil || s.clock == nil ||
		s.killSwitch == nil {
		return fmt.Errorf("%w: propose dependency", ErrInvalidConfig)
	}
	return nil
}

func (s *Service) requireGateDependencies() error {
	if s.store == nil || s.killSwitch == nil || s.clock == nil {
		return fmt.Errorf("%w: gate dependency", ErrInvalidConfig)
	}
	return nil
}

func (s *Service) currentTime() (time.Time, error) {
	now := s.clock.Now()
	if now.IsZero() || now.Year() < 0 || now.Year() > 9999 {
		return time.Time{}, fmt.Errorf("%w: clock value", ErrInvalidConfig)
	}
	return now.UTC().Round(0), nil
}

func (s *Service) loadBaseSnapshot(ctx context.Context) (BaseAssetSnapshot, error) {
	snapshot, err := s.baseAssets.LoadBaseAssets(ctx)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return BaseAssetSnapshot{}, contextErr
	}
	if err != nil {
		return BaseAssetSnapshot{}, sanitizeSourceError("base asset", err)
	}
	normalized, err := normalizeBaseAssetSnapshot(snapshot)
	if err != nil {
		return BaseAssetSnapshot{}, err
	}
	return normalized, nil
}

func (s *Service) loadDevSnapshot(
	ctx context.Context,
	id, version string,
) (DevDatasetSnapshot, error) {
	snapshot, err := s.devDatasets.LoadDevDataset(ctx, id, version)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return DevDatasetSnapshot{}, contextErr
	}
	if err != nil {
		return DevDatasetSnapshot{}, sanitizeSourceError("dev dataset", err)
	}
	normalized, err := normalizeDevDatasetSnapshot(snapshot, id, version)
	if err != nil {
		return DevDatasetSnapshot{}, err
	}
	return normalized, nil
}

func (s *Service) loadActiveVersion(
	ctx context.Context,
	includeMetadata bool,
) (string, *ActiveVersionSummary, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return "", nil, err
	}
	manifest, err := s.store.Active(ctx, s.projectHash)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return "", nil, contextErr
	}
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "base", nil, nil
		}
		return "", nil, mapVersionStoreError("active manifest", err)
	}
	if err = validateActiveManifestObject(manifest); err != nil {
		return "", nil, mapVersionStoreError("active manifest", err)
	}
	if manifest.ProjectIDHash != s.projectHash {
		return "", nil, fmt.Errorf("%w: active manifest project", ErrCorruptStore)
	}
	if !includeMetadata {
		return manifest.ActiveVersionID, nil, nil
	}
	loader, ok := s.store.(interface {
		LoadVersion(ctx context.Context, projectHash, versionID string) (Version, error)
	})
	if !ok {
		return "", nil, fmt.Errorf("%w: active version loader unavailable", ErrInvalidConfig)
	}
	version, err := loader.LoadVersion(ctx, s.projectHash, manifest.ActiveVersionID)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return "", nil, contextErr
	}
	if err != nil {
		return "", nil, mapVersionStoreError("active version", err)
	}
	if err = validateVersionObject(version); err != nil {
		return "", nil, mapVersionStoreError("active version", err)
	}
	if version.ProjectIDHash != s.projectHash || version.ID != manifest.ActiveVersionID {
		return "", nil, fmt.Errorf("%w: active version identity", ErrCorruptStore)
	}
	artifacts, err := publicArtifactsFromRefs(version.Artifacts)
	if err != nil {
		return "", nil, err
	}
	return manifest.ActiveVersionID, &ActiveVersionSummary{
		VersionID: manifest.ActiveVersionID,
		Artifacts: artifacts,
	}, nil
}

func publicArtifactsFromRefs(refs []ArtifactRef) ([]PublicAssetInfo, error) {
	if err := validateArtifactRefs(refs); err != nil {
		return nil, mapVersionStoreError("active version artifacts", err)
	}
	assets := make([]PublicAssetInfo, 0, len(refs))
	for _, ref := range refs {
		var kind string
		switch ref.Kind {
		case ArtifactPromptGuidance:
			kind = "prompt"
		case ArtifactSkill:
			kind = "skill"
		default:
			return nil, fmt.Errorf("%w: active artifact kind", ErrCorruptStore)
		}
		assets = append(assets, PublicAssetInfo{
			Kind:   kind,
			Name:   ref.Name,
			SHA256: ref.SHA256,
			Size:   ref.Size,
		})
	}
	normalized, err := normalizePublicAssets(assets, true)
	if err != nil {
		return nil, err
	}
	return normalized, nil
}

func (s *Service) loadEvidence(
	ctx context.Context,
	ids []string,
	now time.Time,
	recheck bool,
) ([]ExperienceExcerpt, error) {
	if s == nil || s.experience == nil {
		return nil, fmt.Errorf("%w: evidence dependency", ErrInvalidConfig)
	}
	return s.loadEvidenceWithReader(
		ctx,
		ids,
		now,
		recheck,
		s.experience.Get,
	)
}

func (s *Service) loadControlPlaneEvidence(
	ctx context.Context,
	ids []string,
	now time.Time,
) ([]ExperienceExcerpt, error) {
	if s == nil || s.experience == nil {
		return nil, fmt.Errorf("%w: evidence freshness dependency", ErrInvalidConfig)
	}
	read := s.experience.Get
	if reader, ok := s.experience.(controlPlaneExperienceReader); ok {
		read = reader.InspectRecords
	}
	excerpts, err := s.loadEvidenceWithReader(ctx, ids, now, true, read)
	if errors.Is(err, ErrDisabled) || errors.Is(err, ErrKillSwitch) {
		return nil, &controlPlaneEvidenceUnavailableError{err: err}
	}
	return excerpts, err
}

func (s *Service) loadEvidenceWithReader(
	ctx context.Context,
	ids []string,
	now time.Time,
	recheck bool,
	read func(context.Context, string, []string) ([]experience.Record, error),
) ([]ExperienceExcerpt, error) {
	records, err := read(ctx, s.projectID, append([]string(nil), ids...))
	if err != nil {
		if contextErr := checkExecutionContext(ctx); contextErr != nil {
			return nil, contextErr
		}
		return nil, mapExperienceReadError(err)
	}
	if err := checkExecutionContext(ctx); err != nil {
		return nil, err
	}
	if len(records) != len(ids) {
		if recheck {
			return nil, classifyError(
				fmt.Errorf("%w: evidence count changed", ErrStale),
				ErrorClassStaleEvidence,
			)
		}
		return nil, fmt.Errorf("%w: evidence result count", ErrInvalidCandidate)
	}
	excerpts := make([]ExperienceExcerpt, 0, len(records))
	for i, record := range records {
		excerpt, err := excerptFromRecord(record, ids[i], s.projectHash, now)
		if err != nil {
			if recheck {
				return nil, classifyError(
					fmt.Errorf("%w: evidence changed", ErrStale),
					ErrorClassStaleEvidence,
				)
			}
			return nil, err
		}
		excerpts = append(excerpts, excerpt)
	}
	return excerpts, nil
}

func excerptFromRecord(
	record experience.Record,
	wantID, projectHash string,
	now time.Time,
) (ExperienceExcerpt, error) {
	if record.ID != wantID || record.ProjectIDHash != projectHash {
		return ExperienceExcerpt{}, fmt.Errorf("%w: evidence identity", ErrInvalidCandidate)
	}
	if !record.ExpiresAt.After(now) {
		return ExperienceExcerpt{}, classifyError(
			fmt.Errorf("%w: evidence expired", ErrStale),
			ErrorClassStaleEvidence,
		)
	}
	if record.Outcome.Status != experience.OutcomeSuccess &&
		record.Outcome.Status != experience.OutcomeFailure {
		return ExperienceExcerpt{}, fmt.Errorf("%w: evidence outcome", ErrInvalidCandidate)
	}
	if record.Outcome.Source != experience.OutcomeSourceHuman &&
		record.Outcome.Source != experience.OutcomeSourceVerifier {
		return ExperienceExcerpt{}, fmt.Errorf("%w: evidence outcome source", ErrInvalidCandidate)
	}
	if err := validatePublicTaskClass(record.TaskClass, "evidence task class"); err != nil {
		return ExperienceExcerpt{}, err
	}
	if err := validatePublicText(record.TaskSummary, "evidence summary", false, maxExperienceSummary); err != nil {
		return ExperienceExcerpt{}, err
	}
	if err := validatePublicText(
		record.FinalAnswerDigest,
		"evidence final answer digest",
		true,
		maxFinalAnswerDigest,
	); err != nil {
		return ExperienceExcerpt{}, err
	}
	caution := ""
	if record.Lesson != nil {
		switch record.Lesson.Kind {
		case experience.LessonCaution:
			if err := validatePublicText(record.Lesson.Text, "evidence caution", false, maxLessonText); err != nil {
				return ExperienceExcerpt{}, err
			}
			caution = record.Lesson.Text
		case experience.LessonAdvice:
		default:
			return ExperienceExcerpt{}, fmt.Errorf("%w: evidence lesson kind", ErrInvalidCandidate)
		}
	}
	return ExperienceExcerpt{
		ID:                record.ID,
		Outcome:           string(record.Outcome.Status),
		TaskClass:         record.TaskClass,
		Summary:           record.TaskSummary,
		FinalAnswerDigest: record.FinalAnswerDigest,
		Caution:           caution,
	}, nil
}

func normalizeProposalDraft(draft ProposalDraft) (ProposalDraft, error) {
	if len(draft.EvidenceIDs) < 1 || len(draft.EvidenceIDs) > maxEvidenceIDs {
		return ProposalDraft{}, fmt.Errorf("%w: evidence id count", ErrInvalidCandidate)
	}
	seen := make(map[string]struct{}, len(draft.EvidenceIDs))
	ids := make([]string, 0, len(draft.EvidenceIDs))
	for _, id := range draft.EvidenceIDs {
		if !evidenceIDRe.MatchString(id) {
			return ProposalDraft{}, fmt.Errorf("%w: evidence id", ErrInvalidCandidate)
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if err := validatePublicIdentifier(
		draft.DevDatasetID,
		"dev dataset reference",
	); err != nil {
		return ProposalDraft{}, err
	}
	if err := validatePublicIdentifier(
		draft.DevDatasetVersion,
		"dev dataset reference",
	); err != nil {
		return ProposalDraft{}, err
	}
	return ProposalDraft{
		EvidenceIDs:       ids,
		DevDatasetID:      draft.DevDatasetID,
		DevDatasetVersion: draft.DevDatasetVersion,
	}, nil
}

func normalizeBaseAssetSnapshot(snapshot BaseAssetSnapshot) (BaseAssetSnapshot, error) {
	if err := snapshot.Fingerprint.Validate(); err != nil {
		return BaseAssetSnapshot{}, fmt.Errorf("%w: base fingerprint", ErrInvalidCandidate)
	}
	assets, err := normalizePublicAssets(snapshot.Assets, true)
	if err != nil {
		return BaseAssetSnapshot{}, err
	}
	return BaseAssetSnapshot{
		Fingerprint: snapshot.Fingerprint,
		Assets:      assets,
	}, nil
}

func normalizePublicAssets(raw []PublicAssetInfo, allowEmpty bool) ([]PublicAssetInfo, error) {
	if len(raw) > maxProposalPublicAssets {
		return nil, fmt.Errorf("%w: public asset count", ErrInvalidCandidate)
	}
	if len(raw) == 0 && !allowEmpty {
		return nil, fmt.Errorf("%w: public asset count", ErrInvalidCandidate)
	}
	type assetKey struct {
		kind string
		name string
	}
	seen := make(map[assetKey]struct{}, len(raw))
	assets := make([]PublicAssetInfo, 0, len(raw))
	for _, asset := range raw {
		switch asset.Kind {
		case "prompt", "skill", "fixture", "public_test":
		default:
			return nil, fmt.Errorf("%w: public asset kind", ErrInvalidCandidate)
		}
		if err := validateSingleLinePublicText(asset.Name, "public asset name", maxIdentifierBytes); err != nil {
			return nil, err
		}
		if !publicAssetNameRe.MatchString(asset.Name) {
			return nil, fmt.Errorf("%w: public asset name", ErrInvalidCandidate)
		}
		if !isLowerHexSHA256(asset.SHA256) || asset.Size <= 0 {
			return nil, fmt.Errorf("%w: public asset metadata", ErrInvalidCandidate)
		}
		key := assetKey{kind: asset.Kind, name: asset.Name}
		if _, duplicate := seen[key]; duplicate {
			return nil, fmt.Errorf("%w: duplicate public asset", ErrInvalidCandidate)
		}
		seen[key] = struct{}{}
		assets = append(assets, asset)
	}
	sort.Slice(assets, func(i, j int) bool {
		if assets[i].Kind != assets[j].Kind {
			return assets[i].Kind < assets[j].Kind
		}
		return assets[i].Name < assets[j].Name
	})
	return assets, nil
}

func normalizeDevDatasetSnapshot(
	snapshot DevDatasetSnapshot,
	wantID, wantVersion string,
) (DevDatasetSnapshot, error) {
	ref := snapshot.Ref
	if ref.Role != DatasetDev || ref.ID != wantID || ref.Version != wantVersion {
		return DevDatasetSnapshot{}, fmt.Errorf("%w: dev dataset reference", ErrInvalidCandidate)
	}
	if err := validatePublicIdentifier(ref.ID, "dev dataset reference"); err != nil {
		return DevDatasetSnapshot{}, err
	}
	if err := validatePublicIdentifier(ref.Version, "dev dataset reference"); err != nil {
		return DevDatasetSnapshot{}, err
	}
	if !isLowerHexSHA256(ref.SHA256) || ref.CaseCount < 1 ||
		ref.CaseCount > maxProposalDevCases ||
		len(snapshot.Cases) != ref.CaseCount {
		return DevDatasetSnapshot{}, fmt.Errorf("%w: dev dataset reference", ErrInvalidCandidate)
	}
	seen := make(map[string]struct{}, len(snapshot.Cases))
	cases := make([]DevCaseView, 0, len(snapshot.Cases))
	for _, raw := range snapshot.Cases {
		if err := validateDevCaseView(raw); err != nil {
			return DevDatasetSnapshot{}, err
		}
		if _, duplicate := seen[raw.CaseID]; duplicate {
			return DevDatasetSnapshot{}, fmt.Errorf("%w: duplicate dev case", ErrInvalidCandidate)
		}
		seen[raw.CaseID] = struct{}{}
		cases = append(cases, cloneDevCaseView(raw))
	}
	sort.Slice(cases, func(i, j int) bool {
		return cases[i].CaseID < cases[j].CaseID
	})
	return DevDatasetSnapshot{Ref: ref, Cases: cases}, nil
}

func validateDevCaseView(view DevCaseView) error {
	if err := validatePublicIdentifier(view.CaseID, "dev case id"); err != nil {
		return err
	}
	if err := validatePublicTaskClass(view.TaskClass, "dev case task class"); err != nil {
		return err
	}
	if err := validatePublicText(view.PublicTask, "dev case public task", false, maxPublicTaskBytes); err != nil {
		return err
	}
	if err := validatePublicStringList(view.PublicTestNames, "dev case public test names"); err != nil {
		return err
	}
	if err := validatePublicStringList(view.FailureCodes, "dev case failure codes"); err != nil {
		return err
	}
	return nil
}

func validatePublicStringList(values []string, label string) error {
	if len(values) > maxProposalCaseListValues {
		return fmt.Errorf("%w: %s count", ErrInvalidCandidate, label)
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if err := validateSingleLinePublicText(value, label, maxPublicListValueBytes); err != nil {
			return err
		}
		if _, duplicate := seen[value]; duplicate {
			return fmt.Errorf("%w: duplicate %s", ErrInvalidCandidate, label)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func cloneDevCaseView(view DevCaseView) DevCaseView {
	cloned := view
	if view.PublicTestNames != nil {
		cloned.PublicTestNames = append([]string(nil), view.PublicTestNames...)
	}
	if view.FailureCodes != nil {
		cloned.FailureCodes = append([]string(nil), view.FailureCodes...)
	}
	return cloned
}

func validateProposalRequestShape(request ProposalRequest) error {
	if !isLowerHexSHA256(request.ProjectIDHash) ||
		!parentVersionRe.MatchString(request.ParentVersionID) {
		return fmt.Errorf("%w: proposal identity", ErrInvalidCandidate)
	}
	if len(request.Evidence) < 1 || len(request.Evidence) > maxEvidenceIDs {
		return fmt.Errorf("%w: proposal evidence count", ErrInvalidCandidate)
	}
	seenEvidence := make(map[string]struct{}, len(request.Evidence))
	for _, excerpt := range request.Evidence {
		if err := validateExperienceExcerpt(excerpt); err != nil {
			return err
		}
		if _, duplicate := seenEvidence[excerpt.ID]; duplicate {
			return fmt.Errorf("%w: duplicate proposal evidence", ErrInvalidCandidate)
		}
		seenEvidence[excerpt.ID] = struct{}{}
	}
	if len(request.DevCases) < 1 || len(request.DevCases) > maxProposalDevCases {
		return fmt.Errorf("%w: proposal dev cases", ErrInvalidCandidate)
	}
	seenCases := make(map[string]struct{}, len(request.DevCases))
	for _, view := range request.DevCases {
		if err := validateDevCaseView(view); err != nil {
			return err
		}
		if _, duplicate := seenCases[view.CaseID]; duplicate {
			return fmt.Errorf("%w: duplicate proposal dev case", ErrInvalidCandidate)
		}
		seenCases[view.CaseID] = struct{}{}
	}
	if err := request.BaseFingerprint.Validate(); err != nil {
		return fmt.Errorf("%w: proposal base fingerprint", ErrInvalidCandidate)
	}
	if _, err := normalizePublicAssets(request.BaseAssets, true); err != nil {
		return err
	}
	if request.ParentVersionID == "base" {
		if request.ActiveVersion != nil {
			return fmt.Errorf("%w: proposal active version", ErrInvalidCandidate)
		}
	} else {
		if request.ActiveVersion == nil ||
			!parentVersionRe.MatchString(request.ActiveVersion.VersionID) ||
			request.ActiveVersion.VersionID == "base" ||
			request.ActiveVersion.VersionID != request.ParentVersionID {
			return fmt.Errorf("%w: proposal active version", ErrInvalidCandidate)
		}
		if _, err := normalizePublicAssets(request.ActiveVersion.Artifacts, false); err != nil {
			return err
		}
	}
	return nil
}

func validateExperienceExcerpt(excerpt ExperienceExcerpt) error {
	if !evidenceIDRe.MatchString(excerpt.ID) {
		return fmt.Errorf("%w: proposal evidence id", ErrInvalidCandidate)
	}
	if excerpt.Outcome != string(experience.OutcomeSuccess) &&
		excerpt.Outcome != string(experience.OutcomeFailure) {
		return fmt.Errorf("%w: proposal evidence outcome", ErrInvalidCandidate)
	}
	if err := validatePublicTaskClass(
		excerpt.TaskClass,
		"proposal evidence task class",
	); err != nil {
		return err
	}
	if err := validatePublicText(excerpt.Summary, "proposal evidence summary", false, maxExperienceSummary); err != nil {
		return err
	}
	if err := validatePublicText(
		excerpt.FinalAnswerDigest,
		"proposal evidence final answer digest",
		true,
		maxFinalAnswerDigest,
	); err != nil {
		return err
	}
	if excerpt.Caution != "" {
		if err := validatePublicText(excerpt.Caution, "proposal evidence caution", false, maxLessonText); err != nil {
			return err
		}
	}
	return nil
}

func validatePublicIdentifier(value, label string) error {
	if err := validateSingleLinePublicText(value, label, maxIdentifierBytes); err != nil {
		return err
	}
	if !publicPathFreeIdentifierRe.MatchString(value) {
		return fmt.Errorf("%w: %s", ErrInvalidCandidate, label)
	}
	return nil
}

func validatePublicTaskClass(value, label string) error {
	if err := validateSingleLinePublicText(value, label, maxIdentifierBytes); err != nil {
		return err
	}
	if !publicTaskClassRe.MatchString(value) {
		return fmt.Errorf("%w: %s", ErrInvalidCandidate, label)
	}
	return nil
}

func validatePublicText(value, label string, allowEmpty bool, maxBytes int) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: %s utf-8", ErrInvalidCandidate, label)
	}
	if len(value) > maxBytes || (!allowEmpty && strings.TrimSpace(value) == "") {
		return fmt.Errorf("%w: %s size", ErrInvalidCandidate, label)
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return fmt.Errorf("%w: %s control character", ErrInvalidCandidate, label)
		}
	}
	if containsSecret(value) {
		return sensitiveCandidateError()
	}
	if containsHiddenProposalMarker(value) {
		return sensitiveCandidateError()
	}
	if containsForbiddenBoundary(value) {
		return fmt.Errorf("%w: %s boundary", ErrInvalidCandidate, label)
	}
	for _, r := range value {
		if unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: %s control character", ErrInvalidCandidate, label)
		}
	}
	return nil
}

func containsHiddenProposalMarker(value string) bool {
	normalized := strings.ReplaceAll(normalizeForSecurityScan(value), `\`, `/`)
	if matchesHiddenProposalMarker(normalized) {
		return true
	}
	if !strings.Contains(normalized, "//") &&
		!strings.Contains(normalized, "/./") &&
		!strings.Contains(normalized, "/../") {
		return false
	}
	segments := strings.Split(normalized, "/")
	canonical := make([]string, 0, len(segments))
	for _, segment := range segments {
		switch segment {
		case "", ".":
			continue
		case "..":
			if len(canonical) > 0 {
				canonical = canonical[:len(canonical)-1]
			}
		default:
			canonical = append(canonical, segment)
		}
	}
	return matchesHiddenProposalMarker("/" + strings.Join(canonical, "/") + "/")
}

func matchesHiddenProposalMarker(normalized string) bool {
	for _, marker := range hiddenProposalMarkers {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

func validateSingleLinePublicText(value, label string, maxBytes int) error {
	if err := validatePublicText(value, label, false, maxBytes); err != nil {
		return err
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: %s control character", ErrInvalidCandidate, label)
		}
	}
	return nil
}

func proposalRequestSHA256(request ProposalRequest) (string, error) {
	encoded, err := encodeProposalRequest(request)
	if err != nil {
		return "", err
	}
	return sha256Hex(encoded), nil
}

func encodeProposalRequest(request ProposalRequest) ([]byte, error) {
	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("%w: proposal request encoding", ErrInvalidCandidate)
	}
	if len(encoded) > maxProposalRequestBytes {
		return nil, fmt.Errorf("%w: proposal request size", ErrInvalidCandidate)
	}
	return encoded, nil
}

func cloneProposalRequest(request ProposalRequest) ProposalRequest {
	cloned := request
	if request.Evidence != nil {
		cloned.Evidence = append([]ExperienceExcerpt(nil), request.Evidence...)
	}
	if request.DevCases != nil {
		cloned.DevCases = make([]DevCaseView, len(request.DevCases))
		for i := range request.DevCases {
			cloned.DevCases[i] = cloneDevCaseView(request.DevCases[i])
		}
	}
	if request.BaseAssets != nil {
		cloned.BaseAssets = append([]PublicAssetInfo(nil), request.BaseAssets...)
	}
	if request.ActiveVersion != nil {
		active := *request.ActiveVersion
		if active.Artifacts != nil {
			active.Artifacts = append([]PublicAssetInfo(nil), active.Artifacts...)
		}
		cloned.ActiveVersion = &active
	}
	return cloned
}

func validateProposerIdentity(proposer Proposer) (ProposerMetadata, error) {
	registry, ok := proposer.(interface {
		ProposerMetadata() ProposerMetadata
	})
	if !ok {
		return ProposerMetadata{}, fmt.Errorf("%w: proposer metadata capability", ErrInvalidConfig)
	}
	metadata := registry.ProposerMetadata()
	if !validProposerMetadataValue(metadata.Model, false) ||
		!validProposerMetadataValue(metadata.PromptVersion, true) {
		return ProposerMetadata{}, fmt.Errorf("%w: proposer metadata", ErrInvalidConfig)
	}
	return metadata, nil
}

func validProposerMetadataValue(value string, allowEmpty bool) bool {
	if allowEmpty && value == "" {
		return true
	}
	return identifierRe.MatchString(value) &&
		len(value) <= maxIdentifierBytes &&
		!containsSecret(value) &&
		!containsForbiddenBoundary(value)
}

func validateCandidateProposerMetadata(metadata ProposerMetadata, candidate Candidate) error {
	if candidate.ProposerModel != metadata.Model ||
		candidate.ProposerPromptVersion != metadata.PromptVersion {
		return fmt.Errorf("%w: proposer metadata mismatch", ErrInvalidCandidate)
	}
	return nil
}

func sanitizeProposerError(err error) error {
	if contextErr := mapContextError(err); contextErr != nil {
		return contextErr
	}
	for _, target := range []error{
		ErrDisabled,
		ErrInvalidConfig,
		ErrKillSwitch,
		ErrInvalidCandidate,
		ErrSensitiveData,
		ErrIDConflict,
		ErrStale,
		ErrCASConflict,
		ErrNotFound,
		ErrStoreBusy,
		ErrCorruptStore,
		ErrIsolationUnverified,
		ErrGateNotPromoted,
		ErrRunnerUnavailable,
		ErrIO,
	} {
		if errors.Is(err, target) {
			return preserveErrorClass(
				err,
				fmt.Errorf("%w: proposer failed", target),
			)
		}
	}
	return preserveErrorClass(err, fmt.Errorf("%w: proposer failed", ErrIO))
}

func sanitizeSourceError(label string, err error) error {
	if contextErr := mapContextError(err); contextErr != nil {
		return contextErr
	}
	for _, target := range []error{
		ErrDisabled,
		ErrInvalidConfig,
		ErrKillSwitch,
		ErrInvalidCandidate,
		ErrSensitiveData,
		ErrStale,
		ErrNotFound,
		ErrStoreBusy,
		ErrCorruptStore,
		ErrIO,
	} {
		if errors.Is(err, target) {
			return preserveErrorClass(
				err,
				fmt.Errorf("%w: %s source failed", target, label),
			)
		}
	}
	return preserveErrorClass(
		err,
		fmt.Errorf("%w: %s source failed", ErrIO, label),
	)
}

func mapExperienceReadError(err error) error {
	if contextErr := mapContextError(err); contextErr != nil {
		return contextErr
	}
	switch {
	case errors.Is(err, experience.ErrDisabled):
		return fmt.Errorf("%w: experience disabled", ErrDisabled)
	case errors.Is(err, experience.ErrInvalidConfig):
		return fmt.Errorf("%w: experience config", ErrInvalidConfig)
	case errors.Is(err, experience.ErrKillSwitch):
		return fmt.Errorf("%w: experience kill switch", ErrKillSwitch)
	case errors.Is(err, experience.ErrStoreBusy):
		return fmt.Errorf("%w: experience store busy", ErrStoreBusy)
	case errors.Is(err, experience.ErrCorruptStore):
		return fmt.Errorf("%w: experience store corrupt", ErrCorruptStore)
	case errors.Is(err, experience.ErrIO):
		return fmt.Errorf("%w: experience read failed", ErrIO)
	case errors.Is(err, experience.ErrScopeRejected), errors.Is(err, experience.ErrInvalidQuery):
		return fmt.Errorf("%w: evidence project", ErrInvalidCandidate)
	case errors.Is(err, experience.ErrInvalidCapture):
		return fmt.Errorf("%w: experience capture", ErrInvalidCandidate)
	case errors.Is(err, experience.ErrIDConflict):
		return fmt.Errorf("%w: experience record identity", ErrIDConflict)
	case errors.Is(err, experience.ErrNotFound):
		return classifyError(
			fmt.Errorf("%w: evidence inactive", ErrStale),
			ErrorClassStaleEvidence,
		)
	case errors.Is(err, experience.ErrSensitiveData):
		return fmt.Errorf("%w: %w", ErrInvalidCandidate, ErrSensitiveData)
	default:
		return fmt.Errorf("%w: experience read failed", ErrIO)
	}
}

func mapVersionStoreError(operation string, err error) error {
	if contextErr := mapContextError(err); contextErr != nil {
		return contextErr
	}
	for _, target := range []error{
		ErrDisabled,
		ErrInvalidConfig,
		ErrKillSwitch,
		ErrInvalidCandidate,
		ErrSensitiveData,
		ErrIDConflict,
		ErrStale,
		ErrCASConflict,
		ErrNotFound,
		ErrStoreBusy,
		ErrCorruptStore,
		ErrIsolationUnverified,
		ErrGateNotPromoted,
	} {
		if errors.Is(err, target) {
			return preserveErrorClass(
				err,
				fmt.Errorf("%w: %s", target, operation),
			)
		}
	}
	return preserveErrorClass(err, fmt.Errorf("%w: %s", ErrIO, operation))
}

func mapContextError(err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return nil
}

// LoadVersion is an optional concrete-store capability used to project active
// version Artifact metadata without changing the public VersionStore contract.
func (s *FileVersionStore) LoadVersion(
	ctx context.Context,
	projectHash, versionID string,
) (version Version, err error) {
	if err = storeContextErr(ctx); err != nil {
		return Version{}, err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return Version{}, err
	}
	project, err := s.openProjectRoot(projectHash, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Version{}, storeNotFound("project")
		}
		return Version{}, err
	}
	defer func() {
		err = mergeStoreCleanupError(err, project.close(), "close project directory")
	}()
	version, err = s.loadVersionFileAt(project, versionID)
	if contextErr := storeContextErr(ctx); contextErr != nil {
		return Version{}, contextErr
	}
	if err != nil {
		return Version{}, err
	}
	return version, nil
}

// LoadCandidate is an optional concrete-store capability used when promoting
// an evaluation report without changing the public VersionStore contract.
func (s *FileVersionStore) LoadCandidate(
	ctx context.Context,
	projectHash, candidateID string,
) (candidate Candidate, err error) {
	if err = storeContextErr(ctx); err != nil {
		return Candidate{}, err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return Candidate{}, err
	}
	project, err := s.openProjectRoot(projectHash, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Candidate{}, storeNotFound("project")
		}
		return Candidate{}, err
	}
	defer func() {
		err = mergeStoreCleanupError(err, project.close(), "close project directory")
	}()
	candidate, err = s.loadCandidateByIDAt(project, candidateID)
	if contextErr := storeContextErr(ctx); contextErr != nil {
		return Candidate{}, contextErr
	}
	if err != nil {
		return Candidate{}, err
	}
	return candidate, nil
}
