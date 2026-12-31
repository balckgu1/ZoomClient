package evolution

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"zoomClient/experience"
)

const effectiveModeTestProjectID = "project-l2-07-effective-mode"

func newEffectiveModeTestService(
	t *testing.T,
	mode Mode,
	deps ServiceDependencies,
) *Service {
	t.Helper()
	service, err := NewService(
		Config{Mode: mode},
		effectiveModeTestProjectID,
		deps,
	)
	if err != nil {
		t.Fatalf("NewService(%q): %v", mode, err)
	}
	return service
}

func TestPromoteMode_IsReservedAndDisabled(t *testing.T) {
	testCases := []struct {
		name string
		mode Mode
	}{
		{name: "canonical", mode: ModePromote},
		{name: "trimmed and lowercased", mode: Mode(" PrOmOtE ")},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			reader := &fakeExperienceReader{mode: experience.ModeEnabled}
			killSwitch := &fakeKillSwitch{}
			service := newEffectiveModeTestService(
				t,
				testCase.mode,
				ServiceDependencies{
					Experience: reader,
					KillSwitch: killSwitch,
				},
			)

			if service.cfg.Mode != ModePromote {
				t.Fatalf("canonical configured mode = %q, want %q", service.cfg.Mode, ModePromote)
			}
			if service.mode != ModeDisabled {
				t.Fatalf("runtime mode = %q, want %q", service.mode, ModeDisabled)
			}

			got, err := service.EffectiveMode(context.Background())
			if err != nil {
				t.Fatalf("EffectiveMode error = %v, want nil", err)
			}
			want := EffectiveMode{
				Mode:       ModeDisabled,
				ReasonCode: "automatic_promotion_unavailable",
			}
			if got != want {
				t.Fatalf("EffectiveMode = %#v, want %#v", got, want)
			}
			if killSwitch.calls != 0 || reader.modeCalls != 0 {
				t.Fatalf(
					"reserved promote touched dependencies: kill switch=%d experience=%d",
					killSwitch.calls,
					reader.modeCalls,
				)
			}
		})
	}
}

func TestKillSwitch_DisablesL2(t *testing.T) {
	reader := &fakeExperienceReader{mode: experience.ModeOff}
	killSwitch := &fakeKillSwitch{active: true}
	service := newEffectiveModeTestService(
		t,
		ModeEvaluate,
		ServiceDependencies{
			Experience: reader,
			KillSwitch: killSwitch,
		},
	)

	got, err := service.EffectiveMode(context.Background())
	if err != nil {
		t.Fatalf("EffectiveMode error = %v, want nil", err)
	}
	want := EffectiveMode{
		Mode:       ModeDisabled,
		ReasonCode: "kill_switch",
	}
	if got != want {
		t.Fatalf("EffectiveMode = %#v, want %#v", got, want)
	}
	if killSwitch.calls != 1 {
		t.Fatalf("kill switch calls = %d, want 1", killSwitch.calls)
	}
	if reader.modeCalls != 0 {
		t.Fatalf("active kill switch read experience mode %d times", reader.modeCalls)
	}
}

func TestEffectiveMode_UnknownAndExplicitlyDisabledModes(t *testing.T) {
	testCases := []struct {
		name string
		mode Mode
		want EffectiveMode
	}{
		{
			name: "unknown",
			mode: Mode("unknown"),
			want: EffectiveMode{Mode: ModeDisabled, ReasonCode: "invalid_config"},
		},
		{
			name: "unknown trimmed and lowercased",
			mode: Mode("  UnKnOwN  "),
			want: EffectiveMode{Mode: ModeDisabled, ReasonCode: "invalid_config"},
		},
		{
			name: "empty is unknown",
			mode: Mode(""),
			want: EffectiveMode{Mode: ModeDisabled, ReasonCode: "invalid_config"},
		},
		{
			name: "explicit disabled",
			mode: ModeDisabled,
			want: EffectiveMode{Mode: ModeDisabled, ReasonCode: "experience_off"},
		},
		{
			name: "disabled trimmed and lowercased",
			mode: Mode("  DiSaBlEd  "),
			want: EffectiveMode{Mode: ModeDisabled, ReasonCode: "experience_off"},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			reader := &fakeExperienceReader{mode: experience.ModeObserve}
			killSwitch := &fakeKillSwitch{}
			service := newEffectiveModeTestService(
				t,
				testCase.mode,
				ServiceDependencies{
					Experience: reader,
					KillSwitch: killSwitch,
				},
			)

			got, err := service.EffectiveMode(context.Background())
			if err != nil {
				t.Fatalf("EffectiveMode error = %v, want nil", err)
			}
			if got != testCase.want {
				t.Fatalf("EffectiveMode = %#v, want %#v", got, testCase.want)
			}
			if killSwitch.calls != 0 || reader.modeCalls != 0 {
				t.Fatalf(
					"non-evaluate mode touched dependencies: kill switch=%d experience=%d",
					killSwitch.calls,
					reader.modeCalls,
				)
			}
		})
	}
}

