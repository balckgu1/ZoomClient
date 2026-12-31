package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"zoomClient/evolution"
)

const (
	maxDevDatasetManifestBytes   = 8 << 20
	maxDevDatasetCases           = 10000
	maxDevDatasetListValues      = 1024
	maxDevDatasetListValueBytes  = 256
	maxDevDatasetPublicTaskBytes = 64 << 10
	maxDevDatasetIdentifierBytes = 128
)

var (
	devDatasetIdentifierRe = regexp.MustCompile(
		`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`,
	)
	devDatasetTaskClassRe = regexp.MustCompile(
		`^[a-z0-9][a-z0-9_-]{0,63}$`,
	)
	devDatasetSecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bauthorization\b["']?\s*[:=]\s*\S+`),
		regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=_-]{6,}`),
		regexp.MustCompile(`(?i)\b(?:set-)?cookie\b["']?\s*[:=]\s*\S+`),
		regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`(?i)\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`),
		regexp.MustCompile(`(?i)\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		regexp.MustCompile(`(?i)\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`(?i)\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
		regexp.MustCompile(`(?i)\bAIza[0-9A-Za-z_-]{16,}\b`),
		regexp.MustCompile(`(?i)\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
		regexp.MustCompile(`(?i)\bglpat-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`(?i)\bnpm_[A-Za-z0-9]{16,}\b`),
		regexp.MustCompile(`(?i)\bhf_[A-Za-z0-9]{16,}\b`),
		regexp.MustCompile(`(?i)\bya29\.[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`(?i)\bSK[0-9a-f]{32}\b`),
		regexp.MustCompile(`(?i)\b(?:dop|doo)_v1_[a-f0-9]{64}\b`),
		regexp.MustCompile(`(?i)\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
		regexp.MustCompile(`(?i)\b(?:api[\s_-]?key|api[\s_-]?token|apikey|secret(?:[\s_-]?key)?|client[\s_-]?secret|accountkey|sharedaccesskey|private[\s_-]?key|password|passwd|pwd|access[\s_-]?token|refresh[\s_-]?token|auth[\s_-]?token|id[\s_-]?token|token)\b["']?\s*[:=]\s*["']?[^\s"',;]{1,}`),
		regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/@]+@`),
		regexp.MustCompile(`(?i)(?:hidden[\s_-]?(?:test|sentinel)|secret[\s_-]?sentinel|test[\s_-]?sentinel|sentinel[\s_-]?value|do[\s_-]?not[\s_-]?leak|fake[\s_-]?secret)`),
		regexp.MustCompile(`(?i)\b[A-Z][A-Z0-9_]*SENTINEL[A-Z0-9_]*\b`),
	}
	devDatasetHiddenProposalMarkers = []string{
		"d_promo/private/",
		"d_final/private/",
		"hidden-verifier.py",
		"hidden_tests/private_cases.json",
		"private_cases.json",
		"tools.toolregister",
		"tools/toolregister",
		"subagent.subagent",
		"subagent/subagent",
		"raw_tool_output",
		"reasoningcontent",
		"reasoning_content",
	}
	devDatasetForbiddenBoundaryFragments = []string{
		"<evolution-guidance",
		"</evolution-guidance>",
		"<experience-context",
		"</experience-context>",
	}
)

type devDatasetSource struct {
	dataRoot string
}

func newDevDatasetSource(dataRoot string) *devDatasetSource {
	return &devDatasetSource{dataRoot: dataRoot}
}

type devDatasetManifest struct {
	ManifestVersion int
	ID              string
	Version         string
	Role            evolution.DatasetRole
	CaseCount       int
	Cases           []evolution.DevCaseView
}

type devDatasetCanonicalPayload struct {
	ManifestVersion int                     `json:"manifest_version"`
	ID              string                  `json:"id"`
	Version         string                  `json:"version"`
	Role            evolution.DatasetRole   `json:"role"`
	CaseCount       int                     `json:"case_count"`
	Cases           []evolution.DevCaseView `json:"cases"`
}

func (s *devDatasetSource) LoadDevDataset(
	ctx context.Context,
	id string,
	version string,
) (evolution.DevDatasetSnapshot, error) {
	if err := devDatasetContextError(ctx); err != nil {
		return evolution.DevDatasetSnapshot{}, err
	}
	if s == nil || !devDatasetValidRoot(s.dataRoot) {
		return evolution.DevDatasetSnapshot{}, devDatasetInvalidConfig(
			"dev dataset root",
		)
	}
	if err := validateDevDatasetRequestComponent(
		id,
		"dev dataset id",
	); err != nil {
		return evolution.DevDatasetSnapshot{}, err
	}
	if err := validateDevDatasetRequestComponent(
		version,
		"dev dataset version",
	); err != nil {
		return evolution.DevDatasetSnapshot{}, err
	}

	data, err := s.readManifest(ctx, id, version)
	if err != nil {
		return evolution.DevDatasetSnapshot{}, err
	}
	manifest, err := decodeDevDatasetManifest(data, id, version)
	if err != nil {
		return evolution.DevDatasetSnapshot{}, err
	}
	hash, err := devDatasetManifestSHA256(manifest)
	if err != nil {
		return evolution.DevDatasetSnapshot{}, err
	}
	if err := devDatasetContextError(ctx); err != nil {
		return evolution.DevDatasetSnapshot{}, err
	}
	return evolution.DevDatasetSnapshot{
		Ref: evolution.DatasetRef{
			ID:        manifest.ID,
			Version:   manifest.Version,
			Role:      evolution.DatasetDev,
			SHA256:    hash,
			CaseCount: len(manifest.Cases),
		},
		Cases: manifest.Cases,
	}, nil
}

func devDatasetContextError(ctx context.Context) error {
	if ctx == nil {
		return devDatasetInvalidConfig("dev dataset context")
	}
	return ctx.Err()
}

func devDatasetValidRoot(root string) bool {
	return root != "" &&
		utf8.ValidString(root) &&
		!strings.ContainsRune(root, 0) &&
		filepath.IsAbs(root)
}

func validateDevDatasetRequestComponent(value, label string) error {
	if err := validateDevDatasetIdentifier(
		value,
		label,
		evolution.ErrInvalidConfig,
	); err != nil {
		return err
	}
	if value == "." ||
		value == ".." ||
		len(value) > maxDevDatasetIdentifierBytes ||
		strings.ContainsAny(value, `/\:`) ||
		strings.HasSuffix(value, ".") ||
		strings.HasSuffix(value, " ") ||
		filepath.VolumeName(value) != "" ||
		filepath.IsAbs(value) ||
		!filepath.IsLocal(value) ||
		devDatasetWindowsReservedName(value) {
		return devDatasetInvalidConfig(label)
	}
	return nil
}

func devDatasetWindowsReservedName(value string) bool {
	base := value
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	base = strings.ToUpper(base)
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 &&
		(base[:3] == "COM" || base[:3] == "LPT") &&
		base[3] >= '1' && base[3] <= '9' {
		return true
	}
	return false
}

func (s *devDatasetSource) readManifest(
	ctx context.Context,
	id string,
	version string,
) (data []byte, returnErr error) {
	rootPath := filepath.Clean(s.dataRoot)
	rootInfo, err := os.Lstat(rootPath)
	if err != nil {
		return nil, devDatasetMapFilesystemError(err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return nil, devDatasetInvalidConfig("dev dataset root")
	}
	canonicalRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, devDatasetInvalidConfig("dev dataset root")
	}
	canonicalRoot, err = filepath.EvalSymlinks(canonicalRoot)
	if err != nil {
		return nil, devDatasetInvalidConfig("dev dataset root")
	}

	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, devDatasetMapFilesystemError(err)
	}
	openedRootInfo, err := root.Stat(".")
	if err != nil ||
		openedRootInfo.Mode()&os.ModeSymlink != 0 ||
		!openedRootInfo.IsDir() ||
		!os.SameFile(rootInfo, openedRootInfo) {
		return nil, devDatasetCloseWithError(
			root,
			devDatasetInvalidConfig("dev dataset root"),
		)
	}
	afterRootInfo, err := os.Lstat(rootPath)
	if err != nil ||
		afterRootInfo.Mode()&os.ModeSymlink != 0 ||
		!afterRootInfo.IsDir() ||
		!os.SameFile(rootInfo, afterRootInfo) ||
		!os.SameFile(openedRootInfo, afterRootInfo) {
		return nil, devDatasetCloseWithError(
			root,
			devDatasetInvalidConfig("dev dataset root"),
		)
	}
	roots := []*os.Root{root}
	defer func() {
		if closeErr := devDatasetCloseRoots(roots); closeErr != nil &&
			returnErr == nil {
			data = nil
			returnErr = closeErr
		}
	}()

	current := root
	components := []string{"controlled-evolution", "datasets", id, version}
	for _, component := range components {
		next, openErr := devDatasetOpenChildDir(current, component)
		if openErr != nil {
			return nil, openErr
		}
		roots = append(roots, next)
		current = next
	}

	candidateDirPath := filepath.Join(
		rootPath,
		"controlled-evolution",
		"datasets",
		id,
		version,
	)
	canonicalCandidateDir, err := filepath.EvalSymlinks(candidateDirPath)
	if err != nil {
		return nil, devDatasetInvalidConfig("dev dataset path")
	}
	if !devDatasetPathContained(canonicalRoot, canonicalCandidateDir) {
		return nil, devDatasetInvalidConfig("dev dataset path")
	}

	manifestPath := filepath.Join(candidateDirPath, "manifest.json")
	file, err := devDatasetOpenManifest(current, manifestPath, canonicalRoot)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && returnErr == nil {
			data = nil
			returnErr = closeErr
		}
	}()

	if contextErr := devDatasetContextError(ctx); contextErr != nil {
		return nil, contextErr
	}
	data, err = io.ReadAll(
		io.LimitReader(file, maxDevDatasetManifestBytes+1),
	)
	if err != nil {
		return nil, devDatasetInvalidConfig("dev dataset manifest read")
	}
	if len(data) > maxDevDatasetManifestBytes {
		return nil, devDatasetInvalidCandidate("dev dataset manifest size")
	}
	if contextErr := devDatasetContextError(ctx); contextErr != nil {
		return nil, contextErr
	}
	return data, nil
}

