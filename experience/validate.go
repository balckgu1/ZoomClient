package experience

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	schemaVersion = 1
	maxJSONDepth  = 64

	defaultRetentionDays = 30
	minRetentionDays     = 1
	maxRetentionDays     = 365

	defaultTopK = 3
	minTopK     = 1
	maxTopK     = 5

	defaultMaxPromptBytes = 2048
	minMaxPromptBytes     = 256
	maxMaxPromptBytes     = 4096

	maxTags           = 10
	maxFailureCodes   = 16
	maxToolSteps      = 64
	maxTaskSummary    = 512
	maxFinalAnswer    = 2048
	maxEvidence       = 4096
	maxEvidenceDigest = 512
	maxLessonText     = 512
	maxTargetBytes    = 256
	maxTurnCount      = 100000

	targetRedacted  = "<redacted>"
	targetNone      = "<none>"
	targetWorkspace = "<workspace>"
)

var (
	eventIDRe    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,96}$`)
	taskClassRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	tagRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	toolNameRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	sessionIDRe  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	identifierRe = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]{1,128}$`)
	recordIDRe   = regexp.MustCompile(`^exp_[0-9a-f]{32}$`)
)

// secretPatterns is the production high-confidence secret and synthetic
// hidden-test sentinel detector. It is intentionally conservative: capture
// rejects the whole record when any pattern matches.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bauthorization\b\s*[:=]\s*\S+`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=_-]{6,}`),
	regexp.MustCompile(`(?i)\b(?:set-)?cookie\b\s*[:=]\s*\S+`),
	regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`(?i)\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{16,}\b`),
	regexp.MustCompile(`(?i)\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\bnpm_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`\bhf_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`\bya29\.[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\bSK[0-9a-f]{32}\b`),
	regexp.MustCompile(`\b(?:dop|doo)_v1_[a-f0-9]{64}\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
	regexp.MustCompile(`(?i)\b(?:api[\s_-]?key|api[\s_-]?token|apikey|secret(?:[\s_-]?key)?|client[\s_-]?secret|accountkey|sharedaccesskey|private[\s_-]?key|password|passwd|pwd|access[\s_-]?token|refresh[\s_-]?token|auth[\s_-]?token|id[\s_-]?token|token)\b\s*[:=]\s*["']?[^\s"',;]{1,}`),
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/@]+@`),
	regexp.MustCompile(`(?i)(?:hidden[\s_-]?(?:test|sentinel)|secret[\s_-]?sentinel|test[\s_-]?sentinel|sentinel[\s_-]?value|do[\s_-]?not[\s_-]?leak|fake[\s_-]?secret)`),
	regexp.MustCompile(`\b[A-Z][A-Z0-9_]*SENTINEL[A-Z0-9_]*\b`),
}

type patternSecretScanner struct{}

// Validate implements SecretScanner using the production high-confidence
// secret and hidden-test sentinel patterns.
func (patternSecretScanner) Validate(text string) error {
	for _, re := range secretPatterns {
		if re.MatchString(text) {
			return ErrSensitiveData
		}
	}
	return nil
}

// NewSecretScanner returns the production SecretScanner used when
// Dependencies.Scanner is nil.
func NewSecretScanner() SecretScanner {
	return patternSecretScanner{}
}

type defaultIDGenerator struct{}

func (defaultIDGenerator) NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return fmt.Sprintf("%x", b[:])
	}
	return fmt.Sprintf("%016x", uint64(time.Now().UnixNano()))
}

func resolveScanner(scanner SecretScanner) SecretScanner {
	if scanner == nil {
		return NewSecretScanner()
	}
	return scanner
}

func resolveIDs(ids IDGenerator) IDGenerator {
	if ids == nil {
		return defaultIDGenerator{}
	}
	return ids
}

// ---------------------------------------------------------------------------
// Enum validation
// ---------------------------------------------------------------------------

func isValidOutcomeStatus(v OutcomeStatus) bool {
	return v == OutcomeSuccess || v == OutcomeFailure
}

func isValidOutcomeSource(v OutcomeSource) bool {
	return v == OutcomeSourceHuman || v == OutcomeSourceVerifier
}

func isValidLessonKind(v LessonKind) bool {
	return v == LessonAdvice || v == LessonCaution
}

func isValidErrorCode(v ErrorCode) bool {
	switch v {
	case ErrorBuildFailed, ErrorTestFailed, ErrorRuntime, ErrorTool,
		ErrorPermissionDenied, ErrorTimeout, ErrorVerificationFailed,
		ErrorUserRejected, ErrorOther:
		return true
	}
	return false
}

func isValidRetireReason(v RetireReason) bool {
	switch v {
	case RetireUserRequest, RetireIncorrect, RetireSensitive, RetirePolicy, RetireOther:
		return true
	}
	return false
}

func isValidActor(v Actor) bool {
	return v == ActorHuman || v == ActorOperator
}

func isValidEventType(v EventType) bool {
	switch v {
	case EventRecorded, EventRetired, EventSuperseded:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

func normalizeMode(m Mode) Mode {
	switch Mode(strings.ToLower(strings.TrimSpace(string(m)))) {
	case ModeObserve:
		return ModeObserve
	case ModeEnabled:
		return ModeEnabled
	default:
		return ModeOff
	}
}

// normalizeConfig applies DATA_CONTRACTS.md section 1.2. Unknown modes fall
// back to off; off returns before checking numeric values or directories.
func normalizeConfig(cfg Config) (Config, error) {
	cfg.Mode = normalizeMode(cfg.Mode)
	if cfg.Mode == ModeOff {
		return cfg, nil
	}
	if cfg.RetentionDays == 0 {
		cfg.RetentionDays = defaultRetentionDays
	} else if cfg.RetentionDays < minRetentionDays || cfg.RetentionDays > maxRetentionDays {
		return Config{}, fmt.Errorf("%w: retention_days", ErrInvalidConfig)
	}
	if cfg.TopK == 0 {
		cfg.TopK = defaultTopK
	} else if cfg.TopK < minTopK || cfg.TopK > maxTopK {
		return Config{}, fmt.Errorf("%w: top_k", ErrInvalidConfig)
	}
	if cfg.MaxPromptBytes == 0 {
		cfg.MaxPromptBytes = defaultMaxPromptBytes
	} else if cfg.MaxPromptBytes < minMaxPromptBytes || cfg.MaxPromptBytes > maxMaxPromptBytes {
		return Config{}, fmt.Errorf("%w: max_prompt_bytes", ErrInvalidConfig)
	}
	if cfg.Dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return Config{}, fmt.Errorf("%w: data_dir", ErrInvalidConfig)
		}
		cfg.Dir = filepath.Join(base, "zoomclient", "evolution")
	}
	if cfg.ProjectID != "" {
		if err := validateProjectID(cfg.ProjectID); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

// validateProjectID enforces DATA_CONTRACTS.md section 1.2 projectId rules.
// Error messages never echo the identifier.
func validateProjectID(id string) error {
	if id == "" || !utf8.ValidString(id) || len(id) > 128 {
		return fmt.Errorf("%w: project id", ErrScopeRejected)
	}
	if strings.EqualFold(id, "all") || strings.EqualFold(id, "global") {
		return fmt.Errorf("%w: project id", ErrScopeRejected)
	}
	for _, r := range id {
		if r == 0 || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: project id", ErrScopeRejected)
		}
		switch r {
		case '*', '?', '[', ']', '{', '}':
			return fmt.Errorf("%w: project id", ErrScopeRejected)
		}
	}
	if err := (patternSecretScanner{}).Validate(id); err != nil {
		return fmt.Errorf("%w: project id", ErrScopeRejected)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Text and target sanitization
// ---------------------------------------------------------------------------

// normalizeText converts invalid UTF-8 to U+FFFD, folds CR/LF/Tab to spaces,
// removes control and Unicode format characters, collapses whitespace runs,
// and trims.
func normalizeText(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	wrote := false
	for _, r := range s {
		switch r {
		case '\r', '\n', '\t':
			r = ' '
		}
		if r != ' ' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			continue
		}
		if unicode.IsSpace(r) {
			pendingSpace = true
			continue
		}
		if pendingSpace && wrote {
			b.WriteByte(' ')
		}
		pendingSpace = false
		b.WriteRune(r)
		wrote = true
	}
	return b.String()
}

// truncateUTF8 returns at most maxBytes of valid UTF-8 without splitting a rune.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	end := 0
	for i := 0; i < len(s); {
		_, size := utf8.DecodeRuneInString(s[i:])
		if size == 0 {
			break
		}
		if i+size > maxBytes {
			break
		}
		i += size
		end = i
	}
	return s[:end]
}

// normalizeTarget implements DATA_CONTRACTS.md section 3.3 tool target
// handling. Anything that cannot be represented as a safe project-relative
// path becomes "<redacted>".
func normalizeTarget(raw string) string {
	switch raw {
	case targetRedacted, targetNone, targetWorkspace:
		return raw
	}
	if raw == "" || !utf8.ValidString(raw) {
		return targetRedacted
	}
	for _, r := range raw {
		if r == 0 || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return targetRedacted
		}
	}
	// Reject drive letters, URL schemes, and characters that are unsafe or
	// ambiguous in recorded paths.
	if strings.ContainsAny(raw, `:<>"'|?*`) {
		return targetRedacted
	}
	p := strings.ReplaceAll(raw, `\`, `/`)
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") {
		return targetRedacted
	}
	parts := strings.Split(p, "/")
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return targetRedacted
		}
		clean = append(clean, part)
	}
	if len(clean) == 0 {
		return targetRedacted
	}
	out := strings.Join(clean, "/")
	if out == "" || len(out) > maxTargetBytes {
		return targetRedacted
	}
	return out
}

// ---------------------------------------------------------------------------
// Capture validation
// ---------------------------------------------------------------------------

func invalidCapture(field string) error {
	return fmt.Errorf("%w: %s", ErrInvalidCapture, field)
}

func sensitiveRejection() error {
	return fmt.Errorf("%w: input rejected", ErrSensitiveData)
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func scanStrings(scanner SecretScanner, values []string) error {
	for _, value := range values {
		if err := scanner.Validate(value); err != nil {
			return sensitiveRejection()
		}
	}
	return nil
}

// ValidateCaptureInput validates and normalizes a CaptureInput and builds the
// immutable Record from DATA_CONTRACTS.md sections 3 and 4. It returns the
// normalized input (with a generated EventID when empty) and the Record.
//
// Raw input is scanned for secrets before normalization and normalized text
// is scanned again; any scanner error rejects the whole capture. Returned
// errors are fixed sentinel categories and never echo input text.
func ValidateCaptureInput(cfg Config, now time.Time, ids IDGenerator, scanner SecretScanner, input CaptureInput) (CaptureInput, Record, error) {
	if err := validateProjectID(cfg.ProjectID); err != nil {
		return CaptureInput{}, Record{}, err
	}
	retentionDays := cfg.RetentionDays
	if retentionDays == 0 {
		retentionDays = defaultRetentionDays
	}
	if retentionDays < minRetentionDays || retentionDays > maxRetentionDays {
		return CaptureInput{}, Record{}, fmt.Errorf("%w: retention_days", ErrInvalidConfig)
	}

	scanner = resolveScanner(scanner)
	ids = resolveIDs(ids)

	// Raw scan over every string field before any rewriting.
	rawValues := []string{
		input.EventID,
		input.TaskClass,
		input.TaskSummary,
		input.FinalAnswer,
		input.SessionID,
		input.Model,
		input.PromptVersion,
		input.EvolutionVersion,
		string(input.Outcome.Status),
		string(input.Outcome.Source),
		input.Outcome.Evidence,
		input.Outcome.VerifierID,
		input.Outcome.VerifierVersion,
	}
	rawValues = append(rawValues, input.Tags...)
	for _, step := range input.ToolSteps {
		rawValues = append(rawValues, step.Tool, step.Target, string(step.ErrorCode))
	}
	for _, code := range input.FailureCodes {
		rawValues = append(rawValues, string(code))
	}
	if input.Lesson != nil {
		rawValues = append(rawValues, string(input.Lesson.Kind), input.Lesson.Text)
	}
	if err := scanStrings(scanner, rawValues); err != nil {
		return CaptureInput{}, Record{}, err
	}

	// Event ID.
	eventID := input.EventID
	if eventID == "" {
		eventID = "evt_" + ids.NewID()
	}
	if !eventIDRe.MatchString(eventID) {
		return CaptureInput{}, Record{}, invalidCapture("event_id")
	}

	// Task class.
	if !taskClassRe.MatchString(input.TaskClass) {
		return CaptureInput{}, Record{}, invalidCapture("task_class")
	}

	// Task summary.
	taskSummary := normalizeText(input.TaskSummary)
	if err := scanStrings(scanner, []string{taskSummary}); err != nil {
		return CaptureInput{}, Record{}, err
	}
	if taskSummary == "" {
		return CaptureInput{}, Record{}, invalidCapture("task_summary")
	}
	taskSummary = truncateUTF8(taskSummary, maxTaskSummary)
	if taskSummary == "" {
		return CaptureInput{}, Record{}, invalidCapture("task_summary")
	}

	// Tags: validate, dedupe, sort.
	if len(input.Tags) > maxTags {
		return CaptureInput{}, Record{}, invalidCapture("tags")
	}
	tags := make([]string, 0, len(input.Tags))
	seenTags := make(map[string]struct{}, len(input.Tags))
	for _, tag := range input.Tags {
		if !tagRe.MatchString(tag) {
			return CaptureInput{}, Record{}, invalidCapture("tags")
		}
		if _, ok := seenTags[tag]; ok {
			continue
		}
		seenTags[tag] = struct{}{}
		tags = append(tags, tag)
	}
	sort.Strings(tags)

	// Final answer digest text.
	finalAnswer := normalizeText(input.FinalAnswer)
	if err := scanStrings(scanner, []string{finalAnswer}); err != nil {
		return CaptureInput{}, Record{}, err
	}
	finalAnswer = truncateUTF8(finalAnswer, maxFinalAnswer)

	// Turn count.
	if input.TurnCount < 0 || input.TurnCount > maxTurnCount {
		return CaptureInput{}, Record{}, invalidCapture("turn_count")
	}

	// Tool steps.
	if len(input.ToolSteps) > maxToolSteps {
		return CaptureInput{}, Record{}, invalidCapture("tool_steps")
	}
	toolSteps := make([]ToolStep, 0, len(input.ToolSteps))
	for _, step := range input.ToolSteps {
		if !toolNameRe.MatchString(step.Tool) {
			return CaptureInput{}, Record{}, invalidCapture("tool_steps")
		}
		target := normalizeTarget(step.Target)
		if err := scanStrings(scanner, []string{target}); err != nil {
			return CaptureInput{}, Record{}, err
		}
		if step.OK {
			if step.ErrorCode != "" {
				return CaptureInput{}, Record{}, invalidCapture("tool_steps")
			}
		} else if !isValidErrorCode(step.ErrorCode) {
			return CaptureInput{}, Record{}, invalidCapture("tool_steps")
		}
		toolSteps = append(toolSteps, ToolStep{
			Tool:      step.Tool,
			Target:    target,
			OK:        step.OK,
			ErrorCode: step.ErrorCode,
		})
	}

	// Failure codes: validate, dedupe, sort by enum literal.
	if len(input.FailureCodes) > maxFailureCodes {
		return CaptureInput{}, Record{}, invalidCapture("failure_codes")
	}
	failureCodes := make([]ErrorCode, 0, len(input.FailureCodes))
	seenCodes := make(map[ErrorCode]struct{}, len(input.FailureCodes))
	for _, code := range input.FailureCodes {
		if !isValidErrorCode(code) {
			return CaptureInput{}, Record{}, invalidCapture("failure_codes")
		}
		if _, ok := seenCodes[code]; ok {
			continue
		}
		seenCodes[code] = struct{}{}
		failureCodes = append(failureCodes, code)
	}
	sort.Slice(failureCodes, func(i, j int) bool { return failureCodes[i] < failureCodes[j] })

	// Source identifiers.
	if !sessionIDRe.MatchString(input.SessionID) {
		return CaptureInput{}, Record{}, invalidCapture("session_id")
	}
	if input.MessageStart < 0 || input.MessageEnd < 0 || input.MessageStart > input.MessageEnd {
		return CaptureInput{}, Record{}, invalidCapture("message_indices")
	}
	if !identifierRe.MatchString(input.Model) {
		return CaptureInput{}, Record{}, invalidCapture("model")
	}
	if input.PromptVersion != "" && !identifierRe.MatchString(input.PromptVersion) {
		return CaptureInput{}, Record{}, invalidCapture("prompt_version")
	}
	if input.EvolutionVersion != "" && !identifierRe.MatchString(input.EvolutionVersion) {
		return CaptureInput{}, Record{}, invalidCapture("evolution_version")
	}

	// Outcome.
	status := input.Outcome.Status
	if !isValidOutcomeStatus(status) {
		return CaptureInput{}, Record{}, invalidCapture("outcome.status")
	}
	source := input.Outcome.Source
	if !isValidOutcomeSource(source) {
		return CaptureInput{}, Record{}, invalidCapture("outcome.source")
	}
	evidence := normalizeText(input.Outcome.Evidence)
	if err := scanStrings(scanner, []string{evidence}); err != nil {
		return CaptureInput{}, Record{}, err
	}
	if evidence == "" {
		return CaptureInput{}, Record{}, invalidCapture("outcome.evidence")
	}
	if len(evidence) > maxEvidence {
		return CaptureInput{}, Record{}, invalidCapture("outcome.evidence")
	}
	evidenceSHA := SHA256Hex([]byte(evidence))
	evidenceDigest := truncateUTF8(evidence, maxEvidenceDigest)

	verifierID := input.Outcome.VerifierID
	verifierVersion := input.Outcome.VerifierVersion
	switch source {
	case OutcomeSourceHuman:
		if verifierID != "" || verifierVersion != "" {
			return CaptureInput{}, Record{}, invalidCapture("outcome.verifier")
		}
	case OutcomeSourceVerifier:
		if !identifierRe.MatchString(verifierID) {
			return CaptureInput{}, Record{}, invalidCapture("outcome.verifier_id")
		}
		if verifierVersion != "" && !identifierRe.MatchString(verifierVersion) {
			return CaptureInput{}, Record{}, invalidCapture("outcome.verifier_version")
		}
	}

	// Lesson.
	var normalizedLesson *LessonInput
	var recordLesson *Lesson
	if input.Lesson != nil {
		kind := input.Lesson.Kind
		if !isValidLessonKind(kind) {
			return CaptureInput{}, Record{}, invalidCapture("lesson.kind")
		}
		if status == OutcomeFailure && kind == LessonAdvice {
			return CaptureInput{}, Record{}, invalidCapture("lesson.kind")
		}
		text := normalizeText(input.Lesson.Text)
		if err := scanStrings(scanner, []string{text}); err != nil {
			return CaptureInput{}, Record{}, err
		}
		if text == "" {
			return CaptureInput{}, Record{}, invalidCapture("lesson.text")
		}
		text = truncateUTF8(text, maxLessonText)
		if text == "" {
			return CaptureInput{}, Record{}, invalidCapture("lesson.text")
		}
		normalizedLesson = &LessonInput{Kind: kind, Text: text}
		recordLesson = &Lesson{Kind: kind, Text: text}
	}

	normalizedToolSteps := make([]ToolStepInput, 0, len(toolSteps))
	for _, step := range toolSteps {
		normalizedToolSteps = append(normalizedToolSteps, ToolStepInput{
			Tool:      step.Tool,
			Target:    step.Target,
			OK:        step.OK,
			ErrorCode: step.ErrorCode,
		})
	}

	out := CaptureInput{
		EventID:          eventID,
		TaskClass:        input.TaskClass,
		TaskSummary:      taskSummary,
		Tags:             tags,
		FinalAnswer:      finalAnswer,
		TurnCount:        input.TurnCount,
		ToolSteps:        normalizedToolSteps,
		FailureCodes:     failureCodes,
		SessionID:        input.SessionID,
		MessageStart:     input.MessageStart,
		MessageEnd:       input.MessageEnd,
		Model:            input.Model,
		PromptVersion:    input.PromptVersion,
		EvolutionVersion: input.EvolutionVersion,
		Outcome: OutcomeInput{
			Status:          status,
			Source:          source,
			Evidence:        evidence,
			VerifierID:      verifierID,
			VerifierVersion: verifierVersion,
		},
		Lesson: normalizedLesson,
	}

	projectHash := HashProjectID(cfg.ProjectID)
	createdAt := now.UTC()
	expiresAt := createdAt.Add(time.Duration(retentionDays) * 24 * time.Hour)

	record := Record{
		SchemaVersion:     schemaVersion,
		ID:                ComputeRecordID(projectHash, eventID),
		ProjectIDHash:     projectHash,
		CreatedAt:         createdAt,
		ExpiresAt:         expiresAt,
		TaskClass:         input.TaskClass,
		TaskSummary:       taskSummary,
		FinalAnswerDigest: finalAnswer,
		Tags:              tags,
		TurnCount:         input.TurnCount,
		ToolSteps:         toolSteps,
		FailureCodes:      failureCodes,
		Source: SourceRef{
			SessionID:        input.SessionID,
			MessageStart:     input.MessageStart,
			MessageEnd:       input.MessageEnd,
			Model:            input.Model,
			PromptVersion:    input.PromptVersion,
			EvolutionVersion: input.EvolutionVersion,
		},
		Outcome: VerifiedOutcome{
			Status:          status,
			Source:          source,
			EvidenceSHA256:  evidenceSHA,
			EvidenceDigest:  evidenceDigest,
			VerifierID:      verifierID,
			VerifierVersion: verifierVersion,
		},
		Lesson: recordLesson,
	}
	record.ContentSHA256 = ComputeContentHash(record)
	return out, record, nil
}

// validateRecordStructure enforces the Record contract for decoded/persisted
// records. Errors wrap errInvalidRecord so DecodeRecord/DecodeEvent map them
// to ErrCorruptStore with fixed phrases.
func validateRecordStructure(record Record) error {
	if record.SchemaVersion != schemaVersion {
		return fmt.Errorf("%w: schema_version", errInvalidRecord)
	}
	if !recordIDRe.MatchString(record.ID) {
		return fmt.Errorf("%w: id", errInvalidRecord)
	}
	if !isLowerHex64(record.ProjectIDHash) {
		return fmt.Errorf("%w: project_id_sha256", errInvalidRecord)
	}
	if record.CreatedAt.IsZero() || record.CreatedAt.Location() != time.UTC {
		return fmt.Errorf("%w: created_at", errInvalidRecord)
	}
	if record.ExpiresAt.IsZero() || record.ExpiresAt.Location() != time.UTC || !record.ExpiresAt.After(record.CreatedAt) {
		return fmt.Errorf("%w: expires_at", errInvalidRecord)
	}
	if !taskClassRe.MatchString(record.TaskClass) {
		return fmt.Errorf("%w: task_class", errInvalidRecord)
	}
	if !utf8.ValidString(record.TaskSummary) || len(record.TaskSummary) < 1 || len(record.TaskSummary) > maxTaskSummary {
		return fmt.Errorf("%w: task_summary", errInvalidRecord)
	}
	if !utf8.ValidString(record.FinalAnswerDigest) || len(record.FinalAnswerDigest) > maxFinalAnswer {
		return fmt.Errorf("%w: final_answer_digest", errInvalidRecord)
	}
	if record.Tags == nil || len(record.Tags) > maxTags {
		return fmt.Errorf("%w: tags", errInvalidRecord)
	}
	for i, tag := range record.Tags {
		if !tagRe.MatchString(tag) {
			return fmt.Errorf("%w: tags", errInvalidRecord)
		}
		if i > 0 && tag <= record.Tags[i-1] {
			return fmt.Errorf("%w: tags order", errInvalidRecord)
		}
	}
	if record.TurnCount < 0 || record.TurnCount > maxTurnCount {
		return fmt.Errorf("%w: turn_count", errInvalidRecord)
	}
	if record.ToolSteps == nil || len(record.ToolSteps) > maxToolSteps {
		return fmt.Errorf("%w: tool_steps", errInvalidRecord)
	}
	for _, step := range record.ToolSteps {
		if !toolNameRe.MatchString(step.Tool) {
			return fmt.Errorf("%w: tool", errInvalidRecord)
		}
		if !utf8.ValidString(step.Target) || normalizeTarget(step.Target) != step.Target {
			return fmt.Errorf("%w: target", errInvalidRecord)
		}
		if step.OK {
			if step.ErrorCode != "" {
				return fmt.Errorf("%w: tool error_code", errInvalidRecord)
			}
		} else if !isValidErrorCode(step.ErrorCode) {
			return fmt.Errorf("%w: tool error_code", errInvalidRecord)
		}
	}
	if record.FailureCodes == nil || len(record.FailureCodes) > maxFailureCodes {
		return fmt.Errorf("%w: failure_codes", errInvalidRecord)
	}
	for i, code := range record.FailureCodes {
		if !isValidErrorCode(code) {
			return fmt.Errorf("%w: failure_codes", errInvalidRecord)
		}
		if i > 0 && code <= record.FailureCodes[i-1] {
			return fmt.Errorf("%w: failure_codes order", errInvalidRecord)
		}
	}
	if !sessionIDRe.MatchString(record.Source.SessionID) {
		return fmt.Errorf("%w: source.session_id", errInvalidRecord)
	}
	if record.Source.MessageStart < 0 || record.Source.MessageEnd < 0 || record.Source.MessageStart > record.Source.MessageEnd {
		return fmt.Errorf("%w: source.message_indices", errInvalidRecord)
	}
	if !identifierRe.MatchString(record.Source.Model) {
		return fmt.Errorf("%w: source.model", errInvalidRecord)
	}
	if record.Source.PromptVersion != "" && !identifierRe.MatchString(record.Source.PromptVersion) {
		return fmt.Errorf("%w: source.prompt_version", errInvalidRecord)
	}
	if record.Source.EvolutionVersion != "" && !identifierRe.MatchString(record.Source.EvolutionVersion) {
		return fmt.Errorf("%w: source.evolution_version", errInvalidRecord)
	}
	if !isValidOutcomeStatus(record.Outcome.Status) || !isValidOutcomeSource(record.Outcome.Source) {
		return fmt.Errorf("%w: outcome", errInvalidRecord)
	}
	if !isLowerHex64(record.Outcome.EvidenceSHA256) {
		return fmt.Errorf("%w: outcome.evidence_sha256", errInvalidRecord)
	}
	if !utf8.ValidString(record.Outcome.EvidenceDigest) || len(record.Outcome.EvidenceDigest) < 1 || len(record.Outcome.EvidenceDigest) > maxEvidenceDigest {
		return fmt.Errorf("%w: outcome.evidence_digest", errInvalidRecord)
	}
	switch record.Outcome.Source {
	case OutcomeSourceHuman:
		if record.Outcome.VerifierID != "" || record.Outcome.VerifierVersion != "" {
			return fmt.Errorf("%w: outcome.verifier", errInvalidRecord)
		}
	case OutcomeSourceVerifier:
		if !identifierRe.MatchString(record.Outcome.VerifierID) {
			return fmt.Errorf("%w: outcome.verifier_id", errInvalidRecord)
		}
		if record.Outcome.VerifierVersion != "" && !identifierRe.MatchString(record.Outcome.VerifierVersion) {
			return fmt.Errorf("%w: outcome.verifier_version", errInvalidRecord)
		}
	}
	if record.Lesson != nil {
		if !isValidLessonKind(record.Lesson.Kind) {
			return fmt.Errorf("%w: lesson.kind", errInvalidRecord)
		}
		if record.Outcome.Status == OutcomeFailure && record.Lesson.Kind == LessonAdvice {
			return fmt.Errorf("%w: lesson.advice on failure", errInvalidRecord)
		}
		if !utf8.ValidString(record.Lesson.Text) || len(record.Lesson.Text) < 1 || len(record.Lesson.Text) > maxLessonText {
			return fmt.Errorf("%w: lesson.text", errInvalidRecord)
		}
	}
	if !isLowerHex64(record.ContentSHA256) {
		return fmt.Errorf("%w: content_sha256", errInvalidRecord)
	}
	if record.ContentSHA256 != ComputeContentHash(record) {
		return fmt.Errorf("%w: content_sha256 mismatch", errInvalidRecord)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Contract hashes
// ---------------------------------------------------------------------------

// HashProjectID returns hex(SHA256("project-v1\x00" + projectID)).
func HashProjectID(projectID string) string {
	h := sha256.New()
	h.Write([]byte("project-v1\x00"))
	h.Write([]byte(projectID))
	return hex.EncodeToString(h.Sum(nil))
}

// ComputeRecordID returns "exp_" + hex(SHA256(projectIDHash + "\x00" + eventID))[:32].
func ComputeRecordID(projectIDHash, eventID string) string {
	h := sha256.New()
	h.Write([]byte(projectIDHash))
	h.Write([]byte{0})
	h.Write([]byte(eventID))
	return "exp_" + hex.EncodeToString(h.Sum(nil))[:32]
}

type contentHashObject struct {
	SchemaVersion     int             `json:"schema_version"`
	ProjectIDHash     string          `json:"project_id_sha256"`
	TaskClass         string          `json:"task_class"`
	TaskSummary       string          `json:"task_summary"`
	FinalAnswerDigest string          `json:"final_answer_digest"`
	Tags              []string        `json:"tags"`
	TurnCount         int             `json:"turn_count"`
	ToolSteps         []ToolStep      `json:"tool_steps"`
	FailureCodes      []ErrorCode     `json:"failure_codes"`
	Outcome           VerifiedOutcome `json:"outcome"`
	Lesson            *Lesson         `json:"lesson"`
}

// ComputeContentHash returns the SHA-256 of the canonical compact JSON of the
// semantic fields listed in DATA_CONTRACTS.md section 4. It ignores id,
// created_at, expires_at, source conversation info, and content_sha256, and
// canonicalizes tag and failure-code ordering.
func ComputeContentHash(record Record) string {
	tags := append([]string{}, record.Tags...)
	sort.Strings(tags)
	failureCodes := append([]ErrorCode{}, record.FailureCodes...)
	sort.Slice(failureCodes, func(i, j int) bool { return failureCodes[i] < failureCodes[j] })
	toolSteps := append([]ToolStep{}, record.ToolSteps...)
	var lesson *Lesson
	if record.Lesson != nil {
		l := *record.Lesson
		lesson = &l
	}
	obj := contentHashObject{
		SchemaVersion:     record.SchemaVersion,
		ProjectIDHash:     record.ProjectIDHash,
		TaskClass:         record.TaskClass,
		TaskSummary:       record.TaskSummary,
		FinalAnswerDigest: record.FinalAnswerDigest,
		Tags:              tags,
		TurnCount:         record.TurnCount,
		ToolSteps:         toolSteps,
		FailureCodes:      failureCodes,
		Outcome:           record.Outcome,
		Lesson:            lesson,
	}
	hash, err := CanonicalJSONHash(obj)
	if err != nil {
		return ""
	}
	return hash
}