func TestEffectiveMode_EvaluateExperienceModes(t *testing.T) {
	testCases := []struct {
		name       string
		mode       experience.Mode
		want       EffectiveMode
		wantErr    error
		wantErrSet bool
	}{
		{
			name: "observe",
			mode: experience.ModeObserve,
			want: EffectiveMode{Mode: ModeEvaluate, ReasonCode: "ok"},
		},
		{
			name: "enabled",
			mode: experience.ModeEnabled,
			want: EffectiveMode{Mode: ModeEvaluate, ReasonCode: "ok"},
		},
		{
			name: "off",
			mode: experience.ModeOff,
			want: EffectiveMode{Mode: ModeDisabled, ReasonCode: "experience_off"},
		},
		{
			name:       "invalid",
			mode:       experience.Mode("invalid"),
			want:       EffectiveMode{Mode: ModeDisabled, ReasonCode: "invalid_config"},
			wantErr:    ErrInvalidConfig,
			wantErrSet: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			reader := &fakeExperienceReader{mode: testCase.mode}
			killSwitch := &fakeKillSwitch{}
			killSwitch.onActive = func() {
				if reader.modeCalls != 0 {
					t.Fatal("experience mode was read before kill switch")
				}
			}
			reader.onMode = func() {
				if killSwitch.calls != 1 {
					t.Fatalf(
						"kill switch calls when experience mode was read = %d, want 1",
						killSwitch.calls,
					)
				}
			}
			service := newEffectiveModeTestService(
				t,
				ModeEvaluate,
				ServiceDependencies{
					Experience: reader,
					KillSwitch: killSwitch,
				},
			)

			got, err := service.EffectiveMode(context.Background())
			if testCase.wantErrSet {
				if !errors.Is(err, testCase.wantErr) {
					t.Fatalf("EffectiveMode error = %v, want %v", err, testCase.wantErr)
				}
			} else if err != nil {
				t.Fatalf("EffectiveMode error = %v, want nil", err)
			}
			if got != testCase.want {
				t.Fatalf("EffectiveMode = %#v, want %#v", got, testCase.want)
			}
			if killSwitch.calls != 1 || reader.modeCalls != 1 {
				t.Fatalf(
					"dependency calls kill switch/experience = %d/%d, want 1/1",
					killSwitch.calls,
					reader.modeCalls,
				)
			}
		})
	}
}

