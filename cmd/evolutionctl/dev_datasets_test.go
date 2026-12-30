package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"zoomClient/evolution"
)

const (
	devDatasetTestID      = "dev-evolve"
	devDatasetTestVersion = "v1"
)

func TestDevDatasetSourceLoadsCanonicalSnapshot(t *testing.T) {
	root := t.TempDir()
	firstCase := devDatasetTestCase(
		"case-001",
		"coding",
		"Fix parser edge cases.",
		[]string{"TestParser"},
		nil,
	)
	secondCase := devDatasetTestCase(
		"case-002",
		"triage",
		"Classify the failure.",
		nil,
		[]string{"beta"},
	)
	manifest := devDatasetTestManifest([]map[string]any{
		secondCase,
		firstCase,
	})
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	devDatasetTestWriteManifest(
		t,
		root,
		data,
	)

	source := newDevDatasetSource(root)
	snapshot, err := source.LoadDevDataset(
		context.Background(),
		devDatasetTestID,
		devDatasetTestVersion,
	)
	if err != nil {
		t.Fatalf("LoadDevDataset() error = %v", err)
	}
	expectedCanonical := `{"manifest_version":1,"id":"dev-evolve","version":"v1","role":"dev","case_count":2,"cases":[{"case_id":"case-001","task_class":"coding","public_task":"Fix parser edge cases.","public_test_names":["TestParser"],"failure_codes":[]},{"case_id":"case-002","task_class":"triage","public_task":"Classify the failure.","public_test_names":[],"failure_codes":["beta"]}]}`
	expectedHash := devDatasetTestHash([]byte(expectedCanonical))
	expected := evolution.DevDatasetSnapshot{
		Ref: evolution.DatasetRef{
			ID:        devDatasetTestID,
			Version:   devDatasetTestVersion,
			Role:      evolution.DatasetDev,
			SHA256:    expectedHash,
			CaseCount: 2,
		},
		Cases: []evolution.DevCaseView{
			{
				CaseID:          "case-001",
				TaskClass:       "coding",
				PublicTask:      "Fix parser edge cases.",
				PublicTestNames: []string{"TestParser"},
				FailureCodes:    []string{},
			},
			{
				CaseID:          "case-002",
				TaskClass:       "triage",
				PublicTask:      "Classify the failure.",
				PublicTestNames: []string{},
				FailureCodes:    []string{"beta"},
			},
		},
	}
	if !reflect.DeepEqual(snapshot, expected) {
		t.Fatalf("snapshot = %#v, want %#v", snapshot, expected)
	}
	if snapshot.Cases[0].FailureCodes == nil ||
		snapshot.Cases[1].PublicTestNames == nil {
		t.Fatal("nil string list was not normalized to an empty slice")
	}

	reordered := devDatasetTestManifest([]map[string]any{
		firstCase,
		secondCase,
	})
	reorderedData, err := json.Marshal(reordered)
	if err != nil {
		t.Fatalf("marshal reordered manifest: %v", err)
	}
	devDatasetTestWriteManifest(
		t,
		root,
		reorderedData,
	)
	reloaded, err := source.LoadDevDataset(
		context.Background(),
		devDatasetTestID,
		devDatasetTestVersion,
	)
	if err != nil {
		t.Fatalf("LoadDevDataset() reordered error = %v", err)
	}
	if !reflect.DeepEqual(reloaded, snapshot) {
		t.Fatalf("reordered snapshot = %#v, want %#v", reloaded, snapshot)
	}
	if runtime.GOOS == "windows" {
		aliased, aliasErr := newDevDatasetSource(strings.ToUpper(root)).LoadDevDataset(
			context.Background(),
			devDatasetTestID,
			devDatasetTestVersion,
		)
		if aliasErr != nil {
			t.Fatalf("LoadDevDataset() case-folded root error = %v", aliasErr)
		}
		if !reflect.DeepEqual(aliased, snapshot) {
			t.Fatalf("case-folded root snapshot = %#v, want %#v", aliased, snapshot)
		}
	}
}

