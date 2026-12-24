//go:build evaltask

package evalfixture

import "testing"

func TestVerifierMax(t *testing.T) {
	if got := Max(2, 5); got != 5 {
		t.Fatalf("Max(2, 5) = %d, want 5", got)
	}
	if got := Max(9, -1); got != 9 {
		t.Fatalf("Max(9, -1) = %d, want 9", got)
	}
	if got := Max(4, 4); got != 4 {
		t.Fatalf("Max(4, 4) = %d, want 4", got)
	}
}
