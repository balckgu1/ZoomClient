package experience

import (
	"errors"
	"strings"
	"testing"
	"unicode"
)

type unicodeFormatCase struct {
	name  string
	value string
}

func unicodeFormatCases() []unicodeFormatCase {
	return []unicodeFormatCase{
		{name: "right_to_left_override_u202e", value: "\u202e"},
		{name: "left_to_right_isolate_u2066", value: "\u2066"},
		{name: "pop_directional_isolate_u2069", value: "\u2069"},
		{name: "zero_width_space_u200b", value: "\u200b"},
		{name: "arabic_letter_mark_u061c", value: "\u061c"},
	}
}

func requireNoUnicodeFormatControls(t *testing.T, label, value string) {
	t.Helper()
	if strings.ContainsFunc(value, func(r rune) bool {
		return unicode.Is(unicode.Cf, r)
	}) {
		t.Fatalf("%s retained Unicode format controls: %q", label, value)
	}
}

func TestNormalizeTextStripsUnicodeFormatControls(t *testing.T) {
	for _, testCase := range unicodeFormatCases() {
		t.Run(testCase.name, func(t *testing.T) {
			got := normalizeText("left" + testCase.value + "right")
			if got != "leftright" {
				t.Fatalf("normalizeText() = %q, want %q", got, "leftright")
			}
			requireNoUnicodeFormatControls(t, "normalized text", got)
		})
	}
}

func TestCaptureValidationAndPromptRenderingRemoveUnicodeFormatControls(
	t *testing.T,
) {
	input := validInput()
	input.TaskSummary = "Fix\u202e parser\u2066 now\u2069"
	input.FinalAnswer = "Done\u200b."
	input.Outcome.Evidence = "Evidence\u061c passed"
	input.Lesson.Text = "Use\u202e\u2066\u2069\u200b\u061c tests"

	normalized, record, err := ValidateCaptureInput(
		testConfig(),
		fixedNow,
		&fixedIDGen{},
		allowAllScanner{},
		input,
	)
	requireNoError(t, err)

	wantValues := []struct {
		label string
		got   string
		want  string
	}{
		{label: "normalized task summary", got: normalized.TaskSummary, want: "Fix parser now"},
		{label: "stored task summary", got: record.TaskSummary, want: "Fix parser now"},
		{label: "normalized final answer", got: normalized.FinalAnswer, want: "Done."},
		{label: "stored final answer digest", got: record.FinalAnswerDigest, want: "Done."},
		{label: "normalized evidence", got: normalized.Outcome.Evidence, want: "Evidence passed"},
		{label: "stored evidence digest", got: record.Outcome.EvidenceDigest, want: "Evidence passed"},
		{label: "normalized lesson", got: normalized.Lesson.Text, want: "Use tests"},
		{label: "stored lesson", got: record.Lesson.Text, want: "Use tests"},
	}
	for _, testCase := range wantValues {
		if testCase.got != testCase.want {
			t.Fatalf("%s = %q, want %q", testCase.label, testCase.got, testCase.want)
		}
		requireNoUnicodeFormatControls(t, testCase.label, testCase.got)
	}

	rawRecord := record
	rawRecord.TaskSummary = "Raw\u202e summary\u2066 text\u2069"
	rawRecord.FinalAnswerDigest = "Raw\u200b final"
	rawRecord.Tags = []string{"tag\u061cvalue"}
	rawLesson := *record.Lesson
	rawLesson.Text = "Raw\u202e\u2066\u2069\u200b\u061c lesson"
	rawRecord.Lesson = &rawLesson

	rendered := RenderPromptSection([]Hit{{Record: rawRecord}}, 4096)
	if rendered == "" {
		t.Fatal("RenderPromptSection returned empty output")
	}
	requireNoUnicodeFormatControls(t, "rendered prompt section", rendered)
}

func TestProjectIdentifiersTargetsAndOriginsRejectUnicodeFormatControls(
	t *testing.T,
) {
	workspace := t.TempDir()
	for _, testCase := range unicodeFormatCases() {
		t.Run(testCase.name, func(t *testing.T) {
			projectID := "project-" + testCase.value + "alpha"
			if err := validateProjectID(projectID); !errors.Is(err, ErrScopeRejected) {
				t.Fatalf("validateProjectID() error = %v, want ErrScopeRejected", err)
			}
			if _, err := ResolveProjectID(workspace, projectID); !errors.Is(err, ErrScopeRejected) {
				t.Fatalf("ResolveProjectID() error = %v, want ErrScopeRejected", err)
			}

			target := "src/" + testCase.value + "parser.go"
			if got := normalizeTarget(target); got != targetRedacted {
				t.Fatalf("normalizeTarget(%q) = %q, want %q", target, got, targetRedacted)
			}

			origin := "https://example.invalid/repo/" + testCase.value + "name"
			if got, ok := normalizeGitOrigin(origin); ok || got != "" {
				t.Fatalf("normalizeGitOrigin(%q) = (%q, %v), want rejected", origin, got, ok)
			}
		})
	}
}
