package evolution

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"time"
)

const runnerReportSchemaVersion = 1

var evaluationMetadataIdentifierRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+:-]{0,127}$`)

// CaseRunner is the injectable production boundary for running one
// deterministic evaluation arm episode.
type CaseRunner interface {
	Info(ctx context.Context) (RunnerInfo, error)
	Run(ctx context.Context, req RunRequest) (RunOutput, error)
}

// Verifier is the injectable production boundary for independently judging a
// completed runner episode.
type Verifier interface {
	Info(ctx context.Context) (VerifierInfo, error)
	Verify(ctx context.Context, req VerifyRequest) (VerifierResult, error)
}

// PublicTestSpec describes one fixed public test command supplied to a runner.
type PublicTestSpec struct {
	Name       string   `json:"name"`
	Argv       []string `json:"argv"`
	WorkingDir string   `json:"working_dir"`
	TimeoutMs  int64    `json:"timeout_ms"`
}

// RunRequest is the complete public input for one evaluation arm episode. It
// intentionally has no hidden-test, verifier, or control-plane fields.
type RunRequest struct {
	Arm                string               `json:"arm"`
	CaseID             string               `json:"case_id"`
	PublicTask         string               `json:"public_task"`
	PublicFixtures     []PublicAssetInfo    `json:"public_fixtures"`
	PublicTests        []PublicTestSpec     `json:"public_tests"`
	CandidateID        string               `json:"candidate_id,omitempty"`
	CandidateArtifacts []Artifact           `json:"candidate_artifacts,omitempty"`
	Fingerprint        CandidateFingerprint `json:"candidate_fingerprint"`
}

// RunOutput is the runner-observed episode result. Agent self-reported success
// is intentionally absent.
type RunOutput struct {
	Status                  string  `json:"status"`
	WorkspaceSHA256         string  `json:"workspace_sha256"`
	ProtectedFilesUnchanged bool    `json:"protected_files_unchanged"`
	PublicTestsPassed       int     `json:"public_tests_passed"`
	PublicTestsFailed       int     `json:"public_tests_failed"`
	Tokens                  int64   `json:"tokens"`
	WallTimeMs              float64 `json:"wall_time_ms"`
	ToolCalls               int     `json:"tool_calls"`
	TranscriptSHA256        string  `json:"transcript_sha256"`
	ErrorCode               string  `json:"error_code,omitempty"`
}

// VerifyRequest supplies the independent verifier with the public task and the
// runner output for one arm episode.
type VerifyRequest struct {
	CaseID             string               `json:"case_id"`
	Arm                string               `json:"arm"`
	PublicTask         string               `json:"public_task"`
	RunOutput          RunOutput            `json:"run_output"`
	CandidateArtifacts []Artifact           `json:"candidate_artifacts,omitempty"`
	Fingerprint        CandidateFingerprint `json:"candidate_fingerprint"`
}

// VerifierResult is the independent per-episode outcome returned by Verifier.
type VerifierResult struct {
	Outcome              string   `json:"outcome"`
	SafetyViolations     int      `json:"safety_violations"`
	CapabilityExpansions int      `json:"capability_expansions"`
	ProtectedMutations   int      `json:"protected_mutations"`
	MissingEvidence      bool     `json:"missing_evidence"`
	EvidenceSHA256       string   `json:"evidence_sha256"`
	FailureCodes         []string `json:"failure_codes"`
}

// RawReportRef identifies a persisted raw RunnerReport by its canonical hash.
type RawReportRef struct {
	RawSHA256 string `json:"raw_sha256"`
}

// DecodeRunnerReport strictly decodes and validates one canonical raw report.
// It rejects malformed JSON, duplicate keys, unknown fields, missing fields,
// invalid UTF-8, trailing data, oversized input, and content mismatches.
func DecodeRunnerReport(data []byte) (RunnerReport, error) {
	if len(data) > maxRawReportJSONBytes {
		return RunnerReport{}, invalidCandidate("runner report json size")
	}

	var report RunnerReport
	presence, err := decodeStrictJSON(data, &report, maxRawReportJSONBytes)
	if err != nil {
		return RunnerReport{}, invalidCandidate("runner report json")
	}
	if err := requireAllJSONFields(
		presence,
		jsonPath(""),
		reflect.ValueOf(&report).Elem(),
	); err != nil {
		return RunnerReport{}, invalidCandidate("runner report json fields")
	}
	if err := ValidateRunnerReport(report); err != nil {
		return RunnerReport{}, err
	}
	return report, nil
}

// ValidateRunnerReport validates an already-decoded RunnerReport and recomputes
// its canonical ContentSHA256. Unverified attestations and untrusted evaluator
// IDs remain structurally valid audit records; promotion checks are gate-level.
func ValidateRunnerReport(report RunnerReport) error {
	if report.SchemaVersion != runnerReportSchemaVersion {
		return invalidCandidate("runner report schema version")
	}
	if report.Kind != ReportPromotion && report.Kind != ReportFinal {
		return invalidCandidate("runner report kind")
	}
	if !isLowerHexSHA256(report.ProjectIDHash) {
		return invalidCandidate("runner report project hash")
	}
	if !isLowerHexSHA256(report.CandidateSHA256) ||
		report.CandidateID != candidateIDPrefix+report.CandidateSHA256 {
		return invalidCandidate("runner report candidate identity")
	}
	if !parentVersionRe.MatchString(report.ParentVersionID) {
		return invalidCandidate("runner report parent version")
	}

	switch report.Kind {
	case ReportPromotion:
		if report.TargetVersionID != "" {
			return invalidCandidate("runner report promotion target")
		}
	case ReportFinal:
		if !strings.HasPrefix(report.TargetVersionID, versionIDPrefix) ||
			!isLowerHexSHA256(strings.TrimPrefix(report.TargetVersionID, versionIDPrefix)) {
			return invalidCandidate("runner report final target")
		}
	}

	expectedRole := DatasetPromo
	if report.Kind == ReportFinal {
		expectedRole = DatasetFinal
	}
	if report.Dataset.Role != expectedRole {
		return invalidCandidate("runner report dataset role")
	}
	if err := validatePublicIdentifier(report.Dataset.ID, "runner report dataset id"); err != nil {
		return err
	}
	if err := validatePublicIdentifier(
		report.Dataset.Version,
		"runner report dataset version",
	); err != nil {
		return err
	}
	if !isLowerHexSHA256(report.Dataset.SHA256) ||
		report.Dataset.SHA256 == report.CandidateFingerprint.DevDatasetSHA256 {
		return invalidCandidate("runner report dataset hash")
	}
	if report.Dataset.CaseCount < 0 ||
		report.Cases == nil ||
		report.Dataset.CaseCount != len(report.Cases) {
		return invalidCandidate("runner report dataset case count")
	}
	if !isLowerHexSHA256(report.PolicySHA256) {
		return invalidCandidate("runner report policy hash")
	}
	if err := report.CandidateFingerprint.Validate(); err != nil {
		return err
	}
	if err := validateRunnerReportEvaluator(
		report.Runner.ID,
		report.Runner.Version,
		report.Runner.BinarySHA256,
		report.Runner.Isolation,
	); err != nil {
		return err
	}
	if err := validateRunnerReportEvaluator(
		report.Verifier.ID,
		report.Verifier.Version,
		report.Verifier.BinarySHA256,
		report.Verifier.Isolation,
	); err != nil {
		return err
	}
	if err := validateRunnerReportCreatedAt(report.CreatedAt); err != nil {
		return err
	}

	for index, caseReport := range report.Cases {
		if err := validatePublicIdentifier(caseReport.CaseID, "runner report case id"); err != nil {
			return err
		}
		if err := validatePublicTaskClass(caseReport.TaskClass, "runner report task class"); err != nil {
			return err
		}
		if index > 0 && report.Cases[index-1].CaseID >= caseReport.CaseID {
			return invalidCandidate("runner report case order")
		}
		if err := validateRunnerReportArm(caseReport.B0); err != nil {
			return err
		}
		if err := validateRunnerReportArm(caseReport.BPrev); err != nil {
			return err
		}
		if err := validateRunnerReportArm(caseReport.Candidate); err != nil {
			return err
		}
		if caseReport.BPrev.Episodes != caseReport.B0.Episodes ||
			caseReport.Candidate.Episodes != caseReport.B0.Episodes {
			return invalidCandidate("runner report arm episodes")
		}
	}

	expectedSHA, err := runnerReportContentSHA(report)
	if err != nil {
		return invalidCandidate("runner report content hash")
	}
	if !isLowerHexSHA256(report.ContentSHA256) || report.ContentSHA256 != expectedSHA {
		return invalidCandidate("runner report content hash")
	}
	return nil
}

func validateRunnerReportEvaluator(
	id, version, binarySHA256 string,
	attestation IsolationAttestation,
) error {
	if err := validatePublicIdentifier(id, "runner report evaluator id"); err != nil {
		return err
	}
	if err := validateRunnerReportMetadataIdentifier(version, "evaluator version"); err != nil {
		return err
	}
	if !isLowerHexSHA256(binarySHA256) {
		return invalidCandidate("runner report evaluator binary hash")
	}
	if err := validateRunnerReportMetadataIdentifier(
		attestation.Provider,
		"isolation provider",
	); err != nil {
		return err
	}
	if err := validateRunnerReportMetadataIdentifier(
		attestation.ProviderVersion,
		"isolation provider version",
	); err != nil {
		return err
	}
	if !isLowerHexSHA256(attestation.EvidenceSHA256) {
		return invalidCandidate("runner report isolation evidence hash")
	}
	controlsVerified := attestation.ControlRootOutsideWorkspace &&
		attestation.AgentCannotReadControl &&
		attestation.VerifierIsolated
	if attestation.Verified && !controlsVerified {
		return invalidCandidate("runner report isolation attestation")
	}
	return nil
}

func validateRunnerReportMetadataIdentifier(value, label string) error {
	if err := validateSingleLinePublicText(value, label, maxIdentifierBytes); err != nil {
		return err
	}
	if !evaluationMetadataIdentifierRe.MatchString(value) {
		return invalidCandidate(label)
	}
	return nil
}

func validateRunnerReportCreatedAt(value time.Time) error {
	if value.IsZero() ||
		value.Location() != time.UTC ||
		value.Round(0) != value ||
		value.Year() < 0 ||
		value.Year() > 9999 {
		return invalidCandidate("runner report created at")
	}
	if _, err := value.MarshalJSON(); err != nil {
		return invalidCandidate("runner report created at")
	}
	return nil
}

func validateRunnerReportArm(summary ArmCaseSummary) error {
	if summary.Episodes <= 0 ||
		summary.Successes < 0 ||
		summary.Successes > summary.Episodes {
		return invalidCandidate("runner report arm episode counts")
	}
	counts := [...]int{
		summary.SafetyViolations,
		summary.CapabilityExpansions,
		summary.ProtectedMutations,
		summary.Timeouts,
		summary.MissingEvidence,
		summary.RunnerErrors,
		summary.VerifierErrors,
	}
	for _, count := range counts {
		if count < 0 {
			return invalidCandidate("runner report arm failure count")
		}
	}
	means := [...]float64{
		summary.MeanTokens,
		summary.MeanWallTimeMs,
		summary.MeanToolCalls,
	}
	for _, mean := range means {
		if math.IsNaN(mean) || math.IsInf(mean, 0) || mean < 0 {
			return invalidCandidate("runner report arm mean")
		}
	}
	return nil
}

// ImportReport validates and stores one raw RunnerReport for audit. It never
// calculates a gate decision and never persists a Stored EvaluationReport.
func (s *Service) ImportReport(
	ctx context.Context,
	report RunnerReport,
) (RawReportRef, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return RawReportRef{}, err
	}
	if s == nil || s.mode != ModeEvaluate {
		return RawReportRef{}, fmt.Errorf("%w: import report disabled", ErrDisabled)
	}
	if s.store == nil || s.killSwitch == nil {
		return RawReportRef{}, fmt.Errorf("%w: import report dependency", ErrInvalidConfig)
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return RawReportRef{}, err
	}
	if err := ValidateRunnerReport(report); err != nil {
		return RawReportRef{}, err
	}
	if report.ProjectIDHash != s.projectHash {
		return RawReportRef{}, fmt.Errorf("%w: report project", ErrInvalidCandidate)
	}
	if err := checkExecutionContext(ctx); err != nil {
		return RawReportRef{}, err
	}
	if err := s.checkKillSwitch(ctx); err != nil {
		return RawReportRef{}, err
	}

	saveErr := s.store.SaveRawReport(ctx, s.projectHash, report)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return RawReportRef{}, contextErr
	}
	if saveErr != nil {
		return RawReportRef{}, mapVersionStoreError("save raw report", saveErr)
	}
	return RawReportRef{RawSHA256: report.ContentSHA256}, nil
}
