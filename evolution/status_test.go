package evolution

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"zoomClient/experience"
)

func statusTestConfig(mode Mode) Config {
	policy := gateTestPolicy()
	return Config{
		Mode:               mode,
		TrustedRunnerIDs:   policy.TrustedRunnerIDs,
		TrustedVerifierIDs: policy.TrustedVerifierIDs,
	}
}

func newStatusTestService(
	t *testing.T,
	mode Mode,
	deps ServiceDependencies,
) *Service {
	t.Helper()
	service, err := NewService(
		statusTestConfig(mode),
		testProjectID,
		deps,
	)
	if err != nil {
		t.Fatalf("NewService(%q): %v", mode, err)
	}
	return service
}

// statusTestStore adds optional health and deterministic dependency hooks to
// the complete staleStore fixture.
type statusTestStore struct {
	*staleStore

	activeHook     func()
	healthCalls    int
	healthLockBusy bool
	healthCorrupt  bool
	healthHook     func()
	loadVersionErr error
}

func (s *statusTestStore) Active(
	ctx context.Context,
	projectHash string,
) (ActiveManifest, error) {
	active, err := s.staleStore.Active(ctx, projectHash)
	if s.activeHook != nil {
		s.activeHook()
	}
	return active, err
}

func (s *statusTestStore) Health(
	_ context.Context,
	_ string,
) (lockBusy, corrupt bool) {
	s.healthCalls++
	if s.healthHook != nil {
		s.healthHook()
	}
	return s.healthLockBusy, s.healthCorrupt
}

func (s *statusTestStore) LoadVersion(
	ctx context.Context,
	projectHash, versionID string,
) (Version, error) {
	if s.loadVersionErr != nil {
		if err := checkExecutionContext(ctx); err != nil {
			return Version{}, err
		}
		return Version{}, s.loadVersionErr
	}
	return s.staleStore.LoadVersion(ctx, projectHash, versionID)
}

type statusProbeTestStore struct {
	*statusTestStore

	healthProbeCalls    int
	healthProbeLockBusy bool
	healthProbeCorrupt  bool
	healthProbeErr      error
}

func (s *statusProbeTestStore) health(
	_ context.Context,
	_ string,
) (lockBusy, corrupt bool, err error) {
	s.healthProbeCalls++
	return s.healthProbeLockBusy, s.healthProbeCorrupt, s.healthProbeErr
}

type statusForbiddenStore struct {
	VersionStore

	activeCalls      int
	healthProbeCalls int
	healthCalls      int
}

func (s *statusForbiddenStore) Active(
	_ context.Context,
	_ string,
) (ActiveManifest, error) {
	s.activeCalls++
	return ActiveManifest{}, fmt.Errorf("%w: forbidden Active", ErrIO)
}

func (s *statusForbiddenStore) health(
	_ context.Context,
	_ string,
) (lockBusy, corrupt bool, err error) {
	s.healthProbeCalls++
	return true, true, fmt.Errorf("%w: forbidden health probe", ErrIO)
}

func (s *statusForbiddenStore) Health(
	_ context.Context,
	_ string,
) (lockBusy, corrupt bool) {
	s.healthCalls++
	return true, true
}

func requireStatusReportEqual(
	t *testing.T,
	got, want StatusReport,
) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("StatusReport = %#v, want %#v", got, want)
	}
	if got.ReasonCodes == nil {
		t.Fatal("StatusReport.ReasonCodes is nil")
	}
}

func requireStatusZeroReport(t *testing.T, got StatusReport) {
	t.Helper()
	if !reflect.DeepEqual(got, StatusReport{}) {
		t.Fatalf("StatusReport = %#v, want zero", got)
	}
}

func requireStatusExactContextError(
	t *testing.T,
	got StatusReport,
	err, want error,
) {
	t.Helper()
	requireStatusZeroReport(t, got)
	if !errors.Is(err, want) {
		t.Fatalf("Status error = %v, want %v", err, want)
	}
}

func requireStatusActiveMetadata(
	t *testing.T,
	got StatusReport,
	active ActiveManifest,
) {
	t.Helper()
	if got.ActiveVersionID != active.ActiveVersionID ||
		got.PreviousGoodVersionID != active.PreviousGoodVersionID ||
		got.Generation != active.Generation {
		t.Fatalf(
			"Status metadata = (active=%q previous=%q generation=%d), want (%q, %q, %d)",
			got.ActiveVersionID,
			got.PreviousGoodVersionID,
			got.Generation,
			active.ActiveVersionID,
			active.PreviousGoodVersionID,
			active.Generation,
		)
	}
}

func TestStatus_FreshEvaluateEmptyStore(t *testing.T) {
	f := newServiceFixture(t)
	service := newStatusTestService(
		t,
		ModeEvaluate,
		f.dependencies(nil),
	)

	got, err := service.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	want := StatusReport{
		Effective: EffectiveMode{
			Mode:       ModeEvaluate,
			ReasonCode: "ok",
		},
		ReasonCodes: []string{},
	}
	requireStatusReportEqual(t, got, want)
	if f.killSwitch.calls != 1 ||
		f.reader.modeCalls != 1 ||
		f.store.activeCalls != 1 ||
		f.store.saveCalls != 0 ||
		f.reader.getCalls != 0 ||
		f.baseSource.calls != 0 ||
		f.devSource.calls != 0 ||
		f.clock.calls != 0 {
		t.Fatalf(
			"Status dependency calls: kill=%d mode=%d active=%d save=%d get=%d base=%d dev=%d clock=%d",
			f.killSwitch.calls,
			f.reader.modeCalls,
			f.store.activeCalls,
			f.store.saveCalls,
			f.reader.getCalls,
			f.baseSource.calls,
			f.devSource.calls,
			f.clock.calls,
		)
	}
}

func TestStatus_InvalidProjectHashSkipsStore(t *testing.T) {
	ctx := context.Background()

	t.Run("file store in non-evaluate mode", func(t *testing.T) {
		f := newServiceFixture(t)
		root := t.TempDir()
		deps := f.dependencies(nil)
		deps.Store = NewFileVersionStore(root)
		service, err := NewService(
			statusTestConfig(ModeDisabled),
			"all",
			deps,
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		if service.projectHash != "" {
			t.Fatalf("projectHash = %q, want empty", service.projectHash)
		}

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "experience_off",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		entries, readErr := os.ReadDir(root)
		if readErr != nil {
			t.Fatalf("ReadDir: %v", readErr)
		}
		if len(entries) != 0 {
			t.Fatalf("Status created store entries: %v", entries)
		}
		if f.killSwitch.calls != 0 {
			t.Fatalf("kill switch calls = %d, want 0", f.killSwitch.calls)
		}
	})

	t.Run("custom store in non-evaluate mode", func(t *testing.T) {
		f := newServiceFixture(t)
		store := &statusForbiddenStore{}
		deps := f.dependencies(nil)
		deps.Store = store
		service, err := NewService(
			statusTestConfig(ModeDisabled),
			"all",
			deps,
		)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		if service.projectHash != "" {
			t.Fatalf("projectHash = %q, want empty", service.projectHash)
		}

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "experience_off",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		if store.activeCalls != 0 ||
			store.healthProbeCalls != 0 ||
			store.healthCalls != 0 ||
			f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 ||
			f.reader.getCalls != 0 ||
			f.baseSource.calls != 0 ||
			f.devSource.calls != 0 ||
			f.clock.calls != 0 {
			t.Fatalf(
				"retained dependency calls: active=%d probe=%d publicHealth=%d kill=%d mode=%d get=%d base=%d dev=%d clock=%d",
				store.activeCalls,
				store.healthProbeCalls,
				store.healthCalls,
				f.killSwitch.calls,
				f.reader.modeCalls,
				f.reader.getCalls,
				f.baseSource.calls,
				f.devSource.calls,
				f.clock.calls,
			)
		}
	})

	t.Run("effective evaluate anomaly", func(t *testing.T) {
		f := newServiceFixture(t)
		store := &statusForbiddenStore{}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)
		service.projectHash = ""

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		if err == nil ||
			err.Error() != ErrInvalidConfig.Error()+": status project" {
			t.Fatalf("Status error = %v, want fixed ErrInvalidConfig", err)
		}
		if store.activeCalls != 0 ||
			store.healthProbeCalls != 0 ||
			store.healthCalls != 0 {
			t.Fatalf(
				"forbidden store calls: active=%d probe=%d publicHealth=%d",
				store.activeCalls,
				store.healthProbeCalls,
				store.healthCalls,
			)
		}
	})
}

