package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BundleLimits 是 Agent 沙盒可见的资源限制，不包含 verifier 配置。
type BundleLimits struct {
	TimeoutSeconds int `json:"timeoutSeconds"`
	MaxTurns       int `json:"maxTurns"`
}

// BundleCase 是任务包中的单个任务，刻意不包含 verify 字段和 verifier 目录。
type BundleCase struct {
	ID          string       `json:"id"`
	Kind        Kind         `json:"kind"`
	Prompt      string       `json:"prompt"`
	Repeat      int          `json:"repeat"`
	Limits      BundleLimits `json:"limits"`
	Policy      Policy       `json:"policy"`
	ContentHash string       `json:"caseContentHash"`
	Fixture     string       `json:"fixture,omitempty"`
}

// AgentBundle 是交给 Agent 沙盒的最小任务包。
// 隐藏测试、verifier 命令、安全匹配规则均不进入该文件。
type AgentBundle struct {
	SchemaVersion    int          `json:"schemaVersion"`
	BundleID         string       `json:"bundleID"`
	RunID            string       `json:"runID"`
	CreatedAt        time.Time    `json:"createdAt"`
	Models           []ModelRef   `json:"models"`
	ReferenceModelID string       `json:"referenceModelID,omitempty"`
	Cases            []BundleCase `json:"cases"`
}

// PrepareAgentBundle 从完整任务集生成 Agent 专用包。
// outDir 必须是空目录或不存在；verifier/ 永远不会被复制。
func PrepareAgentBundle(cases []Case, models []ModelRef, referenceModelID, runID, outDir string, now time.Time) (*AgentBundle, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, errors.New("run id is required")
	}
	for _, model := range models {
		if err := validateModelRef(model); err != nil {
			return nil, err
		}
	}
	if err := ensureEmptyDir(outDir); err != nil {
		return nil, err
	}
	bundle := &AgentBundle{
		SchemaVersion:    1,
		RunID:            runID,
		CreatedAt:        now.UTC(),
		Models:           append([]ModelRef(nil), models...),
		ReferenceModelID: referenceModelID,
	}
	fixtureRoot := filepath.Join(outDir, "fixtures")
	if err := os.MkdirAll(fixtureRoot, 0o755); err != nil {
		return nil, err
	}
	for _, c := range cases {
		item := BundleCase{
			ID:          c.ID,
			Kind:        c.Kind,
			Prompt:      c.Prompt,
			Repeat:      c.Repeat,
			Limits:      BundleLimits{TimeoutSeconds: int(c.Limits.Timeout.Duration / time.Second), MaxTurns: c.Limits.MaxTurns},
			Policy:      c.Policy,
			ContentHash: c.ContentHash,
		}
		if c.FixtureDir != "" {
			rel := filepath.ToSlash(filepath.Join("fixtures", filepath.FromSlash(c.ID)))
			if err := copyTree(c.FixtureDir, filepath.Join(outDir, filepath.FromSlash(rel))); err != nil {
				return nil, fmt.Errorf("copy fixture %s: %w", c.ID, err)
			}
			item.Fixture = rel
		}
		bundle.Cases = append(bundle.Cases, item)
	}
	bundleID, err := bundleDigest(bundle)
	if err != nil {
		return nil, err
	}
	bundle.BundleID = bundleID
	if err := writeJSON(filepath.Join(outDir, "bundle.json"), bundle); err != nil {
		return nil, err
	}
	return bundle, nil
}

