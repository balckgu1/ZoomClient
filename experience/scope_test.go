package experience

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// L1-05 scope and kill-switch test helpers
// ---------------------------------------------------------------------------

func scopeMkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("os.MkdirAll(%q): %v", path, err)
	}
	return path
}

func scopeWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("os.WriteFile(%q): %v", path, err)
	}
}

func scopeCanonical(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	requireNoError(t, err)
	real, err := filepath.EvalSymlinks(abs)
	requireNoError(t, err)
	return filepath.Clean(real)
}

// scopeExpectedCanonicalMissing computes the expected canonical path for a
// not-yet-created path using the nearest existing ancestor.
func scopeExpectedCanonicalMissing(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	requireNoError(t, err)
	cur := filepath.Clean(abs)
	var suffix []string
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			result := filepath.Clean(real)
			for i := len(suffix) - 1; i >= 0; i-- {
				result = filepath.Join(result, suffix[i])
			}
			return result
		}
		suffix = append(suffix, filepath.Base(cur))
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatalf("no existing ancestor for %q", path)
		}
		cur = parent
	}
}

func scopeAssertNoLeak(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		return
	}
	msg := err.Error()
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(msg, secret) {
			t.Fatalf("error leaked sensitive value %q: %q", secret, msg)
		}
	}
}

func scopeSymlinkDenied(err error) bool {
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "privilege") ||
		strings.Contains(msg, "operation not permitted") ||
		strings.Contains(msg, "access is denied")
}

// scopeSymlink creates a symlink or skips the current subtest only when the OS
// explicitly denies symlink creation (for example Windows without symlink
// privilege). Logical failures such as missing parents or existing links fail.
func scopeSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if scopeSymlinkDenied(err) {
			t.Skipf("OS explicitly denies symlink creation: %v", err)
		}
		t.Fatalf("os.Symlink(%q, %q) failed: %v", target, link, err)
	}
}

func scopeSetUserConfigEnv(t *testing.T, base string) {
	t.Helper()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("AppData", base)
	case "darwin":
		t.Setenv("HOME", base)
	default:
		t.Setenv("XDG_CONFIG_HOME", base)
	}
}

// scopeGitEnv isolates local test git commands from real user/system config
// and disables any prompt. These commands only initialize a local repo and
// read/write its local config; they never use the network.
func scopeGitEnv(t *testing.T) []string {
	t.Helper()
	emptyConfig := filepath.Join(t.TempDir(), "empty-gitconfig")
	scopeWriteFile(t, emptyConfig, "")
	out := make([]string, 0, len(os.Environ())+3)
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch strings.ToUpper(key) {
		case "GIT_TERMINAL_PROMPT", "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM":
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+emptyConfig,
	)
	return out
}

func scopeRunGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git executable is unavailable: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = scopeGitEnv(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v: %s", args, err, out)
	}
}

func scopeInitLocalRepo(t *testing.T, origin string) string {
	t.Helper()
	repo := scopeMkdir(t, filepath.Join(t.TempDir(), "repo"))
	scopeRunGit(t, repo, "init", "--quiet")
	if origin != "" {
		scopeSetLocalOrigin(t, repo, origin)
	}
	return repo
}

func scopeSetLocalOrigin(t *testing.T, repo, origin string) {
	t.Helper()
	scopeRunGit(t, repo, "config", "--local", "remote.origin.url", origin)
}

// ---------------------------------------------------------------------------
// L1-05 required tests
// ---------------------------------------------------------------------------

func TestResolveDataDir_RejectsWorkspaceOverlap(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "repo"))

	cases := []struct {
		name         string
		configured   string
		mustNotExist string
	}{
		{name: "equal to workspace", configured: ws},
		{name: "direct child", configured: filepath.Join(ws, "data"), mustNotExist: filepath.Join(ws, "data")},
		{name: "nested missing child", configured: filepath.Join(ws, "a", "b", "data"), mustNotExist: filepath.Join(ws, "a", "b", "data")},
		{name: "cleaned dot child", configured: filepath.Join(ws, "sub", "..")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveDataDir(ws, tc.configured)
			if got != "" {
				t.Fatalf("ResolveDataDir returned path %q with error %v, want empty path", got, err)
			}
			if !errors.Is(err, ErrScopeRejected) {
				t.Fatalf("error = %v, want ErrScopeRejected", err)
			}
			scopeAssertNoLeak(t, err, base, ws, tc.configured)
			if tc.mustNotExist != "" {
				if _, statErr := os.Stat(tc.mustNotExist); !errors.Is(statErr, fs.ErrNotExist) {
					t.Fatalf("rejected data path was created: stat(%q)=%v", tc.mustNotExist, statErr)
				}
			}
		})
	}

	t.Run("symlink data dir resolves into workspace", func(t *testing.T) {
		link := filepath.Join(base, "data-link")
		scopeSymlink(t, ws, link)
		got, err := ResolveDataDir(ws, link)
		if got != "" {
			t.Fatalf("ResolveDataDir returned path %q with error %v", got, err)
		}
		if !errors.Is(err, ErrScopeRejected) {
			t.Fatalf("error = %v, want ErrScopeRejected", err)
		}
		scopeAssertNoLeak(t, err, base, ws, link)
	})

	t.Run("symlink parent resolves into workspace", func(t *testing.T) {
		link := filepath.Join(base, "ws-parent-link")
		scopeSymlink(t, ws, link)
		configured := filepath.Join(link, "data")
		got, err := ResolveDataDir(ws, configured)
		if got != "" {
			t.Fatalf("ResolveDataDir returned path %q with error %v", got, err)
		}
		if !errors.Is(err, ErrScopeRejected) {
			t.Fatalf("error = %v, want ErrScopeRejected", err)
		}
		scopeAssertNoLeak(t, err, base, ws, link, configured)
		if _, statErr := os.Stat(filepath.Join(ws, "data")); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("rejected symlink-child data path was created: %v", statErr)
		}
	})

	t.Run("workspace symlink alias overlap", func(t *testing.T) {
		wsLink := filepath.Join(base, "ws-link")
		scopeSymlink(t, ws, wsLink)
		for _, configured := range []string{filepath.Join(ws, "data"), filepath.Join(wsLink, "data")} {
			got, err := ResolveDataDir(wsLink, configured)
			if got != "" {
				t.Fatalf("ResolveDataDir returned path %q with error %v", got, err)
			}
			if !errors.Is(err, ErrScopeRejected) {
				t.Fatalf("configured %q: error = %v, want ErrScopeRejected", configured, err)
			}
			scopeAssertNoLeak(t, err, base, ws, wsLink, configured)
		}
	})

	t.Run("case-insensitive overlap on windows", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("case-insensitive path comparison applies on Windows")
		}
		configured := strings.ToUpper(filepath.Join(ws, "data"))
		got, err := ResolveDataDir(strings.ToUpper(ws), configured)
		if got != "" {
			t.Fatalf("ResolveDataDir returned path %q with error %v", got, err)
		}
		if !errors.Is(err, ErrScopeRejected) {
			t.Fatalf("error = %v, want ErrScopeRejected", err)
		}
		scopeAssertNoLeak(t, err, base, ws, configured)
	})
}

