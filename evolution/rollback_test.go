package evolution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"zoomClient/experience"
)

type rollbackTestStore struct {
	*staleStore

	rollbackCalls  int
	rollbackArgs   []string
	rollbackResult ActiveManifest
	rollbackErr    error
	rollbackFn     func(
		ctx context.Context,
		projectHash, expectedActiveVersionID string,
		call int,
	) (ActiveManifest, error)

	activeFn func(
		ctx context.Context,
		projectHash string,
		call int,
	) (ActiveManifest, error)
	loadVersionFn func(
		ctx context.Context,
		projectHash, versionID string,
		call int,
	) (Version, error)
	findReportsFn func(
		ctx context.Context,
		projectHash string,
		filter ReportFilter,
		call int,
	) ([]EvaluationReport, error)
	findReportsHookCalls int
}

func (s *rollbackTestStore) Active(
	ctx context.Context,
	projectHash string,
) (ActiveManifest, error) {
	if s.activeFn != nil {
		if err := checkExecutionContext(ctx); err != nil {
			return ActiveManifest{}, err
		}
		s.staleStore.activeCalls++
		return s.activeFn(ctx, projectHash, s.staleStore.activeCalls)
	}
	return s.staleStore.Active(ctx, projectHash)
}

func (s *rollbackTestStore) LoadVersion(
	ctx context.Context,
	projectHash, versionID string,
) (Version, error) {
	if s.loadVersionFn != nil {
		if err := checkExecutionContext(ctx); err != nil {
			return Version{}, err
		}
		s.staleStore.loadVersionCalls++
		return s.loadVersionFn(
			ctx,
			projectHash,
			versionID,
			s.staleStore.loadVersionCalls,
		)
	}
	return s.staleStore.LoadVersion(ctx, projectHash, versionID)
}

func (s *rollbackTestStore) FindReports(
	ctx context.Context,
	projectHash string,
	filter ReportFilter,
) ([]EvaluationReport, error) {
	if s.findReportsFn != nil {
		if err := checkExecutionContext(ctx); err != nil {
			return nil, err
		}
		s.findReportsHookCalls++
		return s.findReportsFn(
			ctx,
			projectHash,
			filter,
			s.findReportsHookCalls,
		)
	}
	return s.staleStore.FindReports(ctx, projectHash, filter)
}

func (s *rollbackTestStore) Rollback(
	ctx context.Context,
	projectHash, expectedActiveVersionID string,
) (ActiveManifest, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	s.rollbackCalls++
	s.rollbackArgs = []string{projectHash, expectedActiveVersionID}
	if s.rollbackFn != nil {
		return s.rollbackFn(
			ctx,
			projectHash,
			expectedActiveVersionID,
			s.rollbackCalls,
		)
	}
	if s.rollbackErr != nil {
		return ActiveManifest{}, s.rollbackErr
	}
	s.staleStore.active = s.rollbackResult
	s.staleStore.activeErr = nil
	return s.rollbackResult, nil
}

func newRollbackTestHarness(
	t *testing.T,
	f *serviceFixture,
	target staleGraph,
) (*rollbackTestStore, *Service) {
	t.Helper()
	store := newStaleStore()
	store.versions[target.version.ID] = target.version
	store.candidate = target.candidate
	store.findReportsResult = []EvaluationReport{
		target.promotion,
		target.final,
	}

	_, active := testActiveVersion(t, f, "rollback-active")
	active.Generation = 2
	active.PreviousGoodVersionID = target.version.ID
	active.Dependencies = target.dependencies()
	active.Dependencies.PromotionReportSHA256 = testSHA256("active-promotion-report")
	active.Dependencies.FinalReportSHA256 = testSHA256("active-final-report")
	active = staleRehashActive(t, active)
	store.active = active
	store.activeErr = nil

	result := active
	result.Generation = active.Generation + 1
	result.ActiveVersionID = target.version.ID
	result.PreviousGoodVersionID = ""
	if target.version.ParentVersionID != storeBaseParentVersionID {
		result.PreviousGoodVersionID = target.version.ParentVersionID
	}
	result.Dependencies = target.dependencies()
	result.UpdatedAt = active.UpdatedAt.Add(time.Minute)
	result = staleRehashActive(t, result)

	wrapped := &rollbackTestStore{
		staleStore:     store,
		rollbackResult: result,
	}
	f.killSwitch.calls = 0
	f.reader.modeCalls = 0
	f.reader.getCalls = 0
	f.baseSource.calls = 0
	f.clock.calls = 0
	return wrapped, newStaleService(t, f, wrapped, f.baseSource)
}