func TestStatus_NonEvaluateModesAndForwardGuards(t *testing.T) {
	testCases := []struct {
		name              string
		configuredMode    Mode
		experienceMode    experience.Mode
		want              EffectiveMode
		wantStatusKill    int
		wantStatusMode    int
		forwardKillCalls  int
		forwardModeCalls  int
		configuredDisable bool
	}{
		{
			name:              "explicit disabled",
			configuredMode:    ModeDisabled,
			experienceMode:    experience.ModeEnabled,
			want:              EffectiveMode{Mode: ModeDisabled, ReasonCode: "experience_off"},
			wantStatusKill:    0,
			configuredDisable: true,
		},
		{
			name:             "experience off",
			configuredMode:   ModeEvaluate,
			experienceMode:   experience.ModeOff,
			want:             EffectiveMode{Mode: ModeDisabled, ReasonCode: "experience_off"},
			wantStatusKill:   1,
			wantStatusMode:   1,
			forwardKillCalls: 1,
			forwardModeCalls: 3,
		},
		{
			name:              "reserved promote",
			configuredMode:    ModePromote,
			experienceMode:    experience.ModeEnabled,
			want:              EffectiveMode{Mode: ModeDisabled, ReasonCode: "automatic_promotion_unavailable"},
			wantStatusKill:    0,
			configuredDisable: true,
		},
		{
			name:              "unknown mode",
			configuredMode:    Mode("unknown"),
			experienceMode:    experience.ModeEnabled,
			want:              EffectiveMode{Mode: ModeDisabled, ReasonCode: "invalid_config"},
			wantStatusKill:    0,
			configuredDisable: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.reader.mode = testCase.experienceMode
			proposer := f.metadataProposer()
			service := newStatusTestService(
				t,
				testCase.configuredMode,
				f.dependencies(proposer),
			)
			if f.store.activeCalls != 0 ||
				f.store.saveCalls != 0 ||
				proposer.calls != 0 ||
				f.reader.modeCalls != 0 ||
				f.reader.getCalls != 0 ||
				f.baseSource.calls != 0 ||
				f.devSource.calls != 0 ||
				f.clock.calls != 0 ||
				f.killSwitch.calls != 0 {
				t.Fatal("construction touched dependencies")
			}

			ctx := context.Background()
			if _, err := service.Propose(ctx, f.draft()); !errors.Is(err, ErrDisabled) {
				t.Fatalf("Propose error = %v, want ErrDisabled", err)
			}
			if _, err := service.Publish(ctx, "", "", ""); !errors.Is(err, ErrDisabled) {
				t.Fatalf("Publish error = %v, want ErrDisabled", err)
			}
			if testCase.configuredDisable {
				if _, err := service.ImportReport(ctx, RunnerReport{}); !errors.Is(err, ErrDisabled) {
					t.Fatalf("ImportReport error = %v, want ErrDisabled", err)
				}
				if _, err := service.GateRawReport(ctx, ""); !errors.Is(err, ErrDisabled) {
					t.Fatalf("GateRawReport error = %v, want ErrDisabled", err)
				}
				if _, err := service.CreateVersion(ctx, EvaluationReport{}); !errors.Is(err, ErrDisabled) {
					t.Fatalf("CreateVersion error = %v, want ErrDisabled", err)
				}
				if _, err := service.ConfirmFinal(ctx, RunnerReport{}, ""); !errors.Is(err, ErrDisabled) {
					t.Fatalf("ConfirmFinal error = %v, want ErrDisabled", err)
				}
				if err := service.ValidateCandidate(ctx, Candidate{}); !errors.Is(err, ErrDisabled) {
					t.Fatalf("ValidateCandidate error = %v, want ErrDisabled", err)
				}
				if _, err := PrepareRuntimeSnapshot(ctx, t.TempDir(), service); !errors.Is(err, ErrDisabled) {
					t.Fatalf("PrepareRuntimeSnapshot error = %v, want ErrDisabled", err)
				}
			} else {
				if err := service.ValidateCandidate(ctx, Candidate{}); !errors.Is(err, ErrDisabled) {
					t.Fatalf("ValidateCandidate error = %v, want ErrDisabled", err)
				}
			}
			if f.store.activeCalls != 0 ||
				f.store.saveCalls != 0 ||
				proposer.calls != 0 ||
				f.reader.getCalls != 0 ||
				f.baseSource.calls != 0 ||
				f.devSource.calls != 0 ||
				f.clock.calls != 0 {
				t.Fatal("blocked forward mutation touched L2 dependencies")
			}
			if f.killSwitch.calls != testCase.forwardKillCalls ||
				f.reader.modeCalls != testCase.forwardModeCalls {
				t.Fatalf(
					"blocked forward guard calls: kill=%d mode=%d, want %d/%d",
					f.killSwitch.calls,
					f.reader.modeCalls,
					testCase.forwardKillCalls,
					testCase.forwardModeCalls,
				)
			}

			f.killSwitch.calls = 0
			f.reader.modeCalls = 0
			f.reader.getCalls = 0
			f.baseSource.calls = 0
			f.devSource.calls = 0
			f.clock.calls = 0
			f.store.activeCalls = 0
			f.store.saveCalls = 0

			got, err := service.Status(ctx)
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			want := StatusReport{
				Effective:   testCase.want,
				ReasonCodes: []string{},
			}
			requireStatusReportEqual(t, got, want)
			if f.killSwitch.calls != testCase.wantStatusKill ||
				f.reader.modeCalls != testCase.wantStatusMode ||
				f.store.activeCalls != 0 ||
				f.reader.getCalls != 0 ||
				f.baseSource.calls != 0 ||
				f.devSource.calls != 0 ||
				f.clock.calls != 0 {
				t.Fatalf(
					"Status calls: kill=%d mode=%d active=%d get=%d base=%d dev=%d clock=%d",
					f.killSwitch.calls,
					f.reader.modeCalls,
					f.store.activeCalls,
					f.reader.getCalls,
					f.baseSource.calls,
					f.devSource.calls,
					f.clock.calls,
				)
			}
		})
	}
}

func TestStatus_DisabledModeIgnoresRetainedDependencies(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		active bool
		err    error
	}{
		{name: "active kill switch", active: true},
		{
			name: "erroring kill switch",
			err:  fmt.Errorf("secret-disabled-kill-switch-/private: %w", ErrIO),
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.killSwitch.active = testCase.active
			f.killSwitch.err = testCase.err
			store := &statusForbiddenStore{}
			deps := f.dependencies(nil)
			deps.Store = store
			service := newStatusTestService(t, ModeDisabled, deps)

			got, err := service.Status(context.Background())
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			want := StatusReport{
				Effective: EffectiveMode{
					Mode:       ModeDisabled,
					ReasonCode: "experience_off",
				},
				ReasonCodes: []string{},
			}
			requireStatusReportEqual(t, got, want)
			if f.killSwitch.calls != 0 ||
				f.reader.modeCalls != 0 ||
				store.activeCalls != 0 ||
				store.healthProbeCalls != 0 ||
				store.healthCalls != 0 ||
				f.reader.getCalls != 0 ||
				f.baseSource.calls != 0 ||
				f.devSource.calls != 0 ||
				f.clock.calls != 0 {
				t.Fatalf(
					"disabled retained reads: kill=%d mode=%d active=%d probe=%d publicHealth=%d get=%d base=%d dev=%d clock=%d",
					f.killSwitch.calls,
					f.reader.modeCalls,
					store.activeCalls,
					store.healthProbeCalls,
					store.healthCalls,
					f.reader.getCalls,
					f.baseSource.calls,
					f.devSource.calls,
					f.clock.calls,
				)
			}
		})
	}
}

