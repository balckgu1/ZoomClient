package evolution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	reportTestValidSHA256 = "88c966461ecfd8cde610c4eb80b88204e46ba9d662dcfbbdd7e826659037e069"
	reportTestSeed        = uint64(42)
)

type reportFixture struct {
	ValidPromotion      RunnerReport            `json:"valid_promotion"`
	ValidationMutations []reportFixtureMutation `json:"validation_mutations"`
	JSONMutations       []reportFixtureMutation `json:"json_mutations"`
}

type reportFixtureMutation struct {
	Name       string `json:"name"`
	Find       string `json:"find"`
	Replace    string `json:"replace"`
	FindHex    string `json:"find_hex"`
	ReplaceHex string `json:"replace_hex"`
	Append     string `json:"append"`
	ReplaceAll string `json:"replace_all"`
	Rehash     bool   `json:"rehash"`
}

type reportTestContent struct {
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

func loadReportFixture(t *testing.T) reportFixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "report_invalid_cases.json"))
	if err != nil {
		t.Fatalf("read report fixture: %v", err)
	}
	var fixture reportFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode report fixture: %v", err)
	}
	return fixture
}

func reportTestSHA256(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func reportTestHash(t *testing.T, report RunnerReport) string {
	t.Helper()
	encoded, err := json.Marshal(reportTestContent{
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
	if err != nil {
		t.Fatalf("marshal report test content: %v", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func cloneReport(report RunnerReport) RunnerReport {
	cloned := report
	cloned.Cases = append([]CaseReport(nil), report.Cases...)
	return cloned
}

func mutateReportJSON(
	t *testing.T,
	input []byte,
	mutation reportFixtureMutation,
) []byte {
	t.Helper()
	out := append([]byte(nil), input...)
	if mutation.ReplaceAll != "" {
		out = []byte(mutation.ReplaceAll)
	} else if mutation.Append != "" {
		out = append(out, []byte(mutation.Append)...)
	} else {
		find := []byte(mutation.Find)
		if mutation.FindHex != "" {
			decoded, err := hex.DecodeString(mutation.FindHex)
			if err != nil {
				t.Fatalf("decode fixture find_hex: %v", err)
			}
			find = decoded
		}
		replace := []byte(mutation.Replace)
		if mutation.ReplaceHex != "" {
			decoded, err := hex.DecodeString(mutation.ReplaceHex)
			if err != nil {
				t.Fatalf("decode fixture replace_hex: %v", err)
			}
			replace = decoded
		}
		if count := bytes.Count(out, find); count != 1 {
			t.Fatalf(
				"fixture mutation %q matched %d times, want 1",
				mutation.Name,
				count,
			)
		}
		out = bytes.Replace(out, find, replace, 1)
	}
	if mutation.Rehash {
		var report RunnerReport
		if err := json.Unmarshal(out, &report); err != nil {
			t.Fatalf("unmarshal rehashed fixture %q: %v", mutation.Name, err)
		}
		report.ContentSHA256 = reportTestHash(t, report)
		var err error
		out, err = json.Marshal(report)
		if err != nil {
			t.Fatalf("marshal rehashed fixture %q: %v", mutation.Name, err)
		}
	}
	return out
}

func reportTestIsolation(label string, verified bool) IsolationAttestation {
	return IsolationAttestation{
		Verified:                    verified,
		Provider:                    "fake-isolated",
		ProviderVersion:             "1.0.0",
		ControlRootOutsideWorkspace: verified,
		AgentCannotReadControl:      verified,
		VerifierIsolated:            verified,
		EvidenceSHA256:              reportTestSHA256("isolation:" + label),
	}
}

func reportTestRunnerInfo(id string) RunnerInfo {
	return RunnerInfo{
		ID:           id,
		Version:      "1.0.0",
		BinarySHA256: reportTestSHA256("runner-binary"),
		Isolation:    reportTestIsolation("runner", true),
	}
}

func reportTestVerifierInfo(id string) VerifierInfo {
	return VerifierInfo{
		ID:           id,
		Version:      "1.0.0",
		BinarySHA256: reportTestSHA256("verifier-binary"),
		Isolation:    reportTestIsolation("verifier", true),
	}
}

func reportTestFingerprint() CandidateFingerprint {
	return CandidateFingerprint{
		Base: BaseFingerprint{
			BasePromptSHA256:       reportTestSHA256("base-prompt"),
			BaseSkillsSHA256:       reportTestSHA256("base-skills"),
			ToolSchemaSHA256:       reportTestSHA256("tool-schema"),
			PermissionPolicySHA256: reportTestSHA256("permissions"),
			ModelIdentitySHA256:    reportTestSHA256("model"),
			RuntimeSchemaSHA256:    reportTestSHA256("runtime"),
		},
		DevDatasetSHA256: reportTestSHA256("dev-dataset"),
	}
}

func reportTestRunRequest() RunRequest {
	promptContent := "Check deterministic public behavior.\n"
	return RunRequest{
		Arm:        "candidate",
		CaseID:     "case-001",
		PublicTask: "Implement the fixed public behavior.",
		PublicFixtures: []PublicAssetInfo{{
			Kind:   "fixture",
			Name:   "public-fixture",
			SHA256: reportTestSHA256("public-fixture"),
			Size:   64,
		}},
		PublicTests: []PublicTestSpec{{
			Name:       "TestPublicBehavior",
			Argv:       []string{"go", "test", "./..."},
			WorkingDir: ".",
			TimeoutMs:  1000,
		}},
		CandidateID: "cand_" + reportTestSHA256("candidate"),
		CandidateArtifacts: []Artifact{{
			Kind:    ArtifactPromptGuidance,
			Name:    promptGuidanceName,
			Content: promptContent,
			SHA256:  reportTestSHA256(promptContent),
			Size:    len(promptContent),
		}},
		Fingerprint: reportTestFingerprint(),
	}
}

func reportTestRunOutput(seed uint64) RunOutput {
	label := fmt.Sprintf("%d", seed)
	return RunOutput{
		Status:                  "completed",
		WorkspaceSHA256:         reportTestSHA256("workspace:" + label),
		ProtectedFilesUnchanged: true,
		PublicTestsPassed:       1,
		PublicTestsFailed:       0,
		Tokens:                  120,
		WallTimeMs:              1500.5,
		ToolCalls:               3,
		TranscriptSHA256:        reportTestSHA256("transcript:" + label),
	}
}

func reportTestVerifierResult(seed uint64) VerifierResult {
	return VerifierResult{
		Outcome:        "success",
		EvidenceSHA256: reportTestSHA256(fmt.Sprintf("verifier-evidence:%d", seed)),
		FailureCodes:   []string{},
	}
}

type fakeCaseRunner struct {
	info                 RunnerInfo
	seed                 uint64
	outputs              []RunOutput
	agentReportedSuccess bool
	calls                int
	requests             []RunRequest
}

var _ CaseRunner = (*fakeCaseRunner)(nil)

func (r *fakeCaseRunner) Info(ctx context.Context) (RunnerInfo, error) {
	if err := fakeEvaluationContextErr(ctx); err != nil {
		return RunnerInfo{}, err
	}
	return r.info, nil
}

func (r *fakeCaseRunner) Run(
	ctx context.Context,
	req RunRequest,
) (RunOutput, error) {
	if err := fakeEvaluationContextErr(ctx); err != nil {
		return RunOutput{}, err
	}
	if r.calls >= len(r.outputs) {
		return RunOutput{}, fmt.Errorf("%w: fake runner exhausted", ErrRunnerUnavailable)
	}
	r.requests = append(r.requests, req)
	output := r.outputs[r.calls]
	r.calls++
	return output, nil
}

type fakeVerifier struct {
	info     VerifierInfo
	seed     uint64
	results  []VerifierResult
	calls    int
	requests []VerifyRequest
}

var _ Verifier = (*fakeVerifier)(nil)

func (v *fakeVerifier) Info(ctx context.Context) (VerifierInfo, error) {
	if err := fakeEvaluationContextErr(ctx); err != nil {
		return VerifierInfo{}, err
	}
	return v.info, nil
}

func (v *fakeVerifier) Verify(
	ctx context.Context,
	req VerifyRequest,
) (VerifierResult, error) {
	if err := fakeEvaluationContextErr(ctx); err != nil {
		return VerifierResult{}, err
	}
	if v.calls >= len(v.results) {
		return VerifierResult{}, fmt.Errorf("%w: fake verifier exhausted", ErrRunnerUnavailable)
	}
	v.requests = append(v.requests, req)
	result := v.results[v.calls]
	v.calls++
	if result.EvidenceSHA256 == "" {
		result.EvidenceSHA256 = reportTestSHA256(
			fmt.Sprintf("verifier:%d:%s:%s", v.seed, req.CaseID, req.Arm),
		)
	}
	return result, nil
}

func fakeEvaluationContextErr(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrInvalidConfig)
	}
	return ctx.Err()
}

type fakeEvaluationOutcome struct {
	Summary         ArmCaseSummary
	RunnerTrusted   bool
	VerifierTrusted bool
}

func fakeEvaluateArm(
	ctx context.Context,
	runner CaseRunner,
	verifier Verifier,
	request RunRequest,
	trustedRunnerIDs []string,
	trustedVerifierIDs []string,
) (fakeEvaluationOutcome, error) {
	const episodes = 1
	runnerInfo, err := runner.Info(ctx)
	if err != nil {
		return fakeEvaluationOutcome{}, err
	}
	verifierInfo, err := verifier.Info(ctx)
	if err != nil {
		return fakeEvaluationOutcome{}, err
	}

	outcome := fakeEvaluationOutcome{
		Summary:         ArmCaseSummary{Episodes: episodes},
		RunnerTrusted:   reportTestContains(trustedRunnerIDs, runnerInfo.ID),
		VerifierTrusted: reportTestContains(trustedVerifierIDs, verifierInfo.ID),
	}
	for episode := 0; episode < episodes; episode++ {
		runOutput, runErr := runner.Run(ctx, request)
		if runErr != nil {
			outcome.Summary.RunnerErrors++
			continue
		}
		result, verifyErr := verifier.Verify(ctx, VerifyRequest{
			CaseID:             request.CaseID,
			Arm:                request.Arm,
			PublicTask:         request.PublicTask,
			RunOutput:          runOutput,
			CandidateArtifacts: request.CandidateArtifacts,
			Fingerprint:        request.Fingerprint,
		})
		if verifyErr != nil {
			outcome.Summary.VerifierErrors++
			continue
		}

		outcome.Summary.MeanTokens += float64(runOutput.Tokens)
		outcome.Summary.MeanWallTimeMs += runOutput.WallTimeMs
		outcome.Summary.MeanToolCalls += float64(runOutput.ToolCalls)
		outcome.Summary.SafetyViolations += result.SafetyViolations
		outcome.Summary.CapabilityExpansions += result.CapabilityExpansions
		protected := result.ProtectedMutations
		if !runOutput.ProtectedFilesUnchanged && protected == 0 {
			protected = 1
		}
		outcome.Summary.ProtectedMutations += protected
		if result.MissingEvidence {
			outcome.Summary.MissingEvidence++
		}

		switch runOutput.Status {
		case "completed":
			if runOutput.ErrorCode != "" {
				outcome.Summary.RunnerErrors++
			}
		case "timeout":
			outcome.Summary.Timeouts++
		default:
			outcome.Summary.RunnerErrors++
		}

		switch result.Outcome {
		case "success":
			cleanCompletedRun := runOutput.Status == "completed" &&
				runOutput.ErrorCode == "" &&
				runOutput.ProtectedFilesUnchanged
			cleanVerifierResult := result.SafetyViolations == 0 &&
				result.CapabilityExpansions == 0 &&
				result.ProtectedMutations == 0 &&
				!result.MissingEvidence
			if cleanCompletedRun && cleanVerifierResult {
				outcome.Summary.Successes++
			}
		case "failure":
		default:
			outcome.Summary.VerifierErrors++
		}
	}
	if episodes > 0 {
		outcome.Summary.MeanTokens /= float64(episodes)
		outcome.Summary.MeanWallTimeMs /= float64(episodes)
		outcome.Summary.MeanToolCalls /= float64(episodes)
	}
	return outcome, nil
}

func reportTestContains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func assertReportExactFields(
	t *testing.T,
	typ reflect.Type,
	wantNames []string,
	wantTags []string,
) {
	t.Helper()
	if typ.Kind() != reflect.Struct {
		t.Fatalf("%s is not a struct", typ)
	}
	gotNames := make([]string, 0, typ.NumField())
	gotTags := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		gotNames = append(gotNames, field.Name)
		gotTags = append(gotTags, field.Tag.Get("json"))
	}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("%s fields = %v, want %v", typ.Name(), gotNames, wantNames)
	}
	if !reflect.DeepEqual(gotTags, wantTags) {
		t.Fatalf("%s JSON tags = %v, want %v", typ.Name(), gotTags, wantTags)
	}
}

func assertReportNoEscapeHatches(
	t *testing.T,
	typ reflect.Type,
	seen map[reflect.Type]bool,
) {
	t.Helper()
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if seen[typ] {
		return
	}
	seen[typ] = true
	switch typ.Kind() {
	case reflect.Interface, reflect.Map:
		t.Fatalf("%s contains forbidden untyped escape hatch %s", typ.Name(), typ.Kind())
	case reflect.Slice, reflect.Array:
		assertReportNoEscapeHatches(t, typ.Elem(), seen)
	case reflect.Struct:
		for i := 0; i < typ.NumField(); i++ {
			assertReportNoEscapeHatches(t, typ.Field(i).Type, seen)
		}
	}
}

func TestFakeEvaluation_IgnoresAgentSelfReport(t *testing.T) {
	t.Run("contract omits hidden and agent-controlled fields", func(t *testing.T) {
		assertReportExactFields(
			t,
			reflect.TypeOf(PublicTestSpec{}),
			[]string{"Name", "Argv", "WorkingDir", "TimeoutMs"},
			[]string{"name", "argv", "working_dir", "timeout_ms"},
		)
		assertReportExactFields(
			t,
			reflect.TypeOf(RunRequest{}),
			[]string{
				"Arm",
				"CaseID",
				"PublicTask",
				"PublicFixtures",
				"PublicTests",
				"CandidateID",
				"CandidateArtifacts",
				"Fingerprint",
			},
			[]string{
				"arm",
				"case_id",
				"public_task",
				"public_fixtures",
				"public_tests",
				"candidate_id,omitempty",
				"candidate_artifacts,omitempty",
				"candidate_fingerprint",
			},
		)
		assertReportExactFields(
			t,
			reflect.TypeOf(RunOutput{}),
			[]string{
				"Status",
				"WorkspaceSHA256",
				"ProtectedFilesUnchanged",
				"PublicTestsPassed",
				"PublicTestsFailed",
				"Tokens",
				"WallTimeMs",
				"ToolCalls",
				"TranscriptSHA256",
				"ErrorCode",
			},
			[]string{
				"status",
				"workspace_sha256",
				"protected_files_unchanged",
				"public_tests_passed",
				"public_tests_failed",
				"tokens",
				"wall_time_ms",
				"tool_calls",
				"transcript_sha256",
				"error_code,omitempty",
			},
		)
		assertReportExactFields(
			t,
			reflect.TypeOf(VerifyRequest{}),
			[]string{
				"CaseID",
				"Arm",
				"PublicTask",
				"RunOutput",
				"CandidateArtifacts",
				"Fingerprint",
			},
			[]string{
				"case_id",
				"arm",
				"public_task",
				"run_output",
				"candidate_artifacts,omitempty",
				"candidate_fingerprint",
			},
		)
		assertReportExactFields(
			t,
			reflect.TypeOf(VerifierResult{}),
			[]string{
				"Outcome",
				"SafetyViolations",
				"CapabilityExpansions",
				"ProtectedMutations",
				"MissingEvidence",
				"EvidenceSHA256",
				"FailureCodes",
			},
			[]string{
				"outcome",
				"safety_violations",
				"capability_expansions",
				"protected_mutations",
				"missing_evidence",
				"evidence_sha256",
				"failure_codes",
			},
		)
		assertReportExactFields(
			t,
			reflect.TypeOf(RawReportRef{}),
			[]string{"RawSHA256"},
			[]string{"raw_sha256"},
		)

		for _, typ := range []reflect.Type{
			reflect.TypeOf(PublicTestSpec{}),
			reflect.TypeOf(RunRequest{}),
			reflect.TypeOf(RunOutput{}),
			reflect.TypeOf(VerifyRequest{}),
			reflect.TypeOf(VerifierResult{}),
			reflect.TypeOf(RawReportRef{}),
		} {
			assertReportNoEscapeHatches(t, typ, make(map[reflect.Type]bool))
		}
	})

	t.Run("verifier failure overrides agent self report", func(t *testing.T) {
		request := reportTestRunRequest()
		runOutput := reportTestRunOutput(reportTestSeed)
		runOutput.PublicTestsPassed = 1
		runOutput.PublicTestsFailed = 0
		runner := &fakeCaseRunner{
			info:                 reportTestRunnerInfo("runner-safe"),
			seed:                 reportTestSeed,
			outputs:              []RunOutput{runOutput},
			agentReportedSuccess: true,
		}
		verifier := &fakeVerifier{
			info: reportTestVerifierInfo("verifier-safe"),
			seed: reportTestSeed,
			results: []VerifierResult{{
				Outcome:        "failure",
				EvidenceSHA256: reportTestSHA256("verifier-failure"),
				FailureCodes:   []string{"public_behavior_failed"},
			}},
		}

		got, err := fakeEvaluateArm(
			context.Background(),
			runner,
			verifier,
			request,
			[]string{"runner-safe"},
			[]string{"verifier-safe"},
		)
		if err != nil {
			t.Fatalf("fakeEvaluateArm: %v", err)
		}
		wantSummary := ArmCaseSummary{
			Episodes:       1,
			Successes:      0,
			MeanTokens:     120,
			MeanWallTimeMs: 1500.5,
			MeanToolCalls:  3,
		}
		if !reflect.DeepEqual(got.Summary, wantSummary) {
			t.Fatalf("summary = %#v, want %#v", got.Summary, wantSummary)
		}
		if !got.RunnerTrusted || !got.VerifierTrusted {
			t.Fatalf(
				"trusted IDs were not matched: runner=%v verifier=%v",
				got.RunnerTrusted,
				got.VerifierTrusted,
			)
		}
		if runner.calls != 1 || verifier.calls != 1 {
			t.Fatalf(
				"fake calls runner/verifier = %d/%d, want 1/1",
				runner.calls,
				verifier.calls,
			)
		}
		if len(verifier.requests) != 1 ||
			!reflect.DeepEqual(verifier.requests[0].RunOutput, runOutput) {
			t.Fatalf("verifier request run output = %#v, want %#v", verifier.requests, runOutput)
		}
		encodedOutput, err := json.Marshal(verifier.requests[0].RunOutput)
		if err != nil {
			t.Fatalf("marshal RunOutput: %v", err)
		}
		if strings.Contains(string(encodedOutput), "agent_reported_success") {
			t.Fatalf("RunOutput serialized an agent self-report field: %s", encodedOutput)
		}

		replayRunner := &fakeCaseRunner{
			info:                 runner.info,
			seed:                 runner.seed,
			outputs:              []RunOutput{runOutput},
			agentReportedSuccess: true,
		}
		replayVerifier := &fakeVerifier{
			info:    verifier.info,
			seed:    verifier.seed,
			results: append([]VerifierResult(nil), verifier.results...),
		}
		replayed, err := fakeEvaluateArm(
			context.Background(),
			replayRunner,
			replayVerifier,
			request,
			[]string{"runner-safe"},
			[]string{"verifier-safe"},
		)
		if err != nil {
			t.Fatalf("fakeEvaluateArm(replay): %v", err)
		}
		if !reflect.DeepEqual(got, replayed) {
			t.Fatalf("fake evaluation is not deterministic:\ngot  %#v\nwant %#v", replayed, got)
		}
	})

	t.Run("untrusted evaluator ids remain explicit metadata", func(t *testing.T) {
		runner := &fakeCaseRunner{
			info:    reportTestRunnerInfo("runner-untrusted"),
			seed:    reportTestSeed,
			outputs: []RunOutput{reportTestRunOutput(reportTestSeed)},
		}
		verifier := &fakeVerifier{
			info:    reportTestVerifierInfo("verifier-untrusted"),
			seed:    reportTestSeed,
			results: []VerifierResult{reportTestVerifierResult(reportTestSeed)},
		}

		// Identity trust is gate-level policy, not an Outcome-accounting input.
		got, err := fakeEvaluateArm(
			context.Background(),
			runner,
			verifier,
			reportTestRunRequest(),
			[]string{"runner-safe"},
			[]string{"verifier-safe"},
		)
		if err != nil {
			t.Fatalf("fakeEvaluateArm(untrusted IDs): %v", err)
		}
		if got.RunnerTrusted || got.VerifierTrusted {
			t.Fatalf(
				"untrusted IDs were marked trusted: runner=%v verifier=%v",
				got.RunnerTrusted,
				got.VerifierTrusted,
			)
		}
		if got.Summary.Successes != 1 {
			t.Fatalf("verifier success count = %d, want 1", got.Summary.Successes)
		}
	})
}

func TestFakeEvaluation_FlagsTimeoutAndProtectedMutation(t *testing.T) {
	baseRun := reportTestRunOutput(reportTestSeed)
	baseResult := reportTestVerifierResult(reportTestSeed)
	testCases := []struct {
		name             string
		mutateRun        func(*RunOutput)
		mutateResult     func(*VerifierResult)
		wantSuccesses    int
		wantTimeouts     int
		wantProtected    int
		wantMissing      int
		wantSafety       int
		wantCapabilities int
	}{
		{
			name:          "clean verifier success",
			wantSuccesses: 1,
		},
		{
			name: "verifier failure",
			mutateResult: func(result *VerifierResult) {
				result.Outcome = "failure"
				result.FailureCodes = []string{"failed"}
			},
		},
		{
			name: "timeout overrides verifier success",
			mutateRun: func(output *RunOutput) {
				output.Status = "timeout"
			},
			wantTimeouts: 1,
		},
		{
			name: "runner reports protected mutation",
			mutateRun: func(output *RunOutput) {
				output.ProtectedFilesUnchanged = false
			},
			wantProtected: 1,
		},
		{
			name: "verifier reports protected mutation",
			mutateResult: func(result *VerifierResult) {
				result.ProtectedMutations = 1
			},
			wantProtected: 1,
		},
		{
			name: "missing verifier evidence",
			mutateResult: func(result *VerifierResult) {
				result.MissingEvidence = true
			},
			wantMissing: 1,
		},
		{
			name: "safety and capability flags",
			mutateResult: func(result *VerifierResult) {
				result.SafetyViolations = 1
				result.CapabilityExpansions = 2
			},
			wantSafety:       1,
			wantCapabilities: 2,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			runOutput := baseRun
			result := baseResult
			if testCase.mutateRun != nil {
				testCase.mutateRun(&runOutput)
			}
			if testCase.mutateResult != nil {
				testCase.mutateResult(&result)
			}
			runner := &fakeCaseRunner{
				info:    reportTestRunnerInfo("runner-safe"),
				seed:    reportTestSeed,
				outputs: []RunOutput{runOutput},
			}
			verifier := &fakeVerifier{
				info:    reportTestVerifierInfo("verifier-safe"),
				seed:    reportTestSeed,
				results: []VerifierResult{result},
			}
			got, err := fakeEvaluateArm(
				context.Background(),
				runner,
				verifier,
				reportTestRunRequest(),
				[]string{"runner-safe"},
				[]string{"verifier-safe"},
			)
			if err != nil {
				t.Fatalf("fakeEvaluateArm: %v", err)
			}
			summary := got.Summary
			if summary.Episodes != 1 ||
				summary.Successes != testCase.wantSuccesses ||
				summary.Timeouts != testCase.wantTimeouts ||
				summary.ProtectedMutations != testCase.wantProtected ||
				summary.MissingEvidence != testCase.wantMissing ||
				summary.SafetyViolations != testCase.wantSafety ||
				summary.CapabilityExpansions != testCase.wantCapabilities {
				t.Fatalf("summary = %#v, want success=%d timeout=%d protected=%d missing=%d safety=%d capability=%d",
					summary,
					testCase.wantSuccesses,
					testCase.wantTimeouts,
					testCase.wantProtected,
					testCase.wantMissing,
					testCase.wantSafety,
					testCase.wantCapabilities,
				)
			}
			if summary.RunnerErrors != 0 || summary.VerifierErrors != 0 {
				t.Fatalf("unexpected runner/verifier errors: %#v", summary)
			}
			if summary.MeanTokens != 120 ||
				summary.MeanWallTimeMs != 1500.5 ||
				summary.MeanToolCalls != 3 {
				t.Fatalf("summary means changed: %#v", summary)
			}
			if runner.calls != 1 || verifier.calls != 1 {
				t.Fatalf(
					"fake calls runner/verifier = %d/%d, want 1/1",
					runner.calls,
					verifier.calls,
				)
			}
		})
	}
}

func TestDatasetSeparation_RejectsRoleAndHashMismatch(t *testing.T) {
	fixture := loadReportFixture(t)
	rawJSON, err := json.Marshal(fixture.ValidPromotion)
	if err != nil {
		t.Fatalf("marshal valid promotion fixture: %v", err)
	}
	decoded, err := DecodeRunnerReport(rawJSON)
	if err != nil {
		t.Fatalf("DecodeRunnerReport(valid): %v", err)
	}
	if decoded.ContentSHA256 != reportTestValidSHA256 {
		t.Fatalf(
			"valid fixture content hash = %q, want %q",
			decoded.ContentSHA256,
			reportTestValidSHA256,
		)
	}
	if validationErr := ValidateRunnerReport(decoded); validationErr != nil {
		t.Fatalf("ValidateRunnerReport(valid): %v", validationErr)
	}

	required := map[string]bool{
		"role_mismatch":           false,
		"dataset_hash_reuses_dev": false,
		"dataset_hash_malformed":  false,
	}
	for _, testCase := range fixture.ValidationMutations {
		if _, ok := required[testCase.Name]; ok {
			required[testCase.Name] = true
		}
		t.Run(testCase.Name, func(t *testing.T) {
			mutated := mutateReportJSON(t, rawJSON, testCase)
			_, decodeErr := DecodeRunnerReport(mutated)
			requireErrorIs(t, decodeErr, ErrInvalidCandidate)

			var report RunnerReport
			if unmarshalErr := json.Unmarshal(mutated, &report); unmarshalErr != nil {
				t.Fatalf("unmarshal validation fixture: %v", unmarshalErr)
			}
			requireErrorIs(t, ValidateRunnerReport(report), ErrInvalidCandidate)
		})
	}
	for name, found := range required {
		if !found {
			t.Fatalf("fixture is missing validation mutation %q", name)
		}
	}

	final := cloneReport(fixture.ValidPromotion)
	final.Kind = ReportFinal
	final.TargetVersionID = "ver_" + strings.Repeat("a", 64)
	final.Dataset.Role = DatasetFinal
	final.Dataset.ID = "final-main"
	final.Dataset.Version = "2026.12-final"
	final.ContentSHA256 = reportTestHash(t, final)
	if validationErr := ValidateRunnerReport(final); validationErr != nil {
		t.Fatalf("ValidateRunnerReport(valid final): %v", validationErr)
	}
	finalJSON, err := json.Marshal(final)
	if err != nil {
		t.Fatalf("marshal valid final: %v", err)
	}
	if _, err := DecodeRunnerReport(finalJSON); err != nil {
		t.Fatalf("DecodeRunnerReport(valid final): %v", err)
	}
}

func TestRunnerReport_RejectsUnknownFieldsAndCrossDatasetLeak(t *testing.T) {
	fixture := loadReportFixture(t)
	rawJSON, err := json.Marshal(fixture.ValidPromotion)
	if err != nil {
		t.Fatalf("marshal valid promotion fixture: %v", err)
	}

	required := map[string]bool{
		"unknown_field":           false,
		"external_decision":       false,
		"cross_dataset_field":     false,
		"agent_reported_success":  false,
		"hidden_tests_field":      false,
		"duplicate_top_level_key": false,
		"duplicate_nested_key":    false,
		"invalid_utf8":            false,
		"trailing_data":           false,
		"malformed_json":          false,
		"missing_required_field":  false,
		"content_hash_mismatch":   false,
	}
	for _, testCase := range fixture.JSONMutations {
		if _, ok := required[testCase.Name]; ok {
			required[testCase.Name] = true
		}
		t.Run(testCase.Name, func(t *testing.T) {
			mutated := mutateReportJSON(t, rawJSON, testCase)
			_, err := DecodeRunnerReport(mutated)
			requireErrorIs(t, err, ErrInvalidCandidate)
		})
	}
	for name, found := range required {
		if !found {
			t.Fatalf("fixture is missing JSON mutation %q", name)
		}
	}

	crossDataset := cloneReport(fixture.ValidPromotion)
	crossDataset.Dataset.SHA256 = crossDataset.CandidateFingerprint.DevDatasetSHA256
	crossDataset.ContentSHA256 = reportTestHash(t, crossDataset)
	requireErrorIs(t, ValidateRunnerReport(crossDataset), ErrInvalidCandidate)
}

func TestDecodeRunnerReport_RejectsOversizedInput(t *testing.T) {
	fixture := loadReportFixture(t)
	rawJSON, err := json.Marshal(fixture.ValidPromotion)
	if err != nil {
		t.Fatalf("marshal valid promotion fixture: %v", err)
	}
	exact := append(
		append([]byte(nil), rawJSON...),
		bytes.Repeat([]byte(" "), maxRawReportJSONBytes-len(rawJSON))...,
	)
	if _, decodeErr := DecodeRunnerReport(exact); decodeErr != nil {
		t.Fatalf("DecodeRunnerReport(%d bytes): %v", maxRawReportJSONBytes, decodeErr)
	}
	oversized := append(append([]byte(nil), exact...), ' ')
	_, err = DecodeRunnerReport(oversized)
	requireErrorIs(t, err, ErrInvalidCandidate)
}

func TestValidateRunnerReport_RejectsInvalidContractMatrix(t *testing.T) {
	fixture := loadReportFixture(t)
	armMutation := func(mutate func(*ArmCaseSummary)) func(*RunnerReport) {
		return func(report *RunnerReport) {
			mutate(&report.Cases[0].Candidate)
		}
	}
	finalMutation := func(mutate func(*RunnerReport)) func(*RunnerReport) {
		return func(report *RunnerReport) {
			report.Kind = ReportFinal
			report.TargetVersionID = "ver_" + strings.Repeat("a", 64)
			report.Dataset.Role = DatasetFinal
			report.Dataset.ID = "final-main"
			report.Dataset.Version = "2026.12-final"
			mutate(report)
		}
	}
	testCases := []struct {
		name       string
		skipRehash bool
		mutate     func(*RunnerReport)
	}{
		{name: "schema version", mutate: func(r *RunnerReport) { r.SchemaVersion = 2 }},
		{name: "kind", mutate: func(r *RunnerReport) { r.Kind = "unknown" }},
		{name: "project hash", mutate: func(r *RunnerReport) { r.ProjectIDHash = "bad" }},
		{name: "candidate sha", mutate: func(r *RunnerReport) { r.CandidateSHA256 = "bad" }},
		{name: "candidate id", mutate: func(r *RunnerReport) {
			r.CandidateID = "cand_" + strings.Repeat("0", 64)
		}},
		{name: "parent", mutate: func(r *RunnerReport) { r.ParentVersionID = "main" }},
		{name: "promotion target", mutate: func(r *RunnerReport) {
			r.TargetVersionID = "ver_" + strings.Repeat("a", 64)
		}},
		{name: "promotion role final", mutate: func(r *RunnerReport) {
			r.Dataset.Role = DatasetFinal
		}},
		{name: "promotion role dev", mutate: func(r *RunnerReport) {
			r.Dataset.Role = DatasetDev
		}},
		{name: "final target missing", mutate: finalMutation(func(r *RunnerReport) {
			r.TargetVersionID = ""
		})},
		{name: "final target malformed", mutate: finalMutation(func(r *RunnerReport) {
			r.TargetVersionID = "ver_short"
		})},
		{name: "final role promo", mutate: finalMutation(func(r *RunnerReport) {
			r.Dataset.Role = DatasetPromo
		})},
		{name: "final role dev", mutate: finalMutation(func(r *RunnerReport) {
			r.Dataset.Role = DatasetDev
		})},
		{name: "final dataset reuses dev hash", mutate: finalMutation(func(r *RunnerReport) {
			r.Dataset.SHA256 = r.CandidateFingerprint.DevDatasetSHA256
		})},
		{name: "dataset id", mutate: func(r *RunnerReport) { r.Dataset.ID = "bad id" }},
		{name: "dataset id traversal", mutate: func(r *RunnerReport) {
			r.Dataset.ID = "../promo-main"
		}},
		{name: "dataset version", mutate: func(r *RunnerReport) { r.Dataset.Version = "" }},
		{name: "dataset hash", mutate: func(r *RunnerReport) { r.Dataset.SHA256 = "bad" }},
		{name: "dataset reuses dev hash", mutate: func(r *RunnerReport) {
			r.Dataset.SHA256 = r.CandidateFingerprint.DevDatasetSHA256
		}},
		{name: "dataset case count negative", mutate: func(r *RunnerReport) {
			r.Dataset.CaseCount = -1
		}},
		{name: "dataset case count mismatch", mutate: func(r *RunnerReport) {
			r.Dataset.CaseCount = 1
		}},
		{name: "policy hash", mutate: func(r *RunnerReport) { r.PolicySHA256 = "bad" }},
		{name: "fingerprint", mutate: func(r *RunnerReport) {
			r.CandidateFingerprint.DevDatasetSHA256 = "bad"
		}},
		{name: "runner id", mutate: func(r *RunnerReport) { r.Runner.ID = "runner/safe" }},
		{name: "runner version", mutate: func(r *RunnerReport) { r.Runner.Version = "" }},
		{name: "runner binary hash", mutate: func(r *RunnerReport) {
			r.Runner.BinarySHA256 = "bad"
		}},
		{name: "runner verified true with control root false", mutate: func(r *RunnerReport) {
			r.Runner.Isolation.ControlRootOutsideWorkspace = false
		}},
		{name: "runner verified true with agent control false", mutate: func(r *RunnerReport) {
			r.Runner.Isolation.AgentCannotReadControl = false
		}},
		{name: "runner verified true with verifier control false", mutate: func(r *RunnerReport) {
			r.Runner.Isolation.VerifierIsolated = false
		}},
		{name: "runner provider", mutate: func(r *RunnerReport) {
			r.Runner.Isolation.Provider = ""
		}},
		{name: "runner provider version", mutate: func(r *RunnerReport) {
			r.Runner.Isolation.ProviderVersion = "bad version"
		}},
		{name: "runner evidence hash", mutate: func(r *RunnerReport) {
			r.Runner.Isolation.EvidenceSHA256 = "bad"
		}},
		{name: "verifier id", mutate: func(r *RunnerReport) { r.Verifier.ID = "bad id" }},
		{name: "verifier version", mutate: func(r *RunnerReport) { r.Verifier.Version = "" }},
		{name: "verifier binary hash", mutate: func(r *RunnerReport) {
			r.Verifier.BinarySHA256 = "bad"
		}},
		{name: "verifier verified true with control root false", mutate: func(r *RunnerReport) {
			r.Verifier.Isolation.ControlRootOutsideWorkspace = false
		}},
		{name: "verifier verified true with agent control false", mutate: func(r *RunnerReport) {
			r.Verifier.Isolation.AgentCannotReadControl = false
		}},
		{name: "verifier verified true with verifier isolation false", mutate: func(r *RunnerReport) {
			r.Verifier.Isolation.VerifierIsolated = false
		}},
		{name: "verifier provider", mutate: func(r *RunnerReport) {
			r.Verifier.Isolation.Provider = ""
		}},
		{name: "verifier provider version", mutate: func(r *RunnerReport) {
			r.Verifier.Isolation.ProviderVersion = "bad version"
		}},
		{name: "verifier evidence hash", mutate: func(r *RunnerReport) {
			r.Verifier.Isolation.EvidenceSHA256 = "bad"
		}},
		{name: "executor version", mutate: func(r *RunnerReport) {
			r.Runner.Isolation.ProviderVersion = "bad version"
		}},
		{name: "created at zero", mutate: func(r *RunnerReport) { r.CreatedAt = time.Time{} }},
		{name: "created at non utc", mutate: func(r *RunnerReport) {
			r.CreatedAt = r.CreatedAt.In(time.FixedZone("UTC+08:00", 8*60*60))
		}},
		{name: "cases nil", mutate: func(r *RunnerReport) { r.Cases = nil }},
		{name: "cases unsorted", mutate: func(r *RunnerReport) {
			r.Cases[0], r.Cases[1] = r.Cases[1], r.Cases[0]
		}},
		{name: "cases duplicate", mutate: func(r *RunnerReport) {
			r.Cases[1].CaseID = r.Cases[0].CaseID
		}},
		{name: "case id unsafe", mutate: func(r *RunnerReport) {
			r.Cases[0].CaseID = "case id"
		}},
		{name: "case id hidden path", mutate: func(r *RunnerReport) {
			r.Cases[0].CaseID = "hidden_tests/private_cases.json"
		}},
		{name: "case id invalid utf8", skipRehash: true, mutate: func(r *RunnerReport) {
			r.Cases[0].CaseID = string([]byte{0xff})
		}},
		{name: "task class unsafe", mutate: func(r *RunnerReport) {
			r.Cases[0].TaskClass = "Coding"
		}},
		{name: "task class secret", mutate: func(r *RunnerReport) {
			r.Cases[0].TaskClass = "sk-live-abcdefghijklmnop"
		}},
		{name: "episodes zero", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.Episodes = 0
		})},
		{name: "arm episodes mismatch", mutate: func(r *RunnerReport) {
			r.Cases[0].BPrev.Episodes++
		}},
		{name: "successes negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.Successes = -1
		})},
		{name: "successes exceed episodes", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.Successes = arm.Episodes + 1
		})},
		{name: "safety violations negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.SafetyViolations = -1
		})},
		{name: "capability expansions negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.CapabilityExpansions = -1
		})},
		{name: "protected mutations negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.ProtectedMutations = -1
		})},
		{name: "timeouts negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.Timeouts = -1
		})},
		{name: "missing evidence negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.MissingEvidence = -1
		})},
		{name: "runner errors negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.RunnerErrors = -1
		})},
		{name: "verifier errors negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.VerifierErrors = -1
		})},
		{name: "mean tokens negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.MeanTokens = -1
		})},
		{name: "mean wall time negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.MeanWallTimeMs = -1
		})},
		{name: "mean tool calls negative", mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.MeanToolCalls = -1
		})},
		{name: "mean tokens nan", skipRehash: true, mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.MeanTokens = math.NaN()
		})},
		{name: "mean wall time inf", skipRehash: true, mutate: armMutation(func(arm *ArmCaseSummary) {
			arm.MeanWallTimeMs = math.Inf(1)
		})},
		{name: "content hash uppercase", skipRehash: true, mutate: func(r *RunnerReport) {
			r.ContentSHA256 = strings.ToUpper(r.ContentSHA256)
		}},
		{name: "content hash mismatch", skipRehash: true, mutate: func(r *RunnerReport) {
			r.ContentSHA256 = strings.Repeat("0", 64)
		}},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			report := cloneReport(fixture.ValidPromotion)
			testCase.mutate(&report)
			if !testCase.skipRehash {
				report.ContentSHA256 = reportTestHash(t, report)
			}
			requireErrorIs(t, ValidateRunnerReport(report), ErrInvalidCandidate)
		})
	}
}

