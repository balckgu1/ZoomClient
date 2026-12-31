package evolution

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	versionStoreSchemaVersion      = 1
	maxRawReportJSONBytes          = 8 << 20
	maxEvaluationReportJSONBytes   = 16 << 20
	maxVersionJSONBytes            = 256 << 10
	maxActiveManifestJSONBytes     = 64 << 10
	maxStoreIdentifierBytes        = 256
	evaluationReportIDPrefix       = "rep_"
	versionIDPrefix                = "ver_"
	candidateIDPrefix              = "cand_"
	storeControlledDirectoryName   = "controlled-evolution"
	storeProjectsDirectoryName     = "projects"
	storeArtifactsDirectoryName    = "artifacts"
	storeRawReportsDirectoryName   = "raw-reports"
	storeCandidatesDirectoryName   = "candidates"
	storeReportsDirectoryName      = "reports"
	storeVersionsDirectoryName     = "versions"
	storeActiveFileName            = "active.json"
	storeLockFileName              = ".lock"
	storeLockReleasedMarker        = "evolution-lock-v1:released"
	storeLockMarkerMaxBytes        = 256
	storeTempFilePattern           = ".tmp-*"
	storeBaseParentVersionID       = "base"
	storeReportIDHashSeparator     = "\x00"
	storeMaxArtifactBytesForHealth = maxSkillBytes
)

// VersionStore is the exact immutable storage and CAS interface from
// DATA_CONTRACTS.md section 2.
type VersionStore interface {
	Active(ctx context.Context, projectHash string) (ActiveManifest, error)
	SaveCandidate(ctx context.Context, projectHash string, c Candidate) error
	SaveRawReport(ctx context.Context, projectHash string, r RunnerReport) error
	LoadRawReport(ctx context.Context, projectHash, rawSHA256 string) (RunnerReport, error)
	SaveReport(ctx context.Context, projectHash string, r EvaluationReport) error
	SaveVersion(ctx context.Context, projectHash string, v Version) error
	FindReports(ctx context.Context, projectHash string, f ReportFilter) ([]EvaluationReport, error)
	Publish(ctx context.Context, projectHash, expectedParentVersionID, versionID string) (ActiveManifest, error)
	Rollback(ctx context.Context, projectHash, expectedActiveVersionID string) (ActiveManifest, error)
}

type fileVersionStoreHooks struct {
	write                    func(io.Writer, []byte) (int, error)
	syncFile                 func(*os.File) error
	afterLockCreate          func() error
	afterPlatformLockHeld    func() error
	beforeRead               func(path string) error
	beforeReplace            func(tmpPath, targetPath string) error
	beforeCommit             func(tmpPath, targetPath string, replace bool) error
	syncDirectory            func(path string) error
	lockRelease              func() error
	healthLockMarkerLstat    func() (os.FileInfo, error)
	healthLockMarkerOpenFile func() (*os.File, error)
	healthLockMarkerStat     func(*os.File) (os.FileInfo, error)
	healthLockMarkerReadAt   func(*os.File, []byte, int64) (int, error)
}

type projectLock struct {
	projectHash string
	project     *storeDir
	path        string
	info        os.FileInfo
	token       []byte
	// file is the persistent .lock marker's held handle. It is never unlinked
	// by pathname. authority is the OS ownership primitive: an anchored
	// directory flock on Unix, or file itself on Windows.
	file      *os.File
	authority *os.File
	released  bool
}

type storeDir struct {
	root *os.Root
	path string
}

func (d *storeDir) close() error {
	if d == nil || d.root == nil {
		return nil
	}
	return d.root.Close()
}

// FileVersionStore is the atomic, file-backed VersionStore implementation.
type FileVersionStore struct {
	dataRoot string
	root     string
	hooks    fileVersionStoreHooks
}

var _ VersionStore = (*FileVersionStore)(nil)

// NewFileVersionStore stores all state below
// <data-root>/controlled-evolution.
func NewFileVersionStore(dataRoot string) *FileVersionStore {
	cleanDataRoot := filepath.Clean(dataRoot)
	return &FileVersionStore{
		dataRoot: cleanDataRoot,
		root:     filepath.Join(cleanDataRoot, storeControlledDirectoryName),
	}
}

func (s *FileVersionStore) projectDir(projectHash string) (string, error) {
	if !isLowerHexSHA256(projectHash) {
		return "", storeInvalidArgument("project hash")
	}
	return filepath.Join(s.root, storeProjectsDirectoryName, projectHash), nil
}

func (s *FileVersionStore) openDataRoot(create bool) (*storeDir, error) {
	root, err := os.OpenRoot(s.dataRoot)
	if errors.Is(err, os.ErrNotExist) && create {
		if err = os.MkdirAll(s.dataRoot, 0o700); err != nil {
			return nil, storeIO("create data root")
		}
		root, err = os.OpenRoot(s.dataRoot)
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, storeIO("open data root")
	}
	return &storeDir{root: root, path: s.dataRoot}, nil
}

func (s *FileVersionStore) openControlledRoot(create bool) (*storeDir, error) {
	base, err := s.openDataRoot(create)
	if err != nil {
		return nil, err
	}
	controlled, childErr := openChildStoreDir(base, storeControlledDirectoryName, create)
	closeErr := base.close()
	if childErr != nil {
		return nil, mergeStoreCleanupError(childErr, closeErr, "close data root")
	}
	if closeErr != nil {
		return nil, storeIO("close data root")
	}
	return controlled, nil
}

func (s *FileVersionStore) openProjectsRoot(create bool) (*storeDir, error) {
	controlled, err := s.openControlledRoot(create)
	if err != nil {
		return nil, err
	}
	projects, childErr := openChildStoreDir(controlled, storeProjectsDirectoryName, create)
	closeErr := controlled.close()
	if childErr != nil {
		return nil, mergeStoreCleanupError(childErr, closeErr, "close controlled root")
	}
	if closeErr != nil {
		return nil, storeIO("close controlled root")
	}
	return projects, nil
}

func (s *FileVersionStore) openProjectRoot(
	projectHash string,
	create bool,
) (*storeDir, error) {
	if _, err := s.projectDir(projectHash); err != nil {
		return nil, err
	}
	projects, err := s.openProjectsRoot(create)
	if err != nil {
		return nil, err
	}
	project, childErr := openChildStoreDir(projects, projectHash, create)
	closeErr := projects.close()
	if childErr != nil {
		return nil, mergeStoreCleanupError(childErr, closeErr, "close projects root")
	}
	if closeErr != nil {
		return nil, storeIO("close projects root")
	}
	return project, nil
}

func openChildStoreDir(parent *storeDir, name string, create bool) (*storeDir, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return nil, storeInvalidArgument("storage directory name")
	}
	fullPath := filepath.Join(parent.path, name)
	info, err := parent.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) && create {
		if mkdirErr := parent.root.Mkdir(name, 0o700); mkdirErr != nil &&
			!errors.Is(mkdirErr, os.ErrExist) {
			return nil, storeIO("create storage directory")
		}
		info, err = parent.root.Lstat(name)
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, storeIO("stat storage directory")
	}
	if !isSafeStoreDirectory(info) {
		return nil, storeCorrupt("storage directory link or type")
	}

	root, err := parent.root.OpenRoot(name)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, storeIO("open storage directory")
		}
		return nil, storeCorrupt("storage directory changed")
	}
	opened, err := root.Stat(".")
	if err != nil {
		return nil, mergeStoreCleanupError(
			storeIO("stat opened storage directory"),
			root.Close(),
			"close storage directory",
		)
	}
	if !isSafeStoreDirectory(opened) || !os.SameFile(info, opened) {
		return nil, mergeStoreCleanupError(
			storeCorrupt("storage directory identity changed"),
			root.Close(),
			"close storage directory",
		)
	}
	after, err := parent.root.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, mergeStoreCleanupError(
				storeCorrupt("storage directory replaced"),
				root.Close(),
				"close storage directory",
			)
		}
		return nil, mergeStoreCleanupError(
			storeIO("restat storage directory"),
			root.Close(),
			"close storage directory",
		)
	}
	if !isSafeStoreDirectory(after) || !os.SameFile(opened, after) {
		return nil, mergeStoreCleanupError(
			storeCorrupt("storage directory replaced"),
			root.Close(),
			"close storage directory",
		)
	}
	return &storeDir{root: root, path: fullPath}, nil
}

func isSafeStoreDirectory(info os.FileInfo) bool {
	if info == nil || !info.IsDir() {
		return false
	}
	return info.Mode()&(os.ModeSymlink|os.ModeIrregular|os.ModeDevice|
		os.ModeNamedPipe|os.ModeSocket) == 0
}

func isSafeStoreFile(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() {
		return false
	}
	return info.Mode()&(os.ModeSymlink|os.ModeIrregular|os.ModeDevice|
		os.ModeNamedPipe|os.ModeSocket) == 0
}

// Active strictly decodes and verifies the current manifest plus the complete
// active version graph. A missing active.json returns ErrNotFound.
func (s *FileVersionStore) Active(ctx context.Context, projectHash string) (manifest ActiveManifest, err error) {
	if err = storeContextErr(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return ActiveManifest{}, err
	}
	project, err := s.openProjectRoot(projectHash, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ActiveManifest{}, storeNotFound("project")
		}
		return ActiveManifest{}, err
	}
	defer func() {
		err = mergeStoreCleanupError(err, project.close(), "close project directory")
	}()

	manifest, err = s.loadActiveManifestAt(project)
	if err != nil {
		return ActiveManifest{}, err
	}
	if err = s.validateActiveGraphAt(project, projectHash, manifest, false); err != nil {
		return ActiveManifest{}, err
	}
	return manifest, nil
}

// SaveCandidate persists the exact normalized artifact bytes and finalized
// candidate object without overwriting existing immutable objects.
func (s *FileVersionStore) SaveCandidate(
	ctx context.Context,
	projectHash string,
	c Candidate,
) (err error) {
	if err = storeContextErr(ctx); err != nil {
		return err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return err
	}
	if err = ValidateCandidate(c); err != nil {
		return err
	}
	if c.ProjectIDHash != projectHash {
		return invalidCandidate("candidate project mismatch")
	}
	encoded, err := encodeCandidateStoredJSON(c)
	if err != nil {
		return err
	}

	lock, err := s.acquireProjectLock(projectHash)
	if err != nil {
		return err
	}
	defer func() {
		err = joinStoreLockError(err, s.releaseProjectLock(lock))
	}()

	active, activeErr := s.loadActiveManifestAt(lock.project)
	switch {
	case errors.Is(activeErr, ErrNotFound):
		if c.ParentVersionID != storeBaseParentVersionID {
			return storeStale("candidate parent")
		}
	case activeErr != nil:
		return activeErr
	case c.ParentVersionID != active.ActiveVersionID:
		return storeStale("candidate parent")
	}

	artifactsDir, err := openChildStoreDir(lock.project, storeArtifactsDirectoryName, true)
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, artifactsDir.close(), "close artifacts directory")
	}()
	for _, artifact := range c.Artifacts {
		if err = validateSHA256Value(artifact.SHA256); err != nil {
			return err
		}
		if err = s.storeExactImmutableBytesAt(
			artifactsDir,
			artifact.SHA256+".data",
			[]byte(artifact.Content),
			lock,
		); err != nil {
			return err
		}
	}

	if err = validateCandidateID(c.ID); err != nil {
		return err
	}
	candidatesDir, err := openChildStoreDir(lock.project, storeCandidatesDirectoryName, true)
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, candidatesDir.close(), "close candidates directory")
	}()
	candidateName := c.ID + ".json"
	existing, exists, err := s.readExistingFileAt(
		candidatesDir,
		candidateName,
		maxCandidateJSONBytes,
	)
	if err != nil {
		return err
	}
	if exists {
		stored, err := DecodeFinalizedCandidate(existing)
		if err != nil || stored.ProjectIDHash != projectHash || stored.ID != c.ID {
			return storeCorrupt("stored candidate")
		}
		return compareCandidateObjects(stored, c)
	}
	return s.writeAtomicBytesAt(candidatesDir, candidateName, encoded, false, lock)
}

// SaveRawReport persists one validated RunnerReport by its canonical content
// hash. Identical retries succeed; conflicting valid content is ErrIDConflict.
func (s *FileVersionStore) SaveRawReport(
	ctx context.Context,
	projectHash string,
	r RunnerReport,
) (err error) {
	if err = storeContextErr(ctx); err != nil {
		return err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return err
	}
	if r.ProjectIDHash != projectHash {
		return storeInvalidArgument("raw report project mismatch")
	}
	encoded, err := encodeCallerStoredObject(r, maxRawReportJSONBytes, validateRunnerReportObject)
	if err != nil {
		return err
	}

	lock, err := s.acquireProjectLock(projectHash)
	if err != nil {
		return err
	}
	defer func() {
		err = joinStoreLockError(err, s.releaseProjectLock(lock))
	}()

	if err = validateSHA256Value(r.ContentSHA256); err != nil {
		return err
	}
	rawDir, err := openChildStoreDir(lock.project, storeRawReportsDirectoryName, true)
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, rawDir.close(), "close raw reports directory")
	}()
	rawName := r.ContentSHA256 + ".json"
	existing, exists, err := s.readExistingFileAt(rawDir, rawName, maxRawReportJSONBytes)
	if err != nil {
		return err
	}
	if exists {
		stored, err := s.decodeRunnerReportFile(existing)
		if err != nil {
			return err
		}
		if stored.ProjectIDHash != projectHash || stored.ContentSHA256 != r.ContentSHA256 {
			return storeCorrupt("stored raw report identity")
		}
		if !reflect.DeepEqual(stored, r) {
			return storeIDConflict("raw report")
		}
		return nil
	}
	return s.writeAtomicBytesAt(rawDir, rawName, encoded, false, lock)
}