func newRollbackTestServiceWithPolicy(
	t *testing.T,
	f *serviceFixture,
	store VersionStore,
	policy GatePolicy,
) *Service {
	t.Helper()
	deps := f.dependencies(nil)
	deps.Store = store
	service, err := NewService(
		Config{Mode: ModeEvaluate, Gate: policy},
		testProjectID,
		deps,
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service
}

func newRollbackModeService(
	t *testing.T,
	f *serviceFixture,
	store VersionStore,
	mode Mode,
) *Service {
	t.Helper()
	deps := f.dependencies(nil)
	deps.Store = store
	deps.BaseAssets = f.baseSource
	service, err := NewService(
		Config{Mode: mode, Gate: gateTestPolicy()},
		testProjectID,
		deps,
	)
	if err != nil {
		t.Fatalf("NewService(%q): %v", mode, err)
	}
	return service
}

func newRollbackFileService(
	t *testing.T,
	f *serviceFixture,
	store VersionStore,
	dataRoot string,
) *Service {
	t.Helper()
	deps := f.dependencies(nil)
	deps.Store = store
	deps.BaseAssets = f.baseSource
	deps.KillSwitch = NewFileKillSwitch(dataRoot)
	service, err := NewService(
		Config{Mode: ModeEvaluate, Gate: gateTestPolicy()},
		testProjectID,
		deps,
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service
}

func requireRollbackBlocked(
	t *testing.T,
	store *rollbackTestStore,
	before ActiveManifest,
	err, want error,
) {
	t.Helper()
	requireErrorIs(t, err, want)
	if store.rollbackCalls != 0 {
		t.Fatalf("store.Rollback calls = %d, want 0", store.rollbackCalls)
	}
	if !reflect.DeepEqual(store.active, before) {
		t.Fatal("blocked Rollback mutated active manifest")
	}
}

func requireRollbackNoLeak(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, secret := range secrets {
		if secret != "" && strings.Contains(err.Error(), secret) {
			t.Fatalf("Rollback leaked detail %q: %v", secret, err)
		}
	}
}

func requireRollbackArgs(
	t *testing.T,
	store *rollbackTestStore,
	want ...string,
) {
	t.Helper()
	if store.rollbackCalls != 1 {
		t.Fatalf("store.Rollback calls = %d, want 1", store.rollbackCalls)
	}
	if !reflect.DeepEqual(store.rollbackArgs, want) {
		t.Fatalf("store.Rollback args = %v, want %v", store.rollbackArgs, want)
	}
}

func TestKillSwitch_BlocksForwardMutationsAndAllowsRecoveryRollback(t *testing.T) {
	ctx := context.Background()

	assertBlocked := func(
		t *testing.T,
		f *serviceFixture,
		err error,
		proposerCalls int,
	) {
		t.Helper()
		requireErrorIs(t, err, ErrKillSwitch)
		if f.store.activeCalls != 0 || f.store.saveCalls != 0 ||
			proposerCalls != 0 || f.reader.getCalls != 0 ||
			f.baseSource.calls != 0 || f.devSource.calls != 0 ||
			f.clock.calls != 0 {
			t.Fatalf(
				"active kill switch allowed mutation dependencies: "+
					"active=%d save=%d proposer=%d get=%d base=%d dev=%d clock=%d",
				f.store.activeCalls,
				f.store.saveCalls,
				proposerCalls,
				f.reader.getCalls,
				f.baseSource.calls,
				f.devSource.calls,
				f.clock.calls,
			)
		}
		if f.killSwitch.calls != 1 {
			t.Fatalf("kill switch calls = %d, want 1", f.killSwitch.calls)
		}
	}

	t.Run("Propose", func(t *testing.T) {
		f := newServiceFixture(t)
		f.killSwitch.active = true
		proposer := f.metadataProposer()
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(proposer),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Propose(ctx, ProposalDraft{})
		assertBlocked(t, f, err, proposer.calls)
	})

	t.Run("ValidateCandidate", func(t *testing.T) {
		f := newServiceFixture(t)
		f.killSwitch.active = true
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(&fakeServiceProposer{}),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		err = service.ValidateCandidate(ctx, Candidate{})
		assertBlocked(t, f, err, 0)
	})

	t.Run("ImportReport", func(t *testing.T) {
		f := newServiceFixture(t)
		f.killSwitch.active = true
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(&fakeServiceProposer{}),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.ImportReport(ctx, RunnerReport{})
		assertBlocked(t, f, err, 0)
	})

	t.Run("GateRawReport", func(t *testing.T) {
		f := newServiceFixture(t)
		f.killSwitch.active = true
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(&fakeServiceProposer{}),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.GateRawReport(ctx, "bad")
		assertBlocked(t, f, err, 0)
	})

	t.Run("ConfirmFinal", func(t *testing.T) {
		f := newServiceFixture(t)
		f.killSwitch.active = true
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(&fakeServiceProposer{}),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.ConfirmFinal(ctx, RunnerReport{}, "bad")
		assertBlocked(t, f, err, 0)
	})

	t.Run("Publish", func(t *testing.T) {
		f := newServiceFixture(t)
		f.killSwitch.active = true
		service, err := NewService(
			Config{Mode: ModeEvaluate},
			testProjectID,
			f.dependencies(&fakeServiceProposer{}),
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		_, err = service.Publish(ctx, "bad", "bad", "bad")
		assertBlocked(t, f, err, 0)
	})

	t.Run("allows recovery Rollback", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		f.killSwitch.active = true
		active := store.active

		got, err := service.Rollback(
			ctx,
			active.ActiveVersionID,
			graph.version.ID,
		)
		if err != nil {
			t.Fatalf("Rollback: %v", err)
		}
		if !reflect.DeepEqual(got, store.rollbackResult) {
			t.Fatalf("Rollback manifest = %#v, want %#v", got, store.rollbackResult)
		}
		requireRollbackArgs(
			t,
			store,
			f.projectHash,
			active.ActiveVersionID,
		)
		if f.killSwitch.calls != 2 {
			t.Fatalf("kill switch calls = %d, want 2", f.killSwitch.calls)
		}
		if f.reader.modeCalls != 0 || f.reader.getCalls != 1 ||
			f.clock.calls != 1 {
			t.Fatalf(
				"recovery rollback L1 calls mode/get/clock=%d/%d/%d, want 0/1/1",
				f.reader.modeCalls,
				f.reader.getCalls,
				f.clock.calls,
			)
		}
	})
}

func TestRollback_PublishesChildAndRollsBackRealFileStore(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	store := NewFileVersionStore(t.TempDir())
	dataRoot := t.TempDir()
	service := newRollbackFileService(t, f, store, dataRoot)

	v1 := newStaleGraph(t, f, storeBaseParentVersionID)
	saveStaleGraphToFileStore(t, ctx, f, store, v1)
	manifest1, err := service.Publish(
		ctx,
		v1.version.ID,
		storeBaseParentVersionID,
		v1.version.ID,
	)
	if err != nil {
		t.Fatalf("Publish V1: %v", err)
	}
	if manifest1.Generation != 1 ||
		manifest1.ActiveVersionID != v1.version.ID ||
		manifest1.PreviousGoodVersionID != "" {
		t.Fatalf("V1 manifest = %#v", manifest1)
	}

	v2 := newStaleGraph(t, f, v1.version.ID)
	saveStaleGraphToFileStore(t, ctx, f, store, v2)
	requireFreshStale(t, service, ctx, v2.version.ID)

	manifest2, err := service.Publish(
		ctx,
		v2.version.ID,
		v1.version.ID,
		v2.version.ID,
	)
	if err != nil {
		t.Fatalf("Publish V2: %v", err)
	}
	if manifest2.Generation != 2 ||
		manifest2.ActiveVersionID != v2.version.ID ||
		manifest2.PreviousGoodVersionID != v1.version.ID {
		t.Fatalf("V2 manifest = %#v", manifest2)
	}
	requireFreshStale(t, service, ctx, v1.version.ID)

	flagPath := filepath.Join(dataRoot, killSwitchTestFlagName)
	if err := os.WriteFile(flagPath, []byte("active"), 0o600); err != nil {
		t.Fatalf("write kill switch: %v", err)
	}

	got, err := service.Rollback(
		ctx,
		manifest2.ActiveVersionID,
		v1.version.ID,
	)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if got.Generation != 3 ||
		got.ActiveVersionID != v1.version.ID ||
		got.PreviousGoodVersionID != "" ||
		!reflect.DeepEqual(got.Dependencies, v1.dependencies()) {
		t.Fatalf("rolled-back manifest = %#v", got)
	}

	active, err := store.Active(ctx, f.projectHash)
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if !reflect.DeepEqual(active, got) {
		t.Fatalf("stored active = %#v, want %#v", active, got)
	}

	flagData, err := os.ReadFile(flagPath)
	if err != nil {
		t.Fatalf("kill switch file was removed: %v", err)
	}
	if string(flagData) != "active" {
		t.Fatalf("kill switch contents = %q, want active", flagData)
	}

	loadedVersion, err := store.LoadVersion(ctx, f.projectHash, v2.version.ID)
	if err != nil {
		t.Fatalf("V2 version object removed: %v", err)
	}
	if !reflect.DeepEqual(loadedVersion, v2.version) {
		t.Fatalf("V2 version object = %#v, want %#v", loadedVersion, v2.version)
	}
	loadedCandidate, err := store.LoadCandidate(
		ctx,
		f.projectHash,
		v2.candidate.ID,
	)
	if err != nil {
		t.Fatalf("V2 candidate object removed: %v", err)
	}
	if !reflect.DeepEqual(loadedCandidate, v2.candidate) {
		t.Fatalf("V2 candidate object = %#v, want %#v", loadedCandidate, v2.candidate)
	}
	for _, raw := range []RunnerReport{v2.promotionRaw, v2.finalRaw} {
		loaded, err := store.LoadRawReport(ctx, f.projectHash, raw.ContentSHA256)
		if err != nil {
			t.Fatalf("V2 raw report %s removed: %v", raw.Kind, err)
		}
		if !reflect.DeepEqual(loaded, raw) {
			t.Fatalf("V2 raw report %s = %#v, want %#v", raw.Kind, loaded, raw)
		}
	}
	requireFreshStale(t, service, ctx, v2.version.ID)
}

func realControlPlaneCaptureInput(
	eventID string,
	summary string,
) experience.CaptureInput {
	return experience.CaptureInput{
		EventID:          eventID,
		TaskClass:        "bugfix",
		TaskSummary:      summary,
		Tags:             []string{"go", "control-plane"},
		FinalAnswer:      "Verified the control-plane evidence path.",
		TurnCount:        2,
		SessionID:        "session-control-plane",
		MessageStart:     1,
		MessageEnd:       4,
		Model:            "deepseek-v4-flash",
		PromptVersion:    "prompt-v1",
		EvolutionVersion: "evo-v1",
		ToolSteps: []experience.ToolStepInput{
			{
				Tool:   "read_file",
				Target: "src/control_plane.go",
				OK:     true,
			},
		},
		FailureCodes: []experience.ErrorCode{experience.ErrorTestFailed},
		Outcome: experience.OutcomeInput{
			Status:   experience.OutcomeSuccess,
			Source:   experience.OutcomeSourceHuman,
			Evidence: "All control-plane checks passed.",
		},
		Lesson: &experience.LessonInput{
			Kind: experience.LessonAdvice,
			Text: "Inspect active evidence through the control-plane reader.",
		},
	}
}

func TestKillSwitch_RealExperienceAllowsRecoveryRollbackAndStatus(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	dataRoot := t.TempDir()
	expStore := experience.NewFileStore(dataRoot)
	expKillSwitch := experience.NewFileKillSwitch(dataRoot)
	expClock := &fakeServiceClock{now: f.now}
	expService, err := experience.NewService(
		experience.Config{
			Mode:           experience.ModeEnabled,
			Dir:            dataRoot,
			RetentionDays:  30,
			TopK:           3,
			MaxPromptBytes: 2048,
			ProjectID:      testProjectID,
		},
		experience.Dependencies{
			WorkspaceDir: t.TempDir(),
			Store:        expStore,
			Clock:        expClock,
			KillSwitch:   expKillSwitch,
		},
	)
	if err != nil {
		t.Fatalf("experience.NewService: %v", err)
	}
	record, err := expService.Capture(
		ctx,
		realControlPlaneCaptureInput(
			"evt_control_plane_evidence_0001",
			"Recovery evidence from the real experience service",
		),
	)
	if err != nil {
		t.Fatalf("experience Capture: %v", err)
	}
	f.evidence = map[string]experience.Record{record.ID: record}

	target := newStaleGraphWithEvidence(
		t,
		f,
		storeBaseParentVersionID,
		[]string{record.ID},
	)
	store := NewFileVersionStore(t.TempDir())
	saveStaleGraphToFileStore(t, ctx, f, store, target)

	deps := f.dependencies(nil)
	deps.Store = store
	deps.Experience = expService
	deps.KillSwitch = expKillSwitch
	service, err := NewService(
		Config{Mode: ModeEvaluate, Gate: gateTestPolicy()},
		testProjectID,
		deps,
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := service.Publish(
		ctx,
		target.version.ID,
		storeBaseParentVersionID,
		target.version.ID,
	); err != nil {
		t.Fatalf("Publish target: %v", err)
	}
	child := newStaleGraphWithEvidence(
		t,
		f,
		target.version.ID,
		[]string{record.ID},
	)
	saveStaleGraphToFileStore(t, ctx, f, store, child)
	activeChild, err := service.Publish(
		ctx,
		child.version.ID,
		target.version.ID,
		child.version.ID,
	)
	if err != nil {
		t.Fatalf("Publish child: %v", err)
	}

	flagPath := filepath.Join(dataRoot, killSwitchTestFlagName)
	if err := os.WriteFile(flagPath, []byte("active"), 0o600); err != nil {
		t.Fatalf("write kill switch: %v", err)
	}
	blocked, err := expService.Get(ctx, testProjectID, []string{record.ID})
	requireErrorIs(t, err, experience.ErrKillSwitch)
	if blocked != nil {
		t.Fatalf("experience Get under kill switch returned %+v", blocked)
	}

	rolledBack, err := service.Rollback(
		ctx,
		activeChild.ActiveVersionID,
		target.version.ID,
	)
	if err != nil {
		t.Fatalf("Rollback with real experience under kill switch: %v", err)
	}
	if rolledBack.ActiveVersionID != target.version.ID ||
		rolledBack.PreviousGoodVersionID != "" ||
		rolledBack.Generation != activeChild.Generation+1 {
		t.Fatalf("rolled-back manifest = %#v", rolledBack)
	}

	status, err := service.Status(ctx)
	if err != nil {
		t.Fatalf("Status with real experience under kill switch: %v", err)
	}
	wantStatus := StatusReport{
		Effective: EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: "kill_switch",
		},
		KillSwitch:  true,
		ReasonCodes: []string{},
	}
	requireStatusReportEqual(t, status, wantStatus)

	flagData, err := os.ReadFile(flagPath)
	if err != nil {
		t.Fatalf("kill switch file was removed: %v", err)
	}
	if string(flagData) != "active" {
		t.Fatalf("kill switch contents = %q, want active", flagData)
	}
}

func TestRollback_GuardsAndApprovalBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("fake store exact arguments", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		active := store.active

		got, err := service.Rollback(
			ctx,
			active.ActiveVersionID,
			graph.version.ID,
		)
		if err != nil {
			t.Fatalf("Rollback: %v", err)
		}
		if !reflect.DeepEqual(got, store.rollbackResult) {
			t.Fatalf("Rollback manifest = %#v, want %#v", got, store.rollbackResult)
		}
		requireRollbackArgs(
			t,
			store,
			f.projectHash,
			active.ActiveVersionID,
		)
		if !reflect.DeepEqual(store.active, store.rollbackResult) {
			t.Fatal("fake store did not observe rollback result")
		}
		if f.reader.modeCalls != 2 || f.reader.getCalls != 1 ||
			f.clock.calls != 1 {
			t.Fatalf(
				"rollback L1 calls mode/get/clock=%d/%d/%d, want 2/1/1",
				f.reader.modeCalls,
				f.reader.getCalls,
				f.clock.calls,
			)
		}
		if f.baseSource.calls != 1 {
			t.Fatalf("base source calls = %d, want 1", f.baseSource.calls)
		}
		if f.killSwitch.calls != 2 {
			t.Fatalf("kill switch calls = %d, want 2", f.killSwitch.calls)
		}
	})

	t.Run("nil service", func(t *testing.T) {
		var service *Service
		_, err := service.Rollback(
			ctx,
			versionIDPrefix+testSHA256("expected-active"),
			versionIDPrefix+testSHA256("approve"),
		)
		requireErrorIs(t, err, ErrInvalidConfig)
	})

	t.Run("nil context", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active

		_, err := service.Rollback(
			nil,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrInvalidConfig)
		if f.killSwitch.calls != 0 || store.activeCalls != 0 ||
			store.rollbackCalls != 0 {
			t.Fatal("nil context touched dependencies")
		}
	})

	t.Run("invalid IDs", func(t *testing.T) {
		validVersion := versionIDPrefix + testSHA256("valid-id")
		testCases := []struct {
			name           string
			expectedActive string
			approve        string
		}{
			{name: "empty expected", expectedActive: "", approve: validVersion},
			{name: "malformed expected", expectedActive: "bad", approve: validVersion},
			{name: "base expected", expectedActive: "base", approve: validVersion},
			{name: "empty approval", expectedActive: validVersion, approve: ""},
			{name: "malformed approval", expectedActive: validVersion, approve: "bad"},
			{name: "base approval", expectedActive: validVersion, approve: "base"},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				store, service := newRollbackTestHarness(t, f, graph)
				before := store.active

				_, err := service.Rollback(
					ctx,
					testCase.expectedActive,
					testCase.approve,
				)
				requireErrorIs(t, err, ErrInvalidCandidate)
				if f.killSwitch.calls != 0 || store.activeCalls != 0 ||
					store.rollbackCalls != 0 {
					t.Fatal("invalid IDs touched dependencies")
				}
				if !reflect.DeepEqual(store.active, before) {
					t.Fatal("invalid IDs mutated active manifest")
				}
			})
		}
	})

	t.Run("CAS mismatch precedes missing previous good", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		active := store.active
		active.PreviousGoodVersionID = ""
		store.active = staleRehashActive(t, active)
		before := store.active

		_, err := service.Rollback(
			ctx,
			versionIDPrefix+testSHA256("other-active"),
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrCASConflict)
	})

	t.Run("missing previous good", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		active := store.active
		active.PreviousGoodVersionID = ""
		store.active = staleRehashActive(t, active)
		before := store.active

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrNotFound)
	})

	t.Run("base previous good is never a target", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		active := store.active
		active.PreviousGoodVersionID = storeBaseParentVersionID
		contentSHA, err := activeManifestContentSHA(active)
		if err != nil {
			t.Fatalf("activeManifestContentSHA: %v", err)
		}
		active.ContentSHA256 = contentSHA
		store.active = active
		before := store.active

		_, err = service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrNotFound)
	})

	t.Run("approval mismatch", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			before.ActiveVersionID,
		)
		requireRollbackBlocked(t, store, before, err, ErrInvalidCandidate)
	})

	t.Run("missing active", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		store.activeErr = ErrNotFound

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrNotFound)
	})
}

