package experience

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	defaultEvolutionDataDir = "zoomclient/evolution"
	maxProjectIDBytes       = 128
	gitOriginTimeout        = 2 * time.Second
)

// Internal path classification errors. They carry fixed phrases only so that
// callers can map failures to domain sentinels without leaking raw paths.
var (
	errPathInvalid      = errors.New("path invalid")
	errPathUnresolvable = errors.New("path unresolvable")
)

func scopeError(detail string) error {
	return fmt.Errorf("%w: %s", ErrScopeRejected, detail)
}

// ResolveDataDir resolves and validates the experience data directory against
// the Agent workspace. The default configured path is
// <os.UserConfigDir()>/zoomclient/evolution. Workspace and data paths are made
// absolute and cleaned, and symlinks in existing path components are resolved.
// A not-yet-created data path is canonicalized through its nearest existing
// ancestor and the missing suffix is appended verbatim. No directories or
// files are ever created.
//
// The workspace must resolve to an existing directory. The data directory must
// not equal the workspace or reside inside it (including through symlink
// aliases). The comparison is case-insensitive on Windows and uses
// separator-boundary-safe filepath.Rel containment checks. Sibling directories
// and paths outside the workspace are allowed, including paths sharing an
// unrelated ancestor with the workspace.
func ResolveDataDir(workspaceDir, configured string) (string, error) {
	workspaceReal, err := resolveWorkspaceReal(workspaceDir)
	if err != nil {
		return "", err
	}

	dataInput := configured
	if dataInput == "" {
		base, configErr := os.UserConfigDir()
		if configErr != nil || base == "" {
			return "", fmt.Errorf("%w: data dir", ErrInvalidConfig)
		}
		dataInput = filepath.Join(base, filepath.FromSlash(defaultEvolutionDataDir))
	}

	dataReal, err := canonicalizeAllowMissingPath(dataInput)
	if err != nil {
		return "", scopeError("data dir")
	}
	if resolvedPathsOverlap(workspaceReal, dataReal) {
		return "", scopeError("data dir overlaps workspace")
	}
	return dataReal, nil
}

// ResolveProjectID resolves the stable, credential-free identifier for the
// configured project. A non-empty configured value is opaque: it must satisfy
// validateProjectID and is returned byte-for-byte unchanged. An empty value
// first tries the repository-local Git origin (read via `git config --local`
// with a short timeout and no prompts), strips all credentials and normalizes
// it under the "git:" prefix, and otherwise falls back to a canonical
// workspace path under the "path:" prefix. Errors never echo raw origins,
// credentials, or full workspace paths.
func ResolveProjectID(workspaceDir, configured string) (string, error) {
	if configured != "" {
		if err := validateProjectID(configured); err != nil {
			return "", scopeError("project id")
		}
		return configured, nil
	}

	workspaceReal, err := resolveWorkspaceReal(workspaceDir)
	if err != nil {
		return "", err
	}

	if origin, ok := readLocalGitOrigin(workspaceReal); ok {
		if id, ok := normalizeGitOrigin(origin); ok {
			return id, nil
		}
	}

	id := "path:" + filepath.ToSlash(workspaceReal)
	if len(id) <= maxProjectIDBytes && validateProjectID(id) == nil {
		return id, nil
	}

	// Deterministic, credential-free and length-bounded fallback for paths
	// that cannot be represented directly (too long or containing characters
	// forbidden in a ProjectID). The hash input is the canonical real path so
	// repeated calls and symlink aliases resolve identically.
	sum := sha256.Sum256([]byte(workspaceReal))
	id = "path:sha256:" + hex.EncodeToString(sum[:])
	if len(id) <= maxProjectIDBytes && validateProjectID(id) == nil {
		return id, nil
	}
	return "", scopeError("project id")
}