func TestStatus_ReservedPromoteAndUnknownModesIgnoreRetainedDependencies(
	t *testing.T,
) {
	for _, testCase := range []struct {
		name           string
		configuredMode Mode
		want           EffectiveMode
	}{
		{
			name:           "reserved promote",
			configuredMode: ModePromote,
			want: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "automatic_promotion_unavailable",
			},
		},
		{
			name:           "unknown mode",
			configuredMode: Mode("unknown"),
			want: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "invalid_config",
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			store := &statusForbiddenStore{}
			deps := f.dependencies(nil)
			deps.Store = store
			service := newStatusTestService(t, testCase.configuredMode, deps)

			got, err := service.Status(context.Background())
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			want := StatusReport{
				Effective:   testCase.want,
				ReasonCodes: []string{},
			}
			requireStatusReportEqual(t, got, want)
			if f.killSwitch.calls != 0 ||
				f.reader.modeCalls != 0 ||
				store.activeCalls != 0 ||
				store.healthProbeCalls != 0 ||
				store.healthCalls != 0 ||
				f.reader.getCalls != 0 ||
				f.baseSource.calls != 0 ||
				f.devSource.calls != 0 ||
				f.clock.calls != 0 {
				t.Fatalf(
					"non-evaluate retained reads: kill=%d mode=%d active=%d probe=%d publicHealth=%d get=%d base=%d dev=%d clock=%d",
					f.killSwitch.calls,
					f.reader.modeCalls,
					store.activeCalls,
					store.healthProbeCalls,
					store.healthCalls,
					f.reader.getCalls,
					f.baseSource.calls,
					f.devSource.calls,
					f.clock.calls,
				)
			}
		})
	}
}

func TestStatus_KillSwitchObservationAndErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("active switch returns safe report", func(t *testing.T) {
		f := newServiceFixture(t)
		store := &statusForbiddenStore{}
		f.killSwitch.active = true
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "kill_switch",
			},
			KillSwitch:  true,
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		if f.killSwitch.calls != 1 ||
			f.reader.modeCalls != 0 ||
			store.activeCalls != 0 ||
			store.healthProbeCalls != 0 ||
			store.healthCalls != 0 ||
			f.reader.getCalls != 0 ||
			f.baseSource.calls != 0 ||
			f.devSource.calls != 0 ||
			f.clock.calls != 0 {
			t.Fatalf(
				"active switch retained reads: kill=%d mode=%d active=%d probe=%d publicHealth=%d get=%d base=%d dev=%d clock=%d",
				f.killSwitch.calls,
				f.reader.modeCalls,
				store.activeCalls,
				store.healthProbeCalls,
				store.healthCalls,
				f.reader.getCalls,
				f.baseSource.calls,
				f.devSource.calls,
				f.clock.calls,
			)
		}
	})

	t.Run("read error in evaluate mode", func(t *testing.T) {
		f := newServiceFixture(t)
		secret := "secret-kill-switch-/private/evaluate"
		f.killSwitch.err = fmt.Errorf("%s: %w", secret, ErrIO)
		store := &statusForbiddenStore{}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(
			t,
			ModeEvaluate,
			deps,
		)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "kill_switch",
			},
			KillSwitch:  true,
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrKillSwitch)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("Status error = %v, want sanitized ErrKillSwitch", err)
		}
		if f.killSwitch.calls != 1 ||
			f.reader.modeCalls != 0 ||
			store.activeCalls != 0 ||
			store.healthProbeCalls != 0 ||
			store.healthCalls != 0 ||
			f.reader.getCalls != 0 ||
			f.baseSource.calls != 0 ||
			f.devSource.calls != 0 ||
			f.clock.calls != 0 {
			t.Fatalf(
				"evaluate kill error retained reads: kill=%d mode=%d active=%d probe=%d publicHealth=%d get=%d base=%d dev=%d clock=%d",
				f.killSwitch.calls,
				f.reader.modeCalls,
				store.activeCalls,
				store.healthProbeCalls,
				store.healthCalls,
				f.reader.getCalls,
				f.baseSource.calls,
				f.devSource.calls,
				f.clock.calls,
			)
		}
	})

	for _, testCase := range []struct {
		name string
		err  error
	}{
		{name: "canceled", err: context.Canceled},
		{name: "deadline exceeded", err: context.DeadlineExceeded},
	} {
		t.Run("evaluate context error "+testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.killSwitch.err = testCase.err
			f.store.activeErr = fmt.Errorf("%w: store must not be read", ErrIO)
			service := newStatusTestService(
				t,
				ModeEvaluate,
				f.dependencies(nil),
			)

			got, err := service.Status(context.Background())
			requireStatusExactContextError(t, got, err, testCase.err)
			if f.killSwitch.calls != 1 ||
				f.reader.modeCalls != 0 ||
				f.store.activeCalls != 0 {
				t.Fatalf(
					"kill-switch context error calls: kill=%d mode=%d active=%d",
					f.killSwitch.calls,
					f.reader.modeCalls,
					f.store.activeCalls,
				)
			}
		})
	}

	t.Run("read error in disabled mode is ignored", func(t *testing.T) {
		f := newServiceFixture(t)
		secret := "secret-kill-switch-/private/disabled"
		f.killSwitch.err = fmt.Errorf("%s: %w", secret, ErrIO)
		store := &statusForbiddenStore{}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(
			t,
			ModeDisabled,
			deps,
		)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "experience_off",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		if f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 ||
			store.activeCalls != 0 ||
			store.healthProbeCalls != 0 ||
			store.healthCalls != 0 ||
			f.reader.getCalls != 0 ||
			f.baseSource.calls != 0 ||
			f.devSource.calls != 0 ||
			f.clock.calls != 0 {
			t.Fatalf(
				"disabled kill error retained reads: kill=%d mode=%d active=%d probe=%d publicHealth=%d get=%d base=%d dev=%d clock=%d",
				f.killSwitch.calls,
				f.reader.modeCalls,
				store.activeCalls,
				store.healthProbeCalls,
				store.healthCalls,
				f.reader.getCalls,
				f.baseSource.calls,
				f.devSource.calls,
				f.clock.calls,
			)
		}
	})

	t.Run("nil switch allowed in disabled mode", func(t *testing.T) {
		f := newServiceFixture(t)
		f.reader.mode = experience.ModeOff
		deps := f.dependencies(nil)
		deps.KillSwitch = nil
		service := newStatusTestService(t, ModeDisabled, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "experience_off",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		if f.store.activeCalls != 0 || f.reader.modeCalls != 0 {
			t.Fatalf(
				"retained calls: active=%d mode=%d, want 0/0",
				f.store.activeCalls,
				f.reader.modeCalls,
			)
		}
	})
}

