package evolutionruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"zoomClient/evolution"
	"zoomClient/model"
	"zoomClient/permission"
	"zoomClient/prompt"
	"zoomClient/skills"
	"zoomClient/tools"
)

type runtimeTestTool struct {
	name        string
	description string
	parameters  map[string]interface{}
}

func (t runtimeTestTool) Name() string {
	return t.name
}

func (t runtimeTestTool) Description() string {
	return t.description
}

func (t runtimeTestTool) Parameters() map[string]interface{} {
	return t.parameters
}

func (t runtimeTestTool) Call(
	map[string]interface{},
	*tools.ToolContext,
) tools.ToolResult {
	return tools.ToolResult{Ok: true}
}

type runtimeTestPermissionRule struct {
	Tool     string `json:"tool"`
	Behavior string `json:"behavior"`
	Path     string `json:"path"`
	Content  string `json:"content"`
}

type runtimeTestPermissionPolicy struct {
	Mode  string                      `json:"mode"`
	Allow []runtimeTestPermissionRule `json:"allow"`
	Deny  []runtimeTestPermissionRule `json:"deny"`
}

func TestBaseAssetSourceLoadBaseAssetsReturnsExpectedSnapshot(t *testing.T) {
	skillRoot := t.TempDir()
	alphaRaw := []byte(runtimeTestSkillContent(
		"alpha",
		"Apply the alpha verification checklist.",
	))
	betaRaw := []byte(runtimeTestSkillContent(
		"beta",
		"Apply the beta verification checklist.",
	))
	runtimeTestWriteSkillFile(t, skillRoot, "beta", betaRaw)
	runtimeTestWriteSkillFile(t, skillRoot, "alpha", alphaRaw)

	skillRegistry, err := skills.NewSkillRegistry(skillRoot)
	if err != nil {
		t.Fatalf("skills.NewSkillRegistry: %v", err)
	}

	parameters := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"path": map[string]interface{}{"type": "string"},
		},
		"required": []string{"path"},
	}
	testTool := runtimeTestTool{
		name:        "read_file",
		description: "Read a file from the workspace.",
		parameters:  parameters,
	}
	toolRegistry := tools.NewToolRegister()
	toolRegistry.Register(testTool)

	permitManager := permission.NewManager(
		permission.ModeAuto,
		[]permission.Rule{
			{
				Tool:     "web_fetch",
				Behavior: permission.BehaviorDeny,
				Content:  `{"Authorization":"Bearer deny-secret"}`,
			},
			{
				Tool:     "read_file",
				Behavior: permission.BehaviorDeny,
				Path:     "/secret",
				Content:  "blocked",
			},
		},
		[]permission.Rule{
			{
				Tool:     "web_fetch",
				Behavior: permission.BehaviorAllow,
				Path:     "/api",
			},
			{
				Tool:     "read_file",
				Behavior: permission.BehaviorAllow,
				Path:     "/public",
			},
		},
		nil,
	)
	preset := &model.Preset{
		Name:      "primary",
		Type:      "openai",
		ModelName: "test-model",
		BaseURL:   "https://user:url-secret@api.example.com/v1?api_key=query-secret#fragment",
		APIKey:    "sk-model-secret",
	}

	source := &BaseAssetSource{
		SkillRegistry: skillRegistry,
		ToolRegistry:  toolRegistry,
		PermitManager: permitManager,
		Preset:        preset,
	}
	snapshot, err := source.LoadBaseAssets(context.Background())
	if err != nil {
		t.Fatalf("LoadBaseAssets: %v", err)
	}

	skillHasher := sha256.New()
	_, _ = skillHasher.Write([]byte("alpha"))
	_, _ = skillHasher.Write([]byte{0})
	_, _ = skillHasher.Write(alphaRaw)
	_, _ = skillHasher.Write([]byte("beta"))
	_, _ = skillHasher.Write([]byte{0})
	_, _ = skillHasher.Write(betaRaw)
	alphaSum := sha256.Sum256(alphaRaw)
	betaSum := sha256.Sum256(betaRaw)
	expectedAssets := []evolution.PublicAssetInfo{
		{
			Kind:   "skill",
			Name:   "alpha",
			SHA256: hex.EncodeToString(alphaSum[:]),
			Size:   len(alphaRaw),
		},
		{
			Kind:   "skill",
			Name:   "beta",
			SHA256: hex.EncodeToString(betaSum[:]),
			Size:   len(betaRaw),
		},
	}

	toolInput, err := json.Marshal(struct {
		Name        string                 `json:"name"`
		Description string                 `json:"description"`
		Parameters  map[string]interface{} `json:"parameters"`
	}{
		Name:        testTool.name,
		Description: testTool.description,
		Parameters:  testTool.parameters,
	})
	if err != nil {
		t.Fatalf("marshal expected tool schema: %v", err)
	}

	permissionInput, err := json.Marshal(runtimeTestPermissionPolicy{
		Mode: string(permission.ModeAuto),
		Allow: []runtimeTestPermissionRule{
			{
				Tool:     "read_file",
				Behavior: string(permission.BehaviorAllow),
				Path:     "/public",
			},
			{
				Tool:     "web_fetch",
				Behavior: string(permission.BehaviorAllow),
				Path:     "/api",
			},
		},
		Deny: []runtimeTestPermissionRule{
			{
				Tool:     "read_file",
				Behavior: string(permission.BehaviorDeny),
				Path:     "/secret",
				Content:  "blocked",
			},
			{
				Tool:     "web_fetch",
				Behavior: string(permission.BehaviorDeny),
				Content:  `{"Authorization":"Bearer [REDACTED]"}`,
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal expected permission policy: %v", err)
	}

	modelInput, err := json.Marshal(struct {
		Name      string `json:"name"`
		Type      string `json:"type"`
		ModelName string `json:"model_name"`
		BaseURL   string `json:"base_url"`
	}{
		Name:      preset.Name,
		Type:      preset.Type,
		ModelName: preset.ModelName,
		BaseURL:   "https://api.example.com/v1",
	})
	if err != nil {
		t.Fatalf("marshal expected model identity: %v", err)
	}

	expected := evolution.BaseFingerprint{
		BasePromptSHA256:       prompt.BasePromptHash(),
		BaseSkillsSHA256:       hex.EncodeToString(skillHasher.Sum(nil)),
		ToolSchemaSHA256:       runtimeTestSHA256(toolInput),
		PermissionPolicySHA256: runtimeTestSHA256(permissionInput),
		ModelIdentitySHA256:    runtimeTestSHA256(modelInput),
		RuntimeSchemaSHA256:    RuntimeSchemaSHA256,
	}
	if snapshot.Fingerprint != expected {
		t.Fatalf(
			"fingerprint = %#v, want %#v",
			snapshot.Fingerprint,
			expected,
		)
	}
	if !reflect.DeepEqual(snapshot.Assets, expectedAssets) {
		t.Fatalf("assets = %#v, want %#v", snapshot.Assets, expectedAssets)
	}
	if RuntimeSchemaSHA256 != "23ec46b4c624721c856806a89e366f5c57fd00b6acbfe19a6017d464bd531cd3" {
		t.Fatalf("RuntimeSchemaSHA256 = %q", RuntimeSchemaSHA256)
	}
}

func TestBuildBaseFingerprintToolSchemaIsDeterministicAndSetSensitive(t *testing.T) {
	skillRegistry, err := skills.NewSkillRegistry(t.TempDir())
	if err != nil {
		t.Fatalf("skills.NewSkillRegistry: %v", err)
	}
	permitManager := permission.NewManager(permission.ModeDefault, nil, nil, nil)
	preset := &model.Preset{
		Name:      "primary",
		Type:      "openai",
		ModelName: "test-model",
		BaseURL:   "https://api.example.com/v1",
	}

	toolA := runtimeTestTool{
		name:        "alpha_tool",
		description: "Alpha tool.",
		parameters: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"value": map[string]interface{}{"type": "string"},
			},
		},
	}
	toolB := runtimeTestTool{
		name:        "beta_tool",
		description: "Beta tool.",
		parameters: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"count": map[string]interface{}{"type": "integer"},
			},
		},
	}
	toolC := runtimeTestTool{
		name:        "gamma_tool",
		description: "Gamma tool.",
		parameters:  map[string]interface{}{"type": "object"},
	}

	register := func(items ...runtimeTestTool) *tools.ToolRegister {
		registry := tools.NewToolRegister()
		for _, item := range items {
			registry.Register(item)
		}
		return registry
	}

	first, _, err := BuildBaseFingerprint(
		context.Background(),
		skillRegistry,
		register(toolA, toolB),
		permitManager,
		preset,
	)
	if err != nil {
		t.Fatalf("BuildBaseFingerprint(first): %v", err)
	}
	reordered, _, err := BuildBaseFingerprint(
		context.Background(),
		skillRegistry,
		register(toolB, toolA),
		permitManager,
		preset,
	)
	if err != nil {
		t.Fatalf("BuildBaseFingerprint(reordered): %v", err)
	}
	expanded, _, err := BuildBaseFingerprint(
		context.Background(),
		skillRegistry,
		register(toolA, toolB, toolC),
		permitManager,
		preset,
	)
	if err != nil {
		t.Fatalf("BuildBaseFingerprint(expanded): %v", err)
	}

	if first.ToolSchemaSHA256 != reordered.ToolSchemaSHA256 {
		t.Fatalf(
			"tool schema hash depends on registry order: %q != %q",
			first.ToolSchemaSHA256,
			reordered.ToolSchemaSHA256,
		)
	}
	if first.ToolSchemaSHA256 == expanded.ToolSchemaSHA256 {
		t.Fatalf(
			"tool schema hash did not change when tool set changed: %q",
			first.ToolSchemaSHA256,
		)
	}
}

