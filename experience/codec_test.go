package experience

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Event builders for decode tests
// ---------------------------------------------------------------------------

func buildRecordedEvent(t *testing.T, rec Record, eventID string) Event {
	t.Helper()
	payload := EventPayload{Record: &rec}
	payloadHash, err := ComputePayloadHash(payload)
	requireNoError(t, err)
	dedupe, err := ComputeDedupeHash(EventRecorded, rec.ProjectIDHash, payload)
	requireNoError(t, err)
	return Event{
		SchemaVersion: 1,
		Seq:           1,
		EventID:       eventID,
		Type:          EventRecorded,
		ProjectIDHash: rec.ProjectIDHash,
		OccurredAt:    fixedNow,
		Payload:       payload,
		DedupeSHA256:  dedupe,
		PayloadSHA256: payloadHash,
	}
}

func buildRetiredEvent(t *testing.T, rec Record, seq int64, eventID string) Event {
	t.Helper()
	payload := EventPayload{
		RecordID:     rec.ID,
		RecordSHA256: rec.ContentSHA256,
		ReasonCode:   RetireIncorrect,
		Actor:        ActorHuman,
	}
	payloadHash, err := ComputePayloadHash(payload)
	requireNoError(t, err)
	dedupe, err := ComputeDedupeHash(EventRetired, rec.ProjectIDHash, payload)
	requireNoError(t, err)
	return Event{
		SchemaVersion: 1,
		Seq:           seq,
		EventID:       eventID,
		Type:          EventRetired,
		ProjectIDHash: rec.ProjectIDHash,
		OccurredAt:    fixedNow,
		Payload:       payload,
		DedupeSHA256:  dedupe,
		PayloadSHA256: payloadHash,
	}
}

func buildSupersededEvent(t *testing.T, oldRec, newRec Record, seq int64, eventID string) Event {
	t.Helper()
	payload := EventPayload{
		OldRecordID:     oldRec.ID,
		OldRecordSHA256: oldRec.ContentSHA256,
		Replacement:     &newRec,
	}
	payloadHash, err := ComputePayloadHash(payload)
	requireNoError(t, err)
	dedupe, err := ComputeDedupeHash(EventSuperseded, oldRec.ProjectIDHash, payload)
	requireNoError(t, err)
	return Event{
		SchemaVersion: 1,
		Seq:           seq,
		EventID:       eventID,
		Type:          EventSuperseded,
		ProjectIDHash: oldRec.ProjectIDHash,
		OccurredAt:    fixedNow,
		Payload:       payload,
		DedupeSHA256:  dedupe,
		PayloadSHA256: payloadHash,
	}
}

func mustReplaceOnce(t *testing.T, src, old, replacement []byte) []byte {
	t.Helper()
	if !bytes.Contains(src, old) {
		t.Fatalf("test setup: %q not found in JSON bytes", old)
	}
	out := bytes.Replace(src, old, replacement, 1)
	if bytes.Equal(out, src) {
		t.Fatal("test setup: replacement did not change input")
	}
	return out
}

func jsonMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal JSON map: %v", err)
	}
	return m
}

func testJSONObject(value any) map[string]any {
	object, ok := value.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return object
}

func testJSONFirstObject(value any) map[string]any {
	values, ok := value.([]any)
	if !ok || len(values) == 0 {
		return map[string]any{}
	}
	return testJSONObject(values[0])
}

func validatedRecord(t *testing.T) Record {
	t.Helper()
	_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, validInput())
	requireNoError(t, err)
	return rec
}

// ---------------------------------------------------------------------------
// Strict JSON tests
// ---------------------------------------------------------------------------

