package evolution

import (
	"context"
	"errors"
	"fmt"
	"sort"
)

type statusHealthProbe interface {
	health(ctx context.Context, projectHash string) (lockBusy, corrupt bool, err error)
}

type statusHealthStore interface {
	Health(ctx context.Context, projectHash string) (lockBusy, corrupt bool)
}

type statusStaleStore struct {
	VersionStore
	versionLoader   staleVersionLoader
	candidateLoader staleCandidateLoader
}

func (s *statusStaleStore) Active(
	ctx context.Context,
	projectHash string,
) (ActiveManifest, error) {
	manifest, err := s.VersionStore.Active(ctx, projectHash)
	return manifest, mapStatusVersionStoreError("status stale active", err)
}

func (s *statusStaleStore) FindReports(
	ctx context.Context,
	projectHash string,
	filter ReportFilter,
) ([]EvaluationReport, error) {
	reports, err := s.VersionStore.FindReports(ctx, projectHash, filter)
	return reports, mapStatusVersionStoreError("status stale reports", err)
}

func (s *statusStaleStore) LoadVersion(
	ctx context.Context,
	projectHash, versionID string,
) (Version, error) {
	version, err := s.versionLoader.LoadVersion(ctx, projectHash, versionID)
	return version, mapStatusVersionStoreError("status stale version", err)
}

func (s *statusStaleStore) LoadCandidate(
	ctx context.Context,
	projectHash, candidateID string,
) (Candidate, error) {
	candidate, err := s.candidateLoader.LoadCandidate(
		ctx,
		projectHash,
		candidateID,
	)
	return candidate, mapStatusVersionStoreError("status stale candidate", err)
}

func mapStatusVersionStoreError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if contextErr := mapContextError(err); contextErr != nil {
		return contextErr
	}
	if errors.Is(err, ErrIO) {
		return fmt.Errorf("%w: %s", ErrIO, operation)
	}
	return mapVersionStoreError(operation, err)
}

func (s *Service) checkStaleForStatus(
	ctx context.Context,
	versionID string,
) (StaleResult, error) {
	versionLoader, hasVersionLoader := s.store.(staleVersionLoader)
	candidateLoader, hasCandidateLoader := s.store.(staleCandidateLoader)
	if !hasVersionLoader || !hasCandidateLoader {
		return s.CheckStale(ctx, versionID)
	}
	staleService := *s
	staleService.store = &statusStaleStore{
		VersionStore:    s.store,
		versionLoader:   versionLoader,
		candidateLoader: candidateLoader,
	}
	return staleService.CheckStale(ctx, versionID)
}

