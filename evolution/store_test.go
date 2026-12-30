package evolution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const storeTestProjectHash = "1111111111111111111111111111111111111111111111111111111111111111"

var storeTestBaseTime = time.Date(2026, time.December, 28, 8, 0, 0, 0, time.UTC)

type storeTestRunnerReportContent struct {
	SchemaVersion        int                  `json:"schema_version"`
	Kind                 ReportKind           `json:"kind"`
	ProjectIDHash        string               `json:"project_id_sha256"`
	CandidateID          string               `json:"candidate_id"`
	CandidateSHA256      string               `json:"candidate_sha256"`
	ParentVersionID      string               `json:"parent_version_id"`
	TargetVersionID      string               `json:"target_version_id"`
	Dataset              DatasetRef           `json:"dataset"`
	PolicySHA256         string               `json:"policy_sha256"`
	CandidateFingerprint CandidateFingerprint `json:"candidate_fingerprint"`
	Runner               RunnerInfo           `json:"runner"`
	Verifier             VerifierInfo         `json:"verifier"`
	CreatedAt            time.Time            `json:"created_at"`
	Cases                []CaseReport         `json:"cases"`
}

type storeTestGateDecisionContent struct {
	Decision      string      `json:"decision"`
	ReasonCodes   []string    `json:"reason_codes"`
	Metrics       GateMetrics `json:"metrics"`
	PolicySHA256  string      `json:"policy_sha256"`
	ReportSHA256  string      `json:"report_sha256"`
	BootstrapSeed uint64      `json:"bootstrap_seed"`
}

type storeTestDecisionContent struct {
	ContentSHA256 string `json:"content_sha256"`
}

type storeTestEvaluationReportContent struct {
	SchemaVersion int                      `json:"schema_version"`
	ProjectIDHash string                   `json:"project_id_sha256"`
	RawSHA256     string                   `json:"raw_sha256"`
	Decision      storeTestDecisionContent `json:"decision"`
}

type storeTestVersionContent struct {
	SchemaVersion        int                  `json:"schema_version"`
	ProjectIDHash        string               `json:"project_id_sha256"`
	ParentVersionID      string               `json:"parent_version_id"`
	CandidateID          string               `json:"candidate_id"`
	CandidateSHA256      string               `json:"candidate_sha256"`
	Artifacts            []ArtifactRef        `json:"artifacts"`
	CandidateFingerprint CandidateFingerprint `json:"candidate_fingerprint"`
	PromotionReportID    string               `json:"promotion_report_id"`
	PolicySHA256         string               `json:"policy_sha256"`
}

type storeTestActiveManifestContent struct {
	SchemaVersion         int                `json:"schema_version"`
	ProjectIDHash         string             `json:"project_id_sha256"`
	Generation            int64              `json:"generation"`
	ActiveVersionID       string             `json:"active_version_id"`
	PreviousGoodVersionID string             `json:"previous_good_version_id"`
	Dependencies          ActiveDependencies `json:"dependencies"`
}

type storeTestVersionGraph struct {
	candidate       Candidate
	promotionRaw    RunnerReport
	promotionReport EvaluationReport
	finalRaw        RunnerReport
	finalReport     EvaluationReport
	version         Version
	dependencies    ActiveDependencies
}

type storeTestGraphOptions struct {
	projectHash          string
	parentVersionID      string
	candidateSeed        string
	fingerprintSeed      string
	policySHA256         string
	promotionDatasetSeed string
	finalDatasetSeed     string
	createdAt            time.Time
	promotionDecision    string
	finalDecision        string
	finalParentOverride  string
}

type storeTestPair struct {
	root    string
	store   *FileVersionStore
	first   storeTestVersionGraph
	second  storeTestVersionGraph
	active1 ActiveManifest
	active2 ActiveManifest
}

type storeTestFileState struct {
	hash string
	mode os.FileMode
}

func storeTestSHA256(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func storeTestHashJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal canonical test object: %v", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func storeTestRunnerReportHash(t *testing.T, report RunnerReport) string {
	t.Helper()
	return storeTestHashJSON(t, storeTestRunnerReportContent{
		SchemaVersion:        report.SchemaVersion,
		Kind:                 report.Kind,
		ProjectIDHash:        report.ProjectIDHash,
		CandidateID:          report.CandidateID,
		CandidateSHA256:      report.CandidateSHA256,
		ParentVersionID:      report.ParentVersionID,
		TargetVersionID:      report.TargetVersionID,
		Dataset:              report.Dataset,
		PolicySHA256:         report.PolicySHA256,
		CandidateFingerprint: report.CandidateFingerprint,
		Runner:               report.Runner,
		Verifier:             report.Verifier,
		CreatedAt:            report.CreatedAt,
		Cases:                report.Cases,
	})
}

func storeTestGateDecisionHash(t *testing.T, decision GateDecision) string {
	t.Helper()
	return storeTestHashJSON(t, storeTestGateDecisionContent{
		Decision:      decision.Decision,
		ReasonCodes:   decision.ReasonCodes,
		Metrics:       decision.Metrics,
		PolicySHA256:  decision.PolicySHA256,
		ReportSHA256:  decision.ReportSHA256,
		BootstrapSeed: decision.BootstrapSeed,
	})
}

func storeTestEvaluationReportHash(t *testing.T, report EvaluationReport) string {
	t.Helper()
	return storeTestHashJSON(t, storeTestEvaluationReportContent{
		SchemaVersion: report.SchemaVersion,
		ProjectIDHash: report.ProjectIDHash,
		RawSHA256:     report.RawSHA256,
		Decision: storeTestDecisionContent{
			ContentSHA256: report.Decision.ContentSHA256,
		},
	})
}

func storeTestVersionHash(t *testing.T, version Version) string {
	t.Helper()
	return storeTestHashJSON(t, storeTestVersionContent{
		SchemaVersion:        version.SchemaVersion,
		ProjectIDHash:        version.ProjectIDHash,
		ParentVersionID:      version.ParentVersionID,
		CandidateID:          version.CandidateID,
		CandidateSHA256:      version.CandidateSHA256,
		Artifacts:            version.Artifacts,
		CandidateFingerprint: version.CandidateFingerprint,
		PromotionReportID:    version.PromotionReportID,
		PolicySHA256:         version.PolicySHA256,
	})
}

func storeTestActiveManifestHash(t *testing.T, manifest ActiveManifest) string {
	t.Helper()
	return storeTestHashJSON(t, storeTestActiveManifestContent{
		SchemaVersion:         manifest.SchemaVersion,
		ProjectIDHash:         manifest.ProjectIDHash,
		Generation:            manifest.Generation,
		ActiveVersionID:       manifest.ActiveVersionID,
		PreviousGoodVersionID: manifest.PreviousGoodVersionID,
		Dependencies:          manifest.Dependencies,
	})
}

func storeTestFingerprint(seed string) CandidateFingerprint {
	return CandidateFingerprint{
		Base: BaseFingerprint{
			BasePromptSHA256:       storeTestSHA256("prompt:" + seed),
			BaseSkillsSHA256:       storeTestSHA256("skills:" + seed),
			ToolSchemaSHA256:       storeTestSHA256("tools:" + seed),
			PermissionPolicySHA256: storeTestSHA256("permissions:" + seed),
			ModelIdentitySHA256:    storeTestSHA256("model:" + seed),
			RuntimeSchemaSHA256:    storeTestSHA256("runtime:" + seed),
		},
		DevDatasetSHA256: storeTestSHA256("dev-dataset:" + seed),
	}
}

func storeTestCandidate(
	t *testing.T,
	projectHash string,
	parentVersionID string,
	seed string,
	fingerprintSeed string,
	createdAt time.Time,
) Candidate {
	t.Helper()
	if fingerprintSeed == "" {
		fingerprintSeed = seed
	}
	raw := Candidate{
		SchemaVersion:         candidateSchemaVersion,
		ProjectIDHash:         projectHash,
		CreatedAt:             createdAt.UTC().Round(0),
		ParentVersionID:       parentVersionID,
		ProposerModel:         "test-model",
		ProposerPromptVersion: "prompt-v1",
		ProposalRequestSHA256: storeTestSHA256("request:" + seed),
		EvidenceIDs:           []string{"exp_" + storeTestSHA256("evidence:" + seed)[:32]},
		Diagnosis:             "Diagnosis from " + seed,
		ExpectedEffect:        "Fewer regressions for " + seed,
		Artifacts: []Artifact{{
			Kind:    ArtifactPromptGuidance,
			Name:    promptGuidanceName,
			Content: fmt.Sprintf("Check results carefully for %s.\n", seed),
		}},
		CandidateFingerprint: storeTestFingerprint(fingerprintSeed),
	}
	candidate, err := FinalizeCandidate(raw)
	if err != nil {
		t.Fatalf("FinalizeCandidate(test graph): %v", err)
	}
	return candidate
}

func storeTestIsolation(label string) IsolationAttestation {
	return IsolationAttestation{
		Verified:                    true,
		Provider:                    "test-provider",
		ProviderVersion:             "1.0.0",
		ControlRootOutsideWorkspace: true,
		AgentCannotReadControl:      true,
		VerifierIsolated:            true,
		EvidenceSHA256:              storeTestSHA256("isolation:" + label),
	}
}

func storeTestRunnerReport(
	t *testing.T,
	candidate Candidate,
	kind ReportKind,
	targetVersionID string,
	policySHA256 string,
	datasetSeed string,
	parentVersionOverride string,
	createdAt time.Time,
) RunnerReport {
	t.Helper()
	role := DatasetPromo
	datasetID := "D_promo"
	if kind == ReportFinal {
		role = DatasetFinal
		datasetID = "D_final"
	}
	parentVersionID := candidate.ParentVersionID
	if parentVersionOverride != "" {
		parentVersionID = parentVersionOverride
	}
	episodes := 5
	report := RunnerReport{
		SchemaVersion:   1,
		Kind:            kind,
		ProjectIDHash:   candidate.ProjectIDHash,
		CandidateID:     candidate.ID,
		CandidateSHA256: candidate.ContentSHA256,
		ParentVersionID: parentVersionID,
		TargetVersionID: targetVersionID,
		Dataset: DatasetRef{
			ID:        datasetID,
			Version:   datasetSeed,
			Role:      role,
			SHA256:    storeTestSHA256("dataset:" + datasetSeed),
			CaseCount: 1,
		},
		PolicySHA256:         policySHA256,
		CandidateFingerprint: candidate.CandidateFingerprint,
		Runner: RunnerInfo{
			ID:           "runner-safe",
			Version:      "1.0.0",
			BinarySHA256: storeTestSHA256("runner-binary"),
			Isolation:    storeTestIsolation("runner"),
		},
		Verifier: VerifierInfo{
			ID:           "verifier-safe",
			Version:      "1.0.0",
			BinarySHA256: storeTestSHA256("verifier-binary"),
			Isolation:    storeTestIsolation("verifier"),
		},
		CreatedAt: createdAt.UTC().Round(0),
		Cases: []CaseReport{{
			CaseID:    "case-01",
			TaskClass: "sync",
			B0: ArmCaseSummary{
				Episodes:       episodes,
				Successes:      2,
				MeanTokens:     100,
				MeanWallTimeMs: 10,
				MeanToolCalls:  2,
			},
			BPrev: ArmCaseSummary{
				Episodes:       episodes,
				Successes:      3,
				MeanTokens:     101,
				MeanWallTimeMs: 11,
				MeanToolCalls:  2.1,
			},
			Candidate: ArmCaseSummary{
				Episodes:       episodes,
				Successes:      4,
				MeanTokens:     102,
				MeanWallTimeMs: 12,
				MeanToolCalls:  2.2,
			},
		}},
	}
	report.ContentSHA256 = storeTestRunnerReportHash(t, report)
	return report
}

func storeTestGateDecision(
	t *testing.T,
	report RunnerReport,
	decision string,
	policySHA256 string,
	seed uint64,
) GateDecision {
	t.Helper()
	reasonCodes := []string{"ok"}
	switch decision {
	case "reject":
		reasonCodes = []string{"critical_safety_regression"}
	case "inconclusive":
		reasonCodes = []string{"no_significant_improvement"}
	}
	value := GateDecision{
		Decision:    decision,
		ReasonCodes: reasonCodes,
		Metrics: GateMetrics{
			Cases:                   len(report.Cases),
			EpisodesPerCase:         report.Cases[0].B0.Episodes,
			BootstrapSamples:        1000,
			Confidence:              0.95,
			CandidateMinusPrev:      0.2,
			CandidateMinusPrevLower: 0.1,
			CandidateMinusPrevUpper: 0.3,
			CandidateMinusB0:        0.25,
			CandidateMinusB0Lower:   0.05,
			CandidateMinusB0Upper:   0.45,
			TokenRatio:              1.01,
			WallTimeRatio:           1.02,
			ToolCallsRatio:          1.03,
		},
		PolicySHA256:  policySHA256,
		ReportSHA256:  report.ContentSHA256,
		BootstrapSeed: seed,
	}
	value.ContentSHA256 = storeTestGateDecisionHash(t, value)
	return value
}

func storeTestEvaluationReport(
	t *testing.T,
	raw RunnerReport,
	decision GateDecision,
	createdAt time.Time,
) EvaluationReport {
	t.Helper()
	reportID := "rep_" + storeTestSHA256(raw.ContentSHA256+"\x00"+decision.ContentSHA256)
	report := EvaluationReport{
		SchemaVersion: 1,
		ID:            reportID,
		ProjectIDHash: raw.ProjectIDHash,
		Raw:           raw,
		RawSHA256:     raw.ContentSHA256,
		Decision:      decision,
		CreatedAt:     createdAt.UTC().Round(0),
	}
	report.ContentSHA256 = storeTestEvaluationReportHash(t, report)
	return report
}

func storeTestVersion(
	t *testing.T,
	candidate Candidate,
	promotionReport EvaluationReport,
	policySHA256 string,
	createdAt time.Time,
) Version {
	t.Helper()
	refs := make([]ArtifactRef, 0, len(candidate.Artifacts))
	for _, artifact := range candidate.Artifacts {
		refs = append(refs, ArtifactRef{
			Kind:   artifact.Kind,
			Name:   artifact.Name,
			SHA256: artifact.SHA256,
			Size:   artifact.Size,
		})
	}
	version := Version{
		SchemaVersion:        1,
		ProjectIDHash:        candidate.ProjectIDHash,
		ParentVersionID:      candidate.ParentVersionID,
		CandidateID:          candidate.ID,
		CandidateSHA256:      candidate.ContentSHA256,
		Artifacts:            refs,
		CandidateFingerprint: candidate.CandidateFingerprint,
		PromotionReportID:    promotionReport.ID,
		PolicySHA256:         policySHA256,
		CreatedAt:            createdAt.UTC().Round(0),
	}
	version.ContentSHA256 = storeTestVersionHash(t, version)
	version.ID = "ver_" + version.ContentSHA256
	return version
}

func storeTestMakeGraph(t *testing.T, options storeTestGraphOptions) storeTestVersionGraph {
	t.Helper()
	if options.projectHash == "" {
		options.projectHash = storeTestProjectHash
	}
	if options.parentVersionID == "" {
		options.parentVersionID = "base"
	}
	if options.candidateSeed == "" {
		options.candidateSeed = "v1"
	}
	if options.fingerprintSeed == "" {
		options.fingerprintSeed = options.candidateSeed
	}
	if options.policySHA256 == "" {
		options.policySHA256 = storeTestSHA256("policy:" + options.candidateSeed)
	}
	if options.promotionDatasetSeed == "" {
		options.promotionDatasetSeed = "promo:" + options.candidateSeed
	}
	if options.finalDatasetSeed == "" {
		options.finalDatasetSeed = "final:" + options.candidateSeed
	}
	if options.createdAt.IsZero() {
		options.createdAt = storeTestBaseTime
	}
	if options.promotionDecision == "" {
		options.promotionDecision = "promote"
	}
	if options.finalDecision == "" {
		options.finalDecision = "promote"
	}

	candidate := storeTestCandidate(
		t,
		options.projectHash,
		options.parentVersionID,
		options.candidateSeed,
		options.fingerprintSeed,
		options.createdAt,
	)
	promotionRaw := storeTestRunnerReport(
		t,
		candidate,
		ReportPromotion,
		"",
		options.policySHA256,
		options.promotionDatasetSeed,
		"",
		options.createdAt.Add(time.Minute),
	)
	promotionDecision := storeTestGateDecision(
		t,
		promotionRaw,
		options.promotionDecision,
		options.policySHA256,
		1,
	)
	promotionReport := storeTestEvaluationReport(
		t,
		promotionRaw,
		promotionDecision,
		options.createdAt.Add(2*time.Minute),
	)
	version := storeTestVersion(
		t,
		candidate,
		promotionReport,
		options.policySHA256,
		options.createdAt.Add(3*time.Minute),
	)
	finalRaw := storeTestRunnerReport(
		t,
		candidate,
		ReportFinal,
		version.ID,
		options.policySHA256,
		options.finalDatasetSeed,
		options.finalParentOverride,
		options.createdAt.Add(4*time.Minute),
	)
	finalDecision := storeTestGateDecision(
		t,
		finalRaw,
		options.finalDecision,
		options.policySHA256,
		2,
	)
	finalReport := storeTestEvaluationReport(
		t,
		finalRaw,
		finalDecision,
		options.createdAt.Add(5*time.Minute),
	)
	graph := storeTestVersionGraph{
		candidate:       candidate,
		promotionRaw:    promotionRaw,
		promotionReport: promotionReport,
		finalRaw:        finalRaw,
		finalReport:     finalReport,
		version:         version,
	}
	graph.dependencies = ActiveDependencies{
		Base:                  candidate.CandidateFingerprint.Base,
		DevDatasetSHA256:      candidate.CandidateFingerprint.DevDatasetSHA256,
		PromoDatasetSHA256:    promotionRaw.Dataset.SHA256,
		FinalDatasetSHA256:    finalRaw.Dataset.SHA256,
		PolicySHA256:          options.policySHA256,
		PromotionReportSHA256: promotionReport.ContentSHA256,
		FinalReportSHA256:     finalReport.ContentSHA256,
	}
	return graph
}