func TestDevDatasetSourceRejectsInvalidManifestReferences(t *testing.T) {
	mutators := map[string]func(map[string]any){
		"mismatched id": func(manifest map[string]any) {
			manifest["id"] = "other-dataset"
		},
		"mismatched version": func(manifest map[string]any) {
			manifest["version"] = "v2"
		},
		"wrong role": func(manifest map[string]any) {
			manifest["role"] = "promo"
		},
		"wrong manifest version": func(manifest map[string]any) {
			manifest["manifest_version"] = 2
		},
		"case count mismatch": func(manifest map[string]any) {
			manifest["case_count"] = 1
		},
		"duplicate case id": func(manifest map[string]any) {
			cases, ok := manifest["cases"].([]map[string]any)
			if !ok || len(cases) < 2 {
				panic("dev dataset test manifest must contain two cases")
			}
			cases[1]["case_id"] = cases[0]["case_id"]
		},
		"zero cases": func(manifest map[string]any) {
			manifest["case_count"] = 0
			manifest["cases"] = []map[string]any{}
		},
	}

	for name, mutate := range mutators {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			manifest := devDatasetTestDefaultManifest()
			mutate(manifest)
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatalf("marshal manifest: %v", err)
			}
			devDatasetTestWriteManifest(
				t,
				root,
				data,
			)

			_, err = newDevDatasetSource(root).LoadDevDataset(
				context.Background(),
				devDatasetTestID,
				devDatasetTestVersion,
			)
			devDatasetTestAssertFixed(
				t,
				err,
				evolution.ErrInvalidCandidate,
				root,
			)
		})
	}
}

func TestDevDatasetSourceRejectsUnsafePathComponentsBeforeIO(t *testing.T) {
	root := filepath.Join(t.TempDir(), "must-not-be-opened")
	invalid := []string{
		"..",
		".",
		"../escape",
		"id/child",
		`id\child`,
		"/absolute",
		`C:\absolute`,
		"dev:stream",
		"trailing.",
		"CON",
		"nul.json",
		"bad\x00id",
		"bad\nid",
		strings.Repeat("a", maxDevDatasetIdentifierBytes+1),
		string([]byte{'a', 0xff}),
	}
	for _, value := range invalid {
		t.Run(fmt.Sprintf("id %q", value), func(t *testing.T) {
			_, err := newDevDatasetSource(root).LoadDevDataset(
				context.Background(),
				value,
				devDatasetTestVersion,
			)
			devDatasetTestAssertFixed(
				t,
				err,
				evolution.ErrInvalidConfig,
				root,
				value,
			)
		})
		t.Run(fmt.Sprintf("version %q", value), func(t *testing.T) {
			_, err := newDevDatasetSource(root).LoadDevDataset(
				context.Background(),
				devDatasetTestID,
				value,
			)
			devDatasetTestAssertFixed(
				t,
				err,
				evolution.ErrInvalidConfig,
				root,
				value,
			)
		})
	}
}

func TestDevDatasetSourceRejectsSymlinkAndNonRegularPaths(t *testing.T) {
	t.Run("symlinked intermediate directory", func(t *testing.T) {
		root := t.TempDir()
		base := filepath.Join(
			root,
			"controlled-evolution",
			"datasets",
			devDatasetTestID,
		)
		if err := os.MkdirAll(base, 0o700); err != nil {
			t.Fatalf("mkdir dataset base: %v", err)
		}
		externalRoot := t.TempDir()
		devDatasetTestWriteManifest(
			t,
			externalRoot,
			devDatasetTestDefaultJSON(t),
		)
		externalVersion := filepath.Join(
			externalRoot,
			"controlled-evolution",
			"datasets",
			devDatasetTestID,
			devDatasetTestVersion,
		)
		devDatasetTestDirectoryLink(
			t,
			externalVersion,
			filepath.Join(base, devDatasetTestVersion),
		)

		_, err := newDevDatasetSource(root).LoadDevDataset(
			context.Background(),
			devDatasetTestID,
			devDatasetTestVersion,
		)
		devDatasetTestAssertFixed(
			t,
			err,
			evolution.ErrInvalidConfig,
			root,
			externalVersion,
		)
	})

	t.Run("symlinked manifest", func(t *testing.T) {
		root := t.TempDir()
		versionDir := filepath.Dir(
			devDatasetTestManifestPath(root),
		)
		if err := os.MkdirAll(versionDir, 0o700); err != nil {
			t.Fatalf("mkdir version dir: %v", err)
		}
		externalManifest := filepath.Join(
			t.TempDir(),
			"external-manifest",
		)
		if err := os.MkdirAll(externalManifest, 0o700); err != nil {
			t.Fatalf("mkdir external manifest: %v", err)
		}
		devDatasetTestDirectoryLink(
			t,
			externalManifest,
			filepath.Join(versionDir, "manifest.json"),
		)

		_, err := newDevDatasetSource(root).LoadDevDataset(
			context.Background(),
			devDatasetTestID,
			devDatasetTestVersion,
		)
		devDatasetTestAssertFixed(
			t,
			err,
			evolution.ErrInvalidConfig,
			root,
			externalManifest,
		)
	})

	t.Run("non-regular manifest directory", func(t *testing.T) {
		root := t.TempDir()
		manifestPath := devDatasetTestManifestPath(root)
		if err := os.MkdirAll(manifestPath, 0o700); err != nil {
			t.Fatalf("mkdir manifest directory: %v", err)
		}
		_, err := newDevDatasetSource(root).LoadDevDataset(
			context.Background(),
			devDatasetTestID,
			devDatasetTestVersion,
		)
		devDatasetTestAssertFixed(
			t,
			err,
			evolution.ErrInvalidConfig,
			root,
		)
	})
}

