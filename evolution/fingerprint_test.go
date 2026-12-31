package evolution

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"zoomClient/experience"
)

type fakeInspectingExperienceReader struct {
	*fakeExperienceReader

	inspectCalls int
	inspectFn    func(
		ctx context.Context,
		projectID string,
		ids []string,
		call int,
	) ([]experience.Record, error)
}

func (r *fakeInspectingExperienceReader) InspectRecords(
	ctx context.Context,
	projectID string,
	ids []string,
) ([]experience.Record, error) {
	r.inspectCalls++
	if r.inspectFn != nil {
		return r.inspectFn(
			ctx,
			projectID,
			append([]string(nil), ids...),
			r.inspectCalls,
		)
	}
	return nil, fmt.Errorf("%w: unexpected InspectRecords", experience.ErrInvalidQuery)
}

func TestStaleDetection_InvalidatesAllDependencies(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	graph := newStaleGraph(t, f, storeBaseParentVersionID)
	baselineBase := testCloneBaseSnapshot(f.baseSource.snapshot)

	t.Run("fresh result with and without active", func(t *testing.T) {
		for _, withActive := range []bool{true, false} {
			_, service := newStaleHarness(t, f, graph, withActive)
			requireFreshStale(t, service, ctx, graph.version.ID)
		}
	})

	t.Run("base dependency drifts", func(t *testing.T) {
		cases := []struct {
			reason string
			set    func(*BaseFingerprint, string)
		}{
			{"base_prompt", func(b *BaseFingerprint, v string) { b.BasePromptSHA256 = v }},
			{"base_skills", func(b *BaseFingerprint, v string) { b.BaseSkillsSHA256 = v }},
			{"tool_schema", func(b *BaseFingerprint, v string) { b.ToolSchemaSHA256 = v }},
			{"permission_policy", func(b *BaseFingerprint, v string) { b.PermissionPolicySHA256 = v }},
			{"model_identity", func(b *BaseFingerprint, v string) { b.ModelIdentitySHA256 = v }},
			{"runtime_schema", func(b *BaseFingerprint, v string) { b.RuntimeSchemaSHA256 = v }},
		}
		for _, testCase := range cases {
			t.Run(testCase.reason, func(t *testing.T) {
				f.baseSource.snapshot = testCloneBaseSnapshot(baselineBase)
				defer func() { f.baseSource.snapshot = testCloneBaseSnapshot(baselineBase) }()
				testCase.set(&f.baseSource.snapshot.Fingerprint, testSHA256(testCase.reason))
				_, service := newStaleHarness(t, f, graph, true)
				requireStaleReasons(t, service, ctx, graph.version.ID, testCase.reason)
			})
		}
	})

	t.Run("frozen dependency and active drifts", func(t *testing.T) {
		cases := []struct {
			reason string
			set    func(*ActiveDependencies, string)
		}{
			{"dev_dataset", func(d *ActiveDependencies, v string) { d.DevDatasetSHA256 = v }},
			{"promo_dataset", func(d *ActiveDependencies, v string) { d.PromoDatasetSHA256 = v }},
			{"final_dataset", func(d *ActiveDependencies, v string) { d.FinalDatasetSHA256 = v }},
			{"policy", func(d *ActiveDependencies, v string) { d.PolicySHA256 = v }},
			{"promotion_report", func(d *ActiveDependencies, v string) { d.PromotionReportSHA256 = v }},
			{"final_report", func(d *ActiveDependencies, v string) { d.FinalReportSHA256 = v }},
		}
		for _, testCase := range cases {
			t.Run(testCase.reason, func(t *testing.T) {
				store, service := newStaleHarness(t, f, graph, true)
				testCase.set(&store.active.Dependencies, testSHA256(testCase.reason))
				store.active = staleRehashActive(t, store.active)
				requireStaleReasons(t, service, ctx, graph.version.ID, testCase.reason)
			})
		}

		t.Run("active_dependency", func(t *testing.T) {
			store, service := newStaleHarness(t, f, graph, true)
			store.active.PreviousGoodVersionID =
				versionIDPrefix + testSHA256("previous-good-drift")
			store.active = staleRehashActive(t, store.active)
			requireStaleReasons(t, service, ctx, graph.version.ID, "active_dependency")
		})

		t.Run("sorted and deduplicated", func(t *testing.T) {
			f.baseSource.snapshot = testCloneBaseSnapshot(baselineBase)
			defer func() { f.baseSource.snapshot = testCloneBaseSnapshot(baselineBase) }()
			f.baseSource.snapshot.Fingerprint.BasePromptSHA256 = testSHA256("current-prompt")
			store, service := newStaleHarness(t, f, graph, true)
			store.active.Dependencies.Base.BasePromptSHA256 = testSHA256("active-prompt")
			store.active.Dependencies.DevDatasetSHA256 = testSHA256("active-dev")
			store.active.Dependencies.PolicySHA256 = testSHA256("active-policy")
			store.active.Dependencies.FinalReportSHA256 = testSHA256("active-final-report")
			store.active = staleRehashActive(t, store.active)
			requireStaleReasons(
				t, service, ctx, graph.version.ID,
				"base_prompt", "dev_dataset", "final_report", "policy",
			)
		})
	})

	t.Run("file store validation and read-only failure", func(t *testing.T) {
		store := newStaleFileStore(t, ctx, f, graph, true)
		service := newStaleService(t, f, store, f.baseSource)
		requireFreshStale(t, service, ctx, graph.version.ID)

		withoutActive := newStaleFileStore(t, ctx, f, graph, false)
		requireFreshStale(
			t,
			newStaleService(t, f, withoutActive, f.baseSource),
			ctx,
			graph.version.ID,
		)

		f.baseSource.snapshot = testCloneBaseSnapshot(baselineBase)
		f.baseSource.snapshot.Fingerprint.BasePromptSHA256 = testSHA256("file-store-drift")
		requireStaleReasons(t, service, ctx, graph.version.ID, "base_prompt")
		f.baseSource.snapshot = testCloneBaseSnapshot(baselineBase)

		root := t.TempDir()
		_, err := newStaleService(t, f, NewFileVersionStore(root), f.baseSource).
			CheckStale(ctx, graph.version.ID)
		requireErrorIs(t, err, ErrNotFound)
		entries, readErr := os.ReadDir(root)
		if readErr != nil || len(entries) != 0 {
			t.Fatalf("CheckStale created missing project: entries=%v err=%v", entries, readErr)
		}

		corruptStore := newStaleFileStore(t, ctx, f, graph, true)
		projectDir, err := corruptStore.projectDir(f.projectHash)
		if err != nil {
			t.Fatalf("projectDir: %v", err)
		}
		if err = os.Remove(filepath.Join(
			projectDir,
			storeCandidatesDirectoryName,
			graph.candidate.ID+".json",
		)); err != nil {
			t.Fatalf("remove candidate: %v", err)
		}
		_, err = newStaleService(t, f, corruptStore, f.baseSource).
			CheckStale(ctx, graph.version.ID)
		requireErrorIs(t, err, ErrNotFound)
	})

	t.Run("context cancellation", func(t *testing.T) {
		store, service := newStaleHarness(t, f, graph, true)
		baseCalls := f.baseSource.calls
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := service.CheckStale(canceled, graph.version.ID)
		requireErrorIs(t, err, context.Canceled)
		if store.loadVersionCalls != 0 || store.activeCalls != 0 ||
			f.baseSource.calls != baseCalls {
			t.Fatal("canceled CheckStale touched dependencies")
		}

		cancelDuringBase, cancelBase := context.WithCancel(ctx)
		defer cancelBase()
		f.baseSource.loadFn = func(context.Context, int) (BaseAssetSnapshot, error) {
			cancelBase()
			return testCloneBaseSnapshot(baselineBase), nil
		}
		defer func() { f.baseSource.loadFn = nil }()
		_, err = service.CheckStale(cancelDuringBase, graph.version.ID)
		requireErrorIs(t, err, context.Canceled)
	})

	t.Run("invalid corrupt and missing objects", func(t *testing.T) {
		cases := []struct {
			name, versionID string
			want            error
			mutate          func(*staleStore)
		}{
			{"invalid version id", "invalid", ErrInvalidCandidate, nil},
			{"missing version", "", ErrNotFound, func(s *staleStore) { delete(s.versions, graph.version.ID) }},
			{"corrupt version", "", ErrCorruptStore, func(s *staleStore) { s.versions[graph.version.ID] = Version{} }},
			{"missing candidate", "", ErrNotFound, func(s *staleStore) { s.loadCandidateErr = ErrNotFound }},
			{"corrupt candidate", "", ErrInvalidCandidate, func(s *staleStore) { s.candidate.ContentSHA256 = testSHA256("bad") }},
			{"missing promotion report", "", ErrNotFound, func(s *staleStore) { s.findReportsResult = []EvaluationReport{graph.final} }},
			{"corrupt promotion report", "", ErrCorruptStore, func(s *staleStore) { s.findReportsResult[0].ContentSHA256 = testSHA256("bad") }},
			{"missing final report", "", ErrGateNotPromoted, func(s *staleStore) { s.findReportsResult = []EvaluationReport{graph.promotion} }},
			{"corrupt final report", "", ErrCorruptStore, func(s *staleStore) { s.findReportsResult[1].ContentSHA256 = testSHA256("bad") }},
			{"corrupt active manifest", "", ErrCorruptStore, func(s *staleStore) { s.active.ContentSHA256 = testSHA256("bad") }},
		}
		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				store, service := newStaleHarness(t, f, graph, true)
				if testCase.mutate != nil {
					testCase.mutate(store)
				}
				versionID := testCase.versionID
				if versionID == "" {
					versionID = graph.version.ID
				}
				_, err := service.CheckStale(ctx, versionID)
				requireErrorIs(t, err, testCase.want)
			})
		}

		t.Run("sanitized active store error", func(t *testing.T) {
			store, service := newStaleHarness(t, f, graph, true)
			secret := "secret-active-error-/private/path"
			store.activeErr = fmt.Errorf("%s: %w", secret, ErrIO)
			_, err := service.CheckStale(ctx, graph.version.ID)
			requireErrorIs(t, err, ErrIO)
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("CheckStale leaked store detail: %v", err)
			}
		})

		t.Run("guards", func(t *testing.T) {
			store, service := newStaleHarness(t, f, graph, true)
			var nilContext context.Context
			_, err := service.CheckStale(nilContext, graph.version.ID)
			requireErrorIs(t, err, ErrInvalidConfig)

			missing, err := NewService(
				Config{Mode: ModeEvaluate}, testProjectID,
				ServiceDependencies{Store: store},
			)
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = missing.CheckStale(ctx, graph.version.ID)
			requireErrorIs(t, err, ErrInvalidConfig)

			noLoader, err := NewService(
				Config{Mode: ModeEvaluate}, testProjectID,
				ServiceDependencies{
					Store:      &fakeVersionStore{activeErr: ErrNotFound},
					BaseAssets: f.baseSource,
					Experience: f.reader,
					Clock:      f.clock,
				},
			)
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			_, err = noLoader.CheckStale(ctx, graph.version.ID)
			requireErrorIs(t, err, ErrInvalidConfig)

			mutated := []struct {
				name   string
				mutate func(*Service)
			}{
				{"store", func(s *Service) { s.store = nil }},
				{"base assets", func(s *Service) { s.baseAssets = nil }},
				{"experience", func(s *Service) { s.experience = nil }},
				{"clock", func(s *Service) { s.clock = nil }},
				{"project id", func(s *Service) { s.projectID = "" }},
				{"project hash", func(s *Service) { s.projectHash = "" }},
			}
			for _, testCase := range mutated {
				t.Run("missing "+testCase.name, func(t *testing.T) {
					_, mutatedService := newStaleHarness(t, f, graph, true)
					testCase.mutate(mutatedService)
					_, err := mutatedService.CheckStale(ctx, graph.version.ID)
					requireErrorIs(t, err, ErrInvalidConfig)
				})
			}
		})
	})
}

