//go:build windows

package evolution

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	// These are the FILE_GENERIC_READ/WRITE masks requested by os.Root's
	// O_RDWR open, so ReOpenFile can reduce sharing rights after reopening.
	windowsFileGenericRead                       = 0x00120089
	windowsFileGenericWrite                      = 0x00120116
	windowsLockFileFailImmediately               = 0x00000001
	windowsLockFileExclusive                     = 0x00000002
	windowsErrorLockViolation      syscall.Errno = 33
)

var (
	windowsKernel32  = syscall.NewLazyDLL("kernel32.dll")
	procReOpenFile   = windowsKernel32.NewProc("ReOpenFile")
	procLockFileEx   = windowsKernel32.NewProc("LockFileEx")
	procUnlockFileEx = windowsKernel32.NewProc("UnlockFileEx")
)

// os.Root predicates use Windows no-reparse opens, and Root.Rename uses
// FILE_RENAME_REPLACE_IF_EXISTS | FILE_RENAME_POSIX_SEMANTICS (falling back to
// ReplaceIfExists), so an existing active.json is replaced atomically. The
// temporary file is flushed before that rename. FlushFileBuffers on the
// anchored directory handle is a best-effort directory durability barrier.
func syncDirectoryFile(file *os.File) (err error) {
	heldInfo, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat anchored directory: %w", err)
	}
	path, err := syscall.UTF16PtrFromString(file.Name())
	if err != nil {
		return fmt.Errorf("encode anchored directory path: %w", err)
	}
	handle, err := syscall.CreateFile(
		path,
		syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return fmt.Errorf("reopen anchored directory for flush: %w", err)
	}
	reopened := os.NewFile(uintptr(handle), file.Name())
	if reopened == nil {
		operationErr := fmt.Errorf("reopen anchored directory: invalid handle")
		if closeErr := syscall.CloseHandle(handle); closeErr != nil {
			return errors.Join(operationErr, closeErr)
		}
		return operationErr
	}
	defer func() {
		if closeErr := reopened.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close reopened directory: %w", closeErr)
		}
	}()
	reopenedInfo, err := reopened.Stat()
	if err != nil {
		return fmt.Errorf("stat reopened directory: %w", err)
	}
	if !isSafeStoreDirectory(heldInfo) || !isSafeStoreDirectory(reopenedInfo) ||
		!os.SameFile(heldInfo, reopenedInfo) {
		return fmt.Errorf("reopened directory identity changed")
	}
	if err = syscall.FlushFileBuffers(handle); err != nil {
		return fmt.Errorf("flush anchored directory: %w", err)
	}
	return nil
}

func acquirePlatformProjectLock(*storeDir) (*os.File, error) {
	// Windows cannot take a byte-range lock on a directory handle. The lock
	// marker file is reopened below without FILE_SHARE_DELETE, so its held
	// handle is the project-scoped authority and prevents path replacement for
	// the full mutation.
	return nil, nil //nolint:nilnil // Windows uses the secured lock file itself as authority.
}

func securePlatformLockFile(file *os.File, afterLockHeld func() error) (*os.File, error) {
	if file == nil {
		return nil, storeIO("lock file missing")
	}
	name := file.Name()
	handle, err := reopenWithoutDeleteSharing(file)
	if err != nil {
		return nil, mergeStoreCleanupError(
			storeIO("reopen lock without delete sharing"),
			file.Close(),
			"close original lock file",
		)
	}
	if closeErr := file.Close(); closeErr != nil {
		return nil, mergeStoreCleanupError(
			storeIO("close original lock handle"),
			syscall.CloseHandle(handle),
			"close reopened lock handle",
		)
	}
	secured := os.NewFile(uintptr(handle), name)
	if secured == nil {
		return nil, mergeStoreCleanupError(
			storeIO("secure lock handle"),
			syscall.CloseHandle(handle),
			"close invalid lock handle",
		)
	}
	if lockErr := lockFileExclusive(secured); lockErr != nil {
		operationErr := storeIO("lock store file")
		if isPlatformLockViolation(lockErr) {
			operationErr = storeBusy("lock held")
		}
		return nil, mergeStoreCleanupError(
			operationErr,
			secured.Close(),
			"close secured lock file",
		)
	}
	if afterLockHeld != nil {
		if hookErr := afterLockHeld(); hookErr != nil {
			operationErr := storeIO("run after platform lock held hook")
			operationErr = mergeStoreCleanupError(
				operationErr,
				unlockFileExclusive(secured),
				"unlock secured lock file",
			)
			return nil, mergeStoreCleanupError(
				operationErr,
				secured.Close(),
				"close secured lock file",
			)
		}
	}
	return secured, nil
}

func releasePlatformProjectLock(_ *os.File, lockFile *os.File) error {
	if lockFile == nil {
		return nil
	}
	unlockErr := unlockFileExclusive(lockFile)
	closeErr := lockFile.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

func reopenWithoutDeleteSharing(file *os.File) (syscall.Handle, error) {
	r1, _, callErr := procReOpenFile.Call(
		file.Fd(),
		windowsFileGenericRead|windowsFileGenericWrite,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		0,
	)
	if r1 != 0 && r1 != ^uintptr(0) {
		return syscall.Handle(r1), nil
	}
	if callErr != nil && !errors.Is(callErr, syscall.Errno(0)) {
		return syscall.InvalidHandle, callErr
	}
	return syscall.InvalidHandle, syscall.EINVAL
}

func lockFileExclusive(file *os.File) error {
	var overlapped syscall.Overlapped
	r1, _, callErr := procLockFileEx.Call(
		file.Fd(),
		windowsLockFileFailImmediately|windowsLockFileExclusive,
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	if r1 != 0 {
		return nil
	}
	if callErr != nil && !errors.Is(callErr, syscall.Errno(0)) {
		return callErr
	}
	return syscall.EINVAL
}

func unlockFileExclusive(file *os.File) error {
	var overlapped syscall.Overlapped
	r1, _, callErr := procUnlockFileEx.Call(
		file.Fd(),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	if r1 != 0 {
		return nil
	}
	if callErr != nil && !errors.Is(callErr, syscall.Errno(0)) {
		return callErr
	}
	return syscall.EINVAL
}

func isPlatformLockViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, windowsErrorLockViolation) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == windowsErrorLockViolation
	}
	var pathErr *os.PathError
	return errors.As(err, &pathErr) &&
		errors.Is(pathErr.Err, windowsErrorLockViolation)
}