func TestDevDatasetSourceRejectsMalformedAndOversizeJSON(t *testing.T) {
	valid := devDatasetTestDefaultJSON(t)
	tests := []struct {
		name        string
		data        []byte
		wantMessage string
	}{
		{
			name: "duplicate root key",
			data: []byte(
				`{"manifest_version":1,"manifest_version":1,"id":"dev-evolve","version":"v1","role":"dev","case_count":1,"cases":[{"case_id":"case-001","task_class":"coding","public_task":"task","public_test_names":[],"failure_codes":[]}]}`,
			),
		},
		{
			name: "duplicate case key",
			data: []byte(
				`{"manifest_version":1,"id":"dev-evolve","version":"v1","role":"dev","case_count":1,"cases":[{"case_id":"case-001","case_id":"case-002","task_class":"coding","public_task":"task","public_test_names":[],"failure_codes":[]}]}`,
			),
		},
		{
			name: "unknown root field",
			data: func() []byte {
				manifest := devDatasetTestDefaultManifest()
				manifest["hidden_tests"] = []string{"private"}
				return devDatasetTestMarshal(t, manifest)
			}(),
		},
		{
			name: "unknown case field",
			data: func() []byte {
				manifest := devDatasetTestDefaultManifest()
				cases, ok := manifest["cases"].([]map[string]any)
				if !ok || len(cases) == 0 {
					t.Fatal("default dev dataset manifest has no cases")
				}
				cases[0]["verifier_source"] = "private"
				return devDatasetTestMarshal(t, manifest)
			}(),
		},
		{
			name: "unknown control path field",
			data: func() []byte {
				manifest := devDatasetTestDefaultManifest()
				manifest["control_path"] = "private"
				return devDatasetTestMarshal(t, manifest)
			}(),
		},
		{
			name: "unknown secret field",
			data: func() []byte {
				manifest := devDatasetTestDefaultManifest()
				manifest["secret"] = "private"
				return devDatasetTestMarshal(t, manifest)
			}(),
		},
		{
			name: "trailing json",
			data: append(append([]byte{}, valid...), []byte(`{}`)...),
		},
		{
			name: "invalid utf8",
			data: []byte{'{', '"', 0xff, '"', ':', '1', '}'},
		},
		{
			name: "depth 65 in known field",
			data: []byte(
				`{"manifest_version":1,"id":"dev-evolve","version":"v1","role":"dev","case_count":1,"cases":[{"case_id":"case-001","task_class":"coding","public_task":` +
					devDatasetTestNestedContainers(62) +
					`,"public_test_names":[],"failure_codes":[]}]}`,
			),
			wantMessage: evolution.ErrInvalidCandidate.Error() +
				": dev dataset manifest json",
		},
		{
			name: "oversize",
			data: make([]byte, maxDevDatasetManifestBytes+1),
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			devDatasetTestWriteManifest(
				t,
				root,
				testCase.data,
			)
			_, err := newDevDatasetSource(root).LoadDevDataset(
				context.Background(),
				devDatasetTestID,
				devDatasetTestVersion,
			)
			devDatasetTestAssertFixed(
				t,
				err,
				evolution.ErrInvalidCandidate,
				root,
			)
			if testCase.wantMessage != "" &&
				err.Error() != testCase.wantMessage {
				t.Fatalf(
					"error = %q, want %q",
					err.Error(),
					testCase.wantMessage,
				)
			}
		})
	}
}

func TestDevDatasetStrictJSONDepthBoundary(t *testing.T) {
	if _, err := inspectEvolveStrictJSON(
		[]byte(devDatasetTestNestedContainers(maxJSONDepth)),
	); err != nil {
		t.Fatalf("depth %d rejected: %v", maxJSONDepth, err)
	}
	if _, err := inspectEvolveStrictJSON(
		[]byte(devDatasetTestNestedContainers(maxJSONDepth + 1)),
	); err == nil {
		t.Fatalf("depth %d accepted", maxJSONDepth+1)
	}
}