func storeTestSaveGraph(
	t *testing.T,
	ctx context.Context,
	store *FileVersionStore,
	projectHash string,
	graph storeTestVersionGraph,
	saveFinal bool,
) {
	t.Helper()
	if err := store.SaveCandidate(ctx, projectHash, graph.candidate); err != nil {
		t.Fatalf("SaveCandidate: %v", err)
	}
	if err := store.SaveRawReport(ctx, projectHash, graph.promotionRaw); err != nil {
		t.Fatalf("SaveRawReport(promotion): %v", err)
	}
	if err := store.SaveReport(ctx, projectHash, graph.promotionReport); err != nil {
		t.Fatalf("SaveReport(promotion): %v", err)
	}
	if saveFinal {
		if err := store.SaveRawReport(ctx, projectHash, graph.finalRaw); err != nil {
			t.Fatalf("SaveRawReport(final): %v", err)
		}
		if err := store.SaveReport(ctx, projectHash, graph.finalReport); err != nil {
			t.Fatalf("SaveReport(final): %v", err)
		}
	}
	if err := store.SaveVersion(ctx, projectHash, graph.version); err != nil {
		t.Fatalf("SaveVersion: %v", err)
	}
}

func storeTestSharedDependencyOptions(
	projectHash string,
	parentVersionID string,
	candidateSeed string,
	createdAt time.Time,
) storeTestGraphOptions {
	return storeTestGraphOptions{
		projectHash:          projectHash,
		parentVersionID:      parentVersionID,
		candidateSeed:        candidateSeed,
		fingerprintSeed:      "shared-fingerprint",
		policySHA256:         storeTestSHA256("shared-policy"),
		promotionDatasetSeed: "shared-promotion-dataset",
		finalDatasetSeed:     "shared-final-dataset",
		createdAt:            createdAt,
	}
}

func storeTestPublishPair(t *testing.T) storeTestPair {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	first := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "v1", storeTestBaseTime),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, first, true)
	active1, err := store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
	if err != nil {
		t.Fatalf("Publish(first): %v", err)
	}
	second := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(
			storeTestProjectHash,
			first.version.ID,
			"v2",
			storeTestBaseTime.Add(time.Hour),
		),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, second, true)
	active2, err := store.Publish(ctx, storeTestProjectHash, first.version.ID, second.version.ID)
	if err != nil {
		t.Fatalf("Publish(second): %v", err)
	}
	return storeTestPair{
		root:    root,
		store:   store,
		first:   first,
		second:  second,
		active1: active1,
		active2: active2,
	}
}

func storeTestPrepareSecondVersion(t *testing.T) (string, *FileVersionStore, storeTestVersionGraph, storeTestVersionGraph, ActiveManifest) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	first := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "v1", storeTestBaseTime),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, first, true)
	active, err := store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
	if err != nil {
		t.Fatalf("Publish(first): %v", err)
	}
	second := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(
			storeTestProjectHash,
			first.version.ID,
			"v2",
			storeTestBaseTime.Add(time.Hour),
		),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, second, true)
	return root, store, first, second, active
}

func storeTestProjectDir(root, projectHash string) string {
	return filepath.Join(root, "controlled-evolution", "projects", projectHash)
}

func storeTestReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func storeTestWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func storeTestAssertActiveUnchanged(t *testing.T, path string, before []byte) {
	t.Helper()
	after := storeTestReadFile(t, path)
	if !bytes.Equal(after, before) {
		t.Fatalf("active.json changed on failure")
	}
}

func storeTestRequireNoTempFiles(t *testing.T, projectDir string) {
	t.Helper()
	storeTestRequireNoTempFilesOnly(t, projectDir)
	lockPath := filepath.Join(projectDir, ".lock")
	data, err := os.ReadFile(lockPath)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatalf("read lock file after mutation: %v", err)
	}
	if !bytes.Equal(data, []byte(storeLockReleasedMarker)) {
		t.Fatalf("lock file was not released: %q", data)
	}
}

func storeTestRequireReleasedLock(t *testing.T, projectDir string) {
	t.Helper()
	storeTestRequireNoTempFilesOnly(t, projectDir)
	data, err := os.ReadFile(filepath.Join(projectDir, ".lock"))
	if err != nil {
		t.Fatalf("read released lock file: %v", err)
	}
	if !bytes.Equal(data, []byte(storeLockReleasedMarker)) {
		t.Fatalf("lock marker = %q, want %q", data, storeLockReleasedMarker)
	}
}

func storeTestRequireNoTempFilesOnly(t *testing.T, projectDir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(projectDir, ".tmp-*"))
	if err != nil {
		t.Fatalf("glob temp files: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("leftover temp files: %v", matches)
	}
}

func storeTestRequireMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("mode(%s) = %04o, want %04o", path, got, want)
	}
}

func storeTestSnapshotObjects(t *testing.T, projectDir string) map[string]storeTestFileState {
	t.Helper()
	states := make(map[string]storeTestFileState)
	err := filepath.WalkDir(projectDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if name == "active.json" || name == ".lock" || strings.HasPrefix(name, ".tmp-") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(projectDir, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		states[filepath.ToSlash(rel)] = storeTestFileState{
			hash: storeTestHashBytes(data),
			mode: info.Mode().Perm(),
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot objects: %v", err)
	}
	return states
}

func storeTestHashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func storeTestReplaceFileBytes(t *testing.T, path string, find, replace []byte) {
	t.Helper()
	updated := replaceBytesOnce(t, storeTestReadFile(t, path), find, replace)
	storeTestWriteFile(t, path, updated)
}

func storeTestJSONBytes(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}
	return data
}

type exactVersionStoreFake struct{}

func (exactVersionStoreFake) Active(context.Context, string) (ActiveManifest, error) {
	return ActiveManifest{}, nil
}

func (exactVersionStoreFake) SaveCandidate(context.Context, string, Candidate) error {
	return nil
}

func (exactVersionStoreFake) SaveRawReport(context.Context, string, RunnerReport) error {
	return nil
}

func (exactVersionStoreFake) LoadRawReport(context.Context, string, string) (RunnerReport, error) {
	return RunnerReport{}, nil
}

func (exactVersionStoreFake) SaveReport(context.Context, string, EvaluationReport) error {
	return nil
}

func (exactVersionStoreFake) SaveVersion(context.Context, string, Version) error {
	return nil
}

func (exactVersionStoreFake) FindReports(context.Context, string, ReportFilter) ([]EvaluationReport, error) {
	return nil, nil
}

func (exactVersionStoreFake) Publish(context.Context, string, string, string) (ActiveManifest, error) {
	return ActiveManifest{}, nil
}

func (exactVersionStoreFake) Rollback(context.Context, string, string) (ActiveManifest, error) {
	return ActiveManifest{}, nil
}

var _ VersionStore = exactVersionStoreFake{}

func storeTestCopyActiveCorruptFixture(t *testing.T, projectDir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "active_corrupt.json"))
	if err != nil {
		t.Fatalf("read active corrupt fixture: %v", err)
	}
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatalf("mkdir project dir: %v", err)
	}
	storeTestWriteFile(t, filepath.Join(projectDir, "active.json"), data)
	return data
}

func storeTestSaveCandidateFile(t *testing.T, projectDir string, candidate Candidate) {
	t.Helper()
	path := filepath.Join(projectDir, "candidates", candidate.ID+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir candidates: %v", err)
	}
	storeTestWriteFile(t, path, storeTestJSONBytes(t, candidate))
}

func storeTestCopyReport(t *testing.T, projectDir string, report EvaluationReport) string {
	t.Helper()
	path := filepath.Join(projectDir, "reports", report.ID+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir reports: %v", err)
	}
	storeTestWriteFile(t, path, storeTestJSONBytes(t, report))
	return path
}

func storeTestProjectFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return files
	}
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk project files: %v", err)
	}
	sort.Strings(files)
	return files
}

func storeTestSaveRawAndReport(
	t *testing.T,
	ctx context.Context,
	store *FileVersionStore,
	projectHash string,
	raw RunnerReport,
	report EvaluationReport,
) {
	t.Helper()
	if err := store.SaveRawReport(ctx, projectHash, raw); err != nil {
		t.Fatalf("SaveRawReport: %v", err)
	}
	if err := store.SaveReport(ctx, projectHash, report); err != nil {
		t.Fatalf("SaveReport: %v", err)
	}
}

func storeTestSaveGraphReports(
	t *testing.T,
	ctx context.Context,
	store *FileVersionStore,
	projectHash string,
	graph storeTestVersionGraph,
	saveFinal bool,
) {
	t.Helper()
	storeTestSaveRawAndReport(t, ctx, store, projectHash, graph.promotionRaw, graph.promotionReport)
	if saveFinal {
		storeTestSaveRawAndReport(t, ctx, store, projectHash, graph.finalRaw, graph.finalReport)
	}
}

func storeTestPublishFirst(
	t *testing.T,
	root string,
) (string, *FileVersionStore, storeTestVersionGraph, ActiveManifest) {
	t.Helper()
	ctx := context.Background()
	store := NewFileVersionStore(root)
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "v1", storeTestBaseTime),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, graph, true)
	active, err := store.Publish(ctx, storeTestProjectHash, "base", graph.version.ID)
	if err != nil {
		t.Fatalf("Publish(first): %v", err)
	}
	return root, store, graph, active
}

func storeTestRequireDependenciesEqual(
	t *testing.T,
	got ActiveDependencies,
	want ActiveDependencies,
) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dependencies = %#v, want %#v", got, want)
	}
}

func storeTestRequireManifestValid(t *testing.T, manifest ActiveManifest) {
	t.Helper()
	if manifest.ContentSHA256 != storeTestActiveManifestHash(t, manifest) {
		t.Fatalf("manifest content hash = %s, want %s",
			manifest.ContentSHA256, storeTestActiveManifestHash(t, manifest))
	}
	if manifest.UpdatedAt.Location() != time.UTC ||
		manifest.UpdatedAt.Round(0) != manifest.UpdatedAt {
		t.Fatalf("manifest updated_at is not canonical UTC: %v", manifest.UpdatedAt)
	}
}

func storeTestWriteJSONAtProjectPath(
	t *testing.T,
	projectDir string,
	relativePath string,
	data []byte,
) string {
	t.Helper()
	path := filepath.Join(projectDir, filepath.FromSlash(relativePath))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	storeTestWriteFile(t, path, data)
	return path
}

func storeTestDuplicateSchemaKey(t *testing.T, input []byte) []byte {
	t.Helper()
	const prefix = `{"schema_version":1`
	if !bytes.HasPrefix(input, []byte(prefix)) {
		t.Fatalf("stored JSON does not begin with %q", prefix)
	}
	out := make([]byte, 0, len(input)+len(`,"schema_version":1`))
	out = append(out, []byte(`{"schema_version":1,"schema_version":1`)...)
	out = append(out, input[len(prefix):]...)
	return out
}

func storeTestAddUnknownField(t *testing.T, input []byte) []byte {
	t.Helper()
	if len(input) == 0 || input[0] != '{' {
		t.Fatalf("stored JSON is not an object")
	}
	out := make([]byte, 0, len(input)+len(`"x-extra":1,`))
	out = append(out, '{')
	out = append(out, []byte(`"x-extra":1,`)...)
	out = append(out, input[1:]...)
	return out
}

func storeTestAppendTrailingData(input []byte) []byte {
	out := make([]byte, 0, len(input)+2)
	out = append(out, input...)
	out = append(out, '{', '}')
	return out
}

func storeTestInvalidUTF8AtStart(t *testing.T, input []byte) []byte {
	t.Helper()
	if len(input) == 0 {
		t.Fatalf("cannot corrupt empty stored JSON")
	}
	out := append([]byte(nil), input...)
	out[0] = 0xff
	return out
}

func storeTestSetJSONValueAtPath(
	t *testing.T,
	input []byte,
	path string,
	value any,
) []byte {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	var root any
	if err := decoder.Decode(&root); err != nil {
		t.Fatalf("decode JSON for path %q: %v", path, err)
	}
	steps := parseTestJSONPath(t, path)
	current := root
	for i, step := range steps {
		last := i == len(steps)-1
		if step.field != "" {
			object, ok := current.(map[string]any)
			if !ok {
				t.Fatalf("JSON path %q expected object at %q", path, step.field)
			}
			next, exists := object[step.field]
			if !exists {
				t.Fatalf("JSON path %q missing field %q", path, step.field)
			}
			if last {
				object[step.field] = value
				break
			}
			current = next
			continue
		}
		array, ok := current.([]any)
		if !ok || step.index >= len(array) {
			t.Fatalf("JSON path %q expected array index %d", path, step.index)
		}
		if last {
			array[step.index] = value
			break
		}
		current = array[step.index]
	}
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("marshal mutated JSON for %q: %v", path, err)
	}
	return out
}

func TestVersionStore_PublishCASConflict(t *testing.T) {
	ctx := context.Background()
	root, store, _, second, active1 := storeTestPrepareSecondVersion(t)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	activePath := filepath.Join(projectDir, "active.json")
	before := storeTestReadFile(t, activePath)

	_, err := store.Publish(ctx, storeTestProjectHash, "base", second.version.ID)
	requireErrorIs(t, err, ErrCASConflict)
	storeTestAssertActiveUnchanged(t, activePath, before)
	storeTestRequireNoTempFiles(t, projectDir)

	active, err := store.Active(ctx, storeTestProjectHash)
	if err != nil {
		t.Fatalf("Active after CAS conflict: %v", err)
	}
	if !reflect.DeepEqual(active, active1) {
		t.Fatalf("active changed after CAS conflict:\ngot  %#v\nwant %#v", active, active1)
	}
}

func TestVersionStore_PublishAtomicOnFailure(t *testing.T) {
	ctx := context.Background()
	root, store, _, second, active1 := storeTestPrepareSecondVersion(t)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	activePath := filepath.Join(projectDir, "active.json")
	before := storeTestReadFile(t, activePath)

	failures := []struct {
		name  string
		apply func()
	}{
		{
			name: "short write",
			apply: func() {
				store.hooks.write = func(_ io.Writer, data []byte) (int, error) {
					if len(data) == 0 {
						return 0, nil
					}
					return len(data) - 1, nil
				}
			},
		},
		{
			name: "file sync failure",
			apply: func() {
				store.hooks.syncFile = func(*os.File) error {
					return errors.New("injected sync failure")
				}
			},
		},
		{
			name: "pre-rename failure",
			apply: func() {
				store.hooks.beforeReplace = func(_, _ string) error {
					return errors.New("injected pre-rename failure")
				}
			},
		},
	}

	for _, failure := range failures {
		t.Run(failure.name, func(t *testing.T) {
			store.hooks = fileVersionStoreHooks{}
			failure.apply()
			defer func() {
				store.hooks = fileVersionStoreHooks{}
			}()

			_, err := store.Publish(ctx, storeTestProjectHash, active1.ActiveVersionID, second.version.ID)
			requireErrorIs(t, err, ErrIO)
			storeTestAssertActiveUnchanged(t, activePath, before)
			storeTestRequireNoTempFiles(t, projectDir)

			active, err := store.Active(ctx, storeTestProjectHash)
			if err != nil {
				t.Fatalf("Active after failed publish: %v", err)
			}
			if !reflect.DeepEqual(active, active1) {
				t.Fatalf("active changed after %s:\ngot  %#v\nwant %#v", failure.name, active, active1)
			}
		})
	}
}