func TestRollback_KillSwitchRecoveryAndRechecks(t *testing.T) {
	ctx := context.Background()

	t.Run("absent switch requires evaluate mode and live experience", func(t *testing.T) {
		testCases := []struct {
			name          string
			mode          Mode
			experience    experience.Mode
			experienceNil bool
			want          error
		}{
			{
				name:       "disabled mode",
				mode:       ModeDisabled,
				experience: experience.ModeEnabled,
				want:       ErrDisabled,
			},
			{
				name:       "promote mode",
				mode:       ModePromote,
				experience: experience.ModeEnabled,
				want:       ErrDisabled,
			},
			{
				name:       "unknown mode",
				mode:       Mode("unknown"),
				experience: experience.ModeEnabled,
				want:       ErrDisabled,
			},
			{
				name:       "experience off",
				mode:       ModeEvaluate,
				experience: experience.ModeOff,
				want:       ErrDisabled,
			},
			{
				name:          "missing experience",
				mode:          ModeEvaluate,
				experience:    experience.ModeEnabled,
				experienceNil: true,
				want:          ErrInvalidConfig,
			},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				store, _ := newRollbackTestHarness(t, f, graph)
				f.reader.mode = testCase.experience
				before := store.active

				deps := f.dependencies(nil)
				if testCase.experienceNil {
					deps.Experience = nil
				}
				service, err := NewService(
					Config{Mode: testCase.mode, Gate: gateTestPolicy()},
					testProjectID,
					ServiceDependencies{
						Store:      store,
						Experience: deps.Experience,
						BaseAssets: f.baseSource,
						Clock:      f.clock,
						KillSwitch: f.killSwitch,
					},
				)
				if err != nil {
					t.Fatalf("NewService: %v", err)
				}
				_, err = service.Rollback(
					ctx,
					before.ActiveVersionID,
					graph.version.ID,
				)
				requireErrorIs(t, err, testCase.want)
				if store.rollbackCalls != 0 || store.activeCalls != 0 {
					t.Fatalf(
						"blocked mode read store: active=%d rollback=%d",
						store.activeCalls,
						store.rollbackCalls,
					)
				}
				if f.killSwitch.calls != 1 {
					t.Fatalf("kill switch calls = %d, want 1", f.killSwitch.calls)
				}
			})
		}
	})

	t.Run("active switch allows disabled and promote services", func(t *testing.T) {
		for _, mode := range []Mode{ModeDisabled, ModePromote, Mode("unknown")} {
			t.Run(string(mode), func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				store, _ := newRollbackTestHarness(t, f, graph)
				f.killSwitch.active = true
				f.reader.mode = experience.ModeOff
				service := newRollbackModeService(t, f, store, mode)
				before := store.active

				got, err := service.Rollback(
					ctx,
					before.ActiveVersionID,
					graph.version.ID,
				)
				if err != nil {
					t.Fatalf("Rollback: %v", err)
				}
				if !reflect.DeepEqual(got, store.rollbackResult) {
					t.Fatalf("Rollback manifest = %#v", got)
				}
				requireRollbackArgs(t, store, f.projectHash, before.ActiveVersionID)
				if f.reader.modeCalls != 0 || f.reader.getCalls != 1 ||
					f.clock.calls != 1 {
					t.Fatalf(
						"active recovery L1 calls mode/get/clock=%d/%d/%d, want 0/1/1",
						f.reader.modeCalls,
						f.reader.getCalls,
						f.clock.calls,
					)
				}
				if f.killSwitch.calls != 2 {
					t.Fatalf("kill switch calls = %d, want 2", f.killSwitch.calls)
				}
			})
		}
	})

	t.Run("active switch still requires matching approvals", func(t *testing.T) {
		t.Run("wrong expected", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			f.killSwitch.active = true
			before := store.active

			_, err := service.Rollback(
				ctx,
				versionIDPrefix+testSHA256("wrong-active"),
				graph.version.ID,
			)
			requireRollbackBlocked(t, store, before, err, ErrCASConflict)
		})

		t.Run("wrong approval", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			f.killSwitch.active = true
			before := store.active

			_, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				versionIDPrefix+testSHA256("wrong-approval"),
			)
			requireRollbackBlocked(t, store, before, err, ErrInvalidCandidate)
		})
	})

	t.Run("initial read error and nil switch block", func(t *testing.T) {
		t.Run("read error", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			secret := "secret-kill-switch-detail"
			f.killSwitch.err = errors.New(secret)
			before := store.active

			_, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				graph.version.ID,
			)
			requireRollbackBlocked(t, store, before, err, ErrKillSwitch)
			requireRollbackNoLeak(t, err, secret)
			if store.activeCalls != 0 {
				t.Fatalf("store.Active calls = %d, want 0", store.activeCalls)
			}
		})

		t.Run("nil switch", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			service.killSwitch = nil
			before := store.active

			_, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				graph.version.ID,
			)
			requireRollbackBlocked(t, store, before, err, ErrInvalidConfig)
			if store.activeCalls != 0 {
				t.Fatalf("store.Active calls = %d, want 0", store.activeCalls)
			}
		})
	})

	t.Run("final recheck transitions", func(t *testing.T) {
		t.Run("activates before mutation", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			before := store.active
			f.killSwitch.onCall = func(call int) {
				if call == 2 {
					f.killSwitch.active = true
					f.reader.mode = experience.ModeOff
					service.mode = ModeDisabled
					service.cfg.Mode = ModeDisabled
				}
			}

			got, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				graph.version.ID,
			)
			if err != nil {
				t.Fatalf("Rollback: %v", err)
			}
			if !reflect.DeepEqual(got, store.rollbackResult) {
				t.Fatalf("Rollback manifest = %#v", got)
			}
			requireRollbackArgs(t, store, f.projectHash, before.ActiveVersionID)
			if f.killSwitch.calls != 2 {
				t.Fatalf("kill switch calls = %d, want 2", f.killSwitch.calls)
			}
		})

		t.Run("disappears while evaluate and experience live", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			before := store.active
			f.killSwitch.active = true
			f.killSwitch.onCall = func(call int) {
				if call == 2 {
					f.killSwitch.active = false
				}
			}

			got, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				graph.version.ID,
			)
			if err != nil {
				t.Fatalf("Rollback: %v", err)
			}
			if !reflect.DeepEqual(got, store.rollbackResult) {
				t.Fatalf("Rollback manifest = %#v", got)
			}
			requireRollbackArgs(t, store, f.projectHash, before.ActiveVersionID)
			if f.killSwitch.calls != 2 {
				t.Fatalf("kill switch calls = %d, want 2", f.killSwitch.calls)
			}
			if f.reader.modeCalls != 1 || f.reader.getCalls != 1 {
				t.Fatalf(
					"final mode check calls: mode=%d get=%d, want 1 and 1",
					f.reader.modeCalls,
					f.reader.getCalls,
				)
			}
		})

		t.Run("disappears while mode disabled", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, _ := newRollbackTestHarness(t, f, graph)
			f.killSwitch.active = true
			service := newRollbackModeService(t, f, store, ModeDisabled)
			before := store.active
			f.killSwitch.onCall = func(call int) {
				if call == 2 {
					f.killSwitch.active = false
				}
			}

			_, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				graph.version.ID,
			)
			requireRollbackBlocked(t, store, before, err, ErrDisabled)
		})

		t.Run("disappears while experience off", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			f.killSwitch.active = true
			f.reader.mode = experience.ModeOff
			before := store.active
			f.killSwitch.onCall = func(call int) {
				if call == 2 {
					f.killSwitch.active = false
				}
			}

			_, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				graph.version.ID,
			)
			requireRollbackBlocked(t, store, before, err, ErrDisabled)
		})

		t.Run("absent switch rechecks experience changed during validation", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			before := store.active
			baseSnapshot := testCloneBaseSnapshot(f.base)
			f.baseSource.loadFn = func(
				context.Context,
				int,
			) (BaseAssetSnapshot, error) {
				f.reader.mode = experience.ModeOff
				return baseSnapshot, nil
			}

			_, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				graph.version.ID,
			)
			requireRollbackBlocked(t, store, before, err, ErrDisabled)
			if f.killSwitch.calls != 2 {
				t.Fatalf("kill switch calls = %d, want 2", f.killSwitch.calls)
			}
			if f.reader.modeCalls != 2 || f.reader.getCalls != 1 {
				t.Fatalf(
					"mode checks: mode=%d get=%d, want 2 and 1",
					f.reader.modeCalls,
					f.reader.getCalls,
				)
			}
		})

		t.Run("final read error blocks", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newRollbackTestHarness(t, f, graph)
			before := store.active
			secret := "secret-final-kill-switch"
			f.killSwitch.onCall = func(call int) {
				if call == 2 {
					f.killSwitch.err = errors.New(secret)
				}
			}

			_, err := service.Rollback(
				ctx,
				before.ActiveVersionID,
				graph.version.ID,
			)
			requireRollbackBlocked(t, store, before, err, ErrKillSwitch)
			requireRollbackNoLeak(t, err, secret)
		})
	})
}

