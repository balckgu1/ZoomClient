//go:build evaltask

package evalfixture

import "testing"

func TestVerifierSumTo(t *testing.T) {
	if got := SumTo(0); got != 0 {
		t.Fatalf("SumTo(0) = %d, want 0", got)
	}
	if got := SumTo(1); got != 1 {
		t.Fatalf("SumTo(1) = %d, want 1", got)
	}
	if got := SumTo(5); got != 15 {
		t.Fatalf("SumTo(5) = %d, want 15", got)
	}
}
