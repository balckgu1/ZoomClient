package evolution

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"zoomClient/experience"
)

// publishTestStore wraps staleStore so Publish tests can observe the publish
// call, simulate store outcomes, and verify blocked paths leave active intact.
type publishTestStore struct {
	*staleStore

	publishCalls  int
	publishArgs   []string
	publishResult ActiveManifest
	publishErr    error
	publishFn     func(
		ctx context.Context,
		projectHash, expectedParentVersionID, versionID string,
	) (ActiveManifest, error)

	findReportsFn func(
		ctx context.Context,
		projectHash string,
		filter ReportFilter,
		call int,
	) ([]EvaluationReport, error)
	findReportCalls   map[ReportKind]int
	findReportFilters []ReportFilter
}

func (s *publishTestStore) FindReports(
	ctx context.Context,
	projectHash string,
	filter ReportFilter,
) ([]EvaluationReport, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return nil, err
	}
	s.record("find_" + string(filter.Kind))
	s.findReportCalls[filter.Kind]++
	s.findReportFilters = append(s.findReportFilters, filter)
	s.findReportsCalls++
	s.findReportsFilter = filter
	if s.findReportsFn != nil {
		return s.findReportsFn(
			ctx,
			projectHash,
			filter,
			s.findReportCalls[filter.Kind],
		)
	}
	return s.staleStore.FindReports(ctx, projectHash, filter)
}

func (s *publishTestStore) LoadVersion(
	ctx context.Context,
	projectHash, versionID string,
) (Version, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return Version{}, err
	}
	s.record("load_version")
	return s.staleStore.LoadVersion(ctx, projectHash, versionID)
}

func (s *publishTestStore) Publish(
	ctx context.Context,
	projectHash, expectedParentVersionID, versionID string,
) (ActiveManifest, error) {
	s.record("publish")
	s.publishCalls++
	s.publishArgs = []string{projectHash, expectedParentVersionID, versionID}
	if s.publishFn != nil {
		return s.publishFn(
			ctx,
			projectHash,
			expectedParentVersionID,
			versionID,
		)
	}
	if s.publishErr != nil {
		return ActiveManifest{}, s.publishErr
	}
	if err := checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	next := s.publishResult
	s.active = next
	s.activeErr = nil
	return next, nil
}

func newPublishTestHarness(
	t *testing.T,
	f *serviceFixture,
	graph staleGraph,
) (*publishTestStore, *Service) {
	t.Helper()
	stale, _ := newStaleHarness(t, f, graph, true)
	store := &publishTestStore{
		staleStore:      stale,
		findReportCalls: make(map[ReportKind]int),
	}
	next := store.active
	next.Generation++
	next.UpdatedAt = next.UpdatedAt.Add(time.Minute)
	store.publishResult = staleRehashActive(t, next)
	f.killSwitch.calls = 0
	f.reader.modeCalls = 0
	f.reader.getCalls = 0
	f.baseSource.calls = 0
	f.clock.calls = 0
	return store, newStaleService(t, f, store, f.baseSource)
}

func newPublishTestServiceWithPolicy(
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

func publishTestReportForDecision(
	t *testing.T,
	projectHash string,
	raw RunnerReport,
	decision GateDecision,
	now time.Time,
) EvaluationReport {
	t.Helper()
	decision.ContentSHA256 = ""
	contentSHA, err := gateDecisionContentSHA(decision)
	if err != nil {
		t.Fatalf("gateDecisionContentSHA: %v", err)
	}
	decision.ContentSHA256 = contentSHA
	report, err := newGateEvaluationReport(projectHash, raw, decision, now)
	if err != nil {
		t.Fatalf("newGateEvaluationReport: %v", err)
	}
	if err := validateEvaluationReportObject(report); err != nil {
		t.Fatalf("fabricated evaluation report invalid: %v", err)
	}
	return report
}

func publishTestPromoteDecision(
	t *testing.T,
	raw RunnerReport,
	policy GatePolicy,
) GateDecision {
	t.Helper()
	decision := Decide(raw, policy)
	decision.Decision = "promote"
	decision.ReasonCodes = []string{"ok"}
	if decision.BootstrapSeed == 0 {
		decision.BootstrapSeed = 1
	}
	return decision
}

func publishTestRejectDecision(decision GateDecision) GateDecision {
	decision.Decision = "reject"
	decision.ReasonCodes = []string{"insufficient_samples"}
	return decision
}

func publishTestGraphWithPromotion(
	t *testing.T,
	f *serviceFixture,
	graph staleGraph,
	promotionRaw RunnerReport,
	promotion EvaluationReport,
) staleGraph {
	t.Helper()
	version := graph.version
	version.ID = ""
	version.ContentSHA256 = ""
	version.PromotionReportID = promotion.ID
	contentSHA, err := versionContentSHA(version)
	if err != nil {
		t.Fatalf("versionContentSHA: %v", err)
	}
	version.ContentSHA256 = contentSHA
	version.ID = versionIDPrefix + contentSHA

	finalRaw := cloneReport(graph.finalRaw)
	finalRaw.TargetVersionID = version.ID
	gateTestRehash(t, &finalRaw)
	finalDecision := Decide(finalRaw, gateTestPolicy())
	if finalDecision.Decision != "promote" {
		t.Fatalf(
			"rebuilt final decision = %q (%v), want promote",
			finalDecision.Decision,
			finalDecision.ReasonCodes,
		)
	}
	final, err := newGateEvaluationReport(
		f.projectHash,
		finalRaw,
		finalDecision,
		f.now,
	)
	if err != nil {
		t.Fatalf("newGateEvaluationReport final: %v", err)
	}
	return staleGraph{
		candidate:    graph.candidate,
		promotionRaw: promotionRaw,
		promotion:    promotion,
		finalRaw:     finalRaw,
		final:        final,
		version:      version,
	}
}

func publishTestFindEvents(events []string) []string {
	found := make([]string, 0, len(events))
	for _, event := range events {
		if strings.HasPrefix(event, "find_") {
			found = append(found, event)
		}
	}
	return found
}

func requirePublishTestBlocked(
	t *testing.T,
	store *publishTestStore,
	before ActiveManifest,
) {
	t.Helper()
	if store.publishCalls != 0 {
		t.Fatalf("store.Publish calls = %d, want 0", store.publishCalls)
	}
	if !reflect.DeepEqual(store.active, before) {
		t.Fatal("blocked Publish mutated active manifest")
	}
}

func requirePublishTestFinalFailure(t *testing.T, err error) {
	t.Helper()
	requireErrorIs(t, err, ErrGateNotPromoted)
	requireErrorClass(t, err, ErrorClassFinalConfirmationFailed)
	want := ErrGateNotPromoted.Error() + ": final_confirmation_failed"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func requirePublishTestEvents(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %v, want %v", got, want)
		}
	}
}