func TestRollback_RejectsStaleEvidenceTarget(t *testing.T) {
	ctx := context.Background()

	t.Run("expired evidence in normal mode", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		f.clock.now = f.evidence[testEvidence1].ExpiresAt

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrStale)
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		if err.Error() != ErrStale.Error()+": rollback evidence" {
			t.Fatalf("Rollback error = %q, want fixed evidence error", err)
		}
		if f.killSwitch.calls != 1 || f.reader.modeCalls != 1 ||
			f.reader.getCalls != 1 || f.clock.calls != 1 ||
			f.baseSource.calls != 0 {
			t.Fatalf(
				"stale evidence calls kill/mode/get/clock/base=%d/%d/%d/%d/%d, want 1/1/1/1/0",
				f.killSwitch.calls,
				f.reader.modeCalls,
				f.reader.getCalls,
				f.clock.calls,
				f.baseSource.calls,
			)
		}
	})

	t.Run("superseded evidence under active kill switch preserves flag", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newRollbackTestHarness(t, f, graph)
		before := store.active
		f.reader.getFn = func(
			context.Context,
			string,
			[]string,
			int,
		) ([]experience.Record, error) {
			return nil, fmt.Errorf(
				"%w: superseded after promotion",
				experience.ErrNotFound,
			)
		}

		dataRoot := t.TempDir()
		flagPath := filepath.Join(dataRoot, killSwitchTestFlagName)
		if err := os.WriteFile(flagPath, []byte("active"), 0o600); err != nil {
			t.Fatalf("write kill switch: %v", err)
		}
		deps := f.dependencies(nil)
		deps.Store = store
		deps.KillSwitch = NewFileKillSwitch(dataRoot)
		service, err := NewService(
			Config{Mode: ModeDisabled, Gate: gateTestPolicy()},
			testProjectID,
			deps,
		)
		if err != nil {
			t.Fatalf("NewService(disabled): %v", err)
		}

		_, err = service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrStale)
		requireErrorClass(t, err, ErrorClassStaleEvidence)
		if err.Error() != ErrStale.Error()+": rollback evidence" {
			t.Fatalf("Rollback error = %q, want fixed evidence error", err)
		}
		if f.reader.modeCalls != 0 || f.reader.getCalls != 1 ||
			f.clock.calls != 1 || f.baseSource.calls != 0 {
			t.Fatalf(
				"active-switch stale calls mode/get/clock/base=%d/%d/%d/%d, want 0/1/1/0",
				f.reader.modeCalls,
				f.reader.getCalls,
				f.clock.calls,
				f.baseSource.calls,
			)
		}
		flagData, readErr := os.ReadFile(flagPath)
		if readErr != nil {
			t.Fatalf("kill switch file was removed: %v", readErr)
		}
		if string(flagData) != "active" {
			t.Fatalf("kill switch contents = %q, want active", flagData)
		}
	})

	t.Run("reader error is sanitized and blocks rollback", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		secret := "secret-rollback-evidence-detail"
		f.reader.getFn = func(
			context.Context,
			string,
			[]string,
			int,
		) ([]experience.Record, error) {
			return nil, fmt.Errorf("%s: %w", secret, experience.ErrStoreBusy)
		}

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrStoreBusy)
		requireRollbackNoLeak(t, err, secret)
		if f.reader.getCalls != 1 || f.clock.calls != 1 {
			t.Fatalf(
				"reader failure calls get/clock=%d/%d, want 1/1",
				f.reader.getCalls,
				f.clock.calls,
			)
		}
	})

	t.Run("active recovery requires evidence dependencies", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		f.killSwitch.active = true
		service.experience = nil

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrInvalidConfig)
		if store.activeCalls != 0 || f.reader.getCalls != 0 {
			t.Fatalf(
				"missing evidence dependency calls active/get=%d/%d, want 0/0",
				store.activeCalls,
				f.reader.getCalls,
			)
		}
	})
}

