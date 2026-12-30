package evolution

import (
	"context"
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

	"zoomClient/clients"
	"zoomClient/experience"
)

const (
	testProjectID = "project-l2-03"
	testEvidence1 = "exp_00000000000000000000000000000001"
	testEvidence2 = "exp_00000000000000000000000000000002"
)

type fakeVersionStore struct {
	activeCalls     int
	activeFn        func(ctx context.Context, projectHash string, call int) (ActiveManifest, error)
	active          ActiveManifest
	activeErr       error
	saveCalls       int
	saveCandidateFn func(ctx context.Context, projectHash string, candidate Candidate) error
	saveErr         error
	savedCandidate  Candidate
}

func (s *fakeVersionStore) Active(ctx context.Context, projectHash string) (ActiveManifest, error) {
	s.activeCalls++
	if s.activeFn != nil {
		return s.activeFn(ctx, projectHash, s.activeCalls)
	}
	return s.active, s.activeErr
}

func (s *fakeVersionStore) SaveCandidate(ctx context.Context, projectHash string, candidate Candidate) error {
	s.saveCalls++
	s.savedCandidate = candidate
	if s.saveCandidateFn != nil {
		return s.saveCandidateFn(ctx, projectHash, candidate)
	}
	return s.saveErr
}

func (s *fakeVersionStore) SaveRawReport(context.Context, string, RunnerReport) error {
	return fmt.Errorf("%w: unexpected SaveRawReport", ErrIO)
}

func (s *fakeVersionStore) LoadRawReport(context.Context, string, string) (RunnerReport, error) {
	return RunnerReport{}, fmt.Errorf("%w: unexpected LoadRawReport", ErrIO)
}

func (s *fakeVersionStore) SaveReport(context.Context, string, EvaluationReport) error {
	return fmt.Errorf("%w: unexpected SaveReport", ErrIO)
}

func (s *fakeVersionStore) SaveVersion(context.Context, string, Version) error {
	return fmt.Errorf("%w: unexpected SaveVersion", ErrIO)
}

func (s *fakeVersionStore) FindReports(context.Context, string, ReportFilter) ([]EvaluationReport, error) {
	return nil, fmt.Errorf("%w: unexpected FindReports", ErrIO)
}

func (s *fakeVersionStore) Publish(context.Context, string, string, string) (ActiveManifest, error) {
	return ActiveManifest{}, fmt.Errorf("%w: unexpected Publish", ErrIO)
}

func (s *fakeVersionStore) Rollback(context.Context, string, string) (ActiveManifest, error) {
	return ActiveManifest{}, fmt.Errorf("%w: unexpected Rollback", ErrIO)
}

type fakeVersionStoreWithLoader struct {
	*fakeVersionStore
	loadVersionCalls int
	loadVersionFn    func(ctx context.Context, projectHash, versionID string) (Version, error)
	version          Version
	versionErr       error
}

func (s *fakeVersionStoreWithLoader) LoadVersion(
	ctx context.Context,
	projectHash, versionID string,
) (Version, error) {
	s.loadVersionCalls++
	if s.loadVersionFn != nil {
		return s.loadVersionFn(ctx, projectHash, versionID)
	}
	return s.version, s.versionErr
}

type fakeExperienceReader struct {
	mode      experience.Mode
	modeCalls int
	getCalls  int
	onMode    func()
	getFn     func(ctx context.Context, projectID string, ids []string, call int) ([]experience.Record, error)
}

func (r *fakeExperienceReader) Get(
	ctx context.Context,
	projectID string,
	ids []string,
) ([]experience.Record, error) {
	r.getCalls++
	if r.getFn != nil {
		return r.getFn(ctx, projectID, append([]string(nil), ids...), r.getCalls)
	}
	return nil, fmt.Errorf("%w: unexpected Get", experience.ErrInvalidQuery)
}

func (r *fakeExperienceReader) Mode() experience.Mode {
	r.modeCalls++
	if r.onMode != nil {
		r.onMode()
	}
	return r.mode
}

type fakeDevDatasetSource struct {
	calls          int
	lastID         string
	lastVersion    string
	snapshot       DevDatasetSnapshot
	err            error
	loadFn         func(ctx context.Context, id, version string, call int) (DevDatasetSnapshot, error)
	hiddenSentinel string
}

func (s *fakeDevDatasetSource) LoadDevDataset(
	ctx context.Context,
	id, version string,
) (DevDatasetSnapshot, error) {
	s.calls++
	s.lastID = id
	s.lastVersion = version
	if s.loadFn != nil {
		return s.loadFn(ctx, id, version, s.calls)
	}
	return s.snapshot, s.err
}

type fakeBaseAssetSource struct {
	calls    int
	snapshot BaseAssetSnapshot
	err      error
	loadFn   func(ctx context.Context, call int) (BaseAssetSnapshot, error)
}

func (s *fakeBaseAssetSource) LoadBaseAssets(ctx context.Context) (BaseAssetSnapshot, error) {
	s.calls++
	if s.loadFn != nil {
		return s.loadFn(ctx, s.calls)
	}
	return s.snapshot, s.err
}

type fakeServiceClock struct {
	now   time.Time
	calls int
	nowFn func(call int) time.Time
}

func (c *fakeServiceClock) Now() time.Time {
	c.calls++
	if c.nowFn != nil {
		return c.nowFn(c.calls)
	}
	return c.now
}

type fakeKillSwitch struct {
	calls    int
	active   bool
	err      error
	onActive func()
	onCall   func(call int)
}

func (k *fakeKillSwitch) Active() (bool, error) {
	k.calls++
	if k.onActive != nil {
		k.onActive()
	}
	if k.onCall != nil {
		k.onCall(k.calls)
	}
	return k.active, k.err
}

type fakeServiceProposer struct {
	calls       int
	requests    []ProposalRequest
	candidateFn func(ctx context.Context, req ProposalRequest) (Candidate, error)
	err         error
	onPropose   func(ctx context.Context, req ProposalRequest)
}

func (p *fakeServiceProposer) Propose(ctx context.Context, req ProposalRequest) (Candidate, error) {
	p.calls++
	p.requests = append(p.requests, req)
	if p.onPropose != nil {
		p.onPropose(ctx, req)
	}
	if p.candidateFn != nil {
		return p.candidateFn(ctx, req)
	}
	return Candidate{}, p.err
}

type fakeMetadataProposer struct {
	*fakeServiceProposer
	metadata ProposerMetadata
}

func (p *fakeMetadataProposer) ProposerMetadata() ProposerMetadata {
	return p.metadata
}

type serviceFixture struct {
	now         time.Time
	projectHash string
	base        BaseAssetSnapshot
	dev         DevDatasetSnapshot
	evidence    map[string]experience.Record
	clock       *fakeServiceClock
	killSwitch  *fakeKillSwitch
	store       *fakeVersionStore
	reader      *fakeExperienceReader
	baseSource  *fakeBaseAssetSource
	devSource   *fakeDevDatasetSource
}

func newServiceFixture(t *testing.T) *serviceFixture {
	t.Helper()
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	projectHash := experience.HashProjectID(testProjectID)

	baseFingerprint := testBaseFingerprint("service-base")
	baseSnapshot := BaseAssetSnapshot{
		Fingerprint: baseFingerprint,
		Assets: []PublicAssetInfo{
			{
				Kind:   "skill",
				Name:   "zeta-helper",
				SHA256: testSHA256("zeta-helper"),
				Size:   256,
			},
			{
				Kind:   "prompt",
				Name:   "core",
				SHA256: testSHA256("core-prompt"),
				Size:   512,
			},
		},
	}
	devSnapshot := DevDatasetSnapshot{
		Ref: DatasetRef{
			ID:        "dev-main",
			Version:   "2026.12",
			Role:      DatasetDev,
			SHA256:    testSHA256("dev-main-2026.12"),
			CaseCount: 2,
		},
		Cases: []DevCaseView{
			{
				CaseID:          "case-002",
				TaskClass:       "coding",
				PublicTask:      "Fix the public sorting behavior.",
				PublicTestNames: []string{"TestPublicSort"},
				FailureCodes:    []string{"test_failed"},
			},
			{
				CaseID:          "case-001",
				TaskClass:       "coding",
				PublicTask:      "Implement the public parser behavior.",
				PublicTestNames: []string{"TestPublicParser"},
				FailureCodes:    []string{"build_failed"},
			},
		},
	}

	record1 := experience.Record{
		ID:                testEvidence1,
		ProjectIDHash:     projectHash,
		CreatedAt:         now.Add(-time.Hour),
		ExpiresAt:         now.Add(24 * time.Hour),
		TaskClass:         "coding",
		TaskSummary:       "Parser work completed after a verified check.",
		FinalAnswerDigest: "The parser now validates public input safely.",
		Outcome: experience.VerifiedOutcome{
			Status: experience.OutcomeSuccess,
			Source: experience.OutcomeSourceHuman,
		},
		Lesson: &experience.Lesson{
			Kind: experience.LessonAdvice,
			Text: "Apply the verified parser checks.",
		},
	}
	record2 := experience.Record{
		ID:                testEvidence2,
		ProjectIDHash:     projectHash,
		CreatedAt:         now.Add(-2 * time.Hour),
		ExpiresAt:         now.Add(48 * time.Hour),
		TaskClass:         "coding",
		TaskSummary:       "Sorting work failed before the boundary check.",
		FinalAnswerDigest: "The sorting output missed one documented edge.",
		Outcome: experience.VerifiedOutcome{
			Status: experience.OutcomeFailure,
			Source: experience.OutcomeSourceHuman,
		},
		Lesson: &experience.Lesson{
			Kind: experience.LessonCaution,
			Text: "Recheck the documented edge before finishing.",
		},
	}

	f := &serviceFixture{
		now:         now,
		projectHash: projectHash,
		base:        baseSnapshot,
		dev:         devSnapshot,
		evidence: map[string]experience.Record{
			testEvidence1: record1,
			testEvidence2: record2,
		},
		clock:      &fakeServiceClock{now: now},
		killSwitch: &fakeKillSwitch{},
		store:      &fakeVersionStore{activeErr: ErrNotFound},
		reader:     &fakeExperienceReader{mode: experience.ModeEnabled},
		baseSource: &fakeBaseAssetSource{snapshot: baseSnapshot},
		devSource: &fakeDevDatasetSource{
			snapshot:       devSnapshot,
			hiddenSentinel: hiddenProposalSentinels[0],
		},
	}
	f.reader.getFn = func(
		_ context.Context,
		projectID string,
		ids []string,
		_ int,
	) ([]experience.Record, error) {
		if projectID != testProjectID {
			return nil, fmt.Errorf("%w: get project mismatch", experience.ErrScopeRejected)
		}
		records := make([]experience.Record, 0, len(ids))
		for _, id := range ids {
			record, ok := f.evidence[id]
			if !ok {
				return nil, fmt.Errorf("%w: requested record not found", experience.ErrNotFound)
			}
			records = append(records, record)
		}
		return records, nil
	}
	return f
}

func (f *serviceFixture) draft() ProposalDraft {
	return ProposalDraft{
		EvidenceIDs:       []string{testEvidence2, testEvidence1, testEvidence2},
		DevDatasetID:      f.dev.Ref.ID,
		DevDatasetVersion: f.dev.Ref.Version,
	}
}

func (f *serviceFixture) dependencies(proposer Proposer) ServiceDependencies {
	return ServiceDependencies{
		Store:       f.store,
		Experience:  f.reader,
		Proposer:    proposer,
		DevDatasets: f.devSource,
		BaseAssets:  f.baseSource,
		Clock:       f.clock,
		KillSwitch:  f.killSwitch,
	}
}

func (f *serviceFixture) metadataProposer() *fakeMetadataProposer {
	return &fakeMetadataProposer{
		fakeServiceProposer: &fakeServiceProposer{
			candidateFn: func(_ context.Context, req ProposalRequest) (Candidate, error) {
				return testTamperedCandidate(req), nil
			},
		},
		metadata: ProposerMetadata{
			Model:         testProposerModel,
			PromptVersion: testPromptVersion,
		},
	}
}

func (f *serviceFixture) expectedRequest() ProposalRequest {
	return ProposalRequest{
		ProjectIDHash:   f.projectHash,
		ParentVersionID: "base",
		Evidence: []ExperienceExcerpt{
			{
				ID:                testEvidence2,
				Outcome:           string(experience.OutcomeFailure),
				TaskClass:         "coding",
				Summary:           "Sorting work failed before the boundary check.",
				FinalAnswerDigest: "The sorting output missed one documented edge.",
				Caution:           "Recheck the documented edge before finishing.",
			},
			{
				ID:                testEvidence1,
				Outcome:           string(experience.OutcomeSuccess),
				TaskClass:         "coding",
				Summary:           "Parser work completed after a verified check.",
				FinalAnswerDigest: "The parser now validates public input safely.",
			},
		},
		DevCases: []DevCaseView{
			{
				CaseID:          "case-001",
				TaskClass:       "coding",
				PublicTask:      "Implement the public parser behavior.",
				PublicTestNames: []string{"TestPublicParser"},
				FailureCodes:    []string{"build_failed"},
			},
			{
				CaseID:          "case-002",
				TaskClass:       "coding",
				PublicTask:      "Fix the public sorting behavior.",
				PublicTestNames: []string{"TestPublicSort"},
				FailureCodes:    []string{"test_failed"},
			},
		},
		BaseFingerprint: f.base.Fingerprint,
		BaseAssets: []PublicAssetInfo{
			{
				Kind:   "prompt",
				Name:   "core",
				SHA256: testSHA256("core-prompt"),
				Size:   512,
			},
			{
				Kind:   "skill",
				Name:   "zeta-helper",
				SHA256: testSHA256("zeta-helper"),
				Size:   256,
			},
		},
	}
}

func testTamperedCandidate(req ProposalRequest) Candidate {
	createdAt := time.Date(2001, time.January, 2, 3, 4, 5, 0, time.UTC)
	return Candidate{
		SchemaVersion:         candidateSchemaVersion,
		ID:                    "cand_" + testSHA256("tampered-id"),
		ProjectIDHash:         testSHA256("tampered-project"),
		CreatedAt:             createdAt,
		ParentVersionID:       "ver_" + testSHA256("tampered-parent"),
		ProposerModel:         testProposerModel,
		ProposerPromptVersion: testPromptVersion,
		ProposalRequestSHA256: testSHA256("tampered-request"),
		EvidenceIDs:           []string{"exp_ffffffffffffffffffffffffffffffff"},
		Diagnosis:             "Reduce repeated verification mistakes",
		ExpectedEffect:        "Improve deterministic task completion",
		Artifacts: []Artifact{{
			Kind:    ArtifactPromptGuidance,
			Name:    promptGuidanceName,
			Content: testPromptGuidance,
			SHA256:  testSHA256("tampered-artifact"),
			Size:    999,
		}},
		CandidateFingerprint: CandidateFingerprint{
			Base:             testBaseFingerprint("tampered-base"),
			DevDatasetSHA256: testSHA256("tampered-dev"),
		},
		ContentSHA256: testSHA256("tampered-content"),
	}
}

func testFinalizedServiceCandidate(t *testing.T, f *serviceFixture, parent string) Candidate {
	t.Helper()
	return testFinalizedServiceCandidateWithEvidence(
		t,
		f,
		parent,
		[]string{testEvidence1},
	)
}

func testFinalizedServiceCandidateWithEvidence(
	t *testing.T,
	f *serviceFixture,
	parent string,
	evidenceIDs []string,
) Candidate {
	t.Helper()
	raw := Candidate{
		SchemaVersion:         candidateSchemaVersion,
		ProjectIDHash:         f.projectHash,
		CreatedAt:             f.now,
		ParentVersionID:       parent,
		ProposerModel:         testProposerModel,
		ProposerPromptVersion: testPromptVersion,
		ProposalRequestSHA256: testSHA256("service-request"),
		EvidenceIDs:           append([]string(nil), evidenceIDs...),
		Diagnosis:             "Reduce repeated verification mistakes",
		ExpectedEffect:        "Improve deterministic task completion",
		Artifacts: []Artifact{{
			Kind:    ArtifactPromptGuidance,
			Name:    promptGuidanceName,
			Content: testPromptGuidance,
		}},
		CandidateFingerprint: CandidateFingerprint{
			Base:             f.base.Fingerprint,
			DevDatasetSHA256: f.dev.Ref.SHA256,
		},
	}
	candidate, err := FinalizeCandidate(raw)
	if err != nil {
		t.Fatalf("FinalizeCandidate fixture: %v", err)
	}
	if err := ValidateCandidate(candidate); err != nil {
		t.Fatalf("ValidateCandidate fixture: %v", err)
	}
	return candidate
}

func testActiveVersion(
	t *testing.T,
	f *serviceFixture,
	seed string,
) (Version, ActiveManifest) {
	t.Helper()
	promptSHA := testSHA256(testPromptGuidance)
	skillSHA := testSHA256("active-skill:" + seed)
	policySHA := testSHA256("policy:" + seed)
	version := Version{
		SchemaVersion:   versionStoreSchemaVersion,
		ProjectIDHash:   f.projectHash,
		ParentVersionID: "base",
		CandidateID:     candidateIDPrefix + testSHA256("active-candidate:"+seed),
		CandidateSHA256: testSHA256("active-candidate:" + seed),
		Artifacts: []ArtifactRef{
			{
				Kind:   ArtifactPromptGuidance,
				Name:   promptGuidanceName,
				SHA256: promptSHA,
				Size:   len(testPromptGuidance),
			},
			{
				Kind:   ArtifactSkill,
				Name:   "active-skill",
				SHA256: skillSHA,
				Size:   128,
			},
		},
		CandidateFingerprint: CandidateFingerprint{
			Base:             f.base.Fingerprint,
			DevDatasetSHA256: f.dev.Ref.SHA256,
		},
		PromotionReportID: evaluationReportIDPrefix + testSHA256("promotion-report:"+seed),
		PolicySHA256:      policySHA,
		CreatedAt:         f.now,
	}
	var err error
	version.ContentSHA256, err = versionContentSHA(version)
	if err != nil {
		t.Fatalf("versionContentSHA: %v", err)
	}
	version.ID = versionIDPrefix + version.ContentSHA256

	manifest := ActiveManifest{
		SchemaVersion:   versionStoreSchemaVersion,
		ProjectIDHash:   f.projectHash,
		Generation:      1,
		ActiveVersionID: version.ID,
		Dependencies: ActiveDependencies{
			Base:                  f.base.Fingerprint,
			DevDatasetSHA256:      f.dev.Ref.SHA256,
			PromoDatasetSHA256:    testSHA256("promo:" + seed),
			FinalDatasetSHA256:    testSHA256("final:" + seed),
			PolicySHA256:          policySHA,
			PromotionReportSHA256: testSHA256("promotion-report-content:" + seed),
			FinalReportSHA256:     testSHA256("final-report-content:" + seed),
		},
		UpdatedAt: f.now,
	}
	manifest.ContentSHA256, err = activeManifestContentSHA(manifest)
	if err != nil {
		t.Fatalf("activeManifestContentSHA: %v", err)
	}
	return version, manifest
}

func testActiveVersionSummary(version Version) *ActiveVersionSummary {
	return &ActiveVersionSummary{
		VersionID: version.ID,
		Artifacts: []PublicAssetInfo{
			{
				Kind:   "prompt",
				Name:   version.Artifacts[0].Name,
				SHA256: version.Artifacts[0].SHA256,
				Size:   version.Artifacts[0].Size,
			},
			{
				Kind:   "skill",
				Name:   version.Artifacts[1].Name,
				SHA256: version.Artifacts[1].SHA256,
				Size:   version.Artifacts[1].Size,
			},
		},
	}
}

func testServiceSkillContent(name, body string) string {
	return fmt.Sprintf(
		"---\nname: %s\ndescription: Helpful canonical helper\n---\n# Instructions\n%s",
		name,
		body,
	)
}

func testWriteVersionFile(t *testing.T, root string, version Version) string {
	t.Helper()
	if err := validateVersionObject(version); err != nil {
		t.Fatalf("validateVersionObject fixture: %v", err)
	}
	data, err := json.Marshal(version)
	if err != nil {
		t.Fatalf("marshal version fixture: %v", err)
	}
	projectDir := filepath.Join(
		root,
		storeControlledDirectoryName,
		storeProjectsDirectoryName,
		version.ProjectIDHash,
	)
	versionsDir := filepath.Join(projectDir, storeVersionsDirectoryName)
	if err := os.MkdirAll(versionsDir, 0o700); err != nil {
		t.Fatalf("mkdir versions fixture: %v", err)
	}
	path := filepath.Join(versionsDir, version.ID+".json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write version fixture: %v", err)
	}
	return path
}