func TestStatus_ActiveManifestOutcomes(t *testing.T) {
	ctx := context.Background()

	t.Run("not found", func(t *testing.T) {
		f := newServiceFixture(t)
		f.store.activeErr = fmt.Errorf("secret-not-found-detail: %w", ErrNotFound)
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		if f.store.activeCalls != 1 || f.baseSource.calls != 0 {
			t.Fatalf(
				"missing active calls: active=%d base=%d",
				f.store.activeCalls,
				f.baseSource.calls,
			)
		}
	})

	t.Run("corrupt JSON in file store", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store := newStaleFileStore(t, ctx, f, graph, true)
		projectDir, err := store.projectDir(f.projectHash)
		if err != nil {
			t.Fatalf("projectDir: %v", err)
		}
		activePath := filepath.Join(projectDir, storeActiveFileName)
		if err = os.WriteFile(activePath, []byte("{not-json"), 0o600); err != nil {
			t.Fatalf("corrupt active manifest: %v", err)
		}
		filesBefore := storeTestProjectFiles(t, projectDir)
		activeBefore := storeTestReadFile(t, activePath)

		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)
		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ReasonCodes: []string{},
			Corrupt:     true,
		}
		requireStatusReportEqual(t, got, want)
		if f.baseSource.calls != 0 {
			t.Fatalf("corrupt manifest reached stale check: base calls=%d", f.baseSource.calls)
		}
		if filesAfter := storeTestProjectFiles(t, projectDir); !reflect.DeepEqual(filesAfter, filesBefore) {
			t.Fatalf("Status changed project files: before=%v after=%v", filesBefore, filesAfter)
		}
		if activeAfter := storeTestReadFile(t, activePath); !bytes.Equal(activeAfter, activeBefore) {
			t.Fatal("Status modified corrupt active manifest")
		}
	})

	t.Run("manifest hash mismatch", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newStaleHarness(t, f, graph, true)
		store.active.ContentSHA256 = testSHA256("status-bad-active-hash")
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ReasonCodes: []string{},
			Corrupt:     true,
		}
		requireStatusReportEqual(t, got, want)
		if f.baseSource.calls != 0 || store.loadVersionCalls != 0 {
			t.Fatalf(
				"invalid manifest reached stale check: base=%d loadVersion=%d",
				f.baseSource.calls,
				store.loadVersionCalls,
			)
		}
	})

	t.Run("manifest project mismatch", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newStaleHarness(t, f, graph, true)
		active := store.active
		active.ProjectIDHash = testSHA256("other-project")
		store.active = staleRehashActive(t, active)
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ReasonCodes: []string{},
			Corrupt:     true,
		}
		requireStatusReportEqual(t, got, want)
		if f.baseSource.calls != 0 || store.loadVersionCalls != 0 {
			t.Fatalf(
				"project mismatch reached stale check: base=%d loadVersion=%d",
				f.baseSource.calls,
				store.loadVersionCalls,
			)
		}
	})

	for _, testCase := range []struct {
		name        string
		err         error
		wantCorrupt bool
		wantBusy    bool
	}{
		{
			name:        "corrupt store error",
			err:         fmt.Errorf("secret-corrupt-/private: %w", ErrCorruptStore),
			wantCorrupt: true,
		},
		{
			name:     "store busy error",
			err:      fmt.Errorf("secret-busy-/private: %w", ErrStoreBusy),
			wantBusy: true,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.store.activeErr = testCase.err
			service := newStatusTestService(
				t,
				ModeEvaluate,
				f.dependencies(nil),
			)

			got, err := service.Status(ctx)
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			want := StatusReport{
				Effective: EffectiveMode{
					Mode:       ModeEvaluate,
					ReasonCode: "ok",
				},
				ReasonCodes: []string{},
				Corrupt:     testCase.wantCorrupt,
				LockBusy:    testCase.wantBusy,
			}
			requireStatusReportEqual(t, got, want)
		})
	}
}

func TestStatus_ExperienceOffReturnsSafeReportWithoutRetainedReads(t *testing.T) {
	ctx := context.Background()
	f := newServiceFixture(t)
	f.reader.mode = experience.ModeOff
	store := &statusForbiddenStore{}
	deps := f.dependencies(nil)
	deps.Store = store
	service := newStatusTestService(t, ModeEvaluate, deps)

	got, err := service.Status(ctx)
	if err != nil {
		t.Fatalf("Status with experience off: %v", err)
	}
	want := StatusReport{
		Effective: EffectiveMode{
			Mode:       ModeDisabled,
			ReasonCode: "experience_off",
		},
		ReasonCodes: []string{},
	}
	requireStatusReportEqual(t, got, want)
	if f.killSwitch.calls != 1 ||
		f.reader.modeCalls != 1 ||
		store.activeCalls != 0 ||
		store.healthProbeCalls != 0 ||
		store.healthCalls != 0 ||
		f.reader.getCalls != 0 ||
		f.baseSource.calls != 0 ||
		f.devSource.calls != 0 ||
		f.clock.calls != 0 {
		t.Fatalf(
			"experience off retained reads: kill=%d mode=%d active=%d probe=%d publicHealth=%d get=%d base=%d dev=%d clock=%d",
			f.killSwitch.calls,
			f.reader.modeCalls,
			store.activeCalls,
			store.healthProbeCalls,
			store.healthCalls,
			f.reader.getCalls,
			f.baseSource.calls,
			f.devSource.calls,
			f.clock.calls,
		)
	}
}

func TestStatus_FallbackReaderKillSwitchMarksStaleEvidence(
	t *testing.T,
) {
	ctx := context.Background()
	f := newServiceFixture(t)
	graph := newStaleGraph(t, f, storeBaseParentVersionID)
	store, _ := newStaleHarness(t, f, graph, true)
	resetStatusFixtureCalls(f)
	f.reader.getFn = func(
		context.Context,
		string,
		[]string,
		int,
	) ([]experience.Record, error) {
		return nil, fmt.Errorf(
			"secret-fallback-reader-/private: %w",
			experience.ErrKillSwitch,
		)
	}
	deps := f.dependencies(nil)
	deps.Store = store
	service := newStatusTestService(t, ModeEvaluate, deps)

	got, err := service.Status(ctx)
	if err != nil {
		t.Fatalf("Status with fallback reader kill switch: %v", err)
	}
	want := StatusReport{
		Effective: EffectiveMode{
			Mode:       ModeEvaluate,
			ReasonCode: "ok",
		},
		ActiveVersionID:       store.active.ActiveVersionID,
		PreviousGoodVersionID: store.active.PreviousGoodVersionID,
		Generation:            store.active.Generation,
		Stale:                 true,
		ReasonCodes:           []string{"stale_evidence"},
	}
	requireStatusReportEqual(t, got, want)
	if f.killSwitch.calls != 1 ||
		f.reader.modeCalls != 1 ||
		store.activeCalls != 1 ||
		f.reader.getCalls != 1 ||
		f.baseSource.calls != 0 ||
		f.clock.calls != 1 {
		t.Fatalf(
			"evaluate fallback calls: kill=%d mode=%d active=%d get=%d base=%d clock=%d",
			f.killSwitch.calls,
			f.reader.modeCalls,
			store.activeCalls,
			f.reader.getCalls,
			f.baseSource.calls,
			f.clock.calls,
		)
	}
}

func TestStatus_BaseAssetSentinelErrorsAreNotClassifiedAsStaleEvidence(
	t *testing.T,
) {
	ctx := context.Background()
	for _, testCase := range []struct {
		name     string
		sentinel error
	}{
		{name: "disabled", sentinel: ErrDisabled},
		{name: "kill switch", sentinel: ErrKillSwitch},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			store, _ := newStaleHarness(t, f, graph, true)
			const secret = "secret-status-base-asset-/private"
			f.baseSource.err = fmt.Errorf(
				"%s: %w",
				secret,
				testCase.sentinel,
			)
			deps := f.dependencies(nil)
			deps.Store = store
			service := newStatusTestService(t, ModeEvaluate, deps)

			got, err := service.Status(ctx)
			requireErrorIs(t, err, testCase.sentinel)
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Fatalf(
					"Status error = %v, want sanitized %v",
					err,
					testCase.sentinel,
				)
			}
			requireStatusActiveMetadata(t, got, store.active)
			if got.Stale || len(got.ReasonCodes) != 0 {
				t.Fatalf(
					"Status stale classification = (stale=%t reasons=%v), want none",
					got.Stale,
					got.ReasonCodes,
				)
			}
		})
	}
}

func TestStatus_StoreSentinelErrorsAreNotClassifiedAsStaleEvidence(t *testing.T) {
	ctx := context.Background()
	for _, testCase := range []struct {
		name     string
		sentinel error
	}{
		{name: "disabled", sentinel: ErrDisabled},
		{name: "kill switch", sentinel: ErrKillSwitch},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			stale, _ := newStaleHarness(t, f, graph, true)
			const secret = "secret-status-store-sentinel-/private"
			store := &statusTestStore{
				staleStore: stale,
				loadVersionErr: fmt.Errorf(
					"%s: %w",
					secret,
					testCase.sentinel,
				),
			}
			deps := f.dependencies(nil)
			deps.Store = store
			service := newStatusTestService(t, ModeEvaluate, deps)

			got, err := service.Status(ctx)
			requireErrorIs(t, err, testCase.sentinel)
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Fatalf(
					"Status error = %v, want sanitized %v",
					err,
					testCase.sentinel,
				)
			}
			requireStatusActiveMetadata(t, got, stale.active)
			if got.Stale || len(got.ReasonCodes) != 0 {
				t.Fatalf(
					"Status stale classification = (stale=%t reasons=%v), want none",
					got.Stale,
					got.ReasonCodes,
				)
			}
		})
	}
}

