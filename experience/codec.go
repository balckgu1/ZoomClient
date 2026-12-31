package experience

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"
	"unicode/utf8"
)

// EncodeCompactJSON returns deterministic compact JSON with no trailing
// newline. Struct field order is preserved, map keys are sorted by
// encoding/json, and the result is the canonical byte form used by all hashes.
func EncodeCompactJSON(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: encoding failed", errMalformedJSON)
	}
	return b, nil
}

// SHA256Hex returns the 64-character lowercase hexadecimal SHA-256 digest.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CanonicalJSONHash hashes the compact canonical JSON encoding of v.
func CanonicalJSONHash(v any) (string, error) {
	b, err := EncodeCompactJSON(v)
	if err != nil {
		return "", err
	}
	return SHA256Hex(b), nil
}

// ---------------------------------------------------------------------------
// Strict JSON decoding
// ---------------------------------------------------------------------------

// decodeStrictJSON validates raw JSON bytes and decodes them into dst. It
// rejects invalid UTF-8, non-object top-level values, duplicate object keys at
// every depth, unknown fields, trailing tokens/data, and excessive nesting.
// It returns the set of dotted object key paths present in the input, used by
// typed decoders to enforce required structure.
func decodeStrictJSON(data []byte, dst any) (map[string]struct{}, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty input", errMalformedJSON)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: invalid utf-8", errMalformedJSON)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: top-level object required", errMalformedJSON)
	}

	presence := make(map[string]struct{})
	scanner := json.NewDecoder(bytes.NewReader(data))
	scanner.UseNumber()
	if err := scanJSONValue(scanner, "", presence, 0); err != nil {
		return nil, err
	}
	if _, err := scanner.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing data", errMalformedJSON)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return nil, fmt.Errorf("%w: decode failed", errMalformedJSON)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing data", errMalformedJSON)
	}
	return presence, nil
}

func scanJSONValue(dec *json.Decoder, path string, presence map[string]struct{}, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: invalid json", errMalformedJSON)
	}
	return scanJSONToken(dec, tok, path, presence, depth)
}

func scanJSONToken(dec *json.Decoder, tok json.Token, path string, presence map[string]struct{}, depth int) error {
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		if depth >= maxJSONDepth {
			return fmt.Errorf("%w: nesting too deep", errMalformedJSON)
		}
		seen := make(map[string]struct{})
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return fmt.Errorf("%w: invalid object key", errMalformedJSON)
			}
			key, ok := keyTok.(string)
			if !ok {
				return fmt.Errorf("%w: invalid object key", errMalformedJSON)
			}
			if _, dup := seen[key]; dup {
				return fmt.Errorf("%w: duplicate object key", errMalformedJSON)
			}
			seen[key] = struct{}{}
			keyPath := key
			if path != "" {
				keyPath = path + "." + key
			}
			presence[keyPath] = struct{}{}
			if err := scanJSONValue(dec, keyPath, presence, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("%w: unterminated object", errMalformedJSON)
		}
		if d, ok := endTok.(json.Delim); !ok || d != '}' {
			return fmt.Errorf("%w: invalid object end", errMalformedJSON)
		}
	case '[':
		if depth >= maxJSONDepth {
			return fmt.Errorf("%w: nesting too deep", errMalformedJSON)
		}
		idx := 0
		for dec.More() {
			childPath := path + "[" + strconv.Itoa(idx) + "]"
			if err := scanJSONValue(dec, childPath, presence, depth+1); err != nil {
				return err
			}
			idx++
		}
		endTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("%w: unterminated array", errMalformedJSON)
		}
		if d, ok := endTok.(json.Delim); !ok || d != ']' {
			return fmt.Errorf("%w: invalid array end", errMalformedJSON)
		}
	default:
		return fmt.Errorf("%w: unexpected delimiter", errMalformedJSON)
	}
	return nil
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func requirePresence(presence map[string]struct{}, paths ...string) error {
	for _, path := range paths {
		if _, ok := presence[path]; !ok {
			return fmt.Errorf("%w: missing required structure", errMalformedJSON)
		}
	}
	return nil
}

