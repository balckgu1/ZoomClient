package evolution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
)

type storeHealthMarkerFault struct {
	name           string
	lockCompatible bool
	inject         func(*FileVersionStore, error)
}

func storeHealthMarkerFaults() []storeHealthMarkerFault {
	return []storeHealthMarkerFault{
		{
			name: "lstat",
			inject: func(store *FileVersionStore, err error) {
				store.hooks.healthLockMarkerLstat = func() (os.FileInfo, error) {
					return nil, err
				}
			},
		},
		{
			name:           "open",
			lockCompatible: true,
			inject: func(store *FileVersionStore, err error) {
				store.hooks.healthLockMarkerOpenFile = func() (*os.File, error) {
					return nil, err
				}
			},
		},
		{
			name:           "opened stat",
			lockCompatible: true,
			inject: func(store *FileVersionStore, err error) {
				store.hooks.healthLockMarkerStat = func(*os.File) (os.FileInfo, error) {
					return nil, err
				}
			},
		},
		{
			name:           "readat",
			lockCompatible: true,
			inject: func(store *FileVersionStore, err error) {
				store.hooks.healthLockMarkerReadAt = func(
					*os.File,
					[]byte,
					int64,
				) (int, error) {
					return 0, err
				}
			},
		},
	}
}

func storeHealthTestPrepare(t *testing.T, scanCase string) *FileVersionStore {
	t.Helper()
	return storeHealthTestPrepareForProject(
		t,
		scanCase,
		storeTestProjectHash,
	)
}

func storeHealthTestPrepareForProject(
	t *testing.T,
	scanCase, projectHash string,
) *FileVersionStore {
	t.Helper()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	projectDir := storeTestProjectDir(root, projectHash)
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatalf("create project directory: %v", err)
	}

	switch scanCase {
	case "corrupt scan":
		candidatesDir := filepath.Join(projectDir, storeCandidatesDirectoryName)
		if err := os.MkdirAll(candidatesDir, 0o700); err != nil {
			t.Fatalf("create candidates directory: %v", err)
		}
		candidateID := candidateIDPrefix + storeTestSHA256("health-corrupt-scan")
		storeTestWriteFile(
			t,
			filepath.Join(candidatesDir, candidateID+".json"),
			[]byte("{not-json"),
		)
	case "scan I/O":
		graph := storeTestMakeGraph(
			t,
			storeTestSharedDependencyOptions(
				projectHash,
				"base",
				"health-scan-io",
				storeTestBaseTime,
			),
		)
		if err := store.SaveCandidate(
			context.Background(),
			projectHash,
			graph.candidate,
		); err != nil {
			t.Fatalf("SaveCandidate: %v", err)
		}
		candidatePath := filepath.Join(
			projectDir,
			storeCandidatesDirectoryName,
			graph.candidate.ID+".json",
		)
		store.hooks.beforeRead = func(path string) error {
			if path == candidatePath {
				return errors.New("injected scan read failure")
			}
			return nil
		}
	case "artifact scan I/O":
		artifactContent := []byte("unreachable artifact scan content")
		artifactSHA := storeTestSHA256(string(artifactContent))
		artifactsDir := filepath.Join(projectDir, storeArtifactsDirectoryName)
		if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
			t.Fatalf("create artifacts directory: %v", err)
		}
		artifactPath := filepath.Join(artifactsDir, artifactSHA+".data")
		storeTestWriteFile(t, artifactPath, artifactContent)
		store.hooks.beforeRead = func(path string) error {
			if path == artifactPath {
				return errors.New("injected artifact scan read failure")
			}
			return nil
		}
	}

	storeTestWriteFile(
		t,
		filepath.Join(projectDir, storeLockFileName),
		[]byte("busy"),
	)
	return store
}

func storeHealthTestAssert(
	t *testing.T,
	store *FileVersionStore,
	wantLockBusy, wantCorrupt bool,
	wantErrIs []error,
	wantMarkerError bool,
	wantPublicLockBusy, wantPublicCorrupt bool,
) error {
	t.Helper()
	var probe statusHealthProbe = store
	lockBusy, corrupt, err := probe.health(context.Background(), storeTestProjectHash)
	if lockBusy != wantLockBusy || corrupt != wantCorrupt {
		t.Fatalf(
			"private health flags = (lockBusy=%v, corrupt=%v), want (%v, %v); err=%v",
			lockBusy,
			corrupt,
			wantLockBusy,
			wantCorrupt,
			err,
		)
	}
	if len(wantErrIs) == 0 {
		if err != nil {
			t.Fatalf("private health error = %v, want nil", err)
		}
	} else {
		if err == nil {
			t.Fatalf("private health error = nil, want %v", wantErrIs)
		}
		for _, target := range wantErrIs {
			if !errors.Is(err, target) {
				t.Fatalf("private health error = %v, want errors.Is(%v)", err, target)
			}
		}
	}
	var markerErr *storeHealthLockMarkerError
	if got := errors.As(err, &markerErr); got != wantMarkerError {
		t.Fatalf(
			"private health marker compatibility error = %v, want %v (err=%v)",
			got,
			wantMarkerError,
			err,
		)
	}

	publicLockBusy, publicCorrupt := store.Health(context.Background(), storeTestProjectHash)
	if publicLockBusy != wantPublicLockBusy || publicCorrupt != wantPublicCorrupt {
		t.Fatalf(
			"public Health = (lockBusy=%v, corrupt=%v), want (%v, %v)",
			publicLockBusy,
			publicCorrupt,
			wantPublicLockBusy,
			wantPublicCorrupt,
		)
	}
	return err
}

