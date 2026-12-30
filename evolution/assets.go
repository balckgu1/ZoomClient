package evolution

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"zoomClient/skills"
)

const (
	maxCandidateArtifacts     = 3
	maxPromptGuidanceBytes    = 1024
	maxSkillBytes             = 8192
	maxCandidateArtifactBytes = 12288
	promptGuidanceName        = "prompt-guidance"
)

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bauthorization\b\s*[:=]\s*\S+`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=_-]{6,}`),
	regexp.MustCompile(`(?i)\b(?:set-)?cookie\b\s*[:=]\s*\S+`),
	regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`(?i)\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`(?i)\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`(?i)\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`(?i)\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`(?i)\bAIza[0-9A-Za-z_-]{16,}\b`),
	regexp.MustCompile(`(?i)\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`(?i)\bglpat-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`(?i)\bnpm_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`(?i)\bhf_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`(?i)\bya29\.[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`(?i)\bSK[0-9a-f]{32}\b`),
	regexp.MustCompile(`(?i)\b(?:dop|doo)_v1_[a-f0-9]{64}\b`),
	regexp.MustCompile(`(?i)\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
	regexp.MustCompile(`(?i)\b(?:api[\s_-]?key|api[\s_-]?token|apikey|secret(?:[\s_-]?key)?|client[\s_-]?secret|accountkey|sharedaccesskey|private[\s_-]?key|password|passwd|pwd|access[\s_-]?token|refresh[\s_-]?token|auth[\s_-]?token|id[\s_-]?token|token)\b\s*[:=]\s*["']?[^\s"',;]{1,}`),
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/@]+@`),
	regexp.MustCompile(`(?i)(?:hidden[\s_-]?(?:test|sentinel)|secret[\s_-]?sentinel|test[\s_-]?sentinel|sentinel[\s_-]?value|do[\s_-]?not[\s_-]?leak|fake[\s_-]?secret)`),
	regexp.MustCompile(`(?i)\b[A-Z][A-Z0-9_]*SENTINEL[A-Z0-9_]*\b`),
}

var forbiddenBoundaryFragments = []string{
	"<evolution-guidance",
	"</evolution-guidance>",
	"<experience-context",
	"</experience-context>",
}

type artifactKey struct {
	kind ArtifactKind
	name string
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func normalizeLineEndings(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	return strings.ReplaceAll(content, "\r", "\n")
}

func normalizeForSecurityScan(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		// Match skills' scan normalization: remove format characters, fold
		// fullwidth ASCII, and lowercase before secret/boundary matching.
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if unicode.IsSpace(r) {
			r = ' '
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func containsSecret(value string) bool {
	normalized := normalizeForSecurityScan(value)
	for _, pattern := range secretPatterns {
		if pattern.MatchString(value) || pattern.MatchString(normalized) {
			return true
		}
	}
	return false
}

func containsForbiddenBoundary(value string) bool {
	candidates := [...]string{strings.ToLower(value), normalizeForSecurityScan(value)}
	for _, candidate := range candidates {
		for _, fragment := range forbiddenBoundaryFragments {
			if strings.Contains(candidate, fragment) {
				return true
			}
		}
	}
	return false
}

func invalidCandidate(detail string) error {
	return fmt.Errorf("%w: %s", ErrInvalidCandidate, detail)
}

func sensitiveCandidateError() error {
	return fmt.Errorf("%w: %w", ErrInvalidCandidate, ErrSensitiveData)
}

func validateTextSafety(value, label string) error {
	if !utf8.ValidString(value) {
		return invalidCandidate(label + " utf-8")
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return invalidCandidate(label + " control character")
		}
	}
	if containsSecret(value) {
		return sensitiveCandidateError()
	}
	if containsForbiddenBoundary(value) {
		return invalidCandidate(label + " boundary")
	}
	for _, r := range value {
		if unicode.Is(unicode.Cf, r) {
			return invalidCandidate(label + " control character")
		}
	}
	return nil
}

func validateArtifactText(content string, limit int) error {
	if len(content) < 1 || len(content) > limit {
		return invalidCandidate("artifact size")
	}
	return validateTextSafety(content, "artifact")
}

func validateSkillManifestSafety(manifest skills.SkillManifest) error {
	fields := []struct {
		label string
		value string
	}{
		{label: "skill manifest name", value: manifest.Name},
		{label: "skill manifest description", value: manifest.Description},
		{label: "skill manifest license", value: manifest.License},
		{label: "skill manifest compatibility", value: manifest.Compatibility},
	}
	for _, field := range fields {
		if err := validateTextSafety(field.value, field.label); err != nil {
			return err
		}
	}

	keys := make([]string, 0, len(manifest.Metadata))
	for key := range manifest.Metadata {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := manifest.Metadata[key]
		if err := validateTextSafety(
			key+": "+value,
			"skill metadata entry",
		); err != nil {
			return err
		}
		if err := validateTextSafety(key, "skill metadata key"); err != nil {
			return err
		}
		if err := validateTextSafety(value, "skill metadata value"); err != nil {
			return err
		}
	}
	return nil
}

func isAllowedSkillFrontmatterKey(key string) bool {
	switch key {
	case "name", "description", "license", "compatibility", "metadata", "allowed-tools":
		return true
	default:
		return false
	}
}

func yamlIndent(line string) (int, bool) {
	indent := 0
	for indent < len(line) && line[indent] == ' ' {
		indent++
	}
	if indent < len(line) && line[indent] == '\t' {
		return 0, false
	}
	return indent, true
}

func findYAMLMappingColon(line string) int {
	searchStart := 0
	if len(line) > 0 && (line[0] == '\'' || line[0] == '"') {
		quote := line[0]
		closed := false
		for i := 1; i < len(line); i++ {
			if quote == '"' && line[i] == '\\' {
				i++
				continue
			}
			if line[i] == quote {
				if quote == '\'' && i+1 < len(line) && line[i+1] == '\'' {
					i++
					continue
				}
				searchStart = i + 1
				closed = true
				break
			}
		}
		if !closed {
			return -1
		}
		for searchStart < len(line) && (line[searchStart] == ' ' || line[searchStart] == '\t') {
			searchStart++
		}
		if searchStart >= len(line) || line[searchStart] != ':' {
			return -1
		}
		return searchStart
	}
	for i := searchStart; i < len(line); i++ {
		if line[i] != ':' {
			continue
		}
		if i+1 == len(line) || line[i+1] == ' ' || line[i+1] == '\t' {
			return i
		}
	}
	return -1
}

func yamlQuotedScalarCloses(value string, quote byte) bool {
	for i := 0; i < len(value); {
		if quote == '"' && value[i] == '\\' {
			i += 2
			continue
		}
		if value[i] == quote {
			if quote == '\'' && i+1 < len(value) && value[i+1] == '\'' {
				i += 2
				continue
			}
			return true
		}
		i++
	}
	return false
}

func isYAMLBlockScalarHeader(value string) bool {
	if value == "" || (value[0] != '|' && value[0] != '>') {
		return false
	}
	i := 1
	for i < len(value) {
		switch value[i] {
		case '+', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			i++
		default:
			if value[i] != ' ' && value[i] != '\t' {
				return false
			}
			rest := strings.TrimSpace(value[i:])
			return rest == "" || strings.HasPrefix(rest, "#")
		}
	}
	return true
}

// validateSkillFrontmatterKeys validates the block-style YAML subset accepted
// by L2 before skills.ParseSkillContent can silently ignore unknown top-level
// keys or resolve flow, alias, tag, or merge structures.
func validateSkillFrontmatterKeys(content string) error {
	content = normalizeLineEndings(content)
	if !strings.HasPrefix(content, "---\n") {
		return nil
	}
	rest := strings.TrimPrefix(content, "---\n")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return invalidCandidate("skill frontmatter keys")
	}
	frontmatter := rest[:end]
	if strings.ContainsAny(frontmatter, "\u2028\u2029") {
		return invalidCandidate("skill frontmatter line separator")
	}

	seen := make(map[string]struct{})
	sawTopLevel := false
	continuationIndent := -1
	blockScalarIndent := -1
	var openQuote byte
	for _, line := range strings.Split(frontmatter, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent, validIndent := yamlIndent(line)
		if !validIndent {
			return invalidCandidate("skill frontmatter key form")
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}

		if blockScalarIndent >= 0 {
			if indent > blockScalarIndent {
				continue
			}
			blockScalarIndent = -1
		}
		if openQuote != 0 {
			if indent > continuationIndent {
				if yamlQuotedScalarCloses(line, openQuote) {
					openQuote = 0
					continuationIndent = -1
				}
				continue
			}
			openQuote = 0
			continuationIndent = -1
		}
		if continuationIndent >= 0 {
			if indent > continuationIndent {
				continue
			}
			continuationIndent = -1
		}

		if !sawTopLevel {
			if indent != 0 {
				return invalidCandidate("skill frontmatter key form")
			}
			sawTopLevel = true
		}

		body := line[indent:]
		contentIndent := indent
		isSequenceItem := false
		if len(body) > 0 && body[0] == '-' &&
			(len(body) == 1 || body[1] == ' ' || body[1] == '\t') {
			if indent == 0 {
				return invalidCandidate("skill frontmatter key form")
			}
			isSequenceItem = true
			offset := 1
			for offset < len(body) && (body[offset] == ' ' || body[offset] == '\t') {
				offset++
			}
			if offset == len(body) || body[offset] == '#' {
				continue
			}
			contentIndent += offset
			body = body[offset:]
		}

		switch body[0] {
		case '{', '[', '&', '*', '!', '?':
			return invalidCandidate("skill frontmatter key form")
		}
		if isSequenceItem && (body[0] == '|' || body[0] == '>') && isYAMLBlockScalarHeader(body) {
			blockScalarIndent = indent
			continue
		}

		colon := findYAMLMappingColon(body)
		if colon < 0 {
			if indent == 0 {
				return invalidCandidate("skill frontmatter key form")
			}
			if isSequenceItem {
				continuationIndent = indent
			}
			continue
		}

		if indent == 0 {
			key := body[:colon]
			if !isAllowedSkillFrontmatterKey(key) {
				return invalidCandidate("skill frontmatter key")
			}
			if _, duplicate := seen[key]; duplicate {
				return invalidCandidate("skill frontmatter duplicate key")
			}
			seen[key] = struct{}{}
		} else {
			key := strings.TrimSpace(body[:colon])
			if key == "<<" {
				return invalidCandidate("skill frontmatter key form")
			}
		}

		value := strings.TrimLeft(body[colon+1:], " \t")
		if value == "" || strings.HasPrefix(value, "#") {
			continue
		}
		switch value[0] {
		case '{', '[', '&', '*', '!':
			return invalidCandidate("skill frontmatter key form")
		}
		if value[0] == '|' || value[0] == '>' {
			if isYAMLBlockScalarHeader(value) {
				blockScalarIndent = contentIndent
			}
			continue
		}
		if value[0] == '\'' || value[0] == '"' {
			openQuote = value[0]
			if yamlQuotedScalarCloses(value[1:], openQuote) {
				openQuote = 0
			} else {
				continuationIndent = contentIndent
			}
			continue
		}
		continuationIndent = contentIndent
	}
	return nil
}

func validateArtifactVetting(artifact Artifact) error {
	if err := validateTextSafety(artifact.Name, "artifact name"); err != nil {
		return err
	}
	switch artifact.Kind {
	case ArtifactPromptGuidance:
		if artifact.Name != promptGuidanceName {
			return invalidCandidate("prompt guidance name")
		}
		flags := skills.ScanSkill(skills.SkillManifest{Name: promptGuidanceName}, artifact.Content)
		if skills.MaxSeverity(flags) >= skills.FlagWarn {
			return invalidCandidate("prompt guidance vetting")
		}
	case ArtifactSkill:
		if err := skills.ValidateSkillName(artifact.Name); err != nil {
			return invalidCandidate("skill name")
		}
		if err := validateSkillFrontmatterKeys(artifact.Content); err != nil {
			return err
		}
		manifest, body, err := skills.ParseSkillContent(artifact.Content)
		if err != nil {
			return invalidCandidate("skill frontmatter")
		}
		if err := validateSkillManifestSafety(manifest); err != nil {
			return err
		}
		if strings.TrimSpace(manifest.Name) == "" || manifest.Name != artifact.Name {
			return invalidCandidate("skill manifest name")
		}
		if strings.TrimSpace(manifest.Description) == "" {
			return invalidCandidate("skill description")
		}
		if manifest.AllowedTools != "" {
			return invalidCandidate("skill allowed-tools")
		}
		flags := skills.ScanSkill(manifest, body)
		if skills.MaxSeverity(flags) >= skills.FlagWarn {
			return invalidCandidate("skill vetting")
		}
	default:
		return invalidCandidate("artifact kind")
	}
	return nil
}

func normalizeArtifact(raw Artifact) (Artifact, error) {
	limit := maxPromptGuidanceBytes
	if raw.Kind == ArtifactSkill {
		limit = maxSkillBytes
	} else if raw.Kind != ArtifactPromptGuidance {
		return Artifact{}, invalidCandidate("artifact kind")
	}

	content := normalizeLineEndings(raw.Content)
	if err := validateArtifactText(content, limit); err != nil {
		return Artifact{}, err
	}
	normalized := Artifact{
		Kind:    raw.Kind,
		Name:    raw.Name,
		Content: content,
		SHA256:  sha256Hex([]byte(content)),
		Size:    len(content),
	}
	if err := validateArtifactVetting(normalized); err != nil {
		return Artifact{}, err
	}
	return normalized, nil
}

func artifactsLess(left, right Artifact) bool {
	if left.Kind != right.Kind {
		return left.Kind < right.Kind
	}
	return left.Name < right.Name
}

func validateArtifactSetBasics(raw []Artifact) error {
	if len(raw) < 1 || len(raw) > maxCandidateArtifacts {
		return invalidCandidate("artifact count")
	}
	seen := make(map[artifactKey]struct{}, len(raw))
	promptCount := 0
	for _, artifact := range raw {
		key := artifactKey{kind: artifact.Kind, name: artifact.Name}
		if _, exists := seen[key]; exists {
			return invalidCandidate("duplicate artifact")
		}
		seen[key] = struct{}{}
		if artifact.Kind == ArtifactPromptGuidance {
			promptCount++
			if promptCount > 1 {
				return invalidCandidate("prompt guidance count")
			}
		}
	}
	return nil
}

func normalizeArtifacts(raw []Artifact) ([]Artifact, error) {
	if err := validateArtifactSetBasics(raw); err != nil {
		return nil, err
	}
	normalized := make([]Artifact, 0, len(raw))
	totalBytes := 0
	for _, artifact := range raw {
		next, err := normalizeArtifact(artifact)
		if err != nil {
			return nil, err
		}
		totalBytes += next.Size
		if totalBytes > maxCandidateArtifactBytes {
			return nil, invalidCandidate("artifact total size")
		}
		normalized = append(normalized, next)
	}
	sort.Slice(normalized, func(i, j int) bool {
		return artifactsLess(normalized[i], normalized[j])
	})
	return normalized, nil
}

func validateFinalizedArtifacts(raw []Artifact) error {
	if err := validateArtifactSetBasics(raw); err != nil {
		return err
	}
	validated := make([]Artifact, 0, len(raw))
	totalBytes := 0
	for _, artifact := range raw {
		expected, err := normalizeArtifact(artifact)
		if err != nil {
			return err
		}
		if artifact.Content != expected.Content ||
			artifact.SHA256 != expected.SHA256 ||
			artifact.Size != expected.Size {
			return invalidCandidate("non-canonical artifact")
		}
		totalBytes += expected.Size
		if totalBytes > maxCandidateArtifactBytes {
			return invalidCandidate("artifact total size")
		}
		validated = append(validated, expected)
	}
	if !sort.SliceIsSorted(validated, func(i, j int) bool {
		return artifactsLess(validated[i], validated[j])
	}) {
		return invalidCandidate("artifact order")
	}
	return nil
}