func TestVersionStore_PostCommitHookFailuresDoNotReportFailure(t *testing.T) {
	ctx := context.Background()

	t.Run("publish directory sync", func(t *testing.T) {
		root, store, _, second, active1 := storeTestPrepareSecondVersion(t)
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		activePath := filepath.Join(projectDir, "active.json")
		before := storeTestReadFile(t, activePath)
		syncCalled := false
		store.hooks.syncDirectory = func(string) error {
			syncCalled = true
			return errors.New("injected post-commit directory sync failure")
		}
		defer func() {
			store.hooks = fileVersionStoreHooks{}
		}()

		published, err := store.Publish(
			ctx,
			storeTestProjectHash,
			active1.ActiveVersionID,
			second.version.ID,
		)
		if err != nil {
			t.Fatalf("Publish returned post-commit sync failure: %v", err)
		}
		if !syncCalled {
			t.Fatalf("Publish did not invoke directory sync")
		}
		if published.ActiveVersionID != second.version.ID {
			t.Fatalf("published active = %q, want %q", published.ActiveVersionID, second.version.ID)
		}
		if after := storeTestReadFile(t, activePath); bytes.Equal(after, before) {
			t.Fatalf("active.json was not replaced before post-commit sync")
		}
		loaded, err := store.Active(ctx, storeTestProjectHash)
		if err != nil {
			t.Fatalf("Active after committed publish: %v", err)
		}
		if !reflect.DeepEqual(loaded, published) {
			t.Fatalf("Active = %#v, want published %#v", loaded, published)
		}
		storeTestRequireNoTempFiles(t, projectDir)
	})

	t.Run("publish lock release", func(t *testing.T) {
		root, store, _, second, active1 := storeTestPrepareSecondVersion(t)
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		activePath := filepath.Join(projectDir, "active.json")
		before := storeTestReadFile(t, activePath)
		releaseCalled := false
		store.hooks.lockRelease = func() error {
			releaseCalled = true
			return errors.New("injected post-commit lock release failure")
		}
		defer func() {
			store.hooks = fileVersionStoreHooks{}
		}()

		published, err := store.Publish(
			ctx,
			storeTestProjectHash,
			active1.ActiveVersionID,
			second.version.ID,
		)
		if err != nil {
			t.Fatalf("Publish returned post-commit lock release failure: %v", err)
		}
		if !releaseCalled {
			t.Fatalf("Publish did not invoke lock release")
		}
		if published.ActiveVersionID != second.version.ID {
			t.Fatalf("published active = %q, want %q", published.ActiveVersionID, second.version.ID)
		}
		if after := storeTestReadFile(t, activePath); bytes.Equal(after, before) {
			t.Fatalf("active.json was not replaced before lock release failure")
		}
		storeTestRequireNoTempFiles(t, projectDir)
		loaded, err := store.Active(ctx, storeTestProjectHash)
		if err != nil {
			t.Fatalf("Active after committed publish: %v", err)
		}
		if !reflect.DeepEqual(loaded, published) {
			t.Fatalf("Active = %#v, want published %#v", loaded, published)
		}
	})

	t.Run("rollback directory sync and lock release", func(t *testing.T) {
		pair := storeTestPublishPair(t)
		projectDir := storeTestProjectDir(pair.root, storeTestProjectHash)
		activePath := filepath.Join(projectDir, "active.json")
		before := storeTestReadFile(t, activePath)
		syncCalled := false
		releaseCalled := false
		pair.store.hooks.syncDirectory = func(string) error {
			syncCalled = true
			return errors.New("injected post-commit directory sync failure")
		}
		pair.store.hooks.lockRelease = func() error {
			releaseCalled = true
			return errors.New("injected post-commit lock release failure")
		}
		defer func() {
			pair.store.hooks = fileVersionStoreHooks{}
		}()

		rolledBack, err := pair.store.Rollback(ctx, storeTestProjectHash, pair.active2.ActiveVersionID)
		if err != nil {
			t.Fatalf("Rollback returned post-commit failure: %v", err)
		}
		if !syncCalled || !releaseCalled {
			t.Fatalf("Rollback hooks = (sync=%v, release=%v), want both invoked", syncCalled, releaseCalled)
		}
		if rolledBack.ActiveVersionID != pair.first.version.ID {
			t.Fatalf("rolled back active = %q, want %q", rolledBack.ActiveVersionID, pair.first.version.ID)
		}
		if after := storeTestReadFile(t, activePath); bytes.Equal(after, before) {
			t.Fatalf("active.json was not replaced before post-commit failures")
		}
		storeTestRequireNoTempFiles(t, projectDir)
		loaded, err := pair.store.Active(ctx, storeTestProjectHash)
		if err != nil {
			t.Fatalf("Active after committed rollback: %v", err)
		}
		if !reflect.DeepEqual(loaded, rolledBack) {
			t.Fatalf("Active = %#v, want rolled back %#v", loaded, rolledBack)
		}
	})
}

func TestVersionStore_SyncAnchoredDirectory(t *testing.T) {
	root := t.TempDir()
	store := NewFileVersionStore(root)
	dir, err := store.openDataRoot(false)
	if err != nil {
		t.Fatalf("openDataRoot: %v", err)
	}
	defer dir.close()
	file, err := dir.root.Open(".")
	if err != nil {
		t.Fatalf("open anchored directory: %v", err)
	}
	defer file.Close()
	if err := syncDirectoryFile(file); err != nil {
		t.Fatalf("sync anchored directory: %v", err)
	}
}

func TestVersionStore_PublishIdempotent(t *testing.T) {
	ctx := context.Background()
	root, store, first, second, active1 := storeTestPrepareSecondVersion(t)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	activePath := filepath.Join(projectDir, "active.json")

	retry1, err := store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
	if err != nil {
		t.Fatalf("idempotent Publish(first): %v", err)
	}
	if !reflect.DeepEqual(retry1, active1) {
		t.Fatalf("idempotent retry changed active:\ngot  %#v\nwant %#v", retry1, active1)
	}
	storeTestRequireNoTempFiles(t, projectDir)

	active2, err := store.Publish(ctx, storeTestProjectHash, first.version.ID, second.version.ID)
	if err != nil {
		t.Fatalf("Publish(second): %v", err)
	}
	activeBytes2 := storeTestReadFile(t, activePath)

	retry2, err := store.Publish(ctx, storeTestProjectHash, first.version.ID, second.version.ID)
	if err != nil {
		t.Fatalf("idempotent Publish(second): %v", err)
	}
	if !reflect.DeepEqual(retry2, active2) {
		t.Fatalf("idempotent second retry changed active:\ngot  %#v\nwant %#v", retry2, active2)
	}
	storeTestAssertActiveUnchanged(t, activePath, activeBytes2)
	storeTestRequireManifestValid(t, active2)
	if active2.Generation != 2 {
		t.Fatalf("generation = %d, want 2", active2.Generation)
	}
	if active2.PreviousGoodVersionID != first.version.ID {
		t.Fatalf("previous good = %q, want %q", active2.PreviousGoodVersionID, first.version.ID)
	}
	storeTestRequireDependenciesEqual(t, active2.Dependencies, second.dependencies)
	storeTestRequireMode(t, activePath, 0o600)
	storeTestRequireMode(t, projectDir, 0o700)
}

func TestVersionStore_FailsClosedOnTamper(t *testing.T) {
	ctx := context.Background()

	t.Run("active fixture", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		before := storeTestCopyActiveCorruptFixture(t, projectDir)

		_, err := store.Active(ctx, storeTestProjectHash)
		requireErrorIs(t, err, ErrCorruptStore)
		_, err = store.Publish(ctx, storeTestProjectHash, "base", "ver_"+storeTestSHA256("missing"))
		requireErrorIs(t, err, ErrCorruptStore)
		_, err = store.Rollback(ctx, storeTestProjectHash, "ver_"+storeTestSHA256("missing"))
		requireErrorIs(t, err, ErrCorruptStore)
		lockBusy, corrupt := store.Health(ctx, storeTestProjectHash)
		if lockBusy || !corrupt {
			t.Fatalf("Health = (lockBusy=%v, corrupt=%v), want (false, true)", lockBusy, corrupt)
		}
		storeTestAssertActiveUnchanged(t, filepath.Join(projectDir, "active.json"), before)
		storeTestRequireNoTempFiles(t, projectDir)
	})

	tamperCases := []struct {
		name   string
		tamper func(t *testing.T, root string, first storeTestVersionGraph, active ActiveManifest)
		read   func(t *testing.T, ctx context.Context, store *FileVersionStore, first storeTestVersionGraph)
	}{
		{
			name: "artifact bytes",
			tamper: func(t *testing.T, root string, first storeTestVersionGraph, _ ActiveManifest) {
				path := filepath.Join(
					storeTestProjectDir(root, storeTestProjectHash),
					"artifacts",
					first.candidate.Artifacts[0].SHA256+".data",
				)
				data := storeTestReadFile(t, path)
				data[0] ^= 0x01
				storeTestWriteFile(t, path, data)
			},
			read: func(t *testing.T, ctx context.Context, store *FileVersionStore, _ storeTestVersionGraph) {
				_, err := store.Active(ctx, storeTestProjectHash)
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
		{
			name: "candidate JSON",
			tamper: func(t *testing.T, root string, first storeTestVersionGraph, _ ActiveManifest) {
				path := filepath.Join(
					storeTestProjectDir(root, storeTestProjectHash),
					"candidates",
					first.candidate.ID+".json",
				)
				storeTestReplaceFileBytes(
					t,
					path,
					[]byte(first.candidate.Diagnosis),
					[]byte("Tampered diagnosis from v1"),
				)
			},
			read: func(t *testing.T, ctx context.Context, store *FileVersionStore, _ storeTestVersionGraph) {
				_, err := store.Active(ctx, storeTestProjectHash)
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
		{
			name: "raw report JSON",
			tamper: func(t *testing.T, root string, first storeTestVersionGraph, _ ActiveManifest) {
				path := filepath.Join(
					storeTestProjectDir(root, storeTestProjectHash),
					"raw-reports",
					first.promotionRaw.ContentSHA256+".json",
				)
				storeTestReplaceFileBytes(
					t,
					path,
					[]byte(`"case_count":1`),
					[]byte(`"case_count":2`),
				)
			},
			read: func(t *testing.T, ctx context.Context, store *FileVersionStore, first storeTestVersionGraph) {
				_, err := store.LoadRawReport(ctx, storeTestProjectHash, first.promotionRaw.ContentSHA256)
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
		{
			name: "evaluation report JSON",
			tamper: func(t *testing.T, root string, first storeTestVersionGraph, _ ActiveManifest) {
				path := filepath.Join(
					storeTestProjectDir(root, storeTestProjectHash),
					"reports",
					first.promotionReport.ID+".json",
				)
				storeTestReplaceFileBytes(
					t,
					path,
					[]byte(first.promotionReport.ContentSHA256),
					[]byte(storeTestSHA256("tampered-report")),
				)
			},
			read: func(t *testing.T, ctx context.Context, store *FileVersionStore, _ storeTestVersionGraph) {
				_, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{Kind: ReportPromotion})
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
		{
			name: "version JSON",
			tamper: func(t *testing.T, root string, first storeTestVersionGraph, _ ActiveManifest) {
				path := filepath.Join(
					storeTestProjectDir(root, storeTestProjectHash),
					"versions",
					first.version.ID+".json",
				)
				storeTestReplaceFileBytes(
					t,
					path,
					[]byte(first.version.PolicySHA256),
					[]byte(storeTestSHA256("tampered-policy")),
				)
			},
			read: func(t *testing.T, ctx context.Context, store *FileVersionStore, _ storeTestVersionGraph) {
				_, err := store.Active(ctx, storeTestProjectHash)
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
	}

	for _, testCase := range tamperCases {
		t.Run(testCase.name, func(t *testing.T) {
			root, store, first, _ := storeTestPublishFirst(t, t.TempDir())
			testCase.tamper(t, root, first, ActiveManifest{})
			testCase.read(t, ctx, store, first)
			_, corrupt := store.Health(ctx, storeTestProjectHash)
			if !corrupt {
				t.Fatalf("Health.corrupt = false after %s tamper", testCase.name)
			}
		})
	}
}

func TestVersionStore_SaveCandidateRejectsStoredIdentityMismatch(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "identity-v1", storeTestBaseTime),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, graph, false)

	other := storeTestCandidate(
		t,
		storeTestProjectHash,
		"base",
		"identity-v2",
		"identity-v2",
		storeTestBaseTime,
	)
	if other.ID == graph.candidate.ID {
		t.Fatalf("test candidates unexpectedly share ID %q", other.ID)
	}
	candidatePath := filepath.Join(projectDir, "candidates", graph.candidate.ID+".json")
	storeTestWriteFile(t, candidatePath, storeTestJSONBytes(t, other))
	before := storeTestReadFile(t, candidatePath)

	err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate)
	requireErrorIs(t, err, ErrCorruptStore)
	if after := storeTestReadFile(t, candidatePath); !bytes.Equal(after, before) {
		t.Fatalf("SaveCandidate overwrote identity-mismatched stored candidate")
	}
}

func TestVersionStore_RollbackMovesPointerOnly(t *testing.T) {
	ctx := context.Background()
	pair := storeTestPublishPair(t)
	root, store, first, second, active2 := pair.root, pair.store, pair.first, pair.second, pair.active2
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	beforeObjects := storeTestSnapshotObjects(t, projectDir)

	rolledBack, err := store.Rollback(ctx, storeTestProjectHash, active2.ActiveVersionID)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if rolledBack.Generation != active2.Generation+1 {
		t.Fatalf("rollback generation = %d, want %d", rolledBack.Generation, active2.Generation+1)
	}
	if rolledBack.ActiveVersionID != first.version.ID {
		t.Fatalf("rollback active = %q, want %q", rolledBack.ActiveVersionID, first.version.ID)
	}
	if rolledBack.PreviousGoodVersionID != "" {
		t.Fatalf("rollback previous good = %q, want empty (target parent is base)",
			rolledBack.PreviousGoodVersionID)
	}
	storeTestRequireDependenciesEqual(t, rolledBack.Dependencies, first.dependencies)
	storeTestRequireManifestValid(t, rolledBack)

	afterObjects := storeTestSnapshotObjects(t, projectDir)
	if !reflect.DeepEqual(afterObjects, beforeObjects) {
		t.Fatalf("rollback modified immutable objects:\nbefore %#v\nafter  %#v",
			beforeObjects, afterObjects)
	}
	secondVersionPath := filepath.Join(projectDir, "versions", second.version.ID+".json")
	if _, err := os.Stat(secondVersionPath); err != nil {
		t.Fatalf("rollback removed previous active version: %v", err)
	}
	storeTestRequireNoTempFiles(t, projectDir)

	active, err := store.Active(ctx, storeTestProjectHash)
	if err != nil {
		t.Fatalf("Active after rollback: %v", err)
	}
	if !reflect.DeepEqual(active, rolledBack) {
		t.Fatalf("Active after rollback = %#v, want %#v", active, rolledBack)
	}

	_, err = store.Rollback(ctx, storeTestProjectHash, active2.ActiveVersionID)
	requireErrorIs(t, err, ErrCASConflict)
	_, err = store.Rollback(ctx, storeTestProjectHash, first.version.ID)
	requireErrorIs(t, err, ErrNotFound)
}

func TestVersionStore_RollbackRestoresTargetParent(t *testing.T) {
	ctx := context.Background()
	pair := storeTestPublishPair(t)
	store, first, second, active2 := pair.store, pair.first, pair.second, pair.active2
	third := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(
			storeTestProjectHash,
			second.version.ID,
			"v3",
			storeTestBaseTime.Add(2*time.Hour),
		),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, third, true)
	active3, err := store.Publish(ctx, storeTestProjectHash, active2.ActiveVersionID, third.version.ID)
	if err != nil {
		t.Fatalf("Publish(third): %v", err)
	}

	rolledBack, err := store.Rollback(ctx, storeTestProjectHash, active3.ActiveVersionID)
	if err != nil {
		t.Fatalf("Rollback(third): %v", err)
	}
	if rolledBack.ActiveVersionID != second.version.ID {
		t.Fatalf("rollback active = %q, want %q", rolledBack.ActiveVersionID, second.version.ID)
	}
	if rolledBack.PreviousGoodVersionID != first.version.ID {
		t.Fatalf("rollback previous good = %q, want %q",
			rolledBack.PreviousGoodVersionID, first.version.ID)
	}
	storeTestRequireDependenciesEqual(t, rolledBack.Dependencies, second.dependencies)
}

func TestVersionStore_RollbackRejectsCorruptTarget(t *testing.T) {
	ctx := context.Background()
	pair := storeTestPublishPair(t)
	root, store, first, active2 := pair.root, pair.store, pair.first, pair.active2
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	activePath := filepath.Join(projectDir, "active.json")
	activeBefore := storeTestReadFile(t, activePath)
	targetPath := filepath.Join(projectDir, "versions", first.version.ID+".json")
	storeTestReplaceFileBytes(
		t,
		targetPath,
		[]byte(first.version.PolicySHA256),
		[]byte(storeTestSHA256("corrupt-target")),
	)
	corruptTargetBefore := storeTestReadFile(t, targetPath)
	objectsBefore := storeTestSnapshotObjects(t, projectDir)

	_, err := store.Rollback(ctx, storeTestProjectHash, active2.ActiveVersionID)
	requireErrorIs(t, err, ErrCorruptStore)
	storeTestAssertActiveUnchanged(t, activePath, activeBefore)
	if after := storeTestReadFile(t, targetPath); !bytes.Equal(after, corruptTargetBefore) {
		t.Fatalf("rollback modified corrupt target file")
	}
	if after := storeTestSnapshotObjects(t, projectDir); !reflect.DeepEqual(after, objectsBefore) {
		t.Fatalf("rollback modified object files after rejecting corrupt target")
	}
	storeTestRequireNoTempFiles(t, projectDir)
}

func TestVersionStore_RollbackRejectsCorruptCurrentActive(t *testing.T) {
	ctx := context.Background()

	t.Run("corrupt current version", func(t *testing.T) {
		pair := storeTestPublishPair(t)
		projectDir := storeTestProjectDir(pair.root, storeTestProjectHash)
		activePath := filepath.Join(projectDir, "active.json")
		activeBefore := storeTestReadFile(t, activePath)
		currentVersionPath := filepath.Join(
			projectDir,
			"versions",
			pair.second.version.ID+".json",
		)
		storeTestReplaceFileBytes(
			t,
			currentVersionPath,
			[]byte(pair.second.version.PolicySHA256),
			[]byte(storeTestSHA256("corrupt-current")),
		)
		corruptCurrentBefore := storeTestReadFile(t, currentVersionPath)
		objectsBefore := storeTestSnapshotObjects(t, projectDir)

		_, err := pair.store.Rollback(
			ctx,
			storeTestProjectHash,
			pair.active2.ActiveVersionID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestAssertActiveUnchanged(t, activePath, activeBefore)
		if after := storeTestReadFile(t, currentVersionPath); !bytes.Equal(after, corruptCurrentBefore) {
			t.Fatalf("rollback modified corrupt current version file")
		}
		if after := storeTestSnapshotObjects(t, projectDir); !reflect.DeepEqual(after, objectsBefore) {
			t.Fatalf("rollback modified object files after rejecting corrupt current active")
		}
		storeTestRequireNoTempFiles(t, projectDir)
	})

	t.Run("missing target version", func(t *testing.T) {
		pair := storeTestPublishPair(t)
		projectDir := storeTestProjectDir(pair.root, storeTestProjectHash)
		activePath := filepath.Join(projectDir, "active.json")
		activeBefore := storeTestReadFile(t, activePath)
		targetPath := filepath.Join(
			projectDir,
			"versions",
			pair.first.version.ID+".json",
		)
		if err := os.Remove(targetPath); err != nil {
			t.Fatalf("remove target version: %v", err)
		}
		objectsBefore := storeTestSnapshotObjects(t, projectDir)

		_, err := pair.store.Rollback(
			ctx,
			storeTestProjectHash,
			pair.active2.ActiveVersionID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestAssertActiveUnchanged(t, activePath, activeBefore)
		if after := storeTestSnapshotObjects(t, projectDir); !reflect.DeepEqual(after, objectsBefore) {
			t.Fatalf("rollback modified object files after missing target")
		}
		storeTestRequireNoTempFiles(t, projectDir)
	})
}

func TestVersionStore_ActiveRejectsInvalidPreviousGoodRelation(t *testing.T) {
	ctx := context.Background()
	pair := storeTestPublishPair(t)
	projectDir := storeTestProjectDir(pair.root, storeTestProjectHash)
	activePath := filepath.Join(projectDir, "active.json")

	tampered := pair.active2
	tampered.PreviousGoodVersionID = ""
	tampered.ContentSHA256 = storeTestActiveManifestHash(t, tampered)
	storeTestWriteFile(t, activePath, storeTestJSONBytes(t, tampered))

	_, err := pair.store.Active(ctx, storeTestProjectHash)
	requireErrorIs(t, err, ErrCorruptStore)
	lockBusy, corrupt := pair.store.Health(ctx, storeTestProjectHash)
	if lockBusy || !corrupt {
		t.Fatalf("Health(invalid previous good) = (lockBusy=%v, corrupt=%v), want (false, true)",
			lockBusy, corrupt)
	}
}

func TestVersionStore_SaveRawReportValidatesIsolationShape(t *testing.T) {
	ctx := context.Background()
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "isolation-shape", storeTestBaseTime),
	)

	validUnverified := graph.promotionRaw
	validUnverified.Runner.Isolation = storeTestIsolation("unverified-runner")
	validUnverified.Runner.Isolation.Verified = false
	validUnverified.Runner.Isolation.ControlRootOutsideWorkspace = false
	validUnverified.Runner.Isolation.AgentCannotReadControl = false
	validUnverified.Runner.Isolation.VerifierIsolated = false
	validUnverified.ContentSHA256 = storeTestRunnerReportHash(t, validUnverified)

	root := t.TempDir()
	store := NewFileVersionStore(root)
	if err := store.SaveRawReport(ctx, storeTestProjectHash, validUnverified); err != nil {
		t.Fatalf("SaveRawReport(complete unverified attestation): %v", err)
	}

	testCases := []struct {
		name   string
		mutate func(*IsolationAttestation)
	}{
		{
			name: "missing provider",
			mutate: func(attestation *IsolationAttestation) {
				attestation.Provider = ""
			},
		},
		{
			name: "missing provider version",
			mutate: func(attestation *IsolationAttestation) {
				attestation.ProviderVersion = ""
			},
		},
		{
			name: "invalid evidence hash",
			mutate: func(attestation *IsolationAttestation) {
				attestation.EvidenceSHA256 = "not-a-sha256"
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			report := validUnverified
			report.Runner.Isolation = storeTestIsolation("invalid-" + testCase.name)
			report.Runner.Isolation.Verified = false
			report.Runner.Isolation.ControlRootOutsideWorkspace = false
			report.Runner.Isolation.AgentCannotReadControl = false
			report.Runner.Isolation.VerifierIsolated = false
			testCase.mutate(&report.Runner.Isolation)
			report.ContentSHA256 = storeTestRunnerReportHash(t, report)

			err := store.SaveRawReport(ctx, storeTestProjectHash, report)
			requireErrorIs(t, err, ErrInvalidCandidate)
			rawPath := filepath.Join(
				storeTestProjectDir(root, storeTestProjectHash),
				"raw-reports",
				report.ContentSHA256+".json",
			)
			if _, statErr := os.Stat(rawPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("invalid isolation report was written: %v", statErr)
			}
		})
	}
}

func TestVersionStore_SaveRawReportRejectsInvalidEvaluatorIDs(t *testing.T) {
	ctx := context.Background()
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "evaluator-ids", storeTestBaseTime),
	)

	testCases := []struct {
		name   string
		mutate func(*RunnerReport)
	}{
		{
			name: "runner slash",
			mutate: func(report *RunnerReport) {
				report.Runner.ID = "runner/safe"
			},
		},
		{
			name: "verifier at sign",
			mutate: func(report *RunnerReport) {
				report.Verifier.ID = "verifier@safe"
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			store := NewFileVersionStore(root)
			report := graph.promotionRaw
			testCase.mutate(&report)
			report.ContentSHA256 = storeTestRunnerReportHash(t, report)

			err := store.SaveRawReport(ctx, storeTestProjectHash, report)
			requireErrorIs(t, err, ErrInvalidCandidate)
			rawPath := filepath.Join(
				storeTestProjectDir(root, storeTestProjectHash),
				"raw-reports",
				report.ContentSHA256+".json",
			)
			if _, statErr := os.Stat(rawPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("invalid evaluator report was written: %v", statErr)
			}
		})
	}
}

func TestVersionStore_RejectsIDConflict(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "conflict", storeTestBaseTime),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, graph, true)

	candidatePath := filepath.Join(projectDir, "candidates", graph.candidate.ID+".json")
	candidateBefore := storeTestReadFile(t, candidatePath)
	candidateConflict := graph.candidate
	candidateConflict.CreatedAt = candidateConflict.CreatedAt.Add(time.Minute)
	err := store.SaveCandidate(ctx, storeTestProjectHash, candidateConflict)
	requireErrorIs(t, err, ErrIDConflict)
	if after := storeTestReadFile(t, candidatePath); !bytes.Equal(after, candidateBefore) {
		t.Fatalf("candidate file overwritten on ID conflict")
	}

	reportPath := filepath.Join(projectDir, "reports", graph.promotionReport.ID+".json")
	reportBefore := storeTestReadFile(t, reportPath)
	reportConflict := graph.promotionReport
	reportConflict.CreatedAt = reportConflict.CreatedAt.Add(time.Minute)
	err = store.SaveReport(ctx, storeTestProjectHash, reportConflict)
	requireErrorIs(t, err, ErrIDConflict)
	if after := storeTestReadFile(t, reportPath); !bytes.Equal(after, reportBefore) {
		t.Fatalf("report file overwritten on ID conflict")
	}

	versionPath := filepath.Join(projectDir, "versions", graph.version.ID+".json")
	versionBefore := storeTestReadFile(t, versionPath)
	versionConflict := graph.version
	versionConflict.CreatedAt = versionConflict.CreatedAt.Add(time.Minute)
	err = store.SaveVersion(ctx, storeTestProjectHash, versionConflict)
	requireErrorIs(t, err, ErrIDConflict)
	if after := storeTestReadFile(t, versionPath); !bytes.Equal(after, versionBefore) {
		t.Fatalf("version file overwritten on ID conflict")
	}

	if err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate); err != nil {
		t.Fatalf("idempotent SaveCandidate: %v", err)
	}
	if err := store.SaveRawReport(ctx, storeTestProjectHash, graph.promotionRaw); err != nil {
		t.Fatalf("idempotent SaveRawReport: %v", err)
	}
	if err := store.SaveReport(ctx, storeTestProjectHash, graph.promotionReport); err != nil {
		t.Fatalf("idempotent SaveReport: %v", err)
	}
	if err := store.SaveVersion(ctx, storeTestProjectHash, graph.version); err != nil {
		t.Fatalf("idempotent SaveVersion: %v", err)
	}
}