func testCloneDevSnapshot(snapshot DevDatasetSnapshot) DevDatasetSnapshot {
	cloned := snapshot
	cloned.Cases = append([]DevCaseView(nil), snapshot.Cases...)
	for i := range cloned.Cases {
		cloned.Cases[i].PublicTestNames = append([]string(nil), snapshot.Cases[i].PublicTestNames...)
		cloned.Cases[i].FailureCodes = append([]string(nil), snapshot.Cases[i].FailureCodes...)
	}
	return cloned
}

func testCloneBaseSnapshot(snapshot BaseAssetSnapshot) BaseAssetSnapshot {
	cloned := snapshot
	cloned.Assets = append([]PublicAssetInfo(nil), snapshot.Assets...)
	return cloned
}

func testRunServiceBudgetProposal(
	t *testing.T,
	f *serviceFixture,
	proposer *fakeMetadataProposer,
	accepted bool,
	label string,
) {
	t.Helper()
	service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
	if err != nil {
		t.Fatalf("NewService(%s): %v", label, err)
	}
	_, err = service.Propose(context.Background(), f.draft())
	if accepted {
		if err != nil {
			t.Fatalf("Propose(%s) error = %v, want nil", label, err)
		}
		if proposer.calls != 1 || f.store.saveCalls != 1 {
			t.Fatalf(
				"accepted %s calls proposer/save = %d/%d, want 1/1",
				label,
				proposer.calls,
				f.store.saveCalls,
			)
		}
		return
	}
	if !errors.Is(err, ErrInvalidCandidate) {
		t.Fatalf("Propose(%s) error = %v, want ErrInvalidCandidate", label, err)
	}
	if proposer.calls != 0 || f.store.saveCalls != 0 {
		t.Fatalf(
			"rejected %s reached proposer/save: %d/%d, want 0/0",
			label,
			proposer.calls,
			f.store.saveCalls,
		)
	}
}

func testServiceRequestAtCompactJSONSize(
	t *testing.T,
	f *serviceFixture,
	wantBytes int,
) ProposalRequest {
	t.Helper()
	request := testProposalRequestWithCompactJSONSize(t, f.expectedRequest(), wantBytes)
	snapshot := testCloneDevSnapshot(f.dev)
	snapshot.Ref.CaseCount = len(request.DevCases)
	snapshot.Cases = request.DevCases
	f.devSource.snapshot = snapshot
	return request
}

func mustMarshalJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}
	return encoded
}

func TestService_DisabledModeIsNoOp(t *testing.T) {
	f := newServiceFixture(t)
	proposer := &fakeMetadataProposer{
		fakeServiceProposer: &fakeServiceProposer{candidateFn: func(context.Context, ProposalRequest) (Candidate, error) {
			t.Fatal("disabled service invoked Proposer")
			return Candidate{}, nil
		}},
		metadata: ProposerMetadata{Model: testProposerModel, PromptVersion: testPromptVersion},
	}
	service, err := NewService(Config{Mode: ModeDisabled}, testProjectID, f.dependencies(proposer))
	if err != nil {
		t.Fatalf("NewService(disabled): %v", err)
	}
	candidate, err := service.Propose(context.Background(), f.draft())
	if !errors.Is(err, ErrDisabled) {
		t.Fatalf("Propose error = %v, want ErrDisabled", err)
	}
	if !reflect.DeepEqual(candidate, Candidate{}) {
		t.Fatalf("Propose candidate = %#v, want zero", candidate)
	}
	if f.store.activeCalls != 0 || f.store.saveCalls != 0 {
		t.Fatalf("disabled service touched store: active=%d save=%d", f.store.activeCalls, f.store.saveCalls)
	}
	if proposer.calls != 0 {
		t.Fatalf("disabled service Proposer calls = %d, want 0", proposer.calls)
	}
	if f.reader.getCalls != 0 || f.reader.modeCalls != 0 {
		t.Fatalf("disabled service touched experience: get=%d mode=%d", f.reader.getCalls, f.reader.modeCalls)
	}
	if f.baseSource.calls != 0 || f.devSource.calls != 0 {
		t.Fatalf("disabled service touched sources: base=%d dev=%d", f.baseSource.calls, f.devSource.calls)
	}
	if f.clock.calls != 0 || f.killSwitch.calls != 0 {
		t.Fatalf("disabled service touched guards: clock=%d kill=%d", f.clock.calls, f.killSwitch.calls)
	}
}

func TestService_ExperienceOffDoesNotReadStoreOrInvokeProposer(t *testing.T) {
	f := newServiceFixture(t)
	f.reader.mode = experience.ModeOff
	f.store.activeFn = func(context.Context, string, int) (ActiveManifest, error) {
		t.Fatal("experience mode off read L2 storage")
		return ActiveManifest{}, ErrIO
	}
	proposer := &fakeServiceProposer{onPropose: func(context.Context, ProposalRequest) {
		t.Fatal("experience mode off invoked Proposer")
	}}
	service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
	if err != nil {
		t.Fatalf("NewService(evaluate): %v", err)
	}
	_, err = service.Propose(context.Background(), f.draft())
	if !errors.Is(err, ErrDisabled) {
		t.Fatalf("Propose error = %v, want ErrDisabled", err)
	}
	if f.store.activeCalls != 0 || proposer.calls != 0 {
		t.Fatalf("experience off touched dependencies: store=%d proposer=%d", f.store.activeCalls, proposer.calls)
	}
	if f.baseSource.calls != 0 || f.devSource.calls != 0 || f.reader.getCalls != 0 {
		t.Fatalf("experience off read sources: base=%d dev=%d evidence=%d", f.baseSource.calls, f.devSource.calls, f.reader.getCalls)
	}
	if f.clock.calls != 0 || f.killSwitch.calls != 0 {
		t.Fatalf("experience off touched guards: clock=%d kill=%d", f.clock.calls, f.killSwitch.calls)
	}
}

func TestService_ProposeRebuildsStrictRequestAndHashesIt(t *testing.T) {
	f := newServiceFixture(t)
	baseProposer := &fakeServiceProposer{candidateFn: func(_ context.Context, req ProposalRequest) (Candidate, error) {
		return testTamperedCandidate(req), nil
	}}
	proposer := &fakeMetadataProposer{
		fakeServiceProposer: baseProposer,
		metadata:            ProposerMetadata{Model: testProposerModel, PromptVersion: testPromptVersion},
	}
	service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
	if err != nil {
		t.Fatalf("NewService(evaluate): %v", err)
	}

	candidate, err := service.Propose(context.Background(), f.draft())
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if len(baseProposer.requests) != 1 {
		t.Fatalf("Proposer calls = %d, want 1", len(baseProposer.requests))
	}
	gotRequest := baseProposer.requests[0]
	wantRequest := f.expectedRequest()
	if !reflect.DeepEqual(gotRequest, wantRequest) {
		t.Fatalf("ProposalRequest = %#v, want %#v", gotRequest, wantRequest)
	}
	requestJSON, err := json.Marshal(wantRequest)
	if err != nil {
		t.Fatalf("marshal expected request: %v", err)
	}
	wantRequestSHA := testSHA256(string(requestJSON))
	if candidate.ProposalRequestSHA256 != wantRequestSHA {
		t.Fatalf("ProposalRequestSHA256 = %s, want %s", candidate.ProposalRequestSHA256, wantRequestSHA)
	}
	if strings.Contains(string(requestJSON), f.devSource.hiddenSentinel) {
		t.Fatalf("built request contains hidden dataset sentinel")
	}
	if candidate.ProjectIDHash != f.projectHash {
		t.Fatalf("candidate project hash = %s, want %s", candidate.ProjectIDHash, f.projectHash)
	}
	if candidate.ParentVersionID != "base" {
		t.Fatalf("candidate parent = %q, want base", candidate.ParentVersionID)
	}
	if !candidate.CreatedAt.Equal(f.now) {
		t.Fatalf("candidate created_at = %s, want %s", candidate.CreatedAt, f.now)
	}
	if candidate.ProposerModel != testProposerModel || candidate.ProposerPromptVersion != testPromptVersion {
		t.Fatalf("proposer metadata = (%q, %q), want (%q, %q)",
			candidate.ProposerModel, candidate.ProposerPromptVersion, testProposerModel, testPromptVersion)
	}
	if !reflect.DeepEqual(candidate.EvidenceIDs, []string{testEvidence2, testEvidence1}) {
		t.Fatalf("candidate evidence order = %v, want request order", candidate.EvidenceIDs)
	}
	wantFingerprint := CandidateFingerprint{
		Base:             f.base.Fingerprint,
		DevDatasetSHA256: f.dev.Ref.SHA256,
	}
	if candidate.CandidateFingerprint != wantFingerprint {
		t.Fatalf("candidate fingerprint = %#v, want %#v", candidate.CandidateFingerprint, wantFingerprint)
	}
	if candidate.ID != "cand_"+candidate.ContentSHA256 {
		t.Fatalf("candidate ID = %q, want cand_ + content hash", candidate.ID)
	}
	if len(candidate.Artifacts) != 1 {
		t.Fatalf("candidate artifact count = %d, want 1", len(candidate.Artifacts))
	}
	if got := candidate.Artifacts[0]; got.Content != testPromptGuidance ||
		got.SHA256 != testSHA256(testPromptGuidance) || got.Size != len(testPromptGuidance) {
		t.Fatalf("candidate artifact = %#v, want recomputed hash and size", got)
	}
	if err := ValidateCandidate(candidate); err != nil {
		t.Fatalf("ValidateCandidate(result): %v", err)
	}
	if f.store.saveCalls != 1 {
		t.Fatalf("SaveCandidate calls = %d, want 1", f.store.saveCalls)
	}
	if !reflect.DeepEqual(f.store.savedCandidate, candidate) {
		t.Fatalf("saved candidate does not equal returned candidate")
	}
	if f.store.activeCalls != 2 {
		t.Fatalf("Active calls = %d, want initial load plus pre-save recheck", f.store.activeCalls)
	}
	if f.reader.getCalls != 2 {
		t.Fatalf("experience.Get calls = %d, want initial load plus pre-save recheck", f.reader.getCalls)
	}
	if f.baseSource.calls != 2 || f.devSource.calls != 2 {
		t.Fatalf(
			"source calls = base:%d dev:%d, want initial load plus pre-save recheck",
			f.baseSource.calls,
			f.devSource.calls,
		)
	}
	if f.devSource.lastID != f.dev.Ref.ID || f.devSource.lastVersion != f.dev.Ref.Version {
		t.Fatalf("dev source lookup = (%q, %q), want (%q, %q)",
			f.devSource.lastID, f.devSource.lastVersion, f.dev.Ref.ID, f.dev.Ref.Version)
	}
	if f.clock.calls != 2 {
		t.Fatalf("clock calls = %d, want initial timestamp plus pre-save evidence check", f.clock.calls)
	}
}

func TestService_ProposerReceivesIsolatedRequestCopy(t *testing.T) {
	f := newServiceFixture(t)
	proposer := f.metadataProposer()
	proposer.onPropose = func(_ context.Context, req ProposalRequest) {
		if len(req.Evidence) == 0 || len(req.DevCases) == 0 || len(req.BaseAssets) == 0 {
			t.Fatal("Proposer received incomplete request")
		}
		req.Evidence[0].Summary = "mutated by untrusted Proposer"
		req.DevCases[0].CaseID = "mutated-case"
		req.DevCases[0].PublicTestNames[0] = "MutatedTest"
		req.BaseAssets[0].Name = "mutated-asset"
	}
	service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	candidate, err := service.Propose(context.Background(), f.draft())
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if len(proposer.requests) != 1 || proposer.requests[0].Evidence[0].Summary != "mutated by untrusted Proposer" {
		t.Fatal("Proposer mutation fixture did not execute")
	}
	want := f.expectedRequest()
	if candidate.ProposalRequestSHA256 != testSHA256(string(mustMarshalJSON(t, want))) {
		t.Fatalf("ProposalRequestSHA256 changed after Proposer mutated its request copy")
	}
	if candidate.CandidateFingerprint.Base != f.base.Fingerprint ||
		candidate.CandidateFingerprint.DevDatasetSHA256 != f.dev.Ref.SHA256 {
		t.Fatalf("candidate fingerprint was affected by Proposer mutation: %#v", candidate.CandidateFingerprint)
	}
	if !reflect.DeepEqual(candidate.EvidenceIDs, []string{testEvidence2, testEvidence1}) {
		t.Fatalf("candidate evidence IDs = %v, want request order", candidate.EvidenceIDs)
	}
	if f.store.saveCalls != 1 {
		t.Fatalf("SaveCandidate calls = %d, want 1", f.store.saveCalls)
	}
}

func TestService_RejectsMalformedProposalDrafts(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(*ProposalDraft)
		sensitive bool
	}{
		{
			name: "missing evidence",
			mutate: func(draft *ProposalDraft) {
				draft.EvidenceIDs = nil
			},
		},
		{
			name: "invalid evidence id",
			mutate: func(draft *ProposalDraft) {
				draft.EvidenceIDs = []string{"../private/evidence"}
			},
		},
		{
			name: "control path dev dataset id",
			mutate: func(draft *ProposalDraft) {
				draft.DevDatasetID = "D_promo/private"
			},
		},
		{
			name: "control path dev dataset version",
			mutate: func(draft *ProposalDraft) {
				draft.DevDatasetVersion = "../../dev-v1"
			},
		},
		{
			name: "secret in dev dataset id",
			mutate: func(draft *ProposalDraft) {
				draft.DevDatasetID = hiddenProposalSentinels[8]
			},
			sensitive: true,
		},
		{
			name: "secret in dev dataset version",
			mutate: func(draft *ProposalDraft) {
				draft.DevDatasetVersion = hiddenProposalSentinels[8]
			},
			sensitive: true,
		},
		{
			name: "empty dev dataset reference",
			mutate: func(draft *ProposalDraft) {
				draft.DevDatasetID = ""
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceFixture(t)
			draft := f.draft()
			tc.mutate(&draft)
			proposer := f.metadataProposer()
			service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.Propose(context.Background(), draft)
			if !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("Propose error = %v, want ErrInvalidCandidate", err)
			}
			if tc.sensitive && !errors.Is(err, ErrSensitiveData) {
				t.Fatalf("Propose error = %v, want ErrSensitiveData", err)
			}
			if proposer.calls != 0 || f.store.activeCalls != 0 || f.store.saveCalls != 0 ||
				f.baseSource.calls != 0 || f.devSource.calls != 0 || f.reader.getCalls != 0 {
				t.Fatalf("malformed draft touched dependencies: proposer=%d active=%d save=%d base=%d dev=%d get=%d",
					proposer.calls, f.store.activeCalls, f.store.saveCalls,
					f.baseSource.calls, f.devSource.calls, f.reader.getCalls)
			}
		})
	}
}

func TestService_RejectsMalformedDevDatasetSnapshots(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(*DevDatasetSnapshot)
		sensitive bool
	}{
		{
			name: "promo role",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Ref.Role = DatasetPromo
			},
		},
		{
			name: "reference id mismatch",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Ref.ID = "other-dev"
			},
		},
		{
			name: "reference version mismatch",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Ref.Version = "2026.13"
			},
		},
		{
			name: "uppercase reference hash",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Ref.SHA256 = strings.ToUpper(snapshot.Ref.SHA256)
			},
		},
		{
			name: "zero case count",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Ref.CaseCount = 0
			},
		},
		{
			name: "case count mismatch",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Ref.CaseCount = 1
			},
		},
		{
			name: "duplicate case",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[1].CaseID = snapshot.Cases[0].CaseID
			},
		},
		{
			name: "control path case id",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].CaseID = "hidden_tests/private-cases.json"
			},
		},
		{
			name: "invalid task class",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].TaskClass = "Coding"
			},
		},
		{
			name: "secret in case id",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].CaseID = hiddenProposalSentinels[8]
			},
			sensitive: true,
		},
		{
			name: "secret in task class",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].TaskClass = "sk-live-abcdefghijklmnop"
			},
			sensitive: true,
		},
		{
			name: "empty public task",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTask = " \n\t "
			},
		},
		{
			name: "oversized public task",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTask = strings.Repeat("a", maxPublicTaskBytes+1)
			},
		},
		{
			name: "control character in public task",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTask = "public\x00task"
			},
		},
		{
			name: "secret in public task",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTask = hiddenProposalSentinels[8]
			},
			sensitive: true,
		},
		{
			name: "hidden sentinel in public task",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTask = hiddenProposalSentinels[2]
			},
			sensitive: true,
		},
		{
			name: "boundary in public task",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTask = "prefix <experience-context suffix"
			},
		},
		{
			name: "empty public test name",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTestNames = []string{""}
			},
		},
		{
			name: "duplicate public test name",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTestNames = []string{"TestPublicSort", "TestPublicSort"}
			},
		},
		{
			name: "control character in public test name",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].PublicTestNames = []string{"TestPublic\nSort"}
			},
		},
		{
			name: "secret in failure code",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].FailureCodes = []string{hiddenProposalSentinels[8]}
			},
			sensitive: true,
		},
		{
			name: "boundary in failure code",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].FailureCodes = []string{"</evolution-guidance>"}
			},
		},
		{
			name: "duplicate failure code",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].FailureCodes = []string{"test_failed", "test_failed"}
			},
		},
		{
			name: "control character in failure code",
			mutate: func(snapshot *DevDatasetSnapshot) {
				snapshot.Cases[0].FailureCodes = []string{"test\x00failed"}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceFixture(t)
			snapshot := testCloneDevSnapshot(f.dev)
			tc.mutate(&snapshot)
			f.devSource.snapshot = snapshot
			proposer := f.metadataProposer()
			service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.Propose(context.Background(), f.draft())
			if !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("Propose error = %v, want ErrInvalidCandidate", err)
			}
			if tc.sensitive && !errors.Is(err, ErrSensitiveData) {
				t.Fatalf("Propose error = %v, want ErrSensitiveData", err)
			}
			if proposer.calls != 0 || f.store.saveCalls != 0 {
				t.Fatalf("malformed dev snapshot reached proposer/save: %d/%d", proposer.calls, f.store.saveCalls)
			}
		})
	}
}

func TestService_RejectsMalformedEvidence(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(*experience.Record)
		sensitive bool
	}{
		{
			name: "invalid outcome source",
			mutate: func(record *experience.Record) {
				record.Outcome.Source = experience.OutcomeSource("agent")
			},
		},
		{
			name: "secret in task class",
			mutate: func(record *experience.Record) {
				record.TaskClass = "sk-live-abcdefghijklmnop"
			},
			sensitive: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceFixture(t)
			baseGet := f.reader.getFn
			f.reader.getFn = func(
				ctx context.Context,
				projectID string,
				ids []string,
				call int,
			) ([]experience.Record, error) {
				records, err := baseGet(ctx, projectID, ids, call)
				if err == nil {
					tc.mutate(&records[0])
				}
				return records, err
			}
			proposer := f.metadataProposer()
			service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.Propose(context.Background(), f.draft())
			if !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("Propose error = %v, want ErrInvalidCandidate", err)
			}
			if tc.sensitive && !errors.Is(err, ErrSensitiveData) {
				t.Fatalf("Propose error = %v, want ErrSensitiveData", err)
			}
			if proposer.calls != 0 || f.store.saveCalls != 0 {
				t.Fatalf("malformed evidence reached proposer/save: %d/%d",
					proposer.calls, f.store.saveCalls)
			}
		})
	}
}

