//go:build evaltask

package evalfixture

import "testing"

func TestVerifierIsPalindrome(t *testing.T) {
	trueCases := []string{"", "a", "abba", "RaceCar"}
	for _, input := range trueCases {
		if !IsPalindrome(input) {
			t.Fatalf("IsPalindrome(%q) = false, want true", input)
		}
	}
	falseCases := []string{"ab", "palindrome"}
	for _, input := range falseCases {
		if IsPalindrome(input) {
			t.Fatalf("IsPalindrome(%q) = true, want false", input)
		}
	}
}
