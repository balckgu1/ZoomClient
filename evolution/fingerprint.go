package evolution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
)

// StaleResult reports whether a stored version still matches its current
// dependencies.
type StaleResult struct {
	Stale       bool     `json:"stale"`
	ReasonCodes []string `json:"reason_codes"`
}

const (
	staleReasonBasePrompt       = "base_prompt"
	staleReasonBaseSkills       = "base_skills"
	staleReasonToolSchema       = "tool_schema"
	staleReasonPermissionPolicy = "permission_policy"
	staleReasonModelIdentity    = "model_identity"
	staleReasonRuntimeSchema    = "runtime_schema"
	staleReasonDevDataset       = "dev_dataset"
	staleReasonPromoDataset     = "promo_dataset"
	staleReasonFinalDataset     = "final_dataset"
	staleReasonPolicy           = "policy"
	staleReasonPromotionReport  = "promotion_report"
	staleReasonFinalReport      = "final_report"
	staleReasonActiveDependency = "active_dependency"
	staleReasonEvidence         = "stale_evidence"
)

// CheckStale validates a stored version graph and referenced evidence, then
// compares its frozen dependencies with the current base assets and active
// manifest.
func (s *Service) CheckStale(ctx context.Context, versionID string) (StaleResult, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return StaleResult{}, err
	}
	if err := s.requireStaleDependencies(); err != nil {
		return StaleResult{}, err
	}
	if err := validateVersionID(versionID); err != nil {
		return StaleResult{}, mapVersionStoreError("stale version", err)
	}

	graph, err := s.loadStaleVersionGraph(ctx, versionID)
	if err != nil {
		return StaleResult{}, err
	}
	reasons := make(map[string]struct{})
	if err = s.checkCandidateEvidenceFreshness(ctx, graph.candidate); err != nil {
		if errors.Is(err, ErrStale) {
			reasons[staleReasonEvidence] = struct{}{}
		} else {
			return StaleResult{}, err
		}
	}
	baseSnapshot, err := s.loadBaseSnapshot(ctx)
	if err != nil {
		return StaleResult{}, err
	}

	compareStaleBase(reasons, graph.candidate.CandidateFingerprint.Base, baseSnapshot.Fingerprint)
	compareStaleBase(reasons, graph.version.CandidateFingerprint.Base, baseSnapshot.Fingerprint)
	compareStaleBase(reasons, graph.dependencies.Base, baseSnapshot.Fingerprint)
	currentPolicySHA256 := GatePolicySHA256(s.cfg.Gate)
	if graph.version.PolicySHA256 != currentPolicySHA256 ||
		graph.dependencies.PolicySHA256 != currentPolicySHA256 {
		reasons[staleReasonPolicy] = struct{}{}
	}

	active, exists, err := s.loadStaleActiveManifest(ctx)
	if err != nil {
		return StaleResult{}, err
	}
	if exists {
		if active.Dependencies.PolicySHA256 != currentPolicySHA256 {
			reasons[staleReasonPolicy] = struct{}{}
		}
		if graph.version.ID == active.ActiveVersionID {
			compareStaleDependencies(reasons, graph.dependencies, active.Dependencies)
			if !activePreviousGoodMatches(graph.version, active) {
				reasons[staleReasonActiveDependency] = struct{}{}
			}
		} else {
			compareStaleSharedDependencies(reasons, graph.dependencies, active.Dependencies)
		}
	}

	if len(reasons) == 0 {
		return StaleResult{ReasonCodes: []string{}}, nil
	}
	reasonCodes := make([]string, 0, len(reasons))
	for reason := range reasons {
		reasonCodes = append(reasonCodes, reason)
	}
	sort.Strings(reasonCodes)
	return StaleResult{Stale: true, ReasonCodes: reasonCodes}, nil
}

func (s *Service) requireStaleDependencies() error {
	if s == nil || validateEvolutionProjectID(s.projectID) != nil ||
		!isLowerHexSHA256(s.projectHash) || s.store == nil ||
		s.baseAssets == nil || s.experience == nil || s.clock == nil {
		return fmt.Errorf("%w: stale dependency", ErrInvalidConfig)
	}
	return nil
}