func TestVersionStore_HealthMarkerIOFaultsPreserveFindings(t *testing.T) {
	scanCases := []struct {
		name             string
		wantScanCorrupt  bool
		wantCorruptError bool
		wantScanFailure  bool
	}{
		{name: "clean"},
		{
			name:             "corrupt scan",
			wantScanCorrupt:  true,
			wantCorruptError: true,
			wantScanFailure:  true,
		},
		{
			name:            "scan I/O",
			wantScanFailure: true,
		},
	}

	for _, fault := range storeHealthMarkerFaults() {
		for _, scanCase := range scanCases {
			t.Run(fault.name+"/"+scanCase.name, func(t *testing.T) {
				store := storeHealthTestPrepare(t, scanCase.name)
				injected := errors.New("injected marker failure: " + fault.name)
				fault.inject(store, injected)

				wantErrIs := []error{ErrIO, injected}
				if scanCase.wantCorruptError {
					wantErrIs = append(wantErrIs, ErrCorruptStore)
				}
				wantLockBusy := fault.lockCompatible
				wantPublicCorrupt := scanCase.wantScanCorrupt ||
					scanCase.wantScanFailure ||
					!fault.lockCompatible
				err := storeHealthTestAssert(
					t,
					store,
					wantLockBusy,
					scanCase.wantScanCorrupt,
					wantErrIs,
					fault.lockCompatible,
					fault.lockCompatible,
					wantPublicCorrupt,
				)
				var scanErr *storeHealthScanError
				if got := errors.As(err, &scanErr); got != scanCase.wantScanFailure {
					t.Fatalf(
						"private health scan error provenance = %v, want %v (err=%v)",
						got,
						scanCase.wantScanFailure,
						err,
					)
				}
			})
		}
	}
}

func TestVersionStore_HealthUnsafeLockMarkerContinuesScanning(t *testing.T) {
	ctx := context.Background()
	fixture := newServiceFixture(t)
	store := storeHealthTestPrepareForProject(
		t,
		"artifact scan I/O",
		fixture.projectHash,
	)
	projectDir, err := store.projectDir(fixture.projectHash)
	if err != nil {
		t.Fatalf("projectDir: %v", err)
	}
	lockPath := filepath.Join(projectDir, storeLockFileName)
	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("remove regular lock marker: %v", err)
	}
	if err := os.Mkdir(lockPath, 0o700); err != nil {
		t.Fatalf("create unsafe lock marker directory: %v", err)
	}

	var probe statusHealthProbe = store
	lockBusy, corrupt, healthErr := probe.health(ctx, fixture.projectHash)
	if !lockBusy || !corrupt || !errors.Is(healthErr, ErrIO) {
		t.Fatalf(
			"private health = (lockBusy=%v, corrupt=%v, err=%v), want (true, true, ErrIO)",
			lockBusy,
			corrupt,
			healthErr,
		)
	}

	deps := fixture.dependencies(nil)
	deps.Store = store
	service := newStatusTestService(t, ModeEvaluate, deps)
	got, statusErr := service.Status(ctx)
	want := StatusReport{
		Effective: EffectiveMode{
			Mode:       ModeEvaluate,
			ReasonCode: "ok",
		},
		ReasonCodes: []string{},
		LockBusy:    true,
		Corrupt:     true,
	}
	requireStatusReportEqual(t, got, want)
	requireErrorIs(t, statusErr, ErrIO)
	if statusErr == nil ||
		statusErr.Error() != ErrIO.Error()+": status health" {
		t.Fatalf(
			"Status error = %v, want sanitized ErrIO",
			statusErr,
		)
	}
	if errors.Is(statusErr, ErrCorruptStore) || errors.Is(statusErr, ErrStoreBusy) {
		t.Fatalf("Status error = %v, want only ErrIO classification", statusErr)
	}

	publicLockBusy, publicCorrupt := store.Health(ctx, fixture.projectHash)
	if !publicLockBusy || !publicCorrupt {
		t.Fatalf(
			"public Health = (lockBusy=%v, corrupt=%v), want (true, true)",
			publicLockBusy,
			publicCorrupt,
		)
	}
}