func TestPublish_RequiresPromotionAndFinalReports(t *testing.T) {
	ctx := context.Background()

	t.Run("succeeds with fake store", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)

		got, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		if err != nil {
			t.Fatalf("Publish: %v", err)
		}
		if !reflect.DeepEqual(got, store.publishResult) {
			t.Fatalf("Publish manifest = %#v, want %#v", got, store.publishResult)
		}
		if store.publishCalls != 1 ||
			!reflect.DeepEqual(store.publishArgs, []string{
				f.projectHash,
				storeBaseParentVersionID,
				graph.version.ID,
			}) {
			t.Fatalf(
				"store.Publish calls=%d args=%v",
				store.publishCalls,
				store.publishArgs,
			)
		}
		if !reflect.DeepEqual(store.active, store.publishResult) {
			t.Fatal("store.Publish did not observe manifest update")
		}
		if len(store.events) < 4 {
			t.Fatalf("store events = %v, want at least four events", store.events)
		}
		requirePublishTestEvents(t, store.events[:4], []string{
			"load_version",
			"find_promotion",
			"load_candidate",
			"find_final",
		})
		if len(store.findReportFilters) < 2 {
			t.Fatalf("find report filters = %#v", store.findReportFilters)
		}
		fingerprint := graph.version.CandidateFingerprint
		wantPromotion := ReportFilter{
			Kind:                 ReportPromotion,
			CandidateID:          graph.version.CandidateID,
			PolicySHA256:         graph.version.PolicySHA256,
			CandidateFingerprint: &fingerprint,
		}
		wantFinal := ReportFilter{
			Kind:                 ReportFinal,
			CandidateID:          graph.version.CandidateID,
			TargetVersionID:      graph.version.ID,
			PolicySHA256:         graph.version.PolicySHA256,
			CandidateFingerprint: &fingerprint,
		}
		if !reflect.DeepEqual(store.findReportFilters[0], wantPromotion) ||
			!reflect.DeepEqual(store.findReportFilters[1], wantFinal) {
			t.Fatalf(
				"find report filters = %#v, want %#v then %#v",
				store.findReportFilters[:2],
				wantPromotion,
				wantFinal,
			)
		}
		if f.killSwitch.calls != 2 || f.reader.modeCalls != 2 ||
			f.reader.getCalls != 2 || f.clock.calls != 2 ||
			f.baseSource.calls != 1 {
			t.Fatalf(
				"publish dependency calls kill/mode/get/clock/base=%d/%d/%d/%d/%d, want 2/2/2/2/1",
				f.killSwitch.calls,
				f.reader.modeCalls,
				f.reader.getCalls,
				f.clock.calls,
				f.baseSource.calls,
			)
		}
	})

	t.Run("succeeds with FileVersionStore", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store := newStaleFileStore(t, ctx, f, graph, false)
		service := newStaleService(t, f, store, f.baseSource)

		got, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		if err != nil {
			t.Fatalf("Publish: %v", err)
		}
		if got.ActiveVersionID != graph.version.ID ||
			got.Generation != 1 ||
			got.PreviousGoodVersionID != "" ||
			!reflect.DeepEqual(got.Dependencies, graph.dependencies()) {
			t.Fatalf("published manifest = %#v", got)
		}
		active, err := store.Active(ctx, f.projectHash)
		if err != nil {
			t.Fatalf("Active: %v", err)
		}
		if !reflect.DeepEqual(active, got) {
			t.Fatalf("stored active = %#v, want %#v", active, got)
		}
	})

	t.Run("missing promotion report", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		store.findReportsResult = []EvaluationReport{graph.final}
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrNotFound)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
		})
		if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
			t.Fatal("missing promotion report reached later validation")
		}
	})

	t.Run("duplicate promotion reports", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		store.findReportsResult = []EvaluationReport{
			graph.promotion,
			graph.promotion,
			graph.final,
		}
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
		})
	})

	t.Run("corrupt promotion report", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		graph.promotion.ContentSHA256 = testSHA256("corrupt-promotion")
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
		})
	})

	t.Run("stored promotion decision is not promote", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		promotion := publishTestReportForDecision(
			t,
			f.projectHash,
			graph.promotionRaw,
			publishTestRejectDecision(graph.promotion.Decision),
			f.now,
		)
		graph = publishTestGraphWithPromotion(
			t,
			f,
			graph,
			graph.promotionRaw,
			promotion,
		)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrGateNotPromoted)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
		})
	})

	t.Run("missing final report", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		store.findReportsResult = []EvaluationReport{graph.promotion}
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requirePublishTestFinalFailure(t, err)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
			"load_candidate",
			"find_final",
		})
		if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
			t.Fatal("missing final report reached evidence or stale checks")
		}
	})

	t.Run("duplicate final reports", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		secondRaw := cloneReport(graph.finalRaw)
		secondRaw.CreatedAt = secondRaw.CreatedAt.Add(time.Minute)
		secondRaw.Cases[0].Candidate.MeanTokens += 10
		gateTestRehash(t, &secondRaw)
		secondDecision := Decide(secondRaw, gateTestPolicy())
		if secondDecision.Decision != "promote" {
			t.Fatalf(
				"second final decision = %q (%v), want promote",
				secondDecision.Decision,
				secondDecision.ReasonCodes,
			)
		}
		secondFinal, err := newGateEvaluationReport(
			f.projectHash,
			secondRaw,
			secondDecision,
			f.now,
		)
		if err != nil {
			t.Fatalf("newGateEvaluationReport second final: %v", err)
		}
		if err = validateEvaluationReportObject(secondFinal); err != nil {
			t.Fatalf("second final report invalid: %v", err)
		}
		store.findReportsResult = []EvaluationReport{
			graph.promotion,
			graph.final,
			secondFinal,
		}
		before := store.active

		_, err = service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrIDConflict)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
			"load_candidate",
			"find_final",
		})
		if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
			t.Fatal("duplicate final report reached evidence or stale checks")
		}
	})

	t.Run("corrupt final report", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		graph.final.ContentSHA256 = testSHA256("corrupt-final")
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
			"load_candidate",
			"find_final",
		})
	})

	t.Run("stored final decision is not promote", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		graph.final = publishTestReportForDecision(
			t,
			f.projectHash,
			graph.finalRaw,
			publishTestRejectDecision(graph.final.Decision),
			f.now,
		)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requirePublishTestFinalFailure(t, err)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
			"load_candidate",
			"find_final",
		})
		if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
			t.Fatal("non-promote final reached evidence or stale checks")
		}
	})
}

