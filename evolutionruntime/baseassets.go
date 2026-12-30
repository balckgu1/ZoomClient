package evolutionruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"zoomClient/evolution"
	"zoomClient/model"
	"zoomClient/permission"
	"zoomClient/prompt"
	"zoomClient/skills"
	"zoomClient/tools"
)

const RuntimeSchemaSHA256 = "23ec46b4c624721c856806a89e366f5c57fd00b6acbfe19a6017d464bd531cd3"

var (
	evolutionPrivateKeyBlockPattern = regexp.MustCompile(
		`(?is)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`,
	)
	evolutionPrivateKeyHeaderPattern = regexp.MustCompile(
		`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|-----END [A-Z0-9 ]*PRIVATE KEY-----`,
	)
	evolutionURLUserinfoPattern = regexp.MustCompile(
		`(?i)([a-z][a-z0-9+.-]*://)([^/\s?#@]+)@`,
	)
	evolutionAuthorizationSchemeQuotedDoublePattern = regexp.MustCompile(
		`(?i)(` + evolutionPermissionAuthorizationKeyPattern + `\s*[:=]\s*(?:bearer|basic|token)\s+)"(?:\\.|[^"\\])*"`,
	)
	evolutionAuthorizationSchemeQuotedSinglePattern = regexp.MustCompile(
		`(?i)(` + evolutionPermissionAuthorizationKeyPattern + `\s*[:=]\s*(?:bearer|basic|token)\s+)'(?:\\.|[^'\\])*'`,
	)
	evolutionAuthorizationQuotedDoublePattern = regexp.MustCompile(
		`(?i)(` + evolutionPermissionAuthorizationKeyPattern + `\s*[:=]\s*")([ \t]*)(?:(bearer|basic|token)(\s+))?(?:\\.|[^"\\])*"`,
	)
	evolutionAuthorizationQuotedSinglePattern = regexp.MustCompile(
		`(?i)(` + evolutionPermissionAuthorizationKeyPattern + `\s*[:=]\s*')([ \t]*)(?:(bearer|basic|token)(\s+))?(?:\\.|[^'\\])*'`,
	)
	evolutionAuthorizationUnquotedPattern = regexp.MustCompile(
		`(?i)(` + evolutionPermissionAuthorizationKeyPattern + `\s*[:=]\s*(?:(?:bearer|basic|token)\s+)?)` +
			evolutionAuthorizationUnquotedValuePattern,
	)
	evolutionPermissionAssignmentPattern = regexp.MustCompile(
		`(?i)(` + evolutionPermissionCredentialKeyPattern + `\s*[:=]\s*(?:(?:bearer|basic)\s+)?)` +
			evolutionPermissionCredentialValuePattern,
	)
	evolutionCookieHeaderPattern = regexp.MustCompile(
		`(?i)(?:"set-cookie"|'set-cookie'|"cookie"|'cookie'|\bset-cookie\b|\bcookie\b)[ \t]*[:=][ \t]*`,
	)
	evolutionBearerCredentialPattern = regexp.MustCompile(
		`(?i)(\bbearer\s+)` + evolutionPermissionCredentialValuePattern,
	)
	evolutionProviderKeyPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bsk-[a-z0-9_-]+`),
		regexp.MustCompile(`(?i)\b(?:gh[pousr]_[a-z0-9_]+|github_pat_[a-z0-9_]+)`),
		regexp.MustCompile(`(?i)\bAKIA[a-z0-9]+`),
	}
)

const (
	evolutionPermissionCredentialUnquotedValuePattern = `[A-Za-z0-9._~+/=%:@!?-]+`
	evolutionAuthorizationUnquotedValuePattern        = `(?:` + evolutionPermissionCredentialUnquotedValuePattern + `|\[REDACTED\])`
	evolutionPermissionCredentialValuePattern         = `(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|` +
		evolutionPermissionCredentialUnquotedValuePattern + `)`
	evolutionPermissionCredentialKeyCorePattern = `(?:[a-z0-9]+[_-])*` +
		`(?:api[_-]?key|api[_-]?token|access[_-]?key(?:[_-]?id)?|access[_-]?token|` +
		`refresh[_-]?token|auth[_-]?token|id[_-]?token|session[_-]?token|bearer[_-]?token|` +
		`oauth[_-]?token|client[_-]?secret|app[_-]?secret|secret[_-]?access[_-]?key|` +
		`secret[_-]?key|token|password|passwd|secret)`
	evolutionPermissionCredentialKeyPattern = `(?:"(?:` + evolutionPermissionCredentialKeyCorePattern +
		`)"|'(?:` + evolutionPermissionCredentialKeyCorePattern +
		`)'|\b(?:` + evolutionPermissionCredentialKeyCorePattern + `)\b)`
	evolutionPermissionAuthorizationKeyPattern = `(?:"(?:proxy-)?authorization"|'(?:proxy-)?authorization'|` +
		`\b(?:proxy-)?authorization\b)`
)

// BaseAssetSource provides the production base assets to evolution services.
type BaseAssetSource struct {
	SkillRegistry *skills.SkillRegistry
	ToolRegistry  *tools.ToolRegister
	PermitManager *permission.Manager
	Preset        *model.Preset
}

type evolutionToolSchemaFingerprint struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Parameters  map[string]interface{} `json:"parameters"`
}