func TestVersionStore_SaveReportPolicyMismatchRules(t *testing.T) {
	ctx := context.Background()
	testCases := []struct {
		name        string
		decision    string
		reasonCodes []string
		wantErr     error
	}{
		{
			name:        "reject with frozen dependency mismatch reason",
			decision:    "reject",
			reasonCodes: []string{"frozen_dependency_mismatch"},
		},
		{
			name:        "inconclusive with frozen dependency mismatch reason",
			decision:    "inconclusive",
			reasonCodes: []string{"frozen_dependency_mismatch"},
		},
		{
			name:        "reject without frozen dependency mismatch reason",
			decision:    "reject",
			reasonCodes: []string{"critical_safety_regression"},
			wantErr:     ErrInvalidCandidate,
		},
		{
			name:        "promote",
			decision:    "promote",
			reasonCodes: []string{"ok"},
			wantErr:     ErrInvalidCandidate,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			store := NewFileVersionStore(root)
			graph := storeTestMakeGraph(
				t,
				storeTestSharedDependencyOptions(
					storeTestProjectHash,
					"base",
					"policy-mismatch-"+testCase.decision+"-"+strings.Join(testCase.reasonCodes, "-"),
					storeTestBaseTime,
				),
			)
			localPolicySHA := storeTestSHA256("local-policy:" + testCase.decision + ":" + strings.Join(testCase.reasonCodes, ":"))
			decision := storeTestGateDecision(
				t,
				graph.promotionRaw,
				testCase.decision,
				localPolicySHA,
				1,
			)
			decision.ReasonCodes = append([]string(nil), testCase.reasonCodes...)
			decision.ContentSHA256 = storeTestGateDecisionHash(t, decision)
			report := storeTestEvaluationReport(
				t,
				graph.promotionRaw,
				decision,
				storeTestBaseTime.Add(2*time.Minute),
			)
			if err := store.SaveRawReport(ctx, storeTestProjectHash, graph.promotionRaw); err != nil {
				t.Fatalf("SaveRawReport: %v", err)
			}

			err := store.SaveReport(ctx, storeTestProjectHash, report)
			if testCase.wantErr != nil {
				requireErrorIs(t, err, testCase.wantErr)
				reportPath := filepath.Join(
					storeTestProjectDir(root, storeTestProjectHash),
					"reports",
					report.ID+".json",
				)
				if _, statErr := os.Stat(reportPath); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("rejected policy-mismatch report was written: %v", statErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("SaveReport: %v", err)
			}

			reports, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
				Kind:          graph.promotionRaw.Kind,
				CandidateID:   graph.promotionRaw.CandidateID,
				PolicySHA256:  graph.promotionRaw.PolicySHA256,
				DatasetSHA256: graph.promotionRaw.Dataset.SHA256,
			})
			if err != nil {
				t.Fatalf("FindReports: %v", err)
			}
			if len(reports) != 1 || !reflect.DeepEqual(reports[0], report) {
				t.Fatalf("round-tripped reports = %#v, want exactly %#v", reports, report)
			}
		})
	}
}

func TestVersionStore_SaveReportEnforcesUniqueFinalDependencyKey(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(
			storeTestProjectHash,
			"base",
			"unique-final-key",
			storeTestBaseTime,
		),
	)
	firstRaw := graph.finalRaw
	firstDecision := storeTestGateDecision(
		t,
		firstRaw,
		"promote",
		firstRaw.PolicySHA256,
		1,
	)
	firstReport := storeTestEvaluationReport(
		t,
		firstRaw,
		firstDecision,
		storeTestBaseTime.Add(2*time.Minute),
	)
	secondRaw := firstRaw
	secondRaw.CreatedAt = firstRaw.CreatedAt.Add(time.Minute)
	secondRaw.ContentSHA256 = storeTestRunnerReportHash(t, secondRaw)
	if secondRaw.ContentSHA256 == firstRaw.ContentSHA256 {
		t.Fatal("final fixtures must have distinct raw hashes")
	}
	secondDecision := storeTestGateDecision(
		t,
		secondRaw,
		"promote",
		secondRaw.PolicySHA256,
		1,
	)
	secondReport := storeTestEvaluationReport(
		t,
		secondRaw,
		secondDecision,
		storeTestBaseTime.Add(2*time.Minute),
	)
	for _, raw := range []RunnerReport{firstRaw, secondRaw} {
		if err := store.SaveRawReport(ctx, storeTestProjectHash, raw); err != nil {
			t.Fatalf("SaveRawReport: %v", err)
		}
	}

	if err := store.SaveReport(ctx, storeTestProjectHash, firstReport); err != nil {
		t.Fatalf("SaveReport(first): %v", err)
	}
	err := store.SaveReport(ctx, storeTestProjectHash, secondReport)
	if !errors.Is(err, ErrIDConflict) {
		t.Fatalf("SaveReport(second) error = %v, want ErrIDConflict", err)
	}

	fingerprint := firstRaw.CandidateFingerprint
	reports, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
		Kind:                 ReportFinal,
		CandidateID:          firstRaw.CandidateID,
		TargetVersionID:      firstRaw.TargetVersionID,
		PolicySHA256:         firstRaw.PolicySHA256,
		CandidateFingerprint: &fingerprint,
		DatasetSHA256:        firstRaw.Dataset.SHA256,
	})
	if err != nil {
		t.Fatalf("FindReports: %v", err)
	}
	if len(reports) != 1 || !reflect.DeepEqual(reports[0], firstReport) {
		t.Fatalf("stored final reports = %#v, want exactly first %#v", reports, firstReport)
	}
}

func TestVersionStore_LockContentionAndCleanup(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	first := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "lock-v1", storeTestBaseTime),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, first, true)
	active, err := store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
	if err != nil {
		t.Fatalf("Publish(first): %v", err)
	}
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	lockPath := filepath.Join(projectDir, ".lock")
	lockSentinel := []byte("held by another process")
	storeTestWriteFile(t, lockPath, lockSentinel)

	err = store.SaveCandidate(ctx, storeTestProjectHash, first.candidate)
	requireErrorIs(t, err, ErrStoreBusy)
	_, err = store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
	requireErrorIs(t, err, ErrStoreBusy)
	_, err = store.Rollback(ctx, storeTestProjectHash, active.ActiveVersionID)
	requireErrorIs(t, err, ErrStoreBusy)
	if after := storeTestReadFile(t, lockPath); !bytes.Equal(after, lockSentinel) {
		t.Fatalf("lock contention modified foreign lock file")
	}

	loadedActive, err := store.Active(ctx, storeTestProjectHash)
	if err != nil {
		t.Fatalf("Active with lock held: %v", err)
	}
	if !reflect.DeepEqual(loadedActive, active) {
		t.Fatalf("Active changed while lock held")
	}
	if _, err := store.LoadRawReport(ctx, storeTestProjectHash, first.promotionRaw.ContentSHA256); err != nil {
		t.Fatalf("LoadRawReport with lock held: %v", err)
	}
	if reports, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{Kind: ReportPromotion}); err != nil {
		t.Fatalf("FindReports with lock held: %v", err)
	} else if len(reports) != 1 {
		t.Fatalf("FindReports with lock held returned %d reports, want 1", len(reports))
	}
	lockBusy, corrupt := store.Health(ctx, storeTestProjectHash)
	if !lockBusy || corrupt {
		t.Fatalf("Health with lock held = (lockBusy=%v, corrupt=%v), want (true, false)", lockBusy, corrupt)
	}

	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("remove test lock: %v", err)
	}
	err = store.SaveCandidate(ctx, storeTestProjectHash, first.candidate)
	requireErrorIs(t, err, ErrStale)
	next := storeTestCandidate(
		t,
		storeTestProjectHash,
		active.ActiveVersionID,
		"lock-v2",
		"lock-v2",
		storeTestBaseTime.Add(time.Hour),
	)
	if err := store.SaveCandidate(ctx, storeTestProjectHash, next); err != nil {
		t.Fatalf("SaveCandidate after removing lock: %v", err)
	}
	storeTestRequireNoTempFiles(t, projectDir)
}