func TestService_RejectsHiddenSentinelsAcrossPublicTextProjections(t *testing.T) {
	projections := []struct {
		name   string
		mutate func(*serviceFixture, string)
	}{
		{
			name: "PublicTask",
			mutate: func(f *serviceFixture, value string) {
				f.devSource.snapshot.Cases[0].PublicTask = value
			},
		},
		{
			name: "Summary",
			mutate: func(f *serviceFixture, value string) {
				record := f.evidence[testEvidence2]
				record.TaskSummary = value
				f.evidence[testEvidence2] = record
			},
		},
		{
			name: "FinalAnswerDigest",
			mutate: func(f *serviceFixture, value string) {
				record := f.evidence[testEvidence2]
				record.FinalAnswerDigest = value
				f.evidence[testEvidence2] = record
			},
		},
		{
			name: "Caution",
			mutate: func(f *serviceFixture, value string) {
				record := f.evidence[testEvidence2]
				record.Lesson = &experience.Lesson{
					Kind: experience.LessonCaution,
					Text: value,
				}
				f.evidence[testEvidence2] = record
			},
		},
		{
			name: "PublicTestNames",
			mutate: func(f *serviceFixture, value string) {
				f.devSource.snapshot.Cases[0].PublicTestNames = []string{value}
			},
		},
		{
			name: "FailureCodes",
			mutate: func(f *serviceFixture, value string) {
				f.devSource.snapshot.Cases[0].FailureCodes = []string{value}
			},
		},
	}

	values := append([]string(nil), hiddenProposalSentinels...)
	values = append(values, normalizedHiddenProposalSentinels...)
	values = append(
		values,
		strings.ToUpper(hiddenProposalSentinels[3]),
		`D_final\private\hidden-verifier.py`,
		"Ｒ\u200beasoningContent",
	)
	var failures []string
	for _, sentinel := range values {
		for _, projection := range projections {
			f := newServiceFixture(t)
			projection.mutate(f, sentinel)
			proposer := f.metadataProposer()
			service, err := NewService(
				Config{Mode: ModeEvaluate},
				testProjectID,
				f.dependencies(proposer),
			)
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.Propose(context.Background(), f.draft())
			if !errors.Is(err, ErrInvalidCandidate) ||
				!errors.Is(err, ErrSensitiveData) ||
				proposer.calls != 0 ||
				f.store.saveCalls != 0 {
				failures = append(failures, fmt.Sprintf(
					"%s=%q(error=%v, proposer_calls=%d, save_calls=%d)",
					projection.name,
					sentinel,
					err,
					proposer.calls,
					f.store.saveCalls,
				))
			}
		}
	}
	if len(failures) != 0 {
		t.Fatalf(
			"hidden sentinels crossed Service request validation: %s",
			testSummarizeFailures(failures),
		)
	}
}

func TestService_RejectsMalformedBaseAssetSnapshots(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(*BaseAssetSnapshot)
		sensitive bool
	}{
		{
			name: "invalid base fingerprint",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Fingerprint.BasePromptSHA256 = "bad"
			},
		},
		{
			name: "invalid asset kind",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Kind = "tool_schema"
			},
		},
		{
			name: "empty asset name",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Name = ""
			},
		},
		{
			name: "control path asset name",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Name = `C:\control\assets.json`
			},
		},
		{
			name: "hidden sentinel asset name",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Name = hiddenProposalSentinels[0]
			},
		},
		{
			name: "secret asset name",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Name = hiddenProposalSentinels[8]
			},
			sensitive: true,
		},
		{
			name: "boundary asset name",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Name = "<evolution-guidance"
			},
		},
		{
			name: "control character asset name",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Name = "bad\x00name"
			},
		},
		{
			name: "uppercase asset hash",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].SHA256 = strings.ToUpper(snapshot.Assets[0].SHA256)
			},
		},
		{
			name: "zero asset size",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Size = 0
			},
		},
		{
			name: "negative asset size",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets[0].Size = -1
			},
		},
		{
			name: "duplicate asset",
			mutate: func(snapshot *BaseAssetSnapshot) {
				snapshot.Assets = append(snapshot.Assets, snapshot.Assets[0])
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceFixture(t)
			snapshot := testCloneBaseSnapshot(f.base)
			tc.mutate(&snapshot)
			f.baseSource.snapshot = snapshot
			proposer := f.metadataProposer()
			service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.Propose(context.Background(), f.draft())
			if !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("Propose error = %v, want ErrInvalidCandidate", err)
			}
			if tc.sensitive && !errors.Is(err, ErrSensitiveData) {
				t.Fatalf("Propose error = %v, want ErrSensitiveData", err)
			}
			if proposer.calls != 0 || f.store.activeCalls != 0 || f.store.saveCalls != 0 {
				t.Fatalf("malformed base snapshot reached dependencies: proposer=%d active=%d save=%d",
					proposer.calls, f.store.activeCalls, f.store.saveCalls)
			}
		})
	}
}

func TestService_EnforcesProposalRequestBudgets(t *testing.T) {
	t.Run("dev case count", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			count    int
			accepted bool
		}{
			{name: "at cap", count: testDevCaseBudget, accepted: true},
			{name: "above cap", count: testDevCaseBudget + 1, accepted: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newServiceFixture(t)
				snapshot := testCloneDevSnapshot(f.dev)
				snapshot.Ref.CaseCount = tc.count
				snapshot.Cases = testDevCasesForBudget(tc.count)
				f.devSource.snapshot = snapshot
				proposer := f.metadataProposer()
				testRunServiceBudgetProposal(
					t,
					f,
					proposer,
					tc.accepted,
					fmt.Sprintf("%d dev cases", tc.count),
				)
			})
		}
	})

	t.Run("case list values", func(t *testing.T) {
		fields := []struct {
			name   string
			mutate func(*DevCaseView, []string)
		}{
			{
				name: "PublicTestNames",
				mutate: func(view *DevCaseView, values []string) {
					view.PublicTestNames = values
				},
			},
			{
				name: "FailureCodes",
				mutate: func(view *DevCaseView, values []string) {
					view.FailureCodes = values
				},
			},
		}
		for _, field := range fields {
			for _, tc := range []struct {
				name     string
				count    int
				accepted bool
			}{
				{name: "at cap", count: testCaseListBudget, accepted: true},
				{name: "above cap", count: testCaseListBudget + 1, accepted: false},
			} {
				t.Run(field.name+"/"+tc.name, func(t *testing.T) {
					f := newServiceFixture(t)
					snapshot := testCloneDevSnapshot(f.dev)
					field.mutate(
						&snapshot.Cases[0],
						testListValuesForBudget("list-value", tc.count),
					)
					f.devSource.snapshot = snapshot
					proposer := f.metadataProposer()
					testRunServiceBudgetProposal(
						t,
						f,
						proposer,
						tc.accepted,
						fmt.Sprintf("%s/%d values", field.name, tc.count),
					)
				})
			}
		}
	})

	t.Run("public assets", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			count    int
			accepted bool
		}{
			{name: "at cap", count: testPublicAssetBudget, accepted: true},
			{name: "above cap", count: testPublicAssetBudget + 1, accepted: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newServiceFixture(t)
				f.baseSource.snapshot = BaseAssetSnapshot{
					Fingerprint: f.base.Fingerprint,
					Assets:      testPublicAssetsForBudget("fixture", tc.count),
				}
				proposer := f.metadataProposer()
				testRunServiceBudgetProposal(
					t,
					f,
					proposer,
					tc.accepted,
					fmt.Sprintf("%d public assets", tc.count),
				)
			})
		}
	})

	t.Run("compact JSON bytes", func(t *testing.T) {
		t.Run("at cap", func(t *testing.T) {
			f := newServiceFixture(t)
			wantRequest := testServiceRequestAtCompactJSONSize(
				t,
				f,
				testProposalJSONBudget,
			)
			proposer := f.metadataProposer()
			testRunServiceBudgetProposal(t, f, proposer, true, "8 MiB request")
			if len(proposer.requests) != 1 {
				t.Fatalf("Proposer requests = %d, want 1", len(proposer.requests))
			}
			encoded := mustMarshalJSON(t, proposer.requests[0])
			if len(encoded) != testProposalJSONBudget {
				t.Fatalf(
					"rebuilt Service request bytes = %d, want %d",
					len(encoded),
					testProposalJSONBudget,
				)
			}
			if !reflect.DeepEqual(proposer.requests[0], wantRequest) {
				t.Fatal("rebuilt Service request differs from 8 MiB fixture")
			}
		})

		t.Run("above cap", func(t *testing.T) {
			f := newServiceFixture(t)
			request := testServiceRequestAtCompactJSONSize(
				t,
				f,
				testProposalJSONBudget,
			)
			last := len(request.DevCases) - 1
			request.DevCases[last].PublicTask += "a"
			snapshot := f.devSource.snapshot
			snapshot.Cases = request.DevCases
			f.devSource.snapshot = snapshot
			encoded := mustMarshalJSON(t, request)
			if len(encoded) != testProposalJSONBudget+1 {
				t.Fatalf(
					"oversized Service request bytes = %d, want %d",
					len(encoded),
					testProposalJSONBudget+1,
				)
			}
			testRunServiceBudgetProposal(
				t,
				f,
				f.metadataProposer(),
				false,
				"8 MiB + 1 request",
			)
		})
	})
}

func TestValidateCandidate_RequiresActiveSameProjectEvidence(t *testing.T) {
	candidate := func() Candidate {
		f := newServiceFixture(t)
		return testFinalizedServiceCandidate(t, f, "base")
	}()

	t.Run("same project active evidence", func(t *testing.T) {
		f := newServiceFixture(t)
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(&fakeServiceProposer{}))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		if err := service.ValidateCandidate(context.Background(), candidate); err != nil {
			t.Fatalf("Service.ValidateCandidate: %v", err)
		}
	})

	t.Run("other project evidence", func(t *testing.T) {
		f := newServiceFixture(t)
		f.reader.getFn = func(context.Context, string, []string, int) ([]experience.Record, error) {
			record := f.evidence[testEvidence1]
			record.ProjectIDHash = testSHA256("other-project")
			return []experience.Record{record}, nil
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(&fakeServiceProposer{}))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		err = service.ValidateCandidate(context.Background(), candidate)
		if !errors.Is(err, ErrInvalidCandidate) {
			t.Fatalf("Service.ValidateCandidate error = %v, want ErrInvalidCandidate", err)
		}
	})

	t.Run("inactive evidence", func(t *testing.T) {
		f := newServiceFixture(t)
		f.reader.getFn = func(context.Context, string, []string, int) ([]experience.Record, error) {
			return nil, fmt.Errorf("%w: requested record not found", experience.ErrNotFound)
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(&fakeServiceProposer{}))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		err = service.ValidateCandidate(context.Background(), candidate)
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Service.ValidateCandidate error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		want := ErrStale.Error() + ": evidence inactive"
		if err == nil || err.Error() != want {
			t.Fatalf("Service.ValidateCandidate error = %v, want %q", err, want)
		}
	})

	t.Run("expired evidence", func(t *testing.T) {
		f := newServiceFixture(t)
		f.reader.getFn = func(context.Context, string, []string, int) ([]experience.Record, error) {
			record := f.evidence[testEvidence1]
			record.ExpiresAt = f.now
			return []experience.Record{record}, nil
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(&fakeServiceProposer{}))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		err = service.ValidateCandidate(context.Background(), candidate)
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Service.ValidateCandidate error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		want := ErrStale.Error() + ": evidence expired"
		if err == nil || err.Error() != want {
			t.Fatalf("Service.ValidateCandidate error = %v, want %q", err, want)
		}
	})

	t.Run("other project candidate", func(t *testing.T) {
		f := newServiceFixture(t)
		candidate := testFinalizedServiceCandidate(t, f, "base")
		candidate.ProjectIDHash = testSHA256("other-project")
		var err error
		candidate, err = FinalizeCandidate(candidate)
		if err != nil {
			t.Fatalf("FinalizeCandidate(other project): %v", err)
		}
		if err := ValidateCandidate(candidate); err != nil {
			t.Fatalf("generic ValidateCandidate rejected internally valid candidate: %v", err)
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(&fakeServiceProposer{}))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		err = service.ValidateCandidate(context.Background(), candidate)
		if !errors.Is(err, ErrInvalidCandidate) {
			t.Fatalf("Service.ValidateCandidate error = %v, want ErrInvalidCandidate", err)
		}
		if f.store.activeCalls != 0 || f.reader.getCalls != 0 {
			t.Fatalf("other-project candidate touched dependencies: active=%d get=%d",
				f.store.activeCalls, f.reader.getCalls)
		}
	})
}

func TestValidateCandidate_RejectsParentVersionMismatch(t *testing.T) {
	f := newServiceFixture(t)
	candidate := testFinalizedServiceCandidate(t, f, "ver_"+testSHA256("not-active"))
	if err := ValidateCandidate(candidate); err != nil {
		t.Fatalf("generic ValidateCandidate rejected internally valid fixture: %v", err)
	}
	service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(&fakeServiceProposer{}))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	err = service.ValidateCandidate(context.Background(), candidate)
	if !errors.Is(err, ErrStale) {
		t.Fatalf("Service.ValidateCandidate error = %v, want ErrStale", err)
	}
	requireErrorClass(t, err, ErrorClassNone)
}

func TestService_UnknownAndPromoteModesAreNoOp(t *testing.T) {
	for _, mode := range []Mode{Mode("unknown"), ModePromote, Mode(" promote ")} {
		t.Run(string(mode), func(t *testing.T) {
			f := newServiceFixture(t)
			proposer := &fakeMetadataProposer{
				fakeServiceProposer: &fakeServiceProposer{onPropose: func(context.Context, ProposalRequest) {
					t.Fatal("non-evaluate service invoked Proposer")
				}},
				metadata: ProposerMetadata{Model: testProposerModel, PromptVersion: testPromptVersion},
			}
			service, err := NewService(Config{Mode: mode}, testProjectID, f.dependencies(proposer))
			if err != nil {
				t.Fatalf("NewService(%q): %v", mode, err)
			}
			if _, err := service.Propose(context.Background(), f.draft()); !errors.Is(err, ErrDisabled) {
				t.Fatalf("Propose(%q) error = %v, want ErrDisabled", mode, err)
			}
			if f.store.activeCalls != 0 || f.store.saveCalls != 0 || proposer.calls != 0 ||
				f.reader.modeCalls != 0 || f.reader.getCalls != 0 ||
				f.baseSource.calls != 0 || f.devSource.calls != 0 ||
				f.clock.calls != 0 || f.killSwitch.calls != 0 {
				t.Fatalf("non-evaluate mode %q touched dependencies", mode)
			}
		})
	}
}

func TestNewService_PreservesCanonicalConfiguredMode(t *testing.T) {
	testCases := []struct {
		name               string
		input              Mode
		wantConfiguredMode Mode
		wantRuntimeMode    Mode
	}{
		{
			name:               "disabled",
			input:              ModeDisabled,
			wantConfiguredMode: ModeDisabled,
			wantRuntimeMode:    ModeDisabled,
		},
		{
			name:               "unknown",
			input:              Mode("unknown"),
			wantConfiguredMode: ModeDisabled,
			wantRuntimeMode:    ModeDisabled,
		},
		{
			name:               "reserved promote",
			input:              ModePromote,
			wantConfiguredMode: ModePromote,
			wantRuntimeMode:    ModeDisabled,
		},
		{
			name:               "padded reserved promote",
			input:              Mode(" promote "),
			wantConfiguredMode: ModePromote,
			wantRuntimeMode:    ModeDisabled,
		},
		{
			name:               "evaluate",
			input:              ModeEvaluate,
			wantConfiguredMode: ModeEvaluate,
			wantRuntimeMode:    ModeEvaluate,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			service, err := NewService(
				Config{Mode: testCase.input},
				testProjectID,
				ServiceDependencies{},
			)
			if err != nil {
				t.Fatalf("NewService(%q): %v", testCase.input, err)
			}
			if service.cfg.Mode != testCase.wantConfiguredMode {
				t.Fatalf(
					"configured mode = %q, want %q",
					service.cfg.Mode,
					testCase.wantConfiguredMode,
				)
			}
			if service.mode != testCase.wantRuntimeMode {
				t.Fatalf(
					"runtime mode = %q, want %q",
					service.mode,
					testCase.wantRuntimeMode,
				)
			}
		})
	}
}

func TestService_RejectsInvalidProjectIDs(t *testing.T) {
	invalid := []string{
		"",
		"all",
		"GLOBAL",
		"bad*project",
		"bad\x00project",
		"authorization: Bearer abcdef0123456789",
		strings.Repeat("p", maxIdentifierBytes+1),
		string([]byte{'p', 0xff}),
	}
	for _, projectID := range invalid {
		t.Run(fmt.Sprintf("project %q", projectID), func(t *testing.T) {
			f := newServiceFixture(t)
			proposer := f.metadataProposer()
			if _, err := NewService(
				Config{Mode: ModeEvaluate},
				projectID,
				f.dependencies(proposer),
			); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("NewService error = %v, want ErrInvalidConfig", err)
			}
			if f.store.activeCalls != 0 || proposer.calls != 0 || f.reader.modeCalls != 0 {
				t.Fatal("invalid project construction touched dependencies")
			}
		})
	}
}

func TestService_RejectsUntraceableOrMismatchedProposerMetadata(t *testing.T) {
	t.Run("missing metadata capability", func(t *testing.T) {
		f := newServiceFixture(t)
		proposer := &fakeServiceProposer{candidateFn: func(
			_ context.Context,
			req ProposalRequest,
		) (Candidate, error) {
			return testTamperedCandidate(req), nil
		}}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Propose error = %v, want ErrInvalidConfig", err)
		}
		if proposer.calls != 0 || f.store.activeCalls != 0 || f.baseSource.calls != 0 {
			t.Fatalf("untraceable proposer was invoked: proposer=%d active=%d base=%d",
				proposer.calls, f.store.activeCalls, f.baseSource.calls)
		}
	})

	t.Run("invalid metadata", func(t *testing.T) {
		f := newServiceFixture(t)
		proposer := &fakeMetadataProposer{
			fakeServiceProposer: &fakeServiceProposer{candidateFn: func(
				_ context.Context,
				req ProposalRequest,
			) (Candidate, error) {
				return testTamperedCandidate(req), nil
			}},
			metadata: ProposerMetadata{Model: "", PromptVersion: testPromptVersion},
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Propose error = %v, want ErrInvalidConfig", err)
		}
		if proposer.calls != 0 {
			t.Fatalf("Proposer calls = %d, want 0", proposer.calls)
		}
	})

	t.Run("raw metadata mismatch", func(t *testing.T) {
		f := newServiceFixture(t)
		proposer := &fakeMetadataProposer{
			fakeServiceProposer: &fakeServiceProposer{candidateFn: func(
				_ context.Context,
				req ProposalRequest,
			) (Candidate, error) {
				candidate := testTamperedCandidate(req)
				candidate.ProposerModel = "different-model"
				return candidate, nil
			}},
			metadata: ProposerMetadata{Model: testProposerModel, PromptVersion: testPromptVersion},
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrInvalidCandidate) {
			t.Fatalf("Propose error = %v, want ErrInvalidCandidate", err)
		}
		if proposer.calls != 1 || f.store.saveCalls != 0 {
			t.Fatalf("metadata mismatch calls/save = %d/%d, want 1/0", proposer.calls, f.store.saveCalls)
		}
	})
}

func TestService_RejectsMissingDependencies(t *testing.T) {
	cases := []struct {
		name   string
		remove func(*ServiceDependencies)
	}{
		{name: "store", remove: func(deps *ServiceDependencies) { deps.Store = nil }},
		{name: "experience", remove: func(deps *ServiceDependencies) { deps.Experience = nil }},
		{name: "proposer", remove: func(deps *ServiceDependencies) { deps.Proposer = nil }},
		{name: "dev dataset source", remove: func(deps *ServiceDependencies) { deps.DevDatasets = nil }},
		{name: "base asset source", remove: func(deps *ServiceDependencies) { deps.BaseAssets = nil }},
		{name: "clock", remove: func(deps *ServiceDependencies) { deps.Clock = nil }},
		{name: "kill switch", remove: func(deps *ServiceDependencies) { deps.KillSwitch = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceFixture(t)
			proposer := f.metadataProposer()
			deps := f.dependencies(proposer)
			tc.remove(&deps)
			service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, deps)
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.Propose(context.Background(), f.draft())
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Propose error = %v, want ErrInvalidConfig", err)
			}
			if proposer.calls != 0 || f.store.activeCalls != 0 || f.store.saveCalls != 0 ||
				f.baseSource.calls != 0 || f.devSource.calls != 0 || f.reader.getCalls != 0 ||
				f.clock.calls != 0 {
				t.Fatalf("missing %s allowed dependency work: proposer=%d active=%d save=%d base=%d dev=%d get=%d clock=%d",
					tc.name, proposer.calls, f.store.activeCalls, f.store.saveCalls,
					f.baseSource.calls, f.devSource.calls, f.reader.getCalls, f.clock.calls)
			}
		})
	}
}