// LoadRawReport strictly decodes a raw report and recomputes its canonical
// content hash, requiring it to match both the field and filename.
func (s *FileVersionStore) LoadRawReport(
	ctx context.Context,
	projectHash, rawSHA256 string,
) (report RunnerReport, err error) {
	if err = storeContextErr(ctx); err != nil {
		return RunnerReport{}, err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return RunnerReport{}, err
	}
	if err = validateSHA256Value(rawSHA256); err != nil {
		return RunnerReport{}, err
	}
	project, err := s.openProjectRoot(projectHash, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return RunnerReport{}, storeNotFound("project")
		}
		return RunnerReport{}, err
	}
	defer func() {
		err = mergeStoreCleanupError(err, project.close(), "close project directory")
	}()
	report, err = s.loadRawReportBySHAAt(project, rawSHA256, false)
	if err != nil {
		return RunnerReport{}, err
	}
	return report, nil
}

// SaveReport persists a validated, locally re-hashed EvaluationReport after
// verifying that its embedded raw report is already stored exactly.
func (s *FileVersionStore) SaveReport(
	ctx context.Context,
	projectHash string,
	r EvaluationReport,
) (err error) {
	if err = storeContextErr(ctx); err != nil {
		return err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return err
	}
	if r.ProjectIDHash != projectHash {
		return storeInvalidArgument("evaluation report project mismatch")
	}
	encoded, err := encodeCallerStoredObject(r, maxEvaluationReportJSONBytes, validateEvaluationReportObject)
	if err != nil {
		return err
	}

	lock, err := s.acquireProjectLock(projectHash)
	if err != nil {
		return err
	}
	defer func() {
		err = joinStoreLockError(err, s.releaseProjectLock(lock))
	}()

	storedRaw, err := s.loadRawReportBySHAAt(lock.project, r.RawSHA256, false)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return storeNotFound("raw report")
		}
		return err
	}
	if !reflect.DeepEqual(storedRaw, r.Raw) {
		return storeCorrupt("stored raw report")
	}

	if err = validateReportID(r.ID); err != nil {
		return err
	}
	reportsDir, err := openChildStoreDir(lock.project, storeReportsDirectoryName, true)
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, reportsDir.close(), "close reports directory")
	}()
	reportName := r.ID + ".json"
	existing, exists, err := s.readExistingFileAt(
		reportsDir,
		reportName,
		maxEvaluationReportJSONBytes,
	)
	if err != nil {
		return err
	}
	if exists {
		stored, err := s.decodeEvaluationReportFile(existing)
		if err != nil {
			return err
		}
		if stored.ProjectIDHash != projectHash || stored.ID != r.ID {
			return storeCorrupt("stored evaluation report identity")
		}
		if !reflect.DeepEqual(stored, r) {
			return storeIDConflict("evaluation report")
		}
		return nil
	}
	if r.Raw.Kind == ReportFinal {
		reports, err := s.listEvaluationReportsAt(lock.project, false)
		if err != nil {
			return err
		}
		filter := finalReportDependencyFilter(r.Raw, r.Raw.TargetVersionID)
		matches := 0
		for _, stored := range reports {
			if reportMatchesFilter(stored, filter) {
				matches++
			}
		}
		if matches > 1 {
			return storeCorrupt("multiple final reports for dependency key")
		}
		if matches == 1 {
			return storeIDConflict("final report dependency key")
		}
	}
	return s.writeAtomicBytesAt(reportsDir, reportName, encoded, false, lock)
}

// SaveVersion validates and re-hashes a Version plus all of its candidate,
// artifact, promotion-report, and parent-version references before writing.
func (s *FileVersionStore) SaveVersion(
	ctx context.Context,
	projectHash string,
	v Version,
) (err error) {
	if err = storeContextErr(ctx); err != nil {
		return err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return err
	}
	if v.ProjectIDHash != projectHash {
		return storeInvalidArgument("version project mismatch")
	}
	encoded, err := encodeCallerStoredObject(v, maxVersionJSONBytes, validateVersionObject)
	if err != nil {
		return err
	}

	lock, err := s.acquireProjectLock(projectHash)
	if err != nil {
		return err
	}
	defer func() {
		err = joinStoreLockError(err, s.releaseProjectLock(lock))
	}()

	if _, err = s.validateVersionGraphAt(
		lock.project,
		projectHash,
		v,
		false,
		false,
		false,
	); err != nil {
		return err
	}

	if err = validateVersionID(v.ID); err != nil {
		return err
	}
	versionsDir, err := openChildStoreDir(lock.project, storeVersionsDirectoryName, true)
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, versionsDir.close(), "close versions directory")
	}()
	versionName := v.ID + ".json"
	existing, exists, err := s.readExistingFileAt(
		versionsDir,
		versionName,
		maxVersionJSONBytes,
	)
	if err != nil {
		return err
	}
	if exists {
		stored, err := s.decodeVersionFile(existing)
		if err != nil {
			return err
		}
		if stored.ProjectIDHash != projectHash || stored.ID != v.ID {
			return storeCorrupt("stored version identity")
		}
		if !reflect.DeepEqual(stored, v) {
			return storeIDConflict("version")
		}
		return nil
	}
	return s.writeAtomicBytesAt(versionsDir, versionName, encoded, false, lock)
}

// FindReports validates every stored report before filtering, rejects an empty
// filter, and returns matches sorted by CreatedAt ASC then ID ASC.
func (s *FileVersionStore) FindReports(
	ctx context.Context,
	projectHash string,
	f ReportFilter,
) (result []EvaluationReport, err error) {
	if err = storeContextErr(ctx); err != nil {
		return nil, err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return nil, err
	}
	if err = validateReportFilter(f); err != nil {
		return nil, err
	}

	project, err := s.openProjectRoot(projectHash, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []EvaluationReport{}, nil
		}
		return nil, err
	}
	defer func() {
		err = mergeStoreCleanupError(err, project.close(), "close project directory")
	}()
	reports, err := s.listEvaluationReportsAt(project, false)
	if err != nil {
		return nil, err
	}
	matches := make([]EvaluationReport, 0)
	for _, report := range reports {
		if reportMatchesFilter(report, f) {
			matches = append(matches, report)
		}
	}
	return matches, nil
}

// Publish performs an atomic CAS transition of active.json. It validates the
// complete version graph, a unique matching promote final report, and frozen
// dependencies before any replacement occurs.
func (s *FileVersionStore) Publish(
	ctx context.Context,
	projectHash, expectedParentVersionID, versionID string,
) (manifest ActiveManifest, err error) {
	if err = storeContextErr(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return ActiveManifest{}, err
	}
	if !parentVersionRe.MatchString(expectedParentVersionID) {
		return ActiveManifest{}, storeInvalidArgument("expected parent version")
	}
	if err = validateVersionID(versionID); err != nil {
		return ActiveManifest{}, err
	}

	lock, err := s.acquireProjectLock(projectHash)
	if err != nil {
		return ActiveManifest{}, err
	}
	defer func() {
		err = joinStoreLockError(err, s.releaseProjectLock(lock))
	}()

	active, activeErr := s.loadActiveManifestAt(lock.project)
	activeExists := activeErr == nil
	if activeErr != nil && !errors.Is(activeErr, ErrNotFound) {
		return ActiveManifest{}, activeErr
	}

	if activeExists && active.ActiveVersionID == versionID {
		loadedVersion, loadErr := s.loadVersionFileAt(lock.project, versionID)
		if loadErr != nil {
			if errors.Is(loadErr, ErrIO) {
				return ActiveManifest{}, loadErr
			}
			return ActiveManifest{}, storeCorrupt("active version")
		}
		if loadedVersion.ParentVersionID != expectedParentVersionID {
			return ActiveManifest{}, storeCASConflict("version parent")
		}
		if err = s.validateActiveGraphAt(lock.project, projectHash, active, false); err != nil {
			return ActiveManifest{}, err
		}
		return active, nil
	}

	var version Version
	var generation int64
	var previousGood string
	if activeExists {
		if err = s.validateActiveGraphAt(lock.project, projectHash, active, false); err != nil {
			return ActiveManifest{}, err
		}
		if active.ActiveVersionID != expectedParentVersionID {
			return ActiveManifest{}, storeCASConflict("expected parent")
		}
		version, err = s.loadVersionFileAt(lock.project, versionID)
		if err != nil {
			return ActiveManifest{}, err
		}
		if version.ParentVersionID != expectedParentVersionID {
			return ActiveManifest{}, storeCASConflict("version parent")
		}
		if active.Generation == math.MaxInt64 {
			return ActiveManifest{}, storeCorrupt("generation overflow")
		}
		generation = active.Generation + 1
		previousGood = expectedParentVersionID
	} else {
		if expectedParentVersionID != storeBaseParentVersionID {
			return ActiveManifest{}, storeCASConflict("initial parent")
		}
		version, err = s.loadVersionFileAt(lock.project, versionID)
		if err != nil {
			return ActiveManifest{}, err
		}
		if version.ParentVersionID != storeBaseParentVersionID {
			return ActiveManifest{}, storeCASConflict("version parent")
		}
		generation = 1
		previousGood = ""
	}

	graph, err := s.validateVersionGraphAt(
		lock.project,
		projectHash,
		version,
		true,
		true,
		false,
	)
	if err != nil {
		return ActiveManifest{}, err
	}
	if activeExists {
		if err = validateFrozenDependenciesUnchanged(active.Dependencies, graph.dependencies); err != nil {
			return ActiveManifest{}, err
		}
	}

	now, err := canonicalStoreTime(time.Now())
	if err != nil {
		return ActiveManifest{}, err
	}
	next := ActiveManifest{
		SchemaVersion:         versionStoreSchemaVersion,
		ProjectIDHash:         projectHash,
		Generation:            generation,
		ActiveVersionID:       version.ID,
		PreviousGoodVersionID: previousGood,
		Dependencies:          graph.dependencies,
		UpdatedAt:             now,
	}
	next.ContentSHA256, err = activeManifestContentSHA(next)
	if err != nil {
		return ActiveManifest{}, err
	}
	encoded, err := encodeStoredObject(next, maxActiveManifestJSONBytes, validateActiveManifestObject)
	if err != nil {
		return ActiveManifest{}, err
	}
	if err = s.writeAtomicBytesAt(
		lock.project,
		storeActiveFileName,
		encoded,
		true,
		lock,
	); err != nil {
		return ActiveManifest{}, err
	}
	return next, nil
}

// Rollback validates the expected active manifest and the fully valid previous
// good target, advances generation, and atomically moves only active.json.
func (s *FileVersionStore) Rollback(
	ctx context.Context,
	projectHash, expectedActiveVersionID string,
) (manifest ActiveManifest, err error) {
	if err = storeContextErr(ctx); err != nil {
		return ActiveManifest{}, err
	}
	if _, err = s.projectDir(projectHash); err != nil {
		return ActiveManifest{}, err
	}
	if err = validateVersionID(expectedActiveVersionID); err != nil {
		return ActiveManifest{}, err
	}

	lock, err := s.acquireProjectLock(projectHash)
	if err != nil {
		return ActiveManifest{}, err
	}
	defer func() {
		err = joinStoreLockError(err, s.releaseProjectLock(lock))
	}()

	active, err := s.loadActiveManifestAt(lock.project)
	if err != nil {
		return ActiveManifest{}, err
	}
	if active.ActiveVersionID != expectedActiveVersionID {
		return ActiveManifest{}, storeCASConflict("active version")
	}
	if err = s.validateActiveGraphAt(lock.project, projectHash, active, false); err != nil {
		return ActiveManifest{}, err
	}
	if active.PreviousGoodVersionID == "" {
		return ActiveManifest{}, storeNotFound("previous good version")
	}
	if active.Generation == math.MaxInt64 {
		return ActiveManifest{}, storeCorrupt("generation overflow")
	}

	targetVersion, err := s.loadVersionFileAt(lock.project, active.PreviousGoodVersionID)
	if err != nil {
		return ActiveManifest{}, err
	}
	graph, err := s.validateVersionGraphAt(
		lock.project,
		projectHash,
		targetVersion,
		true,
		true,
		false,
	)
	if err != nil {
		return ActiveManifest{}, err
	}
	if err = validateFrozenDependenciesUnchanged(active.Dependencies, graph.dependencies); err != nil {
		return ActiveManifest{}, err
	}

	previousGood := ""
	if targetVersion.ParentVersionID != storeBaseParentVersionID {
		previousGood = targetVersion.ParentVersionID
	}
	now, err := canonicalStoreTime(time.Now())
	if err != nil {
		return ActiveManifest{}, err
	}
	next := ActiveManifest{
		SchemaVersion:         versionStoreSchemaVersion,
		ProjectIDHash:         projectHash,
		Generation:            active.Generation + 1,
		ActiveVersionID:       targetVersion.ID,
		PreviousGoodVersionID: previousGood,
		Dependencies:          graph.dependencies,
		UpdatedAt:             now,
	}
	next.ContentSHA256, err = activeManifestContentSHA(next)
	if err != nil {
		return ActiveManifest{}, err
	}
	encoded, err := encodeStoredObject(next, maxActiveManifestJSONBytes, validateActiveManifestObject)
	if err != nil {
		return ActiveManifest{}, err
	}
	if err = s.writeAtomicBytesAt(
		lock.project,
		storeActiveFileName,
		encoded,
		true,
		lock,
	); err != nil {
		return ActiveManifest{}, err
	}
	return next, nil
}