func TestStrictJSON_RejectsDuplicateKeysAtEveryDepth(t *testing.T) {
	captureJSON := marshalJSON(t, validInput())

	captureCases := []struct {
		name string
		data []byte
	}{
		{
			name: "top level",
			data: mustReplaceOnce(t, captureJSON,
				[]byte(`"task_class":"bugfix"`),
				[]byte(`"task_class":"bugfix","task_class":"other"`)),
		},
		{
			name: "nested outcome",
			data: mustReplaceOnce(t, captureJSON,
				[]byte(`"status":"success"`),
				[]byte(`"status":"success","status":"failure"`)),
		},
		{
			name: "nested tool step in array",
			data: mustReplaceOnce(t, captureJSON,
				[]byte(`"tool":"read_file"`),
				[]byte(`"tool":"read_file","tool":"write_file"`)),
		},
		{
			name: "nested lesson",
			data: mustReplaceOnce(t, captureJSON,
				[]byte(`"kind":"advice"`),
				[]byte(`"kind":"advice","kind":"caution"`)),
		},
		{
			name: "escaped duplicate key",
			data: mustReplaceOnce(t, captureJSON,
				[]byte(`"task_class":"bugfix"`),
				[]byte(`"task_class":"bugfix","task_\u0063lass":"bugfix"`)),
		},
	}

	for _, tc := range captureCases {
		t.Run("capture "+tc.name, func(t *testing.T) {
			_, err := DecodeCaptureInput(tc.data)
			requireErrIs(t, err, ErrInvalidCapture)
		})
	}

	rec := validatedRecord(t)
	recJSON := marshalJSON(t, rec)
	_, err := DecodeRecord(mustReplaceOnce(t, recJSON,
		[]byte(`"task_class":"bugfix"`),
		[]byte(`"task_class":"bugfix","task_class":"other"`)))
	requireErrIs(t, err, ErrCorruptStore)

	event := buildRecordedEvent(t, rec, "evt_test_0001")
	eventJSON := marshalJSON(t, event)

	_, err = DecodeEvent(mustReplaceOnce(t, eventJSON,
		[]byte(`"schema_version":1`),
		[]byte(`"schema_version":1,"schema_version":1`)))
	requireErrIs(t, err, ErrCorruptStore)

	_, err = DecodeEvent(mustReplaceOnce(t, eventJSON,
		[]byte(`"task_class":"bugfix"`),
		[]byte(`"task_class":"bugfix","task_class":"other"`)))
	requireErrIs(t, err, ErrCorruptStore)

	_, err = DecodeEvent(mustReplaceOnce(t, eventJSON,
		[]byte(`"status":"success"`),
		[]byte(`"status":"success","status":"failure"`)))
	requireErrIs(t, err, ErrCorruptStore)
}

func TestStrictJSON_RejectsInvalidUTF8(t *testing.T) {
	captureJSON := marshalJSON(t, validInput())

	t.Run("invalid bytes inside string value", func(t *testing.T) {
		bad := mustReplaceOnce(t, captureJSON, []byte("bugfix"), []byte{0xff, 0xfe})
		_, err := DecodeCaptureInput(bad)
		requireErrIs(t, err, ErrInvalidCapture)
	})

	t.Run("invalid bytes inside nested evidence", func(t *testing.T) {
		bad := mustReplaceOnce(t, captureJSON,
			[]byte("All unit tests passed on CI"),
			[]byte{'A', 0xff, 'I'})
		_, err := DecodeCaptureInput(bad)
		requireErrIs(t, err, ErrInvalidCapture)
	})

	t.Run("invalid bytes outside strings", func(t *testing.T) {
		_, err := DecodeCaptureInput([]byte{'{', 0xff, '}'})
		requireErrIs(t, err, ErrInvalidCapture)
	})

	t.Run("UTF-8 BOM rejected", func(t *testing.T) {
		withBOM := append([]byte{0xEF, 0xBB, 0xBF}, captureJSON...)
		_, err := DecodeCaptureInput(withBOM)
		requireErrIs(t, err, ErrInvalidCapture)
	})

	t.Run("event and record JSON reject invalid UTF-8", func(t *testing.T) {
		rec := validatedRecord(t)
		recBad := mustReplaceOnce(t, marshalJSON(t, rec), []byte("bugfix"), []byte{0xff, 0xfe})
		_, err := DecodeRecord(recBad)
		requireErrIs(t, err, ErrCorruptStore)

		event := buildRecordedEvent(t, rec, "evt_test_0001")
		eventBad := mustReplaceOnce(t, marshalJSON(t, event), []byte("bugfix"), []byte{0xff, 0xfe})
		_, err = DecodeEvent(eventBad)
		requireErrIs(t, err, ErrCorruptStore)
	})
}