func requireRecordPresence(presence map[string]struct{}, prefix string, record Record) error {
	topFields := []string{
		"schema_version", "id", "project_id_sha256", "created_at", "expires_at",
		"task_class", "task_summary", "final_answer_digest", "tags", "turn_count",
		"tool_steps", "failure_codes", "source", "outcome", "lesson", "content_sha256",
	}
	paths := make([]string, 0, len(topFields)+16+len(record.ToolSteps)*4)
	for _, field := range topFields {
		paths = append(paths, joinPath(prefix, field))
	}
	for _, field := range []string{"session_id", "message_start", "message_end", "model", "prompt_version", "evolution_version"} {
		paths = append(paths, joinPath(prefix, "source."+field))
	}
	for _, field := range []string{"status", "source", "evidence_sha256", "evidence_digest", "verifier_id", "verifier_version"} {
		paths = append(paths, joinPath(prefix, "outcome."+field))
	}
	if record.Lesson != nil {
		paths = append(paths, joinPath(prefix, "lesson.kind"), joinPath(prefix, "lesson.text"))
	}
	for i := range record.ToolSteps {
		base := fmt.Sprintf("tool_steps[%d]", i)
		for _, field := range []string{"tool", "target", "ok", "error_code"} {
			paths = append(paths, joinPath(prefix, base+"."+field))
		}
	}
	return requirePresence(presence, paths...)
}

func requireCapturePresence(presence map[string]struct{}, input CaptureInput) error {
	paths := []string{
		"task_class", "task_summary", "session_id", "model", "outcome",
		"message_start", "message_end",
		"outcome.status", "outcome.source", "outcome.evidence",
	}
	if input.Outcome.Source == OutcomeSourceVerifier {
		// Capture contract L1-CAP-01: verifier must include verifier_id and the
		// version field must exist even when its value is empty.
		paths = append(paths, "outcome.verifier_id", "outcome.verifier_version")
	}
	return requirePresence(presence, paths...)
}

func requireEventPresence(presence map[string]struct{}, event Event) error {
	paths := []string{
		"schema_version", "seq", "event_id", "type", "project_id_sha256",
		"occurred_at", "payload", "dedupe_sha256", "payload_sha256",
	}
	switch event.Type {
	case EventRecorded:
		paths = append(paths, "payload.record")
	case EventRetired:
		paths = append(paths, "payload.record_id", "payload.record_sha256", "payload.reason_code", "payload.actor")
	case EventSuperseded:
		paths = append(paths, "payload.old_record_id", "payload.old_record_sha256", "payload.replacement")
	}
	if err := requirePresence(presence, paths...); err != nil {
		return err
	}
	switch event.Type {
	case EventRecorded:
		if event.Payload.Record != nil {
			return requireRecordPresence(presence, "payload.record", *event.Payload.Record)
		}
	case EventSuperseded:
		if event.Payload.Replacement != nil {
			return requireRecordPresence(presence, "payload.replacement", *event.Payload.Replacement)
		}
	}
	return nil
}

// DecodeCaptureInput strictly decodes CaptureInput JSON and enforces required
// structure. It returns ErrInvalidCapture without echoing raw values.
func DecodeCaptureInput(data []byte) (CaptureInput, error) {
	var input CaptureInput
	presence, err := decodeStrictJSON(data, &input)
	if err != nil {
		return CaptureInput{}, fmt.Errorf("%w: malformed capture input", ErrInvalidCapture)
	}
	if err := requireCapturePresence(presence, input); err != nil {
		return CaptureInput{}, fmt.Errorf("%w: malformed capture input", ErrInvalidCapture)
	}
	return input, nil
}

// DecodeQuery strictly decodes Query JSON. Semantic query validation is
// performed by the service; this rejects malformed/unknown/trailing data.
func DecodeQuery(data []byte) (Query, error) {
	var query Query
	if _, err := decodeStrictJSON(data, &query); err != nil {
		return Query{}, fmt.Errorf("%w: malformed query", ErrInvalidQuery)
	}
	return query, nil
}