func TestStatus_StaleReasonsAndCorruptGraph(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh active graph", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newStaleHarness(t, f, graph, true)
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       store.active.ActiveVersionID,
			PreviousGoodVersionID: store.active.PreviousGoodVersionID,
			Generation:            store.active.Generation,
			ReasonCodes:           []string{},
		}
		requireStatusReportEqual(t, got, want)
	})

	t.Run("multiple sorted stale reasons", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newStaleHarness(t, f, graph, true)
		f.baseSource.snapshot.Fingerprint.BasePromptSHA256 = testSHA256("status-new-prompt")
		f.baseSource.snapshot.Fingerprint.BaseSkillsSHA256 = testSHA256("status-new-skills")
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       store.active.ActiveVersionID,
			PreviousGoodVersionID: store.active.PreviousGoodVersionID,
			Generation:            store.active.Generation,
			Stale:                 true,
			ReasonCodes:           []string{"base_prompt", "base_skills"},
		}
		requireStatusReportEqual(t, got, want)
	})

	t.Run("referenced evidence expired", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newStaleHarness(t, f, graph, true)
		const secret = "secret-status-evidence-content-/private"
		record := f.evidence[testEvidence1]
		record.TaskSummary = secret
		f.evidence[testEvidence1] = record
		f.clock.now = record.ExpiresAt
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       store.active.ActiveVersionID,
			PreviousGoodVersionID: store.active.PreviousGoodVersionID,
			Generation:            store.active.Generation,
			Stale:                 true,
			ReasonCodes:           []string{"stale_evidence"},
		}
		requireStatusReportEqual(t, got, want)
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("Status leaked stale evidence content: %s", encoded)
		}
		if f.reader.getCalls != 1 || f.baseSource.calls != 1 {
			t.Fatalf(
				"stale evidence calls get/base=%d/%d, want 1/1",
				f.reader.getCalls,
				f.baseSource.calls,
			)
		}
	})

	for _, testCase := range []struct {
		name string
		err  error
	}{
		{name: "corrupt store", err: ErrCorruptStore},
		{name: "not found", err: ErrNotFound},
		{name: "id conflict", err: ErrIDConflict},
		{name: "invalid candidate", err: ErrInvalidCandidate},
		{name: "gate not promoted", err: ErrGateNotPromoted},
	} {
		t.Run("graph "+testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			graph := newStaleGraph(t, f, storeBaseParentVersionID)
			stale, _ := newStaleHarness(t, f, graph, true)
			store := &statusTestStore{
				staleStore:     stale,
				loadVersionErr: fmt.Errorf("secret-graph-detail: %w", testCase.err),
			}
			deps := f.dependencies(nil)
			deps.Store = store
			service := newStatusTestService(t, ModeEvaluate, deps)

			got, err := service.Status(ctx)
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			want := StatusReport{
				Effective: EffectiveMode{
					Mode:       ModeEvaluate,
					ReasonCode: "ok",
				},
				ActiveVersionID:       stale.active.ActiveVersionID,
				PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
				Generation:            stale.active.Generation,
				ReasonCodes:           []string{},
				Corrupt:               true,
			}
			requireStatusReportEqual(t, got, want)
			if store.healthCalls != 1 {
				t.Fatalf("Health calls = %d, want 1", store.healthCalls)
			}
		})
	}

	t.Run("graph store busy", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		store := &statusTestStore{
			staleStore:     stale,
			loadVersionErr: fmt.Errorf("secret-busy-detail: %w", ErrStoreBusy),
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
			Generation:            stale.active.Generation,
			ReasonCodes:           []string{},
			LockBusy:              true,
		}
		requireStatusReportEqual(t, got, want)
	})
}

func TestStatus_FileStoreHealthFindings(t *testing.T) {
	ctx := context.Background()

	t.Run("lock busy", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store := newStaleFileStore(t, ctx, f, graph, true)
		projectDir, err := store.projectDir(f.projectHash)
		if err != nil {
			t.Fatalf("projectDir: %v", err)
		}
		lockPath := filepath.Join(projectDir, storeLockFileName)
		storeTestWriteFile(t, lockPath, []byte("busy"))
		filesBefore := storeTestProjectFiles(t, projectDir)
		lockBefore := storeTestReadFile(t, lockPath)

		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)
		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID: graph.version.ID,
			Generation:      1,
			ReasonCodes:     []string{},
			LockBusy:        true,
		}
		requireStatusReportEqual(t, got, want)
		if filesAfter := storeTestProjectFiles(t, projectDir); !reflect.DeepEqual(filesAfter, filesBefore) {
			t.Fatalf("Status changed project files: before=%v after=%v", filesBefore, filesAfter)
		}
		if lockAfter := storeTestReadFile(t, lockPath); !bytes.Equal(lockAfter, lockBefore) {
			t.Fatal("Status modified lock file")
		}
	})

	t.Run("unreferenced artifact read error", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store := newStaleFileStore(t, ctx, f, graph, true)
		active, err := store.Active(ctx, f.projectHash)
		if err != nil {
			t.Fatalf("Active: %v", err)
		}
		projectDir, err := store.projectDir(f.projectHash)
		if err != nil {
			t.Fatalf("projectDir: %v", err)
		}
		artifactContent := []byte("valid unreferenced artifact content")
		artifactSHA := storeTestSHA256(string(artifactContent))
		artifactPath := filepath.Join(
			projectDir,
			storeArtifactsDirectoryName,
			artifactSHA+".data",
		)
		storeTestWriteFile(t, artifactPath, artifactContent)
		filesBefore := storeTestProjectFiles(t, projectDir)
		artifactBefore := storeTestReadFile(t, artifactPath)

		secret := "secret-artifact-read-/private/status"
		store.hooks.beforeRead = func(path string) error {
			if path == artifactPath {
				return errors.New(secret)
			}
			return nil
		}
		defer func() {
			store.hooks = fileVersionStoreHooks{}
		}()

		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)
		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       active.ActiveVersionID,
			PreviousGoodVersionID: active.PreviousGoodVersionID,
			Generation:            active.Generation,
			ReasonCodes:           []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrIO)
		if errors.Is(err, ErrCorruptStore) || errors.Is(err, ErrStoreBusy) {
			t.Fatalf("Status error = %v, want only data-free ErrIO", err)
		}
		for _, forbidden := range []string{secret, artifactPath, projectDir} {
			if forbidden != "" && strings.Contains(err.Error(), forbidden) {
				t.Fatalf("Status error leaked %q: %v", forbidden, err)
			}
		}
		lockBusy, corrupt := store.Health(ctx, f.projectHash)
		if lockBusy || !corrupt {
			t.Fatalf(
				"Health = (lockBusy=%v, corrupt=%v), want (false, true)",
				lockBusy,
				corrupt,
			)
		}
		if filesAfter := storeTestProjectFiles(t, projectDir); !reflect.DeepEqual(filesAfter, filesBefore) {
			t.Fatalf("Status changed project files: before=%v after=%v", filesBefore, filesAfter)
		}
		if artifactAfter := storeTestReadFile(t, artifactPath); !bytes.Equal(artifactAfter, artifactBefore) {
			t.Fatal("Status modified unreadable artifact")
		}
	})

	t.Run("unreferenced corrupt object", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store := newStaleFileStore(t, ctx, f, graph, true)
		projectDir, err := store.projectDir(f.projectHash)
		if err != nil {
			t.Fatalf("projectDir: %v", err)
		}
		unreferencedID := candidateIDPrefix + testSHA256("status-unreferenced")
		corruptPath := filepath.Join(
			projectDir,
			storeCandidatesDirectoryName,
			unreferencedID+".json",
		)
		storeTestWriteFile(t, corruptPath, []byte("{not-json"))
		filesBefore := storeTestProjectFiles(t, projectDir)
		corruptBefore := storeTestReadFile(t, corruptPath)

		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)
		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID: graph.version.ID,
			Generation:      1,
			ReasonCodes:     []string{},
			Corrupt:         true,
		}
		requireStatusReportEqual(t, got, want)
		if filesAfter := storeTestProjectFiles(t, projectDir); !reflect.DeepEqual(filesAfter, filesBefore) {
			t.Fatalf("Status changed project files: before=%v after=%v", filesBefore, filesAfter)
		}
		if corruptAfter := storeTestReadFile(t, corruptPath); !bytes.Equal(corruptAfter, corruptBefore) {
			t.Fatal("Status modified corrupt object")
		}
	})
}

