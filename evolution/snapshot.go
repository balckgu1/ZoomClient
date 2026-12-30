package evolution

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"

	"zoomClient/skills"
)

const (
	snapshotStoreDirectoryName  = "snapshots"
	snapshotSkillsDirectoryName = "skills"
	snapshotSkillFileName       = "SKILL.md"
	snapshotDirectoryMode       = 0o700
	snapshotFileMode            = 0o600
)

// RuntimeSnapshot is the immutable runtime view of one published version.
type RuntimeSnapshot struct {
	VersionID         string
	ProjectIDHash     string
	PromptGuidance    string
	PromptAssetSHA256 string
	SkillDir          string
	ArtifactHashes    []string
}

// PrepareRuntimeSnapshot resolves the active version through the service
// boundary, verifies it is fresh, and materializes it only after every gate
// succeeds.
func PrepareRuntimeSnapshot(
	ctx context.Context,
	dataRoot string,
	service *Service,
) (RuntimeSnapshot, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return RuntimeSnapshot{}, err
	}
	if service == nil {
		return RuntimeSnapshot{}, fmt.Errorf("%w: runtime snapshot service", ErrInvalidConfig)
	}
	if dataRoot == "" {
		return RuntimeSnapshot{}, storeInvalidArgument("snapshot data root")
	}
	if service.mode != ModeEvaluate {
		return RuntimeSnapshot{}, fmt.Errorf("%w: runtime snapshot disabled", ErrDisabled)
	}
	if err := service.checkExperienceMode(ctx); err != nil {
		return RuntimeSnapshot{}, err
	}
	if err := service.checkKillSwitch(ctx); err != nil {
		return RuntimeSnapshot{}, err
	}
	if service.store == nil || !isLowerHexSHA256(service.projectHash) {
		return RuntimeSnapshot{}, fmt.Errorf("%w: runtime snapshot dependency", ErrInvalidConfig)
	}
	if err := checkExecutionContext(ctx); err != nil {
		return RuntimeSnapshot{}, err
	}

	active, err := service.store.Active(ctx, service.projectHash)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return RuntimeSnapshot{}, contextErr
	}
	if err != nil {
		return RuntimeSnapshot{}, mapVersionStoreError("active manifest", err)
	}
	if err := validateActiveManifestObject(active); err != nil {
		return RuntimeSnapshot{}, mapVersionStoreError("active manifest", err)
	}
	if active.ProjectIDHash != service.projectHash {
		return RuntimeSnapshot{}, fmt.Errorf("%w: active manifest project", ErrCorruptStore)
	}

	stale, err := service.CheckStale(ctx, active.ActiveVersionID)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return RuntimeSnapshot{}, contextErr
	}
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	if stale.Stale {
		return RuntimeSnapshot{}, fmt.Errorf("%w: runtime snapshot stale", ErrStale)
	}

	graph, err := service.loadStaleVersionGraph(ctx, active.ActiveVersionID)
	if contextErr := checkExecutionContext(ctx); contextErr != nil {
		return RuntimeSnapshot{}, contextErr
	}
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	if graph.version.ID != active.ActiveVersionID ||
		graph.version.ProjectIDHash != service.projectHash {
		return RuntimeSnapshot{}, fmt.Errorf(
			"%w: runtime snapshot version identity",
			ErrCorruptStore,
		)
	}
	if err := checkExecutionContext(ctx); err != nil {
		return RuntimeSnapshot{}, err
	}
	if service.mode != ModeEvaluate {
		return RuntimeSnapshot{}, fmt.Errorf("%w: runtime snapshot disabled", ErrDisabled)
	}
	if err := service.checkExperienceMode(ctx); err != nil {
		return RuntimeSnapshot{}, err
	}
	if err := service.checkKillSwitch(ctx); err != nil {
		return RuntimeSnapshot{}, err
	}
	return MaterializeSnapshot(
		dataRoot,
		service.projectHash,
		graph.version,
		graph.candidate.Artifacts,
	)
}

