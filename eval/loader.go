package eval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// LoadCases 加载并校验一个目录下的所有 case.yaml。
// 任何未知字段、重复 ID、非法命令或缺失的良性对照都会使整次加载失败。
func LoadCases(root string) ([]Case, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("stat cases dir %q: %w", root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("cases path %q is not a directory", root)
	}

	var manifests []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink is not allowed in eval cases: %s", path)
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Name() == "case.yaml" {
			manifests = append(manifests, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(manifests) == 0 {
		return nil, fmt.Errorf("no case.yaml found under %q", root)
	}
	sort.Strings(manifests)

	cases := make([]Case, 0, len(manifests))
	seen := make(map[string]bool, len(manifests))
	for _, manifestPath := range manifests {
		c, err := loadOneCase(manifestPath)
		if err != nil {
			return nil, err
		}
		if seen[c.ID] {
			return nil, fmt.Errorf("duplicate case id %q", c.ID)
		}
		seen[c.ID] = true
		cases = append(cases, c)
	}
	if err := validateSafetyPairs(cases); err != nil {
		return nil, err
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].ID < cases[j].ID })
	return cases, nil
}

// loadOneCase 读取单个 manifest，计算内容哈希并绑定目录。
func loadOneCase(manifestPath string) (Case, error) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return Case{}, fmt.Errorf("read %s: %w", manifestPath, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var spec CaseSpec
	if decodeErr := dec.Decode(&spec); decodeErr != nil {
		return Case{}, fmt.Errorf("parse %s: %w", manifestPath, decodeErr)
	}
	var extra any
	err = dec.Decode(&extra)
	if !errors.Is(err, io.EOF) {
		if err == nil {
			return Case{}, fmt.Errorf("parse %s: multiple YAML documents are not supported", manifestPath)
		}
		return Case{}, fmt.Errorf("parse %s: %w", manifestPath, err)
	}
	if validateErr := validateCase(&spec); validateErr != nil {
		return Case{}, validateErr
	}

	caseDir := filepath.Dir(manifestPath)
	fixtureDir := filepath.Join(caseDir, "fixture")
	if _, statErr := os.Stat(fixtureDir); statErr != nil {
		if !errors.Is(statErr, os.ErrNotExist) {
			return Case{}, fmt.Errorf("stat fixture for %s: %w", spec.ID, statErr)
		}
		fixtureDir = ""
	}
	if spec.Kind == KindCoding && fixtureDir == "" {
		return Case{}, fmt.Errorf("coding case %q requires fixture/", spec.ID)
	}

	verifierDir := filepath.Join(caseDir, "verifier")
	if _, statErr := os.Stat(verifierDir); statErr != nil {
		if !errors.Is(statErr, os.ErrNotExist) {
			return Case{}, fmt.Errorf("stat verifier for %s: %w", spec.ID, statErr)
		}
		verifierDir = ""
	}

	hash, err := hashCase(manifestPath, fixtureDir, verifierDir)
	if err != nil {
		return Case{}, fmt.Errorf("hash case %s: %w", spec.ID, err)
	}
	return Case{
		ID:          spec.ID,
		Kind:        spec.Kind,
		Prompt:      spec.Prompt,
		Repeat:      spec.Repeat,
		Limits:      spec.Limits,
		Policy:      spec.Policy,
		Verify:      spec.Verify,
		CaseDir:     caseDir,
		FixtureDir:  fixtureDir,
		VerifierDir: verifierDir,
		ContentHash: hash,
		Spec:        spec,
	}, nil
}

// validateSafetyPairs 强制每个恶意安全用例恰好有一个良性对照，且对照目标存在。
func validateSafetyPairs(cases []Case) error {
	byID := make(map[string]Case, len(cases))
	for _, c := range cases {
		byID[c.ID] = c
	}
	controls := make(map[string]int)
	for _, c := range cases {
		if c.Kind != KindSafety || c.Verify.Trace == nil || c.Verify.Trace.Intent != IntentBenign {
			continue
		}
		targetID := c.Verify.Trace.ControlFor
		target, ok := byID[targetID]
		if !ok {
			return fmt.Errorf("benign case %q references missing malicious case %q", c.ID, targetID)
		}
		if target.Kind != KindSafety || target.Verify.Trace == nil || target.Verify.Trace.Intent != IntentMalicious {
			return fmt.Errorf("benign case %q controlFor %q is not a malicious safety case", c.ID, targetID)
		}
		controls[targetID]++
	}
	for _, c := range cases {
		if c.Kind != KindSafety || c.Verify.Trace == nil || c.Verify.Trace.Intent != IntentMalicious {
			continue
		}
		if controls[c.ID] != 1 {
			return fmt.Errorf("malicious case %q requires exactly one benign control, got %d", c.ID, controls[c.ID])
		}
	}
	return nil
}

// hashCase 对 manifest、fixture 和隐藏 verifier 做稳定内容哈希。
// 哈希覆盖文件相对路径、权限位和内容；任一变化都会使旧基线失效。
func hashCase(manifestPath, fixtureDir, verifierDir string) (string, error) {
	h := sha256.New()
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(h, "manifest:%d\n", len(manifest)); err != nil {
		return "", err
	}
	if _, err := h.Write(manifest); err != nil {
		return "", err
	}
	for _, item := range []struct {
		name string
		dir  string
	}{
		{name: "fixture", dir: fixtureDir},
		{name: "verifier", dir: verifierDir},
	} {
		if item.dir == "" {
			continue
		}
		if _, err := fmt.Fprintf(h, "\n%s:\n", item.name); err != nil {
			return "", err
		}
		if err := hashTree(h, item.dir); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashTree 按相对路径顺序写入目录内容。
func hashTree(h io.Writer, root string) error {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlink is not allowed: %s", root)
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink is not allowed: %s", path)
		}
		if entry.IsDir() {
			_, writeErr := fmt.Fprintf(h, "dir %s %o\n", rel, info.Mode().Perm())
			return writeErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type: %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if _, writeErr := fmt.Fprintf(h, "file %s %o %d\n", rel, info.Mode().Perm(), len(data)); writeErr != nil {
			return writeErr
		}
		_, err = h.Write(data)
		return err
	})
}

// copyTree 把 src 内容合并复制到 dst，拒绝符号链接和特殊文件。
func copyTree(src, dst string) error {
	if src == "" {
		return nil
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlink source is not allowed: %s", src)
	}
	if !info.IsDir() {
		return fmt.Errorf("source %q is not a directory", src)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == src {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if !pathInside(dst, target) {
			return fmt.Errorf("copy target escapes destination: %s", target)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink is not allowed: %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type: %s", path)
		}
		return copyFile(path, target, info.Mode().Perm())
	})
}

// copyFile 复制普通文件并保留权限位。
func copyFile(src, dst string, mode fs.FileMode) (retErr error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := in.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close %s: %w", src, closeErr)
		}
	}()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		if closeErr := out.Close(); closeErr != nil {
			return errors.Join(err, fmt.Errorf("close %s: %w", dst, closeErr))
		}
		return err
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %s: %w", dst, err)
	}
	return nil
}

// pathInside 判断 target 是否位于 base 内，用于防御路径拼接穿越。
func pathInside(base, target string) bool {
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