func TestStaleDetection_EvidenceFreshness(t *testing.T) {
	ctx := context.Background()

	t.Run("stale evidence variants", func(t *testing.T) {
		testCases := []struct {
			name   string
			mutate func(*serviceFixture)
		}{
			{
				name: "expired by injected clock",
				mutate: func(f *serviceFixture) {
					f.clock.now = f.evidence[testEvidence1].ExpiresAt
				},
			},
			{
				name: "retired or superseded record",
				mutate: func(f *serviceFixture) {
					f.reader.getFn = func(
						context.Context,
						string,
						[]string,
						int,
					) ([]experience.Record, error) {
						return nil, fmt.Errorf(
							"%w: superseded",
							experience.ErrNotFound,
						)
					}
				},
			},
			{
				name: "record count changed",
				mutate: func(f *serviceFixture) {
					f.reader.getFn = func(
						context.Context,
						string,
						[]string,
						int,
					) ([]experience.Record, error) {
						return []experience.Record{}, nil
					}
				},
			},
			{
				name: "record id changed",
				mutate: func(f *serviceFixture) {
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
			},
			{
				name: "record project changed",
				mutate: func(f *serviceFixture) {
					f.reader.getFn = func(
						context.Context,
						string,
						[]string,
						int,
					) ([]experience.Record, error) {
						record := f.evidence[testEvidence1]
						record.ProjectIDHash = testSHA256("other-evidence-project")
						return []experience.Record{record}, nil
					}
				},
			},
		}

		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				_, service := newStaleHarness(t, f, graph, true)
				testCase.mutate(f)

				requireStaleReasons(
					t,
					service,
					ctx,
					graph.version.ID,
					"stale_evidence",
				)
				if f.baseSource.calls != 1 {
					t.Fatalf(
						"base source calls = %d, want 1 after evidence staleness",
						f.baseSource.calls,
					)
				}
			})
		}
	})

	t.Run("combined reasons remain sorted and deduplicated", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		_, service := newStaleHarness(t, f, graph, true)
		f.baseSource.snapshot.Fingerprint.BasePromptSHA256 =
			testSHA256("stale-evidence-combined-base")
		f.clock.now = f.evidence[testEvidence1].ExpiresAt

		requireStaleReasons(
			t,
			service,
			ctx,
			graph.version.ID,
			"base_prompt",
			"stale_evidence",
		)
	})

	t.Run("reader errors remain fixed and sanitized", func(t *testing.T) {
		testCases := []struct {
			name    string
			readErr error
			want    error
			text    string
		}{
			{
				name: "store busy",
				readErr: fmt.Errorf(
					"%s: %w",
					"secret-evidence-detail-/private",
					experience.ErrStoreBusy,
				),
				want: ErrStoreBusy,
				text: ErrStoreBusy.Error() + ": experience store busy",
			},
			{
				name:    "opaque error",
				readErr: fmt.Errorf("%s", "secret-opaque-evidence-/private"),
				want:    ErrIO,
				text:    ErrIO.Error() + ": experience read failed",
			},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				_, service := newStaleHarness(t, f, graph, true)
				baseCalls := f.baseSource.calls
				f.reader.getFn = func(
					context.Context,
					string,
					[]string,
					int,
				) ([]experience.Record, error) {
					return nil, testCase.readErr
				}

				result, err := service.CheckStale(ctx, graph.version.ID)
				requireErrorIs(t, err, testCase.want)
				if !reflect.DeepEqual(result, StaleResult{}) {
					t.Fatalf("CheckStale result = %#v, want zero", result)
				}
				if err.Error() != testCase.text {
					t.Fatalf("error = %q, want %q", err.Error(), testCase.text)
				}
				if strings.Contains(err.Error(), "secret-") {
					t.Fatalf("CheckStale leaked reader detail: %v", err)
				}
				if f.baseSource.calls != baseCalls {
					t.Fatal("reader failure continued to base validation")
				}
			})
		}
	})

	t.Run("clock value errors remain fixed", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		_, service := newStaleHarness(t, f, graph, true)
		f.clock.now = time.Time{}

		result, err := service.CheckStale(ctx, graph.version.ID)
		requireErrorIs(t, err, ErrInvalidConfig)
		if !reflect.DeepEqual(result, StaleResult{}) {
			t.Fatalf("CheckStale result = %#v, want zero", result)
		}
		if err.Error() != ErrInvalidConfig.Error()+": clock value" {
			t.Fatalf("error = %q, want fixed clock value error", err)
		}
		if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
			t.Fatal("invalid clock reached reader or base validation")
		}
	})

	t.Run("context cancellation is preserved", func(t *testing.T) {
		t.Run("after clock read", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			_, service := newStaleHarness(t, f, graph, true)
			callCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			f.clock.nowFn = func(int) time.Time {
				cancel()
				return f.clock.now
			}

			result, err := service.CheckStale(callCtx, graph.version.ID)
			requireErrorIs(t, err, context.Canceled)
			if !reflect.DeepEqual(result, StaleResult{}) {
				t.Fatalf("CheckStale result = %#v, want zero", result)
			}
			if f.reader.getCalls != 0 || f.baseSource.calls != 0 {
				t.Fatal("post-clock cancellation reached reader or base")
			}
		})

		t.Run("during reader call", func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			_, service := newStaleHarness(t, f, graph, true)
			callCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			f.reader.getFn = func(
				context.Context,
				string,
				[]string,
				int,
			) ([]experience.Record, error) {
				cancel()
				return nil, fmt.Errorf(
					"%w: retired after cancel",
					experience.ErrNotFound,
				)
			}

			result, err := service.CheckStale(callCtx, graph.version.ID)
			requireErrorIs(t, err, context.Canceled)
			if !reflect.DeepEqual(result, StaleResult{}) {
				t.Fatalf("CheckStale result = %#v, want zero", result)
			}
			if f.baseSource.calls != 0 {
				t.Fatal("reader cancellation continued to base validation")
			}
		})
	})
}