func TestVersionStore_HealthMarkerContextErrorsStayFalse(t *testing.T) {
	for _, fault := range storeHealthMarkerFaults() {
		t.Run(fault.name, func(t *testing.T) {
			store := storeHealthTestPrepare(t, "clean")
			fault.inject(store, context.Canceled)

			var probe statusHealthProbe = store
			lockBusy, corrupt, err := probe.health(
				context.Background(),
				storeTestProjectHash,
			)
			if lockBusy || corrupt {
				t.Fatalf(
					"private health flags = (lockBusy=%v, corrupt=%v), want (false, false)",
					lockBusy,
					corrupt,
				)
			}
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrIO) {
				t.Fatalf("private health error = %v, want context.Canceled only", err)
			}
			publicLockBusy, publicCorrupt := store.Health(
				context.Background(),
				storeTestProjectHash,
			)
			if publicLockBusy || publicCorrupt {
				t.Fatalf(
					"public Health = (lockBusy=%v, corrupt=%v), want (false, false)",
					publicLockBusy,
					publicCorrupt,
				)
			}
		})
	}
}

func TestVersionStore_PlatformLockViolationClassification(t *testing.T) {
	const lockViolation syscall.Errno = 33
	pathErr := &os.PathError{
		Op:   "read",
		Path: "lock",
		Err:  lockViolation,
	}
	testCases := []error{
		lockViolation,
		pathErr,
		fmt.Errorf("wrapped path error: %w", pathErr),
		errors.Join(errors.New("other failure"), fmt.Errorf("wrapped: %w", pathErr)),
	}
	want := runtime.GOOS == "windows"
	for _, testErr := range testCases {
		if got := isPlatformLockViolation(testErr); got != want {
			t.Fatalf(
				"isPlatformLockViolation(%T) = %v, want %v",
				testErr,
				got,
				want,
			)
		}
	}
	if isPlatformLockViolation(errors.New("unrelated failure")) {
		t.Fatal("unrelated error classified as platform lock violation")
	}
}

func TestVersionStore_WindowsHeldLockFileExHealthIsLockBusy(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific real LockFileEx health probe")
	}

	ctx := context.Background()
	root := t.TempDir()
	store := NewFileVersionStore(root)
	projectDir := storeTestProjectDir(root, storeTestProjectHash)
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatalf("create project directory: %v", err)
	}
	storeTestWriteFile(
		t,
		filepath.Join(projectDir, storeLockFileName),
		[]byte(storeLockReleasedMarker),
	)

	lockHeld := make(chan struct{})
	releaseLock := make(chan struct{})
	var releaseOnce sync.Once
	// acquireProjectLock invokes securePlatformLockFile, which acquires the
	// production byte-zero LockFileEx lock before this hook parks the holder.
	store.hooks.afterPlatformLockHeld = func() error {
		close(lockHeld)
		<-releaseLock
		return nil
	}

	lockResult := make(chan error, 1)
	go func() {
		lock, err := store.acquireProjectLock(storeTestProjectHash)
		if err != nil {
			lockResult <- err
			return
		}
		lockResult <- store.releaseProjectLock(lock)
	}()

	resultReceived := false
	defer func() {
		releaseOnce.Do(func() {
			close(releaseLock)
		})
		if resultReceived {
			return
		}
		select {
		case err := <-lockResult:
			if err != nil && !t.Failed() {
				t.Errorf("release held LockFileEx: %v", err)
			}
		case <-time.After(10 * time.Second):
			if !t.Failed() {
				t.Error("timed out waiting to release held LockFileEx")
			}
		}
	}()

	select {
	case <-lockHeld:
	case err := <-lockResult:
		resultReceived = true
		t.Fatalf("acquireProjectLock returned before LockFileEx hook: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for production LockFileEx acquisition")
	}

	var probe statusHealthProbe = store
	lockBusy, corrupt, err := probe.health(ctx, storeTestProjectHash)
	if err != nil || !lockBusy || corrupt {
		t.Fatalf(
			"private health while LockFileEx held = (lockBusy=%v, corrupt=%v, err=%v), want (true, false, nil)",
			lockBusy,
			corrupt,
			err,
		)
	}
	publicLockBusy, publicCorrupt := store.Health(ctx, storeTestProjectHash)
	if !publicLockBusy || publicCorrupt {
		t.Fatalf(
			"public Health while LockFileEx held = (lockBusy=%v, corrupt=%v), want (true, false)",
			publicLockBusy,
			publicCorrupt,
		)
	}
}