type evolutionPermissionPolicyFingerprint struct {
	Mode  string                      `json:"mode"`
	Allow []PermissionRuleFingerprint `json:"allow"`
	Deny  []PermissionRuleFingerprint `json:"deny"`
}

// PermissionRuleFingerprint is the stable, redacted representation of a
// permission rule used by the base permission-policy fingerprint.
type PermissionRuleFingerprint struct {
	Tool     string `json:"tool"`
	Behavior string `json:"behavior"`
	Path     string `json:"path"`
	Content  string `json:"content"`
}

type evolutionModelIdentityFingerprint struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	ModelName string `json:"model_name"`
	BaseURL   string `json:"base_url"`
}

// BuildBaseFingerprint returns the canonical production fingerprint for the
// supplied runtime base assets and the public metadata for skill assets.
func BuildBaseFingerprint(
	ctx context.Context,
	skillRegistry *skills.SkillRegistry,
	toolRegistry *tools.ToolRegister,
	permitManager *permission.Manager,
	preset *model.Preset,
) (evolution.BaseFingerprint, []evolution.PublicAssetInfo, error) {
	if err := checkEvolutionAdapterContext(ctx); err != nil {
		return evolution.BaseFingerprint{}, nil, err
	}
	switch {
	case skillRegistry == nil:
		return evolution.BaseFingerprint{}, nil, evolutionAdapterInvalidConfig("skill registry")
	case toolRegistry == nil:
		return evolution.BaseFingerprint{}, nil, evolutionAdapterInvalidConfig("tool registry")
	case permitManager == nil:
		return evolution.BaseFingerprint{}, nil, evolutionAdapterInvalidConfig("permission manager")
	case preset == nil:
		return evolution.BaseFingerprint{}, nil, evolutionAdapterInvalidConfig("model preset")
	}

	skillsSHA256, assets, err := evolutionBaseSkillsSHA256(ctx, skillRegistry)
	if err != nil {
		return evolution.BaseFingerprint{}, nil, err
	}
	toolsSHA256, err := evolutionToolSchemaSHA256(ctx, toolRegistry)
	if err != nil {
		return evolution.BaseFingerprint{}, nil, err
	}
	if err := checkEvolutionAdapterContext(ctx); err != nil {
		return evolution.BaseFingerprint{}, nil, err
	}
	permissionSHA256, err := PermissionPolicySHA256(permitManager)
	if err != nil {
		return evolution.BaseFingerprint{}, nil, err
	}
	if err := checkEvolutionAdapterContext(ctx); err != nil {
		return evolution.BaseFingerprint{}, nil, err
	}
	modelSHA256, err := ModelIdentitySHA256(preset)
	if err != nil {
		return evolution.BaseFingerprint{}, nil, err
	}
	if err := checkEvolutionAdapterContext(ctx); err != nil {
		return evolution.BaseFingerprint{}, nil, err
	}

	return evolution.BaseFingerprint{
		BasePromptSHA256:       prompt.BasePromptHash(),
		BaseSkillsSHA256:       skillsSHA256,
		ToolSchemaSHA256:       toolsSHA256,
		PermissionPolicySHA256: permissionSHA256,
		ModelIdentitySHA256:    modelSHA256,
		RuntimeSchemaSHA256:    RuntimeSchemaSHA256,
	}, assets, nil
}