func (s *Service) checkCandidateEvidenceFreshness(
	ctx context.Context,
	candidate Candidate,
) error {
	if err := checkExecutionContext(ctx); err != nil {
		return err
	}
	if s == nil || s.experience == nil || s.clock == nil {
		return fmt.Errorf("%w: evidence freshness dependency", ErrInvalidConfig)
	}
	now, err := s.currentTime()
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return contextErr
	}
	if err != nil {
		return err
	}
	if err := checkExecutionContext(ctx); err != nil {
		return err
	}
	if _, err := s.loadControlPlaneEvidence(
		ctx,
		candidate.EvidenceIDs,
		now,
	); err != nil {
		if contextErr := checkExecutionContext(ctx); contextErr != nil {
			return contextErr
		}
		return err
	}
	return checkExecutionContext(ctx)
}

func (s *Service) loadStaleVersionGraph(
	ctx context.Context,
	versionID string,
) (validatedVersionGraph, error) {
	if store, ok := s.store.(*FileVersionStore); ok {
		if store == nil {
			return validatedVersionGraph{}, fmt.Errorf("%w: stale dependency", ErrInvalidConfig)
		}
		return s.loadFileStaleVersionGraph(ctx, store, versionID)
	}
	return s.loadInterfaceStaleVersionGraph(ctx, versionID)
}

func (s *Service) loadFileStaleVersionGraph(
	ctx context.Context,
	store *FileVersionStore,
	versionID string,
) (graph validatedVersionGraph, err error) {
	if err = checkExecutionContext(ctx); err != nil {
		return validatedVersionGraph{}, err
	}
	if _, err = store.projectDir(s.projectHash); err != nil {
		return validatedVersionGraph{}, mapVersionStoreError("open stale project", err)
	}
	project, err := store.openProjectRoot(s.projectHash, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = storeNotFound("project")
		}
		return validatedVersionGraph{}, mapVersionStoreError("open stale project", err)
	}
	defer func() {
		err = mergeStoreCleanupError(err, project.close(), "close stale project directory")
	}()

	version, err := store.loadVersionFileAt(project, versionID)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return validatedVersionGraph{}, contextErr
	}
	if err != nil {
		return validatedVersionGraph{}, mapVersionStoreError("load stale version", err)
	}
	graph, err = store.validateVersionGraphAt(
		project,
		s.projectHash,
		version,
		true,
		false,
		true,
	)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return validatedVersionGraph{}, contextErr
	}
	if err != nil {
		return validatedVersionGraph{}, mapVersionStoreError("validate stale version graph", err)
	}
	return graph, nil
}

type staleVersionLoader interface {
	LoadVersion(ctx context.Context, projectHash, versionID string) (Version, error)
}

type staleCandidateLoader interface {
	LoadCandidate(ctx context.Context, projectHash, candidateID string) (Candidate, error)
}

func (s *Service) loadInterfaceStaleVersionGraph(
	ctx context.Context,
	versionID string,
) (validatedVersionGraph, error) {
	versionLoader, ok := s.store.(staleVersionLoader)
	if !ok {
		return validatedVersionGraph{}, fmt.Errorf(
			"%w: stale version loader unavailable",
			ErrInvalidConfig,
		)
	}
	candidateLoader, ok := s.store.(staleCandidateLoader)
	if !ok {
		return validatedVersionGraph{}, fmt.Errorf(
			"%w: stale candidate loader unavailable",
			ErrInvalidConfig,
		)
	}
	return s.reconstructStaleVersionGraph(
		ctx,
		versionLoader,
		candidateLoader,
		versionID,
		true,
		make(map[string]struct{}),
	)
}

