package evolution

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const killSwitchTestFlagName = "DISABLE_EVOLUTION"

type killSwitchTestDelegate struct {
	active bool
	err    error
}

func (d killSwitchTestDelegate) Active() (bool, error) {
	return d.active, d.err
}

func TestFileKillSwitch_MissingRootIsInactiveAndNotCreated(t *testing.T) {
	base := t.TempDir()
	missingParent := filepath.Join(base, "missing-parent")
	root := filepath.Join(missingParent, "data-root")
	flag := filepath.Join(root, killSwitchTestFlagName)

	active, err := NewFileKillSwitch(root).Active()
	if err != nil {
		t.Fatalf("Active() error = %v, want nil", err)
	}
	if active {
		t.Fatal("Active() = true for missing root, want false")
	}
	for _, path := range []string{missingParent, root, flag} {
		if _, statErr := os.Lstat(path); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("missing root check created %q: %v", path, statErr)
		}
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("ReadDir(base): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("missing root check created entries: %v", entries)
	}
}

func TestFileKillSwitch_MissingFlagIsInactiveAndNotCreated(t *testing.T) {
	base := t.TempDir()
	root := killSwitchTestMkdir(t, filepath.Join(base, "data-root"))
	flag := filepath.Join(root, killSwitchTestFlagName)

	active, err := NewFileKillSwitch(root).Active()
	if err != nil {
		t.Fatalf("Active() error = %v, want nil", err)
	}
	if active {
		t.Fatal("Active() = true without flag, want false")
	}
	if _, statErr := os.Lstat(flag); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("missing flag check created %q: %v", flag, statErr)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir(root): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("missing flag check created entries: %v", entries)
	}
}

func TestFileKillSwitch_AnyFlagEntryIsActive(t *testing.T) {
	t.Run("regular file", func(t *testing.T) {
		root := killSwitchTestMkdir(t, filepath.Join(t.TempDir(), "data-root"))
		killSwitchTestWriteFile(t, filepath.Join(root, killSwitchTestFlagName))

		killSwitchTestRequireActive(t, root)
	})

	t.Run("directory", func(t *testing.T) {
		root := killSwitchTestMkdir(t, filepath.Join(t.TempDir(), "data-root"))
		killSwitchTestMkdir(t, filepath.Join(root, killSwitchTestFlagName))

		killSwitchTestRequireActive(t, root)
	})

	t.Run("symlink", func(t *testing.T) {
		base := t.TempDir()
		root := killSwitchTestMkdir(t, filepath.Join(base, "data-root"))
		target := filepath.Join(base, "flag-target")
		killSwitchTestWriteFile(t, target)
		killSwitchTestSymlink(t, target, filepath.Join(root, killSwitchTestFlagName))

		killSwitchTestRequireActive(t, root)
	})

	t.Run("broken symlink", func(t *testing.T) {
		base := t.TempDir()
		root := killSwitchTestMkdir(t, filepath.Join(base, "data-root"))
		missingTarget := filepath.Join(base, "missing-target")
		killSwitchTestSymlink(
			t,
			missingTarget,
			filepath.Join(root, killSwitchTestFlagName),
		)

		killSwitchTestRequireActive(t, root)
		if _, err := os.Lstat(missingTarget); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("broken flag target was created: %v", err)
		}
	})

	t.Run("symlinked data root resolves to shared root", func(t *testing.T) {
		base := t.TempDir()
		realRoot := killSwitchTestMkdir(t, filepath.Join(base, "real-data-root"))
		linkRoot := filepath.Join(base, "data-root-link")
		killSwitchTestSymlink(t, realRoot, linkRoot)
		flag := filepath.Join(realRoot, killSwitchTestFlagName)
		killSwitchTestWriteFile(t, flag)

		killSwitchTestRequireActive(t, linkRoot)

		if err := os.Remove(flag); err != nil {
			t.Fatalf("Remove(flag): %v", err)
		}
		active, err := NewFileKillSwitch(linkRoot).Active()
		if err != nil {
			t.Fatalf("Active() after flag removal error = %v, want nil", err)
		}
		if active {
			t.Fatal("Active() = true after resolved flag removal, want false")
		}
	})
}

func TestFileKillSwitch_InvalidRootsFailClosed(t *testing.T) {
	base := t.TempDir()
	fileRoot := filepath.Join(base, "not-a-directory")
	killSwitchTestWriteFile(t, fileRoot)

	cases := []struct {
		name string
		root string
	}{
		{name: "empty", root: ""},
		{name: "NUL", root: "bad\x00root"},
		{name: "invalid UTF-8", root: "bad\xffroot"},
		{name: "regular file", root: fileRoot},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			active, err := NewFileKillSwitch(tc.root).Active()
			if !active {
				t.Fatalf("Active() = false for invalid root %q, want true", tc.root)
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Active() error = %v, want ErrInvalidConfig", err)
			}
			killSwitchTestAssertNoLeak(
				t,
				err,
				base,
				tc.root,
				filepath.Join(tc.root, killSwitchTestFlagName),
			)
		})
	}
}