func TestResolveDataDir_AllowsSiblingDirectory(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "repo"))
	baseReal := scopeCanonical(t, base)

	t.Run("existing sibling", func(t *testing.T) {
		sibling := scopeMkdir(t, filepath.Join(base, "sibling-data"))
		got, err := ResolveDataDir(ws, sibling)
		requireNoError(t, err)
		want := filepath.Join(baseReal, "sibling-data")
		if got != want {
			t.Fatalf("ResolveDataDir = %q, want %q", got, want)
		}
	})

	t.Run("separator-prefix sibling is allowed", func(t *testing.T) {
		sibling := filepath.Join(base, "repo-evolution")
		got, err := ResolveDataDir(ws, sibling)
		requireNoError(t, err)
		want := filepath.Join(baseReal, "repo-evolution")
		if got != want {
			t.Fatalf("ResolveDataDir = %q, want %q", got, want)
		}
		if _, statErr := os.Stat(sibling); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("ResolveDataDir created missing sibling: %v", statErr)
		}
	})

	t.Run("missing nested sibling resolves nearest existing ancestor without creating", func(t *testing.T) {
		configured := filepath.Join(base, "missing", "nested", "root")
		got, err := ResolveDataDir(ws, configured)
		requireNoError(t, err)
		want := scopeExpectedCanonicalMissing(t, configured)
		if got != want {
			t.Fatalf("ResolveDataDir = %q, want %q", got, want)
		}
		if _, statErr := os.Stat(filepath.Join(base, "missing")); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("ResolveDataDir created missing ancestor: %v", statErr)
		}
	})

	t.Run("shared ancestor and dot-dot cleanup allowed", func(t *testing.T) {
		configured := ws + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "sibling-data"
		got, err := ResolveDataDir(ws, configured)
		requireNoError(t, err)
		want := filepath.Join(baseReal, "sibling-data")
		if got != want {
			t.Fatalf("ResolveDataDir = %q, want %q", got, want)
		}
	})

	t.Run("symlink sibling resolves canonical target", func(t *testing.T) {
		realData := scopeMkdir(t, filepath.Join(base, "real-data"))
		link := filepath.Join(base, "data-link")
		scopeSymlink(t, realData, link)

		got, err := ResolveDataDir(ws, link)
		requireNoError(t, err)
		want := scopeCanonical(t, realData)
		if got != want {
			t.Fatalf("ResolveDataDir(symlink) = %q, want canonical %q", got, want)
		}

		nested := filepath.Join(link, "nested", "plain")
		got, err = ResolveDataDir(ws, nested)
		requireNoError(t, err)
		wantNested := filepath.Join(want, "nested", "plain")
		if got != wantNested {
			t.Fatalf("ResolveDataDir(symlink child) = %q, want %q", got, wantNested)
		}
		if _, statErr := os.Stat(filepath.Join(realData, "nested")); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("ResolveDataDir created nested directory under symlink: %v", statErr)
		}
	})

	t.Run("workspace symlink alias with sibling data", func(t *testing.T) {
		wsLink := filepath.Join(base, "ws-link")
		scopeSymlink(t, ws, wsLink)
		sibling := scopeMkdir(t, filepath.Join(base, "other-data"))
		got, err := ResolveDataDir(wsLink, sibling)
		requireNoError(t, err)
		if want := scopeCanonical(t, sibling); got != want {
			t.Fatalf("ResolveDataDir = %q, want %q", got, want)
		}
	})
}