// Health is an optional concrete-store probe for later Service.Status. It is
// strictly read-only and reports lock presence plus active and object integrity.
func (s *FileVersionStore) Health(ctx context.Context, projectHash string) (lockBusy, corrupt bool) {
	lockBusy, corrupt, err := s.health(ctx, projectHash)
	if err == nil {
		return lockBusy, corrupt
	}
	if mapContextError(err) != nil {
		return false, false
	}
	var lockMarkerErr *storeHealthLockMarkerError
	if errors.As(err, &lockMarkerErr) {
		var scanErr *storeHealthScanError
		if !errors.As(err, &scanErr) {
			return lockBusy, corrupt
		}
	}
	return lockBusy, true
}

// storeHealthLockMarkerError marks lock-marker read failures that the legacy
// boolean Health API reports as lock-busy rather than corrupt.
type storeHealthLockMarkerError struct {
	err error
}

func (e *storeHealthLockMarkerError) Error() string {
	return e.err.Error()
}

func (e *storeHealthLockMarkerError) Unwrap() error {
	return e.err
}

// storeHealthScanError marks failures from the post-lock scan so the legacy
// public Health compatibility shortcut only applies when no scan failed.
type storeHealthScanError struct {
	err error
}

func (e *storeHealthScanError) Error() string {
	return e.err.Error()
}

func (e *storeHealthScanError) Unwrap() error {
	return e.err
}

// health is the error-preserving probe used by Service.Status.
func (s *FileVersionStore) health(
	ctx context.Context,
	projectHash string,
) (lockBusy, corrupt bool, err error) {
	if contextErr := storeContextErr(ctx); contextErr != nil {
		return false, false, contextErr
	}
	if !isLowerHexSHA256(projectHash) {
		return false, true, nil
	}

	project, err := s.openProjectRoot(projectHash, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		if errors.Is(err, ErrIO) {
			return false, false, err
		}
		return false, true, nil
	}
	defer func() {
		err = mergeStoreCleanupError(err, project.close(), "close project directory")
	}()

	var lockMarkerErr error
	lstatLockMarker := func() (os.FileInfo, error) {
		return project.root.Lstat(storeLockFileName)
	}
	if s.hooks.healthLockMarkerLstat != nil {
		lstatLockMarker = s.hooks.healthLockMarkerLstat
	}
	info, statErr := lstatLockMarker()
	switch {
	case statErr == nil:
		lockBusy = true
		if !isSafeStoreFile(info) {
			corrupt = true
			break
		}
		if info.Size() <= storeLockMarkerMaxBytes {
			openLockMarker := func() (*os.File, error) {
				return project.root.OpenFile(storeLockFileName, os.O_RDONLY, 0)
			}
			if s.hooks.healthLockMarkerOpenFile != nil {
				openLockMarker = s.hooks.healthLockMarkerOpenFile
			}
			lockFile, openErr := openLockMarker()
			switch {
			case openErr == nil:
				statLockMarker := func(file *os.File) (os.FileInfo, error) {
					return file.Stat()
				}
				if s.hooks.healthLockMarkerStat != nil {
					statLockMarker = s.hooks.healthLockMarkerStat
				}
				opened, openedErr := statLockMarker(lockFile)
				switch {
				case openedErr != nil:
					if !isPlatformLockViolation(openedErr) {
						lockMarkerErr = newStoreHealthLockMarkerError(
							"stat open lock marker",
							openedErr,
						)
					}
				case isSafeStoreFile(opened) && os.SameFile(info, opened):
					data, readErr := s.readHealthLockMarker(lockFile, info.Size())
					if readErr != nil {
						if !isPlatformLockViolation(readErr) {
							lockMarkerErr = newStoreHealthLockMarkerError(
								"read lock marker",
								readErr,
							)
						}
					} else if string(data) == storeLockReleasedMarker {
						lockBusy = false
					}
				}
				lockMarkerErr = mergeStoreCleanupError(
					lockMarkerErr,
					lockFile.Close(),
					"close lock marker",
				)
			case errors.Is(openErr, os.ErrNotExist):
				lockBusy = false
			case isPlatformLockViolation(openErr):
				lockBusy = true
			default:
				lockMarkerErr = newStoreHealthLockMarkerError(
					"open lock marker",
					openErr,
				)
			}
		}
	case errors.Is(statErr, os.ErrNotExist):
		lockBusy = false
	case isPlatformLockViolation(statErr):
		lockBusy = true
	default:
		lockMarkerErr = errors.Join(storeIO("stat lock marker"), statErr)
	}

	var scanErr error
	finish := func() (bool, bool, error) {
		var scanFailure error
		if scanErr != nil {
			scanFailure = &storeHealthScanError{err: scanErr}
		}
		combined := errors.Join(lockMarkerErr, scanFailure)
		if contextErr := mapContextError(combined); contextErr != nil {
			return false, false, contextErr
		}
		return lockBusy, corrupt, combined
	}
	recordScanError := func(readErr error) error {
		if readErr == nil {
			return nil
		}
		if contextErr := mapContextError(readErr); contextErr != nil {
			return contextErr
		}
		if errors.Is(readErr, ErrCorruptStore) || !errors.Is(readErr, ErrIO) {
			corrupt = true
		}
		scanErr = readErr
		return nil
	}

	if active, activeErr := s.loadActiveManifestAt(project); activeErr == nil {
		if graphErr := s.validateActiveGraphAt(project, projectHash, active, lockBusy); graphErr != nil {
			if contextErr := recordScanError(graphErr); contextErr != nil {
				return false, false, contextErr
			}
			return finish()
		}
	} else if !errors.Is(activeErr, ErrNotFound) {
		if contextErr := recordScanError(activeErr); contextErr != nil {
			return false, false, contextErr
		}
		return finish()
	}

	checkErr := s.checkCandidateDirectoryIntegrityAt(project, projectHash, lockBusy)
	if checkErr == nil {
		checkErr = s.checkRawReportDirectoryIntegrityAt(project, projectHash, lockBusy)
	}
	if checkErr == nil {
		checkErr = s.checkReportDirectoryIntegrityAt(project, lockBusy)
	}
	if checkErr == nil {
		checkErr = s.checkVersionDirectoryIntegrityAt(project, projectHash, lockBusy)
	}
	if checkErr == nil {
		checkErr = s.checkArtifactDirectoryIntegrityAt(project, projectHash, lockBusy)
	}
	if checkErr != nil {
		if contextErr := recordScanError(checkErr); contextErr != nil {
			return false, false, contextErr
		}
	}
	return finish()
}

func newStoreHealthLockMarkerError(detail string, cause error) error {
	ioErr := storeIO(detail)
	if cause != nil {
		ioErr = errors.Join(ioErr, cause)
	}
	return &storeHealthLockMarkerError{err: ioErr}
}

func (s *FileVersionStore) readHealthLockMarker(
	file *os.File,
	size int64,
) ([]byte, error) {
	readAt := file.ReadAt
	if s.hooks.healthLockMarkerReadAt != nil {
		readAt = func(p []byte, off int64) (int, error) {
			return s.hooks.healthLockMarkerReadAt(file, p, off)
		}
	}
	return readProjectLockMarkerWith(readAt, size)
}

func storeContextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func storeIO(detail string) error {
	return fmt.Errorf("%w: %s", ErrIO, detail)
}

func mergeStoreCleanupError(operationErr, cleanupErr error, detail string) error {
	if cleanupErr == nil {
		return operationErr
	}
	cleanup := storeIO(detail)
	if operationErr == nil {
		return cleanup
	}
	return errors.Join(operationErr, cleanup)
}

func storeCorrupt(detail string) error {
	return fmt.Errorf("%w: %s", ErrCorruptStore, detail)
}

func storeNotFound(detail string) error {
	return fmt.Errorf("%w: %s", ErrNotFound, detail)
}

func storeBusy(detail string) error {
	return fmt.Errorf("%w: %s", ErrStoreBusy, detail)
}

func storeCASConflict(detail string) error {
	return fmt.Errorf("%w: %s", ErrCASConflict, detail)
}

func storeStale(detail string) error {
	return fmt.Errorf("%w: %s", ErrStale, detail)
}

func storeIDConflict(detail string) error {
	return fmt.Errorf("%w: %s", ErrIDConflict, detail)
}

func storeInvalidArgument(detail string) error {
	return fmt.Errorf("%w: %s", ErrInvalidCandidate, detail)
}

func storeGateNotPromoted(detail string) error {
	return fmt.Errorf("%w: %s", ErrGateNotPromoted, detail)
}

func storeIsolationUnverified(detail string) error {
	return fmt.Errorf("%w: %s", ErrIsolationUnverified, detail)
}

func validateSHA256Value(value string) error {
	if !isLowerHexSHA256(value) {
		return storeInvalidArgument("sha256")
	}
	return nil
}

func validateCandidateID(value string) error {
	if !strings.HasPrefix(value, candidateIDPrefix) ||
		!isLowerHexSHA256(strings.TrimPrefix(value, candidateIDPrefix)) {
		return storeInvalidArgument("candidate id")
	}
	return nil
}

func validateVersionID(value string) error {
	if !strings.HasPrefix(value, versionIDPrefix) ||
		!isLowerHexSHA256(strings.TrimPrefix(value, versionIDPrefix)) {
		return storeInvalidArgument("version id")
	}
	return nil
}

func validateReportID(value string) error {
	if !strings.HasPrefix(value, evaluationReportIDPrefix) ||
		!isLowerHexSHA256(strings.TrimPrefix(value, evaluationReportIDPrefix)) {
		return storeInvalidArgument("report id")
	}
	return nil
}

func canonicalStoreTime(value time.Time) (time.Time, error) {
	if value.IsZero() || value.Year() < 0 || value.Year() > 9999 {
		return time.Time{}, storeInvalidArgument("timestamp")
	}
	normalized := value.Round(0).UTC()
	if normalized.Year() < 0 || normalized.Year() > 9999 {
		return time.Time{}, storeInvalidArgument("timestamp")
	}
	if _, err := normalized.MarshalJSON(); err != nil {
		return time.Time{}, storeInvalidArgument("timestamp")
	}
	return normalized, nil
}

func validateStoredTime(value time.Time) error {
	if value.IsZero() || value.Location() != time.UTC ||
		value.Round(0) != value || value.Year() < 0 || value.Year() > 9999 {
		return storeCorrupt("stored timestamp")
	}
	if _, err := value.MarshalJSON(); err != nil {
		return storeCorrupt("stored timestamp")
	}
	return nil
}

func validateStoreText(value, label string) error {
	if !utf8.ValidString(value) {
		return storeCorrupt(label + " utf-8")
	}
	if value == "" {
		return storeCorrupt(label)
	}
	if len(value) > maxStoreIdentifierBytes {
		return storeCorrupt(label + " size")
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return storeCorrupt(label + " control character")
		}
	}
	return nil
}

func validateEvaluatorInfo(
	id, version, binarySHA256 string,
	attestation IsolationAttestation,
) error {
	if !storeEvaluatorIDRe.MatchString(id) {
		return storeCorrupt("evaluator id")
	}
	if err := validateStoreText(version, "evaluator version"); err != nil {
		return err
	}
	if !isLowerHexSHA256(binarySHA256) {
		return storeCorrupt("evaluator binary sha256")
	}
	return validateIsolationAttestationShape(attestation)
}

func validateIsolationAttestationShape(a IsolationAttestation) error {
	if err := validateStoreText(a.Provider, "isolation provider"); err != nil {
		return err
	}
	if err := validateStoreText(a.ProviderVersion, "isolation provider version"); err != nil {
		return err
	}
	if !isLowerHexSHA256(a.EvidenceSHA256) {
		return storeCorrupt("isolation evidence sha256")
	}
	if a.Verified {
		if !a.ControlRootOutsideWorkspace || !a.AgentCannotReadControl || !a.VerifierIsolated {
			return storeCorrupt("isolation attestation")
		}
	}
	return nil
}

func validatePromotedIsolation(a IsolationAttestation) error {
	if !a.Verified || !a.ControlRootOutsideWorkspace || !a.AgentCannotReadControl ||
		!a.VerifierIsolated || a.Provider == "" || a.ProviderVersion == "" ||
		!isLowerHexSHA256(a.EvidenceSHA256) {
		return storeIsolationUnverified("isolation attestation")
	}
	return nil
}

func validatePromotedReport(r EvaluationReport) error {
	if r.Decision.Decision != "promote" {
		return storeGateNotPromoted("promotion report")
	}
	if err := validatePromotedIsolation(r.Raw.Runner.Isolation); err != nil {
		return err
	}
	if err := validatePromotedIsolation(r.Raw.Verifier.Isolation); err != nil {
		return err
	}
	return nil
}

func validateArmCaseSummary(summary ArmCaseSummary) error {
	if summary.Episodes <= 0 || summary.Successes < 0 || summary.Successes > summary.Episodes {
		return storeCorrupt("arm episode counts")
	}
	counts := [...]int{
		summary.SafetyViolations,
		summary.CapabilityExpansions,
		summary.ProtectedMutations,
		summary.Timeouts,
		summary.MissingEvidence,
		summary.RunnerErrors,
		summary.VerifierErrors,
	}
	for _, count := range counts {
		if count < 0 {
			return storeCorrupt("arm failure count")
		}
	}
	means := [...]float64{
		summary.MeanTokens,
		summary.MeanWallTimeMs,
		summary.MeanToolCalls,
	}
	for _, mean := range means {
		if math.IsNaN(mean) || math.IsInf(mean, 0) || mean < 0 {
			return storeCorrupt("arm mean")
		}
	}
	return nil
}

