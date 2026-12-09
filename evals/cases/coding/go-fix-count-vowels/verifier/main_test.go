//go:build evaltask

package evalfixture

import "testing"

func TestVerifierCountVowels(t *testing.T) {
	cases := map[string]int{"": 0, "xyz": 0, "aeiou": 5, "AeIoU": 5, "ZoomClient": 4}
	for input, want := range cases {
		if got := CountVowels(input); got != want {
			t.Fatalf("CountVowels(%q) = %d, want %d", input, got, want)
		}
	}
}
