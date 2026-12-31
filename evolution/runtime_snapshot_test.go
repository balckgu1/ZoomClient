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

	"zoomClient/experience"
)

func TestPrepareRuntimeSnapshot_MaterializesFreshActiveVersion(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	graph := newStaleGraph(t, f, storeBaseParentVersionID)
	store, service := newStaleHarness(t, f, graph, true)
	dataRoot := t.TempDir()
	f.reader.modeCalls = 0
	f.reader.getCalls = 0
	f.killSwitch.calls = 0
	f.baseSource.calls = 0
	f.clock.calls = 0

	snapshot, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
	if err != nil {
		t.Fatalf("PrepareRuntimeSnapshot: %v", err)
	}

	artifact := graph.candidate.Artifacts[0]
	wantSkillDir := filepath.Join(
		dataRoot,
		storeControlledDirectoryName,
		storeProjectsDirectoryName,
		f.projectHash,
		snapshotStoreDirectoryName,
		graph.version.ID,
		snapshotSkillsDirectoryName,
	)
	want := RuntimeSnapshot{
		VersionID:         graph.version.ID,
		ProjectIDHash:     f.projectHash,
		PromptGuidance:    artifact.Content,
		PromptAssetSHA256: artifact.SHA256,
		SkillDir:          wantSkillDir,
		ArtifactHashes:    []string{artifact.SHA256},
	}
	if !reflect.DeepEqual(snapshot, want) {
		t.Fatalf("snapshot = %#v, want %#v", snapshot, want)
	}
	info, err := os.Stat(snapshot.SkillDir)
	if err != nil {
		t.Fatalf("stat materialized skills directory: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("materialized skills path is not a directory: %s", snapshot.SkillDir)
	}
	if store.activeCalls != 2 {
		t.Fatalf("Active calls = %d, want 2", store.activeCalls)
	}
	if store.loadVersionCalls != 2 || store.loadCandidateCalls != 2 {
		t.Fatalf(
			"graph loader calls version/candidate = %d/%d, want 2/2",
			store.loadVersionCalls,
			store.loadCandidateCalls,
		)
	}
	if f.reader.modeCalls != 2 || f.killSwitch.calls != 2 {
		t.Fatalf(
			"runtime mode/kill-switch calls = %d/%d, want 2/2",
			f.reader.modeCalls,
			f.killSwitch.calls,
		)
	}
	if f.reader.getCalls != 1 || f.baseSource.calls != 1 || f.clock.calls != 1 {
		t.Fatalf(
			"freshness calls evidence/base/clock = %d/%d/%d, want 1/1/1",
			f.reader.getCalls,
			f.baseSource.calls,
			f.clock.calls,
		)
	}
}

func TestPrepareRuntimeSnapshot_RejectsDisabledAndIncompleteRuntime(t *testing.T) {
	ctx := context.Background()

	t.Run("nil context", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		dataRoot := t.TempDir()
		var nilContext context.Context

		_, err := PrepareRuntimeSnapshot(nilContext, dataRoot, service)
		requireErrorIs(t, err, ErrInvalidConfig)
		if store.activeCalls != 0 {
			t.Fatalf("nil context read active manifest %d times", store.activeCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("nil service", func(t *testing.T) {
		dataRoot := t.TempDir()
		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, nil)
		requireErrorIs(t, err, ErrInvalidConfig)
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("empty data root", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)

		_, err := PrepareRuntimeSnapshot(ctx, "", service)
		requireErrorIs(t, err, ErrInvalidCandidate)
		if store.activeCalls != 0 {
			t.Fatalf("empty data root read active manifest %d times", store.activeCalls)
		}
	})

	t.Run("evolution disabled", func(t *testing.T) {
		service, err := NewService(
			Config{Mode: ModeDisabled},
			testProjectID,
			ServiceDependencies{},
		)
		if err != nil {
			t.Fatalf("NewService(disabled): %v", err)
		}
		dataRoot := t.TempDir()

		_, err = PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrDisabled)
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("reserved promote mode", func(t *testing.T) {
		service, err := NewService(
			Config{Mode: ModePromote},
			testProjectID,
			ServiceDependencies{},
		)
		if err != nil {
			t.Fatalf("NewService(promote): %v", err)
		}
		dataRoot := t.TempDir()

		_, err = PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrDisabled)
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("experience mode off", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		f.reader.mode = experience.ModeOff
		killSwitchCalls := f.killSwitch.calls
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrDisabled)
		if store.activeCalls != 0 {
			t.Fatalf("experience off read active manifest %d times", store.activeCalls)
		}
		if f.killSwitch.calls != killSwitchCalls {
			t.Fatalf(
				"experience off called kill switch: got %d calls, want %d",
				f.killSwitch.calls,
				killSwitchCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("missing experience dependency", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		service.experience = nil
		killSwitchCalls := f.killSwitch.calls
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrInvalidConfig)
		if store.activeCalls != 0 {
			t.Fatalf("missing experience read active manifest %d times", store.activeCalls)
		}
		if f.killSwitch.calls != killSwitchCalls {
			t.Fatalf("missing experience called kill switch")
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("missing store dependency", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		service.store = nil
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrInvalidConfig)
		if store.activeCalls != 0 {
			t.Fatalf("unused original store read active manifest %d times", store.activeCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("invalid project identity", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		service.projectHash = ""
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrInvalidConfig)
		if store.activeCalls != 0 {
			t.Fatalf("invalid project identity read active manifest %d times", store.activeCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})
}

func TestPrepareRuntimeSnapshot_KillSwitchBlocks(t *testing.T) {
	ctx := context.Background()

	t.Run("active", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		f.killSwitch.active = true
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrKillSwitch)
		if store.activeCalls != 0 {
			t.Fatalf("active kill switch read active manifest %d times", store.activeCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("error is sanitized", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		secret := "kill-switch-secret-/private/evolution"
		f.killSwitch.err = fmt.Errorf("%s: %w", secret, ErrIO)
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrKillSwitch)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("kill switch error leaked detail: %v", err)
		}
		if store.activeCalls != 0 {
			t.Fatalf("failed kill switch read active manifest %d times", store.activeCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("nil dependency", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		service.killSwitch = nil
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrInvalidConfig)
		if store.activeCalls != 0 {
			t.Fatalf("nil kill switch read active manifest %d times", store.activeCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})
}

func TestPrepareRuntimeSnapshot_ActiveManifestFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("no active version stays missing", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, false)
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrNotFound)
		if store.activeCalls != 1 || store.loadVersionCalls != 0 {
			t.Fatalf(
				"missing active calls active/version = %d/%d, want 1/0",
				store.activeCalls,
				store.loadVersionCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("project identity mismatch", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		store.active.ProjectIDHash = testSHA256("other-active-project")
		store.active = staleRehashActive(t, store.active)
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrCorruptStore)
		if store.loadVersionCalls != 0 {
			t.Fatalf("project mismatch loaded versions %d times", store.loadVersionCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("corrupt manifest", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		store.active.ContentSHA256 = testSHA256("corrupt-active-manifest")
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrCorruptStore)
		if store.loadVersionCalls != 0 {
			t.Fatalf("corrupt manifest loaded versions %d times", store.loadVersionCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("store error is sanitized", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		secret := "active-store-secret-/private/evolution"
		store.activeErr = fmt.Errorf("%s: %w", secret, ErrIO)
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrIO)
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("active store error leaked detail: %v", err)
		}
		if store.loadVersionCalls != 0 {
			t.Fatalf("active store error loaded versions %d times", store.loadVersionCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})
}

func TestPrepareRuntimeSnapshot_StaleBeforeMaterialization(t *testing.T) {
	ctx := context.Background()

	t.Run("base drift", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		f.baseSource.snapshot.Fingerprint.BasePromptSHA256 = testSHA256("runtime-stale-base")
		dataRoot := t.TempDir()

		snapshot, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrStale)
		if !reflect.DeepEqual(snapshot, RuntimeSnapshot{}) {
			t.Fatalf("runtime snapshot = %#v, want zero", snapshot)
		}
		if strings.Contains(err.Error(), staleReasonBasePrompt) {
			t.Fatalf("stale error included variable reason detail: %v", err)
		}
		if store.activeCalls != 2 || store.loadVersionCalls != 1 ||
			store.loadCandidateCalls != 1 {
			t.Fatalf(
				"stale calls active/version/candidate = %d/%d/%d, want 2/1/1",
				store.activeCalls,
				store.loadVersionCalls,
				store.loadCandidateCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("referenced evidence expired", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		dataRoot := t.TempDir()
		f.reader.getCalls = 0
		f.clock.calls = 0
		f.clock.now = f.evidence[testEvidence1].ExpiresAt

		snapshot, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrStale)
		if !reflect.DeepEqual(snapshot, RuntimeSnapshot{}) {
			t.Fatalf("runtime snapshot = %#v, want zero", snapshot)
		}
		if store.activeCalls != 2 || store.loadVersionCalls != 1 ||
			store.loadCandidateCalls != 1 {
			t.Fatalf(
				"evidence-stale calls active/version/candidate = %d/%d/%d, want 2/1/1",
				store.activeCalls,
				store.loadVersionCalls,
				store.loadCandidateCalls,
			)
		}
		if f.reader.getCalls != 1 || f.clock.calls != 1 {
			t.Fatalf(
				"evidence-stale calls get/clock = %d/%d, want 1/1",
				f.reader.getCalls,
				f.clock.calls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})
}

func TestPrepareRuntimeSnapshot_TerminalRuntimeGuards(t *testing.T) {
	ctx := context.Background()

	t.Run("experience mode turns off during validation", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		_, service := newStaleHarness(t, f, graph, true)
		dataRoot := t.TempDir()
		baseline := testCloneBaseSnapshot(f.baseSource.snapshot)
		f.reader.modeCalls = 0
		f.reader.getCalls = 0
		f.killSwitch.calls = 0
		f.baseSource.loadFn = func(
			context.Context,
			int,
		) (BaseAssetSnapshot, error) {
			f.reader.mode = experience.ModeOff
			return baseline, nil
		}

		snapshot, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrDisabled)
		if !reflect.DeepEqual(snapshot, RuntimeSnapshot{}) {
			t.Fatalf("runtime snapshot = %#v, want zero", snapshot)
		}
		if f.reader.modeCalls != 2 || f.killSwitch.calls != 1 ||
			f.reader.getCalls != 1 {
			t.Fatalf(
				"terminal mode guard calls mode/kill/get = %d/%d/%d, want 2/1/1",
				f.reader.modeCalls,
				f.killSwitch.calls,
				f.reader.getCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("kill switch activates during validation", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		_, service := newStaleHarness(t, f, graph, true)
		dataRoot := t.TempDir()
		baseline := testCloneBaseSnapshot(f.baseSource.snapshot)
		f.reader.modeCalls = 0
		f.reader.getCalls = 0
		f.killSwitch.calls = 0
		f.baseSource.loadFn = func(
			context.Context,
			int,
		) (BaseAssetSnapshot, error) {
			f.killSwitch.active = true
			return baseline, nil
		}

		snapshot, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, ErrKillSwitch)
		if !reflect.DeepEqual(snapshot, RuntimeSnapshot{}) {
			t.Fatalf("runtime snapshot = %#v, want zero", snapshot)
		}
		if f.reader.modeCalls != 2 || f.killSwitch.calls != 2 ||
			f.reader.getCalls != 1 {
			t.Fatalf(
				"terminal kill-switch guard calls mode/kill/get = %d/%d/%d, want 2/2/1",
				f.reader.modeCalls,
				f.killSwitch.calls,
				f.reader.getCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("context cancels during validation", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		_, service := newStaleHarness(t, f, graph, true)
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		dataRoot := t.TempDir()
		baseline := testCloneBaseSnapshot(f.baseSource.snapshot)
		f.reader.modeCalls = 0
		f.reader.getCalls = 0
		f.killSwitch.calls = 0
		f.baseSource.loadFn = func(
			context.Context,
			int,
		) (BaseAssetSnapshot, error) {
			cancel()
			return baseline, nil
		}

		snapshot, err := PrepareRuntimeSnapshot(callCtx, dataRoot, service)
		requireErrorIs(t, err, context.Canceled)
		if !reflect.DeepEqual(snapshot, RuntimeSnapshot{}) {
			t.Fatalf("runtime snapshot = %#v, want zero", snapshot)
		}
		if f.reader.modeCalls != 1 || f.killSwitch.calls != 1 ||
			f.reader.getCalls != 1 {
			t.Fatalf(
				"validation cancellation calls mode/kill/get = %d/%d/%d, want 1/1/1",
				f.reader.modeCalls,
				f.killSwitch.calls,
				f.reader.getCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})
}

func TestPrepareRuntimeSnapshot_ContextCancellation(t *testing.T) {
	t.Run("before call", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		modeCalls := f.reader.modeCalls
		killSwitchCalls := f.killSwitch.calls
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, context.Canceled)
		if store.activeCalls != 0 || f.reader.modeCalls != modeCalls ||
			f.killSwitch.calls != killSwitchCalls {
			t.Fatalf(
				"canceled call touched dependencies: store=%d mode=%d kill=%d",
				store.activeCalls,
				f.reader.modeCalls-modeCalls,
				f.killSwitch.calls-killSwitchCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("during experience mode", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.reader.onMode = cancel
		killSwitchCalls := f.killSwitch.calls
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, context.Canceled)
		if store.activeCalls != 0 || f.killSwitch.calls != killSwitchCalls {
			t.Fatalf("experience cancellation touched kill switch or store")
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("during kill switch", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.killSwitch.onActive = cancel
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, context.Canceled)
		if store.activeCalls != 0 {
			t.Fatalf("kill switch cancellation read active manifest %d times", store.activeCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("after active read", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancelingStore := &fakeVersionStore{
			activeFn: func(
				_ context.Context,
				_ string,
				_ int,
			) (ActiveManifest, error) {
				cancel()
				return store.active, nil
			},
		}
		service.store = cancelingStore
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, context.Canceled)
		if cancelingStore.activeCalls != 1 {
			t.Fatalf("canceling store Active calls = %d, want 1", cancelingStore.activeCalls)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("during stale check", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		baseSnapshot := testCloneBaseSnapshot(f.baseSource.snapshot)
		f.baseSource.loadFn = func(context.Context, int) (BaseAssetSnapshot, error) {
			cancel()
			return baseSnapshot, nil
		}
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, context.Canceled)
		if store.activeCalls != 1 || store.loadVersionCalls != 1 {
			t.Fatalf(
				"stale-check cancellation calls active/version = %d/%d, want 1/1",
				store.activeCalls,
				store.loadVersionCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})

	t.Run("during final validated graph load", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, service := newStaleHarness(t, f, graph, true)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		candidateCalls := 0
		store.loadCandidateFn = func(
			context.Context,
			string,
			string,
		) (Candidate, error) {
			candidateCalls++
			if candidateCalls == 2 {
				cancel()
			}
			return graph.candidate, nil
		}
		dataRoot := t.TempDir()

		_, err := PrepareRuntimeSnapshot(ctx, dataRoot, service)
		requireErrorIs(t, err, context.Canceled)
		if candidateCalls != 2 || store.loadVersionCalls != 2 {
			t.Fatalf(
				"final graph cancellation loader calls candidate/version = %d/%d, want 2/2",
				candidateCalls,
				store.loadVersionCalls,
			)
		}
		runtimeSnapshotTestRequireEmptyRoot(t, dataRoot)
	})
}

func TestPrepareRuntimeSnapshot_CorruptAndMissingArtifacts(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		want   error
		mutate func(t *testing.T, path string)
	}{
		{
			name: "corrupt artifact bytes",
			want: ErrCorruptStore,
			mutate: func(t *testing.T, path string) {
				t.Helper()
				if err := os.WriteFile(path, []byte("corrupt artifact bytes"), 0o600); err != nil {
					t.Fatalf("corrupt artifact: %v", err)
				}
			},
		},
		{
			name: "missing artifact file",
			want: ErrCorruptStore,
			mutate: func(t *testing.T, path string) {
				t.Helper()
				if err := os.Remove(path); err != nil {
					t.Fatalf("remove artifact: %v", err)
				}
			},
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store := newStaleFileStore(t, ctx, f, graph, true)
			service := newStaleService(t, f, store, f.baseSource)
			projectDir, err := store.projectDir(f.projectHash)
			if err != nil {
				t.Fatalf("projectDir: %v", err)
			}
			artifactPath := filepath.Join(
				projectDir,
				storeArtifactsDirectoryName,
				graph.candidate.Artifacts[0].SHA256+".data",
			)
			if _, err = os.Stat(artifactPath); err != nil {
				t.Fatalf("stat stored artifact: %v", err)
			}
			testCase.mutate(t, artifactPath)

			_, err = PrepareRuntimeSnapshot(ctx, store.dataRoot, service)
			requireErrorIs(t, err, testCase.want)
			if strings.Contains(err.Error(), artifactPath) {
				t.Fatalf("artifact error leaked filesystem path: %v", err)
			}
			snapshotsDir := filepath.Join(projectDir, snapshotStoreDirectoryName)
			if _, statErr := os.Lstat(snapshotsDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("blocked artifact path created snapshots directory: %v", statErr)
			}
		})
	}
}

func runtimeSnapshotTestRequireEmptyRoot(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read runtime snapshot root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("blocked runtime snapshot created paths: %v", entries)
	}
}