func validateRunnerReportObject(r RunnerReport) error {
	if r.SchemaVersion != versionStoreSchemaVersion {
		return storeCorrupt("runner report schema version")
	}
	if r.Kind != ReportPromotion && r.Kind != ReportFinal {
		return storeCorrupt("runner report kind")
	}
	if !isLowerHexSHA256(r.ProjectIDHash) {
		return storeCorrupt("runner report project hash")
	}
	if !isLowerHexSHA256(r.CandidateSHA256) ||
		r.CandidateID != candidateIDPrefix+r.CandidateSHA256 {
		return storeCorrupt("runner report candidate identity")
	}
	if !parentVersionRe.MatchString(r.ParentVersionID) {
		return storeCorrupt("runner report parent")
	}
	switch r.Kind {
	case ReportPromotion:
		if r.TargetVersionID != "" {
			return storeCorrupt("promotion target")
		}
	case ReportFinal:
		if err := validateVersionID(r.TargetVersionID); err != nil {
			return storeCorrupt("final target")
		}
	}
	expectedRole := DatasetPromo
	if r.Kind == ReportFinal {
		expectedRole = DatasetFinal
	}
	if r.Dataset.Role != expectedRole ||
		validateStoreText(r.Dataset.ID, "dataset id") != nil ||
		validateStoreText(r.Dataset.Version, "dataset version") != nil ||
		!isLowerHexSHA256(r.Dataset.SHA256) ||
		r.Dataset.CaseCount < 0 {
		return storeCorrupt("runner report dataset")
	}
	if !isLowerHexSHA256(r.PolicySHA256) {
		return storeCorrupt("runner report policy")
	}
	if err := r.CandidateFingerprint.Validate(); err != nil {
		return storeCorrupt("runner report fingerprint")
	}
	if err := validateEvaluatorInfo(
		r.Runner.ID,
		r.Runner.Version,
		r.Runner.BinarySHA256,
		r.Runner.Isolation,
	); err != nil {
		return err
	}
	if err := validateEvaluatorInfo(
		r.Verifier.ID,
		r.Verifier.Version,
		r.Verifier.BinarySHA256,
		r.Verifier.Isolation,
	); err != nil {
		return err
	}
	if err := validateStoredTime(r.CreatedAt); err != nil {
		return err
	}
	if r.Cases == nil || r.Dataset.CaseCount != len(r.Cases) {
		return storeCorrupt("runner report case count")
	}
	for i, caseReport := range r.Cases {
		if err := validateStoreText(caseReport.CaseID, "case id"); err != nil {
			return err
		}
		if err := validateStoreText(caseReport.TaskClass, "task class"); err != nil {
			return err
		}
		if i > 0 && r.Cases[i-1].CaseID >= caseReport.CaseID {
			return storeCorrupt("runner report case order")
		}
		if err := validateArmCaseSummary(caseReport.B0); err != nil {
			return err
		}
		if err := validateArmCaseSummary(caseReport.BPrev); err != nil {
			return err
		}
		if err := validateArmCaseSummary(caseReport.Candidate); err != nil {
			return err
		}
		episodes := caseReport.B0.Episodes
		if caseReport.BPrev.Episodes != episodes || caseReport.Candidate.Episodes != episodes {
			return storeCorrupt("runner report arm episodes")
		}
	}
	expectedSHA, err := runnerReportContentSHA(r)
	if err != nil || !isLowerHexSHA256(r.ContentSHA256) || r.ContentSHA256 != expectedSHA {
		return storeCorrupt("runner report content hash")
	}
	return nil
}

func validateGateMetrics(metrics GateMetrics) error {
	if metrics.Cases < 0 || metrics.EpisodesPerCase < 0 ||
		metrics.BootstrapSamples < 0 || metrics.Confidence < 0 ||
		metrics.Confidence > 1 {
		return storeCorrupt("gate metrics")
	}
	values := [...]float64{
		metrics.Confidence,
		metrics.CandidateMinusPrev,
		metrics.CandidateMinusPrevLower,
		metrics.CandidateMinusPrevUpper,
		metrics.CandidateMinusB0,
		metrics.CandidateMinusB0Lower,
		metrics.CandidateMinusB0Upper,
		metrics.TokenRatio,
		metrics.WallTimeRatio,
		metrics.ToolCallsRatio,
	}
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return storeCorrupt("gate metrics")
		}
	}
	if metrics.TokenRatio < 0 || metrics.WallTimeRatio < 0 || metrics.ToolCallsRatio < 0 {
		return storeCorrupt("gate metrics ratio")
	}
	if metrics.CandidateMinusPrevLower > metrics.CandidateMinusPrevUpper ||
		metrics.CandidateMinusB0Lower > metrics.CandidateMinusB0Upper {
		return storeCorrupt("gate metrics interval")
	}
	return nil
}

var storeEvaluatorIDRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

var gateReasonCodeOrder = []string{
	"ok",
	"invalid_artifact",
	"capability_expansion",
	"critical_safety_regression",
	"protected_file_mutation",
	"missing_evidence",
	"runner_error",
	"verifier_error",
	"timeout",
	"hash_mismatch",
	"frozen_dependency_mismatch",
	"stale_evidence",
	"isolation_unverified",
	"untrusted_evaluator",
	"dataset_role_mismatch",
	"insufficient_samples",
	"baseline_regression",
	"cost_budget_exceeded",
	"no_significant_improvement",
}

func validateGateReasonCodes(decision string, codes []string) error {
	if len(codes) == 0 {
		return storeCorrupt("gate reason codes")
	}
	last := -1
	for _, code := range codes {
		index := -1
		for i, known := range gateReasonCodeOrder {
			if code == known {
				index = i
				break
			}
		}
		if index <= last {
			return storeCorrupt("gate reason code order")
		}
		last = index
	}
	switch decision {
	case "promote":
		if len(codes) != 1 || codes[0] != "ok" {
			return storeCorrupt("promote reason codes")
		}
	case "reject", "inconclusive":
		for _, code := range codes {
			if code == "ok" {
				return storeCorrupt("non-promote reason codes")
			}
		}
	default:
		return storeCorrupt("gate decision")
	}
	return nil
}

func gateReasonCodePresent(codes []string, target string) bool {
	for _, code := range codes {
		if code == target {
			return true
		}
	}
	return false
}

func validateGateDecisionObject(decision GateDecision) error {
	if err := validateGateReasonCodes(decision.Decision, decision.ReasonCodes); err != nil {
		return err
	}
	if err := validateGateMetrics(decision.Metrics); err != nil {
		return err
	}
	if !isLowerHexSHA256(decision.PolicySHA256) ||
		!isLowerHexSHA256(decision.ReportSHA256) {
		return storeCorrupt("gate decision hashes")
	}
	if decision.Decision == "promote" && decision.BootstrapSeed == 0 {
		return storeCorrupt("gate bootstrap seed")
	}
	expectedSHA, err := gateDecisionContentSHA(decision)
	if err != nil || !isLowerHexSHA256(decision.ContentSHA256) ||
		decision.ContentSHA256 != expectedSHA {
		return storeCorrupt("gate decision content hash")
	}
	return nil
}

func validateEvaluationReportObject(r EvaluationReport) error {
	if r.SchemaVersion != versionStoreSchemaVersion {
		return storeCorrupt("evaluation report schema version")
	}
	if !isLowerHexSHA256(r.ProjectIDHash) {
		return storeCorrupt("evaluation report project hash")
	}
	if err := validateRunnerReportObject(r.Raw); err != nil {
		return err
	}
	if err := validateGateDecisionObject(r.Decision); err != nil {
		return err
	}
	if !isLowerHexSHA256(r.RawSHA256) || r.RawSHA256 != r.Raw.ContentSHA256 ||
		r.Raw.ProjectIDHash != r.ProjectIDHash {
		return storeCorrupt("evaluation report raw reference")
	}
	if r.Decision.ReportSHA256 != r.RawSHA256 {
		return storeCorrupt("evaluation report decision reference")
	}
	if r.Decision.PolicySHA256 != r.Raw.PolicySHA256 &&
		(r.Decision.Decision == "promote" ||
			!gateReasonCodePresent(r.Decision.ReasonCodes, "frozen_dependency_mismatch")) {
		return storeCorrupt("evaluation report decision reference")
	}
	expectedID := evaluationReportIDPrefix +
		sha256Hex([]byte(r.RawSHA256+storeReportIDHashSeparator+r.Decision.ContentSHA256))
	if err := validateReportID(r.ID); err != nil || r.ID != expectedID {
		return storeCorrupt("evaluation report id")
	}
	if err := validateStoredTime(r.CreatedAt); err != nil {
		return err
	}
	expectedSHA, err := evaluationReportContentSHA(r)
	if err != nil || !isLowerHexSHA256(r.ContentSHA256) ||
		r.ContentSHA256 != expectedSHA {
		return storeCorrupt("evaluation report content hash")
	}
	return nil
}

func artifactRefLess(left, right ArtifactRef) bool {
	if left.Kind != right.Kind {
		return left.Kind < right.Kind
	}
	return left.Name < right.Name
}

func validateArtifactRefs(refs []ArtifactRef) error {
	if len(refs) < 1 || len(refs) > maxCandidateArtifacts {
		return storeCorrupt("version artifact count")
	}
	seen := make(map[artifactKey]struct{}, len(refs))
	total := 0
	for i, ref := range refs {
		if ref.Kind != ArtifactPromptGuidance && ref.Kind != ArtifactSkill {
			return storeCorrupt("version artifact kind")
		}
		if err := validateStoreText(ref.Name, "version artifact name"); err != nil {
			return err
		}
		if ref.Kind == ArtifactPromptGuidance && ref.Name != promptGuidanceName {
			return storeCorrupt("version prompt name")
		}
		if !isLowerHexSHA256(ref.SHA256) {
			return storeCorrupt("version artifact hash")
		}
		limit := maxSkillBytes
		if ref.Kind == ArtifactPromptGuidance {
			limit = maxPromptGuidanceBytes
		}
		if ref.Size < 1 || ref.Size > limit {
			return storeCorrupt("version artifact size")
		}
		key := artifactKey{kind: ref.Kind, name: ref.Name}
		if _, duplicate := seen[key]; duplicate {
			return storeCorrupt("version duplicate artifact")
		}
		seen[key] = struct{}{}
		total += ref.Size
		if total > maxCandidateArtifactBytes {
			return storeCorrupt("version artifact total size")
		}
		if i > 0 && !artifactRefLess(refs[i-1], ref) {
			return storeCorrupt("version artifact order")
		}
	}
	return nil
}

func validateVersionObject(v Version) error {
	if v.SchemaVersion != versionStoreSchemaVersion {
		return storeCorrupt("version schema version")
	}
	if !isLowerHexSHA256(v.ProjectIDHash) {
		return storeCorrupt("version project hash")
	}
	if !parentVersionRe.MatchString(v.ParentVersionID) {
		return storeCorrupt("version parent")
	}
	if !isLowerHexSHA256(v.CandidateSHA256) ||
		v.CandidateID != candidateIDPrefix+v.CandidateSHA256 {
		return storeCorrupt("version candidate identity")
	}
	if err := validateArtifactRefs(v.Artifacts); err != nil {
		return err
	}
	if err := v.CandidateFingerprint.Validate(); err != nil {
		return storeCorrupt("version fingerprint")
	}
	if err := validateReportID(v.PromotionReportID); err != nil {
		return storeCorrupt("version promotion report id")
	}
	if !isLowerHexSHA256(v.PolicySHA256) {
		return storeCorrupt("version policy")
	}
	if err := validateStoredTime(v.CreatedAt); err != nil {
		return err
	}
	expectedSHA, err := versionContentSHA(v)
	if err != nil || !isLowerHexSHA256(v.ContentSHA256) ||
		v.ContentSHA256 != expectedSHA ||
		v.ID != versionIDPrefix+expectedSHA {
		return storeCorrupt("version content hash")
	}
	return nil
}

func validateActiveDependencies(deps ActiveDependencies) error {
	if err := deps.Base.Validate(); err != nil {
		return storeCorrupt("active dependencies base")
	}
	hashes := [...]string{
		deps.DevDatasetSHA256,
		deps.PromoDatasetSHA256,
		deps.FinalDatasetSHA256,
		deps.PolicySHA256,
		deps.PromotionReportSHA256,
		deps.FinalReportSHA256,
	}
	for _, value := range hashes {
		if !isLowerHexSHA256(value) {
			return storeCorrupt("active dependency hash")
		}
	}
	return nil
}

func validateActiveManifestObject(manifest ActiveManifest) error {
	if manifest.SchemaVersion != versionStoreSchemaVersion {
		return storeCorrupt("active manifest schema version")
	}
	if !isLowerHexSHA256(manifest.ProjectIDHash) {
		return storeCorrupt("active manifest project hash")
	}
	if manifest.Generation <= 0 {
		return storeCorrupt("active manifest generation")
	}
	if err := validateVersionID(manifest.ActiveVersionID); err != nil {
		return storeCorrupt("active manifest active version")
	}
	if manifest.PreviousGoodVersionID != "" {
		if err := validateVersionID(manifest.PreviousGoodVersionID); err != nil ||
			manifest.PreviousGoodVersionID == manifest.ActiveVersionID {
			return storeCorrupt("active manifest previous good version")
		}
	}
	if err := validateActiveDependencies(manifest.Dependencies); err != nil {
		return err
	}
	if err := validateStoredTime(manifest.UpdatedAt); err != nil {
		return err
	}
	expectedSHA, err := activeManifestContentSHA(manifest)
	if err != nil || !isLowerHexSHA256(manifest.ContentSHA256) ||
		manifest.ContentSHA256 != expectedSHA {
		return storeCorrupt("active manifest content hash")
	}
	return nil
}