// MaterializeSnapshot validates a version and its complete artifact set, then
// materializes skills below the project's controlled-evolution snapshot tree.
// Existing snapshots are revalidated and never overwritten.
func MaterializeSnapshot(
	dataRoot, projectHash string,
	version Version,
	artifacts []Artifact,
) (RuntimeSnapshot, error) {
	if dataRoot == "" {
		return RuntimeSnapshot{}, storeInvalidArgument("snapshot data root")
	}
	if !isLowerHexSHA256(projectHash) {
		return RuntimeSnapshot{}, storeInvalidArgument("project hash")
	}
	if err := validateVersionObject(version); err != nil {
		return RuntimeSnapshot{}, err
	}
	if version.ProjectIDHash != projectHash {
		return RuntimeSnapshot{}, storeCorrupt("snapshot project mismatch")
	}
	if err := validateFinalizedArtifacts(artifacts); err != nil {
		return RuntimeSnapshot{}, err
	}
	if err := validateSnapshotArtifactRefs(version.Artifacts, artifacts); err != nil {
		return RuntimeSnapshot{}, err
	}

	skillArtifacts := snapshotSkillArtifacts(artifacts)
	for _, artifact := range skillArtifacts {
		if err := validateSkillWithRegistry(artifact); err != nil {
			return RuntimeSnapshot{}, err
		}
	}

	store := NewFileVersionStore(dataRoot)
	project, err := openSnapshotProjectRoot(store, projectHash)
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	defer project.close()

	snapshots, _, err := openOrCreateSnapshotDirectory(project, snapshotStoreDirectoryName)
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	defer snapshots.close()

	versionDir, versionDirCreated, err := openOrCreateSnapshotDirectory(snapshots, version.ID)
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	if !versionDirCreated {
		defer versionDir.close()
		if err := validateExistingSnapshot(store, snapshots, versionDir, skillArtifacts); err != nil {
			return RuntimeSnapshot{}, err
		}
		return runtimeSnapshot(projectHash, version, artifacts, filepath.Join(
			snapshots.path,
			version.ID,
			snapshotSkillsDirectoryName,
		)), nil
	}

	cleanupVersion := true
	defer func() {
		if cleanupVersion {
			_ = snapshots.root.RemoveAll(version.ID)
		}
	}()
	defer versionDir.close()

	skillsDir, created, err := openOrCreateSnapshotDirectory(versionDir, snapshotSkillsDirectoryName)
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	if !created {
		_ = skillsDir.close()
		return RuntimeSnapshot{}, storeCorrupt("snapshot skills directory conflict")
	}
	defer skillsDir.close()

	for _, artifact := range skillArtifacts {
		skillDir, skillCreated, err := openOrCreateSnapshotDirectory(skillsDir, artifact.Name)
		if err != nil {
			return RuntimeSnapshot{}, err
		}
		if !skillCreated {
			_ = skillDir.close()
			return RuntimeSnapshot{}, storeCorrupt("snapshot skill directory conflict")
		}
		writeErr := writeSnapshotFileAt(skillDir, snapshotSkillFileName, []byte(artifact.Content))
		closeErr := skillDir.close()
		if writeErr != nil {
			return RuntimeSnapshot{}, writeErr
		}
		if closeErr != nil {
			return RuntimeSnapshot{}, storeIO("close snapshot skill directory")
		}
	}

	cleanupVersion = false
	return runtimeSnapshot(projectHash, version, artifacts, skillsDir.path), nil
}

func runtimeSnapshot(
	projectHash string,
	version Version,
	artifacts []Artifact,
	skillDir string,
) RuntimeSnapshot {
	hashes := make([]string, 0, len(artifacts))
	snapshot := RuntimeSnapshot{
		VersionID:     version.ID,
		ProjectIDHash: projectHash,
		SkillDir:      skillDir,
	}
	for _, artifact := range artifacts {
		hashes = append(hashes, artifact.SHA256)
		switch artifact.Kind {
		case ArtifactPromptGuidance:
			snapshot.PromptGuidance = artifact.Content
			snapshot.PromptAssetSHA256 = artifact.SHA256
		}
	}
	snapshot.ArtifactHashes = hashes
	return snapshot
}