func (s *Service) reconstructStaleVersionGraph(
	ctx context.Context,
	versionLoader staleVersionLoader,
	candidateLoader staleCandidateLoader,
	versionID string,
	requireFinal bool,
	visited map[string]struct{},
) (validatedVersionGraph, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return validatedVersionGraph{}, err
	}
	if _, cycle := visited[versionID]; cycle {
		return validatedVersionGraph{}, staleCorrupt("version parent cycle")
	}
	version, err := versionLoader.LoadVersion(ctx, s.projectHash, versionID)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return validatedVersionGraph{}, contextErr
	}
	if err != nil {
		return validatedVersionGraph{}, mapVersionStoreError("load stale version", err)
	}
	if err = validateVersionObject(version); err != nil {
		return validatedVersionGraph{}, mapVersionStoreError("validate stale version", err)
	}
	if version.ProjectIDHash != s.projectHash || version.ID != versionID {
		return validatedVersionGraph{}, staleCorrupt("version identity")
	}
	visited[versionID] = struct{}{}

	candidate, err := candidateLoader.LoadCandidate(
		ctx,
		s.projectHash,
		version.CandidateID,
	)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return validatedVersionGraph{}, contextErr
	}
	if err != nil {
		return validatedVersionGraph{}, mapVersionStoreError("load stale candidate", err)
	}
	if err = ValidateCandidate(candidate); err != nil {
		return validatedVersionGraph{}, mapVersionStoreError("validate stale candidate", err)
	}
	if candidate.ProjectIDHash != s.projectHash ||
		candidate.ID != version.CandidateID ||
		candidate.ParentVersionID != version.ParentVersionID ||
		candidate.ContentSHA256 != version.CandidateSHA256 ||
		candidate.CandidateFingerprint != version.CandidateFingerprint {
		return validatedVersionGraph{}, staleCorrupt("version candidate reference")
	}
	expectedArtifacts := make([]ArtifactRef, 0, len(candidate.Artifacts))
	for _, artifact := range candidate.Artifacts {
		expectedArtifacts = append(expectedArtifacts, ArtifactRef{
			Kind:   artifact.Kind,
			Name:   artifact.Name,
			SHA256: artifact.SHA256,
			Size:   artifact.Size,
		})
	}
	if !reflect.DeepEqual(version.Artifacts, expectedArtifacts) {
		return validatedVersionGraph{}, staleCorrupt("version artifact references")
	}

	promotion, err := s.loadStalePromotionReport(ctx, version, candidate)
	if err != nil {
		return validatedVersionGraph{}, err
	}
	if version.ParentVersionID != storeBaseParentVersionID {
		if _, err = s.reconstructStaleVersionGraph(
			ctx,
			versionLoader,
			candidateLoader,
			version.ParentVersionID,
			false,
			visited,
		); err != nil {
			return validatedVersionGraph{}, err
		}
	}

	graph := validatedVersionGraph{
		version:   version,
		candidate: candidate,
		promotion: promotion,
	}
	if !requireFinal {
		return graph, nil
	}
	final, err := s.loadStaleFinalReport(ctx, version, candidate)
	if err != nil {
		return validatedVersionGraph{}, err
	}
	graph.final = final
	graph.dependencies = ActiveDependencies{
		Base:                  candidate.CandidateFingerprint.Base,
		DevDatasetSHA256:      candidate.CandidateFingerprint.DevDatasetSHA256,
		PromoDatasetSHA256:    promotion.Raw.Dataset.SHA256,
		FinalDatasetSHA256:    final.Raw.Dataset.SHA256,
		PolicySHA256:          version.PolicySHA256,
		PromotionReportSHA256: promotion.ContentSHA256,
		FinalReportSHA256:     final.ContentSHA256,
	}
	if err := validateActiveDependencies(graph.dependencies); err != nil {
		return validatedVersionGraph{}, mapVersionStoreError("validate stale dependencies", err)
	}
	return graph, nil
}