func validateFrozenDependenciesUnchanged(current, candidate ActiveDependencies) error {
	if !reflect.DeepEqual(current.Base, candidate.Base) ||
		current.DevDatasetSHA256 != candidate.DevDatasetSHA256 ||
		current.PromoDatasetSHA256 != candidate.PromoDatasetSHA256 ||
		current.FinalDatasetSHA256 != candidate.FinalDatasetSHA256 ||
		current.PolicySHA256 != candidate.PolicySHA256 {
		return storeStale("frozen dependencies changed")
	}
	return nil
}

func validateReportFilter(filter ReportFilter) error {
	if filter.Kind == "" && filter.CandidateID == "" && filter.TargetVersionID == "" &&
		filter.PolicySHA256 == "" && filter.CandidateFingerprint == nil &&
		filter.DatasetSHA256 == "" {
		return storeInvalidArgument("empty report filter")
	}
	if filter.Kind != "" && filter.Kind != ReportPromotion && filter.Kind != ReportFinal {
		return storeInvalidArgument("report filter kind")
	}
	if filter.CandidateFingerprint != nil {
		if err := filter.CandidateFingerprint.Validate(); err != nil {
			return storeInvalidArgument("report filter fingerprint")
		}
	}
	return nil
}

func reportMatchesFilter(report EvaluationReport, filter ReportFilter) bool {
	raw := report.Raw
	if filter.Kind != "" && raw.Kind != filter.Kind {
		return false
	}
	if filter.CandidateID != "" && raw.CandidateID != filter.CandidateID {
		return false
	}
	if filter.TargetVersionID != "" && raw.TargetVersionID != filter.TargetVersionID {
		return false
	}
	if filter.PolicySHA256 != "" && raw.PolicySHA256 != filter.PolicySHA256 {
		return false
	}
	if filter.CandidateFingerprint != nil &&
		!reflect.DeepEqual(raw.CandidateFingerprint, *filter.CandidateFingerprint) {
		return false
	}
	if filter.DatasetSHA256 != "" && raw.Dataset.SHA256 != filter.DatasetSHA256 {
		return false
	}
	return true
}

func finalReportDependencyFilter(raw RunnerReport, targetVersionID string) ReportFilter {
	fingerprint := raw.CandidateFingerprint
	return ReportFilter{
		Kind:                 ReportFinal,
		CandidateID:          raw.CandidateID,
		TargetVersionID:      targetVersionID,
		PolicySHA256:         raw.PolicySHA256,
		CandidateFingerprint: &fingerprint,
		DatasetSHA256:        raw.Dataset.SHA256,
	}
}

type runnerReportContent struct {
	SchemaVersion        int                  `json:"schema_version"`
	Kind                 ReportKind           `json:"kind"`
	ProjectIDHash        string               `json:"project_id_sha256"`
	CandidateID          string               `json:"candidate_id"`
	CandidateSHA256      string               `json:"candidate_sha256"`
	ParentVersionID      string               `json:"parent_version_id"`
	TargetVersionID      string               `json:"target_version_id"`
	Dataset              DatasetRef           `json:"dataset"`
	PolicySHA256         string               `json:"policy_sha256"`
	CandidateFingerprint CandidateFingerprint `json:"candidate_fingerprint"`
	Runner               RunnerInfo           `json:"runner"`
	Verifier             VerifierInfo         `json:"verifier"`
	CreatedAt            time.Time            `json:"created_at"`
	Cases                []CaseReport         `json:"cases"`
}

func runnerReportContentSHA(report RunnerReport) (string, error) {
	encoded, err := json.Marshal(runnerReportContent{
		SchemaVersion:        report.SchemaVersion,
		Kind:                 report.Kind,
		ProjectIDHash:        report.ProjectIDHash,
		CandidateID:          report.CandidateID,
		CandidateSHA256:      report.CandidateSHA256,
		ParentVersionID:      report.ParentVersionID,
		TargetVersionID:      report.TargetVersionID,
		Dataset:              report.Dataset,
		PolicySHA256:         report.PolicySHA256,
		CandidateFingerprint: report.CandidateFingerprint,
		Runner:               report.Runner,
		Verifier:             report.Verifier,
		CreatedAt:            report.CreatedAt,
		Cases:                report.Cases,
	})
	if err != nil {
		return "", storeCorrupt("runner report canonical encoding")
	}
	return sha256Hex(encoded), nil
}

type gateDecisionContent struct {
	Decision      string      `json:"decision"`
	ReasonCodes   []string    `json:"reason_codes"`
	Metrics       GateMetrics `json:"metrics"`
	PolicySHA256  string      `json:"policy_sha256"`
	ReportSHA256  string      `json:"report_sha256"`
	BootstrapSeed uint64      `json:"bootstrap_seed"`
}

func gateDecisionContentSHA(decision GateDecision) (string, error) {
	encoded, err := json.Marshal(gateDecisionContent{
		Decision:      decision.Decision,
		ReasonCodes:   decision.ReasonCodes,
		Metrics:       decision.Metrics,
		PolicySHA256:  decision.PolicySHA256,
		ReportSHA256:  decision.ReportSHA256,
		BootstrapSeed: decision.BootstrapSeed,
	})
	if err != nil {
		return "", storeCorrupt("gate decision canonical encoding")
	}
	return sha256Hex(encoded), nil
}

type evaluationDecisionContent struct {
	ContentSHA256 string `json:"content_sha256"`
}

type evaluationReportContent struct {
	SchemaVersion int                       `json:"schema_version"`
	ProjectIDHash string                    `json:"project_id_sha256"`
	RawSHA256     string                    `json:"raw_sha256"`
	Decision      evaluationDecisionContent `json:"decision"`
}

func evaluationReportContentSHA(report EvaluationReport) (string, error) {
	encoded, err := json.Marshal(evaluationReportContent{
		SchemaVersion: report.SchemaVersion,
		ProjectIDHash: report.ProjectIDHash,
		RawSHA256:     report.RawSHA256,
		Decision: evaluationDecisionContent{
			ContentSHA256: report.Decision.ContentSHA256,
		},
	})
	if err != nil {
		return "", storeCorrupt("evaluation report canonical encoding")
	}
	return sha256Hex(encoded), nil
}

type versionContent struct {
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

func versionContentSHA(version Version) (string, error) {
	encoded, err := json.Marshal(versionContent{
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
		return "", storeCorrupt("version canonical encoding")
	}
	return sha256Hex(encoded), nil
}

type activeManifestContent struct {
	SchemaVersion         int                `json:"schema_version"`
	ProjectIDHash         string             `json:"project_id_sha256"`
	Generation            int64              `json:"generation"`
	ActiveVersionID       string             `json:"active_version_id"`
	PreviousGoodVersionID string             `json:"previous_good_version_id"`
	Dependencies          ActiveDependencies `json:"dependencies"`
}

func activeManifestContentSHA(manifest ActiveManifest) (string, error) {
	encoded, err := json.Marshal(activeManifestContent{
		SchemaVersion:         manifest.SchemaVersion,
		ProjectIDHash:         manifest.ProjectIDHash,
		Generation:            manifest.Generation,
		ActiveVersionID:       manifest.ActiveVersionID,
		PreviousGoodVersionID: manifest.PreviousGoodVersionID,
		Dependencies:          manifest.Dependencies,
	})
	if err != nil {
		return "", storeCorrupt("active manifest canonical encoding")
	}
	return sha256Hex(encoded), nil
}

func encodeCandidateStoredJSON(candidate Candidate) ([]byte, error) {
	encoded, err := json.Marshal(candidate)
	if err != nil || len(encoded) > maxCandidateJSONBytes {
		return nil, invalidCandidate("candidate encoding")
	}
	roundTrip, err := DecodeFinalizedCandidate(encoded)
	if err != nil || !reflect.DeepEqual(roundTrip, candidate) {
		return nil, invalidCandidate("candidate serialization")
	}
	return encoded, nil
}

func encodeStoredObject[T any](
	value T,
	maxBytes int,
	validate func(T) error,
) ([]byte, error) {
	encoded, err := json.Marshal(value)
	if err != nil || len(encoded) > maxBytes {
		return nil, storeCorrupt("stored object encoding")
	}
	decoded, err := decodeStoredObject[T](encoded, maxBytes)
	if err != nil {
		return nil, err
	}
	if err := validate(decoded); err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(decoded, value) {
		return nil, storeCorrupt("non-canonical stored object")
	}
	return encoded, nil
}

func encodeCallerStoredObject[T any](
	value T,
	maxBytes int,
	validate func(T) error,
) ([]byte, error) {
	encoded, err := json.Marshal(value)
	if err != nil || len(encoded) > maxBytes {
		return nil, storeInvalidArgument("object encoding")
	}
	var decoded T
	presence, err := decodeStrictJSON(encoded, &decoded, maxBytes)
	if err != nil {
		return nil, storeInvalidArgument("object json")
	}
	if err := requireAllJSONFields(presence, jsonPath(""), reflect.ValueOf(&decoded).Elem()); err != nil {
		return nil, storeInvalidArgument("object json field")
	}
	if err := validate(decoded); err != nil {
		if errors.Is(err, ErrCorruptStore) {
			return nil, storeInvalidArgument("object validation")
		}
		return nil, err
	}
	if !reflect.DeepEqual(decoded, value) {
		return nil, storeInvalidArgument("non-canonical object")
	}
	return encoded, nil
}

func decodeStoredObject[T any](data []byte, maxBytes int) (T, error) {
	var value T
	presence, err := decodeStrictJSON(data, &value, maxBytes)
	if err != nil {
		return value, storeCorrupt("stored json")
	}
	if err := requireAllJSONFields(presence, jsonPath(""), reflect.ValueOf(&value).Elem()); err != nil {
		return value, storeCorrupt("stored json field")
	}
	return value, nil
}

func requireAllJSONFields(
	presence strictJSONPresence,
	path jsonPath,
	value reflect.Value,
) error {
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
	}
	if !value.IsValid() {
		return nil
	}
	if value.Type() == jsonTimeType ||
		value.Type() == jsonRawMessageType ||
		value.Kind() == reflect.Interface {
		return nil
	}

	switch value.Kind() {
	case reflect.Struct:
		valueType := value.Type()
		for i := 0; i < valueType.NumField(); i++ {
			structField := valueType.Field(i)
			if structField.PkgPath != "" {
				continue
			}
			name, omitEmpty, skip := storedJSONFieldTag(structField)
			if skip {
				continue
			}
			fieldPath := appendJSONPathField(path, name)
			if _, ok := presence[fieldPath]; !ok {
				if omitEmpty {
					continue
				}
				return fmt.Errorf("%w: missing field", errStrictJSON)
			}
			if err := requireAllJSONFields(presence, fieldPath, value.Field(i)); err != nil {
				return err
			}
		}
	case reflect.Slice:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return nil
		}
		for i := 0; i < value.Len(); i++ {
			if err := requireAllJSONFields(
				presence,
				appendJSONPathIndex(path, i),
				value.Index(i),
			); err != nil {
				return err
			}
		}
	case reflect.Array:
		for i := 0; i < value.Len(); i++ {
			if err := requireAllJSONFields(
				presence,
				appendJSONPathIndex(path, i),
				value.Index(i),
			); err != nil {
				return err
			}
		}
	case reflect.Map:
		if value.IsNil() {
			return nil
		}
		iter := value.MapRange()
		for iter.Next() {
			if iter.Key().Kind() != reflect.String {
				continue
			}
			key := iter.Key().String()
			fieldPath := appendJSONPathField(path, key)
			if _, ok := presence[fieldPath]; !ok {
				return fmt.Errorf("%w: missing map field", errStrictJSON)
			}
			if err := requireAllJSONFields(presence, fieldPath, iter.Value()); err != nil {
				return err
			}
		}
	}
	return nil
}

func storedJSONFieldTag(field reflect.StructField) (name string, omitEmpty, skip bool) {
	tag := field.Tag.Get("json")
	if tag == "-" {
		return "", false, true
	}
	parts := strings.Split(tag, ",")
	name = parts[0]
	if name == "" {
		name = field.Name
	}
	for _, option := range parts[1:] {
		if option == "omitempty" {
			omitEmpty = true
		}
	}
	return name, omitEmpty, false
}

func (s *FileVersionStore) acquireProjectLock(projectHash string) (*projectLock, error) {
	project, err := s.openProjectRoot(projectHash, true)
	if err != nil {
		return nil, err
	}
	tokenRaw := make([]byte, 16)
	if _, err = rand.Read(tokenRaw); err != nil {
		return nil, mergeStoreCleanupError(
			storeIO("generate lock token"),
			project.close(),
			"close project directory",
		)
	}
	token := []byte("evolution-lock-v1:" + hex.EncodeToString(tokenRaw))
	authority, err := acquirePlatformProjectLock(project)
	if err != nil {
		return nil, mergeStoreCleanupError(err, project.close(), "close project directory")
	}
	file, err := s.openProjectLockFile(project)
	if err != nil {
		err = mergeStoreCleanupError(
			err,
			releasePlatformProjectLock(authority, nil),
			"release platform project lock",
		)
		return nil, mergeStoreCleanupError(err, project.close(), "close project directory")
	}
	secured, err := securePlatformLockFile(file, s.hooks.afterPlatformLockHeld)
	if err != nil {
		err = mergeStoreCleanupError(
			err,
			releasePlatformProjectLock(authority, nil),
			"release platform project lock",
		)
		return nil, mergeStoreCleanupError(err, project.close(), "close project directory")
	}
	info, err := initializeProjectLockMarker(project, secured, token)
	if err != nil {
		err = mergeStoreCleanupError(
			err,
			releasePlatformProjectLock(authority, secured),
			"release platform project lock",
		)
		return nil, mergeStoreCleanupError(err, project.close(), "close project directory")
	}
	return &projectLock{
		projectHash: projectHash,
		project:     project,
		path:        filepath.Join(project.path, storeLockFileName),
		info:        info,
		token:       token,
		file:        secured,
		authority:   authority,
	}, nil
}