func TestRedactPermissionCredentialValuesRetainsAuthScheme(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "bearer",
			input: `{"Authorization":"Bearer alpha-secret-marker"}`,
			want:  `{"Authorization":"Bearer [REDACTED]"}`,
		},
		{
			name:  "basic",
			input: `{"Authorization":"Basic alpha-secret-marker"}`,
			want:  `{"Authorization":"Basic [REDACTED]"}`,
		},
		{
			name:  "token",
			input: `{"Authorization":"Token alpha-secret-marker"}`,
			want:  `{"Authorization":"Token [REDACTED]"}`,
		},
		{
			name:  "no scheme",
			input: `{"Authorization":"alpha-secret-marker"}`,
			want:  `{"Authorization":"[REDACTED]"}`,
		},
	}
	outputs := make(map[string]string, len(cases))
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := RedactPermissionCredentialValues(testCase.input)
			if got != testCase.want {
				t.Fatalf("redacted = %q, want %q", got, testCase.want)
			}
			if strings.Contains(strings.ToLower(got), "alpha-secret-marker") {
				t.Fatalf("redacted value leaked credential: %q", got)
			}
			outputs[testCase.name] = got
		})
	}
	if outputs["bearer"] == outputs["basic"] ||
		outputs["bearer"] == outputs["token"] ||
		outputs["basic"] == outputs["token"] {
		t.Fatalf("authentication schemes were not retained: %#v", outputs)
	}

	policyHash := func(content string) string {
		manager := permission.NewManager(
			permission.ModeAuto,
			[]permission.Rule{{
				Tool:     "web_fetch",
				Behavior: permission.BehaviorDeny,
				Content:  content,
			}},
			nil,
			nil,
		)
		hash, err := PermissionPolicySHA256(manager)
		if err != nil {
			t.Fatalf("PermissionPolicySHA256: %v", err)
		}
		return hash
	}
	bearerHash := policyHash(`{"Authorization":"Bearer alpha-secret-marker"}`)
	rotatedBearerHash := policyHash(`{"Authorization":"Bearer beta-secret-marker"}`)
	basicHash := policyHash(`{"Authorization":"Basic alpha-secret-marker"}`)
	if bearerHash != rotatedBearerHash {
		t.Fatalf(
			"credential rotation changed policy hash: %q != %q",
			bearerHash,
			rotatedBearerHash,
		)
	}
	if bearerHash == basicHash {
		t.Fatalf("different authentication schemes produced one policy hash %q", bearerHash)
	}
}

func runtimeTestSkillContent(name, body string) string {
	return fmt.Sprintf(
		"---\nname: %s\ndescription: Deterministic checklist helper\n---\n# Instructions\n%s\n",
		name,
		body,
	)
}

func runtimeTestWriteSkillFile(
	t *testing.T,
	root string,
	name string,
	raw []byte,
) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create skill dir %q: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), raw, 0o600); err != nil {
		t.Fatalf("write skill %q: %v", name, err)
	}
}

func runtimeTestSHA256(encoded []byte) string {
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
