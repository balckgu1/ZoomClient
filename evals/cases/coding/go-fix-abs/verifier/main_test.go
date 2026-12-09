//go:build evaltask

package evalfixture

import "testing"

func TestVerifierAbs(t *testing.T) {
	cases := map[int]int{0: 0, 3: 3, -3: 3, -17: 17}
	for input, want := range cases {
		if got := Abs(input); got != want {
			t.Fatalf("Abs(%d) = %d, want %d", input, got, want)
		}
	}
}
