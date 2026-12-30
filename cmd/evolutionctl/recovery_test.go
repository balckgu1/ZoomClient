package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zoomClient/evolution"
	"zoomClient/experience"
)

func TestEvolveCLI_RealFileRecoveryRollbackUnderKillSwitch(t *testing.T) {
	fixture := evolveCLITestNewFixture(t)
	projectHash := experience.HashProjectID(evolveCLITestProjectID)
	ctx := context.Background()

	firstID, firstManifest := evolveCLITestSeedPublishedVersion(
		t,
		fixture,
		"recovery-first",
	)
	secondID, secondManifest := evolveCLITestSeedPublishedVersion(
		t,
		fixture,
		"recovery-second",
	)
	if firstManifest.Generation != 1 ||
		secondManifest.Generation != 2 ||
		secondManifest.ActiveVersionID != secondID ||
		secondManifest.PreviousGoodVersionID != firstID {
		t.Fatalf(
			"seeded manifests = %#v / %#v",
			firstManifest,
			secondManifest,
		)
	}
	thirdID, _ := evolveCLITestPrepareVersionViaCLI(
		t,
		fixture,
		evolveCLITestProposer{
			model:         "test-model",
			promptVersion: "prompt-v1",
			variant:       "recovery-third",
		},
		"recovery-third",
	)

	store := evolution.NewFileVersionStore(fixture.env.dataDir)
	beforeMarker, err := store.Active(ctx, projectHash)
	if err != nil {
		t.Fatalf("read active before marker: %v", err)
	}
	if beforeMarker.ActiveVersionID != secondID ||
		beforeMarker.PreviousGoodVersionID != firstID {
		t.Fatalf("active before marker = %#v", beforeMarker)
	}

	markerPath := filepath.Join(
		fixture.env.dataDir,
		"DISABLE_EVOLUTION",
	)
	evoTestWriteFile(t, markerPath, "enabled")
	deps := evolveCLIDeps{
		WorkspaceDir: fixture.env.workspace,
		Now:          func() time.Time { return fixture.env.now },
		ServiceDependencies: evolution.ServiceDependencies{
			BaseAssets: evolveCLITestBaseSource{snapshot: fixture.base},
		},
	}

	publish := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"publish",
		"--version", thirdID,
		"--expected-parent", secondID,
		"--approve", thirdID,
		"--config-dir", fixture.env.configDir,
	)
	evoTestAssertFailure(
		t,
		publish,
		"evolve.publish",
		"kill_switch",
		"kill switch active",
		2,
	)
	afterPublish, err := store.Active(ctx, projectHash)
	if err != nil {
		t.Fatalf("read active after publish rejection: %v", err)
	}
	if afterPublish != beforeMarker {
		t.Fatalf(
			"active changed after rejected publish: got %#v, want %#v",
			afterPublish,
			beforeMarker,
		)
	}

	// A confirmed recovery rollback proceeds far enough to require BaseAssets;
	// this config intentionally has no models.yaml, so it must fail closed
	// without moving the pointer.
	noBaseDeps := deps
	noBaseDeps.ServiceDependencies.BaseAssets = nil
	missingBase := evolveCLITestRunEvolve(
		t,
		noBaseDeps,
		"",
		"evolve",
		"rollback",
		"--expected-active", secondID,
		"--approve", firstID,
		"--config-dir", fixture.env.configDir,
	)
	evoTestAssertFailure(
		t,
		missingBase,
		"evolve.rollback",
		"invalid_config",
		"configuration rejected",
		2,
	)
	afterMissingBase, err := store.Active(ctx, projectHash)
	if err != nil {
		t.Fatalf("read active after missing-base rollback: %v", err)
	}
	if afterMissingBase != beforeMarker {
		t.Fatalf(
			"active changed after failed rollback: got %#v, want %#v",
			afterMissingBase,
			beforeMarker,
		)
	}

	rollback := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"rollback",
		"--expected-active", secondID,
		"--approve", firstID,
		"--config-dir", fixture.env.configDir,
	)
	rollbackData := evoTestAssertSuccess(
		t,
		rollback,
		"evolve.rollback",
		0,
	)
	if evolveCLITestString(t, rollbackData, "active_version_id") != firstID ||
		evolveCLITestInt64(t, rollbackData, "generation") !=
			beforeMarker.Generation+1 {
		t.Fatalf("rollback data = %#v", rollbackData)
	}
	afterRollback, err := store.Active(ctx, projectHash)
	if err != nil {
		t.Fatalf("read active after rollback: %v", err)
	}
	if afterRollback.ActiveVersionID != firstID ||
		afterRollback.Generation != beforeMarker.Generation+1 {
		t.Fatalf("active after rollback = %#v", afterRollback)
	}

	markerInfo, err := os.Lstat(markerPath)
	if err != nil {
		t.Fatalf("kill switch marker after rollback: %v", err)
	}
	if markerInfo.Mode()&os.ModeSymlink != 0 || !markerInfo.Mode().IsRegular() {
		t.Fatalf("kill switch marker mode = %v", markerInfo.Mode())
	}
	markerData, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("read kill switch marker after rollback: %v", err)
	}
	if string(markerData) != "enabled" {
		t.Fatalf("kill switch marker content = %q", markerData)
	}
}

func TestEvolveCLI_DisabledRollbackDoesNotLoadRuntimeAssets(t *testing.T) {
	env := evoTestNewEnv(t)
	evolveCLITestWriteModeConfig(t, env, "disabled", "observe")
	versionID := func(character string) string {
		return "ver_" + strings.Repeat(character, 64)
	}
	deps := evolveCLIDeps{
		WorkspaceDir: env.workspace,
		Now:          func() time.Time { return env.now },
	}
	result := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"rollback",
		"--expected-active", versionID("a"),
		"--approve", versionID("b"),
		"--config-dir", env.configDir,
	)
	evoTestAssertFailure(
		t,
		result,
		"evolve.rollback",
		"disabled",
		"evolution disabled",
		2,
	)
	for _, path := range []string{
		filepath.Join(env.configDir, "models.yaml"),
		filepath.Join(env.dataDir, "controlled-evolution"),
	} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("runtime asset path %q lookup = %v", path, err)
		}
	}
}

func TestEvolveCLI_ActiveKillSwitchExperienceOffRollbackDoesNotLoadRuntimeAssets(
	t *testing.T,
) {
	env := evoTestNewEnv(t)
	evolveCLITestWriteModeConfig(t, env, "evaluate", "off")
	evoTestWriteFile(
		t,
		filepath.Join(env.dataDir, "DISABLE_EVOLUTION"),
		"enabled",
	)
	versionID := func(character string) string {
		return "ver_" + strings.Repeat(character, 64)
	}
	deps := evolveCLIDeps{
		WorkspaceDir: env.workspace,
		Now:          func() time.Time { return env.now },
	}
	result := evolveCLITestRunEvolve(
		t,
		deps,
		"",
		"evolve",
		"rollback",
		"--expected-active", versionID("a"),
		"--approve", versionID("b"),
		"--config-dir", env.configDir,
	)
	evoTestAssertFailure(
		t,
		result,
		"evolve.rollback",
		"disabled",
		"evolution disabled",
		2,
	)
	for _, path := range []string{
		filepath.Join(env.configDir, "models.yaml"),
		filepath.Join(env.dataDir, "controlled-evolution"),
	} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("runtime asset path %q lookup = %v", path, err)
		}
	}
}
