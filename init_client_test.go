package main

// initClient 相关测试：验证按预设名解析客户端、以及各类配置缺失时的报错文案。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zoomClient/model"
)

// newTestRegistry 在临时目录创建注册表并写入指定预设。
func newTestRegistry(t *testing.T, presets ...*model.Preset) *model.Registry {
	t.Helper()
	reg := model.NewRegistry(filepath.Join(t.TempDir(), "models.yaml"))
	for _, p := range presets {
		reg.Add(p)
	}
	return reg
}

// TestResolveClient_SelectsNamedPreset 验证 -m 选中的预设被正确构建。
func TestResolveClient_SelectsNamedPreset(t *testing.T) {
	reg := newTestRegistry(t,
		&model.Preset{Name: "openai", Type: "openai", BaseURL: "http://a", APIKey: "k", ModelName: "m1"},
		&model.Preset{Name: "ollama", Type: "ollama", BaseURL: "http://b", ModelName: "m2"},
	)

	client, modelname, err := resolveClient(reg, "ollama")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client == nil {
		t.Fatal("client should not be nil")
	}
	if modelname != "m2" {
		t.Fatalf("modelname = %q, want m2", modelname)
	}
}

// TestResolveClient_EmptyRegistry 覆盖无任何预设的情况。
func TestResolveClient_EmptyRegistry(t *testing.T) {
	reg := model.NewRegistry(filepath.Join(t.TempDir(), "none.yaml"))
	_, _, err := resolveClient(reg, "openai")
	if err == nil || !strings.Contains(err.Error(), "no model presets") {
		t.Fatalf("expected 'no model presets' error, got %v", err)
	}
}

// TestResolveClient_UnknownPreset 覆盖 -m 指定了不存在的预设。
func TestResolveClient_UnknownPreset(t *testing.T) {
	reg := newTestRegistry(t,
		&model.Preset{Name: "openai", Type: "openai", APIKey: "k", ModelName: "m"},
	)
	_, _, err := resolveClient(reg, "missing")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected 'not found' error, got %v", err)
	}
	// 报错应列出可用预设，便于用户纠正
	if !strings.Contains(err.Error(), "openai") {
		t.Fatalf("error should list available presets, got %v", err)
	}
}

// TestResolveClient_MissingKey 非 ollama 后端缺密钥时必须报错。
func TestResolveClient_MissingKey(t *testing.T) {
	reg := newTestRegistry(t,
		&model.Preset{Name: "openai", Type: "openai", BaseURL: "http://a", ModelName: "m"},
	)
	_, _, err := resolveClient(reg, "openai")
	if err == nil || !strings.Contains(err.Error(), "missing api_key") {
		t.Fatalf("expected 'missing api_key' error, got %v", err)
	}
}

// TestResolveClient_OllamaNoKeyOK ollama 无需密钥，不应报错。
func TestResolveClient_OllamaNoKeyOK(t *testing.T) {
	reg := newTestRegistry(t,
		&model.Preset{Name: "ollama", Type: "ollama", BaseURL: "http://b", ModelName: "m"},
	)
	if _, _, err := resolveClient(reg, "ollama"); err != nil {
		t.Fatalf("ollama should not require key, got %v", err)
	}
}

// TestResolveClient_MissingModelName 缺 model_name 必须报错。
func TestResolveClient_MissingModelName(t *testing.T) {
	reg := newTestRegistry(t,
		&model.Preset{Name: "openai", Type: "openai", APIKey: "k"},
	)
	_, _, err := resolveClient(reg, "openai")
	if err == nil || !strings.Contains(err.Error(), "missing model_name") {
		t.Fatalf("expected 'missing model_name' error, got %v", err)
	}
}

// TestResolveClient_LoadsFromFile 端到端验证：从 models.yaml 文件加载后按名解析。
func TestResolveClient_LoadsFromFile(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "models.yaml")
	const content = "models:\n  - name: deepseek\n    type: openai\n    base_url: http://x\n    api_key: k\n    model_name: ds\n"
	if err := os.WriteFile(fp, []byte(content), 0o644); err != nil {
		t.Fatalf("seed models.yaml: %v", err)
	}

	reg := model.NewRegistry(fp)
	client, modelname, err := resolveClient(reg, "deepseek")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client == nil || modelname != "ds" {
		t.Fatalf("got client=%v model=%q", client, modelname)
	}
}