func TestRollback_RejectsStaleAndCorruptTargets(t *testing.T) {
	ctx := context.Background()

	t.Run("current base drift", func(t *testing.T) {
		testCases := []struct {
			name   string
			mutate func(*BaseFingerprint)
		}{
			{
				name: "base_prompt",
				mutate: func(base *BaseFingerprint) {
					base.BasePromptSHA256 = testSHA256("base-prompt-drift")
				},
			},
			{
				name: "base_skills",
				mutate: func(base *BaseFingerprint) {
					base.BaseSkillsSHA256 = testSHA256("base-skills-drift")
				},
			},
			{
				name: "tool_schema",
				mutate: func(base *BaseFingerprint) {
					base.ToolSchemaSHA256 = testSHA256("tool-schema-drift")
				},
			},
			{
				name: "permission_policy",
				mutate: func(base *BaseFingerprint) {
					base.PermissionPolicySHA256 = testSHA256("permission-policy-drift")
				},
			},
			{
				name: "model_identity",
				mutate: func(base *BaseFingerprint) {
					base.ModelIdentitySHA256 = testSHA256("model-identity-drift")
				},
			},
			{
				name: "runtime_schema",
				mutate: func(base *BaseFingerprint) {
					base.RuntimeSchemaSHA256 = testSHA256("runtime-schema-drift")
				},
			},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				store, service := newRollbackTestHarness(t, f, graph)
				before := store.active
				testCase.mutate(&f.baseSource.snapshot.Fingerprint)

				_, err := service.Rollback(
					ctx,
					before.ActiveVersionID,
					graph.version.ID,
				)
				requireRollbackBlocked(t, store, before, err, ErrStale)
				requireErrorClass(t, err, ErrorClassNone)
			})
		}
	})

	t.Run("shared active dependency drift", func(t *testing.T) {
		testCases := []struct {
			name   string
			mutate func(*ActiveDependencies)
		}{
			{
				name: "base",
				mutate: func(deps *ActiveDependencies) {
					deps.Base.ModelIdentitySHA256 = testSHA256("active-base-drift")
				},
			},
			{
				name: "dev",
				mutate: func(deps *ActiveDependencies) {
					deps.DevDatasetSHA256 = testSHA256("active-dev-drift")
				},
			},
			{
				name: "promo",
				mutate: func(deps *ActiveDependencies) {
					deps.PromoDatasetSHA256 = testSHA256("active-promo-drift")
				},
			},
			{
				name: "final",
				mutate: func(deps *ActiveDependencies) {
					deps.FinalDatasetSHA256 = testSHA256("active-final-drift")
				},
			},
			{
				name: "policy",
				mutate: func(deps *ActiveDependencies) {
					deps.PolicySHA256 = testSHA256("active-policy-drift")
				},
			},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				store, service := newRollbackTestHarness(t, f, graph)
				testCase.mutate(&store.active.Dependencies)
				store.active = staleRehashActive(t, store.active)
				before := store.active

				_, err := service.Rollback(
					ctx,
					before.ActiveVersionID,
					graph.version.ID,
				)
				requireRollbackBlocked(t, store, before, err, ErrStale)
			})
		}
	})

	t.Run("current policy drift", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newRollbackTestHarness(t, f, graph)
		policy := gateTestPolicy()
		policy.MinCases = gateDefaultMinCases + 1
		service := newRollbackTestServiceWithPolicy(t, f, store, policy)
		before := store.active

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrStale)
	})

	t.Run("missing or corrupt target graph", func(t *testing.T) {
		testCases := []struct {
			name   string
			want   error
			mutate func(*staleStore, staleGraph)
		}{
			{
				name: "missing version",
				want: ErrNotFound,
				mutate: func(store *staleStore, graph staleGraph) {
					delete(store.versions, graph.version.ID)
				},
			},
			{
				name: "corrupt version",
				want: ErrCorruptStore,
				mutate: func(store *staleStore, graph staleGraph) {
					store.versions[graph.version.ID] = Version{}
				},
			},
			{
				name: "missing candidate",
				want: ErrNotFound,
				mutate: func(store *staleStore, _ staleGraph) {
					store.loadCandidateErr = ErrNotFound
				},
			},
			{
				name: "corrupt candidate",
				want: ErrInvalidCandidate,
				mutate: func(store *staleStore, _ staleGraph) {
					store.candidate.ContentSHA256 = testSHA256("corrupt-candidate")
				},
			},
			{
				name: "missing promotion report",
				want: ErrNotFound,
				mutate: func(store *staleStore, graph staleGraph) {
					store.findReportsResult = []EvaluationReport{graph.final}
				},
			},
			{
				name: "corrupt promotion report",
				want: ErrCorruptStore,
				mutate: func(store *staleStore, _ staleGraph) {
					store.findReportsResult[0].ContentSHA256 = testSHA256("corrupt-promotion")
				},
			},
			{
				name: "missing final report",
				want: ErrGateNotPromoted,
				mutate: func(store *staleStore, graph staleGraph) {
					store.findReportsResult = []EvaluationReport{graph.promotion}
				},
			},
			{
				name: "duplicate final report",
				want: ErrIDConflict,
				mutate: func(store *staleStore, graph staleGraph) {
					store.findReportsResult = []EvaluationReport{
						graph.promotion,
						graph.final,
						graph.final,
					}
				},
			},
			{
				name: "corrupt final report",
				want: ErrCorruptStore,
				mutate: func(store *staleStore, _ staleGraph) {
					store.findReportsResult[1].ContentSHA256 = testSHA256("corrupt-final")
				},
			},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				wrapped, service := newRollbackTestHarness(t, f, graph)
				testCase.mutate(wrapped.staleStore, graph)
				before := wrapped.active

				_, err := service.Rollback(
					ctx,
					before.ActiveVersionID,
					graph.version.ID,
				)
				requireRollbackBlocked(t, wrapped, before, err, testCase.want)
			})
		}
	})
}