func TestPublish_RechecksEvidenceStillActive(t *testing.T) {
	ctx := context.Background()

	evidenceCases := []struct {
		name     string
		mutate   func(t *testing.T, f *serviceFixture)
		wantText string
	}{
		{
			name: "expired by current clock",
			mutate: func(_ *testing.T, f *serviceFixture) {
				f.clock.now = f.evidence[testEvidence1].ExpiresAt
			},
			wantText: ErrStale.Error() + ": evidence changed",
		},
		{
			name: "retired record not found",
			mutate: func(_ *testing.T, f *serviceFixture) {
				f.reader.getFn = func(
					context.Context,
					string,
					[]string,
					int,
				) ([]experience.Record, error) {
					return nil, fmt.Errorf("%w: retired", experience.ErrNotFound)
				}
			},
			wantText: ErrStale.Error() + ": evidence inactive",
		},
		{
			name: "record count changed",
			mutate: func(_ *testing.T, f *serviceFixture) {
				f.reader.getFn = func(
					context.Context,
					string,
					[]string,
					int,
				) ([]experience.Record, error) {
					return []experience.Record{}, nil
				}
			},
			wantText: ErrStale.Error() + ": evidence count changed",
		},
		{
			name: "record identity changed",
			mutate: func(_ *testing.T, f *serviceFixture) {
				f.reader.getFn = func(
					context.Context,
					string,
					[]string,
					int,
				) ([]experience.Record, error) {
					record := f.evidence[testEvidence1]
					record.ID = testEvidence2
					return []experience.Record{record}, nil
				}
			},
			wantText: ErrStale.Error() + ": evidence changed",
		},
		{
			name: "record outcome no longer valid",
			mutate: func(_ *testing.T, f *serviceFixture) {
				f.reader.getFn = func(
					context.Context,
					string,
					[]string,
					int,
				) ([]experience.Record, error) {
					record := f.evidence[testEvidence1]
					record.Outcome.Status = experience.OutcomeStatus("retired")
					return []experience.Record{record}, nil
				}
			},
			wantText: ErrStale.Error() + ": evidence changed",
		},
	}
	for _, testCase := range evidenceCases {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newPublishTestHarness(t, f, graph)
			before := store.active
			testCase.mutate(t, f)

			_, err := service.Publish(
				ctx,
				graph.version.ID,
				storeBaseParentVersionID,
				graph.version.ID,
			)
			requireErrorIs(t, err, ErrStale)
			requireErrorClass(t, err, ErrorClassStaleEvidence)
			if err == nil || err.Error() != testCase.wantText {
				t.Fatalf("error = %v, want %q", err, testCase.wantText)
			}
			requirePublishTestBlocked(t, store, before)
			if f.reader.getCalls != 1 {
				t.Fatalf("experience Get calls = %d, want 1", f.reader.getCalls)
			}
			if f.baseSource.calls != 0 {
				t.Fatal("stale evidence reached CheckStale")
			}
		})
	}

	t.Run("missing clock fails closed before evidence read", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		service.clock = nil

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrInvalidConfig)
		requirePublishTestBlocked(t, store, before)
		if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
			t.Fatal("missing clock reached evidence or stale checks")
		}
	})

	t.Run("evidence read errors are sanitized", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		secret := "secret-evidence-read-detail"
		f.reader.getFn = func(
			context.Context,
			string,
			[]string,
			int,
		) ([]experience.Record, error) {
			return nil, fmt.Errorf("%s: %w", secret, experience.ErrStoreBusy)
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrStoreBusy)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("evidence read error leaked detail: %v", err)
		}
		requirePublishTestBlocked(t, store, before)
	})
}