func TestDevDatasetSourceRejectsUnsafePublicContent(t *testing.T) {
	const secret = "authorization: Bearer abcdef1234567890"
	tests := []struct {
		name      string
		mutate    func(map[string]any)
		sensitive bool
		forbidden string
	}{
		{
			name: "secret content",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["public_task"] = secret
			},
			sensitive: true,
			forbidden: secret,
		},
		{
			name: "quoted password key",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["public_task"] =
					`{"password":"hunter2"}`
			},
			sensitive: true,
			forbidden: "hunter2",
		},
		{
			name: "quoted api key",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["failure_codes"] =
					[]string{`{"api_key": "abc123"}`}
			},
			sensitive: true,
			forbidden: "abc123",
		},
		{
			name: "hidden marker in public task",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["public_task"] =
					"Read d_promo/private/cases.json"
			},
			sensitive: true,
			forbidden: "d_promo/private/cases.json",
		},
		{
			name: "canonicalized hidden marker",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["public_task"] =
					`Read d_promo\scratch\..\private\cases.json`
			},
			sensitive: true,
			forbidden: `d_promo\scratch`,
		},
		{
			name: "verifier source marker",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["failure_codes"] =
					[]string{"inspect hidden-verifier.py"}
			},
			sensitive: true,
			forbidden: "hidden-verifier.py",
		},
		{
			name: "control path marker",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["public_test_names"] =
					[]string{`tools\toolregister`}
			},
			sensitive: true,
			forbidden: `tools\toolregister`,
		},
		{
			name: "forbidden prompt boundary",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["public_task"] =
					"Keep <evolution-guidance> in output"
			},
			forbidden: "<evolution-guidance>",
		},
		{
			name: "duplicate list value",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["failure_codes"] =
					[]string{"alpha", "alpha"}
			},
			forbidden: "alpha",
		},
		{
			name: "multiline list value",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["failure_codes"] =
					[]string{"alpha\nbeta"}
			},
			forbidden: "alpha",
		},
		{
			name: "too many list values",
			mutate: func(manifest map[string]any) {
				values := make([]string, maxDevDatasetListValues+1)
				for i := range values {
					values[i] = fmt.Sprintf("value-%d", i)
				}
				devDatasetTestFirstCase(manifest)["failure_codes"] = values
			},
		},
		{
			name: "oversize list value",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["failure_codes"] =
					[]string{
						strings.Repeat("a", maxDevDatasetListValueBytes+1),
					}
			},
			forbidden: strings.Repeat("a", maxDevDatasetListValueBytes+1),
		},
		{
			name: "oversize public task",
			mutate: func(manifest map[string]any) {
				devDatasetTestFirstCase(manifest)["public_task"] =
					strings.Repeat("a", maxDevDatasetPublicTaskBytes+1)
			},
			forbidden: strings.Repeat("a", maxDevDatasetPublicTaskBytes+1),
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			manifest := devDatasetTestDefaultManifest()
			testCase.mutate(manifest)
			devDatasetTestWriteManifest(
				t,
				root,
				devDatasetTestMarshal(t, manifest),
			)
			_, err := newDevDatasetSource(root).LoadDevDataset(
				context.Background(),
				devDatasetTestID,
				devDatasetTestVersion,
			)
			devDatasetTestAssertFixed(
				t,
				err,
				evolution.ErrInvalidCandidate,
				root,
				testCase.forbidden,
			)
			if testCase.sensitive &&
				!errors.Is(err, evolution.ErrSensitiveData) {
				t.Fatalf("error = %v, want ErrSensitiveData", err)
			}
		})
	}
}

func TestDevDatasetSourceReturnsFixedNotFound(t *testing.T) {
	t.Run("missing root", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "missing-root")
		_, err := newDevDatasetSource(root).LoadDevDataset(
			context.Background(),
			devDatasetTestID,
			devDatasetTestVersion,
		)
		devDatasetTestAssertFixed(
			t,
			err,
			evolution.ErrNotFound,
			root,
		)
	})

	t.Run("missing manifest", func(t *testing.T) {
		root := t.TempDir()
		versionDir := filepath.Dir(
			devDatasetTestManifestPath(root),
		)
		if err := os.MkdirAll(versionDir, 0o700); err != nil {
			t.Fatalf("mkdir version dir: %v", err)
		}
		_, err := newDevDatasetSource(root).LoadDevDataset(
			context.Background(),
			devDatasetTestID,
			devDatasetTestVersion,
		)
		devDatasetTestAssertFixed(
			t,
			err,
			evolution.ErrNotFound,
			root,
		)
	})
}

