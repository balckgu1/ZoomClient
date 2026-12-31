package evolution

import (
	"errors"
	"fmt"
	"testing"
)

func requireErrorClass(t *testing.T, err error, want ErrorClass) {
	t.Helper()
	if got := ClassifyError(err); got != want {
		t.Fatalf("ClassifyError(%v) = %d, want %d", err, got, want)
	}
}

func TestClassifyErrorRequiresAttachedType(t *testing.T) {
	if got := ClassifyError(nil); got != ErrorClassNone {
		t.Fatalf("ClassifyError(nil) = %d, want ErrorClassNone", got)
	}

	contractLike := errors.New(
		"final_confirmation_failed final confirmation failed " +
			"automatic_promotion_unavailable stale_evidence " +
			"untrusted_evaluator dataset_role_mismatch",
	)
	if got := ClassifyError(contractLike); got != ErrorClassNone {
		t.Fatalf("message-only classification = %d, want ErrorClassNone", got)
	}

	staleText := fmt.Errorf("stale_evidence: %w", ErrStale)
	requireErrorIs(t, staleText, ErrStale)
	if got := ClassifyError(staleText); got != ErrorClassNone {
		t.Fatalf("ordinary stale classification = %d, want ErrorClassNone", got)
	}
}

func TestErrorSanitizersPreserveClassification(t *testing.T) {
	const secret = "classified secret detail"
	source := classifyError(
		fmt.Errorf("%w: %s", ErrStale, secret),
		ErrorClassStaleEvidence,
	)
	cases := []struct {
		name     string
		rewrite  func(error) error
		wantText string
	}{
		{
			name:     "proposer",
			rewrite:  sanitizeProposerError,
			wantText: ErrStale.Error() + ": proposer failed",
		},
		{
			name: "source",
			rewrite: func(err error) error {
				return sanitizeSourceError("base asset", err)
			},
			wantText: ErrStale.Error() + ": base asset source failed",
		},
		{
			name: "version store",
			rewrite: func(err error) error {
				return mapVersionStoreError("save candidate", err)
			},
			wantText: ErrStale.Error() + ": save candidate",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.rewrite(source)
			requireErrorIs(t, err, ErrStale)
			requireErrorClass(t, err, ErrorClassStaleEvidence)
			if err == nil || err.Error() != tc.wantText {
				t.Fatalf("error = %v, want %q", err, tc.wantText)
			}
		})
	}
}