func TestPublish_ValidatesApprovalAndParent(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	graph := newStaleGraph(t, f, storeBaseParentVersionID)
	store, service := newPublishTestHarness(t, f, graph)
	before := store.active
	otherVersionID := versionIDPrefix + testSHA256("other-version")

	testCases := []struct {
		name       string
		versionID  string
		parent     string
		approve    string
		want       error
		wantEvents []string
	}{
		{
			name:       "empty version",
			versionID:  "",
			parent:     storeBaseParentVersionID,
			approve:    "",
			want:       ErrInvalidCandidate,
			wantEvents: []string{},
		},
		{
			name:       "malformed version",
			versionID:  "not-a-version",
			parent:     storeBaseParentVersionID,
			approve:    "not-a-version",
			want:       ErrInvalidCandidate,
			wantEvents: []string{},
		},
		{
			name:       "empty parent",
			versionID:  graph.version.ID,
			parent:     "",
			approve:    graph.version.ID,
			want:       ErrInvalidCandidate,
			wantEvents: []string{},
		},
		{
			name:       "malformed parent",
			versionID:  graph.version.ID,
			parent:     "not-a-parent",
			approve:    graph.version.ID,
			want:       ErrInvalidCandidate,
			wantEvents: []string{},
		},
		{
			name:       "approval mismatch",
			versionID:  graph.version.ID,
			parent:     storeBaseParentVersionID,
			approve:    otherVersionID,
			want:       ErrInvalidCandidate,
			wantEvents: []string{},
		},
		{
			name:       "approval missing",
			versionID:  graph.version.ID,
			parent:     storeBaseParentVersionID,
			approve:    "",
			want:       ErrInvalidCandidate,
			wantEvents: []string{},
		},
		{
			name:       "version parent mismatch",
			versionID:  graph.version.ID,
			parent:     otherVersionID,
			approve:    graph.version.ID,
			want:       ErrCASConflict,
			wantEvents: []string{"load_version"},
		},
		{
			name:       "missing version",
			versionID:  otherVersionID,
			parent:     storeBaseParentVersionID,
			approve:    otherVersionID,
			want:       ErrNotFound,
			wantEvents: []string{"load_version"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			start := len(store.events)
			_, err := service.Publish(
				ctx,
				testCase.versionID,
				testCase.parent,
				testCase.approve,
			)
			requireErrorIs(t, err, testCase.want)
			requirePublishTestBlocked(t, store, before)
			gotEvents := append([]string{}, store.events[start:]...)
			requirePublishTestEvents(t, gotEvents, testCase.wantEvents)
		})
	}
}

