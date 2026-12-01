// 凭据解析测试：覆盖 ${VAR} 展开、来源优先级与保存回写占位符行为。
package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withTempHome 把用户主目录临时指向 t.TempDir()，用于隔离凭据文件。
func withTempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows 下 os.UserHomeDir 读取 USERPROFILE
	return home
}

// writeCredentials 在临时主目录写入凭据文件。
func writeCredentials(t *testing.T, home, content string) {
	t.Helper()
	dir := filepath.Join(home, ".zoomclient")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir credentials dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "credentials.yaml"), []byte(content), 0o600); err != nil {
		t.Fatalf("write credentials: %v", err)
	}
}

func TestExpandSecrets_EnvWins(t *testing.T) {
	home := withTempHome(t)
	writeCredentials(t, home, "refs:\n  TEST_KEY: from-file\n")
	t.Setenv("TEST_KEY", "from-env")

	if got := expandSecrets("${TEST_KEY}", loadCredentialRefs()); got != "from-env" {
		t.Fatalf("env should take precedence, got %q", got)
	}
}

func TestExpandSecrets_FallbackToCredentialsFile(t *testing.T) {
	withTempHome(t)
	// 使用不会存在于环境中的变量名，确保命中凭据文件分支
	os.Unsetenv("ONLY_IN_FILE_KEY")
	writeCredentials(t, os.Getenv("USERPROFILE"), "refs:\n  ONLY_IN_FILE_KEY: file-secret\n")

	if got := expandSecrets("${ONLY_IN_FILE_KEY}", loadCredentialRefs()); got != "file-secret" {
		t.Fatalf("expected value from credentials file, got %q", got)
	}
}

func TestExpandSecrets_UnresolvedKeepsPlaceholder(t *testing.T) {
	withTempHome(t)
	os.Unsetenv("MISSING_KEY")
	if got := expandSecrets("${MISSING_KEY}", loadCredentialRefs()); got != "${MISSING_KEY}" {
		t.Fatalf("unresolved placeholder must be preserved, got %q", got)
	}
}

func TestExpandSecrets_PlainTextUnchanged(t *testing.T) {
	if got := expandSecrets("sk-plain", nil); got != "sk-plain" {
		t.Fatalf("plain string must be returned as-is, got %q", got)
	}
	if got := expandSecrets("", nil); got != "" {
		t.Fatalf("empty string must stay empty, got %q", got)
	}
}

// TestRegistry_ExpandsOnLoadAndKeepsPlaceholderOnSave 验证核心不变量
func TestRegistry_ExpandsOnLoadAndKeepsPlaceholderOnSave(t *testing.T) {
	home := withTempHome(t)
	os.Unsetenv("ROUNDTRIP_KEY")
	writeCredentials(t, home, "refs:\n  ROUNDTRIP_KEY: real-secret\n")

	fp := filepath.Join(t.TempDir(), "models.yaml")
	origin := "models:\n  - name: p1\n    type: openai\n    base_url: http://x\n    api_key: ${ROUNDTRIP_KEY}\n    model_name: m1\n"
	if err := os.WriteFile(fp, []byte(origin), 0o644); err != nil {
		t.Fatalf("seed models.yaml: %v", err)
	}

	r := NewRegistry(fp)
	got := r.Get("p1")
	if got == nil {
		t.Fatal("expected preset p1 loaded")
	}
	if got.APIKey != "real-secret" {
		t.Fatalf("in-memory api key should be expanded, got %q", got.APIKey)
	}

	// 触发一次保存（添加另一个预设）
	r.Add(&Preset{Name: "p2", Type: "ollama", BaseURL: "http://y", ModelName: "m2"})

	raw, err := os.ReadFile(fp)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "real-secret") {
		t.Fatalf("plaintext secret leaked to models.yaml:\n%s", text)
	}
	if !strings.Contains(text, "${ROUNDTRIP_KEY}") {
		t.Fatalf("placeholder should be preserved on save:\n%s", text)
	}
}

// TestRegistry_NewPresetStoresGivenKey 验证运行时新增的预设按传入值保存
func TestRegistry_NewPresetStoresGivenKey(t *testing.T) {
	withTempHome(t)
	fp := filepath.Join(t.TempDir(), "models.yaml")
	r := NewRegistry(fp)
	r.Add(&Preset{Name: "n", Type: "openai", APIKey: "sk-direct", ModelName: "m"})

	r2 := NewRegistry(fp)
	if got := r2.Get("n"); got == nil || got.APIKey != "sk-direct" {
		t.Fatalf("expected direct key persisted, got %+v", got)
	}
}

// TestAdd_PlaceholderExpandedInMemory 验证运行时通过 /setmode 传入 ${VAR}时，内存持有真实密钥、文件保留占位符。
func TestAdd_PlaceholderExpandedInMemory(t *testing.T) {
	home := withTempHome(t)
	os.Unsetenv("RUNTIME_KEY")
	writeCredentials(t, home, "refs:\n  RUNTIME_KEY: runtime-secret\n")

	fp := filepath.Join(t.TempDir(), "models.yaml")
	r := NewRegistry(fp)
	r.Add(&Preset{Name: "rt", Type: "openai", APIKey: "${RUNTIME_KEY}", ModelName: "m"})

	if got := r.Get("rt").APIKey; got != "runtime-secret" {
		t.Fatalf("in-memory key should be expanded, got %q", got)
	}
	raw, err := os.ReadFile(fp)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !strings.Contains(string(raw), "${RUNTIME_KEY}") {
		t.Fatalf("file should keep placeholder:\n%s", raw)
	}
}