func TestStrictJSON_RejectsFutureSchemaAndMissingStructure(t *testing.T) {
	rec := validatedRecord(t)
	recBytes := marshalJSON(t, rec)

	t.Run("record future schema rejected", func(t *testing.T) {
		m := jsonMap(t, recBytes)
		m["schema_version"] = 2
		_, err := DecodeRecord(marshalJSON(t, m))
		requireErrIs(t, err, ErrCorruptStore)
	})

	recordStructureCases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{
			name: "missing schema_version",
			mutate: func(m map[string]any) {
				delete(m, "schema_version")
			},
		},
		{
			name: "missing content_sha256",
			mutate: func(m map[string]any) {
				delete(m, "content_sha256")
			},
		},
		{
			name: "missing lesson field",
			mutate: func(m map[string]any) {
				delete(m, "lesson")
			},
		},
		{
			name: "missing source.model",
			mutate: func(m map[string]any) {
				delete(testJSONObject(m["source"]), "model")
			},
		},
		{
			name: "missing outcome.verifier_version",
			mutate: func(m map[string]any) {
				delete(testJSONObject(m["outcome"]), "verifier_version")
			},
		},
		{
			name: "missing tool_steps error_code",
			mutate: func(m map[string]any) {
				delete(testJSONFirstObject(m["tool_steps"]), "error_code")
			},
		},
		{
			name: "tags null",
			mutate: func(m map[string]any) {
				m["tags"] = nil
			},
		},
		{
			name: "lesson missing text",
			mutate: func(m map[string]any) {
				m["lesson"] = map[string]any{"kind": "advice"}
			},
		},
		{
			name: "negative message_start",
			mutate: func(m map[string]any) {
				testJSONObject(m["source"])["message_start"] = -1
			},
		},
		{
			name: "unknown outcome status",
			mutate: func(m map[string]any) {
				testJSONObject(m["outcome"])["status"] = "passed"
			},
		},
		{
			name: "malformed evidence hash",
			mutate: func(m map[string]any) {
				testJSONObject(m["outcome"])["evidence_sha256"] = "not-hex"
			},
		},
		{
			name: "content hash mismatch",
			mutate: func(m map[string]any) {
				m["content_sha256"] = strings.Repeat("0", 64)
			},
		},
		{
			name: "content tampered without hash update",
			mutate: func(m map[string]any) {
				m["task_summary"] = "Tampered summary"
			},
		},
		{
			name: "non-UTC created_at",
			mutate: func(m map[string]any) {
				m["created_at"] = "2026-12-24T16:00:00+08:00"
			},
		},
		{
			name: "record id malformed",
			mutate: func(m map[string]any) {
				m["id"] = "exp_short"
			},
		},
	}
	for _, tc := range recordStructureCases {
		t.Run("record "+tc.name, func(t *testing.T) {
			m := jsonMap(t, recBytes)
			tc.mutate(m)
			_, err := DecodeRecord(marshalJSON(t, m))
			requireErrIs(t, err, ErrCorruptStore)
		})
	}

	event := buildRecordedEvent(t, rec, "evt_test_0001")
	eventBytes, err := EncodeCompactJSON(event)
	requireNoError(t, err)

	eventCases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{
			name: "future schema",
			mutate: func(m map[string]any) {
				m["schema_version"] = 2
			},
		},
		{
			name: "missing seq",
			mutate: func(m map[string]any) {
				delete(m, "seq")
			},
		},
		{
			name: "missing payload",
			mutate: func(m map[string]any) {
				delete(m, "payload")
			},
		},
		{
			name: "recorded payload missing record",
			mutate: func(m map[string]any) {
				delete(testJSONObject(m["payload"]), "record")
			},
		},
		{
			name: "unknown event type",
			mutate: func(m map[string]any) {
				m["type"] = "experience_deleted"
			},
		},
		{
			name: "recorded payload carries retired field",
			mutate: func(m map[string]any) {
				testJSONObject(m["payload"])["record_id"] = "exp_00000000000000000000000000000000"
			},
		},
		{
			name: "record id mismatch with event id",
			mutate: func(m map[string]any) {
				testJSONObject(testJSONObject(m["payload"])["record"])["id"] = "exp_00000000000000000000000000000000"
			},
		},
		{
			name: "payload hash mismatch",
			mutate: func(m map[string]any) {
				m["payload_sha256"] = strings.Repeat("0", 64)
			},
		},
		{
			name: "dedupe hash mismatch",
			mutate: func(m map[string]any) {
				m["dedupe_sha256"] = strings.Repeat("0", 64)
			},
		},
		{
			name: "record content tampered in event",
			mutate: func(m map[string]any) {
				testJSONObject(testJSONObject(m["payload"])["record"])["task_summary"] = "Tampered"
			},
		},
		{
			name: "event id mismatch with record id",
			mutate: func(m map[string]any) {
				m["event_id"] = "evt_other_0001"
			},
		},
		{
			name: "non-UTC occurred_at",
			mutate: func(m map[string]any) {
				m["occurred_at"] = "2026-12-24T16:00:00+08:00"
			},
		},
		{
			name: "malformed project hash",
			mutate: func(m map[string]any) {
				m["project_id_sha256"] = "not-hex"
			},
		},
	}
	for _, tc := range eventCases {
		t.Run("event "+tc.name, func(t *testing.T) {
			m := jsonMap(t, eventBytes)
			tc.mutate(m)
			_, err := DecodeEvent(marshalJSON(t, m))
			requireErrIs(t, err, ErrCorruptStore)
		})
	}

	t.Run("retired event valid and corrupt payload rejected", func(t *testing.T) {
		retired := buildRetiredEvent(t, rec, 2, "evt_retire_0001")
		retiredBytes, err := EncodeCompactJSON(retired)
		requireNoError(t, err)
		decoded, err := DecodeEvent(retiredBytes)
		requireNoError(t, err)
		if decoded.Type != EventRetired || decoded.Payload.RecordID != rec.ID || decoded.Payload.Actor != ActorHuman {
			t.Fatalf("decoded retired event mismatch: %+v", decoded)
		}

		m := jsonMap(t, retiredBytes)
		delete(testJSONObject(m["payload"]), "actor")
		_, err = DecodeEvent(marshalJSON(t, m))
		requireErrIs(t, err, ErrCorruptStore)

		m = jsonMap(t, retiredBytes)
		testJSONObject(m["payload"])["reason_code"] = "mystery"
		_, err = DecodeEvent(marshalJSON(t, m))
		requireErrIs(t, err, ErrCorruptStore)

		m = jsonMap(t, retiredBytes)
		testJSONObject(m["payload"])["record_id"] = "not-a-record-id"
		_, err = DecodeEvent(marshalJSON(t, m))
		requireErrIs(t, err, ErrCorruptStore)
	})

	t.Run("superseded event valid and corrupt payload rejected", func(t *testing.T) {
		nextInput := withInput(func(in *CaptureInput) {
			in.EventID = "evt_test_0002"
			in.TaskSummary = "Fix build failure in parser again"
		})
		_, newRec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, nextInput)
		requireNoError(t, err)
		superseded := buildSupersededEvent(t, rec, newRec, 2, "evt_test_0002")
		supersededBytes, err := EncodeCompactJSON(superseded)
		requireNoError(t, err)
		decoded, err := DecodeEvent(supersededBytes)
		requireNoError(t, err)
		if decoded.Type != EventSuperseded || decoded.Payload.Replacement == nil ||
			decoded.Payload.Replacement.ID != newRec.ID || decoded.Payload.OldRecordID != rec.ID {
			t.Fatalf("decoded superseded event mismatch: %+v", decoded)
		}

		m := jsonMap(t, supersededBytes)
		testJSONObject(testJSONObject(m["payload"])["replacement"])["task_summary"] = "Tampered"
		_, err = DecodeEvent(marshalJSON(t, m))
		requireErrIs(t, err, ErrCorruptStore)

		m = jsonMap(t, supersededBytes)
		delete(testJSONObject(m["payload"]), "replacement")
		_, err = DecodeEvent(marshalJSON(t, m))
		requireErrIs(t, err, ErrCorruptStore)

		m = jsonMap(t, supersededBytes)
		testJSONObject(m["payload"])["old_record_sha256"] = "bad"
		_, err = DecodeEvent(marshalJSON(t, m))
		requireErrIs(t, err, ErrCorruptStore)
	})

	t.Run("capture input missing required structure rejected", func(t *testing.T) {
		_, err := DecodeCaptureInput([]byte(`{}`))
		requireErrIs(t, err, ErrInvalidCapture)

		for _, key := range []string{"task_class", "task_summary", "session_id", "model", "outcome", "message_start", "message_end"} {
			m := captureInputMap(t, validInput())
			delete(m, key)
			_, err = DecodeCaptureInput(marshalJSON(t, m))
			if !errors.Is(err, ErrInvalidCapture) {
				t.Fatalf("deleting %q: error = %v, want ErrInvalidCapture", key, err)
			}
		}

		for _, key := range []string{"status", "source", "evidence"} {
			m := captureInputMap(t, validInput())
			delete(testJSONObject(m["outcome"]), key)
			_, err = DecodeCaptureInput(marshalJSON(t, m))
			if !errors.Is(err, ErrInvalidCapture) {
				t.Fatalf("deleting outcome.%q: error = %v, want ErrInvalidCapture", key, err)
			}
		}

		m := captureInputMap(t, validInput())
		out := testJSONObject(m["outcome"])
		out["source"] = "verifier"
		out["verifier_id"] = "verifier-1"
		out["verifier_version"] = ""
		_, err = DecodeCaptureInput(marshalJSON(t, m))
		requireNoError(t, err)

		delete(out, "verifier_version")
		_, err = DecodeCaptureInput(marshalJSON(t, m))
		if !errors.Is(err, ErrInvalidCapture) {
			t.Fatalf("verifier missing verifier_version: error = %v, want ErrInvalidCapture", err)
		}

		m = captureInputMap(t, validInput())
		out = testJSONObject(m["outcome"])
		out["source"] = "verifier"
		out["verifier_id"] = "verifier-1"
		out["verifier_version"] = ""
		delete(out, "verifier_id")
		_, err = DecodeCaptureInput(marshalJSON(t, m))
		if !errors.Is(err, ErrInvalidCapture) {
			t.Fatalf("verifier missing verifier_id: error = %v, want ErrInvalidCapture", err)
		}

		// Optional lesson field may be absent for human outcomes.
		m = captureInputMap(t, validInput())
		delete(m, "lesson")
		_, err = DecodeCaptureInput(marshalJSON(t, m))
		requireNoError(t, err)

		// Human outcomes do not require verifier field keys.
		m = captureInputMap(t, validInput())
		out = testJSONObject(m["outcome"])
		delete(out, "verifier_id")
		delete(out, "verifier_version")
		_, err = DecodeCaptureInput(marshalJSON(t, m))
		requireNoError(t, err)
	})
}

