package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"zoomClient/skills"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func startupSkillJSONFragment(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil || len(encoded) < 2 {
		return value
	}
	return string(encoded[1 : len(encoded)-1])
}

func TestLoadStartupSkillRegistrySanitizesFailureLogs(t *testing.T) {
	badDir := filepath.Join(t.TempDir(), "invalid\x00skills")
	_, rawErr := skills.NewSkillRegistryMulti([]string{badDir})
	if rawErr == nil {
		t.Fatal("invalid configured skill directory unexpectedly loaded")
	}

	var captured bytes.Buffer
	encoder := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
	log := zap.New(
		zapcore.NewCore(
			encoder,
			zapcore.AddSync(&captured),
			zapcore.DebugLevel,
		),
	)
	registry := loadStartupSkillRegistry(log, []string{badDir})
	if registry == nil || registry.Count() != 0 {
		t.Fatalf("fallback registry = %#v, want non-nil empty registry", registry)
	}
	if err := log.Sync(); err != nil {
		t.Fatalf("sync captured log: %v", err)
	}

	logged := captured.String()
	if strings.TrimSpace(logged) == "" {
		t.Fatal("skill load failure emitted no warning")
	}
	if strings.Count(strings.TrimSpace(logged), "\n") != 0 {
		t.Fatalf("skill load failure emitted multiple log lines: %q", logged)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(logged)), &entry); err != nil {
		t.Fatalf("decode warning log: %v\n%s", err, logged)
	}
	if entry["level"] != "warn" {
		t.Fatalf("warning level = %v, want warn", entry["level"])
	}
	if entry["msg"] != "skill load failed" {
		t.Fatalf("warning message = %v, want fixed message", entry["msg"])
	}
	if entry["category"] != startupSkillLoadFailedCategory {
		t.Fatalf(
			"warning category = %v, want %q",
			entry["category"],
			startupSkillLoadFailedCategory,
		)
	}
	if _, exists := entry["error"]; exists {
		t.Fatalf("warning retained an error field: %s", logged)
	}

	forbidden := []string{
		badDir,
		startupSkillJSONFragment(badDir),
		rawErr.Error(),
		startupSkillJSONFragment(rawErr.Error()),
	}
	for _, value := range forbidden {
		if value != "" && strings.Contains(logged, value) {
			t.Fatalf("skill load warning leaked %q: %s", value, logged)
		}
	}

	nilLoggerRegistry := loadStartupSkillRegistry(
		nil,
		[]string{filepath.Join(t.TempDir(), "invalid\x00skills")},
	)
	if nilLoggerRegistry == nil || nilLoggerRegistry.Count() != 0 {
		t.Fatalf(
			"nil-logger fallback registry = %#v, want non-nil empty registry",
			nilLoggerRegistry,
		)
	}
}