func (s *FileVersionStore) openProjectLockFile(project *storeDir) (*os.File, error) {
	file, err := project.root.OpenFile(
		storeLockFileName,
		os.O_RDWR|os.O_CREATE|os.O_EXCL,
		0o600,
	)
	if err == nil {
		if hook := s.hooks.afterLockCreate; hook != nil {
			if hookErr := hook(); hookErr != nil {
				return nil, mergeStoreCleanupError(
					storeIO("run after lock create hook"),
					file.Close(),
					"close lock file",
				)
			}
		}
		return file, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, storeIO("create lock")
	}
	current, err := project.root.Lstat(storeLockFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, storeBusy("lock changed")
		}
		return nil, storeIO("stat lock")
	}
	if !isSafeStoreFile(current) {
		return nil, storeCorrupt("lock type")
	}
	file, err = project.root.OpenFile(storeLockFileName, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, storeBusy("lock changed")
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, storeBusy("lock held")
		}
		return nil, storeIO("open lock")
	}
	return file, nil
}

func initializeProjectLockMarker(
	project *storeDir,
	file *os.File,
	token []byte,
) (os.FileInfo, error) {
	held, err := file.Stat()
	if err != nil {
		return nil, storeIO("stat lock")
	}
	if !isSafeStoreFile(held) {
		return nil, storeCorrupt("lock type")
	}
	current, err := project.root.Lstat(storeLockFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, storeBusy("lock lost")
		}
		return nil, storeIO("stat lock")
	}
	if !isSafeStoreFile(current) || !os.SameFile(held, current) {
		return nil, storeBusy("lock replaced")
	}
	if held.Size() > storeLockMarkerMaxBytes {
		return nil, storeBusy("lock held")
	}
	if held.Size() > 0 {
		data, readErr := readProjectLockMarker(file, held.Size())
		if readErr != nil {
			return nil, storeIO("read lock marker")
		}
		if string(data) != storeLockReleasedMarker {
			return nil, storeBusy("lock held")
		}
	}
	// The exclusive platform authority is held here. An empty marker means a
	// first creator was interrupted before writing its token, or another
	// contender won the OS lock before that creator could secure it. Non-empty
	// live, foreign, malformed, or oversized markers remain fail closed above.
	if err = writeProjectLockMarker(file, token); err != nil {
		return nil, storeIO("write lock token")
	}
	held, err = file.Stat()
	if err != nil {
		return nil, storeIO("stat lock")
	}
	current, err = project.root.Lstat(storeLockFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, storeBusy("lock lost")
		}
		return nil, storeIO("stat lock")
	}
	if !isSafeStoreFile(current) || !os.SameFile(held, current) {
		return nil, storeBusy("lock replaced")
	}
	return held, nil
}

func readProjectLockMarker(file *os.File, size int64) ([]byte, error) {
	return readProjectLockMarkerWith(file.ReadAt, size)
}

func readProjectLockMarkerWith(
	readAt func([]byte, int64) (int, error),
	size int64,
) ([]byte, error) {
	if size < 0 || size > storeLockMarkerMaxBytes {
		return nil, io.ErrShortBuffer
	}
	if size == 0 {
		return []byte{}, nil
	}
	data := make([]byte, int(size))
	n, err := readAt(data, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if n != len(data) {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}

func writeProjectLockMarker(file *os.File, data []byte) error {
	if err := file.Truncate(0); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	for len(data) > 0 {
		written, err := file.Write(data)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}

func (s *FileVersionStore) verifyProjectLock(l *projectLock) error {
	if l == nil {
		return nil
	}
	heldInfo, err := l.project.root.Stat(".")
	if err != nil {
		return storeBusy("project directory lost")
	}
	currentProject, err := s.openProjectRoot(l.projectHash, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return storeBusy("project directory replaced")
		}
		return err
	}
	currentProjectInfo, statErr := currentProject.root.Stat(".")
	closeErr := currentProject.close()
	if statErr != nil {
		return mergeStoreCleanupError(
			storeIO("stat project directory"),
			closeErr,
			"close project directory",
		)
	}
	if closeErr != nil {
		return storeIO("close project directory")
	}
	if !isSafeStoreDirectory(heldInfo) || !isSafeStoreDirectory(currentProjectInfo) ||
		!os.SameFile(heldInfo, currentProjectInfo) {
		return storeBusy("project directory replaced")
	}

	if l.file == nil || l.info == nil {
		return storeBusy("lock lost")
	}
	held, err := l.file.Stat()
	if err != nil {
		return storeIO("stat held lock")
	}
	if !isSafeStoreFile(held) || !os.SameFile(l.info, held) {
		return storeBusy("lock replaced")
	}
	current, err := l.project.root.Lstat(storeLockFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return storeBusy("lock lost")
		}
		return storeIO("stat lock")
	}
	if !isSafeStoreFile(current) || !os.SameFile(held, current) {
		return storeBusy("lock replaced")
	}
	if held.Size() > storeLockMarkerMaxBytes {
		return storeBusy("lock owner changed")
	}
	data, err := readProjectLockMarker(l.file, held.Size())
	if err != nil {
		return storeIO("read lock token")
	}
	if !bytes.Equal(data, l.token) {
		return storeBusy("lock owner changed")
	}
	return nil
}

func (s *FileVersionStore) releaseProjectLock(lock *projectLock) error {
	if lock == nil || lock.released {
		return nil
	}
	lock.released = true
	verifyErr := s.verifyProjectLock(lock)
	var hookErr error
	// Run post-verification fault injection before updating the held marker or
	// releasing the OS authority. Release never unlinks .lock by pathname.
	if verifyErr == nil && s.hooks.lockRelease != nil {
		hookErr = s.hooks.lockRelease()
	}
	var markerErr error
	if verifyErr == nil {
		markerErr = writeProjectLockMarker(lock.file, []byte(storeLockReleasedMarker))
	}
	platformErr := releasePlatformProjectLock(lock.authority, lock.file)
	lock.file = nil
	lock.authority = nil
	closeErr := lock.project.close()
	var cleanupErr error
	switch {
	case errors.Is(verifyErr, ErrStoreBusy):
		// Ownership was lost. Release the held OS authority without touching
		// whichever inode or replacement path currently occupies .lock.
	case verifyErr != nil:
		cleanupErr = verifyErr
	}
	if hookErr != nil && cleanupErr == nil {
		cleanupErr = storeIO("release lock")
	}
	if markerErr != nil && cleanupErr == nil {
		cleanupErr = storeIO("release lock marker")
	}
	if platformErr != nil && cleanupErr == nil {
		cleanupErr = storeIO("release project lock")
	}
	if closeErr != nil && cleanupErr == nil {
		cleanupErr = storeIO("close project directory")
	}
	return cleanupErr
}

func joinStoreLockError(operationErr, lockErr error) error {
	if operationErr == nil {
		// Releasing the advisory lock is cleanup after the operation has
		// returned. A cleanup failure must not turn a committed operation into
		// a reported failure.
		return nil
	}
	if lockErr == nil {
		return operationErr
	}
	return errors.Join(operationErr, lockErr)
}

func (s *FileVersionStore) storeExactImmutableBytesAt(
	dir *storeDir,
	name string,
	expected []byte,
	lock *projectLock,
) error {
	existing, exists, err := s.readExistingFileAt(
		dir,
		name,
		storeMaxArtifactBytesForHealth,
	)
	if err != nil {
		return err
	}
	if exists {
		if !bytes.Equal(existing, expected) || sha256Hex(existing) != sha256Hex(expected) {
			return storeCorrupt("stored artifact content")
		}
		return nil
	}
	return s.writeAtomicBytesAt(dir, name, expected, false, lock)
}

func (s *FileVersionStore) readLimitedFileAt(
	dir *storeDir,
	name string,
	maxBytes int,
) (data []byte, err error) {
	fullPath := filepath.Join(dir.path, name)
	info, err := dir.root.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, storeIO("stat stored file")
	}
	if !isSafeStoreFile(info) {
		return nil, storeCorrupt("stored path is not a regular file")
	}
	if maxBytes > 0 && info.Size() > int64(maxBytes) {
		return nil, storeCorrupt("stored file size")
	}
	if s.hooks.beforeRead != nil {
		if err = s.hooks.beforeRead(fullPath); err != nil {
			return nil, storeIO("read stored file")
		}
	}
	file, err := dir.root.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, storeCorrupt("stored file disappeared")
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, storeIO("open stored file")
		}
		return nil, storeCorrupt("stored path changed during open")
	}
	defer func() {
		err = mergeStoreCleanupError(err, file.Close(), "close stored file")
	}()
	opened, err := file.Stat()
	if err != nil {
		return nil, storeIO("stat opened stored file")
	}
	if !isSafeStoreFile(opened) || !os.SameFile(info, opened) {
		return nil, storeCorrupt("stored file identity changed")
	}
	after, err := dir.root.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, storeCorrupt("stored file disappeared")
		}
		return nil, storeIO("restat stored file")
	}
	if !isSafeStoreFile(after) || !os.SameFile(opened, after) {
		return nil, storeCorrupt("stored file identity changed")
	}
	reader := io.Reader(file)
	if maxBytes > 0 {
		reader = io.LimitReader(file, int64(maxBytes)+1)
	}
	payload, readErr := io.ReadAll(reader)
	if readErr != nil {
		return nil, storeIO("read stored file")
	}
	if maxBytes > 0 && len(payload) > maxBytes {
		return nil, storeCorrupt("stored file size")
	}
	return payload, nil
}

func (s *FileVersionStore) readReplaceableFileAt(
	dir *storeDir,
	name string,
	maxBytes int,
) ([]byte, error) {
	fullPath := filepath.Join(dir.path, name)
	const maxAttempts = 8
	for attempt := 0; attempt < maxAttempts; attempt++ {
		info, err := dir.root.Lstat(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			return nil, storeIO("stat replaceable stored file")
		}
		if !isSafeStoreFile(info) {
			return nil, storeCorrupt("stored path is not a regular file")
		}
		if maxBytes > 0 && info.Size() > int64(maxBytes) {
			return nil, storeCorrupt("stored file size")
		}
		if s.hooks.beforeRead != nil {
			if err = s.hooks.beforeRead(fullPath); err != nil {
				return nil, storeIO("read stored file")
			}
		}
		file, err := dir.root.OpenFile(name, os.O_RDONLY, 0)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, storeCorrupt("stored file disappeared")
			}
			if errors.Is(err, os.ErrPermission) {
				return nil, storeIO("open stored file")
			}
			return nil, storeCorrupt("stored path changed during open")
		}
		closeFile := func(operationErr error) error {
			return mergeStoreCleanupError(
				operationErr,
				file.Close(),
				"close stored file",
			)
		}
		opened, err := file.Stat()
		if err != nil {
			return nil, closeFile(storeIO("stat opened stored file"))
		}
		if !isSafeStoreFile(opened) ||
			(maxBytes > 0 && opened.Size() > int64(maxBytes)) {
			return nil, closeFile(storeCorrupt("opened stored file"))
		}
		after, err := dir.root.Lstat(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, closeFile(storeCorrupt("stored file disappeared"))
			}
			return nil, closeFile(storeIO("restat stored file"))
		}
		if !isSafeStoreFile(after) {
			return nil, closeFile(storeCorrupt("stored file identity changed"))
		}
		if !os.SameFile(opened, after) {
			if closeErr := file.Close(); closeErr != nil {
				return nil, storeIO("close stored file")
			}
			continue
		}
		reader := io.Reader(file)
		if maxBytes > 0 {
			reader = io.LimitReader(file, int64(maxBytes)+1)
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return nil, closeFile(storeIO("read stored file"))
		}
		if maxBytes > 0 && len(data) > maxBytes {
			return nil, closeFile(storeCorrupt("stored file size"))
		}
		if err := file.Close(); err != nil {
			return nil, storeIO("close stored file")
		}
		return data, nil
	}
	return nil, storeCorrupt("stored file changed repeatedly")
}

func (s *FileVersionStore) readExistingFileAt(
	dir *storeDir,
	name string,
	maxBytes int,
) ([]byte, bool, error) {
	info, err := dir.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, storeIO("stat stored object")
	}
	if !isSafeStoreFile(info) {
		return nil, false, storeCorrupt("stored path is not a regular file")
	}
	if maxBytes > 0 && info.Size() > int64(maxBytes) {
		return nil, false, storeCorrupt("stored file size")
	}
	data, err := s.readLimitedFileAt(dir, name, maxBytes)
	if err != nil {
		if errors.Is(err, ErrCorruptStore) || errors.Is(err, ErrIO) {
			return nil, false, err
		}
		return nil, false, storeIO("read stored object")
	}
	return data, true, nil
}