func TestResolveDataDir_DefaultUserConfigDir(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "workspace"))

	t.Run("resolves default location without creating it", func(t *testing.T) {
		configRoot := scopeMkdir(t, filepath.Join(base, "config-root"))
		scopeSetUserConfigEnv(t, configRoot)

		cfgDir, err := os.UserConfigDir()
		requireNoError(t, err)
		expectedConfigured := filepath.Join(cfgDir, "zoomclient", "evolution")
		want := scopeExpectedCanonicalMissing(t, expectedConfigured)

		got, err := ResolveDataDir(ws, "")
		requireNoError(t, err)
		if got != want {
			t.Fatalf("ResolveDataDir(default) = %q, want %q", got, want)
		}
		if _, statErr := os.Stat(filepath.Join(cfgDir, "zoomclient")); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("ResolveDataDir created default config subtree: %v", statErr)
		}
		if _, statErr := os.Stat(expectedConfigured); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("ResolveDataDir created default data dir: %v", statErr)
		}
	})

	t.Run("default location inside workspace is rejected", func(t *testing.T) {
		scopeSetUserConfigEnv(t, ws)
		got, err := ResolveDataDir(ws, "")
		if got != "" {
			t.Fatalf("ResolveDataDir returned path %q with error %v, want empty path", got, err)
		}
		if !errors.Is(err, ErrScopeRejected) {
			t.Fatalf("error = %v, want ErrScopeRejected", err)
		}
		scopeAssertNoLeak(t, err, base, ws)
		if _, statErr := os.Stat(filepath.Join(ws, "zoomclient")); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("rejected default location was created: %v", statErr)
		}
	})
}

func TestResolveDataDir_RejectsInvalidPaths(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "repo"))
	regularFile := filepath.Join(base, "not-a-dir")
	scopeWriteFile(t, regularFile, "file")

	validData := filepath.Join(base, "data")

	t.Run("empty or missing workspace", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			ws   string
		}{
			{name: "empty", ws: ""},
			{name: "missing", ws: filepath.Join(base, "missing-workspace")},
			{name: "regular file", ws: regularFile},
			{name: "NUL", ws: ws + "\x00"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := ResolveDataDir(tc.ws, validData)
				if got != "" {
					t.Fatalf("ResolveDataDir returned path %q with error %v", got, err)
				}
				if !errors.Is(err, ErrScopeRejected) {
					t.Fatalf("error = %v, want ErrScopeRejected", err)
				}
				scopeAssertNoLeak(t, err, base, ws, tc.ws, validData)
				if _, statErr := os.Stat(validData); !errors.Is(statErr, fs.ErrNotExist) {
					t.Fatalf("invalid workspace resolution created data dir: %v", statErr)
				}
			})
		}
	})

	t.Run("invalid configured data path", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			configured string
		}{
			{name: "NUL", configured: validData + "\x00"},
			{name: "invalid UTF-8", configured: validData + "\xff"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := ResolveDataDir(ws, tc.configured)
				if got != "" {
					t.Fatalf("ResolveDataDir returned path %q with error %v", got, err)
				}
				if !errors.Is(err, ErrScopeRejected) {
					t.Fatalf("error = %v, want ErrScopeRejected", err)
				}
				scopeAssertNoLeak(t, err, base, ws, validData, tc.configured)
				if _, statErr := os.Stat(validData); !errors.Is(statErr, fs.ErrNotExist) {
					t.Fatalf("invalid configured path created data dir: %v", statErr)
				}
			})
		}
	})

	t.Run("permission failure fails closed without path leak", func(t *testing.T) {
		parent := scopeMkdir(t, filepath.Join(base, "private"))
		wsPrivate := scopeMkdir(t, filepath.Join(parent, "workspace"))
		if err := os.Chmod(parent, 0); err != nil {
			t.Skipf("cannot make workspace parent unreadable: %v", err)
		}
		defer func() {
			if err := os.Chmod(parent, 0o700); err != nil {
				t.Errorf("restore workspace parent permissions: %v", err)
			}
		}()
		if _, probeErr := os.Stat(wsPrivate); probeErr == nil {
			t.Skip("current OS/user can still access chmod 000 directory")
		} else if errors.Is(probeErr, fs.ErrNotExist) {
			t.Skip("current OS/user can still traverse chmod 000 directory")
		}

		got, err := ResolveDataDir(wsPrivate, validData)
		if got != "" {
			t.Fatalf("ResolveDataDir returned path %q with error %v", got, err)
		}
		if !errors.Is(err, ErrScopeRejected) {
			t.Fatalf("error = %v, want ErrScopeRejected", err)
		}
		scopeAssertNoLeak(t, err, base, parent, wsPrivate, validData)
	})
}