func TestControlPlaneEvidenceReadsUseInspectRecordsWhileForwardReadsUseGet(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	graph := newStaleGraph(t, f, storeBaseParentVersionID)
	store, _ := newStaleHarness(t, f, graph, false)
	reader := &fakeInspectingExperienceReader{
		fakeExperienceReader: f.reader,
	}
	reader.inspectFn = func(
		ctx context.Context,
		projectID string,
		ids []string,
		call int,
	) ([]experience.Record, error) {
		return f.reader.getFn(ctx, projectID, ids, call)
	}
	deps := f.dependencies(nil)
	deps.Store = store
	deps.Experience = reader
	policy := gateTestPolicy()
	service, err := NewService(
		Config{
			Mode:               ModeEvaluate,
			TrustedRunnerIDs:   policy.TrustedRunnerIDs,
			TrustedVerifierIDs: policy.TrustedVerifierIDs,
		},
		testProjectID,
		deps,
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	f.reader.getCalls = 0
	f.reader.modeCalls = 0
	reader.inspectCalls = 0

	stale, err := service.CheckStale(ctx, graph.version.ID)
	if err != nil {
		t.Fatalf("CheckStale: %v", err)
	}
	if stale.Stale || len(stale.ReasonCodes) != 0 {
		t.Fatalf("CheckStale = %#v, want fresh", stale)
	}
	if reader.inspectCalls != 1 || f.reader.getCalls != 0 {
		t.Fatalf(
			"CheckStale reads inspect/get=%d/%d, want 1/0",
			reader.inspectCalls,
			f.reader.getCalls,
		)
	}

	if err := service.ValidateCandidate(ctx, graph.candidate); err != nil {
		t.Fatalf("ValidateCandidate: %v", err)
	}
	if reader.inspectCalls != 1 || f.reader.getCalls != 1 {
		t.Fatalf(
			"forward ValidateCandidate reads inspect/get=%d/%d, want 1/1",
			reader.inspectCalls,
			f.reader.getCalls,
		)
	}
}

func TestStaleDetection_HistoricalVersionSkipsActiveDependency(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	store := NewFileVersionStore(t.TempDir())
	service := newStaleService(t, f, store, f.baseSource)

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

	active, err := store.Active(ctx, f.projectHash)
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if active.ActiveVersionID != v3.version.ID ||
		active.PreviousGoodVersionID != v2.version.ID {
		t.Fatalf("active manifest = %#v", active)
	}
	requireFreshStale(t, service, ctx, v1.version.ID)
}

func TestStaleDetection_CurrentPolicyDrift(t *testing.T) {
	ctx := context.Background()

	newNonActiveHarness := func(
		t *testing.T,
	) (*serviceFixture, staleGraph, *Service) {
		t.Helper()
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		_, active := testActiveVersion(t, f, "newer-active")
		active.Generation = 2
		active.ActiveVersionID =
			versionIDPrefix + testSHA256("newer-active-version")
		active.PreviousGoodVersionID = graph.version.ID
		active.Dependencies = graph.dependencies()
		store.active = staleRehashActive(t, active)
		return f, graph, service
	}

	t.Run("active", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		_, service := newStaleHarness(t, f, graph, true)
		service.cfg.Gate.MinCases = gateDefaultMinCases + 1

		requireStaleReasons(t, service, ctx, graph.version.ID, "policy")
	})

	t.Run("non-active", func(t *testing.T) {
		_, graph, service := newNonActiveHarness(t)
		service.cfg.Gate.MinCases = gateDefaultMinCases + 1

		requireStaleReasons(t, service, ctx, graph.version.ID, "policy")
	})

	t.Run("policy reason deduplicated and sorted", func(t *testing.T) {
		f, graph, service := newNonActiveHarness(t)
		service.cfg.Gate.MinCases = gateDefaultMinCases + 1
		f.baseSource.snapshot.Fingerprint.BasePromptSHA256 =
			testSHA256("policy-sort-base")

		requireStaleReasons(
			t,
			service,
			ctx,
			graph.version.ID,
			"base_prompt",
			"policy",
		)
	})
}