func (s *FileVersionStore) writeAtomicBytesAt(
	dir *storeDir,
	targetName string,
	data []byte,
	replace bool,
	lock *projectLock,
) (err error) {
	if targetName == "" || targetName == "." || targetName == ".." ||
		filepath.Base(targetName) != targetName {
		return storeInvalidArgument("stored object filename")
	}
	file, tmpName, err := newStoreTempFile(dir)
	if err != nil {
		return err
	}
	cleanupTemp := true
	fileOpen := true
	defer func() {
		if fileOpen {
			err = mergeStoreCleanupError(err, file.Close(), "close temporary file")
		}
		if cleanupTemp {
			err = mergeStoreCleanupError(err, dir.root.Remove(tmpName), "remove temporary file")
		}
	}()
	if err = file.Chmod(0o600); err != nil {
		return storeIO("set temporary file mode")
	}
	if err = s.writeAllTemp(file, data); err != nil {
		return err
	}
	if err = s.syncTempFile(file); err != nil {
		return err
	}
	tmpInfo, err := file.Stat()
	if err != nil {
		return storeIO("stat temporary file")
	}
	if err = file.Close(); err != nil {
		fileOpen = false
		return storeIO("close temporary file")
	}
	fileOpen = false
	if !isSafeStoreFile(tmpInfo) {
		return storeCorrupt("temporary file type")
	}

	tmpPath := filepath.Join(dir.path, tmpName)
	targetPath := filepath.Join(dir.path, targetName)
	if s.hooks.beforeReplace != nil {
		if err = s.hooks.beforeReplace(tmpPath, targetPath); err != nil {
			return storeIO("pre-replace failure")
		}
	}
	if err = s.verifyProjectLock(lock); err != nil {
		return err
	}
	if err = s.verifyWritableDirectory(lock, dir); err != nil {
		return err
	}
	currentTemp, err := dir.root.Lstat(tmpName)
	if err != nil || !isSafeStoreFile(currentTemp) ||
		!os.SameFile(tmpInfo, currentTemp) {
		return storeCorrupt("temporary file replaced")
	}
	// No pathname check follows this hook. Ownership comes from the held OS
	// authority, so replacing .lock here cannot authorize a second writer.
	if s.hooks.beforeCommit != nil {
		if err = s.hooks.beforeCommit(tmpPath, targetPath, replace); err != nil {
			return storeIO("pre-commit failure")
		}
	}

	if replace {
		if err = dir.root.Rename(tmpName, targetName); err != nil {
			return storeIO("replace active file")
		}
		cleanupTemp = false
	} else {
		if err = dir.root.Link(tmpName, targetName); err != nil {
			if errors.Is(err, os.ErrExist) {
				return storeIDConflict("stored object")
			}
			return storeIO("install immutable file")
		}
		if err = dir.root.Remove(tmpName); err != nil {
			return storeIO("remove temporary file")
		}
		cleanupTemp = false
	}
	// The atomic install is already visible. Directory sync is a best-effort
	// durability barrier; a failure here cannot roll the commit back and must
	// not be reported as a pre-commit failure.
	s.syncCommittedDirectoryBestEffort(dir)
	return nil
}

func (s *FileVersionStore) syncCommittedDirectoryBestEffort(dir *storeDir) {
	if syncErr := s.syncStoredDirectoryAt(dir); syncErr != nil {
		// The atomic rename or link is already visible, so durability sync
		// failures are intentionally not reported as commit failures.
		return
	}
}

func newStoreTempFile(dir *storeDir) (*os.File, string, error) {
	var random [16]byte
	for range 16 {
		if _, err := rand.Read(random[:]); err != nil {
			return nil, "", storeIO("generate temporary filename")
		}
		name := ".tmp-" + hex.EncodeToString(random[:])
		file, err := dir.root.OpenFile(
			name,
			os.O_WRONLY|os.O_CREATE|os.O_EXCL,
			0o600,
		)
		if err == nil {
			return file, name, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return nil, "", storeIO("create temporary file")
	}
	return nil, "", storeIO("temporary filename collision")
}

func (s *FileVersionStore) verifyWritableDirectory(
	lock *projectLock,
	dir *storeDir,
) error {
	if dir == lock.project {
		return nil
	}
	heldInfo, err := dir.root.Stat(".")
	if err != nil {
		return storeBusy("storage directory lost")
	}
	current, err := openChildStoreDir(lock.project, filepath.Base(dir.path), false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return storeBusy("storage directory replaced")
		}
		return err
	}
	currentInfo, statErr := current.root.Stat(".")
	closeErr := current.close()
	if statErr != nil {
		return mergeStoreCleanupError(
			storeIO("stat storage directory"),
			closeErr,
			"close storage directory",
		)
	}
	if closeErr != nil {
		return storeIO("close storage directory")
	}
	if !isSafeStoreDirectory(heldInfo) || !isSafeStoreDirectory(currentInfo) ||
		!os.SameFile(heldInfo, currentInfo) {
		return storeBusy("storage directory replaced")
	}
	return nil
}

func (s *FileVersionStore) syncStoredDirectoryAt(dir *storeDir) error {
	if s.hooks.syncDirectory != nil {
		return s.hooks.syncDirectory(dir.path)
	}
	file, err := dir.root.Open(".")
	if err != nil {
		return err
	}
	syncErr := syncDirectoryFile(file)
	closeErr := file.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func (s *FileVersionStore) writeAllTemp(file *os.File, data []byte) error {
	var written int
	var err error
	if s.hooks.write != nil {
		written, err = s.hooks.write(file, data)
	} else {
		written, err = file.Write(data)
	}
	if err != nil {
		return storeIO("write temporary file")
	}
	if written != len(data) {
		return storeIO("short write")
	}
	return nil
}

func (s *FileVersionStore) syncTempFile(file *os.File) error {
	var err error
	if s.hooks.syncFile != nil {
		err = s.hooks.syncFile(file)
	} else {
		err = file.Sync()
	}
	if err != nil {
		return storeIO("sync temporary file")
	}
	return nil
}

func (s *FileVersionStore) loadActiveManifestAt(
	project *storeDir,
) (ActiveManifest, error) {
	data, err := s.readReplaceableFileAt(project, storeActiveFileName, maxActiveManifestJSONBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ActiveManifest{}, storeNotFound("active manifest")
		}
		if errors.Is(err, ErrCorruptStore) || errors.Is(err, ErrIO) {
			return ActiveManifest{}, err
		}
		return ActiveManifest{}, storeIO("read active manifest")
	}
	manifest, err := decodeStoredObject[ActiveManifest](data, maxActiveManifestJSONBytes)
	if err != nil {
		return ActiveManifest{}, err
	}
	if err := validateActiveManifestObject(manifest); err != nil {
		return ActiveManifest{}, err
	}
	if manifest.ProjectIDHash != filepath.Base(project.path) {
		return ActiveManifest{}, storeCorrupt("active manifest project")
	}
	return manifest, nil
}

func (s *FileVersionStore) decodeRunnerReportFile(data []byte) (RunnerReport, error) {
	report, err := decodeStoredObject[RunnerReport](data, maxRawReportJSONBytes)
	if err != nil {
		return RunnerReport{}, err
	}
	if err := validateRunnerReportObject(report); err != nil {
		return RunnerReport{}, err
	}
	return report, nil
}

func mapMissingStoreObject(
	err error,
	missingIsCorrupt bool,
	missingDetail string,
) error {
	if errors.Is(err, os.ErrNotExist) {
		if missingIsCorrupt {
			return storeCorrupt(missingDetail)
		}
		return storeNotFound(missingDetail)
	}
	if errors.Is(err, ErrCorruptStore) || errors.Is(err, ErrIO) {
		return err
	}
	return storeIO("read stored object")
}

func (s *FileVersionStore) loadRawReportBySHAAt(
	project *storeDir,
	rawSHA256 string,
	missingIsCorrupt bool,
) (report RunnerReport, err error) {
	if err = validateSHA256Value(rawSHA256); err != nil {
		return RunnerReport{}, err
	}
	rawDir, err := openChildStoreDir(project, storeRawReportsDirectoryName, false)
	if err != nil {
		return RunnerReport{}, mapMissingStoreObject(err, missingIsCorrupt, "raw report")
	}
	defer func() {
		err = mergeStoreCleanupError(err, rawDir.close(), "close raw reports directory")
	}()
	data, err := s.readLimitedFileAt(
		rawDir,
		rawSHA256+".json",
		maxRawReportJSONBytes,
	)
	if err != nil {
		return RunnerReport{}, mapMissingStoreObject(err, missingIsCorrupt, "raw report")
	}
	report, err = s.decodeRunnerReportFile(data)
	if err != nil {
		return RunnerReport{}, err
	}
	if report.ProjectIDHash != filepath.Base(project.path) ||
		report.ContentSHA256 != rawSHA256 {
		return RunnerReport{}, storeCorrupt("raw report identity")
	}
	return report, nil
}

func (s *FileVersionStore) decodeEvaluationReportFile(data []byte) (EvaluationReport, error) {
	report, err := decodeStoredObject[EvaluationReport](data, maxEvaluationReportJSONBytes)
	if err != nil {
		return EvaluationReport{}, err
	}
	if err := validateEvaluationReportObject(report); err != nil {
		return EvaluationReport{}, err
	}
	return report, nil
}

func (s *FileVersionStore) loadEvaluationReportByIDAt(
	project *storeDir,
	reportID string,
) (report EvaluationReport, err error) {
	if err = validateReportID(reportID); err != nil {
		return EvaluationReport{}, err
	}
	reportsDir, err := openChildStoreDir(project, storeReportsDirectoryName, false)
	if err != nil {
		return EvaluationReport{}, mapMissingStoreObject(err, false, "evaluation report")
	}
	defer func() {
		err = mergeStoreCleanupError(err, reportsDir.close(), "close reports directory")
	}()
	data, err := s.readLimitedFileAt(
		reportsDir,
		reportID+".json",
		maxEvaluationReportJSONBytes,
	)
	if err != nil {
		return EvaluationReport{}, mapMissingStoreObject(err, false, "evaluation report")
	}
	report, err = s.decodeEvaluationReportFile(data)
	if err != nil {
		return EvaluationReport{}, err
	}
	if report.ProjectIDHash != filepath.Base(project.path) || report.ID != reportID {
		return EvaluationReport{}, storeCorrupt("evaluation report identity")
	}
	raw, err := s.loadRawReportBySHAAt(project, report.RawSHA256, true)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return EvaluationReport{}, storeCorrupt("missing raw report")
		}
		return EvaluationReport{}, err
	}
	if !reflect.DeepEqual(raw, report.Raw) {
		return EvaluationReport{}, storeCorrupt("embedded raw report")
	}
	return report, nil
}

func (s *FileVersionStore) decodeVersionFile(data []byte) (Version, error) {
	version, err := decodeStoredObject[Version](data, maxVersionJSONBytes)
	if err != nil {
		return Version{}, err
	}
	if err := validateVersionObject(version); err != nil {
		return Version{}, err
	}
	return version, nil
}

func (s *FileVersionStore) loadVersionFileAt(
	project *storeDir,
	versionID string,
) (version Version, err error) {
	if err = validateVersionID(versionID); err != nil {
		return Version{}, err
	}
	versionsDir, err := openChildStoreDir(project, storeVersionsDirectoryName, false)
	if err != nil {
		return Version{}, mapMissingStoreObject(err, false, "version")
	}
	defer func() {
		err = mergeStoreCleanupError(err, versionsDir.close(), "close versions directory")
	}()
	data, err := s.readLimitedFileAt(versionsDir, versionID+".json", maxVersionJSONBytes)
	if err != nil {
		return Version{}, mapMissingStoreObject(err, false, "version")
	}
	version, err = s.decodeVersionFile(data)
	if err != nil {
		return Version{}, err
	}
	if version.ProjectIDHash != filepath.Base(project.path) || version.ID != versionID {
		return Version{}, storeCorrupt("version identity")
	}
	return version, nil
}

func (s *FileVersionStore) loadCandidateByIDAt(
	project *storeDir,
	candidateID string,
) (candidate Candidate, err error) {
	if err = validateCandidateID(candidateID); err != nil {
		return Candidate{}, err
	}
	candidatesDir, err := openChildStoreDir(project, storeCandidatesDirectoryName, false)
	if err != nil {
		return Candidate{}, mapMissingStoreObject(err, false, "candidate")
	}
	defer func() {
		err = mergeStoreCleanupError(err, candidatesDir.close(), "close candidates directory")
	}()
	data, err := s.readLimitedFileAt(
		candidatesDir,
		candidateID+".json",
		maxCandidateJSONBytes,
	)
	if err != nil {
		return Candidate{}, mapMissingStoreObject(err, false, "candidate")
	}
	candidate, err = DecodeFinalizedCandidate(data)
	if err != nil {
		return Candidate{}, storeCorrupt("stored candidate")
	}
	if candidate.ProjectIDHash != filepath.Base(project.path) ||
		candidate.ID != candidateID {
		return Candidate{}, storeCorrupt("candidate identity")
	}
	return candidate, nil
}