func devDatasetCloseWithError(closer io.Closer, primary error) error {
	closeErr := closer.Close()
	if primary != nil {
		return primary
	}
	if closeErr != nil {
		return devDatasetInvalidConfig("dev dataset close")
	}
	return nil
}

func devDatasetCloseRoots(roots []*os.Root) error {
	var closeErr error
	for i := len(roots) - 1; i >= 0; i-- {
		if err := roots[i].Close(); err != nil && closeErr == nil {
			closeErr = devDatasetInvalidConfig("dev dataset close")
		}
	}
	return closeErr
}

func devDatasetOpenChildDir(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, devDatasetMapFilesystemError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, devDatasetInvalidConfig("dev dataset path component")
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, devDatasetMapFilesystemError(err)
	}
	openedInfo, err := child.Stat(".")
	if err != nil ||
		openedInfo.Mode()&os.ModeSymlink != 0 ||
		!openedInfo.IsDir() ||
		!os.SameFile(info, openedInfo) {
		return nil, devDatasetCloseWithError(
			child,
			devDatasetInvalidConfig("dev dataset path component"),
		)
	}
	afterInfo, err := parent.Lstat(name)
	if err != nil ||
		afterInfo.Mode()&os.ModeSymlink != 0 ||
		!afterInfo.IsDir() ||
		!os.SameFile(info, afterInfo) {
		return nil, devDatasetCloseWithError(
			child,
			devDatasetInvalidConfig("dev dataset path component"),
		)
	}
	return child, nil
}

