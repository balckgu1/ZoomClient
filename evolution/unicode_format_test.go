package evolution

import (
	"errors"
	"testing"

	"zoomClient/skills"
)

type unicodeFormatControlCase struct {
	name  string
	value string
}

func unicodeFormatControlCases() []unicodeFormatControlCase {
	return []unicodeFormatControlCase{
		{name: "right_to_left_override_u202e", value: "\u202e"},
		{name: "left_to_right_isolate_u2066", value: "\u2066"},
		{name: "pop_directional_isolate_u2069", value: "\u2069"},
		{name: "zero_width_space_u200b", value: "\u200b"},
		{name: "arabic_letter_mark_u061c", value: "\u061c"},
	}
}

func TestEvolutionValidationRejectsUnicodeFormatControls(t *testing.T) {
	for _, testCase := range unicodeFormatControlCases() {
		t.Run(testCase.name, func(t *testing.T) {
			projectID := "project-" + testCase.value + "alpha"
			if err := validateEvolutionProjectID(projectID); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("validateEvolutionProjectID() error = %v, want ErrInvalidConfig", err)
			}

			if _, err := normalizeCandidateText("candidate" + testCase.value + "text"); !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("normalizeCandidateText() error = %v, want ErrInvalidCandidate", err)
			}

			if err := validatePublicText(
				"public"+testCase.value+"text",
				"public text",
				false,
				maxPublicTaskBytes,
			); !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("validatePublicText() error = %v, want ErrInvalidCandidate", err)
			}
			if err := validateSingleLinePublicText(
				"public"+testCase.value+"identifier",
				"public identifier",
				maxIdentifierBytes,
			); !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("validateSingleLinePublicText() error = %v, want ErrInvalidCandidate", err)
			}

			if err := validateStoreText(
				"stored"+testCase.value+"text",
				"stored text",
				false,
			); !errors.Is(err, ErrCorruptStore) {
				t.Fatalf("validateStoreText() error = %v, want ErrCorruptStore", err)
			}

			artifactText := "artifact" + testCase.value + "body"
			if err := validateArtifactText(
				artifactText,
				maxPromptGuidanceBytes,
			); !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("validateArtifactText() error = %v, want ErrInvalidCandidate", err)
			}
			if _, err := normalizeArtifact(Artifact{
				Kind:    ArtifactPromptGuidance,
				Name:    promptGuidanceName,
				Content: artifactText,
			}); !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("normalizeArtifact(prompt guidance) error = %v, want ErrInvalidCandidate", err)
			}

			manifest := skills.SkillManifest{
				Name:        "format-skill",
				Description: "description" + testCase.value + "text",
			}
			if err := validateSkillManifestSafety(manifest); !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf(
					"validateSkillManifestSafety() error = %v, want ErrInvalidCandidate",
					err,
				)
			}

			skillContent := "---\n" +
				"name: format-skill\n" +
				"description: Valid skill description\n" +
				"---\n" +
				"Body" + testCase.value + "text\n"
			if _, err := normalizeArtifact(Artifact{
				Kind:    ArtifactSkill,
				Name:    "format-skill",
				Content: skillContent,
			}); !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("normalizeArtifact(skill body) error = %v, want ErrInvalidCandidate", err)
			}
		})
	}
}