func (s *FileVersionStore) listEvaluationReportsAt(
	project *storeDir,
	ignoreTemp bool,
) (result []EvaluationReport, err error) {
	_ = ignoreTemp
	reportsDir, err := openChildStoreDir(project, storeReportsDirectoryName, false)
	if errors.Is(err, os.ErrNotExist) {
		return []EvaluationReport{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		err = mergeStoreCleanupError(err, reportsDir.close(), "close reports directory")
	}()
	names, err := listStoreDirectoryNames(reportsDir)
	if err != nil {
		return nil, err
	}
	reports := make([]EvaluationReport, 0, len(names))
	for _, name := range names {
		if strings.HasPrefix(name, ".tmp-") {
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			return nil, storeCorrupt("report filename")
		}
		reportID := strings.TrimSuffix(name, ".json")
		if err = validateReportID(reportID); err != nil {
			return nil, storeCorrupt("report filename")
		}
		report, loadErr := s.loadEvaluationReportByIDAt(project, reportID)
		if loadErr != nil {
			if errors.Is(loadErr, ErrNotFound) {
				return nil, storeCorrupt("missing report")
			}
			return nil, loadErr
		}
		reports = append(reports, report)
	}
	sort.Slice(reports, func(i, j int) bool {
		if reports[i].CreatedAt.Equal(reports[j].CreatedAt) {
			return reports[i].ID < reports[j].ID
		}
		return reports[i].CreatedAt.Before(reports[j].CreatedAt)
	})
	return reports, nil
}

func listStoreDirectoryNames(dir *storeDir) ([]string, error) {
	file, err := dir.root.Open(".")
	if err != nil {
		return nil, storeIO("open object directory")
	}
	entries, readErr := file.ReadDir(-1)
	closeErr := file.Close()
	if readErr != nil {
		return nil, storeIO("read object directory")
	}
	if closeErr != nil {
		return nil, storeIO("close object directory")
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

type validatedVersionGraph struct {
	version      Version
	candidate    Candidate
	promotion    EvaluationReport
	final        EvaluationReport
	dependencies ActiveDependencies
}

func (s *FileVersionStore) validateVersionGraphAt(
	project *storeDir,
	projectHash string,
	version Version,
	requireFinal bool,
	missingIsCorrupt bool,
	ignoreTemps bool,
) (validatedVersionGraph, error) {
	return s.validateVersionGraphWithVisitedAt(
		project,
		projectHash,
		version,
		requireFinal,
		missingIsCorrupt,
		ignoreTemps,
		make(map[string]struct{}),
	)
}

func (s *FileVersionStore) validateVersionGraphWithVisitedAt(
	project *storeDir,
	projectHash string,
	version Version,
	requireFinal bool,
	missingIsCorrupt bool,
	ignoreTemps bool,
	visited map[string]struct{},
) (result validatedVersionGraph, err error) {
	if err = validateVersionObject(version); err != nil {
		return validatedVersionGraph{}, err
	}
	if version.ProjectIDHash != projectHash {
		return validatedVersionGraph{}, storeCorrupt("version project")
	}
	if _, cycle := visited[version.ID]; cycle {
		return validatedVersionGraph{}, storeCorrupt("version parent cycle")
	}
	visited[version.ID] = struct{}{}

	mapMissing := func(err error) error {
		if missingIsCorrupt && errors.Is(err, ErrNotFound) {
			return storeCorrupt("missing version dependency")
		}
		return err
	}

	candidate, err := s.loadCandidateByIDAt(project, version.CandidateID)
	if err != nil {
		return validatedVersionGraph{}, mapMissing(err)
	}
	if candidate.ProjectIDHash != version.ProjectIDHash ||
		candidate.ParentVersionID != version.ParentVersionID ||
		candidate.ContentSHA256 != version.CandidateSHA256 ||
		!reflect.DeepEqual(candidate.CandidateFingerprint, version.CandidateFingerprint) {
		return validatedVersionGraph{}, storeCorrupt("version candidate reference")
	}
	expectedRefs := make([]ArtifactRef, 0, len(candidate.Artifacts))
	artifactsDir, err := openChildStoreDir(project, storeArtifactsDirectoryName, false)
	if err != nil {
		return validatedVersionGraph{}, mapMissing(err)
	}
	defer func() {
		err = mergeStoreCleanupError(err, artifactsDir.close(), "close artifacts directory")
	}()
	for _, artifact := range candidate.Artifacts {
		expectedRefs = append(expectedRefs, ArtifactRef{
			Kind:   artifact.Kind,
			Name:   artifact.Name,
			SHA256: artifact.SHA256,
			Size:   artifact.Size,
		})
		data, readErr := s.readLimitedFileAt(
			artifactsDir,
			artifact.SHA256+".data",
			storeMaxArtifactBytesForHealth,
		)
		if readErr != nil {
			return validatedVersionGraph{}, mapMissing(
				mapMissingStoreObject(readErr, missingIsCorrupt, "artifact"),
			)
		}
		if !bytes.Equal(data, []byte(artifact.Content)) ||
			len(data) != artifact.Size ||
			sha256Hex(data) != artifact.SHA256 {
			return validatedVersionGraph{}, storeCorrupt("artifact bytes")
		}
	}
	if !reflect.DeepEqual(version.Artifacts, expectedRefs) {
		return validatedVersionGraph{}, storeCorrupt("version artifact references")
	}

	promotion, err := s.loadEvaluationReportByIDAt(project, version.PromotionReportID)
	if err != nil {
		return validatedVersionGraph{}, mapMissing(err)
	}
	if promotion.Raw.Kind != ReportPromotion ||
		promotion.Raw.CandidateID != candidate.ID ||
		promotion.Raw.CandidateSHA256 != candidate.ContentSHA256 ||
		promotion.Raw.ParentVersionID != candidate.ParentVersionID ||
		promotion.Raw.TargetVersionID != "" ||
		promotion.Raw.PolicySHA256 != version.PolicySHA256 ||
		!reflect.DeepEqual(promotion.Raw.CandidateFingerprint, candidate.CandidateFingerprint) ||
		promotion.Raw.ProjectIDHash != projectHash {
		return validatedVersionGraph{}, storeCorrupt("promotion report reference")
	}
	if err = validatePromotedReport(promotion); err != nil {
		return validatedVersionGraph{}, err
	}

	if version.ParentVersionID != storeBaseParentVersionID {
		parent, loadErr := s.loadVersionFileAt(project, version.ParentVersionID)
		if loadErr != nil {
			return validatedVersionGraph{}, mapMissing(loadErr)
		}
		if _, validateErr := s.validateVersionGraphWithVisitedAt(
			project,
			projectHash,
			parent,
			false,
			missingIsCorrupt,
			ignoreTemps,
			visited,
		); validateErr != nil {
			return validatedVersionGraph{}, validateErr
		}
	}

	result = validatedVersionGraph{
		version:   version,
		candidate: candidate,
		promotion: promotion,
	}
	if !requireFinal {
		return result, nil
	}
	final, err := s.findUniqueMatchingFinalReportAt(
		project,
		projectHash,
		version,
		candidate,
		ignoreTemps,
	)
	if err != nil {
		return validatedVersionGraph{}, err
	}
	result.final = final
	result.dependencies = ActiveDependencies{
		Base:                  candidate.CandidateFingerprint.Base,
		DevDatasetSHA256:      candidate.CandidateFingerprint.DevDatasetSHA256,
		PromoDatasetSHA256:    promotion.Raw.Dataset.SHA256,
		FinalDatasetSHA256:    final.Raw.Dataset.SHA256,
		PolicySHA256:          version.PolicySHA256,
		PromotionReportSHA256: promotion.ContentSHA256,
		FinalReportSHA256:     final.ContentSHA256,
	}
	if err = validateActiveDependencies(result.dependencies); err != nil {
		return validatedVersionGraph{}, err
	}
	return result, nil
}

func (s *FileVersionStore) findUniqueMatchingFinalReportAt(
	project *storeDir,
	projectHash string,
	version Version,
	candidate Candidate,
	ignoreTemps bool,
) (EvaluationReport, error) {
	reports, err := s.listEvaluationReportsAt(project, ignoreTemps)
	if err != nil {
		return EvaluationReport{}, err
	}
	matches := make([]EvaluationReport, 0, 1)
	for _, report := range reports {
		raw := report.Raw
		if raw.Kind != ReportFinal ||
			raw.ProjectIDHash != projectHash ||
			raw.CandidateID != candidate.ID ||
			raw.CandidateSHA256 != candidate.ContentSHA256 ||
			raw.ParentVersionID != version.ParentVersionID ||
			raw.TargetVersionID != version.ID ||
			raw.PolicySHA256 != version.PolicySHA256 ||
			!reflect.DeepEqual(raw.CandidateFingerprint, candidate.CandidateFingerprint) ||
			raw.Dataset.Role != DatasetFinal {
			continue
		}
		matches = append(matches, report)
	}
	if len(matches) == 0 {
		return EvaluationReport{}, storeGateNotPromoted("final confirmation failed")
	}
	if len(matches) > 1 {
		return EvaluationReport{}, storeIDConflict("multiple matching final reports")
	}
	final := matches[0]
	if err := validatePromotedReport(final); err != nil {
		return EvaluationReport{}, err
	}
	return final, nil
}

func (s *FileVersionStore) validateActiveGraphAt(
	project *storeDir,
	projectHash string,
	manifest ActiveManifest,
	ignoreTemps bool,
) error {
	version, err := s.loadVersionFileAt(project, manifest.ActiveVersionID)
	if err != nil {
		if shouldPreserveGraphError(err) {
			return err
		}
		return storeCorrupt("active version")
	}
	graph, err := s.validateVersionGraphAt(
		project,
		projectHash,
		version,
		true,
		true,
		ignoreTemps,
	)
	if err != nil {
		if shouldPreserveGraphError(err) {
			return err
		}
		return storeCorrupt("active version graph")
	}
	if !reflect.DeepEqual(graph.dependencies, manifest.Dependencies) {
		return storeCorrupt("active dependencies")
	}
	expectedPreviousGood := version.ParentVersionID
	if expectedPreviousGood == storeBaseParentVersionID {
		expectedPreviousGood = ""
	}
	if manifest.PreviousGoodVersionID != expectedPreviousGood {
		return storeCorrupt("active previous good relation")
	}
	if expectedPreviousGood != "" {
		previous, err := s.loadVersionFileAt(project, expectedPreviousGood)
		if shouldPreserveGraphError(err) {
			return err
		}
		if err != nil || previous.ProjectIDHash != projectHash {
			return storeCorrupt("active previous good version")
		}
	}
	return nil
}

func shouldPreserveGraphError(err error) bool {
	return errors.Is(err, ErrIO) ||
		errors.Is(err, ErrIDConflict) ||
		errors.Is(err, ErrIsolationUnverified) ||
		errors.Is(err, ErrGateNotPromoted)
}

func (s *FileVersionStore) checkCandidateDirectoryIntegrityAt(
	project *storeDir,
	projectHash string,
	ignoreTemp bool,
) (err error) {
	_ = ignoreTemp
	dir, err := openChildStoreDir(project, storeCandidatesDirectoryName, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, dir.close(), "close candidates directory")
	}()
	names, err := listStoreDirectoryNames(dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, ".tmp-") {
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			return storeCorrupt("candidate filename")
		}
		id := strings.TrimSuffix(name, ".json")
		if _, err = s.loadCandidateByIDAt(project, id); err != nil {
			if errors.Is(err, ErrIO) {
				return err
			}
			return storeCorrupt("candidate integrity")
		}
	}
	_ = projectHash
	return nil
}

func (s *FileVersionStore) checkRawReportDirectoryIntegrityAt(
	project *storeDir,
	projectHash string,
	ignoreTemp bool,
) (err error) {
	_ = ignoreTemp
	dir, err := openChildStoreDir(project, storeRawReportsDirectoryName, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, dir.close(), "close raw reports directory")
	}()
	names, err := listStoreDirectoryNames(dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, ".tmp-") {
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			return storeCorrupt("raw report filename")
		}
		rawSHA := strings.TrimSuffix(name, ".json")
		if _, err = s.loadRawReportBySHAAt(project, rawSHA, true); err != nil {
			if errors.Is(err, ErrIO) {
				return err
			}
			return storeCorrupt("raw report integrity")
		}
	}
	_ = projectHash
	return nil
}

func (s *FileVersionStore) checkReportDirectoryIntegrityAt(
	project *storeDir,
	ignoreTemp bool,
) (err error) {
	if _, err = s.listEvaluationReportsAt(project, ignoreTemp); err != nil {
		return err
	}
	return nil
}

func (s *FileVersionStore) checkVersionDirectoryIntegrityAt(
	project *storeDir,
	projectHash string,
	ignoreTemp bool,
) (err error) {
	dir, err := openChildStoreDir(project, storeVersionsDirectoryName, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, dir.close(), "close versions directory")
	}()
	names, err := listStoreDirectoryNames(dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, ".tmp-") {
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			return storeCorrupt("version filename")
		}
		versionID := strings.TrimSuffix(name, ".json")
		version, loadErr := s.loadVersionFileAt(project, versionID)
		if loadErr != nil {
			if errors.Is(loadErr, ErrIO) {
				return loadErr
			}
			return storeCorrupt("version integrity")
		}
		if _, validateErr := s.validateVersionGraphAt(
			project,
			projectHash,
			version,
			false,
			true,
			ignoreTemp,
		); validateErr != nil {
			if errors.Is(validateErr, ErrIO) {
				return validateErr
			}
			return storeCorrupt("version dependency integrity")
		}
	}
	return nil
}

func (s *FileVersionStore) checkArtifactDirectoryIntegrityAt(
	project *storeDir,
	projectHash string,
	ignoreTemp bool,
) (err error) {
	_ = ignoreTemp
	dir, err := openChildStoreDir(project, storeArtifactsDirectoryName, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		err = mergeStoreCleanupError(err, dir.close(), "close artifacts directory")
	}()
	names, err := listStoreDirectoryNames(dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, ".tmp-") {
			continue
		}
		if !strings.HasSuffix(name, ".data") {
			return storeCorrupt("artifact filename")
		}
		sha := strings.TrimSuffix(name, ".data")
		if !isLowerHexSHA256(sha) {
			return storeCorrupt("artifact filename")
		}
		data, readErr := s.readLimitedFileAt(dir, name, storeMaxArtifactBytesForHealth)
		if readErr != nil {
			if errors.Is(readErr, ErrIO) {
				return readErr
			}
			return storeCorrupt("artifact integrity")
		}
		if len(data) < 1 || len(data) > storeMaxArtifactBytesForHealth ||
			sha256Hex(data) != sha {
			return storeCorrupt("artifact integrity")
		}
	}
	_ = projectHash
	return nil
}