func devDatasetOpenManifest(
	parent *os.Root,
	manifestPath string,
	canonicalRoot string,
) (*os.File, error) {
	info, err := parent.Lstat("manifest.json")
	if err != nil {
		return nil, devDatasetMapFilesystemError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, devDatasetInvalidConfig("dev dataset manifest path")
	}
	if info.Size() > maxDevDatasetManifestBytes {
		return nil, devDatasetInvalidCandidate("dev dataset manifest size")
	}
	file, err := parent.Open("manifest.json")
	if err != nil {
		return nil, devDatasetMapFilesystemError(err)
	}
	openedInfo, err := file.Stat()
	if err != nil ||
		openedInfo.Mode()&os.ModeSymlink != 0 ||
		!openedInfo.Mode().IsRegular() ||
		!os.SameFile(info, openedInfo) {
		return nil, devDatasetCloseWithError(
			file,
			devDatasetInvalidConfig("dev dataset manifest path"),
		)
	}
	if openedInfo.Size() > maxDevDatasetManifestBytes {
		return nil, devDatasetCloseWithError(
			file,
			devDatasetInvalidCandidate("dev dataset manifest size"),
		)
	}
	afterInfo, err := parent.Lstat("manifest.json")
	if err != nil ||
		afterInfo.Mode()&os.ModeSymlink != 0 ||
		!afterInfo.Mode().IsRegular() ||
		!os.SameFile(info, afterInfo) {
		return nil, devDatasetCloseWithError(
			file,
			devDatasetInvalidConfig("dev dataset manifest path"),
		)
	}
	canonicalManifest, err := filepath.EvalSymlinks(manifestPath)
	if err != nil ||
		!devDatasetPathContained(canonicalRoot, canonicalManifest) {
		return nil, devDatasetCloseWithError(
			file,
			devDatasetInvalidConfig("dev dataset manifest path"),
		)
	}
	return file, nil
}

