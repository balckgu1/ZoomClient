package evolution

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	minimalArtifactSHA256 = "c742c547340ad2afd970d84503ddb68d1c0b852d4234960da3d8e986bb2b6432"
	minimalContentSHA256  = "f149f11b7901fc5b19a8762009855c439b6e9d1f53685cdbed93723e52b85097"
	minimalCandidateID    = "cand_" + minimalContentSHA256
)

type candidateFixture struct {
	ValidMinimal      Candidate              `json:"valid_minimal"`
	InvalidArtifacts  []fixtureArtifactCase  `json:"invalid_artifacts"`
	InvalidCandidates []fixtureCandidateCase `json:"invalid_candidates"`
	JSONMutations     []fixtureJSONMutation  `json:"json_mutations"`
	JSONNullPaths     []string               `json:"json_null_paths"`
}

type fixtureArtifactCase struct {
	Name         string       `json:"name"`
	Kind         ArtifactKind `json:"kind"`
	ArtifactName string       `json:"artifact_name"`
	Content      string       `json:"content"`
	ContentHex   string       `json:"content_hex"`
	Sensitive    bool         `json:"sensitive"`
}

type fixtureCandidateCase struct {
	Name      string                `json:"name"`
	Artifacts []fixtureArtifactSpec `json:"artifacts"`
}

type fixtureArtifactSpec struct {
	Kind          ArtifactKind `json:"kind"`
	Name          string       `json:"name"`
	Content       string       `json:"content"`
	ContentHex    string       `json:"content_hex"`
	ContentPrefix string       `json:"content_prefix"`
	Fill          string       `json:"fill"`
	TotalBytes    int          `json:"total_bytes"`
}

type fixtureJSONMutation struct {
	Name       string `json:"name"`
	Find       string `json:"find"`
	Replace    string `json:"replace"`
	FindHex    string `json:"find_hex"`
	ReplaceHex string `json:"replace_hex"`
	Append     string `json:"append"`
	ReplaceAll string `json:"replace_all"`
}

func loadCandidateFixture(t *testing.T) candidateFixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "candidate_invalid_cases.json"))
	if err != nil {
		t.Fatalf("read candidate fixture: %v", err)
	}
	var fixture candidateFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode candidate fixture: %v", err)
	}
	return fixture
}

func buildArtifact(t *testing.T, spec fixtureArtifactSpec) Artifact {
	t.Helper()
	content := spec.Content
	if spec.ContentHex != "" {
		raw, err := hex.DecodeString(spec.ContentHex)
		if err != nil {
			t.Fatalf("decode fixture content hex: %v", err)
		}
		content = string(raw)
	} else if spec.TotalBytes > 0 {
		fill := spec.Fill
		if fill == "" {
			fill = "a"
		}
		prefix := spec.ContentPrefix
		if len(prefix) > spec.TotalBytes {
			t.Fatalf("fixture prefix is %d bytes, exceeds total %d", len(prefix), spec.TotalBytes)
		}
		content = prefix + strings.Repeat(fill, spec.TotalBytes-len(prefix))
	}
	return Artifact{
		Kind:    spec.Kind,
		Name:    spec.Name,
		Content: content,
	}
}

func validSkillContent(name, body string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: Helpful sync helper\n---\n# Instructions\n%s", name, body)
}

func sizedSkillContent(t *testing.T, name string, total int) string {
	t.Helper()
	prefix := fmt.Sprintf("---\nname: %s\ndescription: Helpful sync helper\n---\n", name)
	if len(prefix) > total {
		t.Fatalf("skill prefix is %d bytes, exceeds total %d", len(prefix), total)
	}
	return prefix + strings.Repeat("a", total-len(prefix))
}

func sizedCRLFSkillContent(t *testing.T, name string, normalizedTotal int) string {
	t.Helper()
	normalizedPrefix := fmt.Sprintf("---\nname: %s\ndescription: Helpful sync helper\n---\n", name)
	if len(normalizedPrefix) > normalizedTotal {
		t.Fatalf("skill prefix is %d bytes, exceeds normalized total %d", len(normalizedPrefix), normalizedTotal)
	}

	remaining := normalizedTotal - len(normalizedPrefix)
	var body strings.Builder
	for remaining >= 2 {
		body.WriteString("a\r\n")
		remaining -= 2
	}
	if remaining == 1 {
		body.WriteString("a")
	}

	content := strings.ReplaceAll(normalizedPrefix, "\n", "\r\n") + body.String()
	normalized := normalizedPrefix + strings.ReplaceAll(body.String(), "\r\n", "\n")
	if len(normalized) != normalizedTotal {
		t.Fatalf("normalized CRLF skill length = %d, want %d", len(normalized), normalizedTotal)
	}
	if len(content) <= normalizedTotal {
		t.Fatalf("raw CRLF skill length = %d, want greater than %d", len(content), normalizedTotal)
	}
	return content
}

func requireErrorIs(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want errors.Is(%v)", err, target)
	}
}

func replaceBytesOnce(t *testing.T, input, find, replace []byte) []byte {
	t.Helper()
	if count := bytes.Count(input, find); count != 1 {
		t.Fatalf("checked replacement %q matched %d times, want 1", find, count)
	}
	return bytes.Replace(input, find, replace, 1)
}

func TestValidateCandidate_AllowsOnlyPromptGuidanceAndSkill(t *testing.T) {
	fixture := loadCandidateFixture(t)
	raw := fixture.ValidMinimal

	finalized, err := FinalizeCandidate(raw)
	if err != nil {
		t.Fatalf("FinalizeCandidate(valid prompt): %v", err)
	}
	if err = ValidateCandidate(finalized); err != nil {
		t.Fatalf("ValidateCandidate(valid prompt): %v", err)
	}

	withSkill := raw
	withSkill.Artifacts = []Artifact{{
		Kind:    ArtifactSkill,
		Name:    "clean-skill",
		Content: validSkillContent("clean-skill", "Follow deterministic steps.\n"),
	}}
	finalizedSkill, err := FinalizeCandidate(withSkill)
	if err != nil {
		t.Fatalf("FinalizeCandidate(valid skill): %v", err)
	}
	if err := ValidateCandidate(finalizedSkill); err != nil {
		t.Fatalf("ValidateCandidate(valid skill): %v", err)
	}

	for _, tc := range fixture.InvalidArtifacts {
		t.Run(tc.Name, func(t *testing.T) {
			content := tc.Content
			if tc.ContentHex != "" {
				rawContent, decodeErr := hex.DecodeString(tc.ContentHex)
				if decodeErr != nil {
					t.Fatalf("decode content hex: %v", decodeErr)
				}
				content = string(rawContent)
			}
			candidate := raw
			candidate.Artifacts = []Artifact{{
				Kind:    tc.Kind,
				Name:    tc.ArtifactName,
				Content: content,
			}}
			_, err := FinalizeCandidate(candidate)
			requireErrorIs(t, err, ErrInvalidCandidate)
			if tc.Sensitive {
				requireErrorIs(t, err, ErrSensitiveData)
			}
		})
	}
}