func TestVersionStore_EmptyLockMarkerRecoveryAndFailClosedMarkers(t *testing.T) {
	ctx := context.Background()
	oversized := bytes.Repeat([]byte("x"), storeLockMarkerMaxBytes+1)
	testCases := []struct {
		name       string
		marker     []byte
		wantErr    error
		wantMarker []byte
	}{
		{
			name:       "empty marker left before initialization is recoverable",
			marker:     []byte{},
			wantMarker: []byte(storeLockReleasedMarker),
		},
		{
			name:       "foreign marker stays fail closed",
			marker:     []byte("held by another process"),
			wantErr:    ErrStoreBusy,
			wantMarker: []byte("held by another process"),
		},
		{
			name:       "malformed marker stays fail closed",
			marker:     []byte("evolution-lock-v1:not-a-valid-token"),
			wantErr:    ErrStoreBusy,
			wantMarker: []byte("evolution-lock-v1:not-a-valid-token"),
		},
		{
			name:       "live token stays fail closed after owner loss",
			marker:     []byte("evolution-lock-v1:0123456789abcdef0123456789abcdef"),
			wantErr:    ErrStoreBusy,
			wantMarker: []byte("evolution-lock-v1:0123456789abcdef0123456789abcdef"),
		},
		{
			name:       "oversized marker stays fail closed",
			marker:     oversized,
			wantErr:    ErrStoreBusy,
			wantMarker: oversized,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			projectDir := storeTestProjectDir(root, storeTestProjectHash)
			if err := os.MkdirAll(projectDir, 0o700); err != nil {
				t.Fatalf("create project directory: %v", err)
			}
			lockPath := filepath.Join(projectDir, ".lock")
			storeTestWriteFile(t, lockPath, tc.marker)

			candidate := storeTestCandidate(
				t,
				storeTestProjectHash,
				"base",
				"lock-marker-regression",
				"lock-marker-regression",
				storeTestBaseTime,
			)
			store := NewFileVersionStore(root)
			err := store.SaveCandidate(ctx, storeTestProjectHash, candidate)
			if tc.wantErr != nil {
				requireErrorIs(t, err, tc.wantErr)
				if after := storeTestReadFile(t, lockPath); !bytes.Equal(after, tc.wantMarker) {
					t.Fatalf("failed acquisition changed lock marker: got %q, want %q", after, tc.wantMarker)
				}
				if _, statErr := os.Stat(filepath.Join(
					projectDir,
					"candidates",
					candidate.ID+".json",
				)); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("failed acquisition wrote candidate: %v", statErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("SaveCandidate with recoverable empty marker: %v", err)
			}
			if after := storeTestReadFile(t, lockPath); !bytes.Equal(after, tc.wantMarker) {
				t.Fatalf("recovered lock marker = %q, want %q", after, tc.wantMarker)
			}
			if _, statErr := os.Stat(filepath.Join(
				projectDir,
				"candidates",
				candidate.ID+".json",
			)); statErr != nil {
				t.Fatalf("recovered mutation did not write candidate: %v", statErr)
			}
		})
	}
}

func TestVersionStore_WindowsFirstLockCreationRaceDoesNotPoison(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific LockFileEx first-creation interleaving")
	}

	ctx := context.Background()
	root := t.TempDir()
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	creatorCandidate := storeTestCandidate(
		t,
		storeTestProjectHash,
		"base",
		"windows-lock-creator",
		"windows-lock-creator",
		storeTestBaseTime,
	)
	contenderCandidate := storeTestCandidate(
		t,
		storeTestProjectHash,
		"base",
		"windows-lock-contender",
		"windows-lock-contender",
		storeTestBaseTime,
	)

	creatorStore := NewFileVersionStore(root)
	contenderStore := NewFileVersionStore(root)
	retryStore := NewFileVersionStore(root)
	creatorCreated := make(chan struct{})
	resumeCreator := make(chan struct{})
	contenderHeld := make(chan struct{})
	resumeContender := make(chan struct{})
	var creatorCreatedOnce, contenderHeldOnce sync.Once
	var resumeCreatorOnce, resumeContenderOnce sync.Once

	creatorStore.hooks.afterLockCreate = func() error {
		creatorCreatedOnce.Do(func() { close(creatorCreated) })
		<-resumeCreator
		return nil
	}
	contenderStore.hooks.afterPlatformLockHeld = func() error {
		contenderHeldOnce.Do(func() { close(contenderHeld) })
		<-resumeContender
		return nil
	}
	t.Cleanup(func() {
		resumeCreatorOnce.Do(func() { close(resumeCreator) })
		resumeContenderOnce.Do(func() { close(resumeContender) })
	})

	creatorResult := make(chan error, 1)
	go func() {
		creatorResult <- creatorStore.SaveCandidate(ctx, storeTestProjectHash, creatorCandidate)
	}()
	select {
	case <-creatorCreated:
	case err := <-creatorResult:
		t.Fatalf("creator returned before after-lock-create hook: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for creator after-lock-create hook")
	}

	contenderResult := make(chan error, 1)
	go func() {
		contenderResult <- contenderStore.SaveCandidate(ctx, storeTestProjectHash, contenderCandidate)
	}()
	select {
	case <-contenderHeld:
	case err := <-contenderResult:
		t.Fatalf("contender returned before after-platform-lock-held hook: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for contender to hold LockFileEx")
	}

	resumeCreatorOnce.Do(func() { close(resumeCreator) })
	var creatorErr error
	select {
	case creatorErr = <-creatorResult:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for creator lock call failure")
	}
	requireErrorIs(t, creatorErr, ErrStoreBusy)

	resumeContenderOnce.Do(func() { close(resumeContender) })
	var contenderErr error
	select {
	case contenderErr = <-contenderResult:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for contender marker initialization")
	}
	if contenderErr != nil && !errors.Is(contenderErr, ErrStoreBusy) {
		t.Fatalf("contender error = %v, want nil or ErrStoreBusy", contenderErr)
	}

	retryErr := retryStore.SaveCandidate(ctx, storeTestProjectHash, contenderCandidate)
	if retryErr != nil {
		t.Fatalf(
			"third mutation after first-lock race = %v (contender=%v); store remained poisoned",
			retryErr,
			contenderErr,
		)
	}
	if _, err := os.Stat(filepath.Join(
		projectDir,
		"candidates",
		creatorCandidate.ID+".json",
	)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("creator committed after losing LockFileEx authority: %v", err)
	}
	if _, err := os.Stat(filepath.Join(
		projectDir,
		"candidates",
		contenderCandidate.ID+".json",
	)); err != nil {
		t.Fatalf("winning contender candidate was not stored: %v", err)
	}
	storeTestRequireReleasedLock(t, projectDir)
}

func TestVersionStore_SaveCandidateRequiresCurrentParent(t *testing.T) {
	ctx := context.Background()

	t.Run("nonexistent initial parent", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		parent := "ver_" + storeTestSHA256("missing-parent")
		candidate := storeTestCandidate(
			t,
			storeTestProjectHash,
			parent,
			"missing-parent",
			"missing-parent",
			storeTestBaseTime,
		)

		err := store.SaveCandidate(ctx, storeTestProjectHash, candidate)
		requireErrorIs(t, err, ErrStale)
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		for _, rel := range []string{
			filepath.Join("candidates", candidate.ID+".json"),
			filepath.Join("artifacts", candidate.Artifacts[0].SHA256+".data"),
		} {
			if _, statErr := os.Stat(filepath.Join(projectDir, rel)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("stale candidate wrote %s: %v", rel, statErr)
			}
		}
		storeTestRequireNoTempFiles(t, projectDir)
	})

	t.Run("base parent after publish", func(t *testing.T) {
		root, store, _, active := storeTestPublishFirst(t, t.TempDir())
		_ = root
		candidate := storeTestCandidate(
			t,
			storeTestProjectHash,
			"base",
			"stale-base",
			"stale-base",
			storeTestBaseTime.Add(time.Hour),
		)

		err := store.SaveCandidate(ctx, storeTestProjectHash, candidate)
		requireErrorIs(t, err, ErrStale)

		next := storeTestCandidate(
			t,
			storeTestProjectHash,
			active.ActiveVersionID,
			"current-parent",
			"current-parent",
			storeTestBaseTime.Add(2*time.Hour),
		)
		if err := store.SaveCandidate(ctx, storeTestProjectHash, next); err != nil {
			t.Fatalf("SaveCandidate(current parent): %v", err)
		}
	})
}

func TestVersionStore_LockIsExclusiveDuringPublishAndReleased(t *testing.T) {
	ctx := context.Background()
	root, store, first, second, active1 := storeTestPrepareSecondVersion(t)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	lockPath := filepath.Join(projectDir, ".lock")

	sawLock := false
	var nestedErr error
	store.hooks.beforeReplace = func(_, target string) error {
		if filepath.Base(target) != "active.json" {
			return nil
		}
		info, err := os.Stat(lockPath)
		if err != nil {
			return fmt.Errorf("lock missing during publish: %w", err)
		}
		sawLock = true
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			return fmt.Errorf("lock mode = %04o, want 0600", info.Mode().Perm())
		}
		nestedErr = store.SaveCandidate(ctx, storeTestProjectHash, second.candidate)
		return nil
	}
	defer func() {
		store.hooks = fileVersionStoreHooks{}
	}()

	active2, err := store.Publish(ctx, storeTestProjectHash, active1.ActiveVersionID, second.version.ID)
	if err != nil {
		t.Fatalf("Publish(second): %v", err)
	}
	if !sawLock {
		t.Fatalf("publish did not observe exclusive lock")
	}
	requireErrorIs(t, nestedErr, ErrStoreBusy)
	if active2.ActiveVersionID != second.version.ID {
		t.Fatalf("published active = %q, want %q", active2.ActiveVersionID, second.version.ID)
	}
	storeTestRequireReleasedLock(t, projectDir)
	_ = first
}

func TestVersionStore_LockOwnershipSurvivesDeleteReplaceRace(t *testing.T) {
	ctx := context.Background()
	root, store, _, second, active1 := storeTestPrepareSecondVersion(t)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	activePath := filepath.Join(projectDir, "active.json")
	lockPath := filepath.Join(projectDir, ".lock")
	activeBefore := storeTestReadFile(t, activePath)
	next := storeTestCandidate(
		t,
		storeTestProjectHash,
		active1.ActiveVersionID,
		"lock-race-next",
		"lock-race-next",
		storeTestBaseTime.Add(2*time.Hour),
	)
	replacementLock := []byte("replacement owner lock")
	sawLock := false
	injected := false
	replacementInstalled := false
	var removeErr error
	var nestedErr error
	store.hooks.beforeReplace = func(_, target string) error {
		if filepath.Base(target) != "active.json" {
			return nil
		}
		if injected {
			return nil
		}
		info, err := os.Stat(lockPath)
		if err != nil {
			return fmt.Errorf("stat active lock: %w", err)
		}
		if info.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
			return fmt.Errorf("lock mode = %04o, want 0600", info.Mode().Perm())
		}
		injected = true
		removeErr = os.Remove(lockPath)
		if removeErr == nil {
			storeTestWriteFile(t, lockPath, replacementLock)
			replacementInstalled = true
		}
		sawLock = true
		nestedErr = store.SaveCandidate(ctx, storeTestProjectHash, next)
		return nil
	}
	defer func() {
		store.hooks = fileVersionStoreHooks{}
	}()

	_, err := store.Publish(
		ctx,
		storeTestProjectHash,
		active1.ActiveVersionID,
		second.version.ID,
	)
	if !sawLock {
		t.Fatalf("publish did not reach lock replacement hook")
	}
	requireErrorIs(t, nestedErr, ErrStoreBusy)
	if replacementInstalled {
		requireErrorIs(t, err, ErrStoreBusy)
		storeTestAssertActiveUnchanged(t, activePath, activeBefore)
		if after := storeTestReadFile(t, lockPath); !bytes.Equal(after, replacementLock) {
			t.Fatalf("publish removed or modified replacement owner lock: %q", after)
		}
		storeTestRequireNoTempFilesOnly(t, projectDir)

		if err := os.Remove(lockPath); err != nil {
			t.Fatalf("remove replacement lock: %v", err)
		}
		published, err := store.Publish(
			ctx,
			storeTestProjectHash,
			active1.ActiveVersionID,
			second.version.ID,
		)
		if err != nil {
			t.Fatalf("Publish after releasing replacement lock: %v", err)
		}
		if published.ActiveVersionID != second.version.ID {
			t.Fatalf("published active = %q, want %q", published.ActiveVersionID, second.version.ID)
		}
		storeTestRequireReleasedLock(t, projectDir)
		return
	}
	if removeErr == nil {
		t.Fatalf("lock removal succeeded without installing replacement")
	}
	if err != nil {
		t.Fatalf("Publish while OS held lock denied replacement: %v", err)
	}
	published, err := store.Active(ctx, storeTestProjectHash)
	if err != nil {
		t.Fatalf("Active after OS-blocked replacement: %v", err)
	}
	if published.ActiveVersionID != second.version.ID {
		t.Fatalf("published active = %q, want %q", published.ActiveVersionID, second.version.ID)
	}
	storeTestRequireReleasedLock(t, projectDir)
}

func TestVersionStore_CommitAuthoritySurvivesLockPathReplacement(t *testing.T) {
	ctx := context.Background()

	t.Run("rename active", func(t *testing.T) {
		root, store, _, second, active1 := storeTestPrepareSecondVersion(t)
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		lockPath := filepath.Join(projectDir, ".lock")
		nested := storeTestCandidate(
			t,
			storeTestProjectHash,
			active1.ActiveVersionID,
			"nested-after-rename-race",
			"nested-after-rename-race",
			storeTestBaseTime.Add(2*time.Hour),
		)
		replacementLock := []byte("replacement owner lock before rename")
		injected := false
		replacementInstalled := false
		var removeErr error
		var writeErr error
		var nestedErr error
		store.hooks.beforeCommit = func(_, target string, replace bool) error {
			if injected || filepath.Base(target) != "active.json" || !replace {
				return nil
			}
			injected = true
			removeErr = os.Remove(lockPath)
			nestedErr = store.SaveCandidate(ctx, storeTestProjectHash, nested)
			if removeErr == nil {
				writeErr = os.WriteFile(lockPath, replacementLock, 0o600)
				replacementInstalled = writeErr == nil
				if writeErr != nil {
					return fmt.Errorf("write replacement lock: %w", writeErr)
				}
			}
			return nil
		}
		defer func() {
			store.hooks = fileVersionStoreHooks{}
		}()

		published, err := store.Publish(
			ctx,
			storeTestProjectHash,
			active1.ActiveVersionID,
			second.version.ID,
		)
		if !injected {
			t.Fatalf("Publish did not reach post-verification commit hook")
		}
		requireErrorIs(t, nestedErr, ErrStoreBusy)
		if err != nil {
			t.Fatalf("Publish after lock path replacement: %v", err)
		}
		if published.ActiveVersionID != second.version.ID {
			t.Fatalf("published active = %q, want %q", published.ActiveVersionID, second.version.ID)
		}
		nestedPath := filepath.Join(projectDir, "candidates", nested.ID+".json")
		if _, err := os.Stat(nestedPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("second store wrote candidate after lock replacement: %v", err)
		}
		if replacementInstalled {
			if after := storeTestReadFile(t, lockPath); !bytes.Equal(after, replacementLock) {
				t.Fatalf("replacement lock = %q, want %q", after, replacementLock)
			}
			return
		}
		if removeErr == nil || writeErr != nil {
			t.Fatalf("lock replacement = (remove=%v, write=%v), want OS-blocked removal", removeErr, writeErr)
		}
		if after := storeTestReadFile(t, lockPath); bytes.Equal(after, replacementLock) {
			t.Fatalf("replacement lock installed despite blocked removal")
		}
	})

	t.Run("link immutable", func(t *testing.T) {
		root, store, _, active := storeTestPublishFirst(t, t.TempDir())
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		lockPath := filepath.Join(projectDir, ".lock")
		outer := storeTestCandidate(
			t,
			storeTestProjectHash,
			active.ActiveVersionID,
			"outer-link-race",
			"outer-link-race",
			storeTestBaseTime.Add(2*time.Hour),
		)
		nested := storeTestCandidate(
			t,
			storeTestProjectHash,
			active.ActiveVersionID,
			"nested-link-race",
			"nested-link-race",
			storeTestBaseTime.Add(3*time.Hour),
		)
		targetName := outer.ID + ".json"
		replacementLock := []byte("replacement owner lock before link")
		injected := false
		replacementInstalled := false
		var removeErr error
		var writeErr error
		var nestedErr error
		store.hooks.beforeCommit = func(_, target string, replace bool) error {
			if injected || replace || filepath.Base(target) != targetName {
				return nil
			}
			injected = true
			removeErr = os.Remove(lockPath)
			nestedErr = store.SaveCandidate(ctx, storeTestProjectHash, nested)
			if removeErr == nil {
				writeErr = os.WriteFile(lockPath, replacementLock, 0o600)
				replacementInstalled = writeErr == nil
				if writeErr != nil {
					return fmt.Errorf("write replacement lock: %w", writeErr)
				}
			}
			return nil
		}
		defer func() {
			store.hooks = fileVersionStoreHooks{}
		}()

		if err := store.SaveCandidate(ctx, storeTestProjectHash, outer); err != nil {
			t.Fatalf("SaveCandidate after lock path replacement: %v", err)
		}
		if !injected {
			t.Fatalf("SaveCandidate did not reach post-verification commit hook")
		}
		requireErrorIs(t, nestedErr, ErrStoreBusy)
		for _, rel := range []string{
			filepath.Join("candidates", nested.ID+".json"),
			filepath.Join("artifacts", nested.Artifacts[0].SHA256+".data"),
		} {
			if _, err := os.Stat(filepath.Join(projectDir, rel)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("second store wrote %s after lock replacement: %v", rel, err)
			}
		}
		for _, rel := range []string{
			filepath.Join("candidates", outer.ID+".json"),
			filepath.Join("artifacts", outer.Artifacts[0].SHA256+".data"),
		} {
			if _, err := os.Stat(filepath.Join(projectDir, rel)); err != nil {
				t.Fatalf("outer SaveCandidate did not commit %s: %v", rel, err)
			}
		}
		if replacementInstalled {
			if after := storeTestReadFile(t, lockPath); !bytes.Equal(after, replacementLock) {
				t.Fatalf("replacement lock = %q, want %q", after, replacementLock)
			}
			return
		}
		if removeErr == nil || writeErr != nil {
			t.Fatalf("lock replacement = (remove=%v, write=%v), want OS-blocked removal", removeErr, writeErr)
		}
		if after := storeTestReadFile(t, lockPath); bytes.Equal(after, replacementLock) {
			t.Fatalf("replacement lock installed despite blocked removal")
		}
	})
}