func TestEffectiveMode_KillSwitchErrorFailsClosed(t *testing.T) {
	secret := "kill-switch-secret-/private/evolution"
	testCases := []struct {
		name string
		ks   *fakeKillSwitch
	}{
		{
			name: "inactive with error",
			ks: &fakeKillSwitch{
				err: fmt.Errorf("%s: %w", secret, ErrIO),
			},
		},
		{
			name: "active with error",
			ks: &fakeKillSwitch{
				active: true,
				err:    errors.New(secret),
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			reader := &fakeExperienceReader{mode: experience.ModeObserve}
			service := newEffectiveModeTestService(
				t,
				ModeEvaluate,
				ServiceDependencies{
					Experience: reader,
					KillSwitch: testCase.ks,
				},
			)

			got, err := service.EffectiveMode(context.Background())
			want := EffectiveMode{Mode: ModeDisabled, ReasonCode: "kill_switch"}
			if got != want {
				t.Fatalf("EffectiveMode = %#v, want %#v", got, want)
			}
			if !errors.Is(err, ErrKillSwitch) {
				t.Fatalf("EffectiveMode error = %v, want ErrKillSwitch", err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("kill switch error leaked detail: %v", err)
			}
			if reader.modeCalls != 0 {
				t.Fatalf("failed kill switch read experience mode %d times", reader.modeCalls)
			}
		})
	}
}

func TestEffectiveMode_KillSwitchContextErrors(t *testing.T) {
	for _, wantErr := range []error{
		context.Canceled,
		context.DeadlineExceeded,
	} {
		t.Run(wantErr.Error(), func(t *testing.T) {
			reader := &fakeExperienceReader{mode: experience.ModeObserve}
			killSwitch := &fakeKillSwitch{err: wantErr}
			service := newEffectiveModeTestService(
				t,
				ModeEvaluate,
				ServiceDependencies{
					Experience: reader,
					KillSwitch: killSwitch,
				},
			)

			got, err := service.EffectiveMode(context.Background())
			if !errors.Is(err, wantErr) {
				t.Fatalf("EffectiveMode error = %v, want %v", err, wantErr)
			}
			if got != (EffectiveMode{}) {
				t.Fatalf("EffectiveMode = %#v, want zero", got)
			}
			if killSwitch.calls != 1 || reader.modeCalls != 0 {
				t.Fatalf(
					"kill-switch context error calls = %d/%d, want 1/0",
					killSwitch.calls,
					reader.modeCalls,
				)
			}
		})
	}
}

func TestEffectiveMode_NilDependenciesFailClosed(t *testing.T) {
	t.Run("nil service", func(t *testing.T) {
		var service *Service
		got, err := service.EffectiveMode(context.Background())
		want := EffectiveMode{Mode: ModeDisabled, ReasonCode: "invalid_config"}
		if got != want {
			t.Fatalf("EffectiveMode = %#v, want %#v", got, want)
		}
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("EffectiveMode error = %v, want ErrInvalidConfig", err)
		}
	})

	t.Run("nil kill switch", func(t *testing.T) {
		reader := &fakeExperienceReader{mode: experience.ModeObserve}
		service := newEffectiveModeTestService(
			t,
			ModeEvaluate,
			ServiceDependencies{Experience: reader},
		)

		got, err := service.EffectiveMode(context.Background())
		want := EffectiveMode{Mode: ModeDisabled, ReasonCode: "kill_switch"}
		if got != want {
			t.Fatalf("EffectiveMode = %#v, want %#v", got, want)
		}
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("EffectiveMode error = %v, want ErrInvalidConfig", err)
		}
		if reader.modeCalls != 0 {
			t.Fatalf("nil kill switch read experience mode %d times", reader.modeCalls)
		}
	})

	t.Run("nil experience", func(t *testing.T) {
		killSwitch := &fakeKillSwitch{}
		service := newEffectiveModeTestService(
			t,
			ModeEvaluate,
			ServiceDependencies{KillSwitch: killSwitch},
		)

		got, err := service.EffectiveMode(context.Background())
		want := EffectiveMode{Mode: ModeDisabled, ReasonCode: "invalid_config"}
		if got != want {
			t.Fatalf("EffectiveMode = %#v, want %#v", got, want)
		}
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("EffectiveMode error = %v, want ErrInvalidConfig", err)
		}
		if killSwitch.calls != 1 {
			t.Fatalf("kill switch calls = %d, want 1", killSwitch.calls)
		}
	})
}

