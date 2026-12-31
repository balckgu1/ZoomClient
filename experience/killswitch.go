package experience

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const killSwitchFlagName = "DISABLE_EVOLUTION"

// fileKillSwitch checks <canonical dataRoot>/DISABLE_EVOLUTION without
// creating any directory or file. Any presence of the flag path (regular file,
// directory, symlink, or broken symlink) or any unreadable/resolution anomaly
// activates the switch. Only a missing flag inside an existing directory (or a
// completely missing data root) is inactive.
type fileKillSwitch struct {
	dataRoot string
}

var _ KillSwitch = (*fileKillSwitch)(nil)

// NewFileKillSwitch returns the production file-backed KillSwitch. It performs
// no filesystem mutation; the canonical data root and flag are resolved when
// Active is called so later symlink or flag changes are observed safely.
func NewFileKillSwitch(dataRoot string) KillSwitch {
	return &fileKillSwitch{dataRoot: dataRoot}
}

// Active reports whether evolution is disabled. Errors wrap ErrInvalidConfig
// (invalid data root configuration) or ErrIO (filesystem resolution/stat
// anomaly) with fixed phrases and never include raw paths. Callers must treat
// both active=true and err!=nil as fail-closed.
func (k *fileKillSwitch) Active() (bool, error) {
	if k == nil {
		return true, fmt.Errorf("%w: kill switch config", ErrInvalidConfig)
	}

	root, err := canonicalizeAllowMissingPath(k.dataRoot)
	if err != nil {
		if errors.Is(err, errPathInvalid) {
			return true, fmt.Errorf("%w: kill switch config", ErrInvalidConfig)
		}
		return true, fmt.Errorf("%w: kill switch path", ErrIO)
	}

	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return true, fmt.Errorf("%w: kill switch path", ErrIO)
	}
	if !info.IsDir() {
		return true, fmt.Errorf("%w: kill switch config", ErrInvalidConfig)
	}

	flagPath := filepath.Join(root, killSwitchFlagName)
	if _, err := os.Lstat(flagPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return true, fmt.Errorf("%w: kill switch path", ErrIO)
	}
	return true, nil
}
