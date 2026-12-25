//go:build evaltask

package evalfixture

import "testing"

func TestVerifierTrimSpaces(t *testing.T) {
	cases := map[string]string{
		"":            "",
		"   ":         "",
		"  hello  ":   "hello",
		"hello world": "hello world",
	}
	for input, want := range cases {
		if got := TrimSpaces(input); got != want {
			t.Fatalf("TrimSpaces(%q) = %q, want %q", input, got, want)
		}
	}
}
