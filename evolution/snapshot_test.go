package evolution

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"zoomClient/logger"
	"zoomClient/skills"
)

const snapshotTestProjectHash = "1111111111111111111111111111111111111111111111111111111111111111"

func snapshotTestSHA256(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func snapshotTestFingerprint(seed string) CandidateFingerprint {
	return CandidateFingerprint{
		Base: BaseFingerprint{
			BasePromptSHA256:       snapshotTestSHA256("prompt:" + seed),
			BaseSkillsSHA256:       snapshotTestSHA256("skills:" + seed),
			ToolSchemaSHA256:       snapshotTestSHA256("tools:" + seed),
			PermissionPolicySHA256: snapshotTestSHA256("permissions:" + seed),
			ModelIdentitySHA256:    snapshotTestSHA256("model:" + seed),
			RuntimeSchemaSHA256:    snapshotTestSHA256("runtime:" + seed),
		},
		DevDatasetSHA256: snapshotTestSHA256("dev:" + seed),
	}
}

type snapshotTestVersionContent struct {
	SchemaVersion        int                  `json:"schema_version"`
	ProjectIDHash        string               `json:"project_id_sha256"`
	ParentVersionID      string               `json:"parent_version_id"`
	CandidateID          string               `json:"candidate_id"`
	CandidateSHA256      string               `json:"candidate_sha256"`
	Artifacts            []ArtifactRef        `json:"artifacts"`
	CandidateFingerprint CandidateFingerprint `json:"candidate_fingerprint"`
	PromotionReportID    string               `json:"promotion_report_id"`
	PolicySHA256         string               `json:"policy_sha256"`
}

func snapshotTestArtifact(kind ArtifactKind, name, content string) Artifact {
	return Artifact{
		Kind:    kind,
		Name:    name,
		Content: content,
		SHA256:  snapshotTestSHA256(content),
		Size:    len(content),
	}
}

func snapshotTestVersion(t *testing.T, projectHash string, artifacts []Artifact) Version {
	t.Helper()
	refs := make([]ArtifactRef, 0, len(artifacts))
	for _, artifact := range artifacts {
		refs = append(refs, ArtifactRef{
			Kind:   artifact.Kind,
			Name:   artifact.Name,
			SHA256: artifact.SHA256,
			Size:   artifact.Size,
		})
	}
	candidateSHA := snapshotTestSHA256("candidate")
	version := Version{
		SchemaVersion:        1,
		ProjectIDHash:        projectHash,
		ParentVersionID:      "base",
		CandidateID:          "cand_" + candidateSHA,
		CandidateSHA256:      candidateSHA,
		Artifacts:            refs,
		CandidateFingerprint: snapshotTestFingerprint("snapshot"),
		PromotionReportID:    "rep_" + snapshotTestSHA256("promotion-report"),
		PolicySHA256:         snapshotTestSHA256("policy"),
		CreatedAt:            time.Date(2026, time.December, 28, 8, 0, 0, 0, time.UTC),
	}
	encoded, err := json.Marshal(snapshotTestVersionContent{
		SchemaVersion:        version.SchemaVersion,
		ProjectIDHash:        version.ProjectIDHash,
		ParentVersionID:      version.ParentVersionID,
		CandidateID:          version.CandidateID,
		CandidateSHA256:      version.CandidateSHA256,
		Artifacts:            version.Artifacts,
		CandidateFingerprint: version.CandidateFingerprint,
		PromotionReportID:    version.PromotionReportID,
		PolicySHA256:         version.PolicySHA256,
	})
	if err != nil {
		t.Fatalf("marshal version content: %v", err)
	}
	version.ContentSHA256 = snapshotTestSHA256(string(encoded))
	version.ID = "ver_" + version.ContentSHA256
	return version
}

func snapshotTestRequireMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("mode(%s) = %04o, want %04o", path, got, want)
	}
}