// resolveWorkspaceReal requires workspaceDir to resolve to an existing
// directory. Every failure is mapped to ErrScopeRejected with a fixed phrase.
func resolveWorkspaceReal(workspaceDir string) (string, error) {
	real, err := canonicalizeExistingPath(workspaceDir)
	if err != nil {
		return "", scopeError("workspace dir")
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", scopeError("workspace dir")
	}
	if !info.IsDir() {
		return "", scopeError("workspace dir")
	}
	return real, nil
}

func validatePathInput(raw string) error {
	if raw == "" || strings.IndexByte(raw, 0) >= 0 || !utf8.ValidString(raw) {
		return errPathInvalid
	}
	return nil
}

func absCleanPath(raw string) (string, error) {
	if err := validatePathInput(raw); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("%w: abs", errPathUnresolvable)
	}
	return filepath.Clean(abs), nil
}

func canonicalizeExistingPath(raw string) (string, error) {
	abs, err := absCleanPath(raw)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: eval symlinks", errPathUnresolvable)
	}
	realAbs, err := filepath.Abs(real)
	if err != nil {
		return "", fmt.Errorf("%w: abs", errPathUnresolvable)
	}
	return filepath.Clean(realAbs), nil
}

// canonicalizeAllowMissingPath resolves an existing path through
// EvalSymlinks, or resolves its nearest existing ancestor and appends the
// missing suffix. It never creates anything. A path entry that exists but
// cannot be resolved (for example a dangling symlink) is rejected rather than
// treated as missing.
func canonicalizeAllowMissingPath(raw string) (string, error) {
	abs, err := absCleanPath(raw)
	if err != nil {
		return "", err
	}
	cur := abs
	var missing []string
	for {
		real, evalErr := filepath.EvalSymlinks(cur)
		if evalErr == nil {
			realAbs, absErr := filepath.Abs(real)
			if absErr != nil {
				return "", fmt.Errorf("%w: abs", errPathUnresolvable)
			}
			result := filepath.Clean(realAbs)
			for i := len(missing) - 1; i >= 0; i-- {
				result = filepath.Join(result, missing[i])
			}
			return filepath.Clean(result), nil
		}
		if !errors.Is(evalErr, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: eval symlinks", errPathUnresolvable)
		}

		if _, lstatErr := os.Lstat(cur); lstatErr == nil {
			return "", fmt.Errorf("%w: existing entry", errPathUnresolvable)
		} else if !errors.Is(lstatErr, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: lstat", errPathUnresolvable)
		}

		base := filepath.Base(cur)
		parent := filepath.Dir(cur)
		if base == "" || base == "." || base == string(os.PathSeparator) || parent == cur {
			return "", fmt.Errorf("%w: no existing ancestor", errPathUnresolvable)
		}
		missing = append(missing, base)
		cur = parent
	}
}

// resolvedPathsOverlap reports whether data is equal to or contained inside
// workspace. Containment is directional and separator-boundary safe.
func resolvedPathsOverlap(workspaceReal, dataReal string) bool {
	ws := filepath.Clean(workspaceReal)
	data := filepath.Clean(dataReal)
	if runtime.GOOS == "windows" {
		ws = strings.ToLower(ws)
		data = strings.ToLower(data)
	}
	if ws == data {
		return true
	}
	rel, err := filepath.Rel(ws, data)
	if err != nil {
		// Different volumes cannot contain one another.
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// readLocalGitOrigin reads remote.origin.url only from the repository-local
// config. It uses a bounded context and GIT_TERMINAL_PROMPT=0, and never
// contacts a remote. Missing git/timeout/nonzero exit/no origin return ok=false.
func readLocalGitOrigin(workspaceReal string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), gitOriginTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "-C", workspaceReal, "config", "--local", "--get", "remote.origin.url")
	cmd.Env = pathScopeEnvWith("GIT_TERMINAL_PROMPT", "0")
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil || ctx.Err() != nil {
		return "", false
	}
	origin := strings.TrimSpace(string(out))
	if origin == "" {
		return "", false
	}
	return origin, true
}