func TestStaleDetection_VersionScopedReportHashes(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	v1 := newStaleGraph(t, f, storeBaseParentVersionID)

	newHarness := func(active ActiveManifest, withActive bool) (*staleStore, *Service) {
		t.Helper()
		store := newStaleStore()
		store.versions[v1.version.ID] = v1.version
		store.candidate = v1.candidate
		store.findReportsResult = []EvaluationReport{
			v1.promotion,
			v1.final,
		}
		if withActive {
			store.active = active
			store.activeErr = nil
		}
		return store, newStaleService(t, f, store, f.baseSource)
	}
	v1Active := func() ActiveManifest {
		_, active := testActiveVersion(t, f, "version-scoped-v1")
		active.ActiveVersionID = v1.version.ID
		active.PreviousGoodVersionID = ""
		active.Dependencies = v1.dependencies()
		return staleRehashActive(t, active)
	}
	v2Active := func() ActiveManifest {
		active := v1Active()
		active.ActiveVersionID = versionIDPrefix + testSHA256("version-scoped-v2")
		active.PreviousGoodVersionID = v1.version.ID
		active.Dependencies.PromotionReportSHA256 = testSHA256("v2-promotion")
		active.Dependencies.FinalReportSHA256 = testSHA256("v2-final")
		return staleRehashActive(t, active)
	}

	t.Run("child ignores active report hashes", func(t *testing.T) {
		v2 := newStaleGraph(t, f, v1.version.ID)
		store := newStaleFileStore(t, ctx, f, v1, true)
		saveStaleGraphToFileStore(t, ctx, f, store, v2)
		service := newStaleService(t, f, store, f.baseSource)
		requireFreshStale(t, service, ctx, v2.version.ID)
	})

	t.Run("non-active still compares shared dependencies only", func(t *testing.T) {
		active := v2Active()
		active.Dependencies.DevDatasetSHA256 = testSHA256("active-dev-drift")
		active.Dependencies.PolicySHA256 = testSHA256("active-policy-drift")
		active.Dependencies.PromotionReportSHA256 = testSHA256("v1-promotion")
		active.Dependencies.FinalReportSHA256 = testSHA256("v1-final")
		active = staleRehashActive(t, active)
		_, service := newHarness(active, true)
		requireStaleReasons(
			t,
			service,
			ctx,
			v1.version.ID,
			"dev_dataset",
			"policy",
		)
	})

	t.Run("rollback target ignores active report hashes", func(t *testing.T) {
		_, service := newHarness(v2Active(), true)
		requireFreshStale(t, service, ctx, v1.version.ID)
	})

	t.Run("target report corruption blocks with active", func(t *testing.T) {
		store, service := newHarness(v2Active(), true)
		store.findReportsResult[0].ContentSHA256 = testSHA256("corrupt-child")
		_, err := service.CheckStale(ctx, v1.version.ID)
		requireErrorIs(t, err, ErrCorruptStore)
	})

	t.Run("report corruption blocks without active", func(t *testing.T) {
		store, service := newHarness(ActiveManifest{}, false)
		store.findReportsResult[0].ContentSHA256 = testSHA256("corrupt-no-active")
		_, err := service.CheckStale(ctx, v1.version.ID)
		requireErrorIs(t, err, ErrCorruptStore)
	})
}