func TestResolveProjectID_IsStableAndStripsCredentials(t *testing.T) {
	t.Run("configured project ID is returned unchanged", func(t *testing.T) {
		ws := t.TempDir()
		const configured = "Opaque/Project-42_ID.keep:Case"
		got, err := ResolveProjectID(ws, configured)
		requireNoError(t, err)
		if got != configured {
			t.Fatalf("ResolveProjectID(configured) = %q, want unchanged %q", got, configured)
		}

		repo := scopeInitLocalRepo(t, "https://fake-user:FAKE_TEST_ONLY@example.invalid/org/repo.git")
		got, err = ResolveProjectID(repo, configured)
		requireNoError(t, err)
		if got != configured {
			t.Fatalf("configured project ID was rewritten with git origin present: %q", got)
		}

		got, err = ResolveProjectID(filepath.Join(t.TempDir(), "missing-workspace"), configured)
		requireNoError(t, err)
		if got != configured {
			t.Fatalf("configured project ID was rewritten for missing workspace: %q", got)
		}
	})

	t.Run("git origin strips credentials and normalizes deterministically", func(t *testing.T) {
		repo := scopeInitLocalRepo(t, "https://fake-user:FAKE_TEST_ONLY@EXAMPLE.INVALID/Org/Repo.git/")
		got1, err := ResolveProjectID(repo, "")
		requireNoError(t, err)
		got2, err := ResolveProjectID(repo, "")
		requireNoError(t, err)
		if got1 != got2 {
			t.Fatalf("ResolveProjectID is unstable: %q vs %q", got1, got2)
		}
		const want = "git:https://example.invalid/Org/Repo"
		if got1 != want {
			t.Fatalf("ResolveProjectID = %q, want %q", got1, want)
		}
		if !strings.HasPrefix(got1, "git:") {
			t.Fatalf("project ID %q lacks git: prefix", got1)
		}
		if len(got1) > 128 {
			t.Fatalf("project ID is %d bytes, want <= 128", len(got1))
		}
		if err := validateProjectID(got1); err != nil {
			t.Fatalf("resolved project ID %q fails validateProjectID: %v", got1, err)
		}
		for _, forbidden := range []string{"fake-user", "FAKE_TEST_ONLY", "@", ".git", "EXAMPLE.INVALID"} {
			if strings.Contains(got1, forbidden) {
				t.Fatalf("resolved project ID %q contains forbidden credential/raw fragment %q", got1, forbidden)
			}
		}
		if !strings.Contains(got1, "example.invalid") {
			t.Fatalf("resolved project ID %q does not contain normalized host", got1)
		}
	})

	t.Run("git origin normalization forms", func(t *testing.T) {
		repo := scopeInitLocalRepo(t, "")
		cases := []struct {
			name   string
			origin string
			want   string
		}{
			{
				name:   "https userinfo and trailing slash",
				origin: "https://user:pass@Example.Invalid/org/repo.git/",
				want:   "git:https://example.invalid/org/repo",
			},
			{
				name:   "http token",
				origin: "http://token@Example.Invalid/org/repo",
				want:   "git:http://example.invalid/org/repo",
			},
			{
				name:   "ssh userinfo",
				origin: "ssh://git@Example.Invalid/org/repo.git",
				want:   "git:ssh://example.invalid/org/repo",
			},
			{
				name:   "ssh userinfo and port",
				origin: "ssh://user:token@Example.Invalid:2222/org/repo.git/",
				want:   "git:ssh://example.invalid:2222/org/repo",
			},
			{
				name:   "scp-style user stripped",
				origin: "git@Example.Invalid:Org/Repo.git/",
				want:   "git:ssh://example.invalid/Org/Repo",
			},
			{
				name:   "query and fragment stripped",
				origin: "https://Example.Invalid/org/repo.git?token=FAKE_TEST_ONLY#frag",
				want:   "git:https://example.invalid/org/repo",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				scopeSetLocalOrigin(t, repo, tc.origin)
				got, err := ResolveProjectID(repo, "")
				requireNoError(t, err)
				if got != tc.want {
					t.Fatalf("ResolveProjectID(%q) = %q, want %q", tc.origin, got, tc.want)
				}
				if len(got) > 128 {
					t.Fatalf("project ID is %d bytes, want <= 128", len(got))
				}
				if validationErr := validateProjectID(got); validationErr != nil {
					t.Fatalf("resolved project ID %q fails validateProjectID: %v", got, validationErr)
				}
				scopeAssertNoLeak(t, err, "user:pass", "token", "FAKE_TEST_ONLY")
			})
		}
	})

	t.Run("local-only config ignores global origin", func(t *testing.T) {
		repo := scopeInitLocalRepo(t, "")
		globalConfig := filepath.Join(t.TempDir(), "global-gitconfig")
		scopeWriteFile(t, globalConfig, "[remote \"origin\"]\n\turl = https://example.invalid/global.git\n")
		t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

		got, err := ResolveProjectID(repo, "")
		requireNoError(t, err)
		if strings.HasPrefix(got, "git:") {
			t.Fatalf("ResolveProjectID read global git config instead of local-only origin: %q", got)
		}
		if !strings.HasPrefix(got, "path:") {
			t.Fatalf("global-only origin fallback %q lacks path: prefix", got)
		}
		if err := validateProjectID(got); err != nil {
			t.Fatalf("global-only fallback fails validateProjectID: %v", err)
		}
	})

	t.Run("overlong git origin falls back safely", func(t *testing.T) {
		repo := scopeInitLocalRepo(t, "")
		origin := "https://example.invalid/" + strings.Repeat("a", 200) + ".git"
		scopeSetLocalOrigin(t, repo, origin)
		got, err := ResolveProjectID(repo, "")
		requireNoError(t, err)
		if strings.HasPrefix(got, "git:") {
			t.Fatalf("overlong origin did not fall back: %q", got)
		}
		if !strings.HasPrefix(got, "path:") {
			t.Fatalf("fallback project ID %q lacks path: prefix", got)
		}
		if len(got) > 128 {
			t.Fatalf("fallback project ID is %d bytes, want <= 128", len(got))
		}
		if validationErr := validateProjectID(got); validationErr != nil {
			t.Fatalf("fallback project ID %q fails validateProjectID: %v", got, validationErr)
		}
		if strings.Contains(got, "example.invalid") || strings.Contains(got, strings.Repeat("a", 32)) {
			t.Fatalf("fallback leaked origin content: %q", got)
		}
		got2, err := ResolveProjectID(repo, "")
		requireNoError(t, err)
		if got2 != got {
			t.Fatalf("fallback is unstable: %q vs %q", got, got2)
		}
	})

	t.Run("no-git fallback uses stable real workspace path", func(t *testing.T) {
		base := t.TempDir()
		ws := scopeMkdir(t, filepath.Join(base, "workspace"))
		realWS := scopeCanonical(t, ws)
		wantID := "path:" + filepath.ToSlash(realWS)

		got1, err := ResolveProjectID(ws, "")
		requireNoError(t, err)
		got2, err := ResolveProjectID(ws, "")
		requireNoError(t, err)
		if got1 != got2 {
			t.Fatalf("path fallback is unstable: %q vs %q", got1, got2)
		}
		if !strings.HasPrefix(got1, "path:") {
			t.Fatalf("path fallback %q lacks path: prefix", got1)
		}
		if len(got1) > 128 {
			t.Fatalf("path fallback is %d bytes, want <= 128", len(got1))
		}
		if err := validateProjectID(got1); err != nil {
			t.Fatalf("path fallback %q fails validateProjectID: %v", got1, err)
		}
		if len(wantID) <= 128 && validateProjectID(wantID) == nil {
			if got1 != wantID {
				t.Fatalf("ResolveProjectID fallback = %q, want %q", got1, wantID)
			}
		}

		t.Run("symlink alias resolves to same fallback", func(t *testing.T) {
			wsLink := filepath.Join(base, "workspace-link")
			scopeSymlink(t, ws, wsLink)
			gotLink, err := ResolveProjectID(wsLink, "")
			requireNoError(t, err)
			if gotLink != got1 {
				t.Fatalf("symlink alias fallback = %q, want %q", gotLink, got1)
			}
			if err := validateProjectID(gotLink); err != nil {
				t.Fatalf("symlink alias fallback fails validateProjectID: %v", err)
			}
		})
	})

	t.Run("overlong workspace path gets bounded deterministic fallback", func(t *testing.T) {
		base := t.TempDir()
		deep := filepath.Join(
			base,
			strings.Repeat("long-path-segment-", 2),
			strings.Repeat("nested-segment-", 2),
			strings.Repeat("leaf-segment-", 2),
		)
		ws := scopeMkdir(t, deep)
		realWS := scopeCanonical(t, ws)
		if len("path:"+filepath.ToSlash(realWS)) <= 128 {
			t.Fatalf("test setup: workspace path %d bytes is not over the 128-byte limit", len("path:"+filepath.ToSlash(realWS)))
		}

		got1, err := ResolveProjectID(ws, "")
		requireNoError(t, err)
		got2, err := ResolveProjectID(ws, "")
		requireNoError(t, err)
		if got1 != got2 {
			t.Fatalf("overlong path fallback is unstable: %q vs %q", got1, got2)
		}
		if !strings.HasPrefix(got1, "path:sha256:") {
			t.Fatalf("overlong path fallback = %q, want deterministic path:sha256: fallback", got1)
		}
		if len(got1) > 128 {
			t.Fatalf("overlong path fallback is %d bytes, want <= 128", len(got1))
		}
		if err := validateProjectID(got1); err != nil {
			t.Fatalf("overlong path fallback fails validateProjectID: %v", err)
		}
	})

	t.Run("no origin or missing git falls back to path", func(t *testing.T) {
		noOrigin := scopeInitLocalRepo(t, "")
		got, err := ResolveProjectID(noOrigin, "")
		requireNoError(t, err)
		if !strings.HasPrefix(got, "path:") {
			t.Fatalf("repo without origin did not fall back to path: %q", got)
		}

		withOrigin := scopeInitLocalRepo(t, "https://example.invalid/org/repo.git")
		emptyPath := scopeMkdir(t, filepath.Join(t.TempDir(), "empty-path"))
		t.Setenv("PATH", emptyPath)
		got, err = ResolveProjectID(withOrigin, "")
		requireNoError(t, err)
		if strings.HasPrefix(got, "git:") {
			t.Fatalf("missing git did not fall back to path: %q", got)
		}
		if !strings.HasPrefix(got, "path:") {
			t.Fatalf("missing git fallback %q lacks path: prefix", got)
		}
		if err := validateProjectID(got); err != nil {
			t.Fatalf("missing git fallback fails validateProjectID: %v", err)
		}
	})
}