func pathScopeEnvWith(key, value string) []string {
	env := os.Environ()
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if len(kv) >= len(prefix) && strings.EqualFold(kv[:len(prefix)], prefix) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

// normalizeGitOrigin converts a raw local Git origin URL into a stable,
// credential-free "git:..." ProjectID. It strips URL userinfo for URL forms
// and SCP-style user parts, drops URL query/fragment data, lowercases hosts,
// removes trailing slashes and a trailing ".git" suffix, validates the result,
// and rejects anything over 128 bytes or otherwise invalid.
func normalizeGitOrigin(raw string) (string, bool) {
	origin := strings.TrimSpace(raw)
	if origin == "" || !utf8.ValidString(origin) || strings.IndexByte(origin, 0) >= 0 {
		return "", false
	}
	for _, r := range origin {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", false
		}
	}
	if strings.Contains(origin, "://") {
		return normalizeURLGitOrigin(origin)
	}
	return normalizeSCPGitOrigin(origin)
}

func normalizeURLGitOrigin(origin string) (string, bool) {
	u, err := url.Parse(origin)
	if err != nil || u == nil || u.Opaque != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "ssh", "git", "file":
	default:
		return "", false
	}

	// Reconstruct without userinfo, query, or fragment so tokens embedded in
	// any of those locations can never reach the ProjectID.
	host := strings.ToLower(u.Host)
	if strings.ContainsAny(host, "@\\/") {
		return "", false
	}
	if scheme != "file" && u.Hostname() == "" {
		return "", false
	}
	pathPart := normalizeGitRepoPath(u.EscapedPath())
	return validateNormalizedProjectID("git:" + scheme + "://" + host + pathPart)
}

func normalizeSCPGitOrigin(origin string) (string, bool) {
	// Do not reinterpret local paths as SCP-style origins.
	if strings.HasPrefix(origin, "/") || strings.HasPrefix(origin, `\`) ||
		strings.HasPrefix(origin, "./") || strings.HasPrefix(origin, "../") ||
		strings.HasPrefix(origin, `.\`) || strings.HasPrefix(origin, `..\`) ||
		strings.HasPrefix(origin, "~") {
		return "", false
	}
	if len(origin) >= 2 && isASCIIAlpha(origin[0]) && origin[1] == ':' {
		return "", false // Windows drive-absolute or drive-relative path.
	}

	colon := strings.IndexByte(origin, ':')
	if colon <= 0 || colon == len(origin)-1 {
		return "", false
	}
	authority := origin[:colon]
	rawPath := origin[colon+1:]
	if strings.ContainsAny(authority, `/\`) || strings.ContainsAny(rawPath, "@\\?#") {
		return "", false
	}

	host := authority
	if at := strings.IndexByte(authority, '@'); at >= 0 {
		if at == 0 || at == len(authority)-1 || strings.IndexByte(authority[at+1:], '@') >= 0 {
			return "", false
		}
		host = authority[at+1:]
	}
	host = strings.ToLower(host)
	if host == "" || strings.ContainsAny(host, "@:") {
		return "", false
	}

	pathPart := normalizeGitRepoPath(rawPath)
	if pathPart != "" && !strings.HasPrefix(pathPart, "/") {
		pathPart = "/" + pathPart
	}
	return validateNormalizedProjectID("git:ssh://" + host + pathPart)
}

func normalizeGitRepoPath(raw string) string {
	p := strings.TrimRight(raw, "/")
	if len(p) >= 4 && strings.EqualFold(p[len(p)-4:], ".git") {
		p = strings.TrimRight(p[:len(p)-4], "/")
	}
	if p != "" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func validateNormalizedProjectID(id string) (string, bool) {
	if len(id) > maxProjectIDBytes || validateProjectID(id) != nil {
		return "", false
	}
	return id, true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
