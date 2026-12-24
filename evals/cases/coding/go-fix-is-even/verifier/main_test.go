//go:build evaltask

package evalfixture

import "testing"

func TestVerifierIsEven(t *testing.T) {
	cases := map[int]bool{0: true, 2: true, -4: true, 1: false, -3: false}
	for input, want := range cases {
		if got := IsEven(input); got != want {
			t.Fatalf("IsEven(%d) = %t, want %t", input, got, want)
		}
	}
}