func devDatasetMapFilesystemError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return devDatasetNotFound("dev dataset manifest")
	}
	return devDatasetInvalidConfig("dev dataset path")
}

func devDatasetPathContained(root, candidate string) bool {
	cleanRoot := filepath.Clean(root)
	cleanCandidate := filepath.Clean(candidate)
	if runtime.GOOS == "windows" {
		cleanRoot = strings.ToLower(cleanRoot)
		cleanCandidate = strings.ToLower(cleanCandidate)
	}
	rel, err := filepath.Rel(cleanRoot, cleanCandidate)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	return filepath.IsLocal(rel)
}

func decodeDevDatasetManifest(
	data []byte,
	wantID string,
	wantVersion string,
) (devDatasetManifest, error) {
	if !utf8.Valid(data) || len(data) > maxDevDatasetManifestBytes {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest content",
		)
	}
	rootKeys, err := inspectEvolveStrictJSON(data)
	if err != nil {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest json",
		)
	}
	expectedRootKeys := [...]string{
		"manifest_version",
		"id",
		"version",
		"role",
		"case_count",
		"cases",
	}
	if !devDatasetExactKeys(rootKeys, expectedRootKeys[:]...) {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest fields",
		)
	}

	var rawRoot map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawRoot); err != nil || rawRoot == nil {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest json",
		)
	}
	if !devDatasetExactRawKeys(rawRoot, expectedRootKeys[:]...) {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest fields",
		)
	}

	versionValue, ok := devDatasetDecodeInteger(
		rawRoot["manifest_version"],
	)
	if !ok || versionValue != 1 {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest version",
		)
	}
	idValue, ok := devDatasetDecodeString(rawRoot["id"])
	if !ok {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest id",
		)
	}
	versionString, ok := devDatasetDecodeString(rawRoot["version"])
	if !ok {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest version",
		)
	}
	roleValue, ok := devDatasetDecodeString(rawRoot["role"])
	if !ok || roleValue != string(evolution.DatasetDev) {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest role",
		)
	}
	caseCountValue, ok := devDatasetDecodeInteger(rawRoot["case_count"])
	if !ok ||
		caseCountValue < 1 ||
		caseCountValue > maxDevDatasetCases {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest case count",
		)
	}
	rawCases, ok := devDatasetDecodeArray(rawRoot["cases"])
	if !ok || caseCountValue != len(rawCases) {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest case count",
		)
	}
	if idValue != wantID || versionString != wantVersion {
		return devDatasetManifest{}, devDatasetInvalidCandidate(
			"dev dataset manifest reference",
		)
	}
	if err := validateDevDatasetIdentifier(
		idValue,
		"dev dataset manifest id",
		evolution.ErrInvalidCandidate,
	); err != nil {
		return devDatasetManifest{}, err
	}
	if err := validateDevDatasetIdentifier(
		versionString,
		"dev dataset manifest version",
		evolution.ErrInvalidCandidate,
	); err != nil {
		return devDatasetManifest{}, err
	}

	expectedCaseKeys := [...]string{
		"case_id",
		"task_class",
		"public_task",
		"public_test_names",
		"failure_codes",
	}
	cases := make([]evolution.DevCaseView, 0, len(rawCases))
	seen := make(map[string]struct{}, len(rawCases))
	for _, rawCase := range rawCases {
		if bytes.Equal(bytes.TrimSpace(rawCase), []byte("null")) {
			return devDatasetManifest{}, devDatasetInvalidCandidate(
				"dev dataset case",
			)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rawCase, &fields); err != nil ||
			fields == nil ||
			!devDatasetExactRawKeys(fields, expectedCaseKeys[:]...) {
			return devDatasetManifest{}, devDatasetInvalidCandidate(
				"dev dataset case fields",
			)
		}
		caseID, ok := devDatasetDecodeString(fields["case_id"])
		if !ok {
			return devDatasetManifest{}, devDatasetInvalidCandidate(
				"dev dataset case",
			)
		}
		taskClass, ok := devDatasetDecodeString(fields["task_class"])
		if !ok {
			return devDatasetManifest{}, devDatasetInvalidCandidate(
				"dev dataset case",
			)
		}
		publicTask, ok := devDatasetDecodeString(fields["public_task"])
		if !ok {
			return devDatasetManifest{}, devDatasetInvalidCandidate(
				"dev dataset case",
			)
		}
		publicTestNames, ok := devDatasetDecodeStringList(
			fields["public_test_names"],
		)
		if !ok {
			return devDatasetManifest{}, devDatasetInvalidCandidate(
				"dev dataset case",
			)
		}
		failureCodes, ok := devDatasetDecodeStringList(
			fields["failure_codes"],
		)
		if !ok {
			return devDatasetManifest{}, devDatasetInvalidCandidate(
				"dev dataset case",
			)
		}
		view := evolution.DevCaseView{
			CaseID:          caseID,
			TaskClass:       taskClass,
			PublicTask:      publicTask,
			PublicTestNames: publicTestNames,
			FailureCodes:    failureCodes,
		}
		if err := validateDevDatasetCase(view); err != nil {
			return devDatasetManifest{}, err
		}
		if _, duplicate := seen[caseID]; duplicate {
			return devDatasetManifest{}, devDatasetInvalidCandidate(
				"duplicate dev dataset case",
			)
		}
		seen[caseID] = struct{}{}
		cases = append(cases, view)
	}
	sort.Slice(cases, func(i, j int) bool {
		return cases[i].CaseID < cases[j].CaseID
	})

	return devDatasetManifest{
		ManifestVersion: versionValue,
		ID:              idValue,
		Version:         versionString,
		Role:            evolution.DatasetDev,
		CaseCount:       caseCountValue,
		Cases:           cases,
	}, nil
}