type staleGraph struct {
	candidate    Candidate
	promotionRaw RunnerReport
	promotion    EvaluationReport
	finalRaw     RunnerReport
	final        EvaluationReport
	version      Version
}

func (g staleGraph) dependencies() ActiveDependencies {
	return ActiveDependencies{
		Base:                  g.version.CandidateFingerprint.Base,
		DevDatasetSHA256:      g.version.CandidateFingerprint.DevDatasetSHA256,
		PromoDatasetSHA256:    g.promotionRaw.Dataset.SHA256,
		FinalDatasetSHA256:    g.finalRaw.Dataset.SHA256,
		PolicySHA256:          g.version.PolicySHA256,
		PromotionReportSHA256: g.promotion.ContentSHA256,
		FinalReportSHA256:     g.final.ContentSHA256,
	}
}

func newStaleGraph(t *testing.T, f *serviceFixture, parent string) staleGraph {
	t.Helper()
	return newStaleGraphWithEvidence(t, f, parent, []string{testEvidence1})
}

func newStaleGraphWithEvidence(
	t *testing.T,
	f *serviceFixture,
	parent string,
	evidenceIDs []string,
) staleGraph {
	t.Helper()
	candidate := testFinalizedServiceCandidateWithEvidence(
		t,
		f,
		parent,
		evidenceIDs,
	)
	policy := gateTestPolicy()
	policySHA := GatePolicySHA256(policy)
	makeReport := func(raw *RunnerReport) EvaluationReport {
		raw.CandidateID = candidate.ID
		raw.CandidateSHA256 = candidate.ContentSHA256
		raw.ParentVersionID = candidate.ParentVersionID
		raw.PolicySHA256 = policySHA
		raw.CandidateFingerprint = candidate.CandidateFingerprint
		gateTestRehash(t, raw)
		if err := ValidateRunnerReport(*raw); err != nil {
			t.Fatalf("ValidateRunnerReport: %v", err)
		}
		decision := Decide(*raw, policy)
		if decision.Decision != "promote" {
			t.Fatalf("decision = %#v", decision)
		}
		report, err := newGateEvaluationReport(f.projectHash, *raw, decision, f.now)
		if err != nil {
			t.Fatalf("newGateEvaluationReport: %v", err)
		}
		return report
	}
	promotionRaw := gateTestPromotionForService(
		t, f.projectHash, 50, 5,
		func(i int) (int, int, int) {
			return gateTestB0Pattern[i%10], gateTestBPrevPattern[i%10], 5
		},
	)
	promotionRaw.Dataset.ID, promotionRaw.Dataset.SHA256 = "promo-stale", testSHA256("promo-stale")
	promotion := makeReport(&promotionRaw)

	store := newStaleStore()
	store.candidate = candidate
	store.findReportsResult = []EvaluationReport{promotion}
	version, err := newStaleService(t, f, store, f.baseSource).
		CreateVersion(context.Background(), promotion)
	if err != nil {
		t.Fatalf("CreateVersion: %v", err)
	}
	finalRaw := gateTestFinalForService(t, f.projectHash, version.ID)
	finalRaw.Dataset.ID, finalRaw.Dataset.SHA256 = "final-stale", testSHA256("final-stale")
	final := makeReport(&finalRaw)
	return staleGraph{
		candidate: candidate, promotionRaw: promotionRaw, promotion: promotion,
		finalRaw: finalRaw, final: final, version: version,
	}
}

