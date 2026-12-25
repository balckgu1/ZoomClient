//go:build evaltask

package evalfixture

import "testing"

func TestVerifierFindIndex(t *testing.T) {
	if got := FindIndex([]int{4, 7, 9, 7}, 7); got != 1 {
		t.Fatalf("FindIndex first match = %d, want 1", got)
	}
	if got := FindIndex([]int{1, 2, 3}, 9); got != -1 {
		t.Fatalf("FindIndex missing = %d, want -1", got)
	}
	if got := FindIndex(nil, 1); got != -1 {
		t.Fatalf("FindIndex nil = %d, want -1", got)
	}
}