func TestCompactJSON_RoundTripAndValidation(t *testing.T) {
	t.Run("capture input round-trips through strict codec", func(t *testing.T) {
		in := validInput()
		encoded, err := EncodeCompactJSON(in)
		requireNoError(t, err)
		if bytes.ContainsAny(encoded, "\r\n") {
			t.Fatalf("compact JSON contains line break: %q", encoded)
		}
		decoded, err := DecodeCaptureInput(encoded)
		requireNoError(t, err)
		if !reflect.DeepEqual(decoded, in) {
			t.Fatalf("capture input round-trip mismatch:\n got=%+v\nwant=%+v", decoded, in)
		}
	})

	t.Run("record round-trips and preserves unicode text", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.TaskSummary = "修复构建失败"
			in.FinalAnswer = "已通过测试"
			in.Lesson = &LessonInput{Kind: LessonCaution, Text: "先检查生成文件"}
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		encoded, err := EncodeCompactJSON(rec)
		requireNoError(t, err)
		decoded, err := DecodeRecord(encoded)
		requireNoError(t, err)
		if !reflect.DeepEqual(decoded, rec) {
			t.Fatalf("record round-trip mismatch:\n got=%+v\nwant=%+v", decoded, rec)
		}
		if decoded.TaskSummary != "修复构建失败" || decoded.FinalAnswerDigest != "已通过测试" {
			t.Fatalf("unicode text lost in codec: %+v", decoded)
		}
	})

	t.Run("recorded event round-trips", func(t *testing.T) {
		rec := validatedRecord(t)
		event := buildRecordedEvent(t, rec, "evt_test_0001")
		encoded, err := EncodeCompactJSON(event)
		requireNoError(t, err)
		decoded, err := DecodeEvent(encoded)
		requireNoError(t, err)
		if !reflect.DeepEqual(decoded, event) {
			t.Fatalf("event round-trip mismatch:\n got=%+v\nwant=%+v", decoded, event)
		}
	})

	t.Run("record with null lesson is valid", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.Lesson = nil
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		encoded, err := EncodeCompactJSON(rec)
		requireNoError(t, err)
		if !bytes.Contains(encoded, []byte(`"lesson":null`)) {
			t.Fatalf("record JSON missing null lesson: %s", encoded)
		}
		decoded, err := DecodeRecord(encoded)
		requireNoError(t, err)
		if decoded.Lesson != nil {
			t.Fatalf("decoded lesson = %+v, want nil", decoded.Lesson)
		}
	})
}