func TestProjectID_RejectsWildcardAndControls(t *testing.T) {
	ws := t.TempDir()
	invalid := []string{
		"*",
		"proj*",
		"proj?",
		"proj[1]",
		"proj{1}",
		"all",
		"global",
		"ALL",
		"Global",
		"bad\x00id",
		"bad\x01id",
		"bad\nid",
		"bad\rid",
		"bad\tid",
		"bad\u007fid",
		"bad\u0085id",
		"bad\xffid",
		strings.Repeat("p", 129),
		"https://fake-user:FAKE_TEST_ONLY@example.invalid/org/repo.git",
	}
	for i, value := range invalid {
		t.Run(fmt.Sprintf("case-%02d", i), func(t *testing.T) {
			got, err := ResolveProjectID(ws, value)
			if got != "" {
				t.Fatalf("ResolveProjectID returned %q with error %v, want empty", got, err)
			}
			if !errors.Is(err, ErrScopeRejected) {
				t.Fatalf("error = %v, want ErrScopeRejected", err)
			}
			scopeAssertNoLeak(t, err, ws, value)
		})
	}
	entries, err := os.ReadDir(ws)
	requireNoError(t, err)
	if len(entries) != 0 {
		t.Fatalf("invalid configured project IDs modified workspace: %v", entries)
	}
}

