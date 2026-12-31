//go:build !windows

package evolution

import (
	"errors"
	"os"
	"syscall"
)

func syncDirectoryFile(file *os.File) error {
	return file.Sync()
}

func acquirePlatformProjectLock(project *storeDir) (*os.File, error) {
	// The directory inode is the ownership authority, so deleting and
	// recreating .lock cannot let another store acquire the project lock.
	directory, err := project.root.Open(".")
	if err != nil {
		return nil, storeIO("open project directory for lock")
	}
	if err := syscall.Flock(int(directory.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		operationErr := storeIO("lock project directory")
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			operationErr = storeBusy("project directory locked")
		}
		return nil, mergeStoreCleanupError(
			operationErr,
			directory.Close(),
			"close project directory",
		)
	}
	return directory, nil
}

func securePlatformLockFile(file *os.File, afterLockHeld func() error) (*os.File, error) {
	if afterLockHeld != nil {
		if err := afterLockHeld(); err != nil {
			return nil, mergeStoreCleanupError(
				storeIO("run after platform lock held hook"),
				file.Close(),
				"close lock file",
			)
		}
	}
	return file, nil
}

func releasePlatformProjectLock(authority, lockFile *os.File) error {
	var firstErr error
	if lockFile != nil {
		if err := lockFile.Close(); err != nil {
			firstErr = err
		}
	}
	if authority != nil {
		if err := syscall.Flock(int(authority.Fd()), syscall.LOCK_UN); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := authority.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func isPlatformLockViolation(error) bool {
	return false
}