func TestHashes_PayloadAndDedupe(t *testing.T) {
	rec := hashVectorRecord()
	rec.ContentSHA256 = strings.Repeat("a", 64)
	replacement := hashVectorRecord()
	replacement.ID = "exp_00000000000000000000000000000002"
	replacement.ContentSHA256 = strings.Repeat("d", 64)

	recJSON, err := json.Marshal(rec)
	requireNoError(t, err)
	replacementJSON, err := json.Marshal(replacement)
	requireNoError(t, err)

	t.Run("recorded payload and dedupe", func(t *testing.T) {
		payload := EventPayload{Record: &rec}
		payloadHash, err := ComputePayloadHash(payload)
		requireNoError(t, err)
		wantPayloadJSON := fmt.Sprintf(`{"record":%s}`, recJSON)
		if payloadHash != expectedSHA256Hex([]byte(wantPayloadJSON)) {
			t.Fatalf("payload hash mismatch: got %q want sha256(%s)", payloadHash, wantPayloadJSON)
		}
		requireHex64(t, "recorded payload hash", payloadHash)

		dedupe, err := ComputeDedupeHash(EventRecorded, rec.ProjectIDHash, payload)
		requireNoError(t, err)
		if dedupe != rec.ContentSHA256 {
			t.Fatalf("recorded dedupe = %q, want record.content_sha256 %q", dedupe, rec.ContentSHA256)
		}
		requireHex64(t, "recorded dedupe hash", dedupe)
	})

	t.Run("retired payload and dedupe", func(t *testing.T) {
		payload := EventPayload{
			RecordID:     "exp_312f05cf901da02d4b8e65275c2e1bf7",
			RecordSHA256: strings.Repeat("b", 64),
			ReasonCode:   RetireIncorrect,
			Actor:        ActorHuman,
		}
		payloadHash, err := ComputePayloadHash(payload)
		requireNoError(t, err)
		wantPayloadJSON := fmt.Sprintf(
			`{"record_id":%q,"record_sha256":%q,"reason_code":"incorrect","actor":"human"}`,
			payload.RecordID, payload.RecordSHA256,
		)
		if payloadHash != expectedSHA256Hex([]byte(wantPayloadJSON)) {
			t.Fatalf("retired payload hash mismatch:\n got %q\nwant %q", payloadHash, expectedSHA256Hex([]byte(wantPayloadJSON)))
		}
		requireHex64(t, "retired payload hash", payloadHash)

		dedupe, err := ComputeDedupeHash(EventRetired, rec.ProjectIDHash, payload)
		requireNoError(t, err)
		wantDedupeJSON := fmt.Sprintf(
			`{"type":"experience_retired","project_id_sha256":%q,"record_id":%q,"record_sha256":%q,"reason_code":"incorrect","actor":"human"}`,
			rec.ProjectIDHash, payload.RecordID, payload.RecordSHA256,
		)
		if dedupe != expectedSHA256Hex([]byte(wantDedupeJSON)) {
			t.Fatalf("retired dedupe hash mismatch:\n got %q\nwant %q", dedupe, expectedSHA256Hex([]byte(wantDedupeJSON)))
		}
		requireHex64(t, "retired dedupe hash", dedupe)
	})

	t.Run("superseded payload and dedupe", func(t *testing.T) {
		payload := EventPayload{
			OldRecordID:     "exp_312f05cf901da02d4b8e65275c2e1bf7",
			OldRecordSHA256: strings.Repeat("b", 64),
			Replacement:     &replacement,
		}
		payloadHash, err := ComputePayloadHash(payload)
		requireNoError(t, err)
		wantPayloadJSON := fmt.Sprintf(
			`{"old_record_id":%q,"old_record_sha256":%q,"replacement":%s}`,
			payload.OldRecordID, payload.OldRecordSHA256, replacementJSON,
		)
		if payloadHash != expectedSHA256Hex([]byte(wantPayloadJSON)) {
			t.Fatalf("superseded payload hash mismatch:\n got %q\nwant %q", payloadHash, expectedSHA256Hex([]byte(wantPayloadJSON)))
		}
		requireHex64(t, "superseded payload hash", payloadHash)

		dedupe, err := ComputeDedupeHash(EventSuperseded, rec.ProjectIDHash, payload)
		requireNoError(t, err)
		wantDedupeJSON := fmt.Sprintf(
			`{"type":"experience_superseded","project_id_sha256":%q,"old_record_id":%q,"old_record_sha256":%q,"replacement_content_sha256":%q}`,
			rec.ProjectIDHash, payload.OldRecordID, payload.OldRecordSHA256, replacement.ContentSHA256,
		)
		if dedupe != expectedSHA256Hex([]byte(wantDedupeJSON)) {
			t.Fatalf("superseded dedupe hash mismatch:\n got %q\nwant %q", dedupe, expectedSHA256Hex([]byte(wantDedupeJSON)))
		}
		requireHex64(t, "superseded dedupe hash", dedupe)
	})

	t.Run("payload hashes are stable and change with payload", func(t *testing.T) {
		payload := EventPayload{Record: &rec}
		first, err := ComputePayloadHash(payload)
		requireNoError(t, err)
		second, err := ComputePayloadHash(payload)
		requireNoError(t, err)
		if first != second {
			t.Fatal("ComputePayloadHash is not deterministic")
		}
		changed := rec
		changed.TurnCount++
		changedPayload := EventPayload{Record: &changed}
		changedHash, err := ComputePayloadHash(changedPayload)
		requireNoError(t, err)
		if changedHash == first {
			t.Fatal("ComputePayloadHash did not change when payload changed")
		}
	})

	t.Run("invalid event payloads return errors", func(t *testing.T) {
		if _, err := ComputeDedupeHash(EventRecorded, rec.ProjectIDHash, EventPayload{}); err == nil {
			t.Fatal("recorded dedupe without record must fail")
		}
		if _, err := ComputeDedupeHash(EventSuperseded, rec.ProjectIDHash, EventPayload{}); err == nil {
			t.Fatal("superseded dedupe without replacement must fail")
		}
		if _, err := ComputeDedupeHash(EventType("bogus"), rec.ProjectIDHash, EventPayload{Record: &rec}); err == nil {
			t.Fatal("unknown event type dedupe must fail")
		}
	})
}