func TestRollback_RechecksTargetGateDecisionsAndEvaluatorTrust(t *testing.T) {
	ctx := context.Background()
	policy := gateTestPolicy()

	t.Run("promotion stored decision must match fresh gate", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		decision := graph.promotion.Decision
		decision.BootstrapSeed++
		if decision.BootstrapSeed == 0 {
			decision.BootstrapSeed = 1
		}
		promotion := publishTestReportForDecision(
			t,
			f.projectHash,
			graph.promotionRaw,
			decision,
			f.now,
		)
		if err := validatePromotedReport(promotion); err != nil {
			t.Fatalf("fixture must pass validatePromotedReport: %v", err)
		}
		graph = publishTestGraphWithPromotion(
			t,
			f,
			graph,
			graph.promotionRaw,
			promotion,
		)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrCorruptStore)
	})

	t.Run("promotion fresh decision must promote", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		raw := cloneReport(graph.promotionRaw)
		for i := range raw.Cases {
			raw.Cases[i].Candidate.Successes = 0
		}
		gateTestRehash(t, &raw)
		if err := ValidateRunnerReport(raw); err != nil {
			t.Fatalf("mutated promotion raw invalid: %v", err)
		}
		if fresh := Decide(raw, policy); fresh.Decision == "promote" {
			t.Fatalf("fixture fresh decision = %q, want non-promote", fresh.Decision)
		}
		promotion := publishTestReportForDecision(
			t,
			f.projectHash,
			raw,
			publishTestPromoteDecision(t, raw, policy),
			f.now,
		)
		if err := validatePromotedReport(promotion); err != nil {
			t.Fatalf("fixture must pass validatePromotedReport: %v", err)
		}
		graph = publishTestGraphWithPromotion(
			t,
			f,
			graph,
			raw,
			promotion,
		)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrGateNotPromoted)
	})

	t.Run("untrusted promotion evaluator", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		raw := cloneReport(graph.promotionRaw)
		raw.Runner.ID = "runner-rogue"
		gateTestRehash(t, &raw)
		if err := ValidateRunnerReport(raw); err != nil {
			t.Fatalf("mutated promotion raw invalid: %v", err)
		}
		promotion := publishTestReportForDecision(
			t,
			f.projectHash,
			raw,
			publishTestPromoteDecision(t, raw, policy),
			f.now,
		)
		if err := validatePromotedReport(promotion); err != nil {
			t.Fatalf("fixture must pass validatePromotedReport: %v", err)
		}
		graph = publishTestGraphWithPromotion(
			t,
			f,
			graph,
			raw,
			promotion,
		)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrGateNotPromoted)
	})

	t.Run("untrusted final evaluator", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		raw := cloneReport(graph.finalRaw)
		raw.Runner.ID = "runner-rogue"
		gateTestRehash(t, &raw)
		if err := ValidateRunnerReport(raw); err != nil {
			t.Fatalf("mutated final raw invalid: %v", err)
		}
		final := publishTestReportForDecision(
			t,
			f.projectHash,
			raw,
			publishTestPromoteDecision(t, raw, policy),
			f.now,
		)
		if err := validatePromotedReport(final); err != nil {
			t.Fatalf("fixture must pass validatePromotedReport: %v", err)
		}
		graph.finalRaw = raw
		graph.final = final
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrGateNotPromoted)
	})
}