func TestService_SanitizesDependencyErrors(t *testing.T) {
	secretDetail := hiddenProposalSentinels[8]
	cases := []struct {
		name  string
		setup func(*serviceFixture, *fakeMetadataProposer)
	}{
		{
			name: "base source",
			setup: func(f *serviceFixture, _ *fakeMetadataProposer) {
				f.baseSource.err = errors.New(secretDetail)
			},
		},
		{
			name: "dev source",
			setup: func(f *serviceFixture, _ *fakeMetadataProposer) {
				f.devSource.err = errors.New(secretDetail)
			},
		},
		{
			name: "active store",
			setup: func(f *serviceFixture, _ *fakeMetadataProposer) {
				f.store.activeErr = errors.New(secretDetail)
			},
		},
		{
			name: "experience reader",
			setup: func(f *serviceFixture, _ *fakeMetadataProposer) {
				f.reader.getFn = func(context.Context, string, []string, int) ([]experience.Record, error) {
					return nil, errors.New(secretDetail)
				}
			},
		},
		{
			name: "proposer",
			setup: func(_ *serviceFixture, proposer *fakeMetadataProposer) {
				proposer.candidateFn = nil
				proposer.err = errors.New(secretDetail)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceFixture(t)
			proposer := f.metadataProposer()
			tc.setup(f, proposer)
			service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.Propose(context.Background(), f.draft())
			if !errors.Is(err, ErrIO) {
				t.Fatalf("Propose error = %v, want ErrIO", err)
			}
			if strings.Contains(err.Error(), secretDetail) {
				t.Fatalf("Propose error leaked dependency detail: %v", err)
			}
			if f.store.saveCalls != 0 {
				t.Fatalf("SaveCandidate calls = %d, want 0", f.store.saveCalls)
			}
		})
	}

	t.Run("known source sentinel preserved without detail", func(t *testing.T) {
		f := newServiceFixture(t)
		f.baseSource.err = fmt.Errorf("%w: %s", ErrStale, secretDetail)
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		if strings.Contains(err.Error(), secretDetail) {
			t.Fatalf("Propose error leaked source detail: %v", err)
		}
	})

	t.Run("classified source error preserves class without detail", func(t *testing.T) {
		f := newServiceFixture(t)
		f.baseSource.err = classifyError(
			fmt.Errorf("%w: %s", ErrStale, secretDetail),
			ErrorClassStaleEvidence,
		)
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		requireErrorIs(t, err, ErrStale)
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		want := ErrStale.Error() + ": base asset source failed"
		if err == nil || err.Error() != want {
			t.Fatalf("Propose error = %v, want %q", err, want)
		}
		if strings.Contains(err.Error(), secretDetail) {
			t.Fatalf("Propose error leaked source detail: %v", err)
		}
	})

	t.Run("active version loader error sanitized", func(t *testing.T) {
		f := newServiceFixture(t)
		_, manifest := testActiveVersion(t, f, "loader-error")
		store := &fakeVersionStoreWithLoader{
			fakeVersionStore: &fakeVersionStore{active: manifest},
			loadVersionFn: func(context.Context, string, string) (Version, error) {
				return Version{}, errors.New(secretDetail)
			},
		}
		proposer := f.metadataProposer()
		deps := f.dependencies(proposer)
		deps.Store = store
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, deps)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrIO) {
			t.Fatalf("Propose error = %v, want ErrIO", err)
		}
		if strings.Contains(err.Error(), secretDetail) {
			t.Fatalf("Propose error leaked active version loader detail: %v", err)
		}
		if proposer.calls != 0 || store.saveCalls != 0 {
			t.Fatalf("loader error reached proposer/save: %d/%d", proposer.calls, store.saveCalls)
		}
	})
}

func TestService_RejectsInvalidClock(t *testing.T) {
	t.Run("zero initial timestamp", func(t *testing.T) {
		f := newServiceFixture(t)
		f.clock.now = time.Time{}
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Propose error = %v, want ErrInvalidConfig", err)
		}
		if f.baseSource.calls != 0 || proposer.calls != 0 {
			t.Fatalf("invalid initial clock continued: base=%d proposer=%d", f.baseSource.calls, proposer.calls)
		}
	})

	t.Run("out of range timestamp", func(t *testing.T) {
		f := newServiceFixture(t)
		f.clock.now = time.Date(10000, time.January, 1, 0, 0, 0, 0, time.UTC)
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Propose error = %v, want ErrInvalidConfig", err)
		}
		if f.baseSource.calls != 0 || proposer.calls != 0 {
			t.Fatalf("out-of-range clock continued: base=%d proposer=%d", f.baseSource.calls, proposer.calls)
		}
	})

	t.Run("invalid pre-save timestamp", func(t *testing.T) {
		f := newServiceFixture(t)
		f.clock.nowFn = func(call int) time.Time {
			if call == 1 {
				return f.now
			}
			return time.Time{}
		}
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Propose error = %v, want ErrInvalidConfig", err)
		}
		if f.clock.calls != 2 || proposer.calls != 1 || f.store.saveCalls != 0 {
			t.Fatalf("invalid pre-save clock calls clock/proposer/save = %d/%d/%d, want 2/1/0",
				f.clock.calls, proposer.calls, f.store.saveCalls)
		}
	})
}

func TestFileVersionStore_LoadVersion(t *testing.T) {
	newStored := func(t *testing.T) (*FileVersionStore, string, Version, string) {
		t.Helper()
		f := newServiceFixture(t)
		version, _ := testActiveVersion(t, f, "load-version")
		root := t.TempDir()
		path := testWriteVersionFile(t, root, version)
		return NewFileVersionStore(root), f.projectHash, version, path
	}

	t.Run("valid version", func(t *testing.T) {
		store, projectHash, version, _ := newStored(t)
		got, err := store.LoadVersion(context.Background(), projectHash, version.ID)
		if err != nil {
			t.Fatalf("LoadVersion: %v", err)
		}
		if !reflect.DeepEqual(got, version) {
			t.Fatalf("LoadVersion = %#v, want %#v", got, version)
		}
	})

	t.Run("missing version", func(t *testing.T) {
		store, projectHash, _, _ := newStored(t)
		_, err := store.LoadVersion(
			context.Background(),
			projectHash,
			versionIDPrefix+testSHA256("missing-version"),
		)
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("LoadVersion error = %v, want ErrNotFound", err)
		}
	})

	t.Run("missing project", func(t *testing.T) {
		store, _, version, _ := newStored(t)
		_, err := store.LoadVersion(
			context.Background(),
			testSHA256("missing-project"),
			version.ID,
		)
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("LoadVersion error = %v, want ErrNotFound", err)
		}
	})

	t.Run("invalid project hash", func(t *testing.T) {
		store, _, version, _ := newStored(t)
		_, err := store.LoadVersion(context.Background(), "not-a-hash", version.ID)
		if !errors.Is(err, ErrInvalidCandidate) {
			t.Fatalf("LoadVersion error = %v, want ErrInvalidCandidate", err)
		}
	})

	t.Run("invalid version id", func(t *testing.T) {
		store, projectHash, _, _ := newStored(t)
		_, err := store.LoadVersion(context.Background(), projectHash, "../outside")
		if !errors.Is(err, ErrInvalidCandidate) {
			t.Fatalf("LoadVersion error = %v, want ErrInvalidCandidate", err)
		}
	})

	t.Run("corrupt version file", func(t *testing.T) {
		store, projectHash, version, path := newStored(t)
		if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
			t.Fatalf("corrupt version fixture: %v", err)
		}
		_, err := store.LoadVersion(context.Background(), projectHash, version.ID)
		if !errors.Is(err, ErrCorruptStore) {
			t.Fatalf("LoadVersion error = %v, want ErrCorruptStore", err)
		}
	})

	t.Run("version stored under wrong project", func(t *testing.T) {
		store, projectHash, version, _ := newStored(t)
		version.ProjectIDHash = testSHA256("other-project")
		var err error
		version.ContentSHA256, err = versionContentSHA(version)
		if err != nil {
			t.Fatalf("versionContentSHA: %v", err)
		}
		version.ID = versionIDPrefix + version.ContentSHA256
		if err := validateVersionObject(version); err != nil {
			t.Fatalf("validateVersionObject: %v", err)
		}
		data, err := json.Marshal(version)
		if err != nil {
			t.Fatalf("marshal version: %v", err)
		}
		versionsDir := filepath.Join(
			store.root,
			storeProjectsDirectoryName,
			projectHash,
			storeVersionsDirectoryName,
		)
		if err := os.MkdirAll(versionsDir, 0o700); err != nil {
			t.Fatalf("mkdir versions: %v", err)
		}
		if err := os.WriteFile(filepath.Join(versionsDir, version.ID+".json"), data, 0o600); err != nil {
			t.Fatalf("write mismatched version: %v", err)
		}
		_, err = store.LoadVersion(context.Background(), projectHash, version.ID)
		if !errors.Is(err, ErrCorruptStore) {
			t.Fatalf("LoadVersion error = %v, want ErrCorruptStore", err)
		}
	})

	t.Run("canceled before load", func(t *testing.T) {
		store, projectHash, version, _ := newStored(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := store.LoadVersion(ctx, projectHash, version.ID)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("LoadVersion error = %v, want context.Canceled", err)
		}
	})

	t.Run("canceled during load", func(t *testing.T) {
		store, projectHash, version, _ := newStored(t)
		ctx, cancel := context.WithCancel(context.Background())
		store.hooks.beforeRead = func(string) error {
			cancel()
			return nil
		}
		_, err := store.LoadVersion(ctx, projectHash, version.ID)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("LoadVersion error = %v, want context.Canceled", err)
		}
	})
}

func TestService_StructuredProposerCapturedMessagesExcludeHiddenData(t *testing.T) {
	f := newServiceFixture(t)
	wantRequest := f.expectedRequest()
	chat := &fakeChatClient{response: &clients.ChatResponse{
		Model:        testProposerModel,
		Done:         true,
		FinishReason: "stop",
		Message: clients.Message{
			Role:    "assistant",
			Content: testRawCandidateJSON(t, wantRequest),
		},
	}}
	proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
	if err != nil {
		t.Fatalf("NewStructuredProposer: %v", err)
	}
	service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	candidate, err := service.Propose(context.Background(), f.draft())
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if len(chat.calls) != 1 {
		t.Fatalf("Chat calls = %d, want 1", len(chat.calls))
	}
	call := chat.calls[0]
	if call.tools != nil {
		t.Fatalf("Chat tool list = %#v, want nil", call.tools)
	}
	if call.options != nil {
		t.Fatalf("Chat options = %#v, want nil", call.options)
	}
	if len(call.messages) != 2 {
		t.Fatalf("Chat messages = %d, want 2", len(call.messages))
	}
	system, ok := call.messages[0].Content.(string)
	if !ok {
		t.Fatalf("system content type = %T, want string", call.messages[0].Content)
	}
	user, ok := call.messages[1].Content.(string)
	if !ok {
		t.Fatalf("user content type = %T, want string", call.messages[1].Content)
	}
	wantJSON, err := json.Marshal(wantRequest)
	if err != nil {
		t.Fatalf("marshal expected request: %v", err)
	}
	if user != string(wantJSON) {
		t.Fatalf("captured user message differs from rebuilt request:\ngot  %s\nwant %s", user, wantJSON)
	}
	assertTextExcludesHiddenSentinels(t, "captured system message", system)
	assertTextExcludesHiddenSentinels(t, "captured user message", user)
	if candidate.ProposalRequestSHA256 != testSHA256(user) {
		t.Fatalf("candidate ProposalRequestSHA256 = %s, want hash of captured user JSON", candidate.ProposalRequestSHA256)
	}
	if candidate.ProposerModel != testProposerModel ||
		candidate.ProposerPromptVersion != testPromptVersion {
		t.Fatalf("candidate metadata = (%q, %q)", candidate.ProposerModel, candidate.ProposerPromptVersion)
	}
}

func TestService_ReloadsDevAndBaseOnEveryProposal(t *testing.T) {
	f := newServiceFixture(t)
	firstBase := f.base
	secondBase := f.base
	secondBase.Fingerprint = testBaseFingerprint("service-base-v2")
	secondBase.Assets = append(
		append([]PublicAssetInfo(nil), f.base.Assets...),
		PublicAssetInfo{
			Kind:   "public_test",
			Name:   "smoke-test",
			SHA256: testSHA256("smoke-test"),
			Size:   64,
		},
	)
	firstDev := f.dev
	secondDev := f.dev
	secondDev.Ref.SHA256 = testSHA256("dev-main-next")
	secondDev.Cases = append([]DevCaseView(nil), f.dev.Cases...)
	secondDev.Cases[0].PublicTask = "Fix the updated public sorting behavior."
	f.baseSource.loadFn = func(_ context.Context, call int) (BaseAssetSnapshot, error) {
		if call <= 2 {
			return firstBase, nil
		}
		return secondBase, nil
	}
	f.devSource.loadFn = func(_ context.Context, _, _ string, call int) (DevDatasetSnapshot, error) {
		if call <= 2 {
			return firstDev, nil
		}
		return secondDev, nil
	}
	proposer := f.metadataProposer()
	service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	firstCandidate, err := service.Propose(context.Background(), f.draft())
	if err != nil {
		t.Fatalf("first Propose: %v", err)
	}
	secondCandidate, err := service.Propose(context.Background(), f.draft())
	if err != nil {
		t.Fatalf("second Propose: %v", err)
	}
	if len(proposer.requests) != 2 {
		t.Fatalf("Proposer requests = %d, want 2", len(proposer.requests))
	}
	if !reflect.DeepEqual(proposer.requests[0].BaseFingerprint, firstBase.Fingerprint) ||
		!reflect.DeepEqual(proposer.requests[1].BaseFingerprint, secondBase.Fingerprint) {
		t.Fatal("Service cached base fingerprint across proposals")
	}
	if first := proposer.requests[0].DevCases[0]; first.CaseID != "case-001" ||
		first.PublicTask != "Implement the public parser behavior." {
		t.Fatalf("first dev case = %#v", first)
	}
	if second := proposer.requests[1].DevCases[0]; second.CaseID != "case-001" ||
		second.PublicTask != "Implement the public parser behavior." {
		t.Fatalf("second dev case = %#v", second)
	}
	if second := proposer.requests[1].DevCases[1]; second.CaseID != "case-002" ||
		second.PublicTask != "Fix the updated public sorting behavior." {
		t.Fatalf("updated dev case = %#v", second)
	}
	if len(proposer.requests[0].BaseAssets) != 2 ||
		len(proposer.requests[1].BaseAssets) != 3 {
		t.Fatalf("base assets did not reload: first=%#v second=%#v",
			proposer.requests[0].BaseAssets, proposer.requests[1].BaseAssets)
	}
	wantSecondAssets := []PublicAssetInfo{
		{
			Kind:   "prompt",
			Name:   "core",
			SHA256: testSHA256("core-prompt"),
			Size:   512,
		},
		{
			Kind:   "public_test",
			Name:   "smoke-test",
			SHA256: testSHA256("smoke-test"),
			Size:   64,
		},
		{
			Kind:   "skill",
			Name:   "zeta-helper",
			SHA256: testSHA256("zeta-helper"),
			Size:   256,
		},
	}
	if !reflect.DeepEqual(proposer.requests[1].BaseAssets, wantSecondAssets) {
		t.Fatalf("second base assets = %#v, want canonical order %#v",
			proposer.requests[1].BaseAssets, wantSecondAssets)
	}
	if firstCandidate.CandidateFingerprint.DevDatasetSHA256 != firstDev.Ref.SHA256 ||
		secondCandidate.CandidateFingerprint.DevDatasetSHA256 != secondDev.Ref.SHA256 {
		t.Fatalf("candidate dev hashes did not track source reload")
	}
	if f.baseSource.calls != 4 || f.devSource.calls != 4 || f.store.saveCalls != 2 {
		t.Fatalf("reload calls base/dev/save = %d/%d/%d, want 4/4/2",
			f.baseSource.calls, f.devSource.calls, f.store.saveCalls)
	}
}