// LoadBaseAssets returns the current base fingerprint and public asset
// metadata for an evolution service dependency.
func (s *BaseAssetSource) LoadBaseAssets(
	ctx context.Context,
) (evolution.BaseAssetSnapshot, error) {
	if err := checkEvolutionAdapterContext(ctx); err != nil {
		return evolution.BaseAssetSnapshot{}, err
	}
	if s == nil {
		return evolution.BaseAssetSnapshot{}, evolutionAdapterInvalidConfig("base asset source")
	}
	fingerprint, assets, err := BuildBaseFingerprint(
		ctx,
		s.SkillRegistry,
		s.ToolRegistry,
		s.PermitManager,
		s.Preset,
	)
	if err != nil {
		return evolution.BaseAssetSnapshot{}, err
	}
	return evolution.BaseAssetSnapshot{
		Fingerprint: fingerprint,
		Assets:      assets,
	}, nil
}

func checkEvolutionAdapterContext(ctx context.Context) error {
	if ctx == nil {
		return evolutionAdapterInvalidConfig("nil context")
	}
	return ctx.Err()
}

func evolutionAdapterInvalidConfig(detail string) error {
	return fmt.Errorf("%w: %s", evolution.ErrInvalidConfig, detail)
}

func evolutionBaseSkillsSHA256(
	ctx context.Context,
	registry *skills.SkillRegistry,
) (string, []evolution.PublicAssetInfo, error) {
	names := registry.Names()
	hasher := sha256.New()
	assets := make([]evolution.PublicAssetInfo, 0, len(names))
	for _, name := range names {
		if err := checkEvolutionAdapterContext(ctx); err != nil {
			return "", nil, err
		}
		document, ok := registry.Get(name)
		if !ok || document.Path == "" {
			return "", nil, evolutionAdapterInvalidConfig("skill asset")
		}
		raw, err := os.ReadFile(document.Path)
		if err != nil {
			return "", nil, evolutionAdapterInvalidConfig("skill asset read")
		}
		if err := checkEvolutionAdapterContext(ctx); err != nil {
			return "", nil, err
		}
		sum := sha256.Sum256(raw)
		assets = append(assets, evolution.PublicAssetInfo{
			Kind:   "skill",
			Name:   name,
			SHA256: hex.EncodeToString(sum[:]),
			Size:   len(raw),
		})
		_, _ = hasher.Write([]byte(name))
		_, _ = hasher.Write([]byte{0})
		_, _ = hasher.Write(raw)
	}
	return hex.EncodeToString(hasher.Sum(nil)), assets, nil
}

