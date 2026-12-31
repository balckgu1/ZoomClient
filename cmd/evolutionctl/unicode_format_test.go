package main

import (
	"errors"
	"testing"

	"zoomClient/evolution"
)

func TestDevDatasetValidationRejectsUnicodeFormatControls(t *testing.T) {
	testCases := []struct {
		name  string
		value string
	}{
		{name: "right_to_left_override_u202e", value: "\u202e"},
		{name: "left_to_right_isolate_u2066", value: "\u2066"},
		{name: "pop_directional_isolate_u2069", value: "\u2069"},
		{name: "zero_width_space_u200b", value: "\u200b"},
		{name: "arabic_letter_mark_u061c", value: "\u061c"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if err := validateDevDatasetPublicText(
				"public"+testCase.value+"task",
				"dev dataset public task",
				false,
				maxDevDatasetPublicTaskBytes,
				evolution.ErrInvalidCandidate,
			); !errors.Is(err, evolution.ErrInvalidCandidate) {
				t.Fatalf(
					"validateDevDatasetPublicText() error = %v, want ErrInvalidCandidate",
					err,
				)
			}
			if err := validateDevDatasetSingleLinePublicText(
				"case"+testCase.value+"id",
				"dev dataset case id",
				maxDevDatasetIdentifierBytes,
				evolution.ErrInvalidCandidate,
			); !errors.Is(err, evolution.ErrInvalidCandidate) {
				t.Fatalf(
					"validateDevDatasetSingleLinePublicText() error = %v, want ErrInvalidCandidate",
					err,
				)
			}
		})
	}
}