func TestFileKillSwitch_ReadAndResolutionAnomaliesFailClosed(t *testing.T) {
	t.Run("delegate read error", func(t *testing.T) {
		secret := filepath.Join(t.TempDir(), "private-data-root")
		ks := &fileKillSwitch{
			delegate: killSwitchTestDelegate{
				err: errors.New("permission denied reading " + secret),
			},
		}

		active, err := ks.Active()
		if !active {
			t.Fatal("Active() = false after delegate read error, want true")
		}
		if !errors.Is(err, ErrIO) {
			t.Fatalf("Active() error = %v, want ErrIO", err)
		}
		killSwitchTestAssertNoLeak(t, err, secret, "permission denied")
	})

	t.Run("dangling data-root symlink", func(t *testing.T) {
		base := t.TempDir()
		missingTarget := filepath.Join(base, "missing-root-target")
		linkRoot := filepath.Join(base, "data-root-link")
		killSwitchTestSymlink(t, missingTarget, linkRoot)

		active, err := NewFileKillSwitch(linkRoot).Active()
		if !active {
			t.Fatal("Active() = false for dangling data-root symlink, want true")
		}
		if !errors.Is(err, ErrIO) {
			t.Fatalf("Active() error = %v, want ErrIO", err)
		}
		killSwitchTestAssertNoLeak(
			t,
			err,
			base,
			linkRoot,
			missingTarget,
			filepath.Join(linkRoot, killSwitchTestFlagName),
		)
		if _, statErr := os.Lstat(missingTarget); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("dangling root check created target: %v", statErr)
		}
	})

	t.Run("unreadable data root", func(t *testing.T) {
		base := t.TempDir()
		root := killSwitchTestMkdir(t, filepath.Join(base, "unreadable-root"))
		flag := filepath.Join(root, killSwitchTestFlagName)
		if err := os.Chmod(root, 0); err != nil {
			t.Skipf("cannot make data root unreadable: %v", err)
		}
		defer func() {
			if err := os.Chmod(root, 0o700); err != nil {
				t.Errorf("restore data root permissions: %v", err)
			}
		}()

		probeErr := func() error {
			_, err := os.Lstat(flag)
			return err
		}()
		if probeErr == nil || errors.Is(probeErr, fs.ErrNotExist) {
			t.Skip("current OS/user can still access chmod 000 data root")
		}

		active, err := NewFileKillSwitch(root).Active()
		if !active {
			t.Fatal("Active() = false for unreadable data root, want true")
		}
		if !errors.Is(err, ErrIO) {
			t.Fatalf("Active() error = %v, want ErrIO", err)
		}
		killSwitchTestAssertNoLeak(t, err, base, root, flag)
	})

	t.Run("nil switch", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			ks   *fileKillSwitch
		}{
			{name: "nil receiver", ks: nil},
			{name: "nil delegate", ks: &fileKillSwitch{}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				active, err := tc.ks.Active()
				if !active {
					t.Fatal("Active() = false from nil switch, want true")
				}
				if !errors.Is(err, ErrInvalidConfig) {
					t.Fatalf("Active() error = %v, want ErrInvalidConfig", err)
				}
			})
		}
	})
}

func killSwitchTestRequireActive(t *testing.T, root string) {
	t.Helper()
	active, err := NewFileKillSwitch(root).Active()
	if err != nil {
		t.Fatalf("Active() error = %v, want nil", err)
	}
	if !active {
		t.Fatal("Active() = false for present flag entry, want true")
	}
}

func killSwitchTestMkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("Mkdir(%q): %v", path, err)
	}
	return path
}

func killSwitchTestWriteFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("flag"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
}

func killSwitchTestSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if killSwitchTestSymlinkDenied(err) {
			t.Skipf("OS explicitly denies symlink creation: %v", err)
		}
		t.Fatalf("Symlink(%q, %q): %v", target, link, err)
	}
}

func killSwitchTestSymlinkDenied(err error) bool {
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "privilege") ||
		strings.Contains(message, "operation not permitted") ||
		strings.Contains(message, "access is denied")
}

func killSwitchTestAssertNoLeak(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		return
	}
	message := err.Error()
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(message, secret) {
			t.Fatalf("error leaked sensitive value %q: %q", secret, message)
		}
	}
}