func TestKillSwitch_DisablesWhenPresentOrUnreadable(t *testing.T) {
	const flagName = "DISABLE_EVOLUTION"

	t.Run("missing root is inactive and not created", func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "missing-root")
		ks := NewFileKillSwitch(root)
		active, err := ks.Active()
		if err != nil {
			t.Fatalf("Active() error = %v, want nil", err)
		}
		if active {
			t.Fatal("Active() = true for missing root, want false")
		}
		if _, statErr := os.Stat(root); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("missing root was created: %v", statErr)
		}
		if _, statErr := os.Lstat(filepath.Join(root, flagName)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("missing root flag was created: %v", statErr)
		}
	})

	t.Run("missing flag in existing root is inactive", func(t *testing.T) {
		root := scopeMkdir(t, filepath.Join(t.TempDir(), "data-root"))
		active, err := NewFileKillSwitch(root).Active()
		if err != nil {
			t.Fatalf("Active() error = %v, want nil", err)
		}
		if active {
			t.Fatal("Active() = true without flag, want false")
		}
		if _, statErr := os.Lstat(filepath.Join(root, flagName)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("missing flag was created: %v", statErr)
		}
	})

	t.Run("present regular flag file is active", func(t *testing.T) {
		root := scopeMkdir(t, filepath.Join(t.TempDir(), "data-root"))
		flag := filepath.Join(root, flagName)
		scopeWriteFile(t, flag, "")
		active, err := NewFileKillSwitch(root).Active()
		if err != nil {
			t.Fatalf("Active() error = %v, want nil", err)
		}
		if !active {
			t.Fatal("Active() = false for present flag file, want true")
		}
	})

	t.Run("present flag directory is active", func(t *testing.T) {
		root := scopeMkdir(t, filepath.Join(t.TempDir(), "data-root"))
		scopeMkdir(t, filepath.Join(root, flagName))
		active, err := NewFileKillSwitch(root).Active()
		if err != nil {
			t.Fatalf("Active() error = %v, want nil", err)
		}
		if !active {
			t.Fatal("Active() = false for flag directory, want true")
		}
	})

	t.Run("present flag symlink and broken symlink are active", func(t *testing.T) {
		root := scopeMkdir(t, filepath.Join(t.TempDir(), "data-root"))
		target := filepath.Join(root, "flag-target")
		scopeWriteFile(t, target, "")
		flag := filepath.Join(root, flagName)
		scopeSymlink(t, target, flag)
		active, err := NewFileKillSwitch(root).Active()
		if err != nil {
			t.Fatalf("Active() error = %v, want nil", err)
		}
		if !active {
			t.Fatal("Active() = false for symlink flag, want true")
		}

		brokenRoot := scopeMkdir(t, filepath.Join(t.TempDir(), "broken-root"))
		brokenFlag := filepath.Join(brokenRoot, flagName)
		missingTarget := filepath.Join(brokenRoot, "missing-target")
		scopeSymlink(t, missingTarget, brokenFlag)
		active, err = NewFileKillSwitch(brokenRoot).Active()
		if err != nil {
			t.Fatalf("Active() error = %v, want nil for statable broken symlink", err)
		}
		if !active {
			t.Fatal("Active() = false for broken symlink flag, want true")
		}
		if _, statErr := os.Stat(missingTarget); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("broken symlink target was created: %v", statErr)
		}
	})

	t.Run("data root regular file is active and fail-safe", func(t *testing.T) {
		base := t.TempDir()
		rootFile := filepath.Join(base, "not-a-directory")
		scopeWriteFile(t, rootFile, "file")
		active, err := NewFileKillSwitch(rootFile).Active()
		if !active {
			t.Fatal("Active() = false for regular-file data root, want true")
		}
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Active() error = %v, want ErrInvalidConfig", err)
		}
		scopeAssertNoLeak(t, err, base, rootFile)
	})

	t.Run("empty or NUL data root is active", func(t *testing.T) {
		for _, root := range []string{"", "bad\x00root"} {
			active, err := NewFileKillSwitch(root).Active()
			if !active {
				t.Fatalf("Active() = false for invalid data root %q, want true", root)
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Active() error = %v for %q, want ErrInvalidConfig", err, root)
			}
			scopeAssertNoLeak(t, err, root)
		}
	})

	t.Run("unreadable data root is active with safe wrapped error", func(t *testing.T) {
		base := t.TempDir()
		root := scopeMkdir(t, filepath.Join(base, "unreadable-root"))
		flag := filepath.Join(root, flagName)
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
			t.Skip("current OS/user can still access chmod 000 directory")
		}

		active, err := NewFileKillSwitch(root).Active()
		if !active {
			t.Fatal("Active() = false for unreadable data root, want true")
		}
		if err == nil {
			t.Fatal("Active() error = nil for unreadable data root, want safe wrapped error")
		}
		if !errors.Is(err, ErrIO) && !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Active() error = %v, want ErrIO or ErrInvalidConfig", err)
		}
		scopeAssertNoLeak(t, err, base, root, flag)
	})

	t.Run("canonical root follows symlink", func(t *testing.T) {
		base := t.TempDir()
		realRoot := scopeMkdir(t, filepath.Join(base, "real-root"))
		linkRoot := filepath.Join(base, "root-link")
		scopeSymlink(t, realRoot, linkRoot)
		flag := filepath.Join(realRoot, flagName)
		scopeWriteFile(t, flag, "")

		active, err := NewFileKillSwitch(linkRoot).Active()
		if err != nil {
			t.Fatalf("Active() error = %v, want nil", err)
		}
		if !active {
			t.Fatal("Active() = false when canonical target has flag, want true")
		}
		if removeErr := os.Remove(flag); removeErr != nil {
			t.Fatalf("os.Remove(flag): %v", removeErr)
		}
		active, err = NewFileKillSwitch(linkRoot).Active()
		if err != nil {
			t.Fatalf("Active() after flag removal error = %v, want nil", err)
		}
		if active {
			t.Fatal("Active() = true after canonical flag removal, want false")
		}
	})
}

// ---------------------------------------------------------------------------
// Service wiring coverage
// ---------------------------------------------------------------------------

