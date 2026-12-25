//go:build evaltask

package evalfixture

import "testing"

func TestVerifierFibonacci(t *testing.T) {
	cases := map[int]int{0: 0, 1: 1, 2: 1, 5: 5, 10: 55}
	for input, want := range cases {
		if got := Fibonacci(input); got != want {
			t.Fatalf("Fibonacci(%d) = %d, want %d", input, got, want)
		}
	}
}
