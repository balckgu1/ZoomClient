package evolution

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	candidateSchemaVersion = 1
	maxCandidateJSONBytes  = 32768
	maxJSONDepth           = 64
	maxEvidenceIDs         = 20
	maxCandidateTextBytes  = 1024
	maxIdentifierBytes     = 128
)

var (
	evidenceIDRe    = regexp.MustCompile(`^exp_[0-9a-f]{32}$`)
	parentVersionRe = regexp.MustCompile(`^(?:base|ver_[0-9a-f]{64})$`)
	identifierRe    = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]{1,128}$`)
)

type candidateContent struct {
	SchemaVersion         int                  `json:"schema_version"`
	ProjectIDHash         string               `json:"project_id_sha256"`
	ParentVersionID       string               `json:"parent_version_id"`
	ProposerModel         string               `json:"proposer_model"`
	ProposerPromptVersion string               `json:"proposer_prompt_version"`
	ProposalRequestSHA256 string               `json:"proposal_request_sha256"`
	EvidenceIDs           []string             `json:"evidence_ids"`
	Diagnosis             string               `json:"diagnosis"`
	ExpectedEffect        string               `json:"expected_effect"`
	Artifacts             []Artifact           `json:"artifacts"`
	CandidateFingerprint  CandidateFingerprint `json:"candidate_fingerprint"`
}

// FinalizeCandidate treats its input as a raw proposal, normalizes all
// canonical fields, derives artifact hashes plus ContentSHA256/ID, and returns
// an independent candidate value without mutating the input.
func FinalizeCandidate(raw Candidate) (Candidate, error) {
	normalized, err := normalizeCandidateBase(raw)
	if err != nil {
		return Candidate{}, err
	}
	normalized.Artifacts, err = normalizeArtifacts(raw.Artifacts)
	if err != nil {
		return Candidate{}, err
	}
	normalized.ID = ""
	normalized.ContentSHA256 = ""

	contentHash, err := candidateContentSHA(normalized)
	if err != nil {
		return Candidate{}, err
	}
	normalized.ContentSHA256 = contentHash
	normalized.ID = "cand_" + contentHash
	return normalized, nil
}

// ValidateCandidate validates an already-finalized candidate. It never
// normalizes or mutates the supplied value.
func ValidateCandidate(candidate Candidate) error {
	normalized, err := normalizeCandidateBase(candidate)
	if err != nil {
		return err
	}
	if candidate.CreatedAt.Location() != time.UTC ||
		candidate.CreatedAt.Round(0) != candidate.CreatedAt ||
		!candidate.CreatedAt.Equal(normalized.CreatedAt) {
		return invalidCandidate("created at not canonical utc")
	}
	if !equalStrings(candidate.EvidenceIDs, normalized.EvidenceIDs) {
		return invalidCandidate("evidence ids not canonical")
	}
	if candidate.Diagnosis != normalized.Diagnosis ||
		candidate.ExpectedEffect != normalized.ExpectedEffect {
		return invalidCandidate("candidate text not canonical")
	}
	if err = validateFinalizedArtifacts(candidate.Artifacts); err != nil {
		return err
	}
	normalized.Artifacts = append([]Artifact(nil), candidate.Artifacts...)

	expectedHash, err := candidateContentSHA(normalized)
	if err != nil {
		return err
	}
	if !isLowerHexSHA256(candidate.ContentSHA256) ||
		candidate.ContentSHA256 != expectedHash {
		return invalidCandidate("content hash")
	}
	if candidate.ID != "cand_"+expectedHash {
		return invalidCandidate("candidate id")
	}
	return nil
}

// DecodeCandidate strictly decodes raw proposal JSON, ignores every
// model-supplied derived field, and returns a locally finalized candidate.
func DecodeCandidate(data []byte) (Candidate, error) {
	candidate, presence, err := decodeCandidateJSON(data)
	if err != nil {
		return Candidate{}, err
	}
	if err := requireCandidateFields(presence, candidate); err != nil {
		return Candidate{}, err
	}
	candidate.ID = ""
	candidate.ContentSHA256 = ""
	for i := range candidate.Artifacts {
		candidate.Artifacts[i].SHA256 = ""
		candidate.Artifacts[i].Size = 0
	}
	return FinalizeCandidate(candidate)
}

func decodeCandidateJSON(data []byte) (Candidate, strictJSONPresence, error) {
	if len(data) > maxCandidateJSONBytes {
		return Candidate{}, nil, invalidCandidate("candidate json size")
	}
	var candidate Candidate
	presence, err := decodeStrictJSON(data, &candidate, maxCandidateJSONBytes)
	if err != nil {
		return Candidate{}, nil, invalidCandidate("candidate json")
	}
	return candidate, presence, nil
}

// DecodeFinalizedCandidate strictly decodes a stored, already-finalized
// candidate. All derived fields must be present and exact; the object is
// validated without normalization or repair.
func DecodeFinalizedCandidate(data []byte) (Candidate, error) {
	candidate, presence, err := decodeCandidateJSON(data)
	if err != nil {
		return Candidate{}, err
	}
	if err := requireCandidateFields(presence, candidate); err != nil {
		return Candidate{}, err
	}
	if err := requireFinalizedDerivedFields(presence, candidate); err != nil {
		return Candidate{}, err
	}
	if err := ValidateCandidate(candidate); err != nil {
		return Candidate{}, err
	}
	return candidate, nil
}

func requireFinalizedDerivedFields(presence strictJSONPresence, candidate Candidate) error {
	if err := requirePresence(presence, jsonFieldPath("id"), jsonFieldPath("content_sha256")); err != nil {
		return err
	}
	artifactsPath := jsonFieldPath("artifacts")
	for i := range candidate.Artifacts {
		artifactPath := appendJSONPathIndex(artifactsPath, i)
		if err := requirePresence(
			presence,
			appendJSONPathField(artifactPath, "sha256"),
			appendJSONPathField(artifactPath, "size"),
		); err != nil {
			return err
		}
	}
	return nil
}

func normalizeCreatedAt(value time.Time) (time.Time, error) {
	if value.IsZero() {
		return time.Time{}, invalidCandidate("created at")
	}
	if value.Year() < 0 || value.Year() > 9999 {
		return time.Time{}, invalidCandidate("created at range")
	}
	normalized := value.Round(0).UTC()
	if normalized.Year() < 0 || normalized.Year() > 9999 {
		return time.Time{}, invalidCandidate("created at range")
	}
	if _, err := normalized.MarshalJSON(); err != nil {
		return time.Time{}, invalidCandidate("created at range")
	}
	return normalized, nil
}

func normalizeCandidateBase(raw Candidate) (Candidate, error) {
	if raw.SchemaVersion != candidateSchemaVersion {
		return Candidate{}, invalidCandidate("schema version")
	}
	if !isLowerHexSHA256(raw.ProjectIDHash) {
		return Candidate{}, invalidCandidate("project id hash")
	}
	createdAt, err := normalizeCreatedAt(raw.CreatedAt)
	if err != nil {
		return Candidate{}, err
	}
	if !parentVersionRe.MatchString(raw.ParentVersionID) {
		return Candidate{}, invalidCandidate("parent version")
	}
	if !identifierRe.MatchString(raw.ProposerModel) || len(raw.ProposerModel) > maxIdentifierBytes {
		return Candidate{}, invalidCandidate("proposer model")
	}
	if raw.ProposerPromptVersion != "" &&
		(!identifierRe.MatchString(raw.ProposerPromptVersion) || len(raw.ProposerPromptVersion) > maxIdentifierBytes) {
		return Candidate{}, invalidCandidate("proposer prompt version")
	}
	if !isLowerHexSHA256(raw.ProposalRequestSHA256) {
		return Candidate{}, invalidCandidate("proposal request hash")
	}
	if err := raw.CandidateFingerprint.Validate(); err != nil {
		return Candidate{}, err
	}
	evidenceIDs, err := normalizeEvidenceIDs(raw.EvidenceIDs)
	if err != nil {
		return Candidate{}, err
	}
	diagnosis, err := normalizeCandidateText(raw.Diagnosis)
	if err != nil {
		return Candidate{}, err
	}
	expectedEffect, err := normalizeCandidateText(raw.ExpectedEffect)
	if err != nil {
		return Candidate{}, err
	}

	return Candidate{
		SchemaVersion:         candidateSchemaVersion,
		ID:                    raw.ID,
		ProjectIDHash:         raw.ProjectIDHash,
		CreatedAt:             createdAt,
		ParentVersionID:       raw.ParentVersionID,
		ProposerModel:         raw.ProposerModel,
		ProposerPromptVersion: raw.ProposerPromptVersion,
		ProposalRequestSHA256: raw.ProposalRequestSHA256,
		EvidenceIDs:           evidenceIDs,
		Diagnosis:             diagnosis,
		ExpectedEffect:        expectedEffect,
		CandidateFingerprint:  raw.CandidateFingerprint,
		ContentSHA256:         raw.ContentSHA256,
	}, nil
}

func normalizeEvidenceIDs(ids []string) ([]string, error) {
	if len(ids) < 1 || len(ids) > maxEvidenceIDs {
		return nil, invalidCandidate("evidence id count")
	}
	seen := make(map[string]struct{}, len(ids))
	normalized := make([]string, 0, len(ids))
	for _, id := range ids {
		if !evidenceIDRe.MatchString(id) {
			return nil, invalidCandidate("evidence id")
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
	}
	return normalized, nil
}

func normalizeCandidateText(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", invalidCandidate("candidate text utf-8")
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return "", invalidCandidate("candidate text control character")
		}
	}
	if containsSecret(value) {
		return "", sensitiveCandidateError()
	}
	if containsForbiddenBoundary(value) {
		return "", invalidCandidate("candidate text boundary")
	}
	for _, r := range value {
		if unicode.Is(unicode.Cf, r) {
			return "", invalidCandidate("candidate text control character")
		}
	}
	normalized := strings.Join(strings.Fields(value), " ")
	if len(normalized) < 1 || len(normalized) > maxCandidateTextBytes {
		return "", invalidCandidate("candidate text size")
	}
	if containsSecret(normalized) {
		return "", sensitiveCandidateError()
	}
	if containsForbiddenBoundary(normalized) {
		return "", invalidCandidate("candidate text boundary")
	}
	return normalized, nil
}

func candidateContentSHA(candidate Candidate) (string, error) {
	content := candidateContent{
		SchemaVersion:         candidate.SchemaVersion,
		ProjectIDHash:         candidate.ProjectIDHash,
		ParentVersionID:       candidate.ParentVersionID,
		ProposerModel:         candidate.ProposerModel,
		ProposerPromptVersion: candidate.ProposerPromptVersion,
		ProposalRequestSHA256: candidate.ProposalRequestSHA256,
		EvidenceIDs:           candidate.EvidenceIDs,
		Diagnosis:             candidate.Diagnosis,
		ExpectedEffect:        candidate.ExpectedEffect,
		Artifacts:             candidate.Artifacts,
		CandidateFingerprint:  candidate.CandidateFingerprint,
	}
	encoded, err := json.Marshal(content)
	if err != nil {
		return "", invalidCandidate("candidate canonical encoding")
	}
	return sha256Hex(encoded), nil
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// compareCandidateObjects is reused by the immutable store. Because
// ContentSHA256 excludes CreatedAt, the full object must still match for an
// existing ID to be treated as an idempotent retry.
func compareCandidateObjects(existing, incoming Candidate) error {
	if existing.ID != incoming.ID ||
		existing.ContentSHA256 != incoming.ContentSHA256 ||
		!reflect.DeepEqual(existing, incoming) {
		return ErrIDConflict
	}
	return nil
}

func requireCandidateFields(presence strictJSONPresence, candidate Candidate) error {
	required := []jsonPath{
		jsonFieldPath("schema_version"),
		jsonFieldPath("project_id_sha256"),
		jsonFieldPath("created_at"),
		jsonFieldPath("parent_version_id"),
		jsonFieldPath("proposer_model"),
		jsonFieldPath("proposer_prompt_version"),
		jsonFieldPath("proposal_request_sha256"),
		jsonFieldPath("evidence_ids"),
		jsonFieldPath("diagnosis"),
		jsonFieldPath("expected_effect"),
		jsonFieldPath("artifacts"),
		jsonFieldPath("candidate_fingerprint"),
		jsonFieldPath("candidate_fingerprint", "base"),
		jsonFieldPath("candidate_fingerprint", "base", "base_prompt_sha256"),
		jsonFieldPath("candidate_fingerprint", "base", "base_skills_sha256"),
		jsonFieldPath("candidate_fingerprint", "base", "tool_schema_sha256"),
		jsonFieldPath("candidate_fingerprint", "base", "permission_policy_sha256"),
		jsonFieldPath("candidate_fingerprint", "base", "model_identity_sha256"),
		jsonFieldPath("candidate_fingerprint", "base", "runtime_schema_sha256"),
		jsonFieldPath("candidate_fingerprint", "dev_dataset_sha256"),
	}
	if err := requirePresence(presence, required...); err != nil {
		return err
	}
	artifactsPath := jsonFieldPath("artifacts")
	for i := range candidate.Artifacts {
		artifactPath := appendJSONPathIndex(artifactsPath, i)
		if err := requirePresence(
			presence,
			appendJSONPathField(artifactPath, "kind"),
			appendJSONPathField(artifactPath, "name"),
			appendJSONPathField(artifactPath, "content"),
		); err != nil {
			return err
		}
	}
	return nil
}

func requirePresence(presence strictJSONPresence, fields ...jsonPath) error {
	for _, field := range fields {
		if _, ok := presence[field]; !ok {
			return invalidCandidate("missing required field")
		}
	}
	return nil
}

// decodeStrictJSON is the reusable package-internal decoder for future L2
// object formats. It enforces a byte limit, top-level object, valid UTF-8,
// duplicate-free keys at every depth, exact field names, schema-compatible
// token kinds, pointer-only nulls, bounded nesting, one complete JSON value,
// and no trailing data.
func decodeStrictJSON(data []byte, dst any, maxBytes int) (strictJSONPresence, error) {
	root := reflect.TypeOf(dst)
	if root == nil {
		return nil, fmt.Errorf("%w: nil decode target", errStrictJSON)
	}
	scan, err := scanStrictJSON(data, maxBytes, maxJSONDepth)
	if err != nil {
		return nil, err
	}
	if err := validateExactJSONKeys(scan.presence, dst); err != nil {
		return nil, err
	}
	if err := validateJSONValueKinds(scan, root); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return nil, fmt.Errorf("%w: decode failed", errStrictJSON)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing data", errStrictJSON)
	}
	return scan.presence, nil
}

type jsonPath string

type jsonPathStepKind uint8

const (
	jsonPathFieldStep jsonPathStepKind = iota
	jsonPathIndexStep
)

type jsonPathStep struct {
	kind  jsonPathStepKind
	field string
	index int
}

type jsonValueKind uint8

const (
	jsonKindNull jsonValueKind = iota
	jsonKindString
	jsonKindNumber
	jsonKindBool
	jsonKindObject
	jsonKindArray
)

type strictJSONPresence map[jsonPath]struct{}

type strictJSONScan struct {
	presence strictJSONPresence
	kinds    map[jsonPath]jsonValueKind
}

var (
	jsonRawMessageType = reflect.TypeOf(json.RawMessage(nil))
	jsonNumberType     = reflect.TypeOf(json.Number(""))
	jsonTimeType       = reflect.TypeOf(time.Time{})
)

func validateJSONValueKinds(scan strictJSONScan, root reflect.Type) error {
	rootPath := jsonPath("")
	rootKind, ok := scan.kinds[rootPath]
	if !ok {
		return fmt.Errorf("%w: missing root kind", errStrictJSON)
	}
	if !jsonKindMatchesType(root, rootKind) {
		return fmt.Errorf("%w: root type mismatch", errStrictJSON)
	}

	for path, kind := range scan.kinds {
		if path == rootPath {
			continue
		}
		steps, ok := parseJSONPath(path)
		if !ok {
			return fmt.Errorf("%w: invalid value path", errStrictJSON)
		}
		targetType, ok := resolveJSONSchemaType(root, steps)
		if !ok {
			return fmt.Errorf("%w: unknown field", errStrictJSON)
		}
		if targetType != nil && targetType.Kind() != reflect.Pointer &&
			targetType.Kind() != reflect.Interface && kind == jsonKindNull {
			return fmt.Errorf("%w: null for non-pointer field", errStrictJSON)
		}
		if !jsonKindMatchesType(targetType, kind) {
			return fmt.Errorf("%w: json kind mismatch", errStrictJSON)
		}
	}
	return nil
}

func jsonKindMatchesType(valueType reflect.Type, kind jsonValueKind) bool {
	if valueType == nil {
		return true
	}
	if kind == jsonKindNull {
		return valueType.Kind() == reflect.Pointer || valueType.Kind() == reflect.Interface
	}
	valueType = indirectJSONType(valueType)
	if valueType == jsonRawMessageType || valueType.Kind() == reflect.Interface {
		return true
	}
	if valueType == jsonNumberType {
		return kind == jsonKindNumber
	}
	if valueType == jsonTimeType {
		return kind == jsonKindString
	}
	switch valueType.Kind() {
	case reflect.Struct, reflect.Map:
		return kind == jsonKindObject
	case reflect.Slice, reflect.Array:
		if valueType.Elem().Kind() == reflect.Uint8 {
			return kind == jsonKindArray || kind == jsonKindString
		}
		return kind == jsonKindArray
	case reflect.String:
		return kind == jsonKindString
	case reflect.Bool:
		return kind == jsonKindBool
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		return kind == jsonKindNumber
	default:
		return false
	}
}

func validateExactJSONKeys(presence strictJSONPresence, dst any) error {
	root := reflect.TypeOf(dst)
	if root == nil {
		return fmt.Errorf("%w: nil decode target", errStrictJSON)
	}
	for path := range presence {
		steps, ok := parseJSONPath(path)
		if !ok {
			return fmt.Errorf("%w: invalid object path", errStrictJSON)
		}
		if !matchesJSONSchema(root, steps) {
			return fmt.Errorf("%w: unknown field", errStrictJSON)
		}
	}
	return nil
}

func appendJSONPathField(path jsonPath, field string) jsonPath {
	return path + jsonPath("f"+strconv.Itoa(len(field))+":"+field+";")
}

func appendJSONPathIndex(path jsonPath, index int) jsonPath {
	return path + jsonPath("i"+strconv.Itoa(index)+";")
}

func jsonFieldPath(fields ...string) jsonPath {
	var path jsonPath
	for _, field := range fields {
		path = appendJSONPathField(path, field)
	}
	return path
}

func parseJSONPath(path jsonPath) ([]jsonPathStep, bool) {
	value := string(path)
	if value == "" {
		return nil, false
	}
	steps := make([]jsonPathStep, 0, 4)
	for offset := 0; offset < len(value); {
		switch value[offset] {
		case 'f':
			colonRel := strings.IndexByte(value[offset+1:], ':')
			if colonRel < 0 {
				return nil, false
			}
			colon := offset + 1 + colonRel
			lengthText := value[offset+1 : colon]
			fieldLen, err := strconv.Atoi(lengthText)
			if lengthText == "" || err != nil || fieldLen < 0 {
				return nil, false
			}
			start := colon + 1
			if fieldLen > len(value)-start {
				return nil, false
			}
			end := start + fieldLen
			if end >= len(value) || value[end] != ';' {
				return nil, false
			}
			steps = append(steps, jsonPathStep{
				kind:  jsonPathFieldStep,
				field: value[start:end],
			})
			offset = end + 1
		case 'i':
			semicolonRel := strings.IndexByte(value[offset+1:], ';')
			if semicolonRel < 0 {
				return nil, false
			}
			semicolon := offset + 1 + semicolonRel
			indexText := value[offset+1 : semicolon]
			index, err := strconv.Atoi(indexText)
			if err != nil || index < 0 {
				return nil, false
			}
			steps = append(steps, jsonPathStep{
				kind:  jsonPathIndexStep,
				index: index,
			})
			offset = semicolon + 1
		default:
			return nil, false
		}
	}
	return steps, len(steps) > 0
}

func matchesJSONSchema(root reflect.Type, steps []jsonPathStep) bool {
	_, ok := resolveJSONSchemaType(root, steps)
	return ok
}

func resolveJSONSchemaType(root reflect.Type, steps []jsonPathStep) (reflect.Type, bool) {
	current := root
	for _, step := range steps {
		current = indirectJSONType(current)
		if current == jsonRawMessageType || current.Kind() == reflect.Interface {
			return nil, true
		}
		switch step.kind {
		case jsonPathFieldStep:
			switch current.Kind() {
			case reflect.Struct:
				next, ok := exactJSONFieldType(current, step.field, make(map[reflect.Type]bool))
				if !ok {
					return nil, false
				}
				current = next
			case reflect.Map:
				current = current.Elem()
			default:
				return nil, false
			}
		case jsonPathIndexStep:
			switch current.Kind() {
			case reflect.Slice, reflect.Array:
				current = current.Elem()
			default:
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return current, true
}

func exactJSONFieldType(structType reflect.Type, key string, seen map[reflect.Type]bool) (reflect.Type, bool) {
	structType = indirectJSONType(structType)
	if structType.Kind() != reflect.Struct || seen[structType] {
		return nil, false
	}
	seen[structType] = true

	var embedded []reflect.Type
	for i := 0; i < structType.NumField(); i++ {
		field := structType.Field(i)
		if field.PkgPath != "" {
			continue
		}
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		if comma := strings.IndexByte(tag, ','); comma >= 0 {
			tag = tag[:comma]
		}
		if tag != "" {
			if tag == key {
				return field.Type, true
			}
			continue
		}
		if field.Anonymous {
			if field.Name == key {
				return field.Type, true
			}
			embedded = append(embedded, field.Type)
			continue
		}
		if field.Name == key {
			return field.Type, true
		}
	}
	for _, embeddedType := range embedded {
		if next, ok := exactJSONFieldType(embeddedType, key, seen); ok {
			return next, true
		}
	}
	return nil, false
}

func indirectJSONType(value reflect.Type) reflect.Type {
	for value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	return value
}

func scanStrictJSON(data []byte, maxBytes, depthLimit int) (strictJSONScan, error) {
	if len(data) == 0 {
		return strictJSONScan{}, fmt.Errorf("%w: empty input", errStrictJSON)
	}
	if maxBytes > 0 && len(data) > maxBytes {
		return strictJSONScan{}, fmt.Errorf("%w: input too large", errStrictJSON)
	}
	if !utf8.Valid(data) {
		return strictJSONScan{}, fmt.Errorf("%w: invalid utf-8", errStrictJSON)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return strictJSONScan{}, fmt.Errorf("%w: top-level object required", errStrictJSON)
	}

	scan := strictJSONScan{
		presence: make(strictJSONPresence),
		kinds:    make(map[jsonPath]jsonValueKind),
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := scanJSONValue(decoder, jsonPath(""), scan, depthLimit, 0); err != nil {
		return strictJSONScan{}, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return strictJSONScan{}, fmt.Errorf("%w: trailing data", errStrictJSON)
	}
	return scan, nil
}

func scanJSONValue(decoder *json.Decoder, path jsonPath, scan strictJSONScan, depthLimit, depth int) error {
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("%w: invalid json", errStrictJSON)
	}
	delim, ok := token.(json.Delim)
	if !ok {
		kind, valid := jsonKindForToken(token)
		if !valid {
			return fmt.Errorf("%w: invalid scalar token", errStrictJSON)
		}
		scan.kinds[path] = kind
		return nil
	}
	switch delim {
	case '{':
		if depth >= depthLimit {
			return fmt.Errorf("%w: nesting too deep", errStrictJSON)
		}
		scan.kinds[path] = jsonKindObject
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return fmt.Errorf("%w: invalid object key", errStrictJSON)
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("%w: invalid object key", errStrictJSON)
			}
			if _, duplicate := seen[key]; duplicate {
				return fmt.Errorf("%w: duplicate object key", errStrictJSON)
			}
			seen[key] = struct{}{}
			keyPath := appendJSONPathField(path, key)
			scan.presence[keyPath] = struct{}{}
			if err := scanJSONValue(decoder, keyPath, scan, depthLimit, depth+1); err != nil {
				return err
			}
		}
		endToken, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("%w: unterminated object", errStrictJSON)
		}
		if endDelim, ok := endToken.(json.Delim); !ok || endDelim != '}' {
			return fmt.Errorf("%w: invalid object end", errStrictJSON)
		}
	case '[':
		if depth >= depthLimit {
			return fmt.Errorf("%w: nesting too deep", errStrictJSON)
		}
		scan.kinds[path] = jsonKindArray
		index := 0
		for decoder.More() {
			childPath := appendJSONPathIndex(path, index)
			if err := scanJSONValue(decoder, childPath, scan, depthLimit, depth+1); err != nil {
				return err
			}
			index++
		}
		endToken, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("%w: unterminated array", errStrictJSON)
		}
		if endDelim, ok := endToken.(json.Delim); !ok || endDelim != ']' {
			return fmt.Errorf("%w: invalid array end", errStrictJSON)
		}
	default:
		return fmt.Errorf("%w: unexpected delimiter", errStrictJSON)
	}
	return nil
}

func jsonKindForToken(token json.Token) (jsonValueKind, bool) {
	switch token.(type) {
	case nil:
		return jsonKindNull, true
	case string:
		return jsonKindString, true
	case json.Number, float64:
		return jsonKindNumber, true
	case bool:
		return jsonKindBool, true
	default:
		return 0, false
	}
}