func TestService_RejectsOverlappingDataDir(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "repo"))

	cases := []struct {
		name string
		dir  string
	}{
		{name: "workspace itself", dir: ws},
		{name: "direct child", dir: filepath.Join(ws, "data")},
		{name: "nested child", dir: filepath.Join(ws, "a", "b", "data")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &serviceFakeStore{}
			ks := &serviceKillSwitch{}
			clock := &serviceClock{now: fixedNow}
			ids := &serviceIDGen{}
			cfg := serviceConfigIn(tc.dir, ModeEnabled, "project-alpha")
			svc, err := NewService(cfg, Dependencies{
				WorkspaceDir: ws,
				Store:        store,
				Clock:        clock,
				IDs:          ids,
				Scanner:      allowAllScanner{},
				KillSwitch:   ks,
			})
			if svc != nil {
				t.Fatalf("NewService returned non-nil service: %+v", svc)
			}
			if !errors.Is(err, ErrScopeRejected) {
				t.Fatalf("NewService error = %v, want ErrScopeRejected", err)
			}
			scopeAssertNoLeak(t, err, base, ws, tc.dir)
			if tc.dir != ws {
				if _, statErr := os.Stat(tc.dir); !errors.Is(statErr, fs.ErrNotExist) {
					t.Fatalf("rejected data dir was created: %v", statErr)
				}
			}
			if store.loadCalls != 0 || store.appendCalls != 0 {
				t.Fatalf("scope failure touched store: load=%d append=%d", store.loadCalls, store.appendCalls)
			}
			if ks.calls != 0 {
				t.Fatalf("scope failure read kill switch %d times", ks.calls)
			}
			if clock.calls != 0 || ids.calls != 0 {
				t.Fatalf("scope failure touched clock/ids: clock=%d ids=%d", clock.calls, ids.calls)
			}
		})
	}

	t.Run("off mode skips scope resolution with zero side effects", func(t *testing.T) {
		store := &serviceFakeStore{}
		ks := &serviceKillSwitch{active: true}
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		overlap := filepath.Join(ws, "should-not-exist")
		cfg := serviceConfigIn(overlap, ModeOff, "*")
		svc, err := NewService(cfg, Dependencies{
			WorkspaceDir: filepath.Join(base, "missing-workspace"),
			Store:        store,
			Clock:        clock,
			IDs:          ids,
			Scanner:      allowAllScanner{},
			KillSwitch:   ks,
		})
		requireNoError(t, err)
		if svc == nil || svc.Mode() != ModeOff {
			t.Fatalf("off service = %+v, want non-nil ModeOff", svc)
		}
		if _, statErr := os.Stat(overlap); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("off mode created overlap path: %v", statErr)
		}
		if store.loadCalls != 0 || store.appendCalls != 0 || ks.calls != 0 || clock.calls != 0 || ids.calls != 0 {
			t.Fatalf("off mode touched dependencies: store=%+v ks=%+v clock=%d ids=%d", store, ks, clock.calls, ids.calls)
		}
	})
}

func TestService_UsesResolvedDirAndRealFileKillSwitch(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "repo"))
	dataDir := scopeMkdir(t, filepath.Join(base, "data-root"))
	wantDir := scopeCanonical(t, dataDir)

	// Deliberately pass an unnormalized path whose clean/canonical form is
	// dataDir; nested must never be created.
	rawDir := dataDir + string(os.PathSeparator) + "." +
		string(os.PathSeparator) + "nested" +
		string(os.PathSeparator) + ".."

	flag := filepath.Join(wantDir, "DISABLE_EVOLUTION")
	scopeWriteFile(t, flag, "off")

	clock := &serviceClock{now: fixedNow}
	ids := &serviceIDGen{}
	cfg := serviceConfigIn(rawDir, ModeEnabled, "project-alpha")
	svc, err := NewService(cfg, Dependencies{
		WorkspaceDir: ws,
		Store:        nil,
		Clock:        clock,
		IDs:          ids,
		Scanner:      allowAllScanner{},
		KillSwitch:   nil,
	})
	requireNoError(t, err)
	if svc == nil {
		t.Fatal("NewService returned nil service")
	}
	if svc.dir != wantDir {
		t.Fatalf("svc.dir = %q, want resolved canonical %q", svc.dir, wantDir)
	}
	if svc.cfg.Dir != wantDir {
		t.Fatalf("svc.cfg.Dir = %q, want resolved canonical %q", svc.cfg.Dir, wantDir)
	}
	if svc.workspaceDir != ws {
		t.Fatalf("svc.workspaceDir = %q, want %q", svc.workspaceDir, ws)
	}
	if clock.calls != 0 || ids.calls != 0 {
		t.Fatalf("NewService touched clock/ids: clock=%d ids=%d", clock.calls, ids.calls)
	}
	fileStore, ok := svc.store.(*FileStore)
	if !ok || fileStore.rootDir != wantDir {
		t.Fatalf("default store root = %#v, want FileStore rooted at %q", svc.store, wantDir)
	}
	if svc.killSwitch == nil {
		t.Fatal("NewService did not inject a default kill switch")
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "nested")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("NewService created unresolved nested path: %v", statErr)
	}

	_, eventsPath, _ := storePaths(wantDir, HashProjectID("project-alpha"))
	if _, statErr := os.Stat(eventsPath); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("NewService or kill-switch check created events file before first write: %v", statErr)
	}

	rec, err := svc.Capture(context.Background(), validInput())
	if !errors.Is(err, ErrKillSwitch) {
		t.Fatalf("Capture with real file kill switch error = %v, want ErrKillSwitch", err)
	}
	if rec.ID != "" {
		t.Fatalf("blocked Capture returned record %+v", rec)
	}
	if _, statErr := os.Stat(eventsPath); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("kill-switch-blocked Capture created events file: %v", statErr)
	}

	if removeErr := os.Remove(flag); removeErr != nil {
		t.Fatalf("os.Remove(flag): %v", removeErr)
	}
	rec, err = svc.Capture(context.Background(), validInput())
	requireNoError(t, err)
	if rec.ID == "" {
		t.Fatal("Capture after flag removal returned empty ID")
	}
	if _, statErr := os.Stat(eventsPath); statErr != nil {
		t.Fatalf("Capture did not write under resolved canonical dir %q: %v", wantDir, statErr)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "nested")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("Capture created unresolved nested path: %v", statErr)
	}
}