// DecodeRecord strictly decodes a Record and enforces schema_version 1,
// required structure, field rules, and content hash integrity.
func DecodeRecord(data []byte) (Record, error) {
	var record Record
	presence, err := decodeStrictJSON(data, &record)
	if err != nil {
		return Record{}, fmt.Errorf("%w: malformed record", ErrCorruptStore)
	}
	if err := requireRecordPresence(presence, "", record); err != nil {
		return Record{}, fmt.Errorf("%w: malformed record", ErrCorruptStore)
	}
	if err := validateRecordStructure(record); err != nil {
		return Record{}, fmt.Errorf("%w: malformed record", ErrCorruptStore)
	}
	return record, nil
}

// DecodeEvent strictly decodes an Event and enforces schema_version 1,
// required payload structure, enum/time/hash validity, and canonical payload
// and dedupe hashes. All failures map to ErrCorruptStore.
func DecodeEvent(data []byte) (Event, error) {
	var event Event
	presence, err := decodeStrictJSON(data, &event)
	if err != nil {
		return Event{}, fmt.Errorf("%w: malformed event", ErrCorruptStore)
	}
	if err := requireEventPresence(presence, event); err != nil {
		return Event{}, fmt.Errorf("%w: malformed event", ErrCorruptStore)
	}
	if err := validateEventStructure(event); err != nil {
		return Event{}, fmt.Errorf("%w: malformed event", ErrCorruptStore)
	}
	return event, nil
}