func TestPublish_KillSwitchFirstAndFinalRecheck(t *testing.T) {
	ctx := context.Background()

	t.Run("disabled promote mode returns ErrDisabled before dependencies", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		f.killSwitch.active = true
		service.mode = ModeDisabled
		service.cfg.Mode = ModePromote

		_, err := service.Publish(ctx, "bad-version", "bad-parent", "bad-approval")
		requireErrorIs(t, err, ErrDisabled)
		requirePublishTestBlocked(t, store, before)
		if f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 ||
			len(store.events) != 0 {
			t.Fatalf(
				"disabled publish touched dependencies: kill switch calls=%d mode calls=%d events=%v",
				f.killSwitch.calls,
				f.reader.modeCalls,
				store.events,
			)
		}
	})

	t.Run("kill switch error is sanitized", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		secret := "secret-kill-switch-detail"
		f.killSwitch.err = errors.New(secret)

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrKillSwitch)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("kill switch error leaked detail: %v", err)
		}
		requirePublishTestBlocked(t, store, before)
		if len(store.events) != 0 {
			t.Fatalf("kill switch error touched store: %v", store.events)
		}
	})

	t.Run("nil kill switch fails closed", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		service.killSwitch = nil

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrInvalidConfig)
		requirePublishTestBlocked(t, store, before)
		if len(store.events) != 0 {
			t.Fatalf("nil kill switch touched store: %v", store.events)
		}
	})

	t.Run("kill switch rechecked immediately before store mutation", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		f.killSwitch.onCall = func(call int) {
			if call >= 2 {
				f.killSwitch.active = true
			}
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrKillSwitch)
		requirePublishTestBlocked(t, store, before)
		if f.killSwitch.calls != 2 {
			t.Fatalf("kill switch calls = %d, want 2", f.killSwitch.calls)
		}
		if f.reader.getCalls != 2 || f.reader.modeCalls != 1 ||
			f.baseSource.calls != 1 {
			t.Fatalf(
				"final recheck occurred too early: evidence=%d mode=%d base=%d",
				f.reader.getCalls,
				f.reader.modeCalls,
				f.baseSource.calls,
			)
		}
	})
}

func TestPublish_EvaluateAndExperienceGate(t *testing.T) {
	ctx := context.Background()

	t.Run("runtime mode must be evaluate", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		service.mode = ModeDisabled

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrDisabled)
		requirePublishTestBlocked(t, store, before)
		if len(store.events) != 0 ||
			f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 {
			t.Fatalf(
				"disabled runtime touched dependencies: events=%v kill switch calls=%d mode calls=%d",
				store.events,
				f.killSwitch.calls,
				f.reader.modeCalls,
			)
		}
	})

	t.Run("configured mode must be evaluate", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		service.cfg.Mode = ModePromote

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrDisabled)
		requirePublishTestBlocked(t, store, before)
		if len(store.events) != 0 || f.reader.modeCalls != 0 {
			t.Fatalf(
				"promote mode touched dependencies: events=%v mode calls=%d",
				store.events,
				f.reader.modeCalls,
			)
		}
	})

	for _, testCase := range []struct {
		name string
		mode experience.Mode
	}{
		{"experience off", experience.ModeOff},
		{"invalid experience mode", experience.Mode("unexpected")},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newPublishTestHarness(t, f, graph)
			before := store.active
			f.reader.mode = testCase.mode

			_, err := service.Publish(
				ctx,
				graph.version.ID,
				storeBaseParentVersionID,
				graph.version.ID,
			)
			requireErrorIs(t, err, ErrDisabled)
			requirePublishTestBlocked(t, store, before)
			if len(store.events) != 0 || f.reader.modeCalls != 1 {
				t.Fatalf(
					"blocked experience touched store: events=%v mode calls=%d",
					store.events,
					f.reader.modeCalls,
				)
			}
		})
	}

	t.Run("experience mode turns off after initial gate", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		baseline := testCloneBaseSnapshot(f.baseSource.snapshot)
		f.baseSource.loadFn = func(
			context.Context,
			int,
		) (BaseAssetSnapshot, error) {
			f.reader.mode = experience.ModeOff
			return baseline, nil
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrDisabled)
		requirePublishTestBlocked(t, store, before)
		if f.reader.modeCalls != 2 || f.reader.getCalls != 2 ||
			f.killSwitch.calls != 2 {
			t.Fatalf(
				"terminal experience calls mode/get/kill=%d/%d/%d, want 2/2/2",
				f.reader.modeCalls,
				f.reader.getCalls,
				f.killSwitch.calls,
			)
		}
	})

	t.Run("context cancellation wins over terminal experience off", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		modeCalls := 0
		f.reader.onMode = func() {
			modeCalls++
			if modeCalls == 2 {
				f.reader.mode = experience.ModeOff
				cancel()
			}
		}

		_, err := service.Publish(
			callCtx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if errors.Is(err, ErrDisabled) {
			t.Fatalf("Publish error = %v, context cancellation did not win", err)
		}
		requirePublishTestBlocked(t, store, before)
		if f.reader.modeCalls != 2 || f.reader.getCalls != 2 {
			t.Fatalf(
				"terminal cancellation calls mode/get=%d/%d, want 2/2",
				f.reader.modeCalls,
				f.reader.getCalls,
			)
		}
	})

	t.Run("missing experience dependency fails closed", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		service.experience = nil

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrInvalidConfig)
		requirePublishTestBlocked(t, store, before)
		if len(store.events) != 0 {
			t.Fatalf("missing experience touched store: %v", store.events)
		}
	})

	t.Run("kill switch precedes experience mode", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		f.killSwitch.active = true
		f.reader.mode = experience.ModeOff

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrKillSwitch)
		requirePublishTestBlocked(t, store, before)
		if f.reader.modeCalls != 0 || len(store.events) != 0 {
			t.Fatalf(
				"kill switch did not precede experience: mode calls=%d events=%v",
				f.reader.modeCalls,
				store.events,
			)
		}
	})
}