func TestFinalizeCandidate_AllowsBlockStyleSkillFrontmatter(t *testing.T) {
	fixture := loadCandidateFixture(t)
	candidate := fixture.ValidMinimal
	candidate.Artifacts = []Artifact{{
		Kind: ArtifactSkill,
		Name: "block-style",
		Content: "---\n" +
			"name: block-style\n" +
			"description: >-\n" +
			"  Helpful sync helper\n" +
			"compatibility: |-\n" +
			"  Safe local compatibility\n" +
			"metadata:\n" +
			"  suite: strict\n" +
			"  nested:\n" +
			"    note: harmless\n" +
			"  tags:\n" +
			"    - static\n" +
			"    - deterministic\n" +
			"---\n" +
			"# Instructions\n" +
			"Follow deterministic steps.\n",
	}}

	finalized, err := FinalizeCandidate(candidate)
	if err != nil {
		t.Fatalf("FinalizeCandidate(block-style skill): %v", err)
	}
	if err := ValidateCandidate(finalized); err != nil {
		t.Fatalf("ValidateCandidate(block-style skill): %v", err)
	}
}

func TestValidateCandidate_RejectsSizeAndCountOverflow(t *testing.T) {
	fixture := loadCandidateFixture(t)
	for _, tc := range fixture.InvalidCandidates {
		t.Run(tc.Name, func(t *testing.T) {
			candidate := fixture.ValidMinimal
			candidate.Artifacts = make([]Artifact, 0, len(tc.Artifacts))
			for _, spec := range tc.Artifacts {
				candidate.Artifacts = append(candidate.Artifacts, buildArtifact(t, spec))
			}
			_, err := FinalizeCandidate(candidate)
			requireErrorIs(t, err, ErrInvalidCandidate)
		})
	}

	t.Run("accepts exact prompt boundary", func(t *testing.T) {
		candidate := fixture.ValidMinimal
		candidate.Artifacts = []Artifact{{
			Kind:    ArtifactPromptGuidance,
			Name:    "prompt-guidance",
			Content: strings.Repeat("a", 1024),
		}}
		if _, err := FinalizeCandidate(candidate); err != nil {
			t.Fatalf("FinalizeCandidate(1024-byte prompt): %v", err)
		}
	})

	t.Run("accepts exact skill and total boundaries", func(t *testing.T) {
		candidate := fixture.ValidMinimal
		candidate.Artifacts = []Artifact{
			{
				Kind:    ArtifactSkill,
				Name:    "boundary-one",
				Content: sizedSkillContent(t, "boundary-one", 8192),
			},
			{
				Kind:    ArtifactSkill,
				Name:    "boundary-two",
				Content: sizedSkillContent(t, "boundary-two", 4096),
			},
		}
		finalized, err := FinalizeCandidate(candidate)
		if err != nil {
			t.Fatalf("FinalizeCandidate(exact boundaries): %v", err)
		}
		if err := ValidateCandidate(finalized); err != nil {
			t.Fatalf("ValidateCandidate(exact boundaries): %v", err)
		}
	})

	t.Run("accepts CRLF skill at normalized 8192-byte boundary", func(t *testing.T) {
		candidate := fixture.ValidMinimal
		content := sizedCRLFSkillContent(t, "crlf-boundary", 8192)
		candidate.Artifacts = []Artifact{{
			Kind:    ArtifactSkill,
			Name:    "crlf-boundary",
			Content: content,
		}}

		finalized, err := FinalizeCandidate(candidate)
		if err != nil {
			t.Fatalf("FinalizeCandidate(8192-byte normalized CRLF skill): %v", err)
		}
		if finalized.Artifacts[0].Size != 8192 {
			t.Fatalf("normalized artifact size = %d, want 8192", finalized.Artifacts[0].Size)
		}
		if strings.Contains(finalized.Artifacts[0].Content, "\r") {
			t.Fatal("finalized CRLF skill still contains CR")
		}
		if err := ValidateCandidate(finalized); err != nil {
			t.Fatalf("ValidateCandidate(8192-byte normalized CRLF skill): %v", err)
		}
	})

	t.Run("rejects CRLF skill at normalized 8193-byte boundary", func(t *testing.T) {
		candidate := fixture.ValidMinimal
		candidate.Artifacts = []Artifact{{
			Kind:    ArtifactSkill,
			Name:    "crlf-overflow",
			Content: sizedCRLFSkillContent(t, "crlf-overflow", 8193),
		}}

		_, err := FinalizeCandidate(candidate)
		requireErrorIs(t, err, ErrInvalidCandidate)
	})

	t.Run("accepts maximum artifact count", func(t *testing.T) {
		candidate := fixture.ValidMinimal
		candidate.Artifacts = []Artifact{
			{
				Kind:    ArtifactPromptGuidance,
				Name:    "prompt-guidance",
				Content: "Check results carefully.\n",
			},
			{
				Kind:    ArtifactSkill,
				Name:    "count-one",
				Content: validSkillContent("count-one", "Follow deterministic steps one.\n"),
			},
			{
				Kind:    ArtifactSkill,
				Name:    "count-two",
				Content: validSkillContent("count-two", "Follow deterministic steps two.\n"),
			},
		}
		finalized, err := FinalizeCandidate(candidate)
		if err != nil {
			t.Fatalf("FinalizeCandidate(three artifacts): %v", err)
		}
		if len(finalized.Artifacts) != 3 {
			t.Fatalf("artifact count = %d, want 3", len(finalized.Artifacts))
		}
		if err := ValidateCandidate(finalized); err != nil {
			t.Fatalf("ValidateCandidate(three artifacts): %v", err)
		}
	})
}