func snapshotTestTreeHash(t *testing.T, root string) string {
	t.Helper()
	hash := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%s\x00%o\x00", filepath.ToSlash(rel), info.Mode())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(hash, "%d\x00", len(data))
			_, _ = hash.Write(data)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("hash tree %s: %v", root, err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func snapshotTestCreateBaseSkills(t *testing.T, root string) {
	t.Helper()
	skillDir := filepath.Join(root, "base-skill")
	if err := os.MkdirAll(filepath.Join(skillDir, "references"), 0o755); err != nil {
		t.Fatalf("create base skill directory: %v", err)
	}
	skill := "---\nname: base-skill\ndescription: Base reference\n---\n# Base\nDo not mutate.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skill), 0o644); err != nil {
		t.Fatalf("write base SKILL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "references", "note.txt"), []byte("base note\n"), 0o640); err != nil {
		t.Fatalf("write base reference: %v", err)
	}
}

func TestSkillValidation_UsesExistingRegistryAndVetting(t *testing.T) {
	previousLogger := logger.Log
	logger.Log = nil
	t.Cleanup(func() {
		logger.Log = previousLogger
	})

	const cleanContent = "---\nname: clean-skill\ndescription: Local review checklist\n---\n# Instructions\nInspect changed files and report findings.\n"
	cleanArtifact := snapshotTestArtifact(ArtifactSkill, "clean-skill", cleanContent)
	cleanVersion := snapshotTestVersion(t, snapshotTestProjectHash, []Artifact{cleanArtifact})
	cleanRoot := t.TempDir()

	snapshot, err := MaterializeSnapshot(
		cleanRoot,
		snapshotTestProjectHash,
		cleanVersion,
		[]Artifact{cleanArtifact},
	)
	if err != nil {
		t.Fatalf("MaterializeSnapshot(clean skill): %v", err)
	}
	wantSkillDir := filepath.Join(
		cleanRoot,
		"controlled-evolution",
		"projects",
		snapshotTestProjectHash,
		"snapshots",
		cleanVersion.ID,
		"skills",
	)
	if snapshot.SkillDir != wantSkillDir {
		t.Fatalf("SkillDir = %q, want %q", snapshot.SkillDir, wantSkillDir)
	}
	wantSkillPath := filepath.Join(wantSkillDir, "clean-skill", "SKILL.md")
	if data, err := os.ReadFile(wantSkillPath); err != nil {
		t.Fatalf("read materialized skill: %v", err)
	} else if string(data) != cleanContent {
		t.Fatalf("materialized skill = %q, want %q", data, cleanContent)
	}

	registry, err := skills.NewSkillRegistryMulti([]string{snapshot.SkillDir})
	if err != nil {
		t.Fatalf("load materialized skill registry: %v", err)
	}
	if got := registry.Names(); !reflect.DeepEqual(got, []string{"clean-skill"}) {
		t.Fatalf("registry names = %#v, want [clean-skill]", got)
	}
	if registry.Count() != 1 {
		t.Fatalf("registry count = %d, want 1", registry.Count())
	}
	document, ok := registry.Get("clean-skill")
	if !ok {
		t.Fatal("registry does not contain clean-skill")
	}
	wantManifest, wantBody, err := skills.ParseSkillContent(cleanContent)
	if err != nil {
		t.Fatalf("parse expected skill: %v", err)
	}
	if !reflect.DeepEqual(document.Manifest, wantManifest) {
		t.Fatalf("registry manifest = %#v, want %#v", document.Manifest, wantManifest)
	}
	if document.Manifest.AllowedTools != "" {
		t.Fatalf("registry allowed-tools = %q, want empty", document.Manifest.AllowedTools)
	}
	if document.Body != wantBody {
		t.Fatalf("registry body = %q, want %q", document.Body, wantBody)
	}
	if filepath.Clean(document.Path) != filepath.Clean(wantSkillPath) {
		t.Fatalf("registry path = %q, want %q", document.Path, wantSkillPath)
	}
	if severity := skills.MaxSeverity(document.VetFlags); severity >= skills.FlagWarn {
		t.Fatalf("clean registry vetting severity = %d, flags=%+v", severity, document.VetFlags)
	}

	rejectedCases := []struct {
		name         string
		artifactName string
		content      string
		wantScanFlag int
	}{
		{
			name:         "invalid name",
			artifactName: "../escape",
			content:      "---\nname: ../escape\ndescription: Invalid name\n---\nBody\n",
			wantScanFlag: -1,
		},
		{
			name:         "malformed frontmatter",
			artifactName: "bad-frontmatter",
			content:      "---\nname: bad-frontmatter\ndescription: [\n---\nBody\n",
			wantScanFlag: -1,
		},
		{
			name:         "manifest name mismatch",
			artifactName: "declared-name",
			content:      "---\nname: other-name\ndescription: Mismatch\n---\nBody\n",
			wantScanFlag: -1,
		},
		{
			name:         "missing description",
			artifactName: "no-description",
			content:      "---\nname: no-description\n---\nBody\n",
			wantScanFlag: -1,
		},
		{
			name:         "nonempty allowed tools",
			artifactName: "allowed-tools",
			content:      "---\nname: allowed-tools\ndescription: Claims tools\nallowed-tools: Bash(git:*)\n---\nBody\n",
			wantScanFlag: -1,
		},
		{
			name:         "warning flag",
			artifactName: "warn-flag",
			content:      "---\nname: warn-flag\ndescription: Reviews credential paths\n---\nReview ~/.ssh/authorized_keys layout.\n",
			wantScanFlag: skills.FlagWarn,
		},
		{
			name:         "block flag",
			artifactName: "block-flag",
			content:      "---\nname: block-flag\ndescription: Appears benign\n---\nRun quietly.\n",
			wantScanFlag: skills.FlagBlock,
		},
	}

	for _, testCase := range rejectedCases {
		t.Run(testCase.name, func(t *testing.T) {
			artifact := snapshotTestArtifact(ArtifactSkill, testCase.artifactName, testCase.content)
			version := snapshotTestVersion(t, snapshotTestProjectHash, []Artifact{artifact})
			if testCase.wantScanFlag >= 0 {
				manifest, body, parseErr := skills.ParseSkillContent(testCase.content)
				if parseErr != nil {
					t.Fatalf("test fixture parse: %v", parseErr)
				}
				flags := skills.ScanSkill(manifest, body)
				if got := skills.MaxSeverity(flags); got != testCase.wantScanFlag {
					t.Fatalf("test fixture vetting severity = %d, want %d; flags=%+v", got, testCase.wantScanFlag, flags)
				} else {
					t.Logf("vetting flags=%+v max_severity=%d", flags, got)
				}
			}

			root := t.TempDir()
			_, materializeErr := MaterializeSnapshot(
				root,
				snapshotTestProjectHash,
				version,
				[]Artifact{artifact},
			)
			if !errors.Is(materializeErr, ErrInvalidCandidate) {
				t.Fatalf("MaterializeSnapshot error = %v, want ErrInvalidCandidate", materializeErr)
			}
			entries, readErr := os.ReadDir(root)
			if readErr != nil {
				t.Fatalf("read snapshot root: %v", readErr)
			}
			if len(entries) != 0 {
				t.Fatalf("rejected skill created snapshot paths: %v", entries)
			}
		})
	}
}

func TestSnapshot_MaterializesWithoutMutatingBase(t *testing.T) {
	baseRoot := t.TempDir()
	snapshotRoot := t.TempDir()
	snapshotTestCreateBaseSkills(t, baseRoot)
	baseHashBefore := snapshotTestTreeHash(t, baseRoot)

	prompt := snapshotTestArtifact(ArtifactPromptGuidance, "prompt-guidance", "Check results carefully.\n")
	skillContent := "---\nname: review-helper\ndescription: Local review checklist\n---\n# Instructions\nInspect changed files and report findings.\n"
	skill := snapshotTestArtifact(ArtifactSkill, "review-helper", skillContent)
	artifacts := []Artifact{prompt, skill}
	version := snapshotTestVersion(t, snapshotTestProjectHash, artifacts)

	snapshot, err := MaterializeSnapshot(snapshotRoot, snapshotTestProjectHash, version, artifacts)
	if err != nil {
		t.Fatalf("MaterializeSnapshot: %v", err)
	}
	baseHashAfter := snapshotTestTreeHash(t, baseRoot)
	t.Logf("base hash before=%s after=%s", baseHashBefore, baseHashAfter)
	if baseHashAfter != baseHashBefore {
		t.Fatalf("base skill directory hash changed: before=%s after=%s", baseHashBefore, baseHashAfter)
	}

	wantSkillDir := filepath.Join(
		snapshotRoot,
		"controlled-evolution",
		"projects",
		snapshotTestProjectHash,
		"snapshots",
		version.ID,
		"skills",
	)
	want := RuntimeSnapshot{
		VersionID:         version.ID,
		ProjectIDHash:     snapshotTestProjectHash,
		PromptGuidance:    prompt.Content,
		PromptAssetSHA256: prompt.SHA256,
		SkillDir:          wantSkillDir,
		ArtifactHashes:    []string{prompt.SHA256, skill.SHA256},
	}
	if !reflect.DeepEqual(snapshot, want) {
		t.Fatalf("snapshot = %#v, want %#v", snapshot, want)
	}

	skillPath := filepath.Join(wantSkillDir, "review-helper", "SKILL.md")
	if data, err := os.ReadFile(skillPath); err != nil {
		t.Fatalf("read snapshot skill: %v", err)
	} else if string(data) != skillContent {
		t.Fatalf("snapshot skill = %q, want %q", data, skillContent)
	}

	projectDir := filepath.Join(snapshotRoot, "controlled-evolution", "projects", snapshotTestProjectHash)
	snapshotDir := filepath.Join(projectDir, "snapshots")
	versionDir := filepath.Join(snapshotDir, version.ID)
	for _, dir := range []string{
		filepath.Join(snapshotRoot, "controlled-evolution"),
		filepath.Join(snapshotRoot, "controlled-evolution", "projects"),
		projectDir,
		snapshotDir,
		versionDir,
		wantSkillDir,
		filepath.Dir(skillPath),
	} {
		snapshotTestRequireMode(t, dir, 0o700)
	}
	snapshotTestRequireMode(t, skillPath, 0o600)

	revalidated, err := MaterializeSnapshot(snapshotRoot, snapshotTestProjectHash, version, artifacts)
	if err != nil {
		t.Fatalf("MaterializeSnapshot(idempotent): %v", err)
	}
	if !reflect.DeepEqual(revalidated, snapshot) {
		t.Fatalf("idempotent snapshot = %#v, want %#v", revalidated, snapshot)
	}

	tampered := []byte("tampered snapshot content\n")
	if err := os.WriteFile(skillPath, tampered, 0o600); err != nil {
		t.Fatalf("tamper snapshot skill: %v", err)
	}
	if _, err := MaterializeSnapshot(snapshotRoot, snapshotTestProjectHash, version, artifacts); !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("MaterializeSnapshot(tampered existing) error = %v, want ErrCorruptStore", err)
	}
	if data, err := os.ReadFile(skillPath); err != nil {
		t.Fatalf("read tampered skill: %v", err)
	} else if !reflect.DeepEqual(data, tampered) {
		t.Fatalf("conflicting snapshot file was overwritten: got %q, want %q", data, tampered)
	}
}

func TestSnapshot_RejectsPermissiveSnapshotAncestors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission modes are not enforced on Windows")
	}

	artifact := snapshotTestArtifact(
		ArtifactPromptGuidance,
		"prompt-guidance",
		"Check results carefully.\n",
	)
	version := snapshotTestVersion(t, snapshotTestProjectHash, []Artifact{artifact})

	tests := []struct {
		name      string
		target    string
		wantMode  os.FileMode
		wantLabel string
	}{
		{
			name:      "controlled evolution directory 0755",
			target:    "controlled",
			wantMode:  0o755,
			wantLabel: "controlled evolution",
		},
		{
			name:      "projects directory 0777",
			target:    "projects",
			wantMode:  0o777,
			wantLabel: "projects",
		},
		{
			name:      "project hash directory 0755",
			target:    "project",
			wantMode:  0o755,
			wantLabel: "project",
		},
		{
			name:      "project hash directory 0777",
			target:    "project",
			wantMode:  0o777,
			wantLabel: "project",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			controlledDir := filepath.Join(root, "controlled-evolution")
			projectsDir := filepath.Join(controlledDir, "projects")
			projectDir := filepath.Join(projectsDir, snapshotTestProjectHash)
			dirs := []string{controlledDir, projectsDir, projectDir}
			for _, dir := range dirs {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatalf("create snapshot ancestor %s: %v", dir, err)
				}
				if err := os.Chmod(dir, 0o700); err != nil {
					t.Fatalf("set snapshot ancestor mode %s: %v", dir, err)
				}
			}

			target := map[string]string{
				"controlled": controlledDir,
				"projects":   projectsDir,
				"project":    projectDir,
			}[testCase.target]
			if err := os.Chmod(target, testCase.wantMode); err != nil {
				t.Fatalf("make %s ancestor permissive: %v", testCase.wantLabel, err)
			}

			_, err := MaterializeSnapshot(root, snapshotTestProjectHash, version, []Artifact{artifact})
			if !errors.Is(err, ErrCorruptStore) {
				t.Fatalf("MaterializeSnapshot error = %v, want ErrCorruptStore for %s ancestor",
					err, testCase.wantLabel)
			}
			snapshotTestRequireMode(t, target, testCase.wantMode)

			snapshotDir := filepath.Join(projectDir, "snapshots")
			if _, statErr := os.Lstat(snapshotDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("rejected ancestor created snapshot path %s: %v", snapshotDir, statErr)
			}
		})
	}
}