func TestStatus_HealthProbeFlagsPreservedWithErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("joined io keeps flags and returns error", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		baseStore := &statusTestStore{staleStore: stale}
		secret := "secret-health-probe-/private/status"
		store := &statusProbeTestStore{
			statusTestStore:     baseStore,
			healthProbeLockBusy: true,
			healthProbeCorrupt:  true,
			healthProbeErr: errors.Join(
				fmt.Errorf("%s: %w", secret, ErrCorruptStore),
				fmt.Errorf("%s: %w", secret, ErrIO),
			),
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
			Generation:            stale.active.Generation,
			ReasonCodes:           []string{},
			Corrupt:               true,
			LockBusy:              true,
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrIO)
		if errors.Is(err, ErrCorruptStore) {
			t.Fatalf("Status error = %v, unexpectedly contains ErrCorruptStore", err)
		}
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("Status error = %v, want sanitized ErrIO", err)
		}
		if store.healthProbeCalls != 1 ||
			baseStore.healthCalls != 0 ||
			stale.loadVersionCalls != 0 {
			t.Fatalf(
				"health probe calls: probe=%d publicHealth=%d staleVersion=%d",
				store.healthProbeCalls,
				baseStore.healthCalls,
				stale.loadVersionCalls,
			)
		}
	})

	t.Run("busy error preserves corrupt flag", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		baseStore := &statusTestStore{staleStore: stale}
		store := &statusProbeTestStore{
			statusTestStore:    baseStore,
			healthProbeCorrupt: true,
			healthProbeErr:     ErrStoreBusy,
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
			Generation:            stale.active.Generation,
			ReasonCodes:           []string{},
			Corrupt:               true,
			LockBusy:              true,
		}
		requireStatusReportEqual(t, got, want)
	})
}

func TestStatus_StoreAndStaleDependencyErrors(t *testing.T) {
	ctx := context.Background()
	secret := "secret-status-/private/detail"

	for _, testCase := range []struct {
		name     string
		storeErr error
		wantErr  error
	}{
		{
			name:     "wrapped io",
			storeErr: fmt.Errorf("%s: %w", secret, ErrIO),
			wantErr:  ErrIO,
		},
		{
			name:     "unexpected",
			storeErr: errors.New(secret),
			wantErr:  ErrIO,
		},
		{
			name:     "invalid config",
			storeErr: fmt.Errorf("%s: %w", secret, ErrInvalidConfig),
			wantErr:  ErrInvalidConfig,
		},
		{
			name: "joined corrupt and io",
			storeErr: errors.Join(
				fmt.Errorf("%s: %w", secret, ErrCorruptStore),
				fmt.Errorf("%s: %w", secret, ErrIO),
			),
			wantErr: ErrIO,
		},
		{
			name: "joined not found and io",
			storeErr: errors.Join(
				fmt.Errorf("%s: %w", secret, ErrNotFound),
				fmt.Errorf("%s: %w", secret, ErrIO),
			),
			wantErr: ErrIO,
		},
	} {
		t.Run("active "+testCase.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.store.activeErr = testCase.storeErr
			service := newStatusTestService(
				t,
				ModeEvaluate,
				f.dependencies(nil),
			)

			got, err := service.Status(ctx)
			want := StatusReport{
				Effective: EffectiveMode{
					Mode:       ModeEvaluate,
					ReasonCode: "ok",
				},
				ReasonCodes: []string{},
			}
			requireStatusReportEqual(t, got, want)
			requireErrorIs(t, err, testCase.wantErr)
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Fatalf("Status error = %v, want sanitized %v", err, testCase.wantErr)
			}
			if f.store.activeCalls != 1 || f.baseSource.calls != 0 {
				t.Fatalf(
					"active error calls: active=%d base=%d",
					f.store.activeCalls,
					f.baseSource.calls,
				)
			}
		})
	}

	t.Run("stale io", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		store := &statusTestStore{
			staleStore:     stale,
			loadVersionErr: fmt.Errorf("%s: %w", secret, ErrIO),
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
			Generation:            stale.active.Generation,
			ReasonCodes:           []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrIO)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("Status error = %v, want sanitized ErrIO", err)
		}
	})

	t.Run("missing base asset dependency", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		deps := f.dependencies(nil)
		deps.Store = stale
		deps.BaseAssets = nil
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
			Generation:            stale.active.Generation,
			ReasonCodes:           []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrInvalidConfig)
	})

	t.Run("missing stale graph loader", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		f.store.active = stale.active
		f.store.activeErr = nil
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
			Generation:            stale.active.Generation,
			ReasonCodes:           []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrInvalidConfig)
	})
}

func TestStatus_JoinedErrIOUsesStatusClassification(t *testing.T) {
	ctx := context.Background()
	const secret = "secret-status-joined-/private"
	joined := func(primary error) error {
		return errors.Join(
			fmt.Errorf("%s: %w", secret, primary),
			fmt.Errorf("%s: %w", secret, ErrIO),
		)
	}

	t.Run("active", func(t *testing.T) {
		f := newServiceFixture(t)
		f.store.activeErr = joined(ErrNotFound)
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrIO)
		if errors.Is(err, ErrNotFound) {
			t.Fatalf("Status error = %v, unexpectedly contains ErrNotFound", err)
		}
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("Status error = %v, want sanitized ErrIO", err)
		}
		if f.store.activeCalls != 1 || f.baseSource.calls != 0 {
			t.Fatalf(
				"active calls: store=%d base=%d",
				f.store.activeCalls,
				f.baseSource.calls,
			)
		}
	})

	t.Run("health", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		baseStore := &statusTestStore{staleStore: stale}
		store := &statusProbeTestStore{
			statusTestStore: baseStore,
			healthProbeErr:  joined(ErrCorruptStore),
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
			Generation:            stale.active.Generation,
			ReasonCodes:           []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrIO)
		if errors.Is(err, ErrCorruptStore) {
			t.Fatalf("Status error = %v, unexpectedly contains ErrCorruptStore", err)
		}
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("Status error = %v, want sanitized ErrIO", err)
		}
		if store.healthProbeCalls != 1 ||
			baseStore.healthCalls != 0 ||
			stale.loadVersionCalls != 0 {
			t.Fatalf(
				"health calls: probe=%d publicHealth=%d staleVersion=%d",
				store.healthProbeCalls,
				baseStore.healthCalls,
				stale.loadVersionCalls,
			)
		}
	})

	t.Run("stale", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		store := &statusTestStore{
			staleStore:     stale,
			loadVersionErr: joined(ErrCorruptStore),
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: stale.active.PreviousGoodVersionID,
			Generation:            stale.active.Generation,
			ReasonCodes:           []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrIO)
		if errors.Is(err, ErrCorruptStore) {
			t.Fatalf("Status error = %v, unexpectedly contains ErrCorruptStore", err)
		}
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("Status error = %v, want sanitized ErrIO", err)
		}
		if store.healthCalls != 1 {
			t.Fatalf("public Health calls = %d, want 1", store.healthCalls)
		}
	})
}