// Status reports the fail-closed effective mode and read-only store metadata
// for the project bound to the Service.
func (s *Service) Status(ctx context.Context) (StatusReport, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return StatusReport{}, err
	}
	if s == nil {
		return StatusReport{}, fmt.Errorf("%w: status service", ErrInvalidConfig)
	}

	report := StatusReport{ReasonCodes: []string{}}
	effective, err := s.EffectiveMode(ctx)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return StatusReport{}, contextErr
	}
	if contextErr := mapContextError(err); contextErr != nil {
		return StatusReport{}, contextErr
	}
	report.Effective = effective
	if effective.ReasonCode == effectiveModeReasonKillSwitch {
		report.KillSwitch = true
	}
	switch {
	case errors.Is(err, ErrKillSwitch):
		report.KillSwitch = true
		return report, err
	case errors.Is(err, ErrInvalidConfig):
		return report, err
	case err != nil:
		return report, fmt.Errorf("%w: status effective mode", ErrIO)
	}

	if effective.Mode != ModeEvaluate {
		return report, nil
	}

	if s.projectHash == "" {
		if effective.Mode == ModeEvaluate {
			return report, fmt.Errorf("%w: status project", ErrInvalidConfig)
		}
		return report, nil
	}

	if s.store == nil {
		if effective.Mode == ModeEvaluate {
			return report, fmt.Errorf("%w: status store", ErrInvalidConfig)
		}
		return report, nil
	}

	activeManifest, activeErr := s.store.Active(ctx, s.projectHash)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return StatusReport{}, contextErr
	}
	if contextErr := mapContextError(activeErr); contextErr != nil {
		return StatusReport{}, contextErr
	}

	activeLoaded := false
	if activeErr != nil {
		mapped := mapStatusVersionStoreError("status active manifest", activeErr)
		switch {
		case errors.Is(mapped, ErrNotFound):
		case errors.Is(mapped, ErrCorruptStore):
			report.Corrupt = true
		case errors.Is(mapped, ErrStoreBusy):
			report.LockBusy = true
		default:
			return report, mapped
		}
	} else if validateActiveManifestObject(activeManifest) != nil ||
		activeManifest.ProjectIDHash != s.projectHash {
		report.ActiveVersionID = ""
		report.PreviousGoodVersionID = ""
		report.Generation = 0
		report.Corrupt = true
	} else {
		activeLoaded = true
		report.ActiveVersionID = activeManifest.ActiveVersionID
		report.PreviousGoodVersionID = activeManifest.PreviousGoodVersionID
		report.Generation = activeManifest.Generation
	}

	if healthProbe, ok := s.store.(statusHealthProbe); ok {
		lockBusy, corrupt, healthErr := healthProbe.health(ctx, s.projectHash)
		if contextErr := checkExecutionContext(ctx); contextErr != nil {
			return StatusReport{}, contextErr
		}
		if contextErr := mapContextError(healthErr); contextErr != nil {
			return StatusReport{}, contextErr
		}
		report.LockBusy = report.LockBusy || lockBusy
		report.Corrupt = report.Corrupt || corrupt
		if healthErr != nil {
			mapped := mapStatusVersionStoreError("status health", healthErr)
			switch {
			case errors.Is(mapped, ErrCorruptStore):
				report.Corrupt = true
			case errors.Is(mapped, ErrStoreBusy):
				report.LockBusy = true
			default:
				return report, mapped
			}
		}
	} else if healthStore, ok := s.store.(statusHealthStore); ok {
		lockBusy, corrupt := healthStore.Health(ctx, s.projectHash)
		if contextErr := checkExecutionContext(ctx); contextErr != nil {
			return StatusReport{}, contextErr
		}
		report.LockBusy = report.LockBusy || lockBusy
		report.Corrupt = report.Corrupt || corrupt
	}
	if !activeLoaded {
		return report, nil
	}

	stale, staleErr := s.checkStaleForStatus(
		ctx,
		activeManifest.ActiveVersionID,
	)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return StatusReport{}, contextErr
	}
	if contextErr := mapContextError(staleErr); contextErr != nil {
		return StatusReport{}, contextErr
	}
	if staleErr != nil {
		var evidenceUnavailable *controlPlaneEvidenceUnavailableError
		if errors.As(staleErr, &evidenceUnavailable) {
			report.Stale = true
			report.ReasonCodes = normalizeStatusReasonCodes(
				[]string{staleReasonEvidence},
			)
			return report, nil
		}
		mapped := mapStatusVersionStoreError("status stale", staleErr)
		if contextErr := mapContextError(mapped); contextErr != nil {
			return StatusReport{}, contextErr
		}
		switch {
		case errors.Is(mapped, ErrCorruptStore),
			errors.Is(mapped, ErrNotFound),
			errors.Is(mapped, ErrIDConflict),
			errors.Is(mapped, ErrInvalidCandidate),
			errors.Is(mapped, ErrGateNotPromoted):
			report.Stale = false
			report.ReasonCodes = []string{}
			report.Corrupt = true
			return report, nil
		case errors.Is(mapped, ErrStoreBusy):
			report.Stale = false
			report.ReasonCodes = []string{}
			report.LockBusy = true
			return report, nil
		default:
			return report, mapped
		}
	}

	report.Stale = stale.Stale
	report.ReasonCodes = normalizeStatusReasonCodes(stale.ReasonCodes)
	return report, nil
}

func normalizeStatusReasonCodes(reasons []string) []string {
	if len(reasons) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(reasons))
	normalized := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		if _, duplicate := seen[reason]; duplicate {
			continue
		}
		seen[reason] = struct{}{}
		normalized = append(normalized, reason)
	}
	sort.Strings(normalized)
	return normalized
}