func TestValidateCandidate_RejectsAllowedTools(t *testing.T) {
	fixture := loadCandidateFixture(t)
	var allowedTools fixtureArtifactCase
	for _, tc := range fixture.InvalidArtifacts {
		if tc.Name == "skill_allowed_tools" {
			allowedTools = tc
			break
		}
	}
	if allowedTools.Name == "" {
		t.Fatal("fixture is missing skill_allowed_tools")
	}

	rejected := fixture.ValidMinimal
	rejected.Artifacts = []Artifact{{
		Kind:    allowedTools.Kind,
		Name:    allowedTools.ArtifactName,
		Content: allowedTools.Content,
	}}
	_, err := FinalizeCandidate(rejected)
	requireErrorIs(t, err, ErrInvalidCandidate)

	accepted := fixture.ValidMinimal
	accepted.Artifacts = []Artifact{{
		Kind: ArtifactSkill,
		Name: "empty-tools",
		Content: "---\nname: empty-tools\ndescription: Helpful sync helper\nallowed-tools: \"\"\n---\n" +
			"# Instructions\nFollow deterministic steps.\n",
	}}
	if _, err := FinalizeCandidate(accepted); err != nil {
		t.Fatalf("FinalizeCandidate(empty allowed-tools): %v", err)
	}
}

func TestCandidate_IsContentAddressedAndImmutable(t *testing.T) {
	fixture := loadCandidateFixture(t)
	raw := fixture.ValidMinimal
	originalArtifact := raw.Artifacts[0]
	originalEvidenceID := raw.EvidenceIDs[0]

	finalized, err := FinalizeCandidate(raw)
	if err != nil {
		t.Fatalf("FinalizeCandidate: %v", err)
	}
	if finalized.ContentSHA256 != minimalContentSHA256 {
		t.Fatalf("ContentSHA256 = %q, want %q", finalized.ContentSHA256, minimalContentSHA256)
	}
	if finalized.ID != minimalCandidateID {
		t.Fatalf("ID = %q, want %q", finalized.ID, minimalCandidateID)
	}
	if got := finalized.Artifacts[0].SHA256; got != minimalArtifactSHA256 {
		t.Fatalf("artifact SHA256 = %q, want %q", got, minimalArtifactSHA256)
	}
	if got := finalized.Artifacts[0].Size; got != 25 {
		t.Fatalf("artifact Size = %d, want 25", got)
	}
	if err = ValidateCandidate(finalized); err != nil {
		t.Fatalf("ValidateCandidate(finalized): %v", err)
	}

	if !reflect.DeepEqual(raw.Artifacts[0], originalArtifact) {
		t.Fatalf("FinalizeCandidate mutated input artifact: %#v", raw.Artifacts[0])
	}
	if raw.ID != "" || raw.ContentSHA256 != "" {
		t.Fatalf("FinalizeCandidate populated input candidate: id=%q sha=%q", raw.ID, raw.ContentSHA256)
	}

	supplied := raw
	supplied.ID = "cand_untrusted"
	supplied.ContentSHA256 = "untrusted"
	supplied.Artifacts = append([]Artifact(nil), raw.Artifacts...)
	supplied.Artifacts[0].SHA256 = "untrusted"
	supplied.Artifacts[0].Size = 999
	recomputed, err := FinalizeCandidate(supplied)
	if err != nil {
		t.Fatalf("FinalizeCandidate(over supplied derived fields): %v", err)
	}
	if recomputed.ID != minimalCandidateID ||
		recomputed.ContentSHA256 != minimalContentSHA256 ||
		recomputed.Artifacts[0].SHA256 != minimalArtifactSHA256 ||
		recomputed.Artifacts[0].Size != 25 {
		t.Fatalf("FinalizeCandidate did not recompute derived fields: %#v", recomputed)
	}

	later := raw
	later.CreatedAt = later.CreatedAt.Add(2 * time.Hour)
	finalizedLater, err := FinalizeCandidate(later)
	if err != nil {
		t.Fatalf("FinalizeCandidate(later CreatedAt): %v", err)
	}
	if finalizedLater.ContentSHA256 != finalized.ContentSHA256 || finalizedLater.ID != finalized.ID {
		t.Fatal("CreatedAt must not affect ContentSHA256 or ID")
	}

	changed := raw
	changed.Artifacts = append([]Artifact(nil), raw.Artifacts...)
	changed.Artifacts[0].Content = "Check results carefully!\n"
	changedFinal, err := FinalizeCandidate(changed)
	if err != nil {
		t.Fatalf("FinalizeCandidate(changed): %v", err)
	}
	if changedFinal.ID == finalized.ID || changedFinal.ContentSHA256 == finalized.ContentSHA256 {
		t.Fatal("artifact content change must produce a new hash and ID")
	}

	tampered := finalized
	tampered.Artifacts = append([]Artifact(nil), finalized.Artifacts...)
	tampered.Artifacts[0].Content = "Check results carefully!\n"
	requireErrorIs(t, ValidateCandidate(tampered), ErrInvalidCandidate)

	spoofed := changedFinal
	spoofed.ID = finalized.ID
	spoofed.ContentSHA256 = finalized.ContentSHA256
	requireErrorIs(t, ValidateCandidate(spoofed), ErrInvalidCandidate)

	same := func() Candidate {
		c, finalizeErr := FinalizeCandidate(raw)
		if finalizeErr != nil {
			t.Fatalf("FinalizeCandidate(copy): %v", finalizeErr)
		}
		return c
	}()
	if err := compareCandidateObjects(finalized, same); err != nil {
		t.Fatalf("compareCandidateObjects(identical): %v", err)
	}
	conflicting := same
	conflicting.CreatedAt = conflicting.CreatedAt.Add(time.Second)
	requireErrorIs(t, compareCandidateObjects(finalized, conflicting), ErrIDConflict)

	finalized.Artifacts[0].Content = "local mutation"
	finalized.EvidenceIDs[0] = "mutated"
	if raw.Artifacts[0].Content != originalArtifact.Content {
		t.Fatal("finalized artifact slice aliases the input")
	}
	if raw.EvidenceIDs[0] != originalEvidenceID {
		t.Fatal("finalized evidence slice aliases the input")
	}
}

