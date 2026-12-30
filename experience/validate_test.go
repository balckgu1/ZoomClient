package experience

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// Test helpers
// ---------------------------------------------------------------------------

type fixedIDGen struct {
	next int
}

func (g *fixedIDGen) NewID() string {
	g.next++
	return fmt.Sprintf("id%04d", g.next)
}

type allowAllScanner struct{}

func (allowAllScanner) Validate(string) error { return nil }

type funcScanner struct {
	fn    func(string) error
	calls []string
}

func (s *funcScanner) Validate(text string) error {
	s.calls = append(s.calls, text)
	return s.fn(text)
}

func (s *funcScanner) calledWith(want string) bool {
	for _, c := range s.calls {
		if c == want {
			return true
		}
	}
	return false
}

var fixedNow = time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)

func testConfig() Config {
	return Config{
		Mode:           ModeEnabled,
		Dir:            "unused-test-dir",
		RetentionDays:  30,
		TopK:           3,
		MaxPromptBytes: 2048,
		ProjectID:      "project-alpha",
	}
}

func validInput() CaptureInput {
	return CaptureInput{
		EventID:          "evt_test_0001",
		TaskClass:        "bugfix",
		TaskSummary:      "Fix build failure in parser",
		Tags:             []string{"go", "build"},
		FinalAnswer:      "Fixed the parser and added tests.",
		TurnCount:        4,
		SessionID:        "session-001",
		MessageStart:     1,
		MessageEnd:       12,
		Model:            "deepseek-v4-flash",
		PromptVersion:    "prompt-v1",
		EvolutionVersion: "evo-v1",
		ToolSteps: []ToolStepInput{
			{Tool: "read_file", Target: "src/parser.go", OK: true},
			{Tool: "run_bash", Target: "<workspace>", OK: false, ErrorCode: ErrorTestFailed},
		},
		FailureCodes: []ErrorCode{ErrorTestFailed},
		Outcome: OutcomeInput{
			Status:   OutcomeSuccess,
			Source:   OutcomeSourceHuman,
			Evidence: "All unit tests passed on CI",
		},
		Lesson: &LessonInput{Kind: LessonAdvice, Text: "Run go test before submitting."},
	}
}

func withInput(mutate func(*CaptureInput)) CaptureInput {
	in := validInput()
	mutate(&in)
	return in
}

func requireErrIs(t *testing.T, err error, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want errors.Is(_, %v)", err, want)
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func expectedSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum[:])
}

var (
	lowerHex64Re   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	testRecordIDRe = regexp.MustCompile(`^exp_[0-9a-f]{32}$`)
)