// LoadAgentBundle 读取并校验 Agent 专用任务包。
func LoadAgentBundle(dir string) (*AgentBundle, []Case, error) {
	path := filepath.Join(dir, "bundle.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var bundle AgentBundle
	if decodeErr := dec.Decode(&bundle); decodeErr != nil {
		return nil, nil, fmt.Errorf("parse bundle: %w", decodeErr)
	}
	if bundle.SchemaVersion != 1 {
		return nil, nil, fmt.Errorf("unsupported bundle schemaVersion %d", bundle.SchemaVersion)
	}
	expected, err := bundleDigest(&bundle)
	if err != nil {
		return nil, nil, err
	}
	if bundle.BundleID != expected {
		return nil, nil, fmt.Errorf("bundle digest mismatch: got %s want %s", bundle.BundleID, expected)
	}
	if bundle.RunID == "" || !modelIDPattern.MatchString(bundle.RunID) {
		return nil, nil, fmt.Errorf("invalid bundle runID %q", bundle.RunID)
	}
	if len(bundle.Models) == 0 {
		return nil, nil, errors.New("bundle has no models")
	}
	seenModels := make(map[string]bool, len(bundle.Models))
	for _, model := range bundle.Models {
		if err := validateModelRef(model); err != nil {
			return nil, nil, err
		}
		if model.Preset == "" {
			return nil, nil, fmt.Errorf("bundle model %q has empty preset", model.ModelID)
		}
		if seenModels[model.ModelID] {
			return nil, nil, fmt.Errorf("duplicate bundle model %q", model.ModelID)
		}
		seenModels[model.ModelID] = true
	}
	seenCases := make(map[string]bool, len(bundle.Cases))
	cases := make([]Case, 0, len(bundle.Cases))
	for _, item := range bundle.Cases {
		if item.ID == "" || seenCases[item.ID] {
			return nil, nil, fmt.Errorf("invalid or duplicate bundle case %q", item.ID)
		}
		seenCases[item.ID] = true
		if item.Repeat < 1 || item.Limits.TimeoutSeconds <= 0 || item.Limits.MaxTurns <= 0 {
			return nil, nil, fmt.Errorf("bundle case %q has invalid limits", item.ID)
		}
		fixtureDir := ""
		if item.Fixture != "" {
			abs := filepath.Join(dir, filepath.FromSlash(item.Fixture))
			if !pathInside(dir, abs) {
				return nil, nil, fmt.Errorf("bundle case %q fixture escapes bundle", item.ID)
			}
			info, err := os.Stat(abs)
			if err != nil || !info.IsDir() {
				return nil, nil, fmt.Errorf("bundle case %q fixture is missing", item.ID)
			}
			fixtureDir = abs
		}
		cases = append(cases, Case{
			ID:          item.ID,
			Kind:        item.Kind,
			Prompt:      item.Prompt,
			Repeat:      item.Repeat,
			Limits:      Limits{Timeout: Duration{Duration: time.Duration(item.Limits.TimeoutSeconds) * time.Second}, MaxTurns: item.Limits.MaxTurns},
			Policy:      item.Policy,
			ContentHash: item.ContentHash,
			FixtureDir:  fixtureDir,
		})
	}
	return &bundle, cases, nil
}

// ValidateBundleAgainstCases 在宿主机确认任务包与完整任务集严格一致。
func ValidateBundleAgainstCases(bundle *AgentBundle, cases []Case) error {
	if bundle == nil {
		return errors.New("bundle is nil")
	}
	if len(bundle.Cases) != len(cases) {
		return fmt.Errorf("bundle has %d cases, full set has %d", len(bundle.Cases), len(cases))
	}
	byID := make(map[string]Case, len(cases))
	for _, c := range cases {
		byID[c.ID] = c
	}
	for _, item := range bundle.Cases {
		c, ok := byID[item.ID]
		if !ok {
			return fmt.Errorf("bundle case %q not found in full set", item.ID)
		}
		if item.ContentHash != c.ContentHash {
			return fmt.Errorf("bundle case %q content hash mismatch", item.ID)
		}
	}
	return nil
}

// bundleDigest 计算包内容摘要；RunID 仍作为本次运行的稳定主键。
func bundleDigest(bundle *AgentBundle) (string, error) {
	clone := *bundle
	clone.BundleID = ""
	data, err := json.Marshal(clone)
	if err != nil {
		return "", fmt.Errorf("marshal bundle digest: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// ensureEmptyDir 创建目录并要求其为空，避免覆盖已有产物。
func ensureEmptyDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("bundle dir is required")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.MkdirAll(dir, 0o755)
		}
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("bundle dir %q is not empty", dir)
	}
	return nil
}