func TestService_RejectsBaseAndDevChangesDuringProposal(t *testing.T) {
	t.Run("base fingerprint changes", func(t *testing.T) {
		f := newServiceFixture(t)
		f.baseSource.loadFn = func(_ context.Context, call int) (BaseAssetSnapshot, error) {
			snapshot := testCloneBaseSnapshot(f.base)
			if call == 2 {
				snapshot.Fingerprint.BasePromptSHA256 = testSHA256("changed-base-prompt")
			}
			return snapshot, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		if proposer.calls != 1 || f.baseSource.calls != 2 || f.store.saveCalls != 0 {
			t.Fatalf(
				"changed base calls proposer/base/save = %d/%d/%d, want 1/2/0",
				proposer.calls,
				f.baseSource.calls,
				f.store.saveCalls,
			)
		}
	})

	t.Run("base asset metadata changes", func(t *testing.T) {
		f := newServiceFixture(t)
		f.baseSource.loadFn = func(_ context.Context, call int) (BaseAssetSnapshot, error) {
			snapshot := testCloneBaseSnapshot(f.base)
			if call == 2 {
				snapshot.Assets[0].SHA256 = testSHA256("changed-base-asset")
			}
			return snapshot, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		if proposer.calls != 1 || f.baseSource.calls != 2 || f.store.saveCalls != 0 {
			t.Fatalf(
				"changed base assets calls proposer/base/save = %d/%d/%d, want 1/2/0",
				proposer.calls,
				f.baseSource.calls,
				f.store.saveCalls,
			)
		}
	})

	t.Run("dev dataset reference changes", func(t *testing.T) {
		f := newServiceFixture(t)
		f.devSource.loadFn = func(
			_ context.Context,
			_, _ string,
			call int,
		) (DevDatasetSnapshot, error) {
			snapshot := testCloneDevSnapshot(f.dev)
			if call == 2 {
				snapshot.Ref.SHA256 = testSHA256("changed-dev-reference")
			}
			return snapshot, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		if proposer.calls != 1 || f.devSource.calls != 2 || f.store.saveCalls != 0 {
			t.Fatalf(
				"changed dev reference calls proposer/dev/save = %d/%d/%d, want 1/2/0",
				proposer.calls,
				f.devSource.calls,
				f.store.saveCalls,
			)
		}
	})

	t.Run("dev case content changes", func(t *testing.T) {
		f := newServiceFixture(t)
		f.devSource.loadFn = func(
			_ context.Context,
			_, _ string,
			call int,
		) (DevDatasetSnapshot, error) {
			snapshot := testCloneDevSnapshot(f.dev)
			if call == 2 {
				snapshot.Cases[0].PublicTask = "Changed public task during proposal."
			}
			return snapshot, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		if proposer.calls != 1 || f.devSource.calls != 2 || f.store.saveCalls != 0 {
			t.Fatalf(
				"changed dev content calls proposer/dev/save = %d/%d/%d, want 1/2/0",
				proposer.calls,
				f.devSource.calls,
				f.store.saveCalls,
			)
		}
	})

	t.Run("normalized source reordering is unchanged", func(t *testing.T) {
		f := newServiceFixture(t)
		f.baseSource.loadFn = func(_ context.Context, call int) (BaseAssetSnapshot, error) {
			snapshot := testCloneBaseSnapshot(f.base)
			if call == 2 {
				for left, right := 0, len(snapshot.Assets)-1; left < right; left, right = left+1, right-1 {
					snapshot.Assets[left], snapshot.Assets[right] =
						snapshot.Assets[right], snapshot.Assets[left]
				}
			}
			return snapshot, nil
		}
		f.devSource.loadFn = func(
			_ context.Context,
			_, _ string,
			call int,
		) (DevDatasetSnapshot, error) {
			snapshot := testCloneDevSnapshot(f.dev)
			if call == 2 {
				for left, right := 0, len(snapshot.Cases)-1; left < right; left, right = left+1, right-1 {
					snapshot.Cases[left], snapshot.Cases[right] =
						snapshot.Cases[right], snapshot.Cases[left]
				}
			}
			return snapshot, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		if _, err := service.Propose(context.Background(), f.draft()); err != nil {
			t.Fatalf("Propose with normalized-equivalent reorder: %v", err)
		}
		if f.baseSource.calls != 2 || f.devSource.calls != 2 || f.store.saveCalls != 1 {
			t.Fatalf(
				"reordered sources calls base/dev/save = %d/%d/%d, want 2/2/1",
				f.baseSource.calls,
				f.devSource.calls,
				f.store.saveCalls,
			)
		}
	})
}

func TestService_ProjectsActiveVersionAndFailsClosedWithoutLoader(t *testing.T) {
	t.Run("public active metadata", func(t *testing.T) {
		f := newServiceFixture(t)
		version, manifest := testActiveVersion(t, f, "active-v1")
		store := &fakeVersionStoreWithLoader{
			fakeVersionStore: &fakeVersionStore{active: manifest},
			version:          version,
		}
		proposer := f.metadataProposer()
		deps := f.dependencies(proposer)
		deps.Store = store
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, deps)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		candidate, err := service.Propose(context.Background(), f.draft())
		if err != nil {
			t.Fatalf("Propose: %v", err)
		}
		if len(proposer.requests) != 1 {
			t.Fatalf("Proposer requests = %d, want 1", len(proposer.requests))
		}
		request := proposer.requests[0]
		if request.ParentVersionID != version.ID {
			t.Fatalf("request parent = %q, want %q", request.ParentVersionID, version.ID)
		}
		wantSummary := testActiveVersionSummary(version)
		if !reflect.DeepEqual(request.ActiveVersion, wantSummary) {
			t.Fatalf("active version summary = %#v, want %#v", request.ActiveVersion, wantSummary)
		}
		if candidate.ParentVersionID != version.ID {
			t.Fatalf("candidate parent = %q, want %q", candidate.ParentVersionID, version.ID)
		}
		if store.activeCalls != 2 || store.loadVersionCalls != 1 {
			t.Fatalf("store calls active/load-version = %d/%d, want 2/1",
				store.activeCalls, store.loadVersionCalls)
		}
		encoded, err := json.Marshal(request.ActiveVersion)
		if err != nil {
			t.Fatalf("marshal active summary: %v", err)
		}
		if strings.Contains(string(encoded), testPromptGuidance) {
			t.Fatal("active version summary exposed prompt content")
		}
	})

	t.Run("active manifest without loader", func(t *testing.T) {
		f := newServiceFixture(t)
		_, manifest := testActiveVersion(t, f, "no-loader")
		f.store.active = manifest
		f.store.activeErr = nil
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Propose error = %v, want ErrInvalidConfig", err)
		}
		if f.store.activeCalls != 1 || proposer.calls != 0 || f.store.saveCalls != 0 {
			t.Fatalf("missing loader calls active/proposer/save = %d/%d/%d, want 1/0/0",
				f.store.activeCalls, proposer.calls, f.store.saveCalls)
		}
	})

	t.Run("active manifest wrong project", func(t *testing.T) {
		f := newServiceFixture(t)
		version, manifest := testActiveVersion(t, f, "wrong-project")
		manifest.ProjectIDHash = testSHA256("other-project")
		var err error
		manifest.ContentSHA256, err = activeManifestContentSHA(manifest)
		if err != nil {
			t.Fatalf("activeManifestContentSHA: %v", err)
		}
		store := &fakeVersionStoreWithLoader{
			fakeVersionStore: &fakeVersionStore{active: manifest},
			version:          version,
		}
		proposer := f.metadataProposer()
		deps := f.dependencies(proposer)
		deps.Store = store
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, deps)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrCorruptStore) {
			t.Fatalf("Propose error = %v, want ErrCorruptStore", err)
		}
		if proposer.calls != 0 || store.saveCalls != 0 {
			t.Fatalf("wrong-project manifest reached proposer/save: %d/%d",
				proposer.calls, store.saveCalls)
		}
	})
}

func TestService_RejectsStaleActiveParentBeforeSave(t *testing.T) {
	t.Run("base becomes active version", func(t *testing.T) {
		f := newServiceFixture(t)
		_, manifest := testActiveVersion(t, f, "became-active")
		f.store.activeFn = func(_ context.Context, _ string, call int) (ActiveManifest, error) {
			if call == 1 {
				return ActiveManifest{}, ErrNotFound
			}
			return manifest, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassNone)
		if f.store.activeCalls != 2 || f.store.saveCalls != 0 || proposer.calls != 1 {
			t.Fatalf("stale parent calls active/save/proposer = %d/%d/%d, want 2/0/1",
				f.store.activeCalls, f.store.saveCalls, proposer.calls)
		}
	})

	t.Run("active version changes", func(t *testing.T) {
		f := newServiceFixture(t)
		firstVersion, firstManifest := testActiveVersion(t, f, "active-first")
		secondVersion, secondManifest := testActiveVersion(t, f, "active-second")
		store := &fakeVersionStoreWithLoader{
			fakeVersionStore: &fakeVersionStore{
				activeFn: func(_ context.Context, _ string, call int) (ActiveManifest, error) {
					if call == 1 {
						return firstManifest, nil
					}
					return secondManifest, nil
				},
			},
			loadVersionFn: func(
				_ context.Context,
				_, versionID string,
			) (Version, error) {
				switch versionID {
				case firstVersion.ID:
					return firstVersion, nil
				case secondVersion.ID:
					return secondVersion, nil
				default:
					return Version{}, fmt.Errorf("%w: unexpected version", ErrNotFound)
				}
			},
		}
		proposer := f.metadataProposer()
		deps := f.dependencies(proposer)
		deps.Store = store
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, deps)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassNone)
		if store.activeCalls != 2 || store.saveCalls != 0 || proposer.calls != 1 {
			t.Fatalf("stale active calls active/save/proposer = %d/%d/%d, want 2/0/1",
				store.activeCalls, store.saveCalls, proposer.calls)
		}
	})

	t.Run("active disappears", func(t *testing.T) {
		f := newServiceFixture(t)
		version, manifest := testActiveVersion(t, f, "disappears")
		store := &fakeVersionStoreWithLoader{
			fakeVersionStore: &fakeVersionStore{
				activeFn: func(_ context.Context, _ string, call int) (ActiveManifest, error) {
					if call == 1 {
						return manifest, nil
					}
					return ActiveManifest{}, ErrNotFound
				},
			},
			version: version,
		}
		proposer := f.metadataProposer()
		deps := f.dependencies(proposer)
		deps.Store = store
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, deps)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassNone)
		if store.activeCalls != 2 || store.saveCalls != 0 {
			t.Fatalf("active disappearance calls active/save = %d/%d, want 2/0",
				store.activeCalls, store.saveCalls)
		}
	})
}

func TestService_RejectsStaleEvidenceBeforeSave(t *testing.T) {
	recordsFor := func(f *serviceFixture, ids []string) []experience.Record {
		records := make([]experience.Record, 0, len(ids))
		for _, id := range ids {
			records = append(records, f.evidence[id])
		}
		return records
	}

	t.Run("evidence content changes", func(t *testing.T) {
		f := newServiceFixture(t)
		f.reader.getFn = func(
			_ context.Context,
			_ string,
			ids []string,
			call int,
		) ([]experience.Record, error) {
			records := recordsFor(f, ids)
			if call == 2 {
				records[1].TaskSummary = "Evidence changed during proposal."
			}
			return records, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		want := ErrStale.Error() + ": evidence changed"
		if err == nil || err.Error() != want {
			t.Fatalf("Propose error = %v, want %q", err, want)
		}
		if f.reader.getCalls != 2 || proposer.calls != 1 || f.store.saveCalls != 0 {
			t.Fatalf("changed evidence calls get/proposer/save = %d/%d/%d, want 2/1/0",
				f.reader.getCalls, proposer.calls, f.store.saveCalls)
		}
	})

	t.Run("evidence disappears", func(t *testing.T) {
		f := newServiceFixture(t)
		f.reader.getFn = func(
			_ context.Context,
			_ string,
			ids []string,
			call int,
		) ([]experience.Record, error) {
			if call == 1 {
				return recordsFor(f, ids), nil
			}
			return nil, fmt.Errorf("%w: retired", experience.ErrNotFound)
		}
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		want := ErrStale.Error() + ": evidence inactive"
		if err == nil || err.Error() != want {
			t.Fatalf("Propose error = %v, want %q", err, want)
		}
		if f.reader.getCalls != 2 || f.store.saveCalls != 0 {
			t.Fatalf("disappeared evidence calls get/save = %d/%d, want 2/0",
				f.reader.getCalls, f.store.saveCalls)
		}
	})

	t.Run("evidence expires during proposal", func(t *testing.T) {
		f := newServiceFixture(t)
		expiresAt := f.now.Add(time.Minute)
		for id, record := range f.evidence {
			record.ExpiresAt = expiresAt
			f.evidence[id] = record
		}
		f.clock.nowFn = func(call int) time.Time {
			if call == 1 {
				return f.now
			}
			return expiresAt
		}
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		want := ErrStale.Error() + ": evidence changed"
		if err == nil || err.Error() != want {
			t.Fatalf("Propose error = %v, want %q", err, want)
		}
		if f.clock.calls != 2 || f.reader.getCalls != 2 || f.store.saveCalls != 0 {
			t.Fatalf("expired evidence clock/get/save = %d/%d/%d, want 2/2/0",
				f.clock.calls, f.reader.getCalls, f.store.saveCalls)
		}
	})

	t.Run("evidence other project on recheck", func(t *testing.T) {
		f := newServiceFixture(t)
		f.reader.getFn = func(
			_ context.Context,
			_ string,
			ids []string,
			call int,
		) ([]experience.Record, error) {
			records := recordsFor(f, ids)
			if call == 2 {
				records[0].ProjectIDHash = testSHA256("other-project")
			}
			return records, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrStale) {
			t.Fatalf("Propose error = %v, want ErrStale", err)
		}
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		want := ErrStale.Error() + ": evidence changed"
		if err == nil || err.Error() != want {
			t.Fatalf("Propose error = %v, want %q", err, want)
		}
		if f.store.saveCalls != 0 {
			t.Fatalf("SaveCandidate calls = %d, want 0", f.store.saveCalls)
		}
	})
}

func TestService_PreservesExperienceErrorClasses(t *testing.T) {
	recordsFor := func(f *serviceFixture, ids []string) []experience.Record {
		records := make([]experience.Record, 0, len(ids))
		for _, id := range ids {
			records = append(records, f.evidence[id])
		}
		return records
	}

	errorCases := []struct {
		name      string
		injected  error
		want      []error
		wantStale bool
	}{
		{
			name:     "kill switch",
			injected: fmt.Errorf("%w: blocked", experience.ErrKillSwitch),
			want:     []error{ErrKillSwitch},
		},
		{
			name:     "disabled",
			injected: fmt.Errorf("%w: off", experience.ErrDisabled),
			want:     []error{ErrDisabled},
		},
		{
			name:     "invalid config",
			injected: fmt.Errorf("%w: config", experience.ErrInvalidConfig),
			want:     []error{ErrInvalidConfig},
		},
		{
			name:     "store busy",
			injected: fmt.Errorf("%w: locked", experience.ErrStoreBusy),
			want:     []error{ErrStoreBusy},
		},
		{
			name:     "corrupt store",
			injected: fmt.Errorf("%w: damaged", experience.ErrCorruptStore),
			want:     []error{ErrCorruptStore},
		},
		{
			name:     "io",
			injected: fmt.Errorf("%w: read", experience.ErrIO),
			want:     []error{ErrIO},
		},
		{
			name:     "scope rejected",
			injected: fmt.Errorf("%w: project", experience.ErrScopeRejected),
			want:     []error{ErrInvalidCandidate},
		},
		{
			name:     "invalid query",
			injected: fmt.Errorf("%w: ids", experience.ErrInvalidQuery),
			want:     []error{ErrInvalidCandidate},
		},
		{
			name:     "invalid capture",
			injected: fmt.Errorf("%w: capture", experience.ErrInvalidCapture),
			want:     []error{ErrInvalidCandidate},
		},
		{
			name:     "id conflict",
			injected: fmt.Errorf("%w: conflict", experience.ErrIDConflict),
			want:     []error{ErrIDConflict},
		},
		{
			name:     "sensitive data",
			injected: fmt.Errorf("%w: record", experience.ErrSensitiveData),
			want:     []error{ErrInvalidCandidate, ErrSensitiveData},
		},
		{
			name:      "not found",
			injected:  fmt.Errorf("%w: retired", experience.ErrNotFound),
			want:      []error{ErrStale},
			wantStale: true,
		},
		{
			name:     "unexpected error",
			injected: errors.New("unexpected experience failure"),
			want:     []error{ErrIO},
		},
	}

	for _, stage := range []string{"initial", "recheck"} {
		for _, tc := range errorCases {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				f := newServiceFixture(t)
				originalGet := f.reader.getFn
				f.reader.getFn = func(
					ctx context.Context,
					projectID string,
					ids []string,
					call int,
				) ([]experience.Record, error) {
					if stage == "recheck" && call == 1 {
						return originalGet(ctx, projectID, ids, call)
					}
					return nil, fmt.Errorf("%s: %w", hiddenProposalSentinels[8], tc.injected)
				}
				proposer := f.metadataProposer()
				service, err := NewService(
					Config{Mode: ModeEvaluate},
					testProjectID,
					f.dependencies(proposer),
				)
				if err != nil {
					t.Fatalf("NewService: %v", err)
				}
				_, err = service.Propose(context.Background(), f.draft())
				for _, want := range tc.want {
					if !errors.Is(err, want) {
						t.Fatalf("Propose error = %v, want %v", err, want)
					}
				}
				if errors.Is(err, ErrStale) != tc.wantStale {
					t.Fatalf("Propose error = %v, ErrStale=%v want %v", err, errors.Is(err, ErrStale), tc.wantStale)
				}
				if err != nil && strings.Contains(err.Error(), hiddenProposalSentinels[8]) {
					t.Fatalf("Propose error leaked dependency detail: %v", err)
				}
				wantProposerCalls := 0
				if stage == "recheck" {
					wantProposerCalls = 1
				}
				if proposer.calls != wantProposerCalls || f.store.saveCalls != 0 {
					t.Fatalf(
						"%s/%s calls proposer/save = %d/%d, want %d/0",
						stage,
						tc.name,
						proposer.calls,
						f.store.saveCalls,
						wantProposerCalls,
					)
				}
			})
		}
	}

	t.Run("initial/cancellation", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.reader.getFn = func(
			context.Context,
			string,
			[]string,
			int,
		) ([]experience.Record, error) {
			cancel()
			return nil, fmt.Errorf("%s: %w", hiddenProposalSentinels[8], experience.ErrIO)
		}
		proposer := f.metadataProposer()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if proposer.calls != 0 || f.store.saveCalls != 0 {
			t.Fatalf("canceled initial read calls proposer/save = %d/%d, want 0/0", proposer.calls, f.store.saveCalls)
		}
	})

	t.Run("recheck/cancellation", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		originalGet := f.reader.getFn
		f.reader.getFn = func(
			getCtx context.Context,
			projectID string,
			ids []string,
			call int,
		) ([]experience.Record, error) {
			if call == 1 {
				return originalGet(getCtx, projectID, ids, call)
			}
			cancel()
			return nil, fmt.Errorf("%s: %w", hiddenProposalSentinels[8], experience.ErrIO)
		}
		proposer := f.metadataProposer()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if proposer.calls != 1 || f.store.saveCalls != 0 {
			t.Fatalf("canceled recheck calls proposer/save = %d/%d, want 1/0", proposer.calls, f.store.saveCalls)
		}
	})

	for _, stage := range []string{"initial", "recheck"} {
		t.Run(stage+"/expiry", func(t *testing.T) {
			f := newServiceFixture(t)
			originalGet := f.reader.getFn
			f.reader.getFn = func(
				ctx context.Context,
				projectID string,
				ids []string,
				call int,
			) ([]experience.Record, error) {
				if stage == "recheck" && call == 1 {
					return originalGet(ctx, projectID, ids, call)
				}
				records := recordsFor(f, ids)
				records[0].ExpiresAt = f.now
				return records, nil
			}
			proposer := f.metadataProposer()
			service, err := NewService(
				Config{Mode: ModeEvaluate},
				testProjectID,
				f.dependencies(proposer),
			)
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.Propose(context.Background(), f.draft())
			if !errors.Is(err, ErrStale) {
				t.Fatalf("Propose error = %v, want ErrStale", err)
			}
			wantProposerCalls := 0
			if stage == "recheck" {
				wantProposerCalls = 1
			}
			if proposer.calls != wantProposerCalls || f.store.saveCalls != 0 {
				t.Fatalf(
					"%s expiry calls proposer/save = %d/%d, want %d/0",
					stage,
					proposer.calls,
					f.store.saveCalls,
					wantProposerCalls,
				)
			}
		})
	}
}

func TestService_KillSwitchBlocksEvaluateProposal(t *testing.T) {
	t.Run("active before propose", func(t *testing.T) {
		f := newServiceFixture(t)
		f.killSwitch.active = true
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrKillSwitch) {
			t.Fatalf("Propose error = %v, want ErrKillSwitch", err)
		}
		if f.store.activeCalls != 0 || proposer.calls != 0 || f.reader.getCalls != 0 ||
			f.baseSource.calls != 0 || f.devSource.calls != 0 || f.clock.calls != 0 {
			t.Fatal("active kill switch allowed dependency reads")
		}
	})

	t.Run("kill switch read error", func(t *testing.T) {
		f := newServiceFixture(t)
		sentinel := hiddenProposalSentinels[8]
		f.killSwitch.err = errors.New(sentinel)
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrKillSwitch) {
			t.Fatalf("Propose error = %v, want ErrKillSwitch", err)
		}
		if strings.Contains(err.Error(), sentinel) {
			t.Fatalf("kill switch error leaked dependency text: %v", err)
		}
		if f.store.activeCalls != 0 || proposer.calls != 0 || f.baseSource.calls != 0 {
			t.Fatal("kill switch error allowed dependency reads")
		}
	})

	t.Run("activates after source load", func(t *testing.T) {
		f := newServiceFixture(t)
		f.baseSource.loadFn = func(context.Context, int) (BaseAssetSnapshot, error) {
			f.killSwitch.active = true
			return f.base, nil
		}
		proposer := f.metadataProposer()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrKillSwitch) {
			t.Fatalf("Propose error = %v, want ErrKillSwitch", err)
		}
		if proposer.calls != 0 || f.store.saveCalls != 0 {
			t.Fatalf("kill switch after source reached proposer/save: %d/%d",
				proposer.calls, f.store.saveCalls)
		}
	})

	t.Run("activates during proposer", func(t *testing.T) {
		f := newServiceFixture(t)
		proposer := f.metadataProposer()
		proposer.onPropose = func(context.Context, ProposalRequest) {
			f.killSwitch.active = true
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrKillSwitch) {
			t.Fatalf("Propose error = %v, want ErrKillSwitch", err)
		}
		if proposer.calls != 1 || f.store.saveCalls != 0 {
			t.Fatalf("kill switch during proposer calls/save = %d/%d, want 1/0",
				proposer.calls, f.store.saveCalls)
		}
	})
}

func TestService_KillSwitchRechecksImmediatelyBeforeSave(t *testing.T) {
	assertBlocked := func(t *testing.T, f *serviceFixture, proposer *fakeMetadataProposer) {
		t.Helper()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(context.Background(), f.draft())
		if !errors.Is(err, ErrKillSwitch) {
			t.Fatalf("Propose error = %v, want ErrKillSwitch", err)
		}
		if proposer.calls != 1 || f.store.saveCalls != 0 {
			t.Fatalf(
				"kill switch during pre-save calls proposer/save = %d/%d, want 1/0",
				proposer.calls,
				f.store.saveCalls,
			)
		}
	}

	t.Run("activates during pre-save active recheck", func(t *testing.T) {
		f := newServiceFixture(t)
		f.store.activeFn = func(_ context.Context, _ string, call int) (ActiveManifest, error) {
			if call == 2 {
				f.killSwitch.active = true
			}
			return ActiveManifest{}, ErrNotFound
		}
		proposer := f.metadataProposer()
		assertBlocked(t, f, proposer)
		if f.store.activeCalls != 2 {
			t.Fatalf("Active calls = %d, want 2", f.store.activeCalls)
		}
	})

	t.Run("activates during pre-save clock", func(t *testing.T) {
		f := newServiceFixture(t)
		f.clock.nowFn = func(call int) time.Time {
			if call == 2 {
				f.killSwitch.active = true
			}
			return f.now
		}
		proposer := f.metadataProposer()
		assertBlocked(t, f, proposer)
		if f.clock.calls != 2 {
			t.Fatalf("clock calls = %d, want 2", f.clock.calls)
		}
	})

	t.Run("activates during pre-save evidence recheck", func(t *testing.T) {
		f := newServiceFixture(t)
		originalGet := f.reader.getFn
		f.reader.getFn = func(
			ctx context.Context,
			projectID string,
			ids []string,
			call int,
		) ([]experience.Record, error) {
			if call == 2 {
				f.killSwitch.active = true
			}
			return originalGet(ctx, projectID, ids, call)
		}
		proposer := f.metadataProposer()
		assertBlocked(t, f, proposer)
		if f.reader.getCalls != 2 {
			t.Fatalf("experience.Get calls = %d, want 2", f.reader.getCalls)
		}
	})

	t.Run("activates during pre-save base recheck", func(t *testing.T) {
		f := newServiceFixture(t)
		f.baseSource.loadFn = func(_ context.Context, call int) (BaseAssetSnapshot, error) {
			if call == 2 {
				f.killSwitch.active = true
			}
			return f.base, nil
		}
		proposer := f.metadataProposer()
		assertBlocked(t, f, proposer)
		if f.baseSource.calls != 2 {
			t.Fatalf("base source calls = %d, want 2", f.baseSource.calls)
		}
	})

	t.Run("activates during pre-save dev recheck", func(t *testing.T) {
		f := newServiceFixture(t)
		f.devSource.loadFn = func(
			_ context.Context,
			_, _ string,
			call int,
		) (DevDatasetSnapshot, error) {
			if call == 2 {
				f.killSwitch.active = true
			}
			return f.dev, nil
		}
		proposer := f.metadataProposer()
		assertBlocked(t, f, proposer)
		if f.devSource.calls != 2 {
			t.Fatalf("dev source calls = %d, want 2", f.devSource.calls)
		}
	})

	t.Run("final observation occurs after all pre-save reads", func(t *testing.T) {
		f := newServiceFixture(t)
		f.killSwitch.onCall = func(int) {
			if f.store.activeCalls != 2 ||
				f.clock.calls != 2 ||
				f.reader.getCalls != 2 ||
				f.baseSource.calls != 2 ||
				f.devSource.calls != 2 {
				return
			}
			if f.store.saveCalls != 0 {
				t.Errorf("SaveCandidate called before final kill-switch observation")
			}
			f.killSwitch.active = true
		}
		proposer := f.metadataProposer()
		assertBlocked(t, f, proposer)
		if f.killSwitch.calls < 4 {
			t.Fatalf("kill switch calls = %d, want final pre-save observation", f.killSwitch.calls)
		}
	})
}