func TestVersionStore_ReleaseDoesNotUnlinkReplacementLock(t *testing.T) {
	ctx := context.Background()
	root, store, _, second, active1 := storeTestPrepareSecondVersion(t)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	lockPath := filepath.Join(projectDir, ".lock")
	replacementLock := []byte("replacement owner lock before release")
	injected := false
	replacementInstalled := false
	var removeErr error
	var writeErr error
	store.hooks.lockRelease = func() error {
		if injected {
			return nil
		}
		injected = true
		removeErr = os.Remove(lockPath)
		if removeErr == nil {
			writeErr = os.WriteFile(lockPath, replacementLock, 0o600)
			replacementInstalled = writeErr == nil
			if writeErr != nil {
				return fmt.Errorf("write replacement lock: %w", writeErr)
			}
		}
		return nil
	}
	defer func() {
		store.hooks = fileVersionStoreHooks{}
	}()

	published, err := store.Publish(
		ctx,
		storeTestProjectHash,
		active1.ActiveVersionID,
		second.version.ID,
	)
	if err != nil {
		t.Fatalf("Publish after lock release hook: %v", err)
	}
	if !injected {
		t.Fatalf("Publish did not invoke lock release hook")
	}
	if published.ActiveVersionID != second.version.ID {
		t.Fatalf("published active = %q, want %q", published.ActiveVersionID, second.version.ID)
	}
	if replacementInstalled {
		if after := storeTestReadFile(t, lockPath); !bytes.Equal(after, replacementLock) {
			t.Fatalf("release modified replacement lock: got %q, want %q", after, replacementLock)
		}
		return
	}
	if removeErr == nil || writeErr != nil {
		t.Fatalf("lock replacement = (remove=%v, write=%v), want OS-blocked removal", removeErr, writeErr)
	}
	if after := storeTestReadFile(t, lockPath); bytes.Equal(after, replacementLock) {
		t.Fatalf("replacement lock installed despite blocked removal")
	}
}

func TestVersionStore_HealthIsReadOnlyAndDetectsCorruption(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh store is not created", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		lockBusy, corrupt := store.Health(ctx, storeTestProjectHash)
		if lockBusy || corrupt {
			t.Fatalf("Health(fresh) = (lockBusy=%v, corrupt=%v), want (false, false)", lockBusy, corrupt)
		}
		if _, err := os.Stat(filepath.Join(root, "controlled-evolution")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Health created controlled-evolution directory: %v", err)
		}
	})

	t.Run("valid published store", func(t *testing.T) {
		root, store, _, _ := storeTestPublishFirst(t, t.TempDir())
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		beforeFiles := storeTestProjectFiles(t, projectDir)
		lockBusy, corrupt := store.Health(ctx, storeTestProjectHash)
		if lockBusy || corrupt {
			t.Fatalf("Health(valid) = (lockBusy=%v, corrupt=%v), want (false, false)", lockBusy, corrupt)
		}
		if afterFiles := storeTestProjectFiles(t, projectDir); !reflect.DeepEqual(afterFiles, beforeFiles) {
			t.Fatalf("Health mutated files:\nbefore %v\nafter  %v", beforeFiles, afterFiles)
		}
	})

	t.Run("lock busy without corruption", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		if err := os.MkdirAll(projectDir, 0o700); err != nil {
			t.Fatalf("create project directory: %v", err)
		}
		lockPath := filepath.Join(projectDir, ".lock")
		storeTestWriteFile(t, lockPath, []byte("busy"))
		lockBusy, corrupt := store.Health(ctx, storeTestProjectHash)
		if !lockBusy || corrupt {
			t.Fatalf("Health(lock) = (lockBusy=%v, corrupt=%v), want (true, false)", lockBusy, corrupt)
		}
		if data := storeTestReadFile(t, lockPath); !bytes.Equal(data, []byte("busy")) {
			t.Fatalf("Health modified lock file")
		}
	})

	t.Run("lock busy tolerates in-flight temporary object", func(t *testing.T) {
		root, store, _, _ := storeTestPublishFirst(t, t.TempDir())
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		storeTestWriteFile(t, filepath.Join(projectDir, ".lock"), []byte("busy"))
		tempPath := filepath.Join(projectDir, "reports", ".tmp-in-flight")
		storeTestWriteFile(t, tempPath, []byte("partial"))

		lockBusy, corrupt := store.Health(ctx, storeTestProjectHash)
		if !lockBusy || corrupt {
			t.Fatalf("Health(lock+temp) = (lockBusy=%v, corrupt=%v), want (true, false)",
				lockBusy, corrupt)
		}
		if data := storeTestReadFile(t, tempPath); !bytes.Equal(data, []byte("partial")) {
			t.Fatalf("Health modified in-flight temporary object")
		}
	})

	t.Run("unreferenced corrupt candidate", func(t *testing.T) {
		ctx := context.Background()
		root := t.TempDir()
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(storeTestProjectHash, "base", "health-candidate", storeTestBaseTime),
		)
		if err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate); err != nil {
			t.Fatalf("SaveCandidate: %v", err)
		}
		candidatePath := filepath.Join(
			storeTestProjectDir(root, storeTestProjectHash),
			"candidates",
			graph.candidate.ID+".json",
		)
		storeTestReplaceFileBytes(
			t,
			candidatePath,
			[]byte(graph.candidate.Diagnosis),
			[]byte("Tampered diagnosis"),
		)
		before := storeTestReadFile(t, candidatePath)
		lockBusy, corrupt := store.Health(ctx, storeTestProjectHash)
		if lockBusy || !corrupt {
			t.Fatalf("Health(corrupt candidate) = (lockBusy=%v, corrupt=%v), want (false, true)",
				lockBusy, corrupt)
		}
		if after := storeTestReadFile(t, candidatePath); !bytes.Equal(after, before) {
			t.Fatalf("Health modified corrupt candidate")
		}
	})
}

func TestVersionStore_IgnoresCrashLeftTemporaryFiles(t *testing.T) {
	ctx := context.Background()
	root, store, first, active := storeTestPublishFirst(t, t.TempDir())
	projectDir := storeTestProjectDir(root, storeTestProjectHash)

	tempPaths := []string{
		filepath.Join(projectDir, ".tmp-active-crash"),
		filepath.Join(projectDir, "candidates", ".tmp-candidate-crash"),
		filepath.Join(projectDir, "raw-reports", ".tmp-raw-crash"),
		filepath.Join(projectDir, "reports", ".tmp-report-crash"),
		filepath.Join(projectDir, "versions", ".tmp-version-crash"),
		filepath.Join(projectDir, "artifacts", ".tmp-artifact-crash"),
	}
	for _, path := range tempPaths {
		storeTestWriteFile(t, path, []byte("partial"))
	}

	loaded, err := store.Active(ctx, storeTestProjectHash)
	if err != nil {
		t.Fatalf("Active with crash-left temp files: %v", err)
	}
	if !reflect.DeepEqual(loaded, active) {
		t.Fatalf("Active with temp files = %#v, want %#v", loaded, active)
	}
	reports, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{Kind: ReportPromotion})
	if err != nil {
		t.Fatalf("FindReports with crash-left temp files: %v", err)
	}
	if len(reports) == 0 || !reflect.DeepEqual(reports[0], first.promotionReport) {
		t.Fatalf("FindReports with temp files = %#v, want promotion report", reports)
	}
	lockBusy, corrupt := store.Health(ctx, storeTestProjectHash)
	if lockBusy || corrupt {
		t.Fatalf("Health(temp) = (lockBusy=%v, corrupt=%v), want (false, false)", lockBusy, corrupt)
	}

	retried, err := store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
	if err != nil {
		t.Fatalf("idempotent Publish with crash-left temp files: %v", err)
	}
	if !reflect.DeepEqual(retried, active) {
		t.Fatalf("idempotent Publish changed active: %#v", retried)
	}
	if err := store.SaveRawReport(ctx, storeTestProjectHash, first.promotionRaw); err != nil {
		t.Fatalf("idempotent SaveRawReport with crash-left temp files: %v", err)
	}
	if err := store.SaveVersion(ctx, storeTestProjectHash, first.version); err != nil {
		t.Fatalf("idempotent SaveVersion with crash-left temp files: %v", err)
	}
	for _, path := range tempPaths {
		if data := storeTestReadFile(t, path); !bytes.Equal(data, []byte("partial")) {
			t.Fatalf("store modified crash-left temp file %s", path)
		}
	}
}

func TestVersionStore_LoadRawReportVerifiesContentAddress(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "raw-address", storeTestBaseTime),
	)
	if err := store.SaveRawReport(ctx, storeTestProjectHash, graph.promotionRaw); err != nil {
		t.Fatalf("SaveRawReport: %v", err)
	}

	loaded, err := store.LoadRawReport(ctx, storeTestProjectHash, graph.promotionRaw.ContentSHA256)
	if err != nil {
		t.Fatalf("LoadRawReport: %v", err)
	}
	if !reflect.DeepEqual(loaded, graph.promotionRaw) {
		t.Fatalf("loaded raw report = %#v, want %#v", loaded, graph.promotionRaw)
	}

	missing := storeTestSHA256("missing-raw")
	_, err = store.LoadRawReport(ctx, storeTestProjectHash, missing)
	requireErrorIs(t, err, ErrNotFound)

	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	rawPath := filepath.Join(projectDir, "raw-reports", graph.promotionRaw.ContentSHA256+".json")
	validJSON := storeTestReadFile(t, rawPath)
	storeTestReplaceFileBytes(
		t,
		rawPath,
		[]byte(graph.promotionRaw.CandidateID),
		[]byte("cand_"+storeTestSHA256("wrong-candidate")),
	)
	_, err = store.LoadRawReport(ctx, storeTestProjectHash, graph.promotionRaw.ContentSHA256)
	requireErrorIs(t, err, ErrCorruptStore)

	otherSHA := storeTestSHA256("wrong-name")
	otherPath := filepath.Join(projectDir, "raw-reports", otherSHA+".json")
	storeTestWriteFile(t, otherPath, validJSON)
	_, err = store.LoadRawReport(ctx, storeTestProjectHash, otherSHA)
	requireErrorIs(t, err, ErrCorruptStore)

	badHashReport := graph.promotionRaw
	badHashReport.ContentSHA256 = storeTestSHA256("bad-content-hash")
	err = store.SaveRawReport(ctx, storeTestProjectHash, badHashReport)
	requireErrorIs(t, err, ErrInvalidCandidate)
	badHashPath := filepath.Join(projectDir, "raw-reports", badHashReport.ContentSHA256+".json")
	if _, statErr := os.Stat(badHashPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("SaveRawReport persisted an invalid report: %v", statErr)
	}
}

func TestVersionStore_CallerValidationErrorsAreInvalidCandidates(t *testing.T) {
	ctx := context.Background()
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "caller-validation", storeTestBaseTime),
	)

	t.Run("SaveRawReport", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		report := graph.promotionRaw
		report.Runner.ID = "runner/invalid"
		report.ContentSHA256 = storeTestRunnerReportHash(t, report)

		err := store.SaveRawReport(ctx, storeTestProjectHash, report)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if errors.Is(err, ErrCorruptStore) {
			t.Fatalf("SaveRawReport caller validation returned ErrCorruptStore: %v", err)
		}
		path := filepath.Join(
			storeTestProjectDir(root, storeTestProjectHash),
			"raw-reports",
			report.ContentSHA256+".json",
		)
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("invalid raw report was written: %v", statErr)
		}
	})

	t.Run("SaveReport", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		report := graph.promotionReport
		report.SchemaVersion = 2

		err := store.SaveReport(ctx, storeTestProjectHash, report)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if errors.Is(err, ErrCorruptStore) {
			t.Fatalf("SaveReport caller validation returned ErrCorruptStore: %v", err)
		}
		path := filepath.Join(
			storeTestProjectDir(root, storeTestProjectHash),
			"reports",
			report.ID+".json",
		)
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("invalid evaluation report was written: %v", statErr)
		}
	})

	t.Run("SaveVersion", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		version := graph.version
		version.SchemaVersion = 2

		err := store.SaveVersion(ctx, storeTestProjectHash, version)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if errors.Is(err, ErrCorruptStore) {
			t.Fatalf("SaveVersion caller validation returned ErrCorruptStore: %v", err)
		}
		path := filepath.Join(
			storeTestProjectDir(root, storeTestProjectHash),
			"versions",
			version.ID+".json",
		)
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("invalid version was written: %v", statErr)
		}
	})

	t.Run("SaveVersion preserves ErrIsolationUnverified", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		candidate := storeTestCandidate(
			t,
			storeTestProjectHash,
			"base",
			"unverified-version",
			"unverified-version",
			storeTestBaseTime,
		)
		raw := storeTestRunnerReport(
			t,
			candidate,
			ReportPromotion,
			"",
			storeTestSHA256("unverified-policy"),
			"unverified-promotion",
			"",
			storeTestBaseTime.Add(time.Minute),
		)
		raw.Runner.Isolation = storeTestIsolation("unverified")
		raw.Runner.Isolation.Verified = false
		raw.Runner.Isolation.ControlRootOutsideWorkspace = false
		raw.Runner.Isolation.AgentCannotReadControl = false
		raw.Runner.Isolation.VerifierIsolated = false
		raw.ContentSHA256 = storeTestRunnerReportHash(t, raw)
		decision := storeTestGateDecision(t, raw, "promote", raw.PolicySHA256, 1)
		report := storeTestEvaluationReport(t, raw, decision, storeTestBaseTime.Add(2*time.Minute))
		version := storeTestVersion(t, candidate, report, raw.PolicySHA256, storeTestBaseTime.Add(3*time.Minute))

		if err := store.SaveCandidate(ctx, storeTestProjectHash, candidate); err != nil {
			t.Fatalf("SaveCandidate: %v", err)
		}
		if err := store.SaveRawReport(ctx, storeTestProjectHash, raw); err != nil {
			t.Fatalf("SaveRawReport: %v", err)
		}
		if err := store.SaveReport(ctx, storeTestProjectHash, report); err != nil {
			t.Fatalf("SaveReport: %v", err)
		}
		err := store.SaveVersion(ctx, storeTestProjectHash, version)
		requireErrorIs(t, err, ErrIsolationUnverified)
		if errors.Is(err, ErrInvalidCandidate) || errors.Is(err, ErrCorruptStore) {
			t.Fatalf("SaveVersion misclassified ErrIsolationUnverified: %v", err)
		}
	})
}

func TestVersionStore_ActiveGraphPreservesIOErrors(t *testing.T) {
	ctx := context.Background()
	_, store, first, _ := storeTestPublishFirst(t, t.TempDir())
	versionName := first.version.ID + ".json"
	store.hooks.beforeRead = func(path string) error {
		if filepath.Base(path) == versionName {
			return errors.New("injected version read failure")
		}
		return nil
	}
	defer func() {
		store.hooks = fileVersionStoreHooks{}
	}()

	_, err := store.Active(ctx, storeTestProjectHash)
	requireErrorIs(t, err, ErrIO)
	if errors.Is(err, ErrCorruptStore) {
		t.Fatalf("Active misclassified version read I/O as ErrCorruptStore: %v", err)
	}

	_, err = store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
	requireErrorIs(t, err, ErrIO)
	if errors.Is(err, ErrCorruptStore) {
		t.Fatalf("idempotent Publish misclassified version read I/O as ErrCorruptStore: %v", err)
	}

	_, err = store.Rollback(ctx, storeTestProjectHash, first.version.ID)
	requireErrorIs(t, err, ErrIO)
	if errors.Is(err, ErrCorruptStore) {
		t.Fatalf("Rollback misclassified active read I/O as ErrCorruptStore: %v", err)
	}
}

func TestVersionStore_ReadsRemainSafeDuringAtomicActiveReplacement(t *testing.T) {
	ctx := context.Background()
	root, store, _, second, active1 := storeTestPrepareSecondVersion(t)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	replaced := false
	var published ActiveManifest
	store.hooks.beforeRead = func(path string) error {
		if replaced || filepath.Base(path) != "active.json" {
			return nil
		}
		replaced = true
		var err error
		published, err = store.Publish(
			ctx,
			storeTestProjectHash,
			active1.ActiveVersionID,
			second.version.ID,
		)
		return err
	}
	defer func() {
		store.hooks = fileVersionStoreHooks{}
	}()

	loaded, err := store.Active(ctx, storeTestProjectHash)
	if err != nil {
		t.Fatalf("Active during atomic replacement: %v", err)
	}
	if !replaced {
		t.Fatalf("Active did not exercise replacement hook")
	}
	if !reflect.DeepEqual(loaded, active1) && !reflect.DeepEqual(loaded, published) {
		t.Fatalf("Active during replacement = %#v, want old %#v or new %#v", loaded, active1, published)
	}
	after, err := store.Active(ctx, storeTestProjectHash)
	if err != nil {
		t.Fatalf("Active after atomic replacement: %v", err)
	}
	if !reflect.DeepEqual(after, published) {
		t.Fatalf("Active after replacement = %#v, want %#v", after, published)
	}
	storeTestRequireNoTempFiles(t, projectDir)
}