type staleStore struct {
	*gateServiceStore
	active           ActiveManifest
	activeErr        error
	versions         map[string]Version
	activeCalls      int
	loadVersionCalls int
}

func newStaleStore() *staleStore {
	return &staleStore{
		gateServiceStore: &gateServiceStore{},
		activeErr:        ErrNotFound,
		versions:         make(map[string]Version),
	}
}

func newStaleHarness(
	t *testing.T,
	f *serviceFixture,
	graph staleGraph,
	withActive bool,
) (*staleStore, *Service) {
	t.Helper()
	store := newStaleStore()
	store.versions[graph.version.ID] = graph.version
	store.candidate = graph.candidate
	store.findReportsResult = []EvaluationReport{graph.promotion, graph.final}
	if withActive {
		_, store.active = testActiveVersion(t, f, "stale")
		store.active.ActiveVersionID = graph.version.ID
		store.active.PreviousGoodVersionID = ""
		if graph.version.ParentVersionID != storeBaseParentVersionID {
			store.active.PreviousGoodVersionID = graph.version.ParentVersionID
		}
		store.active.Dependencies = graph.dependencies()
		store.active = staleRehashActive(t, store.active)
		store.activeErr = nil
	}
	return store, newStaleService(t, f, store, f.baseSource)
}