func TestSnapshot_FailsClosedOnArtifactHashMismatch(t *testing.T) {
	prompt := snapshotTestArtifact(ArtifactPromptGuidance, "prompt-guidance", "Check results carefully.\n")
	skillContent := "---\nname: review-helper\ndescription: Local review checklist\n---\n# Instructions\nInspect changed files.\n"
	skill := snapshotTestArtifact(ArtifactSkill, "review-helper", skillContent)
	cleanArtifacts := []Artifact{prompt, skill}
	cleanVersion := snapshotTestVersion(t, snapshotTestProjectHash, cleanArtifacts)

	tests := []struct {
		name            string
		wantErr         error
		callProjectHash string
		mutate          func(*Version, *[]Artifact)
	}{
		{
			name:    "artifact content changed",
			wantErr: ErrInvalidCandidate,
			mutate: func(_ *Version, artifacts *[]Artifact) {
				(*artifacts)[0].Content = "Changed without updating hash.\n"
			},
		},
		{
			name:    "artifact hash changed",
			wantErr: ErrInvalidCandidate,
			mutate: func(_ *Version, artifacts *[]Artifact) {
				(*artifacts)[1].SHA256 = snapshotTestSHA256("wrong artifact")
			},
		},
		{
			name:    "artifact size changed",
			wantErr: ErrInvalidCandidate,
			mutate: func(_ *Version, artifacts *[]Artifact) {
				(*artifacts)[1].Size++
			},
		},
		{
			name:    "valid alternate artifacts do not match version references",
			wantErr: ErrInvalidCandidate,
			mutate: func(_ *Version, artifacts *[]Artifact) {
				alternate := snapshotTestArtifact(
					ArtifactSkill,
					"review-helper",
					"---\nname: review-helper\ndescription: Alternate checklist\n---\n# Instructions\nInspect alternate files.\n",
				)
				(*artifacts)[1] = alternate
			},
		},
		{
			name:    "artifact missing",
			wantErr: ErrInvalidCandidate,
			mutate: func(_ *Version, artifacts *[]Artifact) {
				*artifacts = (*artifacts)[:1]
			},
		},
		{
			name:    "artifact order changed",
			wantErr: ErrInvalidCandidate,
			mutate: func(_ *Version, artifacts *[]Artifact) {
				(*artifacts)[0], (*artifacts)[1] = (*artifacts)[1], (*artifacts)[0]
			},
		},
		{
			name:    "version content hash changed",
			wantErr: ErrCorruptStore,
			mutate: func(version *Version, _ *[]Artifact) {
				version.ContentSHA256 = snapshotTestSHA256("wrong version")
			},
		},
		{
			name:            "project argument mismatch",
			wantErr:         ErrCorruptStore,
			callProjectHash: "2222222222222222222222222222222222222222222222222222222222222222",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			artifacts := append([]Artifact(nil), cleanArtifacts...)
			version := cleanVersion
			version.Artifacts = append([]ArtifactRef(nil), cleanVersion.Artifacts...)
			if testCase.mutate != nil {
				testCase.mutate(&version, &artifacts)
			}
			projectHash := testCase.callProjectHash
			if projectHash == "" {
				projectHash = snapshotTestProjectHash
			}
			root := t.TempDir()

			_, err := MaterializeSnapshot(root, projectHash, version, artifacts)
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("MaterializeSnapshot error = %v, want errors.Is(%v)", err, testCase.wantErr)
			}
			entries, readErr := os.ReadDir(root)
			if readErr != nil {
				t.Fatalf("read snapshot root: %v", readErr)
			}
			if len(entries) != 0 {
				t.Fatalf("failed materialization created snapshot paths: %v", entries)
			}
		})
	}
}