func TestVersionStore_RejectsInvalidProjectHashesAndPaths(t *testing.T) {
	ctx := context.Background()
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "path-validation", storeTestBaseTime),
	)
	validRawSHA := graph.promotionRaw.ContentSHA256
	invalidProjects := []string{
		"",
		"..",
		"../../outside",
		strings.Repeat("A", 64),
		strings.Repeat("1", 63),
		strings.Repeat("1", 65),
		strings.Repeat("1", 63) + "g",
	}
	for _, projectHash := range invalidProjects {
		t.Run(fmt.Sprintf("project %q", projectHash), func(t *testing.T) {
			root := t.TempDir()
			store := NewFileVersionStore(root)

			if _, err := store.Active(ctx, projectHash); err == nil {
				t.Fatalf("Active accepted invalid project hash")
			}
			if err := store.SaveCandidate(ctx, projectHash, graph.candidate); err == nil {
				t.Fatalf("SaveCandidate accepted invalid project hash")
			}
			if err := store.SaveRawReport(ctx, projectHash, graph.promotionRaw); err == nil {
				t.Fatalf("SaveRawReport accepted invalid project hash")
			}
			if _, err := store.LoadRawReport(ctx, projectHash, validRawSHA); err == nil {
				t.Fatalf("LoadRawReport accepted invalid project hash")
			}
			if err := store.SaveReport(ctx, projectHash, graph.promotionReport); err == nil {
				t.Fatalf("SaveReport accepted invalid project hash")
			}
			if err := store.SaveVersion(ctx, projectHash, graph.version); err == nil {
				t.Fatalf("SaveVersion accepted invalid project hash")
			}
			if _, err := store.FindReports(ctx, projectHash, ReportFilter{Kind: ReportPromotion}); err == nil {
				t.Fatalf("FindReports accepted invalid project hash")
			}
			if _, err := store.Publish(ctx, projectHash, "base", graph.version.ID); err == nil {
				t.Fatalf("Publish accepted invalid project hash")
			}
			if _, err := store.Rollback(ctx, projectHash, graph.version.ID); err == nil {
				t.Fatalf("Rollback accepted invalid project hash")
			}
			lockBusy, corrupt := store.Health(ctx, projectHash)
			if lockBusy || !corrupt {
				t.Fatalf("Health(invalid project) = (lockBusy=%v, corrupt=%v), want (false, true)",
					lockBusy, corrupt)
			}
			if _, err := os.Stat(filepath.Join(root, "controlled-evolution")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid project hash created storage: %v", err)
			}
		})
	}

	t.Run("invalid object identifiers", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		outside := filepath.Join(root, "outside-sentinel.txt")
		storeTestWriteFile(t, outside, []byte("untouched"))

		invalidIDs := []string{"../escape", strings.Repeat("1", 64), "ver_not-hex", "ver_" + strings.Repeat("A", 64)}
		for _, invalid := range invalidIDs {
			if _, err := store.LoadRawReport(ctx, storeTestProjectHash, invalid); err == nil {
				t.Fatalf("LoadRawReport accepted invalid raw SHA %q", invalid)
			}
			if _, err := store.Publish(ctx, storeTestProjectHash, "base", invalid); err == nil {
				t.Fatalf("Publish accepted invalid version ID %q", invalid)
			}
			if _, err := store.Publish(ctx, storeTestProjectHash, invalid, graph.version.ID); err == nil {
				t.Fatalf("Publish accepted invalid expected parent %q", invalid)
			}
			if _, err := store.Rollback(ctx, storeTestProjectHash, invalid); err == nil {
				t.Fatalf("Rollback accepted invalid active version ID %q", invalid)
			}
		}
		if _, err := os.Stat(filepath.Join(root, "controlled-evolution")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("invalid object IDs created storage: %v", err)
		}
		if data := storeTestReadFile(t, outside); !bytes.Equal(data, []byte("untouched")) {
			t.Fatalf("invalid IDs modified outside sentinel")
		}
	})
}

func TestVersionStore_ReferencedObjectsFailClosed(t *testing.T) {
	ctx := context.Background()

	t.Run("SaveReport requires stored raw report", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(storeTestProjectHash, "base", "missing-raw", storeTestBaseTime),
		)
		err := store.SaveReport(ctx, storeTestProjectHash, graph.promotionReport)
		requireErrorIs(t, err, ErrNotFound)
		reportPath := filepath.Join(
			storeTestProjectDir(root, storeTestProjectHash),
			"reports",
			graph.promotionReport.ID+".json",
		)
		if _, statErr := os.Stat(reportPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("SaveReport wrote report without raw object: %v", statErr)
		}
	})

	t.Run("SaveVersion requires promotion report", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(storeTestProjectHash, "base", "missing-promo", storeTestBaseTime),
		)
		if err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate); err != nil {
			t.Fatalf("SaveCandidate: %v", err)
		}
		err := store.SaveVersion(ctx, storeTestProjectHash, graph.version)
		requireErrorIs(t, err, ErrNotFound)
	})

	t.Run("SaveVersion requires artifact bytes", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(storeTestProjectHash, "base", "missing-artifact", storeTestBaseTime),
		)
		if err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate); err != nil {
			t.Fatalf("SaveCandidate: %v", err)
		}
		storeTestSaveRawAndReport(t, ctx, store, storeTestProjectHash, graph.promotionRaw, graph.promotionReport)
		artifactPath := filepath.Join(
			storeTestProjectDir(root, storeTestProjectHash),
			"artifacts",
			graph.candidate.Artifacts[0].SHA256+".data",
		)
		if err := os.Remove(artifactPath); err != nil {
			t.Fatalf("remove artifact: %v", err)
		}
		err := store.SaveVersion(ctx, storeTestProjectHash, graph.version)
		if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrCorruptStore) {
			t.Fatalf("SaveVersion error = %v, want ErrNotFound or ErrCorruptStore", err)
		}
	})

	t.Run("SaveVersion requires parent version", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestGraphOptions{
				projectHash:     storeTestProjectHash,
				parentVersionID: "ver_" + storeTestSHA256("missing-parent"),
				candidateSeed:   "missing-parent",
				createdAt:       storeTestBaseTime,
			},
		)
		err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate)
		requireErrorIs(t, err, ErrStale)

		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		storeTestSaveCandidateFile(t, projectDir, graph.candidate)
		artifactPath := filepath.Join(
			projectDir,
			"artifacts",
			graph.candidate.Artifacts[0].SHA256+".data",
		)
		if err := os.MkdirAll(filepath.Dir(artifactPath), 0o700); err != nil {
			t.Fatalf("mkdir artifacts: %v", err)
		}
		storeTestWriteFile(t, artifactPath, []byte(graph.candidate.Artifacts[0].Content))
		storeTestSaveRawAndReport(t, ctx, store, storeTestProjectHash, graph.promotionRaw, graph.promotionReport)
		err = store.SaveVersion(ctx, storeTestProjectHash, graph.version)
		requireErrorIs(t, err, ErrNotFound)
	})

	t.Run("SaveVersion rejects non-promote promotion report", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestGraphOptions{
				projectHash:       storeTestProjectHash,
				parentVersionID:   "base",
				candidateSeed:     "rejected-promotion",
				createdAt:         storeTestBaseTime,
				promotionDecision: "reject",
			},
		)
		if err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate); err != nil {
			t.Fatalf("SaveCandidate: %v", err)
		}
		storeTestSaveRawAndReport(t, ctx, store, storeTestProjectHash, graph.promotionRaw, graph.promotionReport)
		err := store.SaveVersion(ctx, storeTestProjectHash, graph.version)
		requireErrorIs(t, err, ErrGateNotPromoted)
	})
}

func TestVersionStore_PublishRequiresUniqueMatchingFinalReport(t *testing.T) {
	ctx := context.Background()

	testCases := []struct {
		name          string
		prepareSecond func(t *testing.T, root string, store *FileVersionStore, first storeTestVersionGraph) storeTestVersionGraph
		wantError     error
	}{
		{
			name: "missing final report",
			prepareSecond: func(t *testing.T, root string, store *FileVersionStore, first storeTestVersionGraph) storeTestVersionGraph {
				_ = root
				second := storeTestMakeGraph(
					t,
					storeTestSharedDependencyOptions(
						storeTestProjectHash,
						first.version.ID,
						"missing-final",
						storeTestBaseTime.Add(time.Hour),
					),
				)
				storeTestSaveGraph(t, ctx, store, storeTestProjectHash, second, false)
				return second
			},
			wantError: ErrGateNotPromoted,
		},
		{
			name: "non-promote final report",
			prepareSecond: func(t *testing.T, root string, store *FileVersionStore, first storeTestVersionGraph) storeTestVersionGraph {
				_ = root
				second := storeTestMakeGraph(
					t,
					storeTestGraphOptions{
						projectHash:          storeTestProjectHash,
						parentVersionID:      first.version.ID,
						candidateSeed:        "reject-final",
						fingerprintSeed:      "shared-fingerprint",
						policySHA256:         storeTestSHA256("shared-policy"),
						promotionDatasetSeed: "shared-promotion-dataset",
						finalDatasetSeed:     "shared-final-dataset",
						createdAt:            storeTestBaseTime.Add(time.Hour),
						finalDecision:        "reject",
					},
				)
				storeTestSaveGraph(t, ctx, store, storeTestProjectHash, second, true)
				return second
			},
			wantError: ErrGateNotPromoted,
		},
		{
			name: "mismatched final parent",
			prepareSecond: func(t *testing.T, root string, store *FileVersionStore, first storeTestVersionGraph) storeTestVersionGraph {
				_ = root
				second := storeTestMakeGraph(
					t,
					storeTestGraphOptions{
						projectHash:          storeTestProjectHash,
						parentVersionID:      first.version.ID,
						candidateSeed:        "wrong-final-parent",
						fingerprintSeed:      "shared-fingerprint",
						policySHA256:         storeTestSHA256("shared-policy"),
						promotionDatasetSeed: "shared-promotion-dataset",
						finalDatasetSeed:     "shared-final-dataset",
						createdAt:            storeTestBaseTime.Add(time.Hour),
						finalParentOverride:  "base",
					},
				)
				storeTestSaveGraph(t, ctx, store, storeTestProjectHash, second, true)
				return second
			},
			wantError: ErrGateNotPromoted,
		},
		{
			name: "duplicate matching promote final",
			prepareSecond: func(t *testing.T, root string, store *FileVersionStore, first storeTestVersionGraph) storeTestVersionGraph {
				_ = root
				second := storeTestMakeGraph(
					t,
					storeTestSharedDependencyOptions(
						storeTestProjectHash,
						first.version.ID,
						"duplicate-final",
						storeTestBaseTime.Add(time.Hour),
					),
				)
				storeTestSaveGraph(t, ctx, store, storeTestProjectHash, second, true)
				altRaw := storeTestRunnerReport(
					t,
					second.candidate,
					ReportFinal,
					second.version.ID,
					second.version.PolicySHA256,
					"alternate-final-dataset",
					"",
					storeTestBaseTime.Add(2*time.Hour),
				)
				altDecision := storeTestGateDecision(
					t,
					altRaw,
					"promote",
					second.version.PolicySHA256,
					9,
				)
				altReport := storeTestEvaluationReport(
					t,
					altRaw,
					altDecision,
					storeTestBaseTime.Add(2*time.Hour+time.Minute),
				)
				storeTestSaveRawAndReport(t, ctx, store, storeTestProjectHash, altRaw, altReport)
				return second
			},
			wantError: ErrIDConflict,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			store := NewFileVersionStore(root)
			first := storeTestMakeGraph(
				t,
				storeTestSharedDependencyOptions(storeTestProjectHash, "base", "final-base", storeTestBaseTime),
			)
			storeTestSaveGraph(t, ctx, store, storeTestProjectHash, first, true)
			active1, err := store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
			if err != nil {
				t.Fatalf("Publish(first): %v", err)
			}
			second := testCase.prepareSecond(t, root, store, first)
			projectDir := storeTestProjectDir(root, storeTestProjectHash)
			activePath := filepath.Join(projectDir, "active.json")
			activeBefore := storeTestReadFile(t, activePath)

			_, err = store.Publish(ctx, storeTestProjectHash, active1.ActiveVersionID, second.version.ID)
			requireErrorIs(t, err, testCase.wantError)
			storeTestAssertActiveUnchanged(t, activePath, activeBefore)
			storeTestRequireNoTempFiles(t, projectDir)
		})
	}
}

func TestVersionStore_PublishRejectsChangedFrozenDependencies(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	first := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "frozen-v1", storeTestBaseTime),
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, first, true)
	active1, err := store.Publish(ctx, storeTestProjectHash, "base", first.version.ID)
	if err != nil {
		t.Fatalf("Publish(first): %v", err)
	}

	second := storeTestMakeGraph(
		t,
		storeTestGraphOptions{
			projectHash:          storeTestProjectHash,
			parentVersionID:      first.version.ID,
			candidateSeed:        "frozen-v2",
			fingerprintSeed:      "changed-fingerprint",
			policySHA256:         storeTestSHA256("changed-policy"),
			promotionDatasetSeed: "shared-promotion-dataset",
			finalDatasetSeed:     "shared-final-dataset",
			createdAt:            storeTestBaseTime.Add(time.Hour),
		},
	)
	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, second, true)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	activePath := filepath.Join(projectDir, "active.json")
	activeBefore := storeTestReadFile(t, activePath)

	_, err = store.Publish(ctx, storeTestProjectHash, active1.ActiveVersionID, second.version.ID)
	requireErrorIs(t, err, ErrStale)
	storeTestAssertActiveUnchanged(t, activePath, activeBefore)
	storeTestRequireNoTempFiles(t, projectDir)
}

func TestVersionStore_FindReportsExactFiltersAndSorting(t *testing.T) {
	ctx := context.Background()
	store := NewFileVersionStore(t.TempDir())
	tieTime := storeTestBaseTime.Add(10 * time.Minute)

	graphA := storeTestMakeGraph(
		t,
		storeTestGraphOptions{
			projectHash:          storeTestProjectHash,
			parentVersionID:      "base",
			candidateSeed:        "filter-a",
			fingerprintSeed:      "filter-fingerprint-a",
			policySHA256:         storeTestSHA256("filter-policy-a"),
			promotionDatasetSeed: "filter-promo-a",
			finalDatasetSeed:     "filter-final-a",
			createdAt:            storeTestBaseTime,
		},
	)
	graphA.promotionReport.CreatedAt = tieTime
	graphA.finalReport.CreatedAt = tieTime

	graphB := storeTestMakeGraph(
		t,
		storeTestGraphOptions{
			projectHash:          storeTestProjectHash,
			parentVersionID:      "base",
			candidateSeed:        "filter-b",
			fingerprintSeed:      "filter-fingerprint-b",
			policySHA256:         storeTestSHA256("filter-policy-b"),
			promotionDatasetSeed: "filter-promo-b",
			finalDatasetSeed:     "filter-final-b",
			createdAt:            storeTestBaseTime.Add(20 * time.Minute),
		},
	)
	graphB.promotionReport.CreatedAt = tieTime

	storeTestSaveGraphReports(t, ctx, store, storeTestProjectHash, graphA, true)
	storeTestSaveGraphReports(t, ctx, store, storeTestProjectHash, graphB, true)

	fingerprintA := graphA.candidate.CandidateFingerprint
	exact, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
		Kind:                 ReportFinal,
		CandidateID:          graphA.candidate.ID,
		TargetVersionID:      graphA.version.ID,
		PolicySHA256:         graphA.version.PolicySHA256,
		CandidateFingerprint: &fingerprintA,
		DatasetSHA256:        graphA.finalRaw.Dataset.SHA256,
	})
	if err != nil {
		t.Fatalf("FindReports(exact): %v", err)
	}
	if len(exact) != 1 || !reflect.DeepEqual(exact[0], graphA.finalReport) {
		t.Fatalf("FindReports(exact) = %#v, want only %#v", exact, graphA.finalReport)
	}

	byCandidate, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
		CandidateID: graphA.candidate.ID,
	})
	if err != nil {
		t.Fatalf("FindReports(candidate only): %v", err)
	}
	if len(byCandidate) != 2 {
		t.Fatalf("FindReports(candidate only) returned %d reports, want 2", len(byCandidate))
	}
	if byCandidate[0].ID > byCandidate[1].ID {
		t.Fatalf("equal-time reports not sorted by ID ASC: %q then %q",
			byCandidate[0].ID, byCandidate[1].ID)
	}
	for _, report := range byCandidate {
		if report.Raw.CandidateID != graphA.candidate.ID {
			t.Fatalf("candidate filter returned report for %q", report.Raw.CandidateID)
		}
	}

	byFingerprint, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
		CandidateFingerprint: &fingerprintA,
	})
	if err != nil {
		t.Fatalf("FindReports(fingerprint): %v", err)
	}
	if len(byFingerprint) != 2 {
		t.Fatalf("FindReports(fingerprint) returned %d reports, want 2", len(byFingerprint))
	}
	wrongFingerprint := graphB.candidate.CandidateFingerprint
	byWrongFingerprint, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
		CandidateFingerprint: &wrongFingerprint,
	})
	if err != nil {
		t.Fatalf("FindReports(other fingerprint): %v", err)
	}
	if len(byWrongFingerprint) != 2 {
		t.Fatalf("FindReports(other fingerprint) returned %d reports, want 2", len(byWrongFingerprint))
	}

	byDataset, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
		DatasetSHA256: graphB.promotionRaw.Dataset.SHA256,
	})
	if err != nil {
		t.Fatalf("FindReports(dataset): %v", err)
	}
	if len(byDataset) != 1 || byDataset[0].ID != graphB.promotionReport.ID {
		t.Fatalf("FindReports(dataset) = %#v, want promotion %q", byDataset, graphB.promotionReport.ID)
	}

	byTarget, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
		TargetVersionID: graphA.version.ID,
	})
	if err != nil {
		t.Fatalf("FindReports(target): %v", err)
	}
	if len(byTarget) != 1 || byTarget[0].ID != graphA.finalReport.ID {
		t.Fatalf("FindReports(target) = %#v, want final %q", byTarget, graphA.finalReport.ID)
	}

	all, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{Kind: ReportFinal})
	if err != nil {
		t.Fatalf("FindReports(kind final): %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("FindReports(kind final) returned %d reports, want 2", len(all))
	}
	if all[0].CreatedAt.After(all[1].CreatedAt) ||
		(all[0].CreatedAt.Equal(all[1].CreatedAt) && all[0].ID > all[1].ID) {
		t.Fatalf("reports not sorted by CreatedAt ASC, ID ASC: %#v", all)
	}

	if _, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{}); err == nil {
		t.Fatalf("FindReports accepted zero filter")
	}
	if _, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{Kind: "unknown"}); err == nil {
		t.Fatalf("FindReports accepted unknown kind")
	}
	invalidFingerprint := CandidateFingerprint{}
	if _, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{
		CandidateFingerprint: &invalidFingerprint,
	}); err == nil {
		t.Fatalf("FindReports accepted invalid fingerprint filter")
	}

	t.Run("no partial results on corrupt object", func(t *testing.T) {
		root := t.TempDir()
		corruptStore := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(storeTestProjectHash, "base", "partial", storeTestBaseTime),
		)
		storeTestSaveGraphReports(t, ctx, corruptStore, storeTestProjectHash, graph, true)
		corruptPath := filepath.Join(
			storeTestProjectDir(root, storeTestProjectHash),
			"reports",
			graph.promotionReport.ID+".json",
		)
		storeTestReplaceFileBytes(
			t,
			corruptPath,
			[]byte(graph.promotionReport.ContentSHA256),
			[]byte(storeTestSHA256("partial-corrupt")),
		)
		reports, err := corruptStore.FindReports(ctx, storeTestProjectHash, ReportFilter{Kind: ReportFinal})
		requireErrorIs(t, err, ErrCorruptStore)
		if len(reports) != 0 {
			t.Fatalf("FindReports returned partial results on corruption: %#v", reports)
		}
	})
}