func TestMapVersionStoreError_PreservesOperationPrecedence(t *testing.T) {
	const secret = "secret-joined-store-/private/status"
	testCases := []struct {
		name string
		err  error
	}{
		{name: "disabled", err: ErrDisabled},
		{name: "invalid config", err: ErrInvalidConfig},
		{name: "kill switch", err: ErrKillSwitch},
		{name: "invalid candidate", err: ErrInvalidCandidate},
		{name: "sensitive data", err: ErrSensitiveData},
		{name: "id conflict", err: ErrIDConflict},
		{name: "stale", err: ErrStale},
		{name: "cas conflict", err: ErrCASConflict},
		{name: "not found", err: ErrNotFound},
		{name: "store busy", err: ErrStoreBusy},
		{name: "corrupt store", err: ErrCorruptStore},
		{name: "isolation unverified", err: ErrIsolationUnverified},
		{name: "gate not promoted", err: ErrGateNotPromoted},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			joined := errors.Join(
				fmt.Errorf("%s: %w", secret, testCase.err),
				fmt.Errorf("%s: %w", secret, ErrIO),
			)
			mapped := mapVersionStoreError("mutation", joined)
			requireErrorIs(t, mapped, testCase.err)
			if errors.Is(mapped, ErrIO) {
				t.Fatalf(
					"mapped error = %v, unexpectedly contains ErrIO",
					mapped,
				)
			}
			if strings.Contains(mapped.Error(), secret) {
				t.Fatalf("mapped error leaked detail: %v", mapped)
			}

			statusMapped := mapStatusVersionStoreError("status", joined)
			requireErrorIs(t, statusMapped, ErrIO)
			if errors.Is(statusMapped, testCase.err) {
				t.Fatalf(
					"status mapped error = %v, unexpectedly contains %v",
					statusMapped,
					testCase.err,
				)
			}
			if strings.Contains(statusMapped.Error(), secret) {
				t.Fatalf("status mapped error leaked detail: %v", statusMapped)
			}
		})
	}

	t.Run("operation sentinel order", func(t *testing.T) {
		for i, testCase := range testCases {
			parts := []error{
				fmt.Errorf("%s: %w", secret, ErrIO),
			}
			for j := len(testCases) - 1; j >= i; j-- {
				parts = append(parts, fmt.Errorf(
					"%s: %w",
					secret,
					testCases[j].err,
				))
			}
			mapped := mapVersionStoreError(
				"ordered",
				errors.Join(parts...),
			)
			requireErrorIs(t, mapped, testCase.err)
			if errors.Is(mapped, ErrIO) {
				t.Fatalf(
					"order %d mapped error = %v, unexpectedly contains ErrIO",
					i,
					mapped,
				)
			}
			for _, lower := range testCases[i+1:] {
				if errors.Is(mapped, lower.err) {
					t.Fatalf(
						"order %d mapped error = %v, unexpectedly contains %v",
						i,
						mapped,
						lower.err,
					)
				}
			}
		}
	})
}

func TestVersionStoreErrorMappers_ContextPrecedence(t *testing.T) {
	const secret = "secret-context-store-/private/status"
	for _, testCase := range []struct {
		name string
		err  error
	}{
		{name: "canceled", err: context.Canceled},
		{name: "deadline exceeded", err: context.DeadlineExceeded},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			joined := errors.Join(
				fmt.Errorf("%s: %w", secret, testCase.err),
				fmt.Errorf("%s: %w", secret, ErrDisabled),
				fmt.Errorf("%s: %w", secret, ErrIO),
			)
			for _, mapper := range []struct {
				name string
				fn   func(string, error) error
			}{
				{name: "version store", fn: mapVersionStoreError},
				{name: "status", fn: mapStatusVersionStoreError},
			} {
				got := mapper.fn("context", joined)
				if !errors.Is(got, testCase.err) {
					t.Fatalf(
						"%s mapper error = %v, want %v",
						mapper.name,
						got,
						testCase.err,
					)
				}
				if strings.Contains(got.Error(), secret) {
					t.Fatalf("%s mapper leaked detail: %v", mapper.name, got)
				}
			}
		})
	}
}

func TestStatus_ConfigDependencies(t *testing.T) {
	ctx := context.Background()

	t.Run("evaluate nil kill switch", func(t *testing.T) {
		f := newServiceFixture(t)
		deps := f.dependencies(nil)
		deps.KillSwitch = nil
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "kill_switch",
			},
			KillSwitch:  true,
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrInvalidConfig)
		if f.store.activeCalls != 0 || f.reader.modeCalls != 0 {
			t.Fatalf(
				"nil kill switch calls: store=%d mode=%d",
				f.store.activeCalls,
				f.reader.modeCalls,
			)
		}
	})

	t.Run("evaluate nil experience", func(t *testing.T) {
		f := newServiceFixture(t)
		deps := f.dependencies(nil)
		deps.Experience = nil
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "invalid_config",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrInvalidConfig)
		if f.killSwitch.calls != 1 || f.store.activeCalls != 0 {
			t.Fatalf(
				"nil experience calls: kill=%d store=%d",
				f.killSwitch.calls,
				f.store.activeCalls,
			)
		}
	})

	t.Run("evaluate invalid experience mode", func(t *testing.T) {
		f := newServiceFixture(t)
		f.reader.mode = experience.Mode("invalid")
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "invalid_config",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrInvalidConfig)
		if f.killSwitch.calls != 1 ||
			f.reader.modeCalls != 1 ||
			f.store.activeCalls != 0 {
			t.Fatalf(
				"invalid experience calls: kill=%d mode=%d store=%d",
				f.killSwitch.calls,
				f.reader.modeCalls,
				f.store.activeCalls,
			)
		}
	})

	t.Run("evaluate nil store", func(t *testing.T) {
		f := newServiceFixture(t)
		deps := f.dependencies(nil)
		deps.Store = nil
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		requireErrorIs(t, err, ErrInvalidConfig)
	})

	t.Run("disabled nil store", func(t *testing.T) {
		f := newServiceFixture(t)
		deps := f.dependencies(nil)
		deps.Store = nil
		service := newStatusTestService(t, ModeDisabled, deps)

		got, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "experience_off",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		if f.killSwitch.calls != 0 || f.reader.modeCalls != 0 {
			t.Fatalf(
				"retained calls: kill=%d mode=%d, want 0/0",
				f.killSwitch.calls,
				f.reader.modeCalls,
			)
		}
	})
}