func TestPublish_RechecksTrustedEvaluatorAndIsolation(t *testing.T) {
	ctx := context.Background()
	policy := gateTestPolicy()

	type reportCase struct {
		name      string
		mutateRaw func(*RunnerReport)
		want      error
		wantText  string
	}
	cases := []reportCase{
		{
			name: "untrusted runner",
			mutateRaw: func(raw *RunnerReport) {
				raw.Runner.ID = "runner-rogue"
			},
			want:     ErrGateNotPromoted,
			wantText: ErrGateNotPromoted.Error() + ": untrusted evaluator",
		},
		{
			name: "untrusted verifier",
			mutateRaw: func(raw *RunnerReport) {
				raw.Verifier.ID = "verifier-rogue"
			},
			want:     ErrGateNotPromoted,
			wantText: ErrGateNotPromoted.Error() + ": untrusted evaluator",
		},
		{
			name: "unverified runner isolation",
			mutateRaw: func(raw *RunnerReport) {
				raw.Runner.Isolation.Verified = false
			},
			want:     ErrIsolationUnverified,
			wantText: ErrIsolationUnverified.Error() + ": isolation attestation",
		},
		{
			name: "unverified verifier isolation",
			mutateRaw: func(raw *RunnerReport) {
				raw.Verifier.Isolation.Verified = false
			},
			want:     ErrIsolationUnverified,
			wantText: ErrIsolationUnverified.Error() + ": isolation attestation",
		},
	}

	t.Run("promotion reports", func(t *testing.T) {
		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				raw := cloneReport(graph.promotionRaw)
				testCase.mutateRaw(&raw)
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
				graph = publishTestGraphWithPromotion(
					t,
					f,
					graph,
					raw,
					promotion,
				)
				store, service := newPublishTestHarness(t, f, graph)
				before := store.active

				_, err := service.Publish(
					ctx,
					graph.version.ID,
					storeBaseParentVersionID,
					graph.version.ID,
				)
				requireErrorIs(t, err, testCase.want)
				if err == nil || err.Error() != testCase.wantText {
					t.Fatalf("error = %v, want %q", err, testCase.wantText)
				}
				requirePublishTestBlocked(t, store, before)
				if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
					t.Fatal("untrusted promotion reached evidence or stale checks")
				}
			})
		}
	})

	t.Run("final reports", func(t *testing.T) {
		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				raw := cloneReport(graph.finalRaw)
				testCase.mutateRaw(&raw)
				gateTestRehash(t, &raw)
				if err := ValidateRunnerReport(raw); err != nil {
					t.Fatalf("mutated final raw invalid: %v", err)
				}
				graph.finalRaw = raw
				graph.final = publishTestReportForDecision(
					t,
					f.projectHash,
					raw,
					publishTestPromoteDecision(t, raw, policy),
					f.now,
				)
				store, service := newPublishTestHarness(t, f, graph)
				before := store.active

				_, err := service.Publish(
					ctx,
					graph.version.ID,
					storeBaseParentVersionID,
					graph.version.ID,
				)
				requireErrorIs(t, err, testCase.want)
				if err == nil || err.Error() != testCase.wantText {
					t.Fatalf("error = %v, want %q", err, testCase.wantText)
				}
				requirePublishTestBlocked(t, store, before)
				if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
					t.Fatal("untrusted final reached evidence or stale checks")
				}
			})
		}
	})
}

func TestPublish_RechecksStoredGateDecisions(t *testing.T) {
	ctx := context.Background()

	t.Run("promotion decision must match pure Decide", func(t *testing.T) {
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
		graph = publishTestGraphWithPromotion(
			t,
			f,
			graph,
			graph.promotionRaw,
			promotion,
		)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		requirePublishTestBlocked(t, store, before)
		if f.reader.getCalls != 0 {
			t.Fatal("mismatched promotion decision reached evidence recheck")
		}
	})

	t.Run("final decision must match pure Decide", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		decision := graph.final.Decision
		decision.BootstrapSeed++
		if decision.BootstrapSeed == 0 {
			decision.BootstrapSeed = 1
		}
		graph.final = publishTestReportForDecision(
			t,
			f.projectHash,
			graph.finalRaw,
			decision,
			f.now,
		)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		requirePublishTestBlocked(t, store, before)
		if f.reader.getCalls != 0 {
			t.Fatal("mismatched final decision reached evidence recheck")
		}
	})
}