func TestEffectiveMode_ContextAndDependencyOrdering(t *testing.T) {
	t.Run("canceled before configured mode", func(t *testing.T) {
		service := newEffectiveModeTestService(
			t,
			ModePromote,
			ServiceDependencies{},
		)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		got, err := service.EffectiveMode(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("EffectiveMode error = %v, want context.Canceled", err)
		}
		if got != (EffectiveMode{}) {
			t.Fatalf("EffectiveMode = %#v, want zero", got)
		}
	})

	t.Run("canceled before nil dependencies", func(t *testing.T) {
		service := newEffectiveModeTestService(
			t,
			ModeEvaluate,
			ServiceDependencies{},
		)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		got, err := service.EffectiveMode(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("EffectiveMode error = %v, want context.Canceled", err)
		}
		if got != (EffectiveMode{}) {
			t.Fatalf("EffectiveMode = %#v, want zero", got)
		}
	})

	t.Run("nil context", func(t *testing.T) {
		reader := &fakeExperienceReader{mode: experience.ModeObserve}
		killSwitch := &fakeKillSwitch{}
		service := newEffectiveModeTestService(
			t,
			ModeEvaluate,
			ServiceDependencies{
				Experience: reader,
				KillSwitch: killSwitch,
			},
		)

		var nilContext context.Context
		got, err := service.EffectiveMode(nilContext)
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("EffectiveMode error = %v, want ErrInvalidConfig", err)
		}
		if got != (EffectiveMode{}) {
			t.Fatalf("EffectiveMode = %#v, want zero", got)
		}
		if killSwitch.calls != 0 || reader.modeCalls != 0 {
			t.Fatalf(
				"nil context touched dependencies: kill switch=%d experience=%d",
				killSwitch.calls,
				reader.modeCalls,
			)
		}
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		reader := &fakeExperienceReader{mode: experience.ModeObserve}
		killSwitch := &fakeKillSwitch{}
		service := newEffectiveModeTestService(
			t,
			ModeEvaluate,
			ServiceDependencies{
				Experience: reader,
				KillSwitch: killSwitch,
			},
		)
		ctx, cancel := context.WithDeadline(context.Background(), time.Time{})
		defer cancel()

		got, err := service.EffectiveMode(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("EffectiveMode error = %v, want context.DeadlineExceeded", err)
		}
		if got != (EffectiveMode{}) {
			t.Fatalf("EffectiveMode = %#v, want zero", got)
		}
		if killSwitch.calls != 0 || reader.modeCalls != 0 {
			t.Fatalf(
				"expired context touched dependencies: kill switch=%d experience=%d",
				killSwitch.calls,
				reader.modeCalls,
			)
		}
	})

	t.Run("canceled during kill switch", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		reader := &fakeExperienceReader{mode: experience.ModeOff}
		killSwitch := &fakeKillSwitch{active: true}
		killSwitch.onActive = cancel
		service := newEffectiveModeTestService(
			t,
			ModeEvaluate,
			ServiceDependencies{
				Experience: reader,
				KillSwitch: killSwitch,
			},
		)

		got, err := service.EffectiveMode(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("EffectiveMode error = %v, want context.Canceled", err)
		}
		if got != (EffectiveMode{}) {
			t.Fatalf("EffectiveMode = %#v, want zero", got)
		}
		if killSwitch.calls != 1 || reader.modeCalls != 0 {
			t.Fatalf(
				"kill-switch cancellation calls kill switch/experience = %d/%d, want 1/0",
				killSwitch.calls,
				reader.modeCalls,
			)
		}
	})

	t.Run("canceled during experience mode", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		reader := &fakeExperienceReader{mode: experience.ModeObserve}
		reader.onMode = cancel
		killSwitch := &fakeKillSwitch{}
		service := newEffectiveModeTestService(
			t,
			ModeEvaluate,
			ServiceDependencies{
				Experience: reader,
				KillSwitch: killSwitch,
			},
		)

		got, err := service.EffectiveMode(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("EffectiveMode error = %v, want context.Canceled", err)
		}
		if got != (EffectiveMode{}) {
			t.Fatalf("EffectiveMode = %#v, want zero", got)
		}
		if killSwitch.calls != 1 || reader.modeCalls != 1 {
			t.Fatalf(
				"experience cancellation calls kill switch/experience = %d/%d, want 1/1",
				killSwitch.calls,
				reader.modeCalls,
			)
		}
	})
}
