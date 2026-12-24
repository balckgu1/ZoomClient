//go:build evaltask

package evalfixture

import "testing"

func TestVerifierFactorial(t *testing.T) {
	cases := map[int]int{0: 1, 1: 1, 5: 120, 6: 720}
	for input, want := range cases {
		if got := Factorial(input); got != want {
			t.Fatalf("Factorial(%d) = %d, want %d", input, got, want)
		}
	}
}