func (s *staleStore) Active(ctx context.Context, _ string) (ActiveManifest, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return ActiveManifest{}, err
	}
	s.activeCalls++
	return s.active, s.activeErr
}

func (s *staleStore) LoadVersion(
	ctx context.Context,
	_, versionID string,
) (Version, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return Version{}, err
	}
	s.loadVersionCalls++
	version, ok := s.versions[versionID]
	if !ok {
		return Version{}, ErrNotFound
	}
	return version, nil
}

func (s *staleStore) FindReports(
	ctx context.Context,
	_ string,
	filter ReportFilter,
) ([]EvaluationReport, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return nil, err
	}
	matches := make([]EvaluationReport, 0, len(s.findReportsResult))
	for _, report := range s.findReportsResult {
		if reportMatchesFilter(report, filter) {
			matches = append(matches, report)
		}
	}
	return matches, nil
}

func (s *staleStore) SaveVersion(_ context.Context, _ string, version Version) error {
	s.versions[version.ID] = version
	return nil
}

func newStaleService(
	t *testing.T,
	f *serviceFixture,
	store VersionStore,
	base BaseAssetSource,
) *Service {
	t.Helper()
	deps := f.dependencies(nil)
	deps.Store, deps.BaseAssets = store, base
	service, err := NewService(
		Config{
			Mode:               ModeEvaluate,
			TrustedRunnerIDs:   gateTestPolicy().TrustedRunnerIDs,
			TrustedVerifierIDs: gateTestPolicy().TrustedVerifierIDs,
		},
		testProjectID,
		deps,
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service
}

func staleRehashActive(t *testing.T, manifest ActiveManifest) ActiveManifest {
	t.Helper()
	contentSHA, err := activeManifestContentSHA(manifest)
	if err != nil {
		t.Fatalf("activeManifestContentSHA: %v", err)
	}
	manifest.ContentSHA256 = contentSHA
	if err := validateActiveManifestObject(manifest); err != nil {
		t.Fatalf("validateActiveManifestObject: %v", err)
	}
	return manifest
}

func newStaleFileStore(
	t *testing.T,
	ctx context.Context,
	f *serviceFixture,
	graph staleGraph,
	publish bool,
) *FileVersionStore {
	t.Helper()
	store := NewFileVersionStore(t.TempDir())
	saveStaleGraphToFileStore(t, ctx, f, store, graph)
	if publish {
		if _, err := store.Publish(
			ctx, f.projectHash, storeBaseParentVersionID, graph.version.ID,
		); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}
	return store
}

func saveStaleGraphToFileStore(
	t *testing.T,
	ctx context.Context,
	f *serviceFixture,
	store *FileVersionStore,
	graph staleGraph,
) {
	t.Helper()
	for _, save := range []func() error{
		func() error { return store.SaveCandidate(ctx, f.projectHash, graph.candidate) },
		func() error { return store.SaveRawReport(ctx, f.projectHash, graph.promotionRaw) },
		func() error { return store.SaveReport(ctx, f.projectHash, graph.promotion) },
		func() error { return store.SaveRawReport(ctx, f.projectHash, graph.finalRaw) },
		func() error { return store.SaveReport(ctx, f.projectHash, graph.final) },
		func() error { return store.SaveVersion(ctx, f.projectHash, graph.version) },
	} {
		if err := save(); err != nil {
			t.Fatalf("save stale graph: %v", err)
		}
	}
}

func requireFreshStale(t *testing.T, service *Service, ctx context.Context, versionID string) {
	t.Helper()
	result, err := service.CheckStale(ctx, versionID)
	if err != nil {
		t.Fatalf("CheckStale: %v", err)
	}
	want := StaleResult{ReasonCodes: []string{}}
	if !reflect.DeepEqual(result, want) || result.ReasonCodes == nil {
		t.Fatalf("CheckStale = %#v, want %#v", result, want)
	}
}

func requireStaleReasons(
	t *testing.T,
	service *Service,
	ctx context.Context,
	versionID string,
	want ...string,
) {
	t.Helper()
	result, err := service.CheckStale(ctx, versionID)
	if err != nil {
		t.Fatalf("CheckStale: %v", err)
	}
	if !result.Stale || !reflect.DeepEqual(result.ReasonCodes, want) {
		t.Fatalf("CheckStale = %#v, want stale %v", result, want)
	}
}