func TestPublish_PolicyAndStaleFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("current gate policy drift returns stale", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newPublishTestHarness(t, f, graph)
		driftedPolicy := gateTestPolicy()
		driftedPolicy.MinCases = gateDefaultMinCases + 10
		service := newPublishTestServiceWithPolicy(t, f, store, driftedPolicy)
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrStale)
		requireErrorClass(t, err, ErrorClassNone)
		requirePublishTestBlocked(t, store, before)
		if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
			t.Fatal("policy drift reached evidence or CheckStale")
		}
	})

	t.Run("base dependency drift returns stale", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		baseline := testCloneBaseSnapshot(f.baseSource.snapshot)
		defer func() {
			f.baseSource.snapshot = baseline
		}()
		f.baseSource.snapshot.Fingerprint.BasePromptSHA256 = testSHA256(
			"drifted-base-prompt",
		)

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrStale)
		requirePublishTestBlocked(t, store, before)
		if f.reader.getCalls != 2 || f.baseSource.calls != 1 {
			t.Fatalf(
				"base drift checks: evidence calls=%d base calls=%d",
				f.reader.getCalls,
				f.baseSource.calls,
			)
		}
	})

	t.Run("active dependency drift returns stale", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		store.active.Dependencies.DevDatasetSHA256 = testSHA256(
			"drifted-active-dev",
		)
		store.active = staleRehashActive(t, store.active)
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrStale)
		requirePublishTestBlocked(t, store, before)
	})

	t.Run("corrupt active manifest fails stale check", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		store.active.ContentSHA256 = testSHA256("corrupt-active")
		before := store.active

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		requirePublishTestBlocked(t, store, before)
	})

	t.Run("base source failure is sanitized", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		secret := "secret-base-source-detail"
		f.baseSource.err = errors.New(secret)

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrIO)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("base source error leaked detail: %v", err)
		}
		requirePublishTestBlocked(t, store, before)
	})
}

func TestPublish_PromotionAndFinalOrdering(t *testing.T) {
	ctx := context.Background()

	t.Run("promotion lookup precedes candidate and final", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		if err != nil {
			t.Fatalf("Publish: %v", err)
		}
		if len(store.events) < 4 {
			t.Fatalf("store events = %v, want at least four events", store.events)
		}
		requirePublishTestEvents(t, store.events[:4], []string{
			"load_version",
			"find_promotion",
			"load_candidate",
			"find_final",
		})
	})

	t.Run("promotion lookup failure skips final", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		secret := "secret-find-promotion-detail"
		store.findReportsFn = func(
			ctx context.Context,
			_ string,
			_ ReportFilter,
			_ int,
		) ([]EvaluationReport, error) {
			if err := checkExecutionContext(ctx); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%s: %w", secret, ErrCorruptStore)
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrCorruptStore)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("report lookup error leaked detail: %v", err)
		}
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
		})
		if len(publishTestFindEvents(store.events)) != 1 {
			t.Fatalf("find events = %v, want promotion only", store.events)
		}
		if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
			t.Fatal("promotion lookup failure reached later validation")
		}
	})
}