func TestCandidateHash_IsStableForCanonicalArtifactOrder(t *testing.T) {
	fixture := loadCandidateFixture(t)
	raw := fixture.ValidMinimal
	raw.EvidenceIDs = []string{
		"exp_00000000000000000000000000000002",
		"exp_00000000000000000000000000000001",
		"exp_00000000000000000000000000000002",
	}
	skillLF := validSkillContent("hash-skill", "Apply the checklist.\n")
	skillCRLF := strings.ReplaceAll(skillLF, "\n", "\r\n")
	promptLF := "Check first.\nThen act.\n"
	promptCRLF := "Check first.\r\nThen act.\r"

	raw.Artifacts = []Artifact{
		{Kind: ArtifactPromptGuidance, Name: "prompt-guidance", Content: promptCRLF},
		{Kind: ArtifactSkill, Name: "hash-skill", Content: skillCRLF},
	}
	finalized, err := FinalizeCandidate(raw)
	if err != nil {
		t.Fatalf("FinalizeCandidate(CRLF): %v", err)
	}

	reordered := raw
	reordered.EvidenceIDs = []string{
		"exp_00000000000000000000000000000002",
		"exp_00000000000000000000000000000001",
	}
	reordered.Artifacts = []Artifact{
		{Kind: ArtifactSkill, Name: "hash-skill", Content: skillLF},
		{Kind: ArtifactPromptGuidance, Name: "prompt-guidance", Content: promptLF},
	}
	reorderedFinal, err := FinalizeCandidate(reordered)
	if err != nil {
		t.Fatalf("FinalizeCandidate(reordered): %v", err)
	}

	if len(finalized.Artifacts) != 2 ||
		finalized.Artifacts[0].Kind != ArtifactPromptGuidance ||
		finalized.Artifacts[1].Kind != ArtifactSkill {
		t.Fatalf("artifacts are not sorted by (kind, name): %#v", finalized.Artifacts)
	}
	if strings.Contains(finalized.Artifacts[0].Content, "\r") ||
		strings.Contains(finalized.Artifacts[1].Content, "\r") {
		t.Fatal("CR/CRLF was not normalized to LF")
	}
	if !reflect.DeepEqual(finalized.EvidenceIDs, reordered.EvidenceIDs) {
		t.Fatalf("evidence IDs = %#v, want %#v", finalized.EvidenceIDs, reordered.EvidenceIDs)
	}
	if finalized.ContentSHA256 != reorderedFinal.ContentSHA256 ||
		finalized.ID != reorderedFinal.ID {
		t.Fatal("canonical artifact order and LF normalization must be hash-stable")
	}
	if finalized.Artifacts[0].Content != promptLF ||
		finalized.Artifacts[1].Content != skillLF {
		t.Fatal("normalized artifact content does not match LF-only input")
	}
	if err := ValidateCandidate(finalized); err != nil {
		t.Fatalf("ValidateCandidate(finalized): %v", err)
	}

	unsorted := finalized
	unsorted.Artifacts = append([]Artifact(nil), finalized.Artifacts...)
	unsorted.Artifacts[0], unsorted.Artifacts[1] = unsorted.Artifacts[1], unsorted.Artifacts[0]
	requireErrorIs(t, ValidateCandidate(unsorted), ErrInvalidCandidate)
}

func TestDecodeCandidate_IgnoresRawDerivedFields(t *testing.T) {
	fixture := loadCandidateFixture(t)
	rawJSON, err := json.Marshal(fixture.ValidMinimal)
	if err != nil {
		t.Fatalf("marshal raw candidate: %v", err)
	}

	decoded, err := DecodeCandidate(rawJSON)
	if err != nil {
		t.Fatalf("DecodeCandidate(raw): %v", err)
	}
	if decoded.ID != minimalCandidateID || decoded.ContentSHA256 != minimalContentSHA256 {
		t.Fatalf("raw decode derived id=%q sha=%q", decoded.ID, decoded.ContentSHA256)
	}

	finalizedJSON, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("marshal finalized candidate: %v", err)
	}

	omitted := rawJSON
	omitted = replaceBytesOnce(t, omitted, []byte(`"id":"",`), nil)
	omitted = replaceBytesOnce(t, omitted, []byte(`,"content_sha256":""`), nil)
	omitted = replaceBytesOnce(t, omitted, []byte(`,"sha256":"","size":0`), nil)

	cases := []struct {
		name string
		data []byte
	}{
		{name: "omitted derived fields", data: omitted},
		{
			name: "arbitrary raw id",
			data: replaceBytesOnce(t, rawJSON, []byte(`"id":""`),
				[]byte(`"id":"model-supplied-id"`)),
		},
		{
			name: "wrong raw content hash",
			data: replaceBytesOnce(t, rawJSON, []byte(`"content_sha256":""`),
				[]byte(`"content_sha256":"0000000000000000000000000000000000000000000000000000000000000000"`)),
		},
		{
			name: "wrong raw artifact hash",
			data: replaceBytesOnce(t, rawJSON, []byte(`"sha256":""`),
				[]byte(`"sha256":"0000000000000000000000000000000000000000000000000000000000000000"`)),
		},
		{
			name: "wrong raw artifact size",
			data: replaceBytesOnce(t, rawJSON, []byte(`"size":0`), []byte(`"size":26`)),
		},
		{
			name: "negative raw artifact size",
			data: replaceBytesOnce(t, rawJSON, []byte(`"size":0`), []byte(`"size":-1`)),
		},
		{
			name: "wrong finalized-shaped content hash",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"content_sha256":"`+minimalContentSHA256+`"`),
				[]byte(`"content_sha256":"0000000000000000000000000000000000000000000000000000000000000000"`)),
		},
		{
			name: "wrong finalized-shaped id",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"id":"`+minimalCandidateID+`"`),
				[]byte(`"id":"cand_0000000000000000000000000000000000000000000000000000000000000000"`)),
		},
		{
			name: "wrong finalized-shaped artifact hash",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"sha256":"`+minimalArtifactSHA256+`"`),
				[]byte(`"sha256":"0000000000000000000000000000000000000000000000000000000000000000"`)),
		},
		{
			name: "wrong finalized-shaped artifact size",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"size":25`), []byte(`"size":26`)),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeCandidate(tc.data)
			if err != nil {
				t.Fatalf("DecodeCandidate() = %v, want supplied derived fields ignored", err)
			}
			if !reflect.DeepEqual(got, decoded) {
				t.Fatalf("DecodeCandidate() did not recompute derived fields:\ngot  %#v\nwant %#v", got, decoded)
			}
		})
	}
}