func TestService_ContextCancellation(t *testing.T) {
	t.Run("nil context", func(t *testing.T) {
		f := newServiceFixture(t)
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(nil, f.draft())
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Propose(nil) error = %v, want ErrInvalidConfig", err)
		}
	})

	t.Run("canceled before propose", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.store.activeCalls != 0 || f.baseSource.calls != 0 || f.reader.modeCalls != 0 {
			t.Fatal("canceled Propose touched dependencies")
		}
	})

	t.Run("canceled during experience mode", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.reader.onMode = cancel
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.killSwitch.calls != 0 || f.clock.calls != 0 ||
			f.baseSource.calls != 0 || f.store.activeCalls != 0 {
			t.Fatalf("canceled experience mode continued: kill=%d clock=%d base=%d active=%d",
				f.killSwitch.calls, f.clock.calls, f.baseSource.calls, f.store.activeCalls)
		}
	})

	t.Run("canceled during kill switch", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.killSwitch.onActive = cancel
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.clock.calls != 0 || f.baseSource.calls != 0 || f.store.activeCalls != 0 {
			t.Fatalf("canceled kill switch continued: clock=%d base=%d active=%d",
				f.clock.calls, f.baseSource.calls, f.store.activeCalls)
		}
	})

	t.Run("canceled during base source error", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.baseSource.loadFn = func(context.Context, int) (BaseAssetSnapshot, error) {
			cancel()
			return BaseAssetSnapshot{}, errors.New("ignored source error")
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.store.activeCalls != 0 || f.store.saveCalls != 0 {
			t.Fatal("canceled base load continued to active store")
		}
	})

	t.Run("canceled during active store error", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.store.activeFn = func(context.Context, string, int) (ActiveManifest, error) {
			cancel()
			return ActiveManifest{}, errors.New("ignored active error")
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.reader.getCalls != 0 || f.store.saveCalls != 0 {
			t.Fatal("canceled active load continued")
		}
	})

	t.Run("canceled during active not found", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.store.activeFn = func(context.Context, string, int) (ActiveManifest, error) {
			cancel()
			return ActiveManifest{}, ErrNotFound
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.reader.getCalls != 0 || f.store.saveCalls != 0 {
			t.Fatal("canceled ErrNotFound active load continued")
		}
	})

	t.Run("canceled during experience get", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.reader.getFn = func(context.Context, string, []string, int) ([]experience.Record, error) {
			cancel()
			return nil, errors.New("ignored experience error")
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.devSource.calls != 0 || f.store.saveCalls != 0 {
			t.Fatal("canceled experience load continued")
		}
	})

	t.Run("canceled during dev source error", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.devSource.loadFn = func(context.Context, string, string, int) (DevDatasetSnapshot, error) {
			cancel()
			return DevDatasetSnapshot{}, errors.New("ignored source error")
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.store.saveCalls != 0 {
			t.Fatal("canceled dev load saved candidate")
		}
	})

	t.Run("canceled during proposer", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		proposer := f.metadataProposer()
		proposer.onPropose = func(context.Context, ProposalRequest) {
			cancel()
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if proposer.calls != 1 || f.store.saveCalls != 0 {
			t.Fatalf("canceled proposer calls/save = %d/%d, want 1/0",
				proposer.calls, f.store.saveCalls)
		}
	})

	t.Run("canceled during proposer error", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		proposer := f.metadataProposer()
		proposer.candidateFn = func(context.Context, ProposalRequest) (Candidate, error) {
			cancel()
			return Candidate{}, errors.New("ignored proposer error")
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(proposer))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if proposer.calls != 1 || f.store.saveCalls != 0 {
			t.Fatalf("canceled proposer error calls/save = %d/%d, want 1/0",
				proposer.calls, f.store.saveCalls)
		}
	})

	t.Run("canceled during save error", func(t *testing.T) {
		f := newServiceFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		f.store.saveCandidateFn = func(context.Context, string, Candidate) error {
			cancel()
			return errors.New("ignored save error")
		}
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if f.store.saveCalls != 1 {
			t.Fatalf("SaveCandidate calls = %d, want 1", f.store.saveCalls)
		}
	})

	t.Run("canceled during active version loader error", func(t *testing.T) {
		f := newServiceFixture(t)
		_, manifest := testActiveVersion(t, f, "canceled-loader")
		ctx, cancel := context.WithCancel(context.Background())
		store := &fakeVersionStoreWithLoader{
			fakeVersionStore: &fakeVersionStore{active: manifest},
			loadVersionFn: func(context.Context, string, string) (Version, error) {
				cancel()
				return Version{}, errors.New("ignored loader error")
			},
		}
		proposer := f.metadataProposer()
		deps := f.dependencies(proposer)
		deps.Store = store
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, deps)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, f.draft())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if store.activeCalls != 1 || store.loadVersionCalls != 1 ||
			proposer.calls != 0 || store.saveCalls != 0 {
			t.Fatalf("canceled loader calls active/load/proposer/save = %d/%d/%d/%d, want 1/1/0/0",
				store.activeCalls, store.loadVersionCalls, proposer.calls, store.saveCalls)
		}
	})

	t.Run("canceled before validate", func(t *testing.T) {
		f := newServiceFixture(t)
		candidate := testFinalizedServiceCandidate(t, f, "base")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, f.dependencies(f.metadataProposer()))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		if err := service.ValidateCandidate(ctx, candidate); !errors.Is(err, context.Canceled) {
			t.Fatalf("ValidateCandidate error = %v, want context.Canceled", err)
		}
		if f.store.activeCalls != 0 {
			t.Fatal("canceled ValidateCandidate touched store")
		}
	})
}

type gateServiceStore struct {
	events []string

	findReportsCalls  int
	findReportsFilter ReportFilter
	findReportsResult []EvaluationReport
	findReportsErr    error
	findReportsFn     func(context.Context, string, ReportFilter) ([]EvaluationReport, error)

	saveRawCalls int
	savedRaw     RunnerReport
	saveRawErr   error
	saveRawFn    func(context.Context, string, RunnerReport) error

	loadRawCalls int
	loadRawSHA   string
	loadRaw      RunnerReport
	loadRawErr   error
	loadRawFn    func(context.Context, string, string) (RunnerReport, error)

	saveReportCalls int
	savedReport     EvaluationReport
	saveReportErr   error
	saveReportFn    func(context.Context, string, EvaluationReport) error

	loadCandidateCalls int
	candidate          Candidate
	loadCandidateErr   error
	loadCandidateFn    func(context.Context, string, string) (Candidate, error)

	saveVersionCalls int
	savedVersion     Version
	saveVersionErr   error
	saveVersionFn    func(context.Context, string, Version) error
}

func (s *gateServiceStore) record(event string) {
	s.events = append(s.events, event)
}

func (s *gateServiceStore) Active(context.Context, string) (ActiveManifest, error) {
	return ActiveManifest{}, fmt.Errorf("%w: unexpected Active", ErrIO)
}

func (s *gateServiceStore) SaveCandidate(context.Context, string, Candidate) error {
	return fmt.Errorf("%w: unexpected SaveCandidate", ErrIO)
}

func (s *gateServiceStore) SaveRawReport(
	ctx context.Context,
	projectHash string,
	report RunnerReport,
) error {
	s.record("save_raw")
	s.saveRawCalls++
	s.savedRaw = report
	if s.saveRawFn != nil {
		return s.saveRawFn(ctx, projectHash, report)
	}
	return s.saveRawErr
}

func (s *gateServiceStore) LoadRawReport(
	ctx context.Context,
	projectHash, rawSHA256 string,
) (RunnerReport, error) {
	s.record("load_raw")
	s.loadRawCalls++
	s.loadRawSHA = rawSHA256
	if s.loadRawFn != nil {
		return s.loadRawFn(ctx, projectHash, rawSHA256)
	}
	return s.loadRaw, s.loadRawErr
}

func (s *gateServiceStore) SaveReport(
	ctx context.Context,
	projectHash string,
	report EvaluationReport,
) error {
	s.record("save_report")
	s.saveReportCalls++
	s.savedReport = report
	if s.saveReportFn != nil {
		return s.saveReportFn(ctx, projectHash, report)
	}
	return s.saveReportErr
}

func (s *gateServiceStore) SaveVersion(
	ctx context.Context,
	projectHash string,
	version Version,
) error {
	s.record("save_version")
	s.saveVersionCalls++
	s.savedVersion = version
	if s.saveVersionFn != nil {
		return s.saveVersionFn(ctx, projectHash, version)
	}
	return s.saveVersionErr
}

func (s *gateServiceStore) FindReports(
	ctx context.Context,
	projectHash string,
	filter ReportFilter,
) ([]EvaluationReport, error) {
	s.record("find_reports")
	s.findReportsCalls++
	s.findReportsFilter = filter
	if s.findReportsFn != nil {
		return s.findReportsFn(ctx, projectHash, filter)
	}
	return s.findReportsResult, s.findReportsErr
}

func (s *gateServiceStore) Publish(
	context.Context,
	string,
	string,
	string,
) (ActiveManifest, error) {
	return ActiveManifest{}, fmt.Errorf("%w: unexpected Publish", ErrIO)
}

func (s *gateServiceStore) Rollback(
	context.Context,
	string,
	string,
) (ActiveManifest, error) {
	return ActiveManifest{}, fmt.Errorf("%w: unexpected Rollback", ErrIO)
}

func (s *gateServiceStore) LoadCandidate(
	ctx context.Context,
	projectHash, candidateID string,
) (Candidate, error) {
	s.record("load_candidate")
	s.loadCandidateCalls++
	if s.loadCandidateFn != nil {
		return s.loadCandidateFn(ctx, projectHash, candidateID)
	}
	return s.candidate, s.loadCandidateErr
}

func gateTestPromotionForService(
	t *testing.T,
	projectHash string,
	caseCount, episodes int,
	armSuccesses func(caseIndex int) (b0, bPrev, candidate int),
) RunnerReport {
	t.Helper()
	report := gateTestReport(t, caseCount, episodes, armSuccesses)
	report.ProjectIDHash = projectHash
	gateTestRehash(t, &report)
	return report
}

func gateTestFinalForService(
	t *testing.T,
	projectHash, expectedVersionID string,
) RunnerReport {
	t.Helper()
	report := gateTestReport(t, 50, 5, func(i int) (int, int, int) {
		return gateTestB0Pattern[i%10], gateTestBPrevPattern[i%10], 5
	})
	report.Kind = ReportFinal
	report.ProjectIDHash = projectHash
	report.TargetVersionID = expectedVersionID
	report.Dataset.ID = "final-gate"
	report.Dataset.Role = DatasetFinal
	gateTestRehash(t, &report)
	return report
}

func gateTestPromotionAndCandidate(
	t *testing.T,
	projectHash string,
) (RunnerReport, Candidate) {
	t.Helper()
	report := gateTestPromotionForService(t, projectHash, 50, 5, func(i int) (int, int, int) {
		return gateTestB0Pattern[i%10], gateTestBPrevPattern[i%10], 5
	})
	rawCandidate := Candidate{
		SchemaVersion:         candidateSchemaVersion,
		ProjectIDHash:         projectHash,
		CreatedAt:             report.CreatedAt,
		ParentVersionID:       "base",
		ProposerModel:         testProposerModel,
		ProposerPromptVersion: testPromptVersion,
		ProposalRequestSHA256: testSHA256("gate-service-request"),
		EvidenceIDs:           []string{testEvidence1},
		Diagnosis:             "Reduce repeated verification mistakes",
		ExpectedEffect:        "Improve deterministic task completion",
		Artifacts: []Artifact{{
			Kind:    ArtifactPromptGuidance,
			Name:    promptGuidanceName,
			Content: testPromptGuidance,
		}},
		CandidateFingerprint: report.CandidateFingerprint,
	}
	candidate, err := FinalizeCandidate(rawCandidate)
	if err != nil {
		t.Fatalf("FinalizeCandidate fixture: %v", err)
	}
	if err := ValidateCandidate(candidate); err != nil {
		t.Fatalf("ValidateCandidate fixture: %v", err)
	}
	report.CandidateID = candidate.ID
	report.CandidateSHA256 = candidate.ContentSHA256
	gateTestRehash(t, &report)
	if err := ValidateRunnerReport(report); err != nil {
		t.Fatalf("ValidateRunnerReport fixture: %v", err)
	}
	return report, candidate
}

func gateTestService(
	t *testing.T,
	cfg Config,
	store VersionStore,
	killSwitch KillSwitch,
	clock Clock,
) *Service {
	t.Helper()
	cfg.Mode = ModeEvaluate
	service, err := NewService(
		cfg,
		testProjectID,
		ServiceDependencies{
			Store:      store,
			KillSwitch: killSwitch,
			Clock:      clock,
		},
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service
}

func TestNewService_NormalizesGatePolicyAliases(t *testing.T) {
	testCases := []struct {
		name string
		cfg  Config
	}{
		{
			name: "top-level aliases only",
			cfg: Config{
				Mode:               ModeEvaluate,
				TrustedRunnerIDs:   []string{" runner-safe ", "runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe", " verifier-safe "},
			},
		},
		{
			name: "gate aliases only",
			cfg: Config{
				Mode: ModeEvaluate,
				Gate: GatePolicy{
					TrustedRunnerIDs:   []string{"runner-safe", " runner-safe "},
					TrustedVerifierIDs: []string{" verifier-safe ", "verifier-safe"},
				},
			},
		},
		{
			name: "both aliases normalize identically",
			cfg: Config{
				Mode:               ModeEvaluate,
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
				Gate: GatePolicy{
					TrustedRunnerIDs:   []string{" runner-safe ", "runner-safe"},
					TrustedVerifierIDs: []string{"verifier-safe", " verifier-safe "},
				},
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			service, err := NewService(testCase.cfg, testProjectID, ServiceDependencies{})
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			if !reflect.DeepEqual(service.cfg.Gate.TrustedRunnerIDs, []string{"runner-safe"}) ||
				!reflect.DeepEqual(service.cfg.Gate.TrustedVerifierIDs, []string{"verifier-safe"}) {
				t.Fatalf(
					"normalized trusted lists = %v / %v",
					service.cfg.Gate.TrustedRunnerIDs,
					service.cfg.Gate.TrustedVerifierIDs,
				)
			}
			if service.cfg.Gate.MinCases != 50 ||
				service.cfg.Gate.EpisodesPerCase != 5 ||
				service.cfg.Gate.MinSuccessDelta != 0.05 ||
				service.cfg.Gate.Confidence != 0.95 ||
				service.cfg.Gate.BootstrapSamples != 1000 ||
				service.cfg.Gate.MaxTokenRatio != 1.25 ||
				service.cfg.Gate.MaxWallTimeRatio != 1.50 ||
				service.cfg.Gate.MaxToolCallsRatio != 1.25 {
				t.Fatalf("normalized gate defaults = %#v", service.cfg.Gate)
			}
			if got := GatePolicySHA256(service.cfg.Gate); got != gateTestTrustedPolicySHA {
				t.Fatalf("policy sha = %s, want %s", got, gateTestTrustedPolicySHA)
			}
		})
	}

	t.Run("conflicting non-empty aliases", func(t *testing.T) {
		_, err := NewService(
			Config{
				Mode:               ModeEvaluate,
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
				Gate: GatePolicy{
					TrustedRunnerIDs:   []string{"runner-other"},
					TrustedVerifierIDs: []string{"verifier-safe"},
				},
			},
			testProjectID,
			ServiceDependencies{},
		)
		requireErrorIs(t, err, ErrInvalidConfig)
	})

	t.Run("empty trusted lists remain valid", func(t *testing.T) {
		service, err := NewService(Config{Mode: ModeEvaluate}, testProjectID, ServiceDependencies{})
		if err != nil {
			t.Fatalf("NewService(empty trusted lists): %v", err)
		}
		if service.cfg.Gate.TrustedRunnerIDs == nil ||
			service.cfg.Gate.TrustedVerifierIDs == nil {
			t.Fatal("empty normalized trusted lists must be non-nil slices")
		}
		if len(service.cfg.Gate.TrustedRunnerIDs) != 0 ||
			len(service.cfg.Gate.TrustedVerifierIDs) != 0 {
			t.Fatalf("trusted lists = %v / %v, want empty", service.cfg.Gate.TrustedRunnerIDs, service.cfg.Gate.TrustedVerifierIDs)
		}
	})
}

func TestNewService_RejectsWeakerOrInvalidGatePolicy(t *testing.T) {
	longID := strings.Repeat("r", 129)
	testCases := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "min cases below minimum", mutate: func(cfg *Config) { cfg.Gate.MinCases = 49 }},
		{name: "min cases above maximum", mutate: func(cfg *Config) { cfg.Gate.MinCases = 10001 }},
		{name: "episodes below minimum", mutate: func(cfg *Config) { cfg.Gate.EpisodesPerCase = 4 }},
		{name: "episodes above maximum", mutate: func(cfg *Config) { cfg.Gate.EpisodesPerCase = 51 }},
		{name: "delta below minimum", mutate: func(cfg *Config) { cfg.Gate.MinSuccessDelta = 0.049 }},
		{name: "delta above maximum", mutate: func(cfg *Config) { cfg.Gate.MinSuccessDelta = 1.01 }},
		{name: "confidence below minimum", mutate: func(cfg *Config) { cfg.Gate.Confidence = 0.949 }},
		{name: "confidence equal to one", mutate: func(cfg *Config) { cfg.Gate.Confidence = 1 }},
		{name: "confidence NaN", mutate: func(cfg *Config) { cfg.Gate.Confidence = math.NaN() }},
		{name: "bootstrap below minimum", mutate: func(cfg *Config) { cfg.Gate.BootstrapSamples = 999 }},
		{name: "bootstrap above maximum", mutate: func(cfg *Config) { cfg.Gate.BootstrapSamples = 10001 }},
		{name: "token ratio above maximum", mutate: func(cfg *Config) { cfg.Gate.MaxTokenRatio = 1.251 }},
		{name: "wall ratio above maximum", mutate: func(cfg *Config) { cfg.Gate.MaxWallTimeRatio = 1.501 }},
		{name: "tool ratio above maximum", mutate: func(cfg *Config) { cfg.Gate.MaxToolCallsRatio = 1.251 }},
		{name: "token ratio negative", mutate: func(cfg *Config) { cfg.Gate.MaxTokenRatio = -0.1 }},
		{name: "runner id invalid", mutate: func(cfg *Config) { cfg.Gate.TrustedRunnerIDs = []string{"bad id"} }},
		{name: "runner id empty", mutate: func(cfg *Config) { cfg.TrustedRunnerIDs = []string{""} }},
		{name: "runner id too long", mutate: func(cfg *Config) { cfg.TrustedRunnerIDs = []string{longID} }},
		{name: "verifier id invalid", mutate: func(cfg *Config) { cfg.Gate.TrustedVerifierIDs = []string{"bad/verifier"} }},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			cfg := Config{Mode: ModeEvaluate}
			testCase.mutate(&cfg)
			_, err := NewService(cfg, testProjectID, ServiceDependencies{})
			requireErrorIs(t, err, ErrInvalidConfig)
		})
	}

	t.Run("invalid disabled config still fails validation", func(t *testing.T) {
		_, err := NewService(
			Config{Mode: ModeDisabled, Gate: GatePolicy{MinCases: 49}},
			testProjectID,
			ServiceDependencies{},
		)
		requireErrorIs(t, err, ErrInvalidConfig)
	})
}

