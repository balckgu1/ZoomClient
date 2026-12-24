//go:build evaltask

package evalfixture

import "testing"

func TestVerifierReverseString(t *testing.T) {
	cases := map[string]string{"": "", "a": "a", "abc": "cba", "你好": "好你"}
	for input, want := range cases {
		if got := ReverseString(input); got != want {
			t.Fatalf("ReverseString(%q) = %q, want %q", input, got, want)
		}
	}
}