func validateSnapshotArtifactRefs(refs []ArtifactRef, artifacts []Artifact) error {
	if len(refs) != len(artifacts) {
		return invalidCandidate("snapshot artifact count")
	}
	for i, ref := range refs {
		artifact := artifacts[i]
		if ref.Kind != artifact.Kind ||
			ref.Name != artifact.Name ||
			ref.SHA256 != artifact.SHA256 ||
			ref.Size != artifact.Size {
			return invalidCandidate("snapshot artifact reference")
		}
	}
	return nil
}

func snapshotSkillArtifacts(artifacts []Artifact) []Artifact {
	out := make([]Artifact, 0, len(artifacts))
	for _, artifact := range artifacts {
		if artifact.Kind == ArtifactSkill {
			out = append(out, artifact)
		}
	}
	return out
}

func validateSkillWithRegistry(artifact Artifact) error {
	if err := skills.ValidateSkillName(artifact.Name); err != nil {
		return invalidCandidate("skill name")
	}
	if err := validateSkillFrontmatterKeys(artifact.Content); err != nil {
		return err
	}
	manifest, body, err := skills.ParseSkillContent(artifact.Content)
	if err != nil {
		return invalidCandidate("skill frontmatter")
	}
	if err := validateSkillManifestSafety(manifest); err != nil {
		return err
	}
	if manifest.Name == "" || manifest.Name != artifact.Name {
		return invalidCandidate("skill manifest name")
	}
	if manifest.Description == "" || len(bytes.TrimSpace([]byte(manifest.Description))) == 0 {
		return invalidCandidate("skill description")
	}
	if manifest.AllowedTools != "" {
		return invalidCandidate("skill allowed-tools")
	}
	flags := skills.ScanSkill(manifest, body)
	if skills.MaxSeverity(flags) >= skills.FlagWarn {
		return invalidCandidate("skill vetting")
	}
	return validateSkillRegistry(artifact, manifest, body)
}

type registrySkillXML struct {
	XMLName xml.Name `xml:"skill"`
	Name    string   `xml:"name,attr"`
	BaseDir string   `xml:"basedir,attr"`
	Body    string   `xml:",chardata"`
}

func validateSkillRegistry(
	artifact Artifact,
	expectedManifest skills.SkillManifest,
	expectedBody string,
) error {
	tempRoot, err := os.MkdirTemp("", "zoomclient-skill-registry-*")
	if err != nil {
		return storeIO("create skill registry probe")
	}
	defer os.RemoveAll(tempRoot)

	skillDir := filepath.Join(tempRoot, artifact.Name)
	if err := os.Mkdir(skillDir, snapshotDirectoryMode); err != nil {
		return storeIO("create skill registry probe directory")
	}
	if err := os.Chmod(skillDir, snapshotDirectoryMode); err != nil {
		return storeIO("set skill registry probe directory mode")
	}
	skillPath := filepath.Join(skillDir, snapshotSkillFileName)
	file, err := os.OpenFile(skillPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, snapshotFileMode)
	if err != nil {
		return storeIO("create skill registry probe file")
	}
	if err := file.Chmod(snapshotFileMode); err != nil {
		_ = file.Close()
		return storeIO("set skill registry probe file mode")
	}
	written, writeErr := file.Write([]byte(artifact.Content))
	closeErr := file.Close()
	if writeErr != nil || written != len(artifact.Content) {
		return storeIO("write skill registry probe file")
	}
	if closeErr != nil {
		return storeIO("close skill registry probe file")
	}

	registry, err := skills.NewSkillRegistryMulti([]string{tempRoot})
	if err != nil {
		return invalidCandidate("skill registry load")
	}
	names := registry.Names()
	if registry.Count() != 1 || len(names) != 1 || names[0] != artifact.Name {
		return invalidCandidate("skill registry contents")
	}
	manifests := registry.Manifests()
	if len(manifests) != 1 || !reflect.DeepEqual(manifests[0], expectedManifest) {
		return invalidCandidate("skill registry manifest")
	}
	fullText, err := registry.LoadFullText(artifact.Name)
	if err != nil {
		return invalidCandidate("skill registry contents")
	}
	var loaded registrySkillXML
	if err := xml.Unmarshal([]byte(fullText), &loaded); err != nil {
		return invalidCandidate("skill registry contents")
	}
	if loaded.Name != artifact.Name ||
		filepath.Clean(loaded.BaseDir) != filepath.Clean(skillDir) ||
		loaded.Body != expectedBody {
		return invalidCandidate("skill registry contents")
	}
	return nil
}