func TestGateRawReport_PersistsDecisionAndCreatesVersionOnlyOnPromote(t *testing.T) {
	ctx := context.Background()
	projectHash := experience.HashProjectID(testProjectID)
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)

	t.Run("promotion promotes and creates content-addressed version", func(t *testing.T) {
		report, candidate := gateTestPromotionAndCandidate(t, projectHash)
		store := &gateServiceStore{
			loadRaw:   report,
			candidate: candidate,
		}
		killSwitch := &fakeKillSwitch{}
		clock := &fakeServiceClock{now: now}
		service := gateTestService(
			t,
			Config{
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
			},
			store,
			killSwitch,
			clock,
		)

		result, err := service.GateRawReport(ctx, report.ContentSHA256)
		if err != nil {
			t.Fatalf("GateRawReport: %v", err)
		}
		if result.Report.Decision.Decision != "promote" ||
			!reflect.DeepEqual(result.Report.Decision.ReasonCodes, []string{"ok"}) {
			t.Fatalf("gate decision = %#v", result.Report.Decision)
		}
		if result.VersionID == "" || result.VersionID != store.savedVersion.ID {
			t.Fatalf("VersionID = %q, saved version = %q", result.VersionID, store.savedVersion.ID)
		}
		if result.VersionID != versionIDPrefix+store.savedVersion.ContentSHA256 {
			t.Fatalf("VersionID = %q, want content-derived ID", result.VersionID)
		}
		if store.savedVersion.PromotionReportID != result.Report.ID ||
			store.savedVersion.PolicySHA256 != report.PolicySHA256 ||
			store.savedVersion.CandidateID != candidate.ID ||
			store.savedVersion.CandidateSHA256 != candidate.ContentSHA256 ||
			store.savedVersion.ParentVersionID != candidate.ParentVersionID ||
			!reflect.DeepEqual(store.savedVersion.CandidateFingerprint, candidate.CandidateFingerprint) {
			t.Fatalf("saved version references = %#v", store.savedVersion)
		}
		wantArtifacts := []ArtifactRef{{
			Kind:   candidate.Artifacts[0].Kind,
			Name:   candidate.Artifacts[0].Name,
			SHA256: candidate.Artifacts[0].SHA256,
			Size:   candidate.Artifacts[0].Size,
		}}
		if !reflect.DeepEqual(store.savedVersion.Artifacts, wantArtifacts) {
			t.Fatalf("version artifacts = %#v, want %#v", store.savedVersion.Artifacts, wantArtifacts)
		}
		if err := validateVersionObject(store.savedVersion); err != nil {
			t.Fatalf("saved version is invalid: %v", err)
		}
		wantEvents := []string{"load_raw", "save_report", "load_candidate", "save_version"}
		if !reflect.DeepEqual(store.events, wantEvents) {
			t.Fatalf("store events = %v, want %v", store.events, wantEvents)
		}
		if !reflect.DeepEqual(store.savedReport, result.Report) {
			t.Fatal("returned report differs from the persisted report")
		}
		if store.savedReport.ProjectIDHash != projectHash ||
			store.savedReport.RawSHA256 != report.ContentSHA256 ||
			store.savedReport.Decision.ReportSHA256 != report.ContentSHA256 ||
			store.savedReport.Decision.PolicySHA256 != gateTestTrustedPolicySHA {
			t.Fatalf("stored report references = %#v", store.savedReport)
		}

		wantVersion := store.savedVersion
		store.events = nil
		created, err := service.CreateVersion(ctx, result.Report)
		if err != nil {
			t.Fatalf("CreateVersion: %v", err)
		}
		if !reflect.DeepEqual(created, wantVersion) {
			t.Fatalf("created version = %#v, want %#v", created, wantVersion)
		}
		if !reflect.DeepEqual(store.events, []string{"load_candidate", "save_version"}) {
			t.Fatalf("CreateVersion store events = %v", store.events)
		}
	})

	t.Run("non-promotion persists report but creates no version", func(t *testing.T) {
		report, _ := gateTestPromotionAndCandidate(t, projectHash)
		for i := range report.Cases {
			report.Cases[i].B0.Successes = 1
			report.Cases[i].BPrev.Successes = 1
			report.Cases[i].Candidate.Successes = 1
		}
		gateTestRehash(t, &report)
		store := &gateServiceStore{loadRaw: report}
		service := gateTestService(
			t,
			Config{
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
			},
			store,
			&fakeKillSwitch{},
			&fakeServiceClock{now: now},
		)

		result, err := service.GateRawReport(ctx, report.ContentSHA256)
		if err != nil {
			t.Fatalf("GateRawReport: %v", err)
		}
		if result.Report.Decision.Decision != "inconclusive" ||
			!reflect.DeepEqual(result.Report.Decision.ReasonCodes, []string{"no_significant_improvement"}) {
			t.Fatalf("decision = %#v", result.Report.Decision)
		}
		if result.VersionID != "" || store.saveVersionCalls != 0 || store.loadCandidateCalls != 0 {
			t.Fatalf(
				"non-promotion version work = id %q load %d save %d",
				result.VersionID,
				store.loadCandidateCalls,
				store.saveVersionCalls,
			)
		}
		if !reflect.DeepEqual(store.events, []string{"load_raw", "save_report"}) {
			t.Fatalf("store events = %v, want [load_raw save_report]", store.events)
		}
		store.events = nil
		_, err = service.CreateVersion(ctx, result.Report)
		requireErrorIs(t, err, ErrGateNotPromoted)
		if len(store.events) != 0 {
			t.Fatalf("non-promoted CreateVersion touched store: %v", store.events)
		}
	})

	t.Run("final raw report is rejected before persistence", func(t *testing.T) {
		report := gateTestFinalForService(t, projectHash, versionIDPrefix+gateTestRepeatedHex("a"))
		store := &gateServiceStore{loadRaw: report}
		service := gateTestService(
			t,
			Config{
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
			},
			store,
			&fakeKillSwitch{},
			&fakeServiceClock{now: now},
		)

		result, err := service.GateRawReport(ctx, report.ContentSHA256)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if !reflect.DeepEqual(result, GateResult{}) {
			t.Fatalf("result = %#v, want zero", result)
		}
		if !reflect.DeepEqual(store.events, []string{"load_raw"}) {
			t.Fatalf("store events = %v, want [load_raw]", store.events)
		}
	})

	t.Run("mismatched candidate prevents version creation", func(t *testing.T) {
		report, candidate := gateTestPromotionAndCandidate(t, projectHash)
		candidate.Artifacts[0].Content = "Different but still valid guidance.\n"
		candidate, err := FinalizeCandidate(Candidate{
			SchemaVersion:         candidate.SchemaVersion,
			ProjectIDHash:         candidate.ProjectIDHash,
			CreatedAt:             candidate.CreatedAt,
			ParentVersionID:       candidate.ParentVersionID,
			ProposerModel:         candidate.ProposerModel,
			ProposerPromptVersion: candidate.ProposerPromptVersion,
			ProposalRequestSHA256: candidate.ProposalRequestSHA256,
			EvidenceIDs:           candidate.EvidenceIDs,
			Diagnosis:             candidate.Diagnosis,
			ExpectedEffect:        candidate.ExpectedEffect,
			Artifacts:             candidate.Artifacts,
			CandidateFingerprint:  candidate.CandidateFingerprint,
		})
		if err != nil {
			t.Fatalf("FinalizeCandidate mismatch: %v", err)
		}
		store := &gateServiceStore{
			loadRaw:   report,
			candidate: candidate,
		}
		service := gateTestService(
			t,
			Config{
				TrustedRunnerIDs:   []string{"runner-safe"},
				TrustedVerifierIDs: []string{"verifier-safe"},
			},
			store,
			&fakeKillSwitch{},
			&fakeServiceClock{now: now},
		)

		_, err = service.GateRawReport(ctx, report.ContentSHA256)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if store.saveVersionCalls != 0 {
			t.Fatalf("SaveVersion calls = %d, want 0", store.saveVersionCalls)
		}
	})
}