func requireHex64(t *testing.T, label, value string) {
	t.Helper()
	if !lowerHex64Re.MatchString(value) {
		t.Fatalf("%s = %q is not 64 lowercase hex characters", label, value)
	}
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type secretSentinel struct {
	Category string `json:"category"`
	Name     string `json:"name"`
	Text     string `json:"text"`
}

func loadSecretSentinels(t *testing.T) []secretSentinel {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "secret_sentinels.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture struct {
		Description string           `json:"description"`
		Sentinels   []secretSentinel `json:"sentinels"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if len(fixture.Sentinels) == 0 {
		t.Fatal("fixture contains no sentinels")
	}
	return fixture.Sentinels
}

func captureInputMap(t *testing.T, in CaptureInput) map[string]any {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal capture input: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal capture input map: %v", err)
	}
	return m
}

func marshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}
	return b
}

// ---------------------------------------------------------------------------
// Required L1-01 tests
// ---------------------------------------------------------------------------

func TestCaptureValidation_RejectsUntrustedOutcome(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*CaptureInput)
	}{
		{
			name: "empty outcome",
			mutate: func(in *CaptureInput) {
				in.Outcome = OutcomeInput{}
			},
		},
		{
			name: "source agent",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSource("agent")
			},
		},
		{
			name: "source model",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSource("model")
			},
		},
		{
			name: "source agent with final answer only",
			mutate: func(in *CaptureInput) {
				in.Outcome = OutcomeInput{
					Status:   OutcomeSuccess,
					Source:   OutcomeSource("agent"),
					Evidence: in.FinalAnswer,
				}
			},
		},
		{
			name: "empty status",
			mutate: func(in *CaptureInput) {
				in.Outcome.Status = ""
			},
		},
		{
			name: "human missing evidence",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceHuman
				in.Outcome.Evidence = ""
			},
		},
		{
			name: "human whitespace evidence",
			mutate: func(in *CaptureInput) {
				in.Outcome.Evidence = " \r\n\t "
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, withInput(tc.mutate))
			requireErrIs(t, err, ErrInvalidCapture)
			if err != nil {
				if strings.Contains(err.Error(), "All unit tests passed on CI") {
					t.Fatal("validation error echoed raw evidence")
				}
				if strings.Contains(err.Error(), "Fix build failure in parser") {
					t.Fatal("validation error echoed raw task summary")
				}
			}
		})
	}
}

func TestCaptureValidation_RequiresVerifierEvidenceAndID(t *testing.T) {
	invalid := []struct {
		name   string
		mutate func(*CaptureInput)
	}{
		{
			name: "verifier missing id",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceVerifier
				in.Outcome.VerifierID = ""
				in.Outcome.Evidence = "Verifier run passed"
			},
		},
		{
			name: "verifier empty evidence",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceVerifier
				in.Outcome.VerifierID = "verifier-1"
				in.Outcome.Evidence = ""
			},
		},
		{
			name: "verifier whitespace evidence",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceVerifier
				in.Outcome.VerifierID = "verifier-1"
				in.Outcome.Evidence = " \t\r\n "
			},
		},
		{
			name: "verifier id invalid characters",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceVerifier
				in.Outcome.VerifierID = "verifier id with spaces"
				in.Outcome.Evidence = "Verifier run passed"
			},
		},
		{
			name: "verifier id too long",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceVerifier
				in.Outcome.VerifierID = strings.Repeat("v", 129)
				in.Outcome.Evidence = "Verifier run passed"
			},
		},
		{
			name: "verifier version invalid characters",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceVerifier
				in.Outcome.VerifierID = "verifier-1"
				in.Outcome.VerifierVersion = "v 2"
				in.Outcome.Evidence = "Verifier run passed"
			},
		},
		{
			name: "human with verifier id",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceHuman
				in.Outcome.VerifierID = "verifier-1"
			},
		},
		{
			name: "human with verifier version",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceHuman
				in.Outcome.VerifierVersion = "v2"
			},
		},
		{
			name: "evidence exceeds 4096 bytes after normalization",
			mutate: func(in *CaptureInput) {
				in.Outcome.Evidence = strings.Repeat("a", 4097)
			},
		},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, withInput(tc.mutate))
			requireErrIs(t, err, ErrInvalidCapture)
		})
	}

	t.Run("verifier evidence with secret rejected", func(t *testing.T) {
		sentinels := loadSecretSentinels(t)
		auth := sentinels[0]
		in := withInput(func(in *CaptureInput) {
			in.Outcome.Source = OutcomeSourceVerifier
			in.Outcome.VerifierID = "verifier-1"
			in.Outcome.VerifierVersion = "v1"
			in.Outcome.Evidence = auth.Text
		})
		_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, NewSecretScanner(), in)
		requireErrIs(t, err, ErrSensitiveData)
		if err != nil && strings.Contains(err.Error(), auth.Text) {
			t.Fatal("validation error echoed secret evidence")
		}
	})

	t.Run("valid verifier outcome populates verified fields", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.Outcome.Source = OutcomeSourceVerifier
			in.Outcome.VerifierID = "verifier-1"
			in.Outcome.VerifierVersion = ""
			in.Outcome.Evidence = "tests passed"
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if rec.Outcome.Source != OutcomeSourceVerifier || rec.Outcome.VerifierID != "verifier-1" {
			t.Fatalf("unexpected verified outcome: %+v", rec.Outcome)
		}
		if rec.Outcome.VerifierVersion != "" {
			t.Fatalf("verifier_version = %q, want empty", rec.Outcome.VerifierVersion)
		}
		if rec.Outcome.EvidenceSHA256 != "068f867c954b3a3c289010d3b24cdf43f45355d55bcbf1f999ceff23da1c5852" {
			t.Fatalf("evidence_sha256 = %q, want known vector", rec.Outcome.EvidenceSHA256)
		}
		if rec.Outcome.EvidenceDigest != "tests passed" {
			t.Fatalf("evidence_digest = %q, want normalized evidence", rec.Outcome.EvidenceDigest)
		}
	})

	t.Run("valid verifier outcome with version", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.Outcome.Source = OutcomeSourceVerifier
			in.Outcome.VerifierID = "verifier-1"
			in.Outcome.VerifierVersion = "v2.1"
			in.Outcome.Evidence = "tests passed"
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if rec.Outcome.VerifierVersion != "v2.1" {
			t.Fatalf("verifier_version = %q, want v2.1", rec.Outcome.VerifierVersion)
		}
	})

	t.Run("evidence over raw limit that normalizes to 4096 bytes is accepted", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.Outcome.Evidence = strings.Repeat("a", 4096) + "\r\n\t "
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if len(rec.Outcome.EvidenceDigest) != 512 {
			t.Fatalf("evidence_digest length = %d, want 512", len(rec.Outcome.EvidenceDigest))
		}
		wantHash := expectedSHA256Hex([]byte(strings.Repeat("a", 4096)))
		if rec.Outcome.EvidenceSHA256 != wantHash {
			t.Fatalf("evidence_sha256 = %q, want %q", rec.Outcome.EvidenceSHA256, wantHash)
		}
	})
}

func TestSanitizer_RemovesForbiddenFieldsAndRejectsSecrets(t *testing.T) {
	t.Run("forbidden JSON fields are rejected and never echoed", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(map[string]any)
		}{
			{
				name: "reasoning_content",
				mutate: func(m map[string]any) {
					m["reasoning_content"] = "FORBIDDEN_MARKER_REASONING"
				},
			},
			{
				name: "tool_output",
				mutate: func(m map[string]any) {
					m["tool_output"] = "FORBIDDEN_MARKER_TOOL_OUTPUT"
				},
			},
			{
				name: "file_content",
				mutate: func(m map[string]any) {
					m["file_content"] = "FORBIDDEN_MARKER_FILE_CONTENT"
				},
			},
			{
				name: "env",
				mutate: func(m map[string]any) {
					m["env"] = map[string]any{"SECRET": "FORBIDDEN_MARKER_ENV"}
				},
			},
			{
				name: "outcome hidden_tests",
				mutate: func(m map[string]any) {
					m["outcome"].(map[string]any)["hidden_tests"] = "FORBIDDEN_MARKER_HIDDEN"
				},
			},
			{
				name: "tool step output",
				mutate: func(m map[string]any) {
					steps := m["tool_steps"].([]any)
					steps[0].(map[string]any)["output"] = "FORBIDDEN_MARKER_STDOUT"
				},
			},
			{
				name: "lesson reasoning",
				mutate: func(m map[string]any) {
					m["lesson"].(map[string]any)["reasoning"] = "FORBIDDEN_MARKER_LESSON"
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				m := captureInputMap(t, validInput())
				tc.mutate(m)
				_, err := DecodeCaptureInput(marshalJSON(t, m))
				requireErrIs(t, err, ErrInvalidCapture)
				if err != nil && strings.Contains(err.Error(), "FORBIDDEN_MARKER") {
					t.Fatal("decode error echoed forbidden field value")
				}
			})
		}
	})

	t.Run("controls removed, whitespace collapsed, absolute targets redacted", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.TaskSummary = "\u0000\u0007Fix\r\n\tbuild\u0001   failure"
			in.FinalAnswer = "line one\r\nline two\t\u0000 done"
			in.Lesson = &LessonInput{Kind: LessonCaution, Text: "use\ttabs\r\nsparingly"}
			in.ToolSteps = []ToolStepInput{
				{Tool: "read_file", Target: "/etc/passwd", OK: true},
				{Tool: "read_file", Target: `C:\Users\private\secret.txt`, OK: true},
				{Tool: "read_file", Target: "../../etc/shadow", OK: true},
			}
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if rec.TaskSummary != "Fix build failure" {
			t.Fatalf("task_summary = %q, want sanitized text", rec.TaskSummary)
		}
		if rec.FinalAnswerDigest != "line one line two done" {
			t.Fatalf("final_answer_digest = %q, want sanitized text", rec.FinalAnswerDigest)
		}
		if rec.Lesson == nil || rec.Lesson.Text != "use tabs sparingly" {
			t.Fatalf("lesson = %+v, want sanitized caution text", rec.Lesson)
		}
		for i, step := range rec.ToolSteps {
			if step.Target != "<redacted>" {
				t.Fatalf("tool_steps[%d].target = %q, want <redacted>", i, step.Target)
			}
		}
		encoded, err := EncodeCompactJSON(rec)
		requireNoError(t, err)
		for _, forbidden := range []string{"/etc/passwd", "Users\\private", "etc/shadow"} {
			if strings.Contains(string(encoded), forbidden) {
				t.Fatalf("record JSON contains redacted target fragment %q", forbidden)
			}
		}
	})

	t.Run("evidence is hashed and truncated, never persisted in full", func(t *testing.T) {
		tail := "tail-marker-not-persisted-9876543210"
		evidence := strings.Repeat("v", 512) + tail
		in := withInput(func(in *CaptureInput) {
			in.Outcome.Source = OutcomeSourceHuman
			in.Outcome.Evidence = evidence
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if rec.Outcome.EvidenceDigest != evidence[:512] {
			t.Fatalf("evidence_digest length/content mismatch")
		}
		if rec.Outcome.EvidenceSHA256 != expectedSHA256Hex([]byte(evidence)) {
			t.Fatalf("evidence_sha256 does not match full normalized evidence")
		}
		requireHex64(t, "evidence_sha256", rec.Outcome.EvidenceSHA256)
		encoded, err := EncodeCompactJSON(rec)
		requireNoError(t, err)
		jsonText := string(encoded)
		if strings.Contains(jsonText, evidence) {
			t.Fatal("record JSON contains full raw evidence")
		}
		if strings.Contains(jsonText, tail) {
			t.Fatal("record JSON contains evidence beyond the 512-byte digest window")
		}
		if !strings.Contains(jsonText, `"verifier_id":""`) || !strings.Contains(jsonText, `"verifier_version":""`) {
			t.Fatal("human verified outcome must still emit empty verifier_id and verifier_version")
		}
	})

	t.Run("invalid UTF-8 free text is converted to valid UTF-8", func(t *testing.T) {
		raw := string([]byte{0xff, 0xfe}) + "Fix build"
		in := withInput(func(in *CaptureInput) {
			in.TaskSummary = raw
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if !utf8.ValidString(rec.TaskSummary) {
			t.Fatalf("sanitized task_summary is not valid UTF-8: %q", rec.TaskSummary)
		}
		if !strings.Contains(rec.TaskSummary, "Fix build") {
			t.Fatalf("sanitized task_summary lost valid text: %q", rec.TaskSummary)
		}
	})

	t.Run("default scanner rejects secrets without echoing them", func(t *testing.T) {
		sentinels := loadSecretSentinels(t)
		auth := sentinels[0]
		in := withInput(func(in *CaptureInput) {
			in.Outcome.Evidence = auth.Text
		})
		_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, NewSecretScanner(), in)
		requireErrIs(t, err, ErrSensitiveData)
		if err != nil && strings.Contains(err.Error(), "FAKE_TEST_ONLY") {
			t.Fatal("validation error echoed sentinel secret")
		}
	})
}

func TestSanitizer_RejectsSecrets(t *testing.T) {
	sentinels := loadSecretSentinels(t)

	categories := map[string]bool{}
	for _, s := range sentinels {
		categories[s.Category] = true
	}
	for _, want := range []string{
		"authorization", "bearer", "cookie", "set_cookie", "pem",
		"cloud_token", "assignment", "url_userinfo", "hidden_test",
	} {
		if !categories[want] {
			t.Fatalf("fixture missing required category %q", want)
		}
	}

	scanner := NewSecretScanner()
	for _, benign := range []string{
		"Fix build failure in parser",
		"All unit tests passed on CI",
		"https://example.invalid/docs/guide",
		"Password reset flow updated",
		"token count was 42",
		"api_key rotation documented",
	} {
		if err := scanner.Validate(benign); err != nil {
			t.Fatalf("default scanner rejected benign text %q: %v", benign, err)
		}
	}

	fieldSetters := []struct {
		name string
		set  func(*CaptureInput, string)
	}{
		{
			name: "task_summary",
			set: func(in *CaptureInput, text string) {
				in.TaskSummary = text
			},
		},
		{
			name: "final_answer",
			set: func(in *CaptureInput, text string) {
				in.FinalAnswer = text
			},
		},
		{
			name: "evidence",
			set: func(in *CaptureInput, text string) {
				in.Outcome.Evidence = text
			},
		},
		{
			name: "lesson_text",
			set: func(in *CaptureInput, text string) {
				in.Lesson = &LessonInput{Kind: LessonCaution, Text: text}
			},
		},
		{
			name: "tool_target",
			set: func(in *CaptureInput, text string) {
				in.ToolSteps = []ToolStepInput{{Tool: "read_file", Target: text, OK: true}}
			},
		},
	}

	for _, s := range sentinels {
		t.Run(s.Name, func(t *testing.T) {
			if err := scanner.Validate(s.Text); !errors.Is(err, ErrSensitiveData) {
				t.Fatalf("default scanner did not reject fixture category %q", s.Category)
			}
			for _, field := range fieldSetters {
				in := withInput(func(in *CaptureInput) {
					field.set(in, s.Text)
				})
				_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, scanner, in)
				if !errors.Is(err, ErrSensitiveData) {
					t.Fatalf("field %s: error = %v, want ErrSensitiveData", field.name, err)
				}
				if err != nil && strings.Contains(err.Error(), "FAKE_TEST_ONLY") {
					t.Fatalf("field %s: error echoed sentinel secret", field.name)
				}
				encoded, encErr := json.Marshal(rec)
				if encErr == nil && strings.Contains(string(encoded), "FAKE_TEST_ONLY") {
					t.Fatalf("field %s: rejected record leaked sentinel", field.name)
				}
			}
		})
	}

	t.Run("scanner inspects raw input before normalization", func(t *testing.T) {
		raw := "raw\x00MARKER"
		scanner := &funcScanner{fn: func(text string) error {
			if strings.Contains(text, raw) {
				return ErrSensitiveData
			}
			return nil
		}}
		in := withInput(func(in *CaptureInput) {
			in.TaskSummary = raw
		})
		_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, scanner, in)
		requireErrIs(t, err, ErrSensitiveData)
		if !scanner.calledWith(raw) {
			t.Fatal("scanner was not invoked with the raw input text")
		}
	})

	t.Run("scanner inspects normalized text after sanitization", func(t *testing.T) {
		raw := "norm\x01alized-marker"
		normalized := "normalized-marker"
		scanner := &funcScanner{fn: func(text string) error {
			if strings.Contains(text, normalized) {
				return ErrSensitiveData
			}
			return nil
		}}
		in := withInput(func(in *CaptureInput) {
			in.TaskSummary = raw
		})
		_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, scanner, in)
		requireErrIs(t, err, ErrSensitiveData)
		if !scanner.calledWith(normalized) {
			t.Fatal("scanner was not invoked with the normalized text")
		}
	})

	t.Run("scanner failure fails closed without echoing input or scanner detail", func(t *testing.T) {
		scanner := &funcScanner{fn: func(string) error {
			return errors.New("simulated scanner outage detail")
		}}
		in := withInput(func(in *CaptureInput) {
			in.TaskSummary = "SENSITIVE_MARKER_SHOULD_NOT_ECHO"
		})
		_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, scanner, in)
		requireErrIs(t, err, ErrSensitiveData)
		if err != nil {
			if strings.Contains(err.Error(), "SENSITIVE_MARKER_SHOULD_NOT_ECHO") {
				t.Fatal("error echoed input text")
			}
			if strings.Contains(err.Error(), "simulated scanner outage detail") {
				t.Fatal("error leaked underlying scanner error detail")
			}
		}
	})

	t.Run("nil scanner uses production default and rejects fixture secret", func(t *testing.T) {
		auth := sentinels[0]
		in := withInput(func(in *CaptureInput) {
			in.FinalAnswer = auth.Text
		})
		_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, nil, in)
		requireErrIs(t, err, ErrSensitiveData)
	})
}

func hashVectorRecord() Record {
	return Record{
		SchemaVersion:     1,
		ID:                "exp_ffffffffffffffffffffffffffffffff",
		ProjectIDHash:     "f74a599f37f01da097f53e84c721eb6bce74279cfb5224cd6af161536f4ad417",
		CreatedAt:         fixedNow,
		ExpiresAt:         fixedNow.Add(30 * 24 * time.Hour),
		TaskClass:         "bugfix",
		TaskSummary:       "Fix build",
		FinalAnswerDigest: "Fixed",
		Tags:              []string{"go", "build"},
		TurnCount:         2,
		ToolSteps: []ToolStep{
			{Tool: "read_file", Target: "src/main.go", OK: true},
		},
		FailureCodes: []ErrorCode{},
		Source: SourceRef{
			SessionID:        "session-ignored",
			MessageStart:     1,
			MessageEnd:       2,
			Model:            "model-ignored",
			PromptVersion:    "prompt-ignored",
			EvolutionVersion: "evo-ignored",
		},
		Outcome: VerifiedOutcome{
			Status:          OutcomeSuccess,
			Source:          OutcomeSourceHuman,
			EvidenceSHA256:  "068f867c954b3a3c289010d3b24cdf43f45355d55bcbf1f999ceff23da1c5852",
			EvidenceDigest:  "tests passed",
			VerifierID:      "",
			VerifierVersion: "",
		},
		Lesson:        nil,
		ContentSHA256: "ignored",
	}
}

func TestCanonicalHash_IsStable(t *testing.T) {
	const (
		wantProjectHash = "f74a599f37f01da097f53e84c721eb6bce74279cfb5224cd6af161536f4ad417"
		wantRecordID    = "exp_312f05cf901da02d4b8e65275c2e1bf7"
		wantContentHash = "be0f23662e7dbefef15f362f01f09beb2d22ff865284d2571b9c1c5e8f502613"
	)

	t.Run("project hash follows contract formula", func(t *testing.T) {
		got := HashProjectID("project-alpha")
		if got != wantProjectHash {
			t.Fatalf("HashProjectID = %q, want %q", got, wantProjectHash)
		}
		if HashProjectID("project-alpha") != got {
			t.Fatal("HashProjectID is not deterministic")
		}
		if HashProjectID("project-beta") == got {
			t.Fatal("HashProjectID did not change with project ID")
		}
		requireHex64(t, "HashProjectID", got)
	})

	t.Run("record id follows contract formula", func(t *testing.T) {
		got := ComputeRecordID(wantProjectHash, "evt_test_0001")
		if got != wantRecordID {
			t.Fatalf("ComputeRecordID = %q, want %q", got, wantRecordID)
		}
		if !testRecordIDRe.MatchString(got) {
			t.Fatalf("ComputeRecordID = %q, want exp_ plus 32 lowercase hex", got)
		}
		if ComputeRecordID(wantProjectHash, "evt_test_0002") == got {
			t.Fatal("ComputeRecordID did not change with event ID")
		}
	})

	t.Run("content hash follows semantic field list and ignores non-semantic fields", func(t *testing.T) {
		r := hashVectorRecord()
		got := ComputeContentHash(r)
		if got != wantContentHash {
			t.Fatalf("ComputeContentHash = %q, want %q", got, wantContentHash)
		}
		requireHex64(t, "ComputeContentHash", got)
		if ComputeContentHash(r) != got {
			t.Fatal("ComputeContentHash is not deterministic")
		}

		ignored := r
		ignored.ID = "exp_00000000000000000000000000000000"
		ignored.CreatedAt = fixedNow.Add(72 * time.Hour)
		ignored.ExpiresAt = fixedNow.Add(90 * 24 * time.Hour)
		ignored.Source = SourceRef{SessionID: "other-session", MessageStart: 9, MessageEnd: 99, Model: "other-model", PromptVersion: "p2", EvolutionVersion: "e2"}
		ignored.ContentSHA256 = "other-content-hash"
		if ComputeContentHash(ignored) != got {
			t.Fatal("content hash changed when only id/time/source/content_sha256 changed")
		}

		reordered := r
		reordered.Tags = []string{"build", "go"}
		if ComputeContentHash(reordered) != got {
			t.Fatal("content hash depends on tag input order instead of sorted tags")
		}

		nilFailure := r
		nilFailure.FailureCodes = nil
		if ComputeContentHash(nilFailure) != got {
			t.Fatal("content hash treats nil and empty failure_codes differently")
		}

		changedSummary := r
		changedSummary.TaskSummary = "Fix build differently"
		if ComputeContentHash(changedSummary) == got {
			t.Fatal("content hash did not change when task_summary changed")
		}

		changedSchema := r
		changedSchema.SchemaVersion = 2
		if ComputeContentHash(changedSchema) == got {
			t.Fatal("content hash did not change when schema_version changed")
		}

		withLesson := r
		withLesson.Lesson = &Lesson{Kind: LessonCaution, Text: "Be careful"}
		if ComputeContentHash(withLesson) == got {
			t.Fatal("content hash did not change when lesson changed")
		}

		stepsAB := r
		stepsAB.ToolSteps = []ToolStep{
			{Tool: "read_file", Target: "a.go", OK: true},
			{Tool: "read_file", Target: "b.go", OK: true},
		}
		stepsBA := r
		stepsBA.ToolSteps = []ToolStep{
			{Tool: "read_file", Target: "b.go", OK: true},
			{Tool: "read_file", Target: "a.go", OK: true},
		}
		if ComputeContentHash(stepsAB) == ComputeContentHash(stepsBA) {
			t.Fatal("content hash did not preserve tool_steps order")
		}
	})

	t.Run("canonical JSON helpers produce stable lowercase SHA-256", func(t *testing.T) {
		v := map[string]any{"b": 2, "a": "x"}
		first, err := EncodeCompactJSON(v)
		requireNoError(t, err)
		second, err := EncodeCompactJSON(v)
		requireNoError(t, err)
		if string(first) != string(second) {
			t.Fatalf("EncodeCompactJSON is not deterministic: %s vs %s", first, second)
		}
		if string(first) != `{"a":"x","b":2}` {
			t.Fatalf("EncodeCompactJSON = %s, want compact sorted-key JSON", first)
		}
		hash, err := CanonicalJSONHash(v)
		requireNoError(t, err)
		if hash != expectedSHA256Hex(first) {
			t.Fatalf("CanonicalJSONHash = %q, want %q", hash, expectedSHA256Hex(first))
		}
		requireHex64(t, "CanonicalJSONHash", hash)
		if SHA256Hex([]byte("abc")) != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
			t.Fatalf("SHA256Hex(abc) vector mismatch")
		}
		requireHex64(t, "SHA256Hex", SHA256Hex([]byte("abc")))
	})
}

func TestStrictJSON_RejectsUnknownAndTrailingData(t *testing.T) {
	validCaptureJSON := marshalJSON(t, validInput())

	t.Run("unknown capture fields rejected at every level", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(map[string]any)
		}{
			{
				name: "top level",
				mutate: func(m map[string]any) {
					m["unexpected"] = "STRICT_UNKNOWN_MARKER"
				},
			},
			{
				name: "outcome level",
				mutate: func(m map[string]any) {
					m["outcome"].(map[string]any)["unexpected"] = "STRICT_UNKNOWN_MARKER"
				},
			},
			{
				name: "tool step level",
				mutate: func(m map[string]any) {
					m["tool_steps"].([]any)[0].(map[string]any)["unexpected"] = "STRICT_UNKNOWN_MARKER"
				},
			},
			{
				name: "lesson level",
				mutate: func(m map[string]any) {
					m["lesson"].(map[string]any)["unexpected"] = "STRICT_UNKNOWN_MARKER"
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				m := captureInputMap(t, validInput())
				tc.mutate(m)
				_, err := DecodeCaptureInput(marshalJSON(t, m))
				requireErrIs(t, err, ErrInvalidCapture)
				if err != nil && strings.Contains(err.Error(), "STRICT_UNKNOWN_MARKER") {
					t.Fatal("decode error echoed unknown field value")
				}
			})
		}
	})

	t.Run("trailing data rejected for capture input", func(t *testing.T) {
		for _, suffix := range []string{"{}", ` {"extra":1}`, "garbage", "[]", "0"} {
			data := append(append([]byte{}, validCaptureJSON...), []byte(suffix)...)
			_, err := DecodeCaptureInput(data)
			requireErrIs(t, err, ErrInvalidCapture)
		}
	})

	t.Run("malformed or non-object capture JSON rejected", func(t *testing.T) {
		for _, raw := range []string{"{", "", "null", "[]", `"string"`, "123", "true"} {
			_, err := DecodeCaptureInput([]byte(raw))
			requireErrIs(t, err, ErrInvalidCapture)
		}
	})

	t.Run("valid capture JSON with surrounding whitespace accepted", func(t *testing.T) {
		data := append([]byte(" \n\t"), append(append([]byte{}, validCaptureJSON...), []byte(" \r\n")...)...)
		got, err := DecodeCaptureInput(data)
		requireNoError(t, err)
		if got.TaskClass != "bugfix" || got.SessionID != "session-001" {
			t.Fatalf("decoded capture input mismatch: %+v", got)
		}
	})

	t.Run("query decoding rejects unknown and trailing data", func(t *testing.T) {
		validQuery := []byte(`{"project_id":"project-alpha","task_class":"bugfix","tags":["go"],"query":"build"}`)
		q, err := DecodeQuery(validQuery)
		requireNoError(t, err)
		if q.ProjectID != "project-alpha" || q.TaskClass != "bugfix" || !sameStrings(q.Tags, []string{"go"}) || q.Query != "build" {
			t.Fatalf("decoded query mismatch: %+v", q)
		}
		_, err = DecodeQuery([]byte(`{"project_id":"project-alpha","unexpected":1}`))
		requireErrIs(t, err, ErrInvalidQuery)
		_, err = DecodeQuery(append(append([]byte{}, validQuery...), []byte(" {}")...))
		requireErrIs(t, err, ErrInvalidQuery)
	})

	t.Run("record and event decoding reject unknown fields and trailing data", func(t *testing.T) {
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, validInput())
		requireNoError(t, err)

		recMap := map[string]any{}
		requireNoError(t, json.Unmarshal(marshalJSON(t, rec), &recMap))
		recMap["unexpected"] = "STRICT_UNKNOWN_MARKER"
		_, err = DecodeRecord(marshalJSON(t, recMap))
		requireErrIs(t, err, ErrCorruptStore)

		recBytes := marshalJSON(t, rec)
		_, err = DecodeRecord(append(append([]byte{}, recBytes...), []byte(" {}")...))
		requireErrIs(t, err, ErrCorruptStore)

		event := buildRecordedEvent(t, rec, "evt_test_0001")
		eventBytes, err := EncodeCompactJSON(event)
		requireNoError(t, err)
		eventMap := map[string]any{}
		requireNoError(t, json.Unmarshal(eventBytes, &eventMap))
		eventMap["unexpected"] = "STRICT_UNKNOWN_MARKER"
		_, err = DecodeEvent(marshalJSON(t, eventMap))
		requireErrIs(t, err, ErrCorruptStore)

		payloadMap := map[string]any{}
		requireNoError(t, json.Unmarshal(eventBytes, &payloadMap))
		payloadMap["payload"].(map[string]any)["unexpected"] = "STRICT_UNKNOWN_MARKER"
		_, err = DecodeEvent(marshalJSON(t, payloadMap))
		requireErrIs(t, err, ErrCorruptStore)

		recordUnknownMap := map[string]any{}
		requireNoError(t, json.Unmarshal(eventBytes, &recordUnknownMap))
		recordUnknownMap["payload"].(map[string]any)["record"].(map[string]any)["unexpected"] = "STRICT_UNKNOWN_MARKER"
		_, err = DecodeEvent(marshalJSON(t, recordUnknownMap))
		requireErrIs(t, err, ErrCorruptStore)

		_, err = DecodeEvent(append(append([]byte{}, eventBytes...), []byte(" []")...))
		requireErrIs(t, err, ErrCorruptStore)
	})
}

// ---------------------------------------------------------------------------
// Additional L1-01 validation coverage
// ---------------------------------------------------------------------------

func TestCaptureValidation_FieldRulesAndNormalization(t *testing.T) {
	invalid := []struct {
		name   string
		mutate func(*CaptureInput)
	}{
		{"unknown outcome status", func(in *CaptureInput) { in.Outcome.Status = OutcomeStatus("passed") }},
		{"unknown outcome source", func(in *CaptureInput) { in.Outcome.Source = OutcomeSource("admin") }},
		{"unknown lesson kind", func(in *CaptureInput) { in.Lesson.Kind = LessonKind("tip") }},
		{"unknown tool error code", func(in *CaptureInput) {
			in.ToolSteps[1].OK = false
			in.ToolSteps[1].ErrorCode = ErrorCode("mystery")
		}},
		{"failure with advice lesson", func(in *CaptureInput) {
			in.Outcome.Status = OutcomeFailure
			in.Lesson = &LessonInput{Kind: LessonAdvice, Text: "Try harder."}
		}},
		{"empty task class", func(in *CaptureInput) { in.TaskClass = "" }},
		{"uppercase task class", func(in *CaptureInput) { in.TaskClass = "Bugfix" }},
		{"overlong task class", func(in *CaptureInput) { in.TaskClass = strings.Repeat("a", 65) }},
		{"empty task summary", func(in *CaptureInput) { in.TaskSummary = "" }},
		{"whitespace task summary", func(in *CaptureInput) { in.TaskSummary = " \r\n\t " }},
		{"too many tags", func(in *CaptureInput) {
			in.Tags = []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8", "t9", "t10"}
		}},
		{"invalid tag uppercase", func(in *CaptureInput) { in.Tags = []string{"Go"} }},
		{"invalid tag leading dash", func(in *CaptureInput) { in.Tags = []string{"-go"} }},
		{"overlong tag", func(in *CaptureInput) { in.Tags = []string{strings.Repeat("a", 33)} }},
		{"too many failure codes", func(in *CaptureInput) {
			codes := make([]ErrorCode, 0, 17)
			for i := 0; i < 17; i++ {
				codes = append(codes, ErrorOther)
			}
			in.FailureCodes = codes
		}},
		{"unknown failure code", func(in *CaptureInput) { in.FailureCodes = []ErrorCode{"mystery"} }},
		{"negative turn count", func(in *CaptureInput) { in.TurnCount = -1 }},
		{"oversized turn count", func(in *CaptureInput) { in.TurnCount = 100001 }},
		{"negative message start", func(in *CaptureInput) { in.MessageStart = -1 }},
		{"negative message end", func(in *CaptureInput) { in.MessageEnd = -1 }},
		{"message start after end", func(in *CaptureInput) { in.MessageStart = 5; in.MessageEnd = 4 }},
		{"empty session id", func(in *CaptureInput) { in.SessionID = "" }},
		{"invalid session id", func(in *CaptureInput) { in.SessionID = "bad id" }},
		{"overlong session id", func(in *CaptureInput) { in.SessionID = strings.Repeat("s", 129) }},
		{"empty model", func(in *CaptureInput) { in.Model = "" }},
		{"invalid model", func(in *CaptureInput) { in.Model = "bad model" }},
		{"overlong model", func(in *CaptureInput) { in.Model = strings.Repeat("m", 129) }},
		{"invalid prompt version", func(in *CaptureInput) { in.PromptVersion = "v 1" }},
		{"overlong prompt version", func(in *CaptureInput) { in.PromptVersion = strings.Repeat("p", 129) }},
		{"invalid evolution version", func(in *CaptureInput) { in.EvolutionVersion = "evo 1" }},
		{"overlong evolution version", func(in *CaptureInput) { in.EvolutionVersion = strings.Repeat("e", 129) }},
		{"invalid event id", func(in *CaptureInput) { in.EventID = "bad/event" }},
		{"overlong event id", func(in *CaptureInput) { in.EventID = strings.Repeat("e", 97) }},
		{"empty lesson text", func(in *CaptureInput) { in.Lesson = &LessonInput{Kind: LessonCaution, Text: ""} }},
		{"whitespace lesson text", func(in *CaptureInput) { in.Lesson = &LessonInput{Kind: LessonCaution, Text: " \t\r\n"} }},
		{"too many tool steps", func(in *CaptureInput) {
			steps := make([]ToolStepInput, 0, 65)
			for i := 0; i < 65; i++ {
				steps = append(steps, ToolStepInput{Tool: "read_file", Target: "a.go", OK: true})
			}
			in.ToolSteps = steps
		}},
		{"invalid tool name uppercase", func(in *CaptureInput) { in.ToolSteps[0].Tool = "Read_File" }},
		{"invalid tool name leading digit", func(in *CaptureInput) { in.ToolSteps[0].Tool = "1tool" }},
		{"invalid tool name hyphen", func(in *CaptureInput) { in.ToolSteps[0].Tool = "read-file" }},
		{"overlong tool name", func(in *CaptureInput) { in.ToolSteps[0].Tool = "t" + strings.Repeat("a", 64) }},
		{"ok step with error code", func(in *CaptureInput) {
			in.ToolSteps[0].OK = true
			in.ToolSteps[0].ErrorCode = ErrorOther
		}},
		{"failed step without error code", func(in *CaptureInput) {
			in.ToolSteps[1].OK = false
			in.ToolSteps[1].ErrorCode = ""
		}},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, withInput(tc.mutate))
			requireErrIs(t, err, ErrInvalidCapture)
		})
	}

	t.Run("enum validators reject unknown values", func(t *testing.T) {
		if !isValidOutcomeStatus(OutcomeSuccess) || !isValidOutcomeStatus(OutcomeFailure) || isValidOutcomeStatus("passed") || isValidOutcomeStatus("") {
			t.Fatal("isValidOutcomeStatus mismatch")
		}
		if !isValidOutcomeSource(OutcomeSourceHuman) || !isValidOutcomeSource(OutcomeSourceVerifier) || isValidOutcomeSource("agent") || isValidOutcomeSource("model") {
			t.Fatal("isValidOutcomeSource mismatch")
		}
		if !isValidLessonKind(LessonAdvice) || !isValidLessonKind(LessonCaution) || isValidLessonKind("tip") {
			t.Fatal("isValidLessonKind mismatch")
		}
		if !isValidErrorCode(ErrorBuildFailed) || !isValidErrorCode(ErrorTestFailed) || !isValidErrorCode(ErrorRuntime) ||
			!isValidErrorCode(ErrorTool) || !isValidErrorCode(ErrorPermissionDenied) || !isValidErrorCode(ErrorTimeout) ||
			!isValidErrorCode(ErrorVerificationFailed) || !isValidErrorCode(ErrorUserRejected) || !isValidErrorCode(ErrorOther) ||
			isValidErrorCode("mystery") || isValidErrorCode("") {
			t.Fatal("isValidErrorCode mismatch")
		}
		if !isValidRetireReason(RetireUserRequest) || !isValidRetireReason(RetireIncorrect) || !isValidRetireReason(RetireSensitive) ||
			!isValidRetireReason(RetirePolicy) || !isValidRetireReason(RetireOther) || isValidRetireReason("mystery") {
			t.Fatal("isValidRetireReason mismatch")
		}
		if !isValidActor(ActorHuman) || !isValidActor(ActorOperator) || isValidActor("robot") {
			t.Fatal("isValidActor mismatch")
		}
	})

	t.Run("tags and failure codes are deduped and sorted", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.Tags = []string{"zeta", "alpha", "beta", "alpha"}
			in.FailureCodes = []ErrorCode{ErrorTimeout, ErrorBuildFailed, ErrorTimeout, ErrorRuntime}
		})
		got, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		wantTags := []string{"alpha", "beta", "zeta"}
		if !sameStrings(got.Tags, wantTags) || !sameStrings(rec.Tags, wantTags) {
			t.Fatalf("tags = %v / %v, want %v", got.Tags, rec.Tags, wantTags)
		}
		wantCodes := []ErrorCode{ErrorBuildFailed, ErrorRuntime, ErrorTimeout}
		if len(got.FailureCodes) != len(wantCodes) || len(rec.FailureCodes) != len(wantCodes) {
			t.Fatalf("failure codes = %v / %v, want %v", got.FailureCodes, rec.FailureCodes, wantCodes)
		}
		for i := range wantCodes {
			if got.FailureCodes[i] != wantCodes[i] || rec.FailureCodes[i] != wantCodes[i] {
				t.Fatalf("failure codes = %v / %v, want %v", got.FailureCodes, rec.FailureCodes, wantCodes)
			}
		}
	})

	t.Run("boundary values accepted", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.EventID = strings.Repeat("e", 96)
			in.TurnCount = 100000
			in.MessageStart = 0
			in.MessageEnd = 0
			in.Model = "org/model:v1@abc+win-x"
			in.PromptVersion = "v1.2.3+build@host"
			in.EvolutionVersion = "evo:1/2@x"
			in.Tags = []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8", "t9"}
			in.ToolSteps = make([]ToolStepInput, 0, 64)
			for i := 0; i < 64; i++ {
				in.ToolSteps = append(in.ToolSteps, ToolStepInput{Tool: "read_file", Target: "a.go", OK: true})
			}
			codes := make([]ErrorCode, 0, 16)
			for i := 0; i < 16; i++ {
				codes = append(codes, ErrorOther)
			}
			in.FailureCodes = codes
			in.Lesson = nil
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if rec.TurnCount != 100000 || len(rec.ToolSteps) != 64 || len(rec.FailureCodes) != 1 {
			t.Fatalf("unexpected boundary record: turn=%d steps=%d codes=%d", rec.TurnCount, len(rec.ToolSteps), len(rec.FailureCodes))
		}
	})

	t.Run("zero turn count and failure with caution lesson are accepted", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.TurnCount = 0
			in.Outcome.Status = OutcomeFailure
			in.FailureCodes = []ErrorCode{ErrorBuildFailed}
			in.Lesson = &LessonInput{Kind: LessonCaution, Text: "Check generated files before building."}
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if rec.Outcome.Status != OutcomeFailure || rec.Lesson == nil || rec.Lesson.Kind != LessonCaution {
			t.Fatalf("unexpected failure/caution record: outcome=%+v lesson=%+v", rec.Outcome, rec.Lesson)
		}
	})

	t.Run("empty event id is generated from injected generator", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.EventID = ""
		})
		ids := &fixedIDGen{}
		got, rec, err := ValidateCaptureInput(testConfig(), fixedNow, ids, allowAllScanner{}, in)
		requireNoError(t, err)
		if got.EventID != "evt_id0001" {
			t.Fatalf("generated event_id = %q, want evt_id0001", got.EventID)
		}
		if rec.ID != ComputeRecordID(rec.ProjectIDHash, "evt_id0001") {
			t.Fatalf("record id %q not derived from generated event id", rec.ID)
		}
	})

	t.Run("failed step with other error code accepted", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.ToolSteps[1].OK = false
			in.ToolSteps[1].ErrorCode = ErrorOther
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if rec.ToolSteps[1].OK || rec.ToolSteps[1].ErrorCode != ErrorOther {
			t.Fatalf("unexpected tool step: %+v", rec.ToolSteps[1])
		}
	})
}

func TestCaptureValidation_ToolTargetsAndUTF8Truncation(t *testing.T) {
	t.Run("tool targets are normalized or redacted", func(t *testing.T) {
		cases := []struct {
			raw  string
			want string
		}{
			{"<redacted>", "<redacted>"},
			{"<none>", "<none>"},
			{"<workspace>", "<workspace>"},
			{"src/main.go", "src/main.go"},
			{`src\main.go`, "src/main.go"},
			{`src\lib\file.go`, "src/lib/file.go"},
			{"./src//main.go", "src/main.go"},
			{"a/b/c", "a/b/c"},
			{"", "<redacted>"},
			{"/etc/passwd", "<redacted>"},
			{`\etc\passwd`, "<redacted>"},
			{`C:\Users\private\secret.txt`, "<redacted>"},
			{"c:/Users/private/secret.txt", "<redacted>"},
			{`\\server\share\file`, "<redacted>"},
			{"../secret", "<redacted>"},
			{"a/../../b", "<redacted>"},
			{"a/../b", "<redacted>"},
			{`..\secret`, "<redacted>"},
			{"https://example.invalid/x", "<redacted>"},
			{"ftp://host/x", "<redacted>"},
			{"http:example", "<redacted>"},
			{"~/.ssh/id_rsa", "<redacted>"},
			{strings.Repeat("a/", 130) + "file", "<redacted>"},
			{"<script>alert(1)</script>", "<redacted>"},
			{"file\x00name", "<redacted>"},
			{"file\x01name", "<redacted>"},
		}
		for _, tc := range cases {
			in := withInput(func(in *CaptureInput) {
				in.ToolSteps = []ToolStepInput{{Tool: "read_file", Target: tc.raw, OK: true}}
			})
			got, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
			requireNoError(t, err)
			if got.ToolSteps[0].Target != tc.want || rec.ToolSteps[0].Target != tc.want {
				t.Fatalf("target %q normalized to %q / %q, want %q", tc.raw, got.ToolSteps[0].Target, rec.ToolSteps[0].Target, tc.want)
			}
		}
	})

	t.Run("over-limit utf8 text truncates on rune boundaries", func(t *testing.T) {
		t.Run("task summary 3-byte runes", func(t *testing.T) {
			in := withInput(func(in *CaptureInput) {
				in.TaskSummary = strings.Repeat("界", 200) // 600 bytes
			})
			got, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
			requireNoError(t, err)
			want := strings.Repeat("界", 170) // 510 bytes
			if got.TaskSummary != want || rec.TaskSummary != want {
				t.Fatalf("task_summary truncated length = %d / %d, want %d", len(got.TaskSummary), len(rec.TaskSummary), len(want))
			}
			if len(rec.TaskSummary) > 512 || !utf8.ValidString(rec.TaskSummary) {
				t.Fatalf("task_summary invalid after truncation: bytes=%d valid=%v", len(rec.TaskSummary), utf8.ValidString(rec.TaskSummary))
			}
		})

		t.Run("task summary boundary leaves partial rune behind", func(t *testing.T) {
			in := withInput(func(in *CaptureInput) {
				in.TaskSummary = strings.Repeat("a", 511) + "界"
			})
			_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
			requireNoError(t, err)
			want := strings.Repeat("a", 511)
			if rec.TaskSummary != want {
				t.Fatalf("task_summary = %q (len %d), want 511 ascii bytes", rec.TaskSummary, len(rec.TaskSummary))
			}
			if !utf8.ValidString(rec.TaskSummary) {
				t.Fatal("task_summary is not valid UTF-8")
			}
		})

		t.Run("final answer 2-byte and 4-byte runes", func(t *testing.T) {
			in := withInput(func(in *CaptureInput) {
				in.FinalAnswer = strings.Repeat("é", 1024) + "😀" // 2048 + 4 bytes
			})
			_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
			requireNoError(t, err)
			want := strings.Repeat("é", 1024)
			if rec.FinalAnswerDigest != want || len(rec.FinalAnswerDigest) != 2048 || !utf8.ValidString(rec.FinalAnswerDigest) {
				t.Fatalf("final_answer_digest truncated length = %d, valid=%v, want 2048", len(rec.FinalAnswerDigest), utf8.ValidString(rec.FinalAnswerDigest))
			}
		})

		t.Run("lesson text 3-byte runes", func(t *testing.T) {
			in := withInput(func(in *CaptureInput) {
				in.Lesson = &LessonInput{Kind: LessonCaution, Text: strings.Repeat("界", 200)}
			})
			_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
			requireNoError(t, err)
			want := strings.Repeat("界", 170)
			if rec.Lesson == nil || rec.Lesson.Text != want || !utf8.ValidString(rec.Lesson.Text) {
				t.Fatalf("lesson text truncation mismatch (len %d)", func() int {
					if rec.Lesson == nil {
						return -1
					}
					return len(rec.Lesson.Text)
				}())
			}
		})
	})

	t.Run("control characters removed and whitespace collapsed", func(t *testing.T) {
		in := withInput(func(in *CaptureInput) {
			in.TaskSummary = "a\u0001b\u007fc\u0085d\r\n\t e   f"
		})
		_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
		requireNoError(t, err)
		if rec.TaskSummary != "abcd e f" {
			t.Fatalf("task_summary = %q, want %q", rec.TaskSummary, "abcd e f")
		}
	})
}

func TestCaptureValidation_RecordMetadata(t *testing.T) {
	cfg := testConfig()
	got, rec, err := ValidateCaptureInput(cfg, fixedNow, &fixedIDGen{}, allowAllScanner{}, validInput())
	requireNoError(t, err)

	const (
		wantProjectHash = "f74a599f37f01da097f53e84c721eb6bce74279cfb5224cd6af161536f4ad417"
		wantRecordID    = "exp_312f05cf901da02d4b8e65275c2e1bf7"
	)

	if got.EventID != "evt_test_0001" || got.TaskClass != "bugfix" {
		t.Fatalf("normalized input mismatch: %+v", got)
	}
	if rec.SchemaVersion != 1 {
		t.Fatalf("schema_version = %d, want 1", rec.SchemaVersion)
	}
	if rec.ID != wantRecordID || !testRecordIDRe.MatchString(rec.ID) {
		t.Fatalf("record id = %q, want %q", rec.ID, wantRecordID)
	}
	if rec.ProjectIDHash != wantProjectHash {
		t.Fatalf("project_id_sha256 = %q, want %q", rec.ProjectIDHash, wantProjectHash)
	}
	if !rec.CreatedAt.Equal(fixedNow) || rec.CreatedAt.Location() != time.UTC {
		t.Fatalf("created_at = %v (loc %v), want UTC fixedNow", rec.CreatedAt, rec.CreatedAt.Location())
	}
	if !rec.ExpiresAt.Equal(fixedNow.Add(30*24*time.Hour)) || rec.ExpiresAt.Location() != time.UTC {
		t.Fatalf("expires_at = %v, want fixedNow+30d UTC", rec.ExpiresAt)
	}
	if rec.TaskClass != "bugfix" || rec.TaskSummary != "Fix build failure in parser" {
		t.Fatalf("task fields mismatch: class=%q summary=%q", rec.TaskClass, rec.TaskSummary)
	}
	if rec.FinalAnswerDigest != "Fixed the parser and added tests." {
		t.Fatalf("final_answer_digest = %q", rec.FinalAnswerDigest)
	}
	if !sameStrings(rec.Tags, []string{"build", "go"}) {
		t.Fatalf("tags = %v, want sorted [build go]", rec.Tags)
	}
	if rec.TurnCount != 4 || len(rec.ToolSteps) != 2 {
		t.Fatalf("turn/tool data mismatch: turn=%d steps=%d", rec.TurnCount, len(rec.ToolSteps))
	}
	if rec.ToolSteps[0].Target != "src/parser.go" || rec.ToolSteps[1].Target != "<workspace>" {
		t.Fatalf("tool targets mismatch: %+v", rec.ToolSteps)
	}
	if len(rec.FailureCodes) != 1 || rec.FailureCodes[0] != ErrorTestFailed {
		t.Fatalf("failure_codes = %v, want [test_failed]", rec.FailureCodes)
	}
	wantSource := SourceRef{
		SessionID:        "session-001",
		MessageStart:     1,
		MessageEnd:       12,
		Model:            "deepseek-v4-flash",
		PromptVersion:    "prompt-v1",
		EvolutionVersion: "evo-v1",
	}
	if rec.Source != wantSource {
		t.Fatalf("source = %+v, want %+v", rec.Source, wantSource)
	}
	if rec.Outcome.Status != OutcomeSuccess || rec.Outcome.Source != OutcomeSourceHuman {
		t.Fatalf("outcome = %+v", rec.Outcome)
	}
	if rec.Outcome.EvidenceSHA256 != expectedSHA256Hex([]byte("All unit tests passed on CI")) {
		t.Fatalf("evidence_sha256 mismatch")
	}
	if rec.Outcome.EvidenceDigest != "All unit tests passed on CI" {
		t.Fatalf("evidence_digest = %q", rec.Outcome.EvidenceDigest)
	}
	if rec.Outcome.VerifierID != "" || rec.Outcome.VerifierVersion != "" {
		t.Fatalf("human outcome verifier fields must be empty: %+v", rec.Outcome)
	}
	if rec.Lesson == nil || rec.Lesson.Kind != LessonAdvice || rec.Lesson.Text != "Run go test before submitting." {
		t.Fatalf("lesson = %+v", rec.Lesson)
	}
	requireHex64(t, "content_sha256", rec.ContentSHA256)
	if rec.ContentSHA256 != ComputeContentHash(rec) {
		t.Fatalf("content_sha256 = %q does not match ComputeContentHash", rec.ContentSHA256)
	}

	t.Run("non-UTC clock is normalized to UTC", func(t *testing.T) {
		zone := time.FixedZone("UTC+8", 8*3600)
		now := time.Date(2026, 12, 24, 16, 30, 45, 123456789, zone)
		_, rec, err := ValidateCaptureInput(cfg, now, &fixedIDGen{}, allowAllScanner{}, validInput())
		requireNoError(t, err)
		if rec.CreatedAt.Location() != time.UTC || !rec.CreatedAt.Equal(now) {
			t.Fatalf("created_at = %v (loc %v), want UTC instant of now", rec.CreatedAt, rec.CreatedAt.Location())
		}
		if rec.ExpiresAt.Location() != time.UTC || !rec.ExpiresAt.Equal(now.Add(30*24*time.Hour)) {
			t.Fatalf("expires_at = %v, want UTC now+30d", rec.ExpiresAt)
		}
	})

	t.Run("retention config changes expiry and zero uses default", func(t *testing.T) {
		cfg7 := cfg
		cfg7.RetentionDays = 7
		_, rec7, err := ValidateCaptureInput(cfg7, fixedNow, &fixedIDGen{}, allowAllScanner{}, validInput())
		requireNoError(t, err)
		if !rec7.ExpiresAt.Equal(fixedNow.Add(7 * 24 * time.Hour)) {
			t.Fatalf("expires_at = %v, want fixedNow+7d", rec7.ExpiresAt)
		}
		cfg0 := cfg
		cfg0.RetentionDays = 0
		_, rec0, err := ValidateCaptureInput(cfg0, fixedNow, &fixedIDGen{}, allowAllScanner{}, validInput())
		requireNoError(t, err)
		if !rec0.ExpiresAt.Equal(fixedNow.Add(30 * 24 * time.Hour)) {
			t.Fatalf("expires_at with zero retention = %v, want fixedNow+30d", rec0.ExpiresAt)
		}
	})

	t.Run("invalid capture config rejected", func(t *testing.T) {
		badRetention := cfg
		badRetention.RetentionDays = 366
		_, _, err := ValidateCaptureInput(badRetention, fixedNow, &fixedIDGen{}, allowAllScanner{}, validInput())
		requireErrIs(t, err, ErrInvalidConfig)

		badProject := cfg
		badProject.ProjectID = "*"
		_, _, err = ValidateCaptureInput(badProject, fixedNow, &fixedIDGen{}, allowAllScanner{}, validInput())
		requireErrIs(t, err, ErrScopeRejected)

		emptyProject := cfg
		emptyProject.ProjectID = ""
		_, _, err = ValidateCaptureInput(emptyProject, fixedNow, &fixedIDGen{}, allowAllScanner{}, validInput())
		requireErrIs(t, err, ErrScopeRejected)
	})
}

func TestNormalizeConfig(t *testing.T) {
	t.Run("off and unknown modes short-circuit without value checks", func(t *testing.T) {
		for _, mode := range []Mode{"", "off", " OFF ", "bogus", Mode("enabledish")} {
			cfg := Config{
				Mode:           mode,
				Dir:            "ignored",
				RetentionDays:  999,
				TopK:           99,
				MaxPromptBytes: 1,
				ProjectID:      "*", // intentionally invalid, must not be checked in off mode
			}
			got, err := normalizeConfig(cfg)
			requireNoError(t, err)
			if got.Mode != ModeOff {
				t.Fatalf("mode %q normalized to %q, want off", mode, got.Mode)
			}
		}
	})

	t.Run("observe/enabled apply defaults and normalize mode case", func(t *testing.T) {
		dir := t.TempDir()
		for _, mode := range []Mode{" observe ", "ENABLED"} {
			cfg := Config{Mode: mode, Dir: dir}
			got, err := normalizeConfig(cfg)
			requireNoError(t, err)
			if got.Mode != ModeObserve && got.Mode != ModeEnabled {
				t.Fatalf("mode %q normalized to %q", mode, got.Mode)
			}
			if got.RetentionDays != 30 || got.TopK != 3 || got.MaxPromptBytes != 2048 {
				t.Fatalf("defaults not applied: %+v", got)
			}
			if got.Dir != dir {
				t.Fatalf("dir = %q, want %q", got.Dir, dir)
			}
			if got.ProjectID != "" {
				t.Fatalf("empty project ID should be preserved for resolution, got %q", got.ProjectID)
			}
		}
	})

	t.Run("out-of-range numeric values rejected without clamping", func(t *testing.T) {
		dir := t.TempDir()
		cases := []Config{
			{Mode: ModeObserve, Dir: dir, RetentionDays: 366},
			{Mode: ModeObserve, Dir: dir, RetentionDays: -1},
			{Mode: ModeEnabled, Dir: dir, TopK: 6},
			{Mode: ModeEnabled, Dir: dir, TopK: -1},
			{Mode: ModeEnabled, Dir: dir, MaxPromptBytes: 255},
			{Mode: ModeEnabled, Dir: dir, MaxPromptBytes: 4097},
		}
		for i, cfg := range cases {
			if _, err := normalizeConfig(cfg); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("case %d: error = %v, want ErrInvalidConfig", i, err)
			}
		}
	})

	t.Run("project id constraints", func(t *testing.T) {
		dir := t.TempDir()
		valid := Config{Mode: ModeObserve, Dir: dir, ProjectID: "project-alpha"}
		got, err := normalizeConfig(valid)
		requireNoError(t, err)
		if got.ProjectID != "project-alpha" {
			t.Fatalf("project id = %q", got.ProjectID)
		}
		for _, id := range []string{
			"*", "proj*", "proj?", "proj[1]", "proj{1}", "all", "global", "ALL",
			"bad\x00id", "bad\x01id", strings.Repeat("p", 129),
			"https://fakeuser:FAKE_TEST_ONLY_URL_PASS_0017@example.invalid/repo.git",
		} {
			cfg := Config{Mode: ModeObserve, Dir: dir, ProjectID: id}
			if _, err := normalizeConfig(cfg); !errors.Is(err, ErrScopeRejected) {
				t.Fatalf("project id %q: error = %v, want ErrScopeRejected", id, err)
			}
		}
	})
}