func validateEventStructure(event Event) error {
	if event.SchemaVersion != schemaVersion {
		return fmt.Errorf("%w: schema_version", errInvalidEvent)
	}
	if event.Seq < 1 {
		return fmt.Errorf("%w: seq", errInvalidEvent)
	}
	if !eventIDRe.MatchString(event.EventID) {
		return fmt.Errorf("%w: event_id", errInvalidEvent)
	}
	if !isValidEventType(event.Type) {
		return fmt.Errorf("%w: type", errInvalidEvent)
	}
	if !isLowerHex64(event.ProjectIDHash) {
		return fmt.Errorf("%w: project_id_sha256", errInvalidEvent)
	}
	if event.OccurredAt.IsZero() || event.OccurredAt.Location() != time.UTC {
		return fmt.Errorf("%w: occurred_at", errInvalidEvent)
	}
	if !isLowerHex64(event.DedupeSHA256) || !isLowerHex64(event.PayloadSHA256) {
		return fmt.Errorf("%w: hashes", errInvalidEvent)
	}

	payload := event.Payload
	switch event.Type {
	case EventRecorded:
		if payload.Record == nil || payload.RecordID != "" || payload.RecordSHA256 != "" ||
			payload.ReasonCode != "" || payload.Actor != "" || payload.OldRecordID != "" ||
			payload.OldRecordSHA256 != "" || payload.Replacement != nil {
			return fmt.Errorf("%w: recorded payload", errInvalidEvent)
		}
		if err := validateRecordStructure(*payload.Record); err != nil {
			return fmt.Errorf("%w: record", errInvalidEvent)
		}
		if payload.Record.ProjectIDHash != event.ProjectIDHash {
			return fmt.Errorf("%w: record project hash", errInvalidEvent)
		}
		if payload.Record.ID != ComputeRecordID(event.ProjectIDHash, event.EventID) {
			return fmt.Errorf("%w: record id", errInvalidEvent)
		}
	case EventRetired:
		if payload.Record != nil || payload.Replacement != nil || payload.RecordID == "" ||
			payload.RecordSHA256 == "" || payload.ReasonCode == "" || payload.Actor == "" ||
			payload.OldRecordID != "" || payload.OldRecordSHA256 != "" {
			return fmt.Errorf("%w: retired payload", errInvalidEvent)
		}
		if !recordIDRe.MatchString(payload.RecordID) {
			return fmt.Errorf("%w: retired record id", errInvalidEvent)
		}
		if !isLowerHex64(payload.RecordSHA256) {
			return fmt.Errorf("%w: retired record hash", errInvalidEvent)
		}
		if !isValidRetireReason(payload.ReasonCode) || !isValidActor(payload.Actor) {
			return fmt.Errorf("%w: retired enum", errInvalidEvent)
		}
	case EventSuperseded:
		if payload.Record != nil || payload.Replacement == nil || payload.OldRecordID == "" ||
			payload.OldRecordSHA256 == "" || payload.RecordID != "" || payload.RecordSHA256 != "" ||
			payload.ReasonCode != "" || payload.Actor != "" {
			return fmt.Errorf("%w: superseded payload", errInvalidEvent)
		}
		if !recordIDRe.MatchString(payload.OldRecordID) || !isLowerHex64(payload.OldRecordSHA256) {
			return fmt.Errorf("%w: superseded old record", errInvalidEvent)
		}
		if err := validateRecordStructure(*payload.Replacement); err != nil {
			return fmt.Errorf("%w: replacement", errInvalidEvent)
		}
		if payload.Replacement.ProjectIDHash != event.ProjectIDHash {
			return fmt.Errorf("%w: replacement project hash", errInvalidEvent)
		}
		if payload.Replacement.ID != ComputeRecordID(event.ProjectIDHash, event.EventID) {
			return fmt.Errorf("%w: replacement id", errInvalidEvent)
		}
	default:
		return fmt.Errorf("%w: type", errInvalidEvent)
	}

	wantPayloadHash, err := ComputePayloadHash(payload)
	if err != nil || wantPayloadHash != event.PayloadSHA256 {
		return fmt.Errorf("%w: payload_sha256", errInvalidEvent)
	}
	wantDedupe, err := ComputeDedupeHash(event.Type, event.ProjectIDHash, payload)
	if err != nil || wantDedupe != event.DedupeSHA256 {
		return fmt.Errorf("%w: dedupe_sha256", errInvalidEvent)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Event payload and dedupe hashes
// ---------------------------------------------------------------------------

// ComputePayloadHash returns hex(SHA256(canonical compact payload JSON)).
func ComputePayloadHash(payload EventPayload) (string, error) {
	hash, err := CanonicalJSONHash(payload)
	if err != nil {
		return "", fmt.Errorf("%w: payload encoding failed", errInvalidPayload)
	}
	return hash, nil
}

// ComputeDedupeHash implements the dedupe_sha256 rules from DATA_CONTRACTS.md
// section 5.2.
func ComputeDedupeHash(eventType EventType, projectIDHash string, payload EventPayload) (string, error) {
	switch eventType {
	case EventRecorded:
		if payload.Record == nil {
			return "", fmt.Errorf("%w: recorded payload missing record", errInvalidPayload)
		}
		return payload.Record.ContentSHA256, nil
	case EventRetired:
		obj := struct {
			Type          EventType    `json:"type"`
			ProjectIDHash string       `json:"project_id_sha256"`
			RecordID      string       `json:"record_id"`
			RecordSHA256  string       `json:"record_sha256"`
			ReasonCode    RetireReason `json:"reason_code"`
			Actor         Actor        `json:"actor"`
		}{
			Type:          eventType,
			ProjectIDHash: projectIDHash,
			RecordID:      payload.RecordID,
			RecordSHA256:  payload.RecordSHA256,
			ReasonCode:    payload.ReasonCode,
			Actor:         payload.Actor,
		}
		hash, err := CanonicalJSONHash(obj)
		if err != nil {
			return "", fmt.Errorf("%w: dedupe encoding failed", errInvalidPayload)
		}
		return hash, nil
	case EventSuperseded:
		if payload.Replacement == nil {
			return "", fmt.Errorf("%w: superseded payload missing replacement", errInvalidPayload)
		}
		obj := struct {
			Type                     EventType `json:"type"`
			ProjectIDHash            string    `json:"project_id_sha256"`
			OldRecordID              string    `json:"old_record_id"`
			OldRecordSHA256          string    `json:"old_record_sha256"`
			ReplacementContentSHA256 string    `json:"replacement_content_sha256"`
		}{
			Type:                     eventType,
			ProjectIDHash:            projectIDHash,
			OldRecordID:              payload.OldRecordID,
			OldRecordSHA256:          payload.OldRecordSHA256,
			ReplacementContentSHA256: payload.Replacement.ContentSHA256,
		}
		hash, err := CanonicalJSONHash(obj)
		if err != nil {
			return "", fmt.Errorf("%w: dedupe encoding failed", errInvalidPayload)
		}
		return hash, nil
	default:
		return "", fmt.Errorf("%w: unsupported event type", errInvalidPayload)
	}
}