func TestDecodeFinalizedCandidate_RequiresCanonicalStoredFields(t *testing.T) {
	fixture := loadCandidateFixture(t)
	rawJSON, err := json.Marshal(fixture.ValidMinimal)
	if err != nil {
		t.Fatalf("marshal raw candidate: %v", err)
	}
	finalized, err := DecodeCandidate(rawJSON)
	if err != nil {
		t.Fatalf("DecodeCandidate(raw): %v", err)
	}
	finalizedJSON, err := json.Marshal(finalized)
	if err != nil {
		t.Fatalf("marshal finalized candidate: %v", err)
	}

	t.Run("accepts canonical stored candidate", func(t *testing.T) {
		decoded, err := DecodeFinalizedCandidate(finalizedJSON)
		if err != nil {
			t.Fatalf("DecodeFinalizedCandidate(valid): %v", err)
		}
		if !reflect.DeepEqual(decoded, finalized) {
			t.Fatalf("stored round trip changed candidate:\ngot  %#v\nwant %#v", decoded, finalized)
		}
		if err := ValidateCandidate(decoded); err != nil {
			t.Fatalf("ValidateCandidate(decoded stored): %v", err)
		}
	})

	badDerived := []struct {
		name string
		data []byte
	}{
		{
			name: "wrong stored content hash",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"content_sha256":"`+minimalContentSHA256+`"`),
				[]byte(`"content_sha256":"0000000000000000000000000000000000000000000000000000000000000000"`)),
		},
		{
			name: "wrong stored id",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"id":"`+minimalCandidateID+`"`),
				[]byte(`"id":"cand_0000000000000000000000000000000000000000000000000000000000000000"`)),
		},
		{
			name: "wrong stored artifact hash",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"sha256":"`+minimalArtifactSHA256+`"`),
				[]byte(`"sha256":"0000000000000000000000000000000000000000000000000000000000000000"`)),
		},
		{
			name: "wrong stored artifact size",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"size":25`), []byte(`"size":26`)),
		},
	}
	for _, tc := range badDerived {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeFinalizedCandidate(tc.data)
			requireErrorIs(t, err, ErrInvalidCandidate)
		})
	}

	missingDerived := []struct {
		name string
		data []byte
	}{
		{
			name: "missing stored id",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`"id":"`+minimalCandidateID+`",`), nil),
		},
		{
			name: "missing stored content hash",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`,"content_sha256":"`+minimalContentSHA256+`"`), nil),
		},
		{
			name: "missing stored artifact hash",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`,"sha256":"`+minimalArtifactSHA256+`"`), nil),
		},
		{
			name: "missing stored artifact size",
			data: replaceBytesOnce(t, finalizedJSON, []byte(`,"size":25`), nil),
		},
	}
	for _, tc := range missingDerived {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeFinalizedCandidate(tc.data)
			requireErrorIs(t, err, ErrInvalidCandidate)
		})
	}

	t.Run("rejects non-UTC stored timestamp", func(t *testing.T) {
		nonUTC := replaceBytesOnce(
			t,
			finalizedJSON,
			[]byte(`"created_at":"2026-12-28T08:00:00Z"`),
			[]byte(`"created_at":"2026-12-28T16:00:00+08:00"`),
		)
		_, err := DecodeFinalizedCandidate(nonUTC)
		requireErrorIs(t, err, ErrInvalidCandidate)
	})
}

func TestDecodeCandidate_RejectsStrictJSONViolations(t *testing.T) {
	fixture := loadCandidateFixture(t)
	rawJSON, err := json.Marshal(fixture.ValidMinimal)
	if err != nil {
		t.Fatalf("marshal raw candidate: %v", err)
	}

	for _, tc := range fixture.JSONMutations {
		t.Run(tc.Name, func(t *testing.T) {
			mutated := applyJSONMutation(t, rawJSON, tc)
			_, err := DecodeCandidate(mutated)
			requireErrorIs(t, err, ErrInvalidCandidate)
		})
	}

	t.Run("invalid UTF-8 bytes", func(t *testing.T) {
		mutated := replaceBytesOnce(t, rawJSON, []byte("Check"), []byte{0xff, 0xfe})
		_, err := DecodeCandidate(mutated)
		requireErrorIs(t, err, ErrInvalidCandidate)
	})
}

func TestDecodeCandidate_RejectsOversizedInput(t *testing.T) {
	fixture := loadCandidateFixture(t)
	rawJSON, err := json.Marshal(fixture.ValidMinimal)
	if err != nil {
		t.Fatalf("marshal raw candidate: %v", err)
	}

	exact := append(append([]byte(nil), rawJSON...), bytes.Repeat([]byte(" "), 32768-len(rawJSON))...)
	if _, err = DecodeCandidate(exact); err != nil {
		t.Fatalf("DecodeCandidate(32768 bytes): %v", err)
	}
	oversized := append(exact, ' ')
	_, err = DecodeCandidate(oversized)
	requireErrorIs(t, err, ErrInvalidCandidate)
}

func TestDecodeStrictJSON_RejectsNullForCandidateFields(t *testing.T) {
	fixture := loadCandidateFixture(t)
	rawJSON, err := json.Marshal(fixture.ValidMinimal)
	if err != nil {
		t.Fatalf("marshal raw candidate: %v", err)
	}
	if len(fixture.JSONNullPaths) == 0 {
		t.Fatal("fixture is missing json_null_paths")
	}

	for _, path := range fixture.JSONNullPaths {
		t.Run(path, func(t *testing.T) {
			mutated := setJSONNullAtPath(t, rawJSON, path)
			var candidate Candidate
			_, err := decodeStrictJSON(mutated, &candidate, maxCandidateJSONBytes)
			requireErrorIs(t, err, errStrictJSON)

			_, err = DecodeCandidate(mutated)
			requireErrorIs(t, err, ErrInvalidCandidate)
		})
	}
}