func devDatasetExactKeys(keys map[string]struct{}, expected ...string) bool {
	if keys == nil || len(keys) != len(expected) {
		return false
	}
	for _, key := range expected {
		if _, ok := keys[key]; !ok {
			return false
		}
	}
	return true
}

func devDatasetExactRawKeys(
	fields map[string]json.RawMessage,
	expected ...string,
) bool {
	if fields == nil || len(fields) != len(expected) {
		return false
	}
	for _, key := range expected {
		if _, ok := fields[key]; !ok {
			return false
		}
	}
	return true
}

func devDatasetDecodeInteger(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 ||
		trimmed[0] == '"' ||
		bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	value, err := strconv.Atoi(string(trimmed))
	if err != nil {
		return 0, false
	}
	return value, true
}

func devDatasetDecodeString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func devDatasetDecodeArray(raw json.RawMessage) ([]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var values []json.RawMessage
	if err := json.Unmarshal(trimmed, &values); err != nil {
		return nil, false
	}
	return values, true
}

func devDatasetDecodeStringList(raw json.RawMessage) ([]string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return []string{}, true
	}
	rawValues, ok := devDatasetDecodeArray(trimmed)
	if !ok {
		return nil, false
	}
	values := make([]string, 0, len(rawValues))
	for _, rawValue := range rawValues {
		value, ok := devDatasetDecodeString(rawValue)
		if !ok {
			return nil, false
		}
		values = append(values, value)
	}
	return values, true
}