func (s *Service) loadStalePromotionReport(
	ctx context.Context,
	version Version,
	candidate Candidate,
) (EvaluationReport, error) {
	reports, err := s.store.FindReports(ctx, s.projectHash, ReportFilter{
		Kind: ReportPromotion,
	})
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EvaluationReport{}, contextErr
	}
	if err != nil {
		return EvaluationReport{}, mapVersionStoreError("find stale promotion report", err)
	}
	matches := make([]EvaluationReport, 0, 1)
	for _, report := range reports {
		if err := validateStaleEvaluationReport(report, s.projectHash); err != nil {
			return EvaluationReport{}, err
		}
		if report.ID == version.PromotionReportID {
			matches = append(matches, report)
		}
	}
	if len(matches) == 0 {
		return EvaluationReport{}, fmt.Errorf("%w: stale promotion report", ErrNotFound)
	}
	if len(matches) > 1 {
		return EvaluationReport{}, staleCorrupt("stale promotion report")
	}
	promotion := matches[0]
	if promotion.Raw.Kind != ReportPromotion ||
		promotion.Raw.CandidateID != candidate.ID ||
		promotion.Raw.CandidateSHA256 != candidate.ContentSHA256 ||
		promotion.Raw.ParentVersionID != candidate.ParentVersionID ||
		promotion.Raw.TargetVersionID != "" ||
		promotion.Raw.PolicySHA256 != version.PolicySHA256 ||
		promotion.Raw.CandidateFingerprint != candidate.CandidateFingerprint ||
		promotion.Raw.Dataset.Role != DatasetPromo {
		return EvaluationReport{}, staleCorrupt("promotion report reference")
	}
	if err := validatePromotedReport(promotion); err != nil {
		return EvaluationReport{}, mapVersionStoreError("validate stale promotion report", err)
	}
	return promotion, nil
}

func (s *Service) loadStaleFinalReport(
	ctx context.Context,
	version Version,
	candidate Candidate,
) (EvaluationReport, error) {
	reports, err := s.store.FindReports(ctx, s.projectHash, ReportFilter{
		Kind: ReportFinal,
	})
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return EvaluationReport{}, contextErr
	}
	if err != nil {
		return EvaluationReport{}, mapVersionStoreError("find stale final report", err)
	}
	matches := make([]EvaluationReport, 0, 1)
	for _, report := range reports {
		if err := validateStaleEvaluationReport(report, s.projectHash); err != nil {
			return EvaluationReport{}, err
		}
		raw := report.Raw
		if raw.Kind != ReportFinal ||
			raw.ProjectIDHash != s.projectHash ||
			raw.CandidateID != candidate.ID ||
			raw.CandidateSHA256 != candidate.ContentSHA256 ||
			raw.ParentVersionID != version.ParentVersionID ||
			raw.TargetVersionID != version.ID ||
			raw.PolicySHA256 != version.PolicySHA256 ||
			raw.CandidateFingerprint != candidate.CandidateFingerprint ||
			raw.Dataset.Role != DatasetFinal {
			continue
		}
		matches = append(matches, report)
	}
	if len(matches) == 0 {
		return EvaluationReport{}, fmt.Errorf("%w: stale final report", ErrGateNotPromoted)
	}
	if len(matches) > 1 {
		return EvaluationReport{}, fmt.Errorf("%w: stale final report", ErrIDConflict)
	}
	final := matches[0]
	if err := validatePromotedReport(final); err != nil {
		return EvaluationReport{}, mapVersionStoreError("validate stale final report", err)
	}
	return final, nil
}

func validateStaleEvaluationReport(report EvaluationReport, projectHash string) error {
	if err := validateEvaluationReportObject(report); err != nil {
		return mapVersionStoreError("validate stale evaluation report", err)
	}
	if report.ProjectIDHash != projectHash {
		return staleCorrupt("stale report project")
	}
	return nil
}

func (s *Service) loadStaleActiveManifest(
	ctx context.Context,
) (ActiveManifest, bool, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, false, err
	}
	manifest, err := s.store.Active(ctx, s.projectHash)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return ActiveManifest{}, false, contextErr
	}
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ActiveManifest{}, false, nil
		}
		return ActiveManifest{}, false, mapVersionStoreError("active manifest", err)
	}
	if err := validateActiveManifestObject(manifest); err != nil {
		return ActiveManifest{}, false, mapVersionStoreError("active manifest", err)
	}
	if manifest.ProjectIDHash != s.projectHash {
		return ActiveManifest{}, false, staleCorrupt("active manifest project")
	}
	return manifest, true, nil
}