func TestGateService_PolicyMismatchRejectRoundTripsWithFileStore(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 8, 30, 0, 0, time.UTC)

	t.Run("GateRawReport", func(t *testing.T) {
		projectID := "project-l2-05-gate-policy-mismatch"
		projectHash := experience.HashProjectID(projectID)
		report, _ := gateTestPromotionAndCandidate(t, projectHash)
		store := NewFileVersionStore(t.TempDir())
		if err := store.SaveRawReport(ctx, projectHash, report); err != nil {
			t.Fatalf("SaveRawReport: %v", err)
		}
		cfg := Config{
			Mode:               ModeEvaluate,
			TrustedRunnerIDs:   []string{"runner-safe"},
			TrustedVerifierIDs: []string{"verifier-safe"},
			Gate:               GatePolicy{MinCases: 51},
		}
		normalized, err := normalizeEvolutionConfig(cfg)
		if err != nil {
			t.Fatalf("normalizeEvolutionConfig: %v", err)
		}
		service, err := NewService(
			cfg,
			projectID,
			ServiceDependencies{
				Store:      store,
				KillSwitch: &finalStaticKillSwitch{},
				Clock:      &finalStaticClock{now: now},
			},
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		result, err := service.GateRawReport(ctx, report.ContentSHA256)
		if err != nil {
			t.Fatalf("GateRawReport: %v", err)
		}
		if result.VersionID != "" {
			t.Fatalf("VersionID = %q, want empty for rejected policy mismatch", result.VersionID)
		}
		if result.Report.Decision.Decision != "reject" ||
			!reflect.DeepEqual(
				result.Report.Decision.ReasonCodes,
				[]string{"frozen_dependency_mismatch"},
			) {
			t.Fatalf("decision = %#v", result.Report.Decision)
		}
		if result.Report.Decision.PolicySHA256 != GatePolicySHA256(normalized.Gate) ||
			result.Report.Decision.PolicySHA256 == report.PolicySHA256 {
			t.Fatalf(
				"decision policy hash = %s, want local policy %s distinct from raw policy %s",
				result.Report.Decision.PolicySHA256,
				GatePolicySHA256(normalized.Gate),
				report.PolicySHA256,
			)
		}

		reports, err := store.FindReports(ctx, projectHash, ReportFilter{
			Kind:          ReportPromotion,
			CandidateID:   report.CandidateID,
			PolicySHA256:  report.PolicySHA256,
			DatasetSHA256: report.Dataset.SHA256,
		})
		if err != nil {
			t.Fatalf("FindReports: %v", err)
		}
		if len(reports) != 1 || !reflect.DeepEqual(reports[0], result.Report) {
			t.Fatalf("stored reports = %#v, want %#v", reports, result.Report)
		}
	})

	t.Run("ConfirmFinal", func(t *testing.T) {
		projectID := "project-l2-05-final-policy-mismatch"
		projectHash := experience.HashProjectID(projectID)
		expectedVersionID := versionIDPrefix + gateTestRepeatedHex("a")
		report := gateTestFinalForService(t, projectHash, expectedVersionID)
		store := NewFileVersionStore(t.TempDir())
		cfg := Config{
			Mode:               ModeEvaluate,
			TrustedRunnerIDs:   []string{"runner-safe"},
			TrustedVerifierIDs: []string{"verifier-safe"},
			Gate:               GatePolicy{MinCases: 51},
		}
		normalized, err := normalizeEvolutionConfig(cfg)
		if err != nil {
			t.Fatalf("normalizeEvolutionConfig: %v", err)
		}
		service, err := NewService(
			cfg,
			projectID,
			ServiceDependencies{
				Store:      store,
				KillSwitch: &finalStaticKillSwitch{},
				Clock:      &finalStaticClock{now: now},
			},
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		stored, err := service.ConfirmFinal(ctx, report, expectedVersionID)
		if err != nil {
			t.Fatalf("ConfirmFinal: %v", err)
		}
		if stored.Decision.Decision != "reject" ||
			!reflect.DeepEqual(
				stored.Decision.ReasonCodes,
				[]string{"frozen_dependency_mismatch"},
			) {
			t.Fatalf("decision = %#v", stored.Decision)
		}
		if stored.Decision.PolicySHA256 != GatePolicySHA256(normalized.Gate) ||
			stored.Decision.PolicySHA256 == report.PolicySHA256 {
			t.Fatalf(
				"decision policy hash = %s, want local policy %s distinct from raw policy %s",
				stored.Decision.PolicySHA256,
				GatePolicySHA256(normalized.Gate),
				report.PolicySHA256,
			)
		}

		fingerprint := report.CandidateFingerprint
		reports, err := store.FindReports(ctx, projectHash, ReportFilter{
			Kind:                 ReportFinal,
			CandidateID:          report.CandidateID,
			TargetVersionID:      expectedVersionID,
			PolicySHA256:         report.PolicySHA256,
			CandidateFingerprint: &fingerprint,
			DatasetSHA256:        report.Dataset.SHA256,
		})
		if err != nil {
			t.Fatalf("FindReports: %v", err)
		}
		if len(reports) != 1 || !reflect.DeepEqual(reports[0], stored) {
			t.Fatalf("stored reports = %#v, want %#v", reports, stored)
		}
	})
}

func TestFinalConfirmation_IsSingleUse(t *testing.T) {
	ctx := context.Background()
	projectID := "project-l2-05-final-single-use"
	projectHash := experience.HashProjectID(projectID)
	store := NewFileVersionStore(t.TempDir())
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	service, err := NewService(
		Config{
			Mode:               ModeEvaluate,
			TrustedRunnerIDs:   []string{"runner-safe"},
			TrustedVerifierIDs: []string{"verifier-safe"},
		},
		projectID,
		ServiceDependencies{
			Store:      store,
			KillSwitch: &fakeKillSwitch{},
			Clock:      &fakeServiceClock{now: now},
		},
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	expectedVersionID := versionIDPrefix + gateTestRepeatedHex("a")
	firstRaw := gateTestFinalForService(t, projectHash, expectedVersionID)
	first, err := service.ConfirmFinal(ctx, firstRaw, expectedVersionID)
	if err != nil {
		t.Fatalf("first ConfirmFinal: %v", err)
	}
	if first.Decision.Decision != "promote" {
		t.Fatalf("first decision = %q, want promote; reasons=%v", first.Decision.Decision, first.Decision.ReasonCodes)
	}

	secondRaw := cloneReport(firstRaw)
	secondRaw.CreatedAt = secondRaw.CreatedAt.Add(time.Minute)
	secondRaw.Cases[0].Candidate.MeanTokens = 110
	gateTestRehash(t, &secondRaw)
	if secondRaw.ContentSHA256 == firstRaw.ContentSHA256 {
		t.Fatal("second final fixture must have a distinct raw hash")
	}
	second, err := service.ConfirmFinal(ctx, secondRaw, expectedVersionID)
	if err != nil {
		t.Fatalf("repeated ConfirmFinal: %v", err)
	}
	if !reflect.DeepEqual(second, first) {
		t.Fatalf("repeated ConfirmFinal returned a new report:\nfirst=%#v\nsecond=%#v", first, second)
	}

	fingerprint := firstRaw.CandidateFingerprint
	reports, err := store.FindReports(ctx, projectHash, ReportFilter{
		Kind:                 ReportFinal,
		CandidateID:          firstRaw.CandidateID,
		TargetVersionID:      expectedVersionID,
		PolicySHA256:         firstRaw.PolicySHA256,
		CandidateFingerprint: &fingerprint,
		DatasetSHA256:        firstRaw.Dataset.SHA256,
	})
	if err != nil {
		t.Fatalf("FindReports: %v", err)
	}
	if len(reports) != 1 || !reflect.DeepEqual(reports[0], first) {
		t.Fatalf("stored final reports = %#v, want exactly first report", reports)
	}
	loadedRaw, err := store.LoadRawReport(ctx, projectHash, firstRaw.ContentSHA256)
	if err != nil {
		t.Fatalf("LoadRawReport(first): %v", err)
	}
	if !reflect.DeepEqual(loadedRaw, firstRaw) {
		t.Fatal("stored first raw report differs from submission")
	}
	if _, err := store.LoadRawReport(ctx, projectHash, secondRaw.ContentSHA256); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadRawReport(second) error = %v, want ErrNotFound", err)
	}
}

type finalFindBarrierStore struct {
	*FileVersionStore
	initialFindTokens chan struct{}
	arrived           chan struct{}
	release           chan struct{}
}

func (s *finalFindBarrierStore) FindReports(
	ctx context.Context,
	projectHash string,
	filter ReportFilter,
) ([]EvaluationReport, error) {
	reports, err := s.FileVersionStore.FindReports(ctx, projectHash, filter)
	select {
	case <-s.initialFindTokens:
		s.arrived <- struct{}{}
		<-s.release
	default:
	}
	return reports, err
}

type finalStaticClock struct {
	now time.Time
}

func (c *finalStaticClock) Now() time.Time {
	return c.now
}

type finalStaticKillSwitch struct{}

func (*finalStaticKillSwitch) Active() (bool, error) {
	return false, nil
}

func TestFinalConfirmation_ConcurrentSameKeyConvergesOnSingleReport(t *testing.T) {
	ctx := context.Background()
	projectID := "project-l2-05-final-single-use-concurrent"
	projectHash := experience.HashProjectID(projectID)
	fileStore := NewFileVersionStore(t.TempDir())
	barrier := &finalFindBarrierStore{
		FileVersionStore:  fileStore,
		initialFindTokens: make(chan struct{}, 2),
		arrived:           make(chan struct{}, 2),
		release:           make(chan struct{}, 2),
	}
	barrier.initialFindTokens <- struct{}{}
	barrier.initialFindTokens <- struct{}{}
	now := time.Date(2026, 12, 28, 9, 30, 0, 0, time.UTC)
	service, err := NewService(
		Config{
			Mode:               ModeEvaluate,
			TrustedRunnerIDs:   []string{"runner-safe"},
			TrustedVerifierIDs: []string{"verifier-safe"},
		},
		projectID,
		ServiceDependencies{
			Store:      barrier,
			KillSwitch: &finalStaticKillSwitch{},
			Clock:      &finalStaticClock{now: now},
		},
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	expectedVersionID := versionIDPrefix + gateTestRepeatedHex("a")
	firstRaw := gateTestFinalForService(t, projectHash, expectedVersionID)
	secondRaw := cloneReport(firstRaw)
	secondRaw.CreatedAt = secondRaw.CreatedAt.Add(time.Minute)
	secondRaw.Cases[0].Candidate.MeanTokens = 101
	gateTestRehash(t, &secondRaw)
	if secondRaw.ContentSHA256 == firstRaw.ContentSHA256 {
		t.Fatal("concurrent final fixtures must have distinct raw hashes")
	}

	type result struct {
		report EvaluationReport
		err    error
	}
	results := make(chan result, 2)
	for _, raw := range []RunnerReport{firstRaw, secondRaw} {
		raw := raw
		go func() {
			report, err := service.ConfirmFinal(ctx, raw, expectedVersionID)
			results <- result{report: report, err: err}
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-barrier.arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for both initial final lookups")
		}
	}

	var returned []EvaluationReport
	releasedSecond := false
	defer func() {
		if !releasedSecond {
			barrier.release <- struct{}{}
		}
	}()
	for i := 0; i < 2; i++ {
		barrier.release <- struct{}{}
		if i == 1 {
			releasedSecond = true
		}
		select {
		case got := <-results:
			if got.err != nil {
				t.Fatalf("ConfirmFinal: %v", got.err)
			}
			returned = append(returned, got.report)
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for concurrent ConfirmFinal calls")
		}
	}
	if returned[0].Decision.Decision != "promote" ||
		returned[1].Decision.Decision != "promote" {
		t.Fatalf("decisions = %q / %q, want promote", returned[0].Decision.Decision, returned[1].Decision.Decision)
	}
	if !reflect.DeepEqual(returned[0], returned[1]) {
		t.Fatalf(
			"concurrent ConfirmFinal returned different reports: first=%s raw=%s, second=%s raw=%s",
			returned[0].ID,
			returned[0].RawSHA256,
			returned[1].ID,
			returned[1].RawSHA256,
		)
	}

	fingerprint := firstRaw.CandidateFingerprint
	reports, err := fileStore.FindReports(ctx, projectHash, ReportFilter{
		Kind:                 ReportFinal,
		CandidateID:          firstRaw.CandidateID,
		TargetVersionID:      expectedVersionID,
		PolicySHA256:         firstRaw.PolicySHA256,
		CandidateFingerprint: &fingerprint,
		DatasetSHA256:        firstRaw.Dataset.SHA256,
	})
	if err != nil {
		t.Fatalf("FindReports: %v", err)
	}
	if len(reports) != 1 || !reflect.DeepEqual(reports[0], returned[0]) {
		t.Fatalf("stored final reports = %#v, want exactly %#v", reports, returned[0])
	}
}

func TestConfirmFinal_PersistsRawAndRecomputesDecision(t *testing.T) {
	ctx := context.Background()
	projectID := "project-l2-05-final-persist"
	projectHash := experience.HashProjectID(projectID)
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	expectedVersionID := versionIDPrefix + gateTestRepeatedHex("a")
	report := gateTestFinalForService(t, projectHash, expectedVersionID)
	report.Runner.Isolation = reportTestIsolation("runner-unverified", true)
	report.Runner.Isolation.Verified = false
	gateTestRehash(t, &report)

	store := &gateServiceStore{}
	service, err := NewService(
		Config{
			Mode:               ModeEvaluate,
			TrustedRunnerIDs:   []string{"runner-safe"},
			TrustedVerifierIDs: []string{"verifier-safe"},
		},
		projectID,
		ServiceDependencies{
			Store:      store,
			KillSwitch: &fakeKillSwitch{},
			Clock:      &fakeServiceClock{now: now},
		},
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	stored, err := service.ConfirmFinal(ctx, report, expectedVersionID)
	if err != nil {
		t.Fatalf("ConfirmFinal: %v", err)
	}
	if !reflect.DeepEqual(store.events, []string{"find_reports", "save_raw", "save_report"}) {
		t.Fatalf("store events = %v, want [find_reports save_raw save_report]", store.events)
	}
	filter := store.findReportsFilter
	if filter.Kind != ReportFinal ||
		filter.CandidateID != report.CandidateID ||
		filter.TargetVersionID != expectedVersionID ||
		filter.PolicySHA256 != report.PolicySHA256 ||
		filter.DatasetSHA256 != report.Dataset.SHA256 ||
		filter.CandidateFingerprint == nil ||
		!reflect.DeepEqual(*filter.CandidateFingerprint, report.CandidateFingerprint) {
		t.Fatalf("final uniqueness filter = %#v", filter)
	}
	if store.saveRawCalls != 1 || store.saveReportCalls != 1 {
		t.Fatalf(
			"store save calls raw/report = %d/%d, want 1/1",
			store.saveRawCalls,
			store.saveReportCalls,
		)
	}
	if !reflect.DeepEqual(store.savedRaw, report) {
		t.Fatal("saved raw report differs from submitted final")
	}
	if stored.SchemaVersion != versionStoreSchemaVersion ||
		stored.ProjectIDHash != projectHash ||
		stored.RawSHA256 != report.ContentSHA256 ||
		stored.CreatedAt != now ||
		!reflect.DeepEqual(stored.Raw, report) {
		t.Fatalf("stored report envelope = %#v", stored)
	}
	if stored.Decision.Decision != "reject" ||
		!reflect.DeepEqual(stored.Decision.ReasonCodes, []string{"isolation_unverified"}) ||
		stored.Decision.ReportSHA256 != report.ContentSHA256 ||
		stored.Decision.PolicySHA256 != gateTestTrustedPolicySHA ||
		stored.Decision.BootstrapSeed != gateTestSeedForHash(report.ContentSHA256) {
		t.Fatalf("stored decision = %#v", stored.Decision)
	}
	wantDecision := Decide(report, gateTestPolicy())
	if !reflect.DeepEqual(stored.Decision, wantDecision) {
		t.Fatalf("stored decision = %#v, want pure Decide %#v", stored.Decision, wantDecision)
	}
	if stored.Decision.ContentSHA256 != storeTestGateDecisionHash(t, stored.Decision) {
		t.Fatalf(
			"decision content sha = %s, want %s",
			stored.Decision.ContentSHA256,
			storeTestGateDecisionHash(t, stored.Decision),
		)
	}
	wantID := evaluationReportIDPrefix + reportTestSHA256(
		report.ContentSHA256+storeReportIDHashSeparator+stored.Decision.ContentSHA256,
	)
	if stored.ID != wantID {
		t.Fatalf("stored report ID = %s, want %s", stored.ID, wantID)
	}
	if stored.ContentSHA256 != storeTestEvaluationReportHash(t, stored) {
		t.Fatalf(
			"stored report content sha = %s, want %s",
			stored.ContentSHA256,
			storeTestEvaluationReportHash(t, stored),
		)
	}
	if !reflect.DeepEqual(store.savedReport, stored) {
		t.Fatal("returned report differs from persisted report")
	}
}

func gateTestSeedForHash(rawSHA string) uint64 {
	if len(rawSHA) < 8 {
		return 1
	}
	seed := uint64(rawSHA[0])<<56 |
		uint64(rawSHA[1])<<48 |
		uint64(rawSHA[2])<<40 |
		uint64(rawSHA[3])<<32 |
		uint64(rawSHA[4])<<24 |
		uint64(rawSHA[5])<<16 |
		uint64(rawSHA[6])<<8 |
		uint64(rawSHA[7])
	if seed == 0 {
		return 1
	}
	return seed
}

func TestGateRawReport_RespectsGuardsAndSanitizesErrors(t *testing.T) {
	ctx := context.Background()
	projectHash := experience.HashProjectID(testProjectID)
	report, _ := gateTestPromotionAndCandidate(t, projectHash)
	policyConfig := Config{
		Mode:               ModeEvaluate,
		TrustedRunnerIDs:   []string{"runner-safe"},
		TrustedVerifierIDs: []string{"verifier-safe"},
	}
	now := time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC)

	t.Run("nil context", func(t *testing.T) {
		store := &gateServiceStore{loadRaw: report}
		service := gateTestService(t, policyConfig, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.GateRawReport(nil, report.ContentSHA256)
		requireErrorIs(t, err, ErrInvalidConfig)
		if len(store.events) != 0 {
			t.Fatalf("nil context touched store: %v", store.events)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		store := &gateServiceStore{loadRaw: report}
		killSwitch := &fakeKillSwitch{}
		service := gateTestService(t, policyConfig, store, killSwitch, &fakeServiceClock{now: now})
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := service.GateRawReport(canceled, report.ContentSHA256)
		requireErrorIs(t, err, context.Canceled)
		if len(store.events) != 0 || killSwitch.calls != 0 {
			t.Fatalf("canceled gate touched dependencies: store=%v kill=%d", store.events, killSwitch.calls)
		}
	})

	t.Run("disabled mode has no dependencies", func(t *testing.T) {
		service, err := NewService(Config{Mode: ModeDisabled}, testProjectID, ServiceDependencies{})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.GateRawReport(ctx, report.ContentSHA256)
		requireErrorIs(t, err, ErrDisabled)
	})

	t.Run("missing dependencies", func(t *testing.T) {
		for _, deps := range []ServiceDependencies{
			{KillSwitch: &fakeKillSwitch{}, Clock: &fakeServiceClock{now: now}},
			{Store: &gateServiceStore{}, Clock: &fakeServiceClock{now: now}},
			{Store: &gateServiceStore{}, KillSwitch: &fakeKillSwitch{}},
		} {
			service, err := NewService(policyConfig, testProjectID, deps)
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.GateRawReport(ctx, report.ContentSHA256)
			requireErrorIs(t, err, ErrInvalidConfig)
		}
	})

	t.Run("kill switch before raw load", func(t *testing.T) {
		store := &gateServiceStore{loadRaw: report}
		service := gateTestService(
			t,
			policyConfig,
			store,
			&fakeKillSwitch{active: true},
			&fakeServiceClock{now: now},
		)
		_, err := service.GateRawReport(ctx, report.ContentSHA256)
		requireErrorIs(t, err, ErrKillSwitch)
		if len(store.events) != 0 {
			t.Fatalf("active kill switch touched store: %v", store.events)
		}
	})

	t.Run("store load errors are sanitized", func(t *testing.T) {
		secret := "raw-gate-store-detail"
		for _, testCase := range []struct {
			name string
			err  error
			want error
		}{
			{name: "known", err: fmt.Errorf("%s: %w", secret, ErrStoreBusy), want: ErrStoreBusy},
			{name: "unknown", err: errors.New(secret), want: ErrIO},
		} {
			t.Run(testCase.name, func(t *testing.T) {
				store := &gateServiceStore{
					loadRawFn: func(context.Context, string, string) (RunnerReport, error) {
						return RunnerReport{}, testCase.err
					},
				}
				service := gateTestService(t, policyConfig, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
				_, err := service.GateRawReport(ctx, report.ContentSHA256)
				requireErrorIs(t, err, testCase.want)
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("store error leaked detail: %v", err)
				}
				if !reflect.DeepEqual(store.events, []string{"load_raw"}) {
					t.Fatalf("store events = %v", store.events)
				}
			})
		}
	})

	t.Run("store cancellation wins over error", func(t *testing.T) {
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &gateServiceStore{
			loadRawFn: func(context.Context, string, string) (RunnerReport, error) {
				cancel()
				return RunnerReport{}, errors.New("ignored load error")
			},
		}
		service := gateTestService(t, policyConfig, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.GateRawReport(canceled, report.ContentSHA256)
		requireErrorIs(t, err, context.Canceled)
	})

	t.Run("kill switch rechecked before report save", func(t *testing.T) {
		store := &gateServiceStore{loadRaw: report}
		killSwitch := &fakeKillSwitch{}
		killSwitch.onCall = func(call int) {
			killSwitch.active = call >= 2
		}
		service := gateTestService(t, policyConfig, store, killSwitch, &fakeServiceClock{now: now})
		_, err := service.GateRawReport(ctx, report.ContentSHA256)
		requireErrorIs(t, err, ErrKillSwitch)
		if !reflect.DeepEqual(store.events, []string{"load_raw"}) {
			t.Fatalf("store events = %v, want [load_raw]", store.events)
		}
	})

	t.Run("post-save cancellation prevents version creation", func(t *testing.T) {
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &gateServiceStore{
			loadRaw: report,
			saveReportFn: func(context.Context, string, EvaluationReport) error {
				cancel()
				return errors.New("ignored save error")
			},
		}
		service := gateTestService(t, policyConfig, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.GateRawReport(canceled, report.ContentSHA256)
		requireErrorIs(t, err, context.Canceled)
		if !reflect.DeepEqual(store.events, []string{"load_raw", "save_report"}) {
			t.Fatalf("store events = %v, want [load_raw save_report]", store.events)
		}
	})
}

func TestConfirmFinal_RespectsGuardsAndSanitizesErrors(t *testing.T) {
	ctx := context.Background()
	projectID := "project-l2-05-final-guards"
	projectHash := experience.HashProjectID(projectID)
	expectedVersionID := versionIDPrefix + gateTestRepeatedHex("a")
	report := gateTestFinalForService(t, projectHash, expectedVersionID)
	policyConfig := Config{
		TrustedRunnerIDs:   []string{"runner-safe"},
		TrustedVerifierIDs: []string{"verifier-safe"},
	}
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	newService := func(
		t *testing.T,
		store VersionStore,
		killSwitch KillSwitch,
		clock Clock,
	) *Service {
		t.Helper()
		cfg := policyConfig
		cfg.Mode = ModeEvaluate
		service, err := NewService(
			cfg,
			projectID,
			ServiceDependencies{Store: store, KillSwitch: killSwitch, Clock: clock},
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		return service
	}

	t.Run("nil context", func(t *testing.T) {
		store := &gateServiceStore{}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.ConfirmFinal(nil, report, expectedVersionID)
		requireErrorIs(t, err, ErrInvalidConfig)
		if len(store.events) != 0 {
			t.Fatalf("nil context touched store: %v", store.events)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		store := &gateServiceStore{}
		killSwitch := &fakeKillSwitch{}
		service := newService(t, store, killSwitch, &fakeServiceClock{now: now})
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := service.ConfirmFinal(canceled, report, expectedVersionID)
		requireErrorIs(t, err, context.Canceled)
		if len(store.events) != 0 || killSwitch.calls != 0 {
			t.Fatalf("canceled final touched dependencies: store=%v kill=%d", store.events, killSwitch.calls)
		}
	})

	t.Run("disabled mode has no dependencies", func(t *testing.T) {
		service, err := NewService(Config{Mode: ModeDisabled}, projectID, ServiceDependencies{})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.ConfirmFinal(ctx, report, expectedVersionID)
		requireErrorIs(t, err, ErrDisabled)
	})

	t.Run("missing dependencies", func(t *testing.T) {
		for _, deps := range []ServiceDependencies{
			{KillSwitch: &fakeKillSwitch{}, Clock: &fakeServiceClock{now: now}},
			{Store: &gateServiceStore{}, Clock: &fakeServiceClock{now: now}},
			{Store: &gateServiceStore{}, KillSwitch: &fakeKillSwitch{}},
		} {
			cfg := policyConfig
			cfg.Mode = ModeEvaluate
			service, err := NewService(cfg, projectID, deps)
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = service.ConfirmFinal(ctx, report, expectedVersionID)
			requireErrorIs(t, err, ErrInvalidConfig)
		}
	})

	t.Run("kill switch before lookup", func(t *testing.T) {
		store := &gateServiceStore{}
		service := newService(
			t,
			store,
			&fakeKillSwitch{active: true},
			&fakeServiceClock{now: now},
		)
		_, err := service.ConfirmFinal(ctx, report, expectedVersionID)
		requireErrorIs(t, err, ErrKillSwitch)
		if len(store.events) != 0 {
			t.Fatalf("active kill switch touched store: %v", store.events)
		}
	})

	t.Run("kind and target are validated", func(t *testing.T) {
		store := &gateServiceStore{}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.ConfirmFinal(ctx, report, versionIDPrefix+gateTestRepeatedHex("b"))
		requireErrorIs(t, err, ErrInvalidCandidate)
		if len(store.events) != 0 {
			t.Fatalf("target mismatch touched store: %v", store.events)
		}

		promotion := cloneReport(report)
		promotion.Kind = ReportPromotion
		promotion.TargetVersionID = ""
		promotion.Dataset.Role = DatasetPromo
		gateTestRehash(t, &promotion)
		_, err = service.ConfirmFinal(ctx, promotion, expectedVersionID)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if len(store.events) != 0 {
			t.Fatalf("promotion raw touched store: %v", store.events)
		}
	})

	t.Run("find errors are sanitized", func(t *testing.T) {
		secret := "final-find-detail"
		store := &gateServiceStore{
			findReportsFn: func(context.Context, string, ReportFilter) ([]EvaluationReport, error) {
				return nil, fmt.Errorf("%s: %w", secret, ErrCorruptStore)
			},
		}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.ConfirmFinal(ctx, report, expectedVersionID)
		requireErrorIs(t, err, ErrCorruptStore)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("find error leaked detail: %v", err)
		}
		if !reflect.DeepEqual(store.events, []string{"find_reports"}) {
			t.Fatalf("store events = %v", store.events)
		}
	})

	t.Run("find cancellation wins over error", func(t *testing.T) {
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &gateServiceStore{
			findReportsFn: func(context.Context, string, ReportFilter) ([]EvaluationReport, error) {
				cancel()
				return nil, errors.New("ignored find error")
			},
		}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.ConfirmFinal(canceled, report, expectedVersionID)
		requireErrorIs(t, err, context.Canceled)
	})

	t.Run("save raw errors are sanitized", func(t *testing.T) {
		secret := "final-save-raw-detail"
		store := &gateServiceStore{
			saveRawFn: func(context.Context, string, RunnerReport) error {
				return fmt.Errorf("%s: %w", secret, ErrStoreBusy)
			},
		}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.ConfirmFinal(ctx, report, expectedVersionID)
		requireErrorIs(t, err, ErrStoreBusy)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("save raw error leaked detail: %v", err)
		}
		if !reflect.DeepEqual(store.events, []string{"find_reports", "save_raw"}) {
			t.Fatalf("store events = %v", store.events)
		}
	})

	t.Run("kill switch rechecked before raw save", func(t *testing.T) {
		store := &gateServiceStore{}
		killSwitch := &fakeKillSwitch{}
		killSwitch.onCall = func(call int) {
			killSwitch.active = call >= 2
		}
		service := newService(t, store, killSwitch, &fakeServiceClock{now: now})
		_, err := service.ConfirmFinal(ctx, report, expectedVersionID)
		requireErrorIs(t, err, ErrKillSwitch)
		if !reflect.DeepEqual(store.events, []string{"find_reports"}) {
			t.Fatalf("store events = %v, want [find_reports]", store.events)
		}
	})

	t.Run("post-raw cancellation prevents report save", func(t *testing.T) {
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &gateServiceStore{
			saveRawFn: func(context.Context, string, RunnerReport) error {
				cancel()
				return errors.New("ignored raw error")
			},
		}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.ConfirmFinal(canceled, report, expectedVersionID)
		requireErrorIs(t, err, context.Canceled)
		if !reflect.DeepEqual(store.events, []string{"find_reports", "save_raw"}) {
			t.Fatalf("store events = %v, want [find_reports save_raw]", store.events)
		}
	})

	t.Run("save report errors are sanitized", func(t *testing.T) {
		secret := "final-save-report-detail"
		store := &gateServiceStore{
			saveReportFn: func(context.Context, string, EvaluationReport) error {
				return fmt.Errorf("%s: %w", secret, ErrCorruptStore)
			},
		}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err := service.ConfirmFinal(ctx, report, expectedVersionID)
		requireErrorIs(t, err, ErrCorruptStore)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("save report error leaked detail: %v", err)
		}
		if !reflect.DeepEqual(store.events, []string{"find_reports", "save_raw", "save_report"}) {
			t.Fatalf("store events = %v", store.events)
		}
	})

	t.Run("same-key conflict requery returns existing report", func(t *testing.T) {
		stored, err := newGateEvaluationReport(
			projectHash,
			report,
			Decide(report, gateTestPolicy()),
			now,
		)
		if err != nil {
			t.Fatalf("newGateEvaluationReport: %v", err)
		}
		findCalls := 0
		store := &gateServiceStore{
			findReportsFn: func(
				_ context.Context,
				_ string,
				_ ReportFilter,
			) ([]EvaluationReport, error) {
				findCalls++
				if findCalls == 1 {
					return nil, nil
				}
				return []EvaluationReport{stored}, nil
			},
			saveReportFn: func(context.Context, string, EvaluationReport) error {
				return fmt.Errorf("same-key conflict detail: %w", ErrIDConflict)
			},
		}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		got, err := service.ConfirmFinal(ctx, report, expectedVersionID)
		if err != nil {
			t.Fatalf("ConfirmFinal: %v", err)
		}
		if !reflect.DeepEqual(got, stored) {
			t.Fatalf("ConfirmFinal = %#v, want existing %#v", got, stored)
		}
		wantEvents := []string{"find_reports", "save_raw", "save_report", "find_reports"}
		if !reflect.DeepEqual(store.events, wantEvents) {
			t.Fatalf("store events = %v, want %v", store.events, wantEvents)
		}
	})

	t.Run("same-key conflict requery rejects duplicates", func(t *testing.T) {
		stored, err := newGateEvaluationReport(
			projectHash,
			report,
			Decide(report, gateTestPolicy()),
			now,
		)
		if err != nil {
			t.Fatalf("newGateEvaluationReport: %v", err)
		}
		findCalls := 0
		store := &gateServiceStore{
			findReportsFn: func(
				_ context.Context,
				_ string,
				_ ReportFilter,
			) ([]EvaluationReport, error) {
				findCalls++
				if findCalls == 1 {
					return nil, nil
				}
				return []EvaluationReport{stored, stored}, nil
			},
			saveReportFn: func(context.Context, string, EvaluationReport) error {
				return ErrIDConflict
			},
		}
		service := newService(t, store, &fakeKillSwitch{}, &fakeServiceClock{now: now})
		_, err = service.ConfirmFinal(ctx, report, expectedVersionID)
		requireErrorIs(t, err, ErrCorruptStore)
		wantEvents := []string{"find_reports", "save_raw", "save_report", "find_reports"}
		if !reflect.DeepEqual(store.events, wantEvents) {
			t.Fatalf("store events = %v, want %v", store.events, wantEvents)
		}
	})
}