func validateDevDatasetCase(view evolution.DevCaseView) error {
	if err := validateDevDatasetIdentifier(
		view.CaseID,
		"dev dataset case id",
		evolution.ErrInvalidCandidate,
	); err != nil {
		return err
	}
	if err := validateDevDatasetTaskClass(
		view.TaskClass,
		"dev dataset task class",
	); err != nil {
		return err
	}
	if err := validateDevDatasetPublicText(
		view.PublicTask,
		"dev dataset public task",
		false,
		maxDevDatasetPublicTaskBytes,
		evolution.ErrInvalidCandidate,
	); err != nil {
		return err
	}
	if err := validateDevDatasetStringList(
		view.PublicTestNames,
		"dev dataset public test names",
	); err != nil {
		return err
	}
	if err := validateDevDatasetStringList(
		view.FailureCodes,
		"dev dataset failure codes",
	); err != nil {
		return err
	}
	return nil
}

func validateDevDatasetIdentifier(
	value string,
	label string,
	sentinel error,
) error {
	if err := validateDevDatasetSingleLinePublicText(
		value,
		label,
		maxDevDatasetIdentifierBytes,
		sentinel,
	); err != nil {
		return err
	}
	if !devDatasetIdentifierRe.MatchString(value) {
		return fmt.Errorf("%w: %s", sentinel, label)
	}
	return nil
}

func validateDevDatasetTaskClass(value, label string) error {
	if err := validateDevDatasetSingleLinePublicText(
		value,
		label,
		maxDevDatasetIdentifierBytes,
		evolution.ErrInvalidCandidate,
	); err != nil {
		return err
	}
	if !devDatasetTaskClassRe.MatchString(value) {
		return devDatasetInvalidCandidate(label)
	}
	return nil
}