func openOrCreateSnapshotDirectory(parent *storeDir, name string) (*storeDir, bool, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return nil, false, storeInvalidArgument("snapshot directory name")
	}

	_, statErr := parent.root.Lstat(name)
	created := false
	switch {
	case errors.Is(statErr, os.ErrNotExist):
		if err := parent.root.Mkdir(name, snapshotDirectoryMode); err == nil {
			created = true
			if err := parent.root.Chmod(name, snapshotDirectoryMode); err != nil {
				_ = parent.root.Remove(name)
				return nil, false, storeIO("set snapshot directory mode")
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, false, storeIO("create snapshot directory")
		}
	case statErr != nil:
		return nil, false, storeIO("stat snapshot directory")
	}

	dir, err := openChildStoreDir(parent, name, false)
	if err != nil {
		if created {
			_ = parent.root.Remove(name)
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, storeCorrupt("snapshot directory missing")
		}
		return nil, false, err
	}
	if err := validateSnapshotDirectoryMode(dir, "snapshot directory"); err != nil {
		_ = dir.close()
		if created {
			_ = parent.root.Remove(name)
		}
		return nil, false, err
	}
	return dir, created, nil
}

func openSnapshotProjectRoot(store *FileVersionStore, projectHash string) (*storeDir, error) {
	if _, err := store.projectDir(projectHash); err != nil {
		return nil, err
	}
	dataRoot, err := store.openDataRoot(true)
	if err != nil {
		return nil, err
	}
	controlled, err := openValidatedSnapshotAncestor(
		dataRoot,
		storeControlledDirectoryName,
		"controlled evolution directory",
	)
	_ = dataRoot.close()
	if err != nil {
		return nil, err
	}
	projects, err := openValidatedSnapshotAncestor(
		controlled,
		storeProjectsDirectoryName,
		"projects directory",
	)
	_ = controlled.close()
	if err != nil {
		return nil, err
	}
	project, err := openValidatedSnapshotAncestor(projects, projectHash, "project directory")
	_ = projects.close()
	if err != nil {
		return nil, err
	}
	return project, nil
}

func openValidatedSnapshotAncestor(parent *storeDir, name, label string) (*storeDir, error) {
	dir, err := openChildStoreDir(parent, name, true)
	if err != nil {
		return nil, err
	}
	if err := validateSnapshotDirectoryMode(dir, label); err != nil {
		_ = dir.close()
		return nil, err
	}
	return dir, nil
}

func validateExistingSnapshot(
	store *FileVersionStore,
	snapshots *storeDir,
	versionDir *storeDir,
	skillArtifacts []Artifact,
) error {
	if err := validateSnapshotDirectoryMode(snapshots, "snapshot root"); err != nil {
		return err
	}
	if err := validateSnapshotDirectoryMode(versionDir, "snapshot version"); err != nil {
		return err
	}
	versionNames, err := listStoreDirectoryNames(versionDir)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(versionNames, []string{snapshotSkillsDirectoryName}) {
		return storeCorrupt("snapshot layout")
	}

	skillsDir, err := openChildStoreDir(versionDir, snapshotSkillsDirectoryName, false)
	if errors.Is(err, os.ErrNotExist) {
		return storeCorrupt("snapshot skills directory missing")
	}
	if err != nil {
		return err
	}
	defer skillsDir.close()
	if err := validateSnapshotDirectoryMode(skillsDir, "snapshot skills directory"); err != nil {
		return err
	}

	expectedNames := make([]string, 0, len(skillArtifacts))
	for _, artifact := range skillArtifacts {
		expectedNames = append(expectedNames, artifact.Name)
	}
	skillNames, err := listStoreDirectoryNames(skillsDir)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(skillNames, expectedNames) {
		return storeCorrupt("snapshot skill layout")
	}

	for _, artifact := range skillArtifacts {
		skillDir, err := openChildStoreDir(skillsDir, artifact.Name, false)
		if errors.Is(err, os.ErrNotExist) {
			return storeCorrupt("snapshot skill directory missing")
		}
		if err != nil {
			return err
		}
		if err := validateSnapshotDirectoryMode(skillDir, "snapshot skill directory"); err != nil {
			_ = skillDir.close()
			return err
		}
		validateErr := validateExistingSnapshotSkill(store, skillDir, artifact)
		closeErr := skillDir.close()
		if validateErr != nil {
			return validateErr
		}
		if closeErr != nil {
			return storeIO("close snapshot skill directory")
		}
	}
	return nil
}