func evolutionToolSchemaSHA256(
	ctx context.Context,
	registry *tools.ToolRegister,
) (string, error) {
	registered := registry.GetAll()
	sort.Slice(registered, func(i, j int) bool {
		return registered[i].Name() < registered[j].Name()
	})

	hasher := sha256.New()
	for _, tool := range registered {
		if err := checkEvolutionAdapterContext(ctx); err != nil {
			return "", err
		}
		encoded, err := json.Marshal(evolutionToolSchemaFingerprint{
			Name:        tool.Name(),
			Description: tool.Description(),
			Parameters:  tool.Parameters(),
		})
		if err != nil {
			return "", evolutionAdapterInvalidConfig("tool schema encoding")
		}
		_, _ = hasher.Write(encoded)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// PermissionPolicySHA256 returns the canonical fingerprint of the manager's
// current mode and redacted allow/deny rules.
func PermissionPolicySHA256(manager *permission.Manager) (string, error) {
	snapshot := manager.Snapshot()
	policy := evolutionPermissionPolicyFingerprint{
		Mode:  string(snapshot.Mode),
		Allow: evolutionPermissionRulesFingerprint(snapshot.AllowRules),
		Deny:  evolutionPermissionRulesFingerprint(snapshot.DenyRules),
	}
	encoded, err := json.Marshal(policy)
	if err != nil {
		return "", evolutionAdapterInvalidConfig("permission policy encoding")
	}
	return evolutionSHA256Hex(encoded), nil
}

// PermissionRulesFingerprint returns sorted, redacted permission rules.
func PermissionRulesFingerprint(
	rules []permission.Rule,
) []PermissionRuleFingerprint {
	return evolutionPermissionRulesFingerprint(rules)
}

func evolutionPermissionRulesFingerprint(
	rules []permission.Rule,
) []PermissionRuleFingerprint {
	fingerprints := make([]PermissionRuleFingerprint, 0, len(rules))
	for _, rule := range rules {
		fingerprints = append(fingerprints, PermissionRuleFingerprint{
			Tool:     RedactPermissionCredentialValues(rule.Tool),
			Behavior: RedactPermissionCredentialValues(string(rule.Behavior)),
			Path:     RedactPermissionCredentialValues(rule.Path),
			Content:  RedactPermissionCredentialValues(rule.Content),
		})
	}
	sort.Slice(fingerprints, func(i, j int) bool {
		if fingerprints[i].Tool != fingerprints[j].Tool {
			return fingerprints[i].Tool < fingerprints[j].Tool
		}
		if fingerprints[i].Behavior != fingerprints[j].Behavior {
			return fingerprints[i].Behavior < fingerprints[j].Behavior
		}
		if fingerprints[i].Path != fingerprints[j].Path {
			return fingerprints[i].Path < fingerprints[j].Path
		}
		return fingerprints[i].Content < fingerprints[j].Content
	})
	return fingerprints
}

// RedactPermissionCredentialValues replaces credential values with stable
// placeholders while retaining surrounding policy structure.
func RedactPermissionCredentialValues(value string) string {
	value = evolutionPrivateKeyBlockPattern.ReplaceAllString(
		value,
		"[REDACTED_PRIVATE_KEY]",
	)
	value = evolutionPrivateKeyHeaderPattern.ReplaceAllString(
		value,
		"[REDACTED_PRIVATE_KEY]",
	)
	value = evolutionURLUserinfoPattern.ReplaceAllString(
		value,
		"${1}[REDACTED]@",
	)
	value = evolutionRedactCookieHeaderValues(value)
	value = evolutionAuthorizationSchemeQuotedDoublePattern.ReplaceAllString(
		value,
		`${1}[REDACTED]`,
	)
	value = evolutionAuthorizationSchemeQuotedSinglePattern.ReplaceAllString(
		value,
		`${1}[REDACTED]`,
	)
	value = evolutionAuthorizationQuotedDoublePattern.ReplaceAllString(
		value,
		`${1}${2}${3}${4}[REDACTED]"`,
	)
	value = evolutionAuthorizationQuotedSinglePattern.ReplaceAllString(
		value,
		`${1}${2}${3}${4}[REDACTED]'`,
	)
	value = evolutionAuthorizationUnquotedPattern.ReplaceAllString(
		value,
		"${1}[REDACTED]",
	)
	value = evolutionPermissionAssignmentPattern.ReplaceAllString(
		value,
		"${1}[REDACTED]",
	)
	value = evolutionBearerCredentialPattern.ReplaceAllString(
		value,
		"${1}[REDACTED]",
	)
	for _, pattern := range evolutionProviderKeyPatterns {
		value = pattern.ReplaceAllString(value, "[REDACTED_PROVIDER_KEY]")
	}
	return value
}

func evolutionRedactCookieHeaderValues(value string) string {
	matches := evolutionCookieHeaderPattern.FindAllStringIndex(value, -1)
	if len(matches) == 0 {
		return value
	}

	var builder strings.Builder
	builder.Grow(len(value))
	cursor := 0
	for _, match := range matches {
		if match[0] < cursor {
			continue
		}
		prefix := value[match[0]:match[1]]
		builder.WriteString(value[cursor:match[0]])
		builder.WriteString(prefix)

		headerStart := match[1]
		if headerStart >= len(value) {
			cursor = headerStart
			continue
		}
		redactSetCookie := strings.Contains(strings.ToLower(prefix), "set-cookie")

		if quote := value[headerStart]; quote == '"' || quote == '\'' {
			builder.WriteByte(quote)
			headerEnd := evolutionCookieQuotedValueEnd(value, headerStart+1, quote)
			builder.WriteString(evolutionRedactCookieHeaderFields(
				value[headerStart+1:headerEnd],
				redactSetCookie,
			))
			if headerEnd < len(value) {
				builder.WriteByte(value[headerEnd])
				headerEnd++
			}
			cursor = headerEnd
			continue
		}

		headerEnd := headerStart
		for headerEnd < len(value) &&
			value[headerEnd] != '\r' &&
			value[headerEnd] != '\n' {
			headerEnd++
		}
		builder.WriteString(evolutionRedactCookieHeaderFields(
			value[headerStart:headerEnd],
			redactSetCookie,
		))
		cursor = headerEnd
	}
	if cursor < len(value) {
		builder.WriteString(value[cursor:])
	}
	return builder.String()
}

func evolutionCookieQuotedValueEnd(value string, start int, quote byte) int {
	for i := start; i < len(value); i++ {
		switch value[i] {
		case '\\':
			i++
		case quote:
			return i
		}
	}
	return len(value)
}

func evolutionRedactCookieHeaderFields(header string, redactFirstOnly bool) string {
	if header == "" {
		return header
	}

	var builder strings.Builder
	builder.Grow(len(header))
	fieldStart := 0
	fieldIndex := 0
	for {
		separator := evolutionCookieFieldSeparator(header, fieldStart)
		fieldEnd := len(header)
		if separator >= 0 {
			fieldEnd = separator
		}
		field := header[fieldStart:fieldEnd]
		if !redactFirstOnly || fieldIndex == 0 {
			builder.WriteString(evolutionRedactCookieFieldValue(field))
		} else {
			builder.WriteString(field)
		}
		if separator < 0 {
			break
		}
		builder.WriteByte(';')
		fieldStart = separator + 1
		fieldIndex++
	}
	return builder.String()
}

func evolutionCookieFieldSeparator(header string, start int) int {
	var quote byte
	escaped := false
	for i := start; i < len(header); i++ {
		current := header[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if current == '\\' {
				escaped = true
				continue
			}
			if current == quote {
				quote = 0
			}
			continue
		}
		if current == '"' || current == '\'' {
			quote = current
			continue
		}
		if current == ';' {
			return i
		}
	}
	return -1
}

func evolutionRedactCookieFieldValue(field string) string {
	equals := strings.IndexByte(field, '=')
	if equals < 0 {
		return field
	}
	prefix := field[:equals+1]
	remainder := field[equals+1:]
	leading := len(remainder) - len(strings.TrimLeft(remainder, " \t"))
	if leading == len(remainder) {
		return field
	}
	trailing := len(remainder) - len(strings.TrimRight(remainder, " \t"))
	valueEnd := len(remainder) - trailing
	trimmed := remainder[leading:valueEnd]
	placeholder := "[REDACTED]"
	if len(trimmed) >= 2 &&
		((trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"') ||
			(trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'')) {
		placeholder = string(trimmed[0]) + placeholder + string(trimmed[len(trimmed)-1])
	}
	return prefix + remainder[:leading] + placeholder + remainder[valueEnd:]
}

// ModelIdentitySHA256 returns the canonical fingerprint for a model preset.
func ModelIdentitySHA256(preset *model.Preset) (string, error) {
	parsed, err := url.Parse(preset.BaseURL)
	if err != nil {
		return "", evolutionAdapterInvalidConfig("model base url")
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""

	encoded, err := json.Marshal(evolutionModelIdentityFingerprint{
		Name:      preset.Name,
		Type:      preset.Type,
		ModelName: preset.ModelName,
		BaseURL:   parsed.String(),
	})
	if err != nil {
		return "", evolutionAdapterInvalidConfig("model identity encoding")
	}
	return evolutionSHA256Hex(encoded), nil
}

func evolutionSHA256Hex(encoded []byte) string {
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