func TestComputeContentHash_LessonAndEmptyCollections(t *testing.T) {
	base := hashVectorRecord()
	base.ContentSHA256 = "ignored"

	withLesson := base
	withLesson.Lesson = &Lesson{Kind: LessonAdvice, Text: "Check generated files"}
	canonical := `{"schema_version":1,"project_id_sha256":"f74a599f37f01da097f53e84c721eb6bce74279cfb5224cd6af161536f4ad417","task_class":"bugfix","task_summary":"Fix build","final_answer_digest":"Fixed","tags":["build","go"],"turn_count":2,"tool_steps":[{"tool":"read_file","target":"src/main.go","ok":true,"error_code":""}],"failure_codes":[],"outcome":{"status":"success","source":"human","evidence_sha256":"068f867c954b3a3c289010d3b24cdf43f45355d55bcbf1f999ceff23da1c5852","evidence_digest":"tests passed","verifier_id":"","verifier_version":""},"lesson":{"kind":"advice","text":"Check generated files"}}`
	if got := ComputeContentHash(withLesson); got != expectedSHA256Hex([]byte(canonical)) {
		t.Fatalf("content hash with lesson = %q, want %q", got, expectedSHA256Hex([]byte(canonical)))
	}

	empty := base
	empty.Tags = []string{}
	empty.FailureCodes = []ErrorCode{}
	empty.ToolSteps = []ToolStep{}
	emptyCanonical := `{"schema_version":1,"project_id_sha256":"f74a599f37f01da097f53e84c721eb6bce74279cfb5224cd6af161536f4ad417","task_class":"bugfix","task_summary":"Fix build","final_answer_digest":"Fixed","tags":[],"turn_count":2,"tool_steps":[],"failure_codes":[],"outcome":{"status":"success","source":"human","evidence_sha256":"068f867c954b3a3c289010d3b24cdf43f45355d55bcbf1f999ceff23da1c5852","evidence_digest":"tests passed","verifier_id":"","verifier_version":""},"lesson":null}`
	if got := ComputeContentHash(empty); got != expectedSHA256Hex([]byte(emptyCanonical)) {
		t.Fatalf("content hash for empty collections = %q, want %q", got, expectedSHA256Hex([]byte(emptyCanonical)))
	}
}