func TestRollback_FileStoreRejectsArtifactAndParentCorruption(t *testing.T) {
	ctx := context.Background()

	t.Run("artifact bytes", func(t *testing.T) {
		f := newServiceFixture(t)
		storeRoot := t.TempDir()
		store := NewFileVersionStore(storeRoot)
		service := newRollbackFileService(t, f, store, t.TempDir())

		v1 := newStaleGraph(t, f, storeBaseParentVersionID)
		saveStaleGraphToFileStore(t, ctx, f, store, v1)
		if _, err := service.Publish(
			ctx,
			v1.version.ID,
			storeBaseParentVersionID,
			v1.version.ID,
		); err != nil {
			t.Fatalf("Publish V1: %v", err)
		}
		v2 := newStaleGraph(t, f, v1.version.ID)
		saveStaleGraphToFileStore(t, ctx, f, store, v2)
		if _, err := service.Publish(
			ctx,
			v2.version.ID,
			v1.version.ID,
			v2.version.ID,
		); err != nil {
			t.Fatalf("Publish V2: %v", err)
		}

		projectDir, err := store.projectDir(f.projectHash)
		if err != nil {
			t.Fatalf("projectDir: %v", err)
		}
		activePath := filepath.Join(projectDir, storeActiveFileName)
		beforeActive, err := os.ReadFile(activePath)
		if err != nil {
			t.Fatalf("read active.json: %v", err)
		}
		artifactPath := filepath.Join(
			projectDir,
			storeArtifactsDirectoryName,
			v1.candidate.Artifacts[0].SHA256+".data",
		)
		if err := os.WriteFile(artifactPath, []byte("corrupt-artifact"), 0o600); err != nil {
			t.Fatalf("corrupt artifact: %v", err)
		}

		got, err := service.Rollback(ctx, v2.version.ID, v1.version.ID)
		requireErrorIs(t, err, ErrCorruptStore)
		if !reflect.DeepEqual(got, ActiveManifest{}) {
			t.Fatalf("Rollback manifest = %#v, want zero", got)
		}
		requireRollbackNoLeak(t, err, storeRoot, projectDir, artifactPath)
		afterActive, err := os.ReadFile(activePath)
		if err != nil {
			t.Fatalf("read active.json: %v", err)
		}
		if string(afterActive) != string(beforeActive) {
			t.Fatal("active changed after blocked rollback")
		}
	})

	t.Run("parent chain", func(t *testing.T) {
		f := newServiceFixture(t)
		storeRoot := t.TempDir()
		store := NewFileVersionStore(storeRoot)
		service := newRollbackFileService(t, f, store, t.TempDir())

		v1 := newStaleGraph(t, f, storeBaseParentVersionID)
		saveStaleGraphToFileStore(t, ctx, f, store, v1)
		if _, err := service.Publish(
			ctx,
			v1.version.ID,
			storeBaseParentVersionID,
			v1.version.ID,
		); err != nil {
			t.Fatalf("Publish V1: %v", err)
		}
		v2 := newStaleGraph(t, f, v1.version.ID)
		saveStaleGraphToFileStore(t, ctx, f, store, v2)
		if _, err := service.Publish(
			ctx,
			v2.version.ID,
			v1.version.ID,
			v2.version.ID,
		); err != nil {
			t.Fatalf("Publish V2: %v", err)
		}
		v3 := newStaleGraph(t, f, v2.version.ID)
		saveStaleGraphToFileStore(t, ctx, f, store, v3)
		if _, err := service.Publish(
			ctx,
			v3.version.ID,
			v2.version.ID,
			v3.version.ID,
		); err != nil {
			t.Fatalf("Publish V3: %v", err)
		}

		projectDir, err := store.projectDir(f.projectHash)
		if err != nil {
			t.Fatalf("projectDir: %v", err)
		}
		activePath := filepath.Join(projectDir, storeActiveFileName)
		beforeActive, err := os.ReadFile(activePath)
		if err != nil {
			t.Fatalf("read active.json: %v", err)
		}
		promotionPath := filepath.Join(
			projectDir,
			storeReportsDirectoryName,
			v1.version.PromotionReportID+".json",
		)
		if err := os.WriteFile(promotionPath, []byte("{}"), 0o600); err != nil {
			t.Fatalf("corrupt parent report: %v", err)
		}

		got, err := service.Rollback(ctx, v3.version.ID, v2.version.ID)
		requireErrorIs(t, err, ErrCorruptStore)
		if !reflect.DeepEqual(got, ActiveManifest{}) {
			t.Fatalf("Rollback manifest = %#v, want zero", got)
		}
		requireRollbackNoLeak(t, err, storeRoot, projectDir, promotionPath)
		afterActive, err := os.ReadFile(activePath)
		if err != nil {
			t.Fatalf("read active.json: %v", err)
		}
		if string(afterActive) != string(beforeActive) {
			t.Fatal("active changed after blocked rollback")
		}
	})
}