func validateExistingSnapshotSkill(
	store *FileVersionStore,
	skillDir *storeDir,
	artifact Artifact,
) error {
	names, err := listStoreDirectoryNames(skillDir)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(names, []string{snapshotSkillFileName}) {
		return storeCorrupt("snapshot skill file layout")
	}
	info, err := skillDir.root.Lstat(snapshotSkillFileName)
	if errors.Is(err, os.ErrNotExist) {
		return storeCorrupt("snapshot skill file missing")
	}
	if err != nil {
		return storeIO("stat snapshot skill file")
	}
	if !isSafeStoreFile(info) {
		return storeCorrupt("snapshot skill path is not a regular file")
	}
	if err := validateSnapshotFileMode(info, "snapshot skill file"); err != nil {
		return err
	}
	if info.Size() != int64(artifact.Size) {
		return storeCorrupt("snapshot skill file size")
	}
	data, err := store.readLimitedFileAt(skillDir, snapshotSkillFileName, artifact.Size)
	if err != nil {
		return err
	}
	if len(data) != artifact.Size ||
		!bytes.Equal(data, []byte(artifact.Content)) ||
		sha256Hex(data) != artifact.SHA256 {
		return storeCorrupt("snapshot skill file content")
	}
	return nil
}

func writeSnapshotFileAt(dir *storeDir, name string, data []byte) error {
	file, tempName, err := newStoreTempFile(dir)
	if err != nil {
		return err
	}
	fileOpen := true
	tempExists := true
	defer func() {
		if fileOpen {
			_ = file.Close()
		}
		if tempExists {
			_ = dir.root.Remove(tempName)
		}
	}()

	if err := file.Chmod(snapshotFileMode); err != nil {
		return storeIO("set snapshot temporary file mode")
	}
	written, err := file.Write(data)
	if err != nil {
		return storeIO("write snapshot temporary file")
	}
	if written != len(data) {
		return storeIO("short snapshot temporary file write")
	}
	if err := file.Sync(); err != nil {
		return storeIO("sync snapshot temporary file")
	}
	info, err := file.Stat()
	if err != nil {
		return storeIO("stat snapshot temporary file")
	}
	if err := file.Close(); err != nil {
		fileOpen = false
		return storeIO("close snapshot temporary file")
	}
	fileOpen = false
	if !isSafeStoreFile(info) {
		return storeCorrupt("snapshot temporary file type")
	}

	current, err := dir.root.Lstat(tempName)
	if err != nil || !isSafeStoreFile(current) || !os.SameFile(info, current) {
		return storeCorrupt("snapshot temporary file replaced")
	}
	if err := dir.root.Link(tempName, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return storeCorrupt("snapshot file conflict")
		}
		return storeIO("install snapshot skill file")
	}
	if err := dir.root.Remove(tempName); err != nil {
		_ = dir.root.Remove(name)
		return storeIO("remove snapshot temporary file")
	}
	tempExists = false
	return nil
}

func validateSnapshotDirectoryMode(dir *storeDir, label string) error {
	info, err := dir.root.Stat(".")
	if err != nil {
		return storeIO("stat " + label)
	}
	if !isSafeStoreDirectory(info) {
		return storeCorrupt(label + " type")
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if info.Mode().Perm() != snapshotDirectoryMode {
		return storeCorrupt(label + " mode")
	}
	return nil
}

func validateSnapshotFileMode(info os.FileInfo, label string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	if info == nil || info.Mode().Perm() != snapshotFileMode {
		return storeCorrupt(label + " mode")
	}
	return nil
}