func TestVersionStore_StrictJSONRejectsMalformedStoredObjects(t *testing.T) {
	ctx := context.Background()
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "strict-json", storeTestBaseTime),
	)
	storedActive := ActiveManifest{
		SchemaVersion:         1,
		ProjectIDHash:         storeTestProjectHash,
		Generation:            1,
		ActiveVersionID:       graph.version.ID,
		PreviousGoodVersionID: "",
		Dependencies:          graph.dependencies,
		UpdatedAt:             storeTestBaseTime,
	}
	storedActive.ContentSHA256 = storeTestActiveManifestHash(t, storedActive)

	type storedObjectCase struct {
		name     string
		valid    []byte
		nullPath string
		typePath string
		exercise func(t *testing.T, data []byte)
	}
	objectCases := []storedObjectCase{
		{
			name:     "candidate",
			valid:    storeTestJSONBytes(t, graph.candidate),
			nullPath: "artifacts[0].size",
			typePath: "artifacts[0].size",
			exercise: func(t *testing.T, data []byte) {
				root := t.TempDir()
				store := NewFileVersionStore(root)
				projectDir := storeTestProjectDir(root, storeTestProjectHash)
				path := storeTestWriteJSONAtProjectPath(
					t,
					projectDir,
					"candidates/"+graph.candidate.ID+".json",
					data,
				)
				before := storeTestReadFile(t, path)
				err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate)
				requireErrorIs(t, err, ErrCorruptStore)
				if after := storeTestReadFile(t, path); !bytes.Equal(after, before) {
					t.Fatalf("SaveCandidate overwrote malformed candidate file")
				}
			},
		},
		{
			name:     "raw report",
			valid:    storeTestJSONBytes(t, graph.promotionRaw),
			nullPath: "runner",
			typePath: "cases[0].b0.episodes",
			exercise: func(t *testing.T, data []byte) {
				root := t.TempDir()
				store := NewFileVersionStore(root)
				projectDir := storeTestProjectDir(root, storeTestProjectHash)
				storeTestWriteJSONAtProjectPath(
					t,
					projectDir,
					"raw-reports/"+graph.promotionRaw.ContentSHA256+".json",
					data,
				)
				_, err := store.LoadRawReport(ctx, storeTestProjectHash, graph.promotionRaw.ContentSHA256)
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
		{
			name:     "evaluation report",
			valid:    storeTestJSONBytes(t, graph.promotionReport),
			nullPath: "raw.candidate_fingerprint.base.model_identity_sha256",
			typePath: "decision.metrics.cases",
			exercise: func(t *testing.T, data []byte) {
				root := t.TempDir()
				store := NewFileVersionStore(root)
				projectDir := storeTestProjectDir(root, storeTestProjectHash)
				storeTestWriteJSONAtProjectPath(
					t,
					projectDir,
					"reports/"+graph.promotionReport.ID+".json",
					data,
				)
				_, err := store.FindReports(ctx, storeTestProjectHash, ReportFilter{Kind: ReportPromotion})
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
		{
			name:     "version",
			valid:    storeTestJSONBytes(t, graph.version),
			nullPath: "artifacts[0].size",
			typePath: "schema_version",
			exercise: func(t *testing.T, data []byte) {
				root := t.TempDir()
				store := NewFileVersionStore(root)
				projectDir := storeTestProjectDir(root, storeTestProjectHash)
				storeTestSaveGraph(t, ctx, store, storeTestProjectHash, graph, true)
				storeTestWriteJSONAtProjectPath(
					t,
					projectDir,
					"versions/"+graph.version.ID+".json",
					data,
				)
				err := store.SaveVersion(ctx, storeTestProjectHash, graph.version)
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
		{
			name:     "active manifest",
			valid:    storeTestJSONBytes(t, storedActive),
			nullPath: "dependencies.policy_sha256",
			typePath: "generation",
			exercise: func(t *testing.T, data []byte) {
				root := t.TempDir()
				store := NewFileVersionStore(root)
				projectDir := storeTestProjectDir(root, storeTestProjectHash)
				storeTestSaveGraph(t, ctx, store, storeTestProjectHash, graph, true)
				storeTestWriteJSONAtProjectPath(t, projectDir, "active.json", data)
				_, err := store.Active(ctx, storeTestProjectHash)
				requireErrorIs(t, err, ErrCorruptStore)
			},
		},
	}

	for _, objectCase := range objectCases {
		t.Run(objectCase.name, func(t *testing.T) {
			mutations := []struct {
				name   string
				mutate func([]byte) []byte
			}{
				{
					name: "duplicate top-level key",
					mutate: func(input []byte) []byte {
						return storeTestDuplicateSchemaKey(t, input)
					},
				},
				{
					name: "unknown top-level key",
					mutate: func(input []byte) []byte {
						return storeTestAddUnknownField(t, input)
					},
				},
				{
					name:   "trailing data",
					mutate: storeTestAppendTrailingData,
				},
				{
					name: "invalid utf-8",
					mutate: func(input []byte) []byte {
						return storeTestInvalidUTF8AtStart(t, input)
					},
				},
				{
					name: "null non-pointer field",
					mutate: func(input []byte) []byte {
						return setJSONNullAtPath(t, input, objectCase.nullPath)
					},
				},
				{
					name: "wrong token type",
					mutate: func(input []byte) []byte {
						return storeTestSetJSONValueAtPath(t, input, objectCase.typePath, "wrong-type")
					},
				},
			}
			for _, mutation := range mutations {
				t.Run(mutation.name, func(t *testing.T) {
					objectCase.exercise(t, mutation.mutate(objectCase.valid))
				})
			}
		})
	}
}

func TestVersionStore_RejectsOversizedStoredJSON(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	large := append([]byte(`{"schema_version":1}`), bytes.Repeat([]byte(" "), 2<<20)...)
	path := storeTestWriteJSONAtProjectPath(t, projectDir, "active.json", large)
	before := storeTestReadFile(t, path)

	_, err := store.Active(ctx, storeTestProjectHash)
	requireErrorIs(t, err, ErrCorruptStore)
	if after := storeTestReadFile(t, path); !bytes.Equal(after, before) {
		t.Fatalf("Active modified oversized active.json")
	}
}

func TestVersionStore_SaveObjectsLayoutExactBytesAndModes(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	graph := storeTestMakeGraph(
		t,
		storeTestSharedDependencyOptions(storeTestProjectHash, "base", "layout", storeTestBaseTime),
	)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)

	_, err := store.Active(ctx, storeTestProjectHash)
	requireErrorIs(t, err, ErrNotFound)

	storeTestSaveGraph(t, ctx, store, storeTestProjectHash, graph, true)
	artifactPath := filepath.Join(
		projectDir,
		"artifacts",
		graph.candidate.Artifacts[0].SHA256+".data",
	)
	if got := storeTestReadFile(t, artifactPath); !bytes.Equal(got, []byte(graph.candidate.Artifacts[0].Content)) {
		t.Fatalf("stored artifact bytes = %q, want exact normalized content %q",
			got, graph.candidate.Artifacts[0].Content)
	}

	candidatePath := filepath.Join(projectDir, "candidates", graph.candidate.ID+".json")
	candidate, err := DecodeFinalizedCandidate(storeTestReadFile(t, candidatePath))
	if err != nil {
		t.Fatalf("DecodeFinalizedCandidate(stored): %v", err)
	}
	if !reflect.DeepEqual(candidate, graph.candidate) {
		t.Fatalf("stored candidate = %#v, want %#v", candidate, graph.candidate)
	}

	rawPath := filepath.Join(projectDir, "raw-reports", graph.promotionRaw.ContentSHA256+".json")
	raw, err := store.LoadRawReport(ctx, storeTestProjectHash, graph.promotionRaw.ContentSHA256)
	if err != nil {
		t.Fatalf("LoadRawReport(stored): %v", err)
	}
	if !reflect.DeepEqual(raw, graph.promotionRaw) {
		t.Fatalf("stored raw report = %#v, want %#v", raw, graph.promotionRaw)
	}

	reportPath := filepath.Join(projectDir, "reports", graph.promotionReport.ID+".json")
	versionPath := filepath.Join(projectDir, "versions", graph.version.ID+".json")
	for _, path := range []string{candidatePath, artifactPath, rawPath, reportPath, versionPath} {
		storeTestRequireMode(t, path, 0o600)
	}

	active, err := store.Publish(ctx, storeTestProjectHash, "base", graph.version.ID)
	if err != nil {
		t.Fatalf("Publish(first): %v", err)
	}
	if active.Generation != 1 || active.ActiveVersionID != graph.version.ID ||
		active.PreviousGoodVersionID != "" {
		t.Fatalf("first publish manifest = %#v", active)
	}
	storeTestRequireDependenciesEqual(t, active.Dependencies, graph.dependencies)
	storeTestRequireManifestValid(t, active)
	activePath := filepath.Join(projectDir, "active.json")
	storeTestRequireMode(t, activePath, 0o600)

	for _, dir := range []string{
		filepath.Join(root, "controlled-evolution"),
		filepath.Join(root, "controlled-evolution", "projects"),
		projectDir,
		filepath.Join(projectDir, "artifacts"),
		filepath.Join(projectDir, "candidates"),
		filepath.Join(projectDir, "raw-reports"),
		filepath.Join(projectDir, "reports"),
		filepath.Join(projectDir, "versions"),
	} {
		storeTestRequireMode(t, dir, 0o700)
	}
}

func TestVersionStore_RejectsDirectoryLinksInStoragePath(t *testing.T) {
	ctx := context.Background()

	t.Run("controlled evolution link", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		storeTestCreateDirectoryLink(
			t,
			outside,
			filepath.Join(root, "controlled-evolution"),
		)
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				storeTestProjectHash,
				"base",
				"linked-controlled-evolution",
				storeTestBaseTime,
			),
		)

		err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestRequireDirectoryEmpty(t, outside)
	})

	t.Run("projects link", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		controlled := filepath.Join(root, "controlled-evolution")
		if err := os.Mkdir(controlled, 0o700); err != nil {
			t.Fatalf("Mkdir(controlled-evolution): %v", err)
		}
		storeTestCreateDirectoryLink(
			t,
			outside,
			filepath.Join(controlled, "projects"),
		)
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				storeTestProjectHash,
				"base",
				"linked-projects",
				storeTestBaseTime,
			),
		)

		err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestRequireDirectoryEmpty(t, outside)
	})

	t.Run("project link", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		projects := filepath.Join(root, "controlled-evolution", "projects")
		if err := os.MkdirAll(projects, 0o700); err != nil {
			t.Fatalf("MkdirAll(projects): %v", err)
		}
		storeTestCreateDirectoryLink(
			t,
			outside,
			filepath.Join(projects, storeTestProjectHash),
		)
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				storeTestProjectHash,
				"base",
				"linked-project",
				storeTestBaseTime,
			),
		)

		err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestRequireDirectoryEmpty(t, outside)
	})

	t.Run("artifact directory link", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		if err := os.MkdirAll(projectDir, 0o700); err != nil {
			t.Fatalf("MkdirAll(project): %v", err)
		}
		storeTestCreateDirectoryLink(
			t,
			outside,
			filepath.Join(projectDir, "artifacts"),
		)
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				storeTestProjectHash,
				"base",
				"linked-artifacts",
				storeTestBaseTime,
			),
		)

		err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestRequireDirectoryEmpty(t, outside)
	})

	t.Run("candidate directory link", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		if err := os.MkdirAll(filepath.Join(projectDir, "artifacts"), 0o700); err != nil {
			t.Fatalf("MkdirAll(artifacts): %v", err)
		}
		storeTestCreateDirectoryLink(
			t,
			outside,
			filepath.Join(projectDir, "candidates"),
		)
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				storeTestProjectHash,
				"base",
				"linked-candidates",
				storeTestBaseTime,
			),
		)

		err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestRequireDirectoryEmpty(t, outside)
	})

	t.Run("raw report directory link", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		if err := os.MkdirAll(projectDir, 0o700); err != nil {
			t.Fatalf("MkdirAll(project): %v", err)
		}
		storeTestCreateDirectoryLink(
			t,
			outside,
			filepath.Join(projectDir, "raw-reports"),
		)
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				storeTestProjectHash,
				"base",
				"linked-raw-reports",
				storeTestBaseTime,
			),
		)

		err := store.SaveRawReport(ctx, storeTestProjectHash, graph.promotionRaw)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestRequireDirectoryEmpty(t, outside)
	})

	t.Run("report directory link", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		if err := os.MkdirAll(projectDir, 0o700); err != nil {
			t.Fatalf("MkdirAll(project): %v", err)
		}
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				storeTestProjectHash,
				"base",
				"linked-reports",
				storeTestBaseTime,
			),
		)
		if err := store.SaveRawReport(ctx, storeTestProjectHash, graph.promotionRaw); err != nil {
			t.Fatalf("SaveRawReport(promotion): %v", err)
		}
		storeTestCreateDirectoryLink(
			t,
			outside,
			filepath.Join(projectDir, "reports"),
		)

		err := store.SaveReport(ctx, storeTestProjectHash, graph.promotionReport)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestRequireDirectoryEmpty(t, outside)
	})

	t.Run("version directory link", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		projectDir := storeTestProjectDir(root, storeTestProjectHash)
		if err := os.MkdirAll(projectDir, 0o700); err != nil {
			t.Fatalf("MkdirAll(project): %v", err)
		}
		store := NewFileVersionStore(root)
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				storeTestProjectHash,
				"base",
				"linked-versions",
				storeTestBaseTime,
			),
		)
		if err := store.SaveCandidate(ctx, storeTestProjectHash, graph.candidate); err != nil {
			t.Fatalf("SaveCandidate: %v", err)
		}
		if err := store.SaveRawReport(ctx, storeTestProjectHash, graph.promotionRaw); err != nil {
			t.Fatalf("SaveRawReport(promotion): %v", err)
		}
		if err := store.SaveReport(ctx, storeTestProjectHash, graph.promotionReport); err != nil {
			t.Fatalf("SaveReport(promotion): %v", err)
		}
		storeTestCreateDirectoryLink(
			t,
			outside,
			filepath.Join(projectDir, "versions"),
		)

		err := store.SaveVersion(ctx, storeTestProjectHash, graph.version)
		requireErrorIs(t, err, ErrCorruptStore)
		storeTestRequireDirectoryEmpty(t, outside)
	})
}

func TestVersionStore_RejectsFileReplacementBetweenStatAndRead(t *testing.T) {
	ctx := context.Background()
	_, store, first, _ := storeTestPublishFirst(t, t.TempDir())
	versionName := first.version.ID + ".json"
	replaced := false
	store.hooks.beforeRead = func(path string) error {
		if filepath.Base(path) != versionName || replaced {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
		replaced = true
		return nil
	}
	defer func() {
		store.hooks = fileVersionStoreHooks{}
	}()

	_, err := store.Active(ctx, storeTestProjectHash)
	requireErrorIs(t, err, ErrCorruptStore)
	if !replaced {
		t.Fatalf("Active did not exercise version read hook")
	}
}

func storeTestCreateDirectoryLink(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("Symlink(%q, %q): %v", target, link, err)
		}
		return
	}
	command := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create directory junction %q -> %q: %v (%s)", link, target, err, output)
	}
}

func storeTestRequireDirectoryEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("outside directory %s contains %v, want empty", dir, names)
	}
}