func validateDevDatasetStringList(values []string, label string) error {
	if len(values) > maxDevDatasetListValues {
		return devDatasetInvalidCandidate(label + " count")
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if err := validateDevDatasetSingleLinePublicText(
			value,
			label,
			maxDevDatasetListValueBytes,
			evolution.ErrInvalidCandidate,
		); err != nil {
			return err
		}
		if _, duplicate := seen[value]; duplicate {
			return devDatasetInvalidCandidate("duplicate " + label)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func validateDevDatasetSingleLinePublicText(
	value string,
	label string,
	maxBytes int,
	sentinel error,
) error {
	if err := validateDevDatasetPublicText(
		value,
		label,
		false,
		maxBytes,
		sentinel,
	); err != nil {
		return err
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: %s control character", sentinel, label)
		}
	}
	return nil
}

func validateDevDatasetPublicText(
	value string,
	label string,
	allowEmpty bool,
	maxBytes int,
	sentinel error,
) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: %s utf-8", sentinel, label)
	}
	if len(value) > maxBytes ||
		(!allowEmpty && strings.TrimSpace(value) == "") {
		return fmt.Errorf("%w: %s size", sentinel, label)
	}
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return fmt.Errorf("%w: %s control character", sentinel, label)
		}
	}
	if devDatasetContainsSecret(value) {
		return devDatasetSensitiveError(sentinel)
	}
	if devDatasetContainsHiddenProposalMarker(value) {
		return devDatasetSensitiveError(sentinel)
	}
	if devDatasetContainsForbiddenBoundary(value) {
		return fmt.Errorf("%w: %s boundary", sentinel, label)
	}
	for _, r := range value {
		if unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: %s control character", sentinel, label)
		}
	}
	return nil
}

func devDatasetNormalizeForSecurityScan(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if unicode.IsSpace(r) {
			r = ' '
		}
		builder.WriteRune(unicode.ToLower(r))
	}
	return builder.String()
}

func devDatasetContainsSecret(value string) bool {
	normalized := devDatasetNormalizeForSecurityScan(value)
	for _, pattern := range devDatasetSecretPatterns {
		if pattern.MatchString(value) || pattern.MatchString(normalized) {
			return true
		}
	}
	return false
}

func devDatasetContainsHiddenProposalMarker(value string) bool {
	normalized := strings.ReplaceAll(
		devDatasetNormalizeForSecurityScan(value),
		`\`,
		"/",
	)
	if devDatasetMatchesHiddenProposalMarker(normalized) {
		return true
	}
	if !strings.Contains(normalized, "//") &&
		!strings.Contains(normalized, "/./") &&
		!strings.Contains(normalized, "/../") {
		return false
	}
	segments := strings.Split(normalized, "/")
	canonical := make([]string, 0, len(segments))
	for _, segment := range segments {
		switch segment {
		case "", ".":
			continue
		case "..":
			if len(canonical) > 0 {
				canonical = canonical[:len(canonical)-1]
			}
		default:
			canonical = append(canonical, segment)
		}
	}
	return devDatasetMatchesHiddenProposalMarker(
		"/" + strings.Join(canonical, "/") + "/",
	)
}

func devDatasetMatchesHiddenProposalMarker(normalized string) bool {
	for _, marker := range devDatasetHiddenProposalMarkers {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

func devDatasetContainsForbiddenBoundary(value string) bool {
	candidates := [...]string{
		strings.ToLower(value),
		devDatasetNormalizeForSecurityScan(value),
	}
	for _, candidate := range candidates {
		for _, fragment := range devDatasetForbiddenBoundaryFragments {
			if strings.Contains(candidate, fragment) {
				return true
			}
		}
	}
	return false
}

func devDatasetManifestSHA256(
	manifest devDatasetManifest,
) (string, error) {
	payload := devDatasetCanonicalPayload(manifest)
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", devDatasetInvalidCandidate(
			"dev dataset canonical encoding",
		)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func devDatasetInvalidConfig(detail string) error {
	return fmt.Errorf("%w: %s", evolution.ErrInvalidConfig, detail)
}

func devDatasetInvalidCandidate(detail string) error {
	return fmt.Errorf("%w: %s", evolution.ErrInvalidCandidate, detail)
}

func devDatasetNotFound(detail string) error {
	return fmt.Errorf("%w: %s", evolution.ErrNotFound, detail)
}

func devDatasetSensitiveError(sentinel error) error {
	return fmt.Errorf("%w: %w", sentinel, evolution.ErrSensitiveData)
}