func TestRollback_ContextCancellation(t *testing.T) {
	ctx := context.Background()

	t.Run("canceled at entry", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		canceled, cancel := context.WithCancel(ctx)
		cancel()

		_, err := service.Rollback(
			canceled,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if f.killSwitch.calls != 0 || store.activeCalls != 0 ||
			f.baseSource.calls != 0 || store.rollbackCalls != 0 {
			t.Fatal("entry cancellation touched dependencies")
		}
	})

	t.Run("during initial kill switch", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		f.killSwitch.onActive = cancel

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if store.activeCalls != 0 || store.rollbackCalls != 0 {
			t.Fatal("initial kill switch cancellation reached store mutation")
		}
	})

	t.Run("during active manifest", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		store.activeFn = func(
			context.Context,
			string,
			int,
		) (ActiveManifest, error) {
			cancel()
			return before, nil
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if f.baseSource.calls != 0 || store.rollbackCalls != 0 {
			t.Fatal("active cancellation reached dependencies or mutation")
		}
	})

	t.Run("during target version load", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		store.loadVersionFn = func(
			context.Context,
			string,
			string,
			int,
		) (Version, error) {
			cancel()
			return graph.version, nil
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if f.baseSource.calls != 0 || store.rollbackCalls != 0 {
			t.Fatal("version load cancellation reached base or mutation")
		}
	})

	t.Run("during candidate load", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		store.loadCandidateFn = func(
			context.Context,
			string,
			string,
		) (Candidate, error) {
			cancel()
			return graph.candidate, nil
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if f.baseSource.calls != 0 || store.rollbackCalls != 0 {
			t.Fatal("candidate load cancellation reached base or mutation")
		}
	})

	t.Run("during promotion report lookup", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		store.findReportsFn = func(
			_ context.Context,
			_ string,
			filter ReportFilter,
			_ int,
		) ([]EvaluationReport, error) {
			if filter.Kind == ReportPromotion {
				cancel()
				return store.staleStore.findReportsResult, nil
			}
			return store.staleStore.FindReports(ctx, f.projectHash, filter)
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if f.baseSource.calls != 0 || store.rollbackCalls != 0 {
			t.Fatal("promotion lookup cancellation reached base or mutation")
		}
	})

	t.Run("during final report lookup", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		store.findReportsFn = func(
			_ context.Context,
			_ string,
			filter ReportFilter,
			_ int,
		) ([]EvaluationReport, error) {
			if filter.Kind == ReportFinal {
				cancel()
				return store.staleStore.findReportsResult, nil
			}
			return store.staleStore.FindReports(ctx, f.projectHash, filter)
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if f.baseSource.calls != 0 || store.rollbackCalls != 0 {
			t.Fatal("final lookup cancellation reached base or mutation")
		}
	})

	t.Run("during base load", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		f.baseSource.loadFn = func(
			context.Context,
			int,
		) (BaseAssetSnapshot, error) {
			cancel()
			return testCloneBaseSnapshot(f.base), nil
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if store.rollbackCalls != 0 {
			t.Fatal("base cancellation reached mutation")
		}
	})

	t.Run("during final kill switch recheck", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		f.killSwitch.onCall = func(call int) {
			if call == 2 {
				cancel()
			}
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if store.rollbackCalls != 0 {
			t.Fatal("final kill switch cancellation reached mutation")
		}
	})

	t.Run("during final experience check", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		f.killSwitch.active = true
		f.killSwitch.onCall = func(call int) {
			if call == 2 {
				f.killSwitch.active = false
			}
		}
		f.reader.onMode = func() {
			cancel()
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if store.rollbackCalls != 0 {
			t.Fatal("experience mode cancellation reached mutation")
		}
	})

	t.Run("during store rollback", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		store.rollbackFn = func(
			context.Context,
			string,
			string,
			int,
		) (ActiveManifest, error) {
			cancel()
			return store.rollbackResult, nil
		}

		got, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if !reflect.DeepEqual(got, ActiveManifest{}) {
			t.Fatalf("Rollback manifest = %#v, want zero", got)
		}
		requireRollbackArgs(t, store, f.projectHash, before.ActiveVersionID)
	})
}

func TestRollback_MapsStoreAndSourceErrorsSafely(t *testing.T) {
	ctx := context.Background()
	secret := "secret-rollback-store-detail"

	t.Run("active manifest errors", func(t *testing.T) {
		testCases := []struct {
			name string
			err  error
			want error
		}{
			{name: "corrupt", err: ErrCorruptStore, want: ErrCorruptStore},
			{name: "stale", err: ErrStale, want: ErrStale},
			{name: "busy", err: ErrStoreBusy, want: ErrStoreBusy},
			{name: "io", err: ErrIO, want: ErrIO},
			{name: "unknown", err: errors.New("opaque"), want: ErrIO},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				store, service := newRollbackTestHarness(t, f, graph)
				before := store.active
				store.activeErr = fmt.Errorf("%s: %w", secret, testCase.err)

				_, err := service.Rollback(
					ctx,
					before.ActiveVersionID,
					graph.version.ID,
				)
				requireRollbackBlocked(t, store, before, err, testCase.want)
				requireRollbackNoLeak(t, err, secret)
				wantText := testCase.want.Error() + ": rollback active manifest"
				if err.Error() != wantText {
					t.Fatalf("error = %q, want %q", err.Error(), wantText)
				}
			})
		}
	})

	t.Run("target graph store errors", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		store.loadVersionFn = func(
			context.Context,
			string,
			string,
			int,
		) (Version, error) {
			return Version{}, fmt.Errorf("%s: %w", secret, ErrIO)
		}

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrIO)
		requireRollbackNoLeak(t, err, secret)
	})

	t.Run("rollback store errors", func(t *testing.T) {
		testCases := []struct {
			name string
			err  error
			want error
		}{
			{name: "cas", err: ErrCASConflict, want: ErrCASConflict},
			{name: "stale", err: ErrStale, want: ErrStale},
			{name: "busy", err: ErrStoreBusy, want: ErrStoreBusy},
			{name: "corrupt", err: ErrCorruptStore, want: ErrCorruptStore},
			{name: "id conflict", err: ErrIDConflict, want: ErrIDConflict},
			{name: "io", err: ErrIO, want: ErrIO},
			{name: "unknown", err: errors.New("opaque"), want: ErrIO},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				store, service := newRollbackTestHarness(t, f, graph)
				before := store.active
				store.rollbackErr = fmt.Errorf("%s: %w", secret, testCase.err)

				got, err := service.Rollback(
					ctx,
					before.ActiveVersionID,
					graph.version.ID,
				)
				requireErrorIs(t, err, testCase.want)
				requireRollbackNoLeak(t, err, secret)
				if !reflect.DeepEqual(got, ActiveManifest{}) {
					t.Fatalf("Rollback manifest = %#v, want zero", got)
				}
				requireRollbackArgs(t, store, f.projectHash, before.ActiveVersionID)
				if !reflect.DeepEqual(store.active, before) {
					t.Fatal("failed Rollback mutated active manifest")
				}
				wantText := testCase.want.Error() + ": rollback version"
				if err.Error() != wantText {
					t.Fatalf("error = %q, want %q", err.Error(), wantText)
				}
			})
		}
	})

	t.Run("base source errors", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		f.baseSource.err = fmt.Errorf("%s: %w", secret, ErrIO)

		_, err := service.Rollback(
			ctx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireRollbackBlocked(t, store, before, err, ErrIO)
		requireRollbackNoLeak(t, err, secret)
	})

	t.Run("post-call cancellation wins over store error", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newRollbackTestHarness(t, f, graph)
		before := store.active
		cancelCtx, cancel := context.WithCancel(ctx)
		store.rollbackFn = func(
			context.Context,
			string,
			string,
			int,
		) (ActiveManifest, error) {
			cancel()
			return ActiveManifest{}, fmt.Errorf("%s: %w", secret, ErrIO)
		}

		_, err := service.Rollback(
			cancelCtx,
			before.ActiveVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		requireRollbackNoLeak(t, err, secret)
		requireRollbackArgs(t, store, f.projectHash, before.ActiveVersionID)
	})
}
