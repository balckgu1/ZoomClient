package evolution

import (
	"errors"
	"fmt"

	"zoomClient/experience"
)

// NewFileKillSwitch returns the fail-closed file-backed kill switch for
// <data-root>/DISABLE_EVOLUTION using the shared L1 path convention. The data
// root is resolved on each Active call, and no directory or file is ever
// created.
func NewFileKillSwitch(dataRoot string) KillSwitch {
	return &fileKillSwitch{
		delegate: experience.NewFileKillSwitch(dataRoot),
	}
}

type fileKillSwitch struct {
	delegate KillSwitch
}

var _ KillSwitch = (*fileKillSwitch)(nil)

// Active reports whether evolution is disabled. It returns (true, nil) only
// when the flag path entry is positively observed by lstat. A missing data
// root or flag is inactive. Invalid configuration and unreadable or
// unresolvable paths are active with fixed errors that never include paths.
func (k *fileKillSwitch) Active() (bool, error) {
	if k == nil || k.delegate == nil {
		return true, fmt.Errorf("%w: kill switch config", ErrInvalidConfig)
	}

	active, err := k.delegate.Active()
	if err != nil {
		if errors.Is(err, experience.ErrInvalidConfig) {
			return true, fmt.Errorf("%w: kill switch config", ErrInvalidConfig)
		}
		return true, fmt.Errorf("%w: kill switch path", ErrIO)
	}
	return active, nil
}