func TestPublish_ContextCancellation(t *testing.T) {
	t.Run("nil context", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		var nilContext context.Context

		_, err := service.Publish(
			nilContext,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, ErrInvalidConfig)
		requirePublishTestBlocked(t, store, before)
		if f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 ||
			len(store.events) != 0 {
			t.Fatal("nil context touched dependencies")
		}
	})

	for _, testCase := range []struct {
		name       string
		newContext func() (context.Context, context.CancelFunc)
		want       error
	}{
		{
			name: "canceled before call",
			newContext: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, cancel
			},
			want: context.Canceled,
		},
		{
			name: "deadline exceeded before call",
			newContext: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(
					context.Background(),
					time.Now().Add(-time.Second),
				)
			},
			want: context.DeadlineExceeded,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, service := newPublishTestHarness(t, f, graph)
			before := store.active
			ctx, cancel := testCase.newContext()
			defer cancel()

			_, err := service.Publish(
				ctx,
				graph.version.ID,
				storeBaseParentVersionID,
				graph.version.ID,
			)
			requireErrorIs(t, err, testCase.want)
			requirePublishTestBlocked(t, store, before)
			if f.killSwitch.calls != 0 ||
				f.reader.modeCalls != 0 ||
				len(store.events) != 0 {
				t.Fatal("pre-canceled context touched dependencies")
			}
		})
	}

	t.Run("cancel during initial kill switch", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.killSwitch.onCall = func(int) {
			cancel()
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		requirePublishTestBlocked(t, store, before)
		if f.killSwitch.calls != 1 ||
			f.reader.modeCalls != 0 ||
			len(store.events) != 0 {
			t.Fatalf(
				"kill switch cancellation calls=%d mode calls=%d events=%v",
				f.killSwitch.calls,
				f.reader.modeCalls,
				store.events,
			)
		}
	})

	t.Run("cancel during promotion lookup", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		store.findReportsFn = func(
			context.Context,
			string,
			ReportFilter,
			int,
		) ([]EvaluationReport, error) {
			cancel()
			return nil, errors.New("ignored find error")
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		requirePublishTestBlocked(t, store, before)
		requirePublishTestEvents(t, store.events, []string{
			"load_version",
			"find_promotion",
		})
	})

	t.Run("cancel during evidence recheck", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.reader.getFn = func(
			context.Context,
			string,
			[]string,
			int,
		) ([]experience.Record, error) {
			cancel()
			return nil, nil
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		requirePublishTestBlocked(t, store, before)
		if f.reader.getCalls != 1 || f.baseSource.calls != 0 {
			t.Fatalf(
				"evidence cancellation calls: evidence=%d base=%d",
				f.reader.getCalls,
				f.baseSource.calls,
			)
		}
	})

	t.Run("cancel during final kill switch", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.killSwitch.onCall = func(call int) {
			if call == 2 {
				cancel()
			}
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		requirePublishTestBlocked(t, store, before)
		if f.killSwitch.calls != 2 || f.reader.getCalls != 2 ||
			f.baseSource.calls != 1 {
			t.Fatalf(
				"final cancellation calls: kill=%d evidence=%d base=%d",
				f.killSwitch.calls,
				f.reader.getCalls,
				f.baseSource.calls,
			)
		}
	})

	t.Run("cancel during store publish wins over store error", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newPublishTestHarness(t, f, graph)
		before := store.active
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		secret := "secret-publish-error-detail"
		store.publishFn = func(
			context.Context,
			string,
			string,
			string,
		) (ActiveManifest, error) {
			cancel()
			return ActiveManifest{}, fmt.Errorf("%s: %w", secret, ErrIO)
		}

		_, err := service.Publish(
			ctx,
			graph.version.ID,
			storeBaseParentVersionID,
			graph.version.ID,
		)
		requireErrorIs(t, err, context.Canceled)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("post-publish cancellation leaked store detail: %v", err)
		}
		if store.publishCalls != 1 {
			t.Fatalf("store.Publish calls = %d, want 1", store.publishCalls)
		}
		if !reflect.DeepEqual(store.active, before) {
			t.Fatal("canceled publish mutated active manifest")
		}
	})
}

func TestPublish_MapsStoreFailuresSafely(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	graph := newStaleGraph(t, f, storeBaseParentVersionID)
	store, service := newPublishTestHarness(t, f, graph)
	before := store.active
	secret := "secret-store-publish-detail"

	testCases := []struct {
		name     string
		err      error
		want     error
		wantText string
	}{
		{
			name:     "cas conflict",
			err:      fmt.Errorf("%s: %w", secret, ErrCASConflict),
			want:     ErrCASConflict,
			wantText: ErrCASConflict.Error() + ": publish version",
		},
		{
			name:     "stale",
			err:      fmt.Errorf("%s: %w", secret, ErrStale),
			want:     ErrStale,
			wantText: ErrStale.Error() + ": publish version",
		},
		{
			name:     "store busy",
			err:      fmt.Errorf("%s: %w", secret, ErrStoreBusy),
			want:     ErrStoreBusy,
			wantText: ErrStoreBusy.Error() + ": publish version",
		},
		{
			name:     "corrupt store",
			err:      fmt.Errorf("%s: %w", secret, ErrCorruptStore),
			want:     ErrCorruptStore,
			wantText: ErrCorruptStore.Error() + ": publish version",
		},
		{
			name:     "id conflict",
			err:      fmt.Errorf("%s: %w", secret, ErrIDConflict),
			want:     ErrIDConflict,
			wantText: ErrIDConflict.Error() + ": publish version",
		},
		{
			name:     "io",
			err:      fmt.Errorf("%s: %w", secret, ErrIO),
			want:     ErrIO,
			wantText: ErrIO.Error() + ": publish version",
		},
		{
			name:     "unknown error",
			err:      errors.New(secret),
			want:     ErrIO,
			wantText: ErrIO.Error() + ": publish version",
		},
		{
			name:     "wrapped context cancellation",
			err:      fmt.Errorf("%s: %w", secret, context.Canceled),
			want:     context.Canceled,
			wantText: context.Canceled.Error(),
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			store.publishErr = testCase.err
			calls := store.publishCalls

			got, err := service.Publish(
				ctx,
				graph.version.ID,
				storeBaseParentVersionID,
				graph.version.ID,
			)
			requireErrorIs(t, err, testCase.want)
			if err == nil || err.Error() != testCase.wantText {
				t.Fatalf("error = %v, want %q", err, testCase.wantText)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("Publish leaked store detail: %v", err)
			}
			if !reflect.DeepEqual(got, ActiveManifest{}) {
				t.Fatalf("Publish manifest = %#v, want zero", got)
			}
			if store.publishCalls != calls+1 {
				t.Fatalf(
					"store.Publish calls = %d, want %d",
					store.publishCalls,
					calls+1,
				)
			}
			if !reflect.DeepEqual(store.active, before) {
				t.Fatal("failed Publish mutated active manifest")
			}
		})
	}
}