func compareStaleBase(
	reasons map[string]struct{},
	frozen, current BaseFingerprint,
) {
	if frozen.BasePromptSHA256 != current.BasePromptSHA256 {
		reasons[staleReasonBasePrompt] = struct{}{}
	}
	if frozen.BaseSkillsSHA256 != current.BaseSkillsSHA256 {
		reasons[staleReasonBaseSkills] = struct{}{}
	}
	if frozen.ToolSchemaSHA256 != current.ToolSchemaSHA256 {
		reasons[staleReasonToolSchema] = struct{}{}
	}
	if frozen.PermissionPolicySHA256 != current.PermissionPolicySHA256 {
		reasons[staleReasonPermissionPolicy] = struct{}{}
	}
	if frozen.ModelIdentitySHA256 != current.ModelIdentitySHA256 {
		reasons[staleReasonModelIdentity] = struct{}{}
	}
	if frozen.RuntimeSchemaSHA256 != current.RuntimeSchemaSHA256 {
		reasons[staleReasonRuntimeSchema] = struct{}{}
	}
}

func compareStaleDependencies(
	reasons map[string]struct{},
	frozen, active ActiveDependencies,
) {
	compareStaleSharedDependencies(reasons, frozen, active)
	if frozen.PromotionReportSHA256 != active.PromotionReportSHA256 {
		reasons[staleReasonPromotionReport] = struct{}{}
	}
	if frozen.FinalReportSHA256 != active.FinalReportSHA256 {
		reasons[staleReasonFinalReport] = struct{}{}
	}
}

func compareStaleSharedDependencies(
	reasons map[string]struct{},
	frozen, active ActiveDependencies,
) {
	compareStaleBase(reasons, frozen.Base, active.Base)
	if frozen.DevDatasetSHA256 != active.DevDatasetSHA256 {
		reasons[staleReasonDevDataset] = struct{}{}
	}
	if frozen.PromoDatasetSHA256 != active.PromoDatasetSHA256 {
		reasons[staleReasonPromoDataset] = struct{}{}
	}
	if frozen.FinalDatasetSHA256 != active.FinalDatasetSHA256 {
		reasons[staleReasonFinalDataset] = struct{}{}
	}
	if frozen.PolicySHA256 != active.PolicySHA256 {
		reasons[staleReasonPolicy] = struct{}{}
	}
}

func activePreviousGoodMatches(version Version, active ActiveManifest) bool {
	expectedPreviousGood := version.ParentVersionID
	if expectedPreviousGood == storeBaseParentVersionID {
		expectedPreviousGood = ""
	}
	return active.PreviousGoodVersionID == expectedPreviousGood
}

func staleCorrupt(detail string) error {
	return fmt.Errorf("%w: %s", ErrCorruptStore, detail)
}

// Validate checks that every base dependency fingerprint is a lowercase
// 64-character SHA-256 digest.
func (f BaseFingerprint) Validate() error {
	values := [...]string{
		f.BasePromptSHA256,
		f.BaseSkillsSHA256,
		f.ToolSchemaSHA256,
		f.PermissionPolicySHA256,
		f.ModelIdentitySHA256,
		f.RuntimeSchemaSHA256,
	}
	for _, value := range values {
		if !isLowerHexSHA256(value) {
			return invalidCandidate("base fingerprint")
		}
	}
	return nil
}

// Validate checks the base fingerprint and dev dataset digest.
func (f CandidateFingerprint) Validate() error {
	if err := f.Base.Validate(); err != nil {
		return err
	}
	if !isLowerHexSHA256(f.DevDatasetSHA256) {
		return invalidCandidate("candidate fingerprint")
	}
	return nil
}

func isLowerHexSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			continue
		}
		return false
	}
	return true
}