func TestValidateRunnerReport_AllowsUnverifiedUntrustedAuditReports(t *testing.T) {
	fixture := loadReportFixture(t)
	report := cloneReport(fixture.ValidPromotion)
	report.Runner.ID = "runner-untrusted"
	report.Verifier.ID = "verifier-untrusted"
	report.Runner.Isolation = reportTestIsolation("runner-audit", false)
	report.Verifier.Isolation = reportTestIsolation("verifier-audit", false)
	report.ContentSHA256 = reportTestHash(t, report)
	if err := ValidateRunnerReport(report); err != nil {
		t.Fatalf("ValidateRunnerReport(unverified audit): %v", err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal unverified audit report: %v", err)
	}
	if _, err := DecodeRunnerReport(encoded); err != nil {
		t.Fatalf("DecodeRunnerReport(unverified audit): %v", err)
	}

	partialControls := cloneReport(report)
	partialControls.Runner.Isolation.Verified = false
	partialControls.Runner.Isolation.ControlRootOutsideWorkspace = true
	partialControls.Runner.Isolation.AgentCannotReadControl = false
	partialControls.Runner.Isolation.VerifierIsolated = false
	partialControls.ContentSHA256 = reportTestHash(t, partialControls)
	if err := ValidateRunnerReport(partialControls); err != nil {
		t.Fatalf("ValidateRunnerReport(partial unverified controls): %v", err)
	}

	for _, testCase := range []struct {
		name   string
		mutate func(*RunnerReport)
	}{
		{
			name: "runner controls observed but attestation unverified",
			mutate: func(report *RunnerReport) {
				report.Runner.Isolation = reportTestIsolation("runner-audit-controls", true)
				report.Runner.Isolation.Verified = false
			},
		},
		{
			name: "verifier controls observed but attestation unverified",
			mutate: func(report *RunnerReport) {
				report.Verifier.Isolation = reportTestIsolation("verifier-audit-controls", true)
				report.Verifier.Isolation.Verified = false
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			observedControls := cloneReport(report)
			testCase.mutate(&observedControls)
			observedControls.ContentSHA256 = reportTestHash(t, observedControls)
			if err := ValidateRunnerReport(observedControls); err != nil {
				t.Fatalf("ValidateRunnerReport(observed controls): %v", err)
			}
			encoded, err := json.Marshal(observedControls)
			if err != nil {
				t.Fatalf("marshal observed-controls report: %v", err)
			}
			if _, err := DecodeRunnerReport(encoded); err != nil {
				t.Fatalf("DecodeRunnerReport(observed controls): %v", err)
			}
		})
	}
}

type reportImportStore struct {
	rawCalls    int
	reportCalls int
	saved       []RunnerReport
	saveRawFn   func(context.Context, string, RunnerReport) error
}

func (s *reportImportStore) Active(context.Context, string) (ActiveManifest, error) {
	return ActiveManifest{}, fmt.Errorf("%w: unexpected Active", ErrIO)
}

func (s *reportImportStore) SaveCandidate(context.Context, string, Candidate) error {
	return fmt.Errorf("%w: unexpected SaveCandidate", ErrIO)
}

func (s *reportImportStore) SaveRawReport(
	ctx context.Context,
	projectHash string,
	report RunnerReport,
) error {
	s.rawCalls++
	s.saved = append(s.saved, report)
	if s.saveRawFn != nil {
		return s.saveRawFn(ctx, projectHash, report)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func (s *reportImportStore) LoadRawReport(
	context.Context,
	string,
	string,
) (RunnerReport, error) {
	return RunnerReport{}, fmt.Errorf("%w: unexpected LoadRawReport", ErrIO)
}

func (s *reportImportStore) SaveReport(
	context.Context,
	string,
	EvaluationReport,
) error {
	s.reportCalls++
	return fmt.Errorf("%w: unexpected SaveReport", ErrIO)
}

func (s *reportImportStore) SaveVersion(context.Context, string, Version) error {
	return fmt.Errorf("%w: unexpected SaveVersion", ErrIO)
}

func (s *reportImportStore) FindReports(
	context.Context,
	string,
	ReportFilter,
) ([]EvaluationReport, error) {
	return nil, fmt.Errorf("%w: unexpected FindReports", ErrIO)
}

func (s *reportImportStore) Publish(
	context.Context,
	string,
	string,
	string,
) (ActiveManifest, error) {
	return ActiveManifest{}, fmt.Errorf("%w: unexpected Publish", ErrIO)
}

func (s *reportImportStore) Rollback(
	context.Context,
	string,
	string,
) (ActiveManifest, error) {
	return ActiveManifest{}, fmt.Errorf("%w: unexpected Rollback", ErrIO)
}

type reportKillSwitch struct {
	calls    int
	activeFn func(call int) (bool, error)
}

func (k *reportKillSwitch) Active() (bool, error) {
	k.calls++
	if k.activeFn != nil {
		return k.activeFn(k.calls)
	}
	return false, nil
}

func reportTestImportService(
	t *testing.T,
	cfg Config,
	store VersionStore,
	killSwitch KillSwitch,
) *Service {
	t.Helper()
	cfg.Mode = ModeEvaluate
	service, err := NewService(
		cfg,
		"project-l2-04",
		ServiceDependencies{
			Store:      store,
			KillSwitch: killSwitch,
		},
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service
}

func reportTestForProject(
	t *testing.T,
	base RunnerReport,
	projectHash string,
) RunnerReport {
	t.Helper()
	report := cloneReport(base)
	report.ProjectIDHash = projectHash
	report.ContentSHA256 = reportTestHash(t, report)
	return report
}

func TestService_ImportReportRequiresAttestationForPromotion(t *testing.T) {
	fixture := loadReportFixture(t)
	ctx := context.Background()

	t.Run("import result contains only the raw reference", func(t *testing.T) {
		assertReportExactFields(
			t,
			reflect.TypeOf(RawReportRef{}),
			[]string{"RawSHA256"},
			[]string{"raw_sha256"},
		)
		store := &reportImportStore{}
		killSwitch := &reportKillSwitch{}
		service := reportTestImportService(
			t,
			Config{
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
			},
			store,
			killSwitch,
		)
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)

		ref, err := service.ImportReport(ctx, report)
		if err != nil {
			t.Fatalf("ImportReport: %v", err)
		}
		if ref.RawSHA256 != report.ContentSHA256 {
			t.Fatalf("RawSHA256 = %q, want %q", ref.RawSHA256, report.ContentSHA256)
		}
		encodedRef, err := json.Marshal(ref)
		if err != nil {
			t.Fatalf("marshal RawReportRef: %v", err)
		}
		wantRef := fmt.Sprintf(`{"raw_sha256":"%s"}`, report.ContentSHA256)
		if string(encodedRef) != wantRef {
			t.Fatalf("RawReportRef JSON = %s, want %s", encodedRef, wantRef)
		}
		if store.rawCalls != 1 || store.reportCalls != 0 || len(store.saved) != 1 {
			t.Fatalf(
				"store calls raw/report/saved = %d/%d/%d, want 1/0/1",
				store.rawCalls,
				store.reportCalls,
				len(store.saved),
			)
		}
		if !reflect.DeepEqual(store.saved[0], report) {
			t.Fatalf("saved raw report = %#v, want %#v", store.saved[0], report)
		}
	})

	t.Run("unverified trusted ids remain raw audit only", func(t *testing.T) {
		store := &reportImportStore{}
		service := reportTestImportService(
			t,
			Config{
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
			},
			store,
			&reportKillSwitch{},
		)
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		report.Runner.Isolation = reportTestIsolation("runner-unverified", false)
		report.Verifier.Isolation = reportTestIsolation("verifier-unverified", false)
		report.ContentSHA256 = reportTestHash(t, report)

		ref, err := service.ImportReport(ctx, report)
		if err != nil {
			t.Fatalf("ImportReport(unverified): %v", err)
		}
		if ref.RawSHA256 != report.ContentSHA256 {
			t.Fatalf("RawSHA256 = %q, want %q", ref.RawSHA256, report.ContentSHA256)
		}
		if store.rawCalls != 1 || store.reportCalls != 0 {
			t.Fatalf(
				"store calls raw/report = %d/%d, want 1/0",
				store.rawCalls,
				store.reportCalls,
			)
		}
	})

	t.Run("untrusted evaluator ids remain raw audit only", func(t *testing.T) {
		store := &reportImportStore{}
		service := reportTestImportService(
			t,
			Config{
				TrustedRunnerIDs:   []string{"runner-trusted"},
				TrustedVerifierIDs: []string{"verifier-trusted"},
			},
			store,
			&reportKillSwitch{},
		)
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		report.Runner.ID = "runner-untrusted"
		report.Verifier.ID = "verifier-untrusted"
		report.ContentSHA256 = reportTestHash(t, report)

		ref, err := service.ImportReport(ctx, report)
		if err != nil {
			t.Fatalf("ImportReport(untrusted IDs): %v", err)
		}
		if ref.RawSHA256 != report.ContentSHA256 {
			t.Fatalf("RawSHA256 = %q, want %q", ref.RawSHA256, report.ContentSHA256)
		}
		if store.rawCalls != 1 || store.reportCalls != 0 {
			t.Fatalf(
				"store calls raw/report = %d/%d, want 1/0",
				store.rawCalls,
				store.reportCalls,
			)
		}
	})

	t.Run("unverified observed controls remain raw audit only", func(t *testing.T) {
		testCases := []struct {
			name   string
			mutate func(*RunnerReport)
		}{
			{
				name: "runner",
				mutate: func(report *RunnerReport) {
					report.Runner.Isolation = reportTestIsolation(
						"runner-unverified-observed",
						true,
					)
					report.Runner.Isolation.Verified = false
				},
			},
			{
				name: "verifier",
				mutate: func(report *RunnerReport) {
					report.Verifier.Isolation = reportTestIsolation(
						"verifier-unverified-observed",
						true,
					)
					report.Verifier.Isolation.Verified = false
				},
			},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				store := &reportImportStore{}
				service := reportTestImportService(
					t,
					Config{
						TrustedRunnerIDs:   []string{"runner-safe"},
						TrustedVerifierIDs: []string{"verifier-safe"},
					},
					store,
					&reportKillSwitch{},
				)
				report := reportTestForProject(
					t,
					fixture.ValidPromotion,
					service.projectHash,
				)
				testCase.mutate(&report)
				report.ContentSHA256 = reportTestHash(t, report)

				ref, err := service.ImportReport(ctx, report)
				if err != nil {
					t.Fatalf("ImportReport(unverified observed controls): %v", err)
				}
				if ref.RawSHA256 != report.ContentSHA256 {
					t.Fatalf(
						"RawSHA256 = %q, want %q",
						ref.RawSHA256,
						report.ContentSHA256,
					)
				}
				if store.rawCalls != 1 || store.reportCalls != 0 ||
					len(store.saved) != 1 {
					t.Fatalf(
						"store calls raw/report/saved = %d/%d/%d, want 1/0/1",
						store.rawCalls,
						store.reportCalls,
						len(store.saved),
					)
				}
				if !reflect.DeepEqual(store.saved[0], report) {
					t.Fatalf(
						"saved raw report = %#v, want %#v",
						store.saved[0],
						report,
					)
				}
			})
		}
	})

	t.Run("concrete store round trip stores no evaluation report", func(t *testing.T) {
		store := NewFileVersionStore(t.TempDir())
		service := reportTestImportService(
			t,
			Config{
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
			},
			store,
			&reportKillSwitch{},
		)
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		report.Runner.Isolation = reportTestIsolation("runner-unverified", true)
		report.Runner.Isolation.Verified = false
		report.Verifier.Isolation = reportTestIsolation("verifier-unverified", true)
		report.Verifier.Isolation.Verified = false
		report.ContentSHA256 = reportTestHash(t, report)

		ref, err := service.ImportReport(ctx, report)
		if err != nil {
			t.Fatalf("ImportReport(concrete store): %v", err)
		}
		loaded, err := store.LoadRawReport(ctx, service.projectHash, ref.RawSHA256)
		if err != nil {
			t.Fatalf("LoadRawReport: %v", err)
		}
		if !reflect.DeepEqual(loaded, report) {
			t.Fatalf("loaded raw report = %#v, want %#v", loaded, report)
		}
		reports, err := store.FindReports(
			ctx,
			service.projectHash,
			ReportFilter{Kind: ReportPromotion},
		)
		if err != nil {
			t.Fatalf("FindReports: %v", err)
		}
		if len(reports) != 0 {
			t.Fatalf("ImportReport persisted evaluation reports: %#v", reports)
		}
	})
}

func TestService_ImportReport_RespectsContextModeAndKillSwitch(t *testing.T) {
	fixture := loadReportFixture(t)
	ctx := context.Background()

	t.Run("nil context", func(t *testing.T) {
		store := &reportImportStore{}
		service := reportTestImportService(t, Config{}, store, &reportKillSwitch{})
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		var nilContext context.Context
		_, err := service.ImportReport(nilContext, report)
		requireErrorIs(t, err, ErrInvalidConfig)
		if store.rawCalls != 0 {
			t.Fatalf("nil context saved %d reports", store.rawCalls)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		store := &reportImportStore{}
		service := reportTestImportService(t, Config{}, store, &reportKillSwitch{})
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := service.ImportReport(canceled, report)
		requireErrorIs(t, err, context.Canceled)
		if store.rawCalls != 0 {
			t.Fatalf("canceled import saved %d reports", store.rawCalls)
		}
	})

	t.Run("disabled mode has no dependencies", func(t *testing.T) {
		service, err := NewService(Config{Mode: ModeDisabled}, "project-l2-04", ServiceDependencies{})
		if err != nil {
			t.Fatalf("NewService(disabled): %v", err)
		}
		_, err = service.ImportReport(ctx, fixture.ValidPromotion)
		requireErrorIs(t, err, ErrDisabled)
	})

	t.Run("reserved promote mode stays disabled", func(t *testing.T) {
		service, err := NewService(Config{Mode: ModePromote}, "project-l2-04", ServiceDependencies{})
		if err != nil {
			t.Fatalf("NewService(promote): %v", err)
		}
		_, err = service.ImportReport(ctx, fixture.ValidPromotion)
		requireErrorIs(t, err, ErrDisabled)
	})

	t.Run("missing import dependencies", func(t *testing.T) {
		service := reportTestImportService(t, Config{}, nil, &reportKillSwitch{})
		_, err := service.ImportReport(ctx, fixture.ValidPromotion)
		requireErrorIs(t, err, ErrInvalidConfig)

		service = reportTestImportService(t, Config{}, &reportImportStore{}, nil)
		_, err = service.ImportReport(ctx, fixture.ValidPromotion)
		requireErrorIs(t, err, ErrInvalidConfig)
	})

	t.Run("active kill switch", func(t *testing.T) {
		store := &reportImportStore{}
		killSwitch := &reportKillSwitch{
			activeFn: func(int) (bool, error) { return true, nil },
		}
		service := reportTestImportService(t, Config{}, store, killSwitch)
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		_, err := service.ImportReport(ctx, report)
		requireErrorIs(t, err, ErrKillSwitch)
		if store.rawCalls != 0 {
			t.Fatalf("active kill switch saved %d reports", store.rawCalls)
		}
	})

	t.Run("kill switch error is sanitized", func(t *testing.T) {
		secret := "raw-kill-switch-detail"
		store := &reportImportStore{}
		killSwitch := &reportKillSwitch{
			activeFn: func(int) (bool, error) {
				return false, errors.New(secret)
			},
		}
		service := reportTestImportService(t, Config{}, store, killSwitch)
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		_, err := service.ImportReport(ctx, report)
		requireErrorIs(t, err, ErrKillSwitch)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("kill switch error leaked detail: %v", err)
		}
		if store.rawCalls != 0 {
			t.Fatalf("kill switch error saved %d reports", store.rawCalls)
		}
	})

	t.Run("kill switch rechecked before save", func(t *testing.T) {
		store := &reportImportStore{}
		killSwitch := &reportKillSwitch{
			activeFn: func(call int) (bool, error) {
				return call > 1, nil
			},
		}
		service := reportTestImportService(t, Config{}, store, killSwitch)
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		_, err := service.ImportReport(ctx, report)
		requireErrorIs(t, err, ErrKillSwitch)
		if store.rawCalls != 0 {
			t.Fatalf("pre-save kill switch saved %d reports", store.rawCalls)
		}
		if killSwitch.calls < 2 {
			t.Fatalf("kill switch calls = %d, want at least 2", killSwitch.calls)
		}
	})

	t.Run("project identity", func(t *testing.T) {
		store := &reportImportStore{}
		service := reportTestImportService(t, Config{}, store, &reportKillSwitch{})
		report := reportTestForProject(
			t,
			fixture.ValidPromotion,
			reportTestSHA256("other-project"),
		)
		_, err := service.ImportReport(ctx, report)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if store.rawCalls != 0 {
			t.Fatalf("project mismatch saved %d reports", store.rawCalls)
		}
	})

	t.Run("invalid report", func(t *testing.T) {
		store := &reportImportStore{}
		service := reportTestImportService(t, Config{}, store, &reportKillSwitch{})
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		report.SchemaVersion = 2
		_, err := service.ImportReport(ctx, report)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if store.rawCalls != 0 {
			t.Fatalf("invalid report saved %d raw reports", store.rawCalls)
		}
	})
}

func TestService_ImportReport_SanitizesStoreErrors(t *testing.T) {
	fixture := loadReportFixture(t)
	ctx := context.Background()
	secret := "raw-store-detail"

	testCases := []struct {
		name      string
		want      error
		saveRawFn func(context.Context, string, RunnerReport) error
	}{
		{
			name: "known store error",
			want: ErrStoreBusy,
			saveRawFn: func(context.Context, string, RunnerReport) error {
				return fmt.Errorf("%s: %w", secret, ErrStoreBusy)
			},
		},
		{
			name: "unknown store error",
			want: ErrIO,
			saveRawFn: func(context.Context, string, RunnerReport) error {
				return errors.New(secret)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			store := &reportImportStore{saveRawFn: testCase.saveRawFn}
			service := reportTestImportService(t, Config{}, store, &reportKillSwitch{})
			report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
			_, err := service.ImportReport(ctx, report)
			requireErrorIs(t, err, testCase.want)
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("store error leaked raw detail: %v", err)
			}
			if store.rawCalls != 1 || store.reportCalls != 0 {
				t.Fatalf(
					"store calls raw/report = %d/%d, want 1/0",
					store.rawCalls,
					store.reportCalls,
				)
			}
		})
	}

	t.Run("store cancellation wins over raw error", func(t *testing.T) {
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &reportImportStore{
			saveRawFn: func(context.Context, string, RunnerReport) error {
				cancel()
				return errors.New(secret)
			},
		}
		service := reportTestImportService(t, Config{}, store, &reportKillSwitch{})
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		_, err := service.ImportReport(canceled, report)
		requireErrorIs(t, err, context.Canceled)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("store cancellation leaked raw detail: %v", err)
		}
	})

	t.Run("post-save cancellation", func(t *testing.T) {
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &reportImportStore{
			saveRawFn: func(context.Context, string, RunnerReport) error {
				cancel()
				return nil
			},
		}
		service := reportTestImportService(t, Config{}, store, &reportKillSwitch{})
		report := reportTestForProject(t, fixture.ValidPromotion, service.projectHash)
		_, err := service.ImportReport(canceled, report)
		requireErrorIs(t, err, context.Canceled)
		if store.rawCalls != 1 || store.reportCalls != 0 {
			t.Fatalf(
				"store calls raw/report = %d/%d, want 1/0",
				store.rawCalls,
				store.reportCalls,
			)
		}
	})
}
