package prompt

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// BasePromptHash returns the SHA-256 digest of the fixed default prompt text.
// Runtime model, workdir, memory, date, and profile selections are excluded.
func BasePromptHash() string {
	base := strings.Join([]string{
		core,
		workFlow,
		communicationSection,
		toolProtocol,
		safetySection,
		skillTrustBoundary,
	}, "\n\n")
	sum := sha256.Sum256([]byte(base))
	return hex.EncodeToString(sum[:])
}