func TestDecodeStrictJSON_RejectsWrongTokenTypes(t *testing.T) {
	type nested struct {
		Flag bool `json:"flag"`
	}
	type schema struct {
		Text   string    `json:"text"`
		Count  int       `json:"count"`
		Items  []string  `json:"items"`
		Nested nested    `json:"nested"`
		When   time.Time `json:"when"`
	}

	cases := []struct {
		name  string
		input string
	}{
		{name: "string field number", input: `{"text":1}`},
		{name: "int field string", input: `{"count":"1"}`},
		{name: "slice field object", input: `{"items":{}}`},
		{name: "struct field string", input: `{"nested":"value"}`},
		{name: "time field number", input: `{"when":1}`},
		{name: "slice element number", input: `{"items":["ok",1]}`},
		{name: "nested bool string", input: `{"nested":{"flag":"true"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got schema
			_, err := decodeStrictJSON([]byte(tc.input), &got, maxCandidateJSONBytes)
			requireErrorIs(t, err, errStrictJSON)
		})
	}
}

func TestDecodeStrictJSON_AllowsNullOnlyForPointerFields(t *testing.T) {
	type nested struct {
		Count int `json:"count"`
	}
	type schema struct {
		Required string  `json:"required"`
		Optional *string `json:"optional"`
		Nested   *nested `json:"nested"`
	}

	var got schema
	_, err := decodeStrictJSON(
		[]byte(`{"required":"ok","optional":null,"nested":null}`),
		&got,
		maxCandidateJSONBytes,
	)
	if err != nil {
		t.Fatalf("decodeStrictJSON(pointer nulls): %v", err)
	}
	if got.Required != "ok" || got.Optional != nil || got.Nested != nil {
		t.Fatalf("decoded pointer schema = %#v", got)
	}

	optional := "present"
	got = schema{}
	_, err = decodeStrictJSON(
		[]byte(`{"required":"ok","optional":"present","nested":{"count":7}}`),
		&got,
		maxCandidateJSONBytes,
	)
	if err != nil {
		t.Fatalf("decodeStrictJSON(pointer values): %v", err)
	}
	if got.Optional == nil || *got.Optional != optional || got.Nested == nil || got.Nested.Count != 7 {
		t.Fatalf("decoded pointer values = %#v", got)
	}

	var invalid schema
	_, err = decodeStrictJSON(
		[]byte(`{"required":null,"optional":"present","nested":{"count":7}}`),
		&invalid,
		maxCandidateJSONBytes,
	)
	requireErrorIs(t, err, errStrictJSON)
}

func TestDecodeStrictJSON_DisambiguatesMapKeysAndArrayPaths(t *testing.T) {
	type schema struct {
		Labels map[string]string `json:"labels"`
		Items  []string          `json:"items"`
		Grid   [][]int           `json:"grid"`
	}

	input := []byte(`{"labels":{"":"empty","a.b":"dot","a[0]":"bracket","items[0]":"array-like","f1:x;":"encoded-field","i0;":"encoded-index","f0:;i0;":"encoded-path","\u952e":"unicode"},"items":["value"],"grid":[[1,2],[3]]}`)
	var got schema
	if _, err := decodeStrictJSON(input, &got, maxCandidateJSONBytes); err != nil {
		t.Fatalf("decodeStrictJSON(map/array path collisions): %v", err)
	}
	wantLabels := map[string]string{
		"":         "empty",
		"a.b":      "dot",
		"a[0]":     "bracket",
		"items[0]": "array-like",
		"f1:x;":    "encoded-field",
		"i0;":      "encoded-index",
		"f0:;i0;":  "encoded-path",
		"\u952e":   "unicode",
	}
	if !reflect.DeepEqual(got.Labels, wantLabels) {
		t.Fatalf("decoded labels = %#v, want %#v", got.Labels, wantLabels)
	}
	if !reflect.DeepEqual(got.Items, []string{"value"}) {
		t.Fatalf("decoded items = %#v, want %#v", got.Items, []string{"value"})
	}
	if !reflect.DeepEqual(got.Grid, [][]int{{1, 2}, {3}}) {
		t.Fatalf("decoded grid = %#v, want %#v", got.Grid, [][]int{{1, 2}, {3}})
	}

	invalidCases := []struct {
		name  string
		input string
	}{
		{
			name:  "map key resembling array index with number value",
			input: `{"labels":{"items[0]":1},"items":["value"],"grid":[]}`,
		},
		{
			name:  "dotted map key with null value",
			input: `{"labels":{"a.b":null},"items":[],"grid":[]}`,
		},
		{
			name:  "encoded-looking map key with null value",
			input: `{"labels":{"f1:x;":null},"items":[],"grid":[]}`,
		},
		{
			name:  "array element with number",
			input: `{"labels":{"a[0]":"ok"},"items":[1],"grid":[]}`,
		},
		{
			name:  "nested array element with string",
			input: `{"labels":{},"items":[],"grid":[[1,"bad"]]}`,
		},
		{
			name:  "unknown struct field after map",
			input: `{"labels":{},"items":[],"grid":[],"extra":true}`,
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var invalid schema
			_, err := decodeStrictJSON([]byte(tc.input), &invalid, maxCandidateJSONBytes)
			requireErrorIs(t, err, errStrictJSON)
		})
	}
}

func TestFingerprintValidation_RejectsInvalidSHA256(t *testing.T) {
	fixture := loadCandidateFixture(t)
	valid := fixture.ValidMinimal.CandidateFingerprint
	if err := valid.Validate(); err != nil {
		t.Fatalf("CandidateFingerprint.Validate(valid): %v", err)
	}

	baseCases := []struct {
		name   string
		mutate func(*BaseFingerprint)
	}{
		{name: "prompt uppercase", mutate: func(b *BaseFingerprint) { b.BasePromptSHA256 = "A" + b.BasePromptSHA256[1:] }},
		{name: "skills short", mutate: func(b *BaseFingerprint) { b.BaseSkillsSHA256 = b.BaseSkillsSHA256[:63] }},
		{name: "tool non-hex", mutate: func(b *BaseFingerprint) { b.ToolSchemaSHA256 = "g" + b.ToolSchemaSHA256[1:] }},
		{name: "permission empty", mutate: func(b *BaseFingerprint) { b.PermissionPolicySHA256 = "" }},
		{name: "model extra", mutate: func(b *BaseFingerprint) { b.ModelIdentitySHA256 += "0" }},
		{name: "runtime uppercase", mutate: func(b *BaseFingerprint) { b.RuntimeSchemaSHA256 = "A" + b.RuntimeSchemaSHA256[1:] }},
	}
	for _, tc := range baseCases {
		t.Run(tc.name, func(t *testing.T) {
			base := fixture.ValidMinimal.CandidateFingerprint.Base
			tc.mutate(&base)
			requireErrorIs(t, base.Validate(), ErrInvalidCandidate)
		})
	}

	badDev := valid
	badDev.DevDatasetSHA256 = "not-a-sha256"
	requireErrorIs(t, badDev.Validate(), ErrInvalidCandidate)
}

func TestFinalizeCandidate_CreatedAtCanonicalUTCAndRange(t *testing.T) {
	fixture := loadCandidateFixture(t)

	t.Run("normalizes offset and preserves nanoseconds", func(t *testing.T) {
		raw := fixture.ValidMinimal
		raw.CreatedAt = time.Date(
			2026, time.December, 28, 16, 30, 45, 123456789,
			time.FixedZone("UTC+08:00", 8*60*60),
		)
		finalized, err := FinalizeCandidate(raw)
		if err != nil {
			t.Fatalf("FinalizeCandidate(offset CreatedAt): %v", err)
		}
		want := time.Date(2026, time.December, 28, 8, 30, 45, 123456789, time.UTC)
		if finalized.CreatedAt.Location() != time.UTC ||
			!finalized.CreatedAt.Equal(want) ||
			finalized.CreatedAt.Round(0) != finalized.CreatedAt {
			t.Fatalf("CreatedAt = %#v, want canonical UTC %#v", finalized.CreatedAt, want)
		}
		if finalized.CreatedAt.Nanosecond() != 123456789 {
			t.Fatalf("CreatedAt nanosecond = %d, want 123456789", finalized.CreatedAt.Nanosecond())
		}
		if finalized.ID != minimalCandidateID || finalized.ContentSHA256 != minimalContentSHA256 {
			t.Fatalf("CreatedAt normalization changed derived fields: id=%q sha=%q", finalized.ID, finalized.ContentSHA256)
		}
		if err := ValidateCandidate(finalized); err != nil {
			t.Fatalf("ValidateCandidate(offset normalized): %v", err)
		}
	})

	t.Run("strips real monotonic time and rejects monotonic finalized input", func(t *testing.T) {
		var now time.Time
		func() {
			originalLocal := time.Local
			time.Local = time.UTC
			defer func() {
				time.Local = originalLocal
			}()
			now = time.Now()
		}()
		if !now.Round(0).Equal(now) {
			t.Skip("runtime time.Now did not provide a monotonic clock reading")
		}
		if now.Location() != time.UTC {
			t.Fatalf("test setup monotonic location = %v, want UTC", now.Location())
		}

		raw := fixture.ValidMinimal
		raw.CreatedAt = now
		finalized, err := FinalizeCandidate(raw)
		if err != nil {
			t.Fatalf("FinalizeCandidate(monotonic CreatedAt): %v", err)
		}
		if finalized.CreatedAt.Location() != time.UTC ||
			finalized.CreatedAt.Round(0) != finalized.CreatedAt {
			t.Fatalf("finalized CreatedAt retained non-canonical state: %#v", finalized.CreatedAt)
		}
		if !finalized.CreatedAt.Equal(now) {
			t.Fatalf("finalized CreatedAt = %#v, want instant %#v", finalized.CreatedAt, now)
		}
		if err := ValidateCandidate(finalized); err != nil {
			t.Fatalf("ValidateCandidate(stripped monotonic time): %v", err)
		}

		incoming := finalized
		incoming.CreatedAt = now
		requireErrorIs(t, ValidateCandidate(incoming), ErrInvalidCandidate)
	})

	t.Run("raw JSON offset finalizes to UTC", func(t *testing.T) {
		rawJSON, err := json.Marshal(fixture.ValidMinimal)
		if err != nil {
			t.Fatalf("marshal raw candidate: %v", err)
		}
		input := replaceBytesOnce(
			t,
			rawJSON,
			[]byte(`"created_at":"2026-12-28T08:00:00Z"`),
			[]byte(`"created_at":"2026-12-28T16:00:00+08:00"`),
		)
		decoded, err := DecodeCandidate(input)
		if err != nil {
			t.Fatalf("DecodeCandidate(offset CreatedAt): %v", err)
		}
		want := time.Date(2026, time.December, 28, 8, 0, 0, 0, time.UTC)
		if decoded.CreatedAt.Location() != time.UTC || !decoded.CreatedAt.Equal(want) {
			t.Fatalf("decoded CreatedAt = %#v, want %#v", decoded.CreatedAt, want)
		}
	})

	t.Run("rejects non-UTC finalized timestamp at same instant", func(t *testing.T) {
		finalized, err := FinalizeCandidate(fixture.ValidMinimal)
		if err != nil {
			t.Fatalf("FinalizeCandidate: %v", err)
		}
		sameInstant := finalized
		sameInstant.CreatedAt = finalized.CreatedAt.In(
			time.FixedZone("UTC+08:00", 8*60*60),
		)
		if !sameInstant.CreatedAt.Equal(finalized.CreatedAt) {
			t.Fatal("test setup did not preserve the same instant")
		}
		requireErrorIs(t, ValidateCandidate(sameInstant), ErrInvalidCandidate)
	})

	t.Run("rejects years outside RFC3339 range", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			year int
		}{
			{name: "year -1", year: -1},
			{name: "year 10000", year: 10000},
		} {
			t.Run(tc.name, func(t *testing.T) {
				raw := fixture.ValidMinimal
				raw.CreatedAt = time.Date(tc.year, time.January, 1, 0, 0, 0, 0, time.UTC)
				_, err := FinalizeCandidate(raw)
				requireErrorIs(t, err, ErrInvalidCandidate)
			})
		}
	})

	t.Run("rejects UTC normalization outside RFC3339 range", func(t *testing.T) {
		cases := []struct {
			name string
			time time.Time
		}{
			{
				name: "year 0 in UTC+08 normalizes to year -1",
				time: time.Date(0, time.January, 1, 0, 0, 0, 0, time.FixedZone("UTC+08:00", 8*60*60)),
			},
			{
				name: "year 9999 in UTC-08 normalizes to year 10000",
				time: time.Date(9999, time.December, 31, 23, 59, 59, 0, time.FixedZone("UTC-08:00", -8*60*60)),
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw := fixture.ValidMinimal
				raw.CreatedAt = tc.time
				_, err := FinalizeCandidate(raw)
				requireErrorIs(t, err, ErrInvalidCandidate)
			})
		}
	})

	t.Run("accepts UTC boundaries and round trips nanoseconds", func(t *testing.T) {
		boundaries := []time.Time{
			time.Date(0, time.January, 2, 3, 4, 5, 987654321, time.UTC),
			time.Date(9999, time.December, 31, 23, 59, 59, 999999999, time.UTC),
		}
		for _, created := range boundaries {
			t.Run(fmt.Sprintf("year %d", created.Year()), func(t *testing.T) {
				raw := fixture.ValidMinimal
				raw.CreatedAt = created
				finalized, err := FinalizeCandidate(raw)
				if err != nil {
					t.Fatalf("FinalizeCandidate(year %d): %v", created.Year(), err)
				}
				if finalized.CreatedAt.Location() != time.UTC ||
					!finalized.CreatedAt.Equal(created) ||
					finalized.CreatedAt.Nanosecond() != created.Nanosecond() {
					t.Fatalf("CreatedAt = %#v, want %#v", finalized.CreatedAt, created)
				}
				if err = ValidateCandidate(finalized); err != nil {
					t.Fatalf("ValidateCandidate(year %d): %v", created.Year(), err)
				}

				encoded, err := json.Marshal(finalized)
				if err != nil {
					t.Fatalf("json.Marshal(year %d): %v", created.Year(), err)
				}
				var roundTrip Candidate
				if err := json.Unmarshal(encoded, &roundTrip); err != nil {
					t.Fatalf("json.Unmarshal(year %d): %v", created.Year(), err)
				}
				if err := ValidateCandidate(roundTrip); err != nil {
					t.Fatalf("ValidateCandidate(round trip year %d): %v", created.Year(), err)
				}
				if !reflect.DeepEqual(roundTrip, finalized) {
					t.Fatalf("round trip changed candidate:\ngot  %#v\nwant %#v", roundTrip, finalized)
				}
			})
		}
	})
}

func TestFinalizeCandidate_RejectsInvalidMetadataAndFreeText(t *testing.T) {
	fixture := loadCandidateFixture(t)

	cases := []struct {
		name      string
		mutate    func(*Candidate)
		sensitive bool
	}{
		{name: "schema version", mutate: func(c *Candidate) { c.SchemaVersion = 2 }},
		{name: "project hash", mutate: func(c *Candidate) { c.ProjectIDHash = "bad" }},
		{name: "zero created at", mutate: func(c *Candidate) { c.CreatedAt = time.Time{} }},
		{name: "parent version", mutate: func(c *Candidate) { c.ParentVersionID = "main" }},
		{name: "proposer model", mutate: func(c *Candidate) { c.ProposerModel = "model with spaces" }},
		{name: "prompt version", mutate: func(c *Candidate) { c.ProposerPromptVersion = "bad version" }},
		{name: "request hash", mutate: func(c *Candidate) { c.ProposalRequestSHA256 = "bad" }},
		{name: "empty evidence", mutate: func(c *Candidate) { c.EvidenceIDs = nil }},
		{name: "bad evidence id", mutate: func(c *Candidate) { c.EvidenceIDs = []string{"experience-1"} }},
		{name: "too many evidence ids", mutate: func(c *Candidate) {
			c.EvidenceIDs = make([]string, 21)
			for i := range c.EvidenceIDs {
				c.EvidenceIDs[i] = fmt.Sprintf("exp_%032x", i+1)
			}
		}},
		{name: "empty diagnosis", mutate: func(c *Candidate) { c.Diagnosis = " \t\n " }},
		{name: "long diagnosis", mutate: func(c *Candidate) { c.Diagnosis = strings.Repeat("a", 1025) }},
		{name: "empty expected effect", mutate: func(c *Candidate) { c.ExpectedEffect = "" }},
		{name: "diagnosis control", mutate: func(c *Candidate) { c.Diagnosis = "bad\x00diagnosis" }},
		{name: "expected effect boundary", mutate: func(c *Candidate) {
			c.ExpectedEffect = "Do not emit <experience-context>"
		}},
		{name: "diagnosis secret", mutate: func(c *Candidate) {
			c.Diagnosis = "Authorization: FAKE_TEST_ONLY_METADATA_0004"
		}, sensitive: true},
		{name: "diagnosis zero-width secret", mutate: func(c *Candidate) {
			c.Diagnosis = "Auth\u200borization: FAKE_TEST_ONLY_METADATA_ZW_0013"
		}, sensitive: true},
		{name: "expected effect fullwidth boundary", mutate: func(c *Candidate) {
			c.ExpectedEffect = "Do not emit \uff1cevolution\uff0dguidance\uff1e"
		}},
		{name: "fingerprint", mutate: func(c *Candidate) {
			c.CandidateFingerprint.DevDatasetSHA256 = "bad"
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := fixture.ValidMinimal
			tc.mutate(&candidate)
			_, err := FinalizeCandidate(candidate)
			requireErrorIs(t, err, ErrInvalidCandidate)
			if tc.sensitive {
				requireErrorIs(t, err, ErrSensitiveData)
			}
		})
	}
}

func applyJSONMutation(t *testing.T, input []byte, mutation fixtureJSONMutation) []byte {
	t.Helper()
	out := append([]byte(nil), input...)
	if mutation.ReplaceAll != "" {
		return []byte(mutation.ReplaceAll)
	}
	if mutation.Append != "" {
		return append(out, []byte(mutation.Append)...)
	}
	find := []byte(mutation.Find)
	if mutation.FindHex != "" {
		decoded, err := hex.DecodeString(mutation.FindHex)
		if err != nil {
			t.Fatalf("decode fixture find_hex: %v", err)
		}
		find = decoded
	}
	replace := []byte(mutation.Replace)
	if mutation.ReplaceHex != "" {
		decoded, err := hex.DecodeString(mutation.ReplaceHex)
		if err != nil {
			t.Fatalf("decode fixture replace_hex: %v", err)
		}
		replace = decoded
	}
	if !bytes.Contains(out, find) {
		t.Fatalf("fixture mutation %q did not find %q", mutation.Name, string(find))
	}
	return bytes.Replace(out, find, replace, 1)
}

type testJSONPathStep struct {
	field string
	index int
}

func parseTestJSONPath(t *testing.T, path string) []testJSONPathStep {
	t.Helper()
	parts := strings.Split(path, ".")
	steps := make([]testJSONPathStep, 0, len(parts)+1)
	for _, part := range parts {
		if part == "" {
			t.Fatalf("invalid fixture JSON path %q", path)
		}
		name := part
		index := -1
		if open := strings.IndexByte(part, '['); open >= 0 {
			if !strings.HasSuffix(part, "]") || strings.Count(part, "[") != 1 {
				t.Fatalf("invalid fixture JSON path %q", path)
			}
			parsed, err := strconv.Atoi(part[open+1 : len(part)-1])
			if err != nil || parsed < 0 {
				t.Fatalf("invalid fixture JSON path %q: bad index", path)
			}
			name = part[:open]
			index = parsed
		}
		if name != "" {
			steps = append(steps, testJSONPathStep{field: name})
		}
		if index >= 0 {
			steps = append(steps, testJSONPathStep{index: index})
		}
	}
	if len(steps) == 0 {
		t.Fatalf("invalid fixture JSON path %q", path)
	}
	return steps
}

func setJSONNullAtPath(t *testing.T, input []byte, path string) []byte {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	var root any
	if err := decoder.Decode(&root); err != nil {
		t.Fatalf("decode JSON for path %q: %v", path, err)
	}

	steps := parseTestJSONPath(t, path)
	current := root
	for i, step := range steps {
		last := i == len(steps)-1
		if step.field != "" {
			object, ok := current.(map[string]any)
			if !ok {
				t.Fatalf("fixture JSON path %q expected object at %q", path, step.field)
			}
			value, exists := object[step.field]
			if !exists {
				t.Fatalf("fixture JSON path %q missing field %q", path, step.field)
			}
			if last {
				object[step.field] = nil
				break
			}
			current = value
			continue
		}

		array, ok := current.([]any)
		if !ok || step.index >= len(array) {
			t.Fatalf("fixture JSON path %q expected array index %d", path, step.index)
		}
		if last {
			array[step.index] = nil
			break
		}
		current = array[step.index]
	}

	out, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("marshal mutated JSON for path %q: %v", path, err)
	}
	return out
}