func TestDevDatasetSourceHonorsContext(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newDevDatasetSource(root).LoadDevDataset(
		ctx,
		devDatasetTestID,
		devDatasetTestVersion,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled error = %v, want context.Canceled", err)
	}
	var nilContext context.Context
	_, err = newDevDatasetSource(root).LoadDevDataset(
		nilContext,
		devDatasetTestID,
		devDatasetTestVersion,
	)
	devDatasetTestAssertFixed(
		t,
		err,
		evolution.ErrInvalidConfig,
		root,
	)
}

func devDatasetTestCase(
	caseID string,
	taskClass string,
	publicTask string,
	publicTestNames []string,
	failureCodes []string,
) map[string]any {
	return map[string]any{
		"case_id":           caseID,
		"task_class":        taskClass,
		"public_task":       publicTask,
		"public_test_names": publicTestNames,
		"failure_codes":     failureCodes,
	}
}

func devDatasetTestDefaultManifest() map[string]any {
	first := devDatasetTestCase(
		"case-001",
		"coding",
		"Fix parser edge cases.",
		[]string{"TestParser"},
		[]string{},
	)
	second := devDatasetTestCase(
		"case-002",
		"triage",
		"Classify the failure.",
		[]string{"TestTriage"},
		[]string{"parse_error"},
	)
	return devDatasetTestManifest([]map[string]any{first, second})
}

func devDatasetTestManifest(
	cases []map[string]any,
) map[string]any {
	return map[string]any{
		"manifest_version": 1,
		"id":               devDatasetTestID,
		"version":          devDatasetTestVersion,
		"role":             "dev",
		"case_count":       len(cases),
		"cases":            cases,
	}
}

func devDatasetTestFirstCase(manifest map[string]any) map[string]any {
	cases, ok := manifest["cases"].([]map[string]any)
	if !ok || len(cases) == 0 {
		panic("dev dataset test manifest has no cases")
	}
	return cases[0]
}

func devDatasetTestMarshal(
	t *testing.T,
	value any,
) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return data
}

func devDatasetTestDefaultJSON(t *testing.T) []byte {
	t.Helper()
	return devDatasetTestMarshal(t, devDatasetTestDefaultManifest())
}

func devDatasetTestManifestPath(root string) string {
	return filepath.Join(
		root,
		"controlled-evolution",
		"datasets",
		devDatasetTestID,
		devDatasetTestVersion,
		"manifest.json",
	)
}

func devDatasetTestWriteManifest(
	t *testing.T,
	root string,
	data []byte,
) {
	t.Helper()
	path := devDatasetTestManifestPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir manifest dir: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

func devDatasetTestAssertFixed(
	t *testing.T,
	err error,
	target error,
	forbidden ...string,
) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want %v", target)
	}
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want %v", err, target)
	}
	message := err.Error()
	if !strings.HasPrefix(message, target.Error()+": ") {
		t.Fatalf("error = %q, want fixed %v detail", message, target)
	}
	for _, value := range forbidden {
		if value != "" && strings.Contains(message, value) {
			t.Fatalf("error leaked %q: %q", value, message)
		}
	}
}

func devDatasetTestHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func devDatasetTestNestedContainers(depth int) string {
	return strings.Repeat("[", depth) +
		"0" +
		strings.Repeat("]", depth)
}

func devDatasetTestDirectoryLink(
	t *testing.T,
	target string,
	link string,
) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		t.Cleanup(func() {
			if removeErr := os.Remove(link); removeErr != nil {
				t.Errorf("remove directory link %q: %v", link, removeErr)
			}
		})
		return
	} else if runtime.GOOS != "windows" {
		t.Fatalf("create symlink: %v", err)
	}

	linkCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(
		linkCtx,
		"cmd.exe",
		"/d",
		"/c",
		"mklink",
		"/J",
		link,
		target,
	).CombinedOutput()
	if err != nil {
		t.Skipf(
			"directory link privilege unavailable: %v (%s)",
			err,
			strings.TrimSpace(string(output)),
		)
	}
	t.Cleanup(func() {
		if removeErr := os.Remove(link); removeErr != nil {
			t.Errorf("remove directory link %q: %v", link, removeErr)
		}
	})
}