func TestService_DefaultFileStoreDoesNotCreateResolvedMissingDir(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "repo"))
	missingData := filepath.Join(base, "missing-data", "root")
	cfg := serviceConfigIn(missingData, ModeObserve, "project-alpha")
	svc, err := NewService(cfg, Dependencies{
		WorkspaceDir: ws,
		Store:        nil,
		Clock:        &serviceClock{now: fixedNow},
		IDs:          &serviceIDGen{},
		Scanner:      allowAllScanner{},
		KillSwitch:   nil,
	})
	requireNoError(t, err)
	wantDir := scopeExpectedCanonicalMissing(t, missingData)
	if svc.dir != wantDir || svc.cfg.Dir != wantDir {
		t.Fatalf("resolved dir mismatch: svc.dir=%q cfg.Dir=%q want=%q", svc.dir, svc.cfg.Dir, wantDir)
	}
	fileStore, ok := svc.store.(*FileStore)
	if !ok || fileStore.rootDir != wantDir {
		t.Fatalf("default store root = %#v, want %q", svc.store, wantDir)
	}
	if _, statErr := os.Stat(filepath.Join(base, "missing-data")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("NewService created missing data parent: %v", statErr)
	}
}

func TestService_ResolvedDirFollowsSymlink(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "repo"))
	realData := scopeMkdir(t, filepath.Join(base, "real-data"))
	link := filepath.Join(base, "data-link")
	scopeSymlink(t, realData, link)

	cfg := serviceConfigIn(link, ModeEnabled, "project-alpha")
	store := &serviceFakeStore{}
	svc, err := NewService(cfg, Dependencies{
		WorkspaceDir: ws,
		Store:        store,
		Clock:        &serviceClock{now: fixedNow},
		IDs:          &serviceIDGen{},
		Scanner:      allowAllScanner{},
		KillSwitch:   &serviceKillSwitch{},
	})
	requireNoError(t, err)
	wantDir := scopeCanonical(t, realData)
	if svc.dir != wantDir || svc.cfg.Dir != wantDir {
		t.Fatalf("symlink file store resolution: svc.dir=%q cfg.Dir=%q want=%q", svc.dir, svc.cfg.Dir, wantDir)
	}
}

func TestService_InjectedKillSwitchOverridesFileKillSwitch(t *testing.T) {
	base := t.TempDir()
	ws := scopeMkdir(t, filepath.Join(base, "repo"))
	dataDir := scopeMkdir(t, filepath.Join(base, "data-root"))
	flag := filepath.Join(dataDir, "DISABLE_EVOLUTION")
	scopeWriteFile(t, flag, "off")

	t.Run("injected inactive overrides present real flag", func(t *testing.T) {
		ks := &serviceKillSwitch{active: false}
		store := &serviceFakeStore{}
		cfg := serviceConfigIn(dataDir, ModeEnabled, "project-alpha")
		svc, err := NewService(cfg, Dependencies{
			WorkspaceDir: ws,
			Store:        store,
			Clock:        &serviceClock{now: fixedNow},
			IDs:          &serviceIDGen{},
			Scanner:      allowAllScanner{},
			KillSwitch:   ks,
		})
		requireNoError(t, err)
		if ks.calls != 0 {
			t.Fatalf("NewService read injected kill switch %d times", ks.calls)
		}
		rec, err := svc.Capture(context.Background(), validInput())
		requireNoError(t, err)
		if rec.ID == "" {
			t.Fatal("Capture returned empty ID with injected inactive kill switch")
		}
		if ks.calls != 1 {
			t.Fatalf("injected kill switch calls = %d, want 1", ks.calls)
		}
		if store.loadCalls != 1 || store.appendCalls != 1 {
			t.Fatalf("store calls = load %d append %d, want 1/1", store.loadCalls, store.appendCalls)
		}
	})

	t.Run("injected active overrides missing real flag", func(t *testing.T) {
		otherDir := scopeMkdir(t, filepath.Join(base, "other-data"))
		ks := &serviceKillSwitch{active: true}
		store := &serviceFakeStore{}
		cfg := serviceConfigIn(otherDir, ModeEnabled, "project-alpha")
		svc, err := NewService(cfg, Dependencies{
			WorkspaceDir: ws,
			Store:        store,
			Clock:        &serviceClock{now: fixedNow},
			IDs:          &serviceIDGen{},
			Scanner:      allowAllScanner{},
			KillSwitch:   ks,
		})
		requireNoError(t, err)
		if ks.calls != 0 {
			t.Fatalf("NewService read injected kill switch %d times", ks.calls)
		}
		rec, err := svc.Capture(context.Background(), validInput())
		if !errors.Is(err, ErrKillSwitch) {
			t.Fatalf("Capture error = %v, want ErrKillSwitch", err)
		}
		if rec.ID != "" {
			t.Fatalf("blocked Capture returned record %+v", rec)
		}
		if ks.calls != 1 {
			t.Fatalf("injected kill switch calls = %d, want 1", ks.calls)
		}
		if store.loadCalls != 0 || store.appendCalls != 0 {
			t.Fatalf("blocked Capture touched store: load=%d append=%d", store.loadCalls, store.appendCalls)
		}
	})
}