func TestStatus_ContextAndNilInputs(t *testing.T) {
	ctx := context.Background()

	t.Run("nil service", func(t *testing.T) {
		var service *Service
		got, err := service.Status(ctx)
		requireStatusZeroReport(t, got)
		requireErrorIs(t, err, ErrInvalidConfig)
	})

	t.Run("nil context", func(t *testing.T) {
		f := newServiceFixture(t)
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)
		var nilContext context.Context
		got, err := service.Status(nilContext)
		requireStatusZeroReport(t, got)
		requireErrorIs(t, err, ErrInvalidConfig)
		if f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 ||
			f.store.activeCalls != 0 {
			t.Fatal("nil context touched dependencies")
		}
	})

	t.Run("canceled at entry", func(t *testing.T) {
		f := newServiceFixture(t)
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)
		canceled, cancel := context.WithCancel(ctx)
		cancel()

		got, err := service.Status(canceled)
		requireStatusExactContextError(t, got, err, context.Canceled)
		if f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 ||
			f.store.activeCalls != 0 {
			t.Fatal("pre-canceled context touched dependencies")
		}
	})

	t.Run("deadline exceeded at entry", func(t *testing.T) {
		f := newServiceFixture(t)
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)
		expired, cancel := context.WithDeadline(ctx, time.Time{})
		defer cancel()

		got, err := service.Status(expired)
		requireStatusExactContextError(t, got, err, context.DeadlineExceeded)
		if f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 ||
			f.store.activeCalls != 0 {
			t.Fatal("expired context touched dependencies")
		}
	})

	t.Run("canceled during effective kill switch", func(t *testing.T) {
		f := newServiceFixture(t)
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		f.killSwitch.onActive = cancel
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)

		got, err := service.Status(callCtx)
		requireStatusExactContextError(t, got, err, context.Canceled)
		if f.killSwitch.calls != 1 ||
			f.reader.modeCalls != 0 ||
			f.store.activeCalls != 0 {
			t.Fatalf(
				"kill cancellation calls: kill=%d mode=%d active=%d",
				f.killSwitch.calls,
				f.reader.modeCalls,
				f.store.activeCalls,
			)
		}
	})

	t.Run("canceled during experience mode", func(t *testing.T) {
		f := newServiceFixture(t)
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		f.reader.onMode = cancel
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)

		got, err := service.Status(callCtx)
		requireStatusExactContextError(t, got, err, context.Canceled)
		if f.killSwitch.calls != 1 ||
			f.reader.modeCalls != 1 ||
			f.store.activeCalls != 0 {
			t.Fatalf(
				"experience cancellation calls: kill=%d mode=%d active=%d",
				f.killSwitch.calls,
				f.reader.modeCalls,
				f.store.activeCalls,
			)
		}
	})

	t.Run("non-evaluate mode skips kill switch probe", func(t *testing.T) {
		f := newServiceFixture(t)
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		f.killSwitch.onActive = cancel
		service := newStatusTestService(
			t,
			ModeDisabled,
			f.dependencies(nil),
		)

		got, err := service.Status(callCtx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "experience_off",
			},
			ReasonCodes: []string{},
		}
		requireStatusReportEqual(t, got, want)
		if f.killSwitch.calls != 0 ||
			f.reader.modeCalls != 0 ||
			f.store.activeCalls != 0 ||
			f.reader.getCalls != 0 ||
			f.baseSource.calls != 0 ||
			f.clock.calls != 0 {
			t.Fatalf(
				"disabled retained calls: kill=%d mode=%d active=%d get=%d base=%d clock=%d",
				f.killSwitch.calls,
				f.reader.modeCalls,
				f.store.activeCalls,
				f.reader.getCalls,
				f.baseSource.calls,
				f.clock.calls,
			)
		}
	})

	t.Run("canceled during active read", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &statusTestStore{
			staleStore: stale,
			activeHook: cancel,
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(callCtx)
		requireStatusExactContextError(t, got, err, context.Canceled)
		if store.healthCalls != 0 ||
			f.baseSource.calls != 0 ||
			stale.activeCalls != 1 {
			t.Fatalf(
				"active cancellation calls: health=%d base=%d active=%d",
				store.healthCalls,
				f.baseSource.calls,
				stale.activeCalls,
			)
		}
	})

	t.Run("canceled during health", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		store := &statusTestStore{
			staleStore: stale,
			healthHook: cancel,
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(callCtx)
		requireStatusExactContextError(t, got, err, context.Canceled)
		if store.healthCalls != 1 ||
			f.baseSource.calls != 0 ||
			stale.loadVersionCalls != 0 {
			t.Fatalf(
				"health cancellation calls: health=%d base=%d loadVersion=%d",
				store.healthCalls,
				f.baseSource.calls,
				stale.loadVersionCalls,
			)
		}
	})

	t.Run("canceled during stale dependency", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		store, _ := newStaleHarness(t, f, graph, true)
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		f.baseSource.loadFn = func(
			context.Context,
			int,
		) (BaseAssetSnapshot, error) {
			cancel()
			return f.base, nil
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(callCtx)
		requireStatusExactContextError(t, got, err, context.Canceled)
		if f.baseSource.calls != 1 {
			t.Fatalf("base source calls = %d, want 1", f.baseSource.calls)
		}
	})

	t.Run("dependency returns exact context error", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		store := &statusTestStore{
			staleStore:     stale,
			loadVersionErr: context.Canceled,
		}
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		got, err := service.Status(ctx)
		requireStatusExactContextError(t, got, err, context.Canceled)
	})

	t.Run("context error from internal health probe", func(t *testing.T) {
		for _, wantErr := range []error{
			context.Canceled,
			context.DeadlineExceeded,
		} {
			t.Run(wantErr.Error(), func(t *testing.T) {
				f := newServiceFixture(t)
				graph := newStaleGraph(t, f, storeBaseParentVersionID)
				stale, _ := newStaleHarness(t, f, graph, true)
				baseStore := &statusTestStore{staleStore: stale}
				store := &statusProbeTestStore{
					statusTestStore:     baseStore,
					healthProbeLockBusy: true,
					healthProbeCorrupt:  true,
					healthProbeErr:      wantErr,
				}
				deps := f.dependencies(nil)
				deps.Store = store
				service := newStatusTestService(t, ModeEvaluate, deps)

				got, err := service.Status(ctx)
				requireStatusExactContextError(t, got, err, wantErr)
				if store.healthProbeCalls != 1 || baseStore.healthCalls != 0 {
					t.Fatalf(
						"health probe calls = %d, public health calls = %d, want 1/0",
						store.healthProbeCalls,
						baseStore.healthCalls,
					)
				}
			})
		}
	})
}

func TestStatus_JSONContractAndRedaction(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh empty reason codes serialize as array", func(t *testing.T) {
		f := newServiceFixture(t)
		service := newStatusTestService(
			t,
			ModeEvaluate,
			f.dependencies(nil),
		)
		report, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		encoded, err := json.Marshal(report)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if !strings.Contains(string(encoded), `"reason_codes":[]`) {
			t.Fatalf("fresh StatusReport JSON = %s, want empty reason_codes array", encoded)
		}
	})

	t.Run("populated contract has only safe fields", func(t *testing.T) {
		f := newServiceFixture(t)
		graph := newStaleGraph(t, f, storeBaseParentVersionID)
		stale, _ := newStaleHarness(t, f, graph, true)
		previousGood := "ver_" + testSHA256("status-json-previous-good")
		active := stale.active
		active.PreviousGoodVersionID = previousGood
		stale.active = staleRehashActive(t, active)
		store := &statusTestStore{
			staleStore:     stale,
			healthLockBusy: true,
			healthCorrupt:  true,
		}
		f.baseSource.snapshot.Fingerprint.BasePromptSHA256 = testSHA256("status-json-prompt")
		f.baseSource.snapshot.Fingerprint.BaseSkillsSHA256 = testSHA256("status-json-skills")
		deps := f.dependencies(nil)
		deps.Store = store
		service := newStatusTestService(t, ModeEvaluate, deps)

		report, err := service.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := StatusReport{
			Effective: EffectiveMode{
				Mode:       ModeEvaluate,
				ReasonCode: "ok",
			},
			ActiveVersionID:       stale.active.ActiveVersionID,
			PreviousGoodVersionID: previousGood,
			Generation:            stale.active.Generation,
			Stale:                 true,
			ReasonCodes: []string{
				"active_dependency",
				"base_prompt",
				"base_skills",
			},
			Corrupt:  true,
			LockBusy: true,
		}
		requireStatusReportEqual(t, report, want)

		encoded, err := json.Marshal(report)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		var topLevel map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &topLevel); err != nil {
			t.Fatalf("json.Unmarshal top level: %v", err)
		}
		wantKeys := []string{
			"active_version_id",
			"corrupt",
			"effective",
			"generation",
			"kill_switch",
			"lock_busy",
			"previous_good_version_id",
			"reason_codes",
			"stale",
		}
		gotKeys := make([]string, 0, len(topLevel))
		for key := range topLevel {
			gotKeys = append(gotKeys, key)
		}
		sort.Strings(gotKeys)
		if !reflect.DeepEqual(gotKeys, wantKeys) {
			t.Fatalf("StatusReport JSON keys = %v, want %v", gotKeys, wantKeys)
		}
		var effective map[string]json.RawMessage
		if err := json.Unmarshal(topLevel["effective"], &effective); err != nil {
			t.Fatalf("json.Unmarshal effective: %v", err)
		}
		effectiveKeys := make([]string, 0, len(effective))
		for key := range effective {
			effectiveKeys = append(effectiveKeys, key)
		}
		sort.Strings(effectiveKeys)
		if !reflect.DeepEqual(
			effectiveKeys,
			[]string{"mode", "reason_code"},
		) {
			t.Fatalf(
				"EffectiveMode JSON keys = %v, want [mode reason_code]",
				effectiveKeys,
			)
		}

		var roundTrip StatusReport
		if err := json.Unmarshal(encoded, &roundTrip); err != nil {
			t.Fatalf("json.Unmarshal StatusReport: %v", err)
		}
		if !reflect.DeepEqual(roundTrip, report) {
			t.Fatalf("round-trip StatusReport = %#v, want %#v", roundTrip, report)
		}
		body := string(encoded)
		for _, forbidden := range []string{
			testProjectID,
			f.evidence[testEvidence1].TaskSummary,
			graph.candidate.Artifacts[0].Content,
			graph.version.CandidateID,
			graph.promotion.ID,
			graph.final.ID,
		} {
			if forbidden != "" && strings.Contains(body, forbidden) {
				t.Fatalf("StatusReport JSON leaked %q: %s", forbidden, body)
			}
		}
	})
}

func resetStatusFixtureCalls(f *serviceFixture) {
	f.killSwitch.calls = 0
	f.reader.modeCalls = 0
	f.reader.getCalls = 0
	f.baseSource.calls = 0
	f.devSource.calls = 0
	f.clock.calls = 0
	f.store.activeCalls = 0
	f.store.saveCalls = 0
}
