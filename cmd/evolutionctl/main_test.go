package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"zoomClient/experience"
)

// ---------------------------------------------------------------------------
// L1-07 CLI test helpers
// ---------------------------------------------------------------------------

type evoTestEnv struct {
	base      string
	workspace string
	dataDir   string
	configDir string
	now       time.Time
}

type evoTestConfig struct {
	Mode           string
	Dir            string
	ProjectID      string
	RetentionDays  int
	TopK           int
	MaxPromptBytes int
}

type evoTestRunResult struct {
	exit   int
	stdout string
	stderr string
	env    map[string]any
}

type evoTestClock struct {
	now time.Time
}

func (c evoTestClock) Now() time.Time { return c.now }

type evoTestFailingWriter struct {
	err error
}

func (w evoTestFailingWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	return 0, errors.New("forced stdout write failure")
}

type evoTestFailingReader struct {
	err error
}

func (r evoTestFailingReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	return 0, errors.New("forced stdin read failure")
}

func evoTestNewEnv(t *testing.T) evoTestEnv {
	t.Helper()
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	configDir := filepath.Join(base, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	return evoTestEnv{
		base:      base,
		workspace: workspace,
		dataDir:   filepath.Join(base, "data"),
		configDir: configDir,
		now:       time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC),
	}
}

func (e evoTestEnv) deps() evolutionCLIDeps {
	return evolutionCLIDeps{
		WorkspaceDir: e.workspace,
		Now:          func() time.Time { return e.now },
	}
}

func (e evoTestEnv) depsAt(now time.Time) evolutionCLIDeps {
	return evolutionCLIDeps{
		WorkspaceDir: e.workspace,
		Now:          func() time.Time { return now },
	}
}

func evoTestDefaultConfig(mode, dir, projectID string) evoTestConfig {
	return evoTestConfig{
		Mode:           mode,
		Dir:            dir,
		ProjectID:      projectID,
		RetentionDays:  30,
		TopK:           3,
		MaxPromptBytes: 2048,
	}
}

func evoTestWriteFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %q: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
	return path
}

func evoTestWriteConfig(t *testing.T, dir string, cfg evoTestConfig) {
	t.Helper()
	body := fmt.Sprintf(`# isolated evolutionctl test config
subagent:
  defaultMaxTurns: 20
permission:
  mode: "auto"
  denyRules:
    - tool: "run_bash"
      content: "rm -rf /"
memory:
  dir: "./.memory"
experience:
  mode: %q
  dir: %q
  retentionDays: %d
  topK: %d
  maxPromptBytes: %d
  projectId: %q
`, cfg.Mode, cfg.Dir, cfg.RetentionDays, cfg.TopK, cfg.MaxPromptBytes, cfg.ProjectID)
	evoTestWriteFile(t, filepath.Join(dir, "config.yaml"), body)
}

func evoTestFile(t *testing.T, e evoTestEnv, name, content string) string {
	t.Helper()
	return evoTestWriteFile(t, filepath.Join(e.base, name), content)
}

func evoTestCaptureInput(eventID, taskClass, summary string) experience.CaptureInput {
	return experience.CaptureInput{
		EventID:          eventID,
		TaskClass:        taskClass,
		TaskSummary:      summary,
		Tags:             []string{"cli", "parser"},
		FinalAnswer:      "Fixed the parser and added tests.",
		TurnCount:        2,
		ToolSteps:        []experience.ToolStepInput{{Tool: "read_file", Target: "src/parser.go", OK: true}},
		FailureCodes:     []experience.ErrorCode{},
		SessionID:        "session-cli",
		MessageStart:     1,
		MessageEnd:       6,
		Model:            "test-model",
		PromptVersion:    "prompt-v1",
		EvolutionVersion: "evo-v1",
		Outcome: experience.OutcomeInput{
			Status:   experience.OutcomeSuccess,
			Source:   experience.OutcomeSourceHuman,
			Evidence: "All unit tests passed.",
		},
		Lesson: &experience.LessonInput{
			Kind: experience.LessonAdvice,
			Text: "Run go test before submitting.",
		},
	}
}

func evoTestCaptureFile(t *testing.T, e evoTestEnv, name string, in experience.CaptureInput) string {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal capture input: %v", err)
	}
	return evoTestFile(t, e, name, string(b))
}

func evoTestQueryFile(t *testing.T, e evoTestEnv, name, projectID, taskClass, query string, tags []string) string {
	t.Helper()
	q := experience.Query{
		ProjectID: projectID,
		TaskClass: taskClass,
		Tags:      tags,
		Query:     query,
	}
	b, err := json.Marshal(q)
	if err != nil {
		t.Fatalf("marshal query: %v", err)
	}
	return evoTestFile(t, e, name, string(b))
}

func evoTestRun(t *testing.T, deps evolutionCLIDeps, args ...string) evoTestRunResult {
	t.Helper()
	return evoTestRunWithReader(t, deps, strings.NewReader(""), args...)
}

func evoTestRunWithReader(t *testing.T, deps evolutionCLIDeps, stdin io.Reader, args ...string) evoTestRunResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	exit := runEvolutionCLI(args, stdin, &stdout, &stderr, deps)
	out := stdout.String()
	errOut := stderr.String()
	if errOut != "" {
		t.Fatalf("stderr must be empty, got %q", errOut)
	}
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("stdout missing trailing newline: %q", out)
	}
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("stdout must be one single-line JSON object, got %q", out)
	}
	trimmed := strings.TrimSuffix(out, "\n")
	if trimmed == "" || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		t.Fatalf("stdout is not one compact JSON object: %q", out)
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var env map[string]any
	if err := dec.Decode(&env); err != nil {
		t.Fatalf("stdout invalid JSON: %v: %q", err, out)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("stdout contains trailing JSON data: err=%v out=%q", err, out)
	}
	return evoTestRunResult{
		exit:   exit,
		stdout: out,
		stderr: errOut,
		env:    env,
	}
}

func evoTestSortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func evoTestAssertKeys(t *testing.T, obj map[string]any, want ...string) {
	t.Helper()
	wantCopy := append([]string{}, want...)
	sort.Strings(wantCopy)
	got := evoTestSortedKeys(obj)
	if !reflect.DeepEqual(got, wantCopy) {
		t.Fatalf("key set = %v, want %v", got, wantCopy)
	}
}

func evoTestAssertFailure(t *testing.T, res evoTestRunResult, command, code, message string, exit int) {
	t.Helper()
	if res.exit != exit {
		t.Fatalf("exit = %d, want %d; stdout=%s", res.exit, exit, res.stdout)
	}
	if res.stderr != "" {
		t.Fatalf("stderr must be empty, got %q", res.stderr)
	}
	evoTestAssertKeys(t, res.env, "ok", "command", "error")
	ok, _ := res.env["ok"].(bool)
	if ok {
		t.Fatalf("ok = true, want false; stdout=%s", res.stdout)
	}
	if res.env["command"] != command {
		t.Fatalf("command = %v, want %q", res.env["command"], command)
	}
	errObj, ok := res.env["error"].(map[string]any)
	if !ok {
		t.Fatalf("error field is not an object: %#v", res.env["error"])
	}
	evoTestAssertKeys(t, errObj, "code", "message")
	if errObj["code"] != code {
		t.Fatalf("error.code = %v, want %q; stdout=%s", errObj["code"], code, res.stdout)
	}
	if errObj["message"] != message {
		t.Fatalf("error.message = %v, want %q; stdout=%s", errObj["message"], message, res.stdout)
	}
}

func evoTestAssertSuccess(t *testing.T, res evoTestRunResult, command string, exit int) map[string]any {
	t.Helper()
	if res.exit != exit {
		t.Fatalf("exit = %d, want %d; stdout=%s", res.exit, exit, res.stdout)
	}
	if res.stderr != "" {
		t.Fatalf("stderr must be empty, got %q", res.stderr)
	}
	evoTestAssertKeys(t, res.env, "ok", "command", "data")
	ok, _ := res.env["ok"].(bool)
	if !ok {
		t.Fatalf("ok = false, want true; stdout=%s", res.stdout)
	}
	if res.env["command"] != command {
		t.Fatalf("command = %v, want %q", res.env["command"], command)
	}
	data, ok := res.env["data"].(map[string]any)
	if !ok {
		t.Fatalf("data field is not an object: %#v", res.env["data"])
	}
	return data
}

func evoTestAssertRecordShape(t *testing.T, obj map[string]any) {
	t.Helper()
	evoTestAssertKeys(t, obj,
		"schema_version", "id", "project_id_sha256", "created_at", "expires_at",
		"task_class", "task_summary", "final_answer_digest", "tags", "turn_count",
		"tool_steps", "failure_codes", "source", "outcome", "lesson", "content_sha256",
	)
	source, ok := obj["source"].(map[string]any)
	if !ok {
		t.Fatalf("source is not an object: %#v", obj["source"])
	}
	evoTestAssertKeys(t, source,
		"session_id", "message_start", "message_end", "model", "prompt_version", "evolution_version",
	)
	outcome, ok := obj["outcome"].(map[string]any)
	if !ok {
		t.Fatalf("outcome is not an object: %#v", obj["outcome"])
	}
	evoTestAssertKeys(t, outcome,
		"status", "source", "evidence_sha256", "evidence_digest", "verifier_id", "verifier_version",
	)
}

func evoTestAssertNoLeak(t *testing.T, res evoTestRunResult, secrets ...string) {
	t.Helper()
	combined := res.stdout + "\n" + res.stderr
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(combined, secret) {
			t.Fatalf("output leaked sensitive value %q: stdout=%q stderr=%q", secret, res.stdout, res.stderr)
		}
		escaped, err := json.Marshal(secret)
		if err == nil && len(escaped) >= 2 {
			inner := string(escaped[1 : len(escaped)-1])
			if strings.Contains(combined, inner) {
				t.Fatalf("output leaked JSON-escaped sensitive value %q: stdout=%q stderr=%q", secret, res.stdout, res.stderr)
			}
		}
	}
}

func evoTestProjectPaths(e evoTestEnv, projectID string) (projectDir, eventsPath, lockPath string) {
	projectDir = filepath.Join(e.dataDir, "projects", experience.HashProjectID(projectID))
	return projectDir, filepath.Join(projectDir, "events.jsonl"), filepath.Join(projectDir, ".lock")
}

func evoTestWriteCorruptStore(t *testing.T, e evoTestEnv, projectID string) (projectDir, eventsPath string) {
	t.Helper()
	projectDir, eventsPath, _ = evoTestProjectPaths(e, projectID)
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatalf("mkdir project dir: %v", err)
	}
	evoTestWriteFile(t, eventsPath, "{this is intentionally malformed corrupt log json\n")
	return projectDir, eventsPath
}

func evoTestStatusData(t *testing.T, res evoTestRunResult, wantExit int, wantMode string, wantKillSwitch, wantLockBusy, wantCorrupt, wantStoreExists bool) {
	t.Helper()
	data := evoTestAssertSuccess(t, res, "status", wantExit)
	evoTestAssertKeys(t, data, "mode", "kill_switch", "lock_busy", "corrupt", "store_exists")
	if data["mode"] != wantMode {
		t.Fatalf("status.mode = %v, want %q; stdout=%s", data["mode"], wantMode, res.stdout)
	}
	wants := map[string]bool{
		"kill_switch":  wantKillSwitch,
		"lock_busy":    wantLockBusy,
		"corrupt":      wantCorrupt,
		"store_exists": wantStoreExists,
	}
	for field, want := range wants {
		got, ok := data[field].(bool)
		if !ok || got != want {
			t.Fatalf("status.%s = %#v, want %t; stdout=%s", field, data[field], want, res.stdout)
		}
	}
}

// ---------------------------------------------------------------------------
// Required L1-07 tests
// ---------------------------------------------------------------------------

func TestEvolutionCLI_StableJSONAndExitCodes(t *testing.T) {
	t.Run("five-command stable flow", func(t *testing.T) {
		e := evoTestNewEnv(t)
		cfg := evoTestDefaultConfig("observe", e.dataDir, "project-cli-alpha")
		cfgDir := filepath.Join(e.base, "config-flow")
		evoTestWriteConfig(t, cfgDir, cfg)
		deps := e.deps()

		capturePath := evoTestCaptureFile(t, e, "capture-flow.json",
			evoTestCaptureInput("evt_cli_flow_0001", "bugfix", "Fix parser flow task"))

		captureRes := evoTestRun(t, deps,
			"experience", "capture", "--file", capturePath, "--config-dir", cfgDir)
		captureData := evoTestAssertSuccess(t, captureRes, "capture", 0)
		evoTestAssertRecordShape(t, captureData)
		if !strings.HasPrefix(captureRes.stdout, `{"ok":true,"command":"capture","data":{"schema_version":1,`) {
			t.Fatalf("capture envelope/record are not in deterministic order: %s", captureRes.stdout)
		}
		recordID, _ := captureData["id"].(string)
		if !strings.HasPrefix(recordID, "exp_") || len(recordID) != 36 {
			t.Fatalf("capture data.id = %q, want exp_ + 32 hex", recordID)
		}
		if captureData["project_id_sha256"] != experience.HashProjectID(cfg.ProjectID) {
			t.Fatalf("capture project_id_sha256 = %v, want %q", captureData["project_id_sha256"], experience.HashProjectID(cfg.ProjectID))
		}
		if captureData["task_summary"] != "Fix parser flow task" {
			t.Fatalf("capture task_summary = %v", captureData["task_summary"])
		}
		evoTestAssertNoLeak(t, captureRes, cfg.ProjectID, cfgDir, capturePath, e.workspace, e.dataDir, e.base)

		listRes := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgDir)
		listData := evoTestAssertSuccess(t, listRes, "list", 0)
		evoTestAssertKeys(t, listData, "records")
		records, ok := listData["records"].([]any)
		if !ok || len(records) != 1 {
			t.Fatalf("list records = %#v, want 1 record", listData["records"])
		}
		listRecord, ok := records[0].(map[string]any)
		if !ok {
			t.Fatalf("list record type = %T", records[0])
		}
		evoTestAssertRecordShape(t, listRecord)
		if listRecord["id"] != recordID {
			t.Fatalf("list record id = %v, want %q", listRecord["id"], recordID)
		}
		if strings.Contains(listRes.stdout, "null") {
			t.Fatalf("list output contained null: %s", listRes.stdout)
		}
		evoTestAssertNoLeak(t, listRes, cfg.ProjectID, cfgDir, capturePath, e.workspace, e.dataDir, e.base)

		queryPath := evoTestQueryFile(t, e, "query-flow.json", "", "bugfix", "parser", []string{})
		recallRes := evoTestRun(t, deps,
			"experience", "recall", "--query-file", queryPath, "--config-dir", cfgDir)
		recallData := evoTestAssertSuccess(t, recallRes, "recall", 0)
		evoTestAssertKeys(t, recallData, "hits", "rendered")
		hits, ok := recallData["hits"].([]any)
		if !ok || len(hits) != 1 {
			t.Fatalf("recall hits = %#v, want 1 hit", recallData["hits"])
		}
		hit, ok := hits[0].(map[string]any)
		if !ok {
			t.Fatalf("recall hit type = %T", hits[0])
		}
		evoTestAssertKeys(t, hit, "record", "score")
		hitRecord, ok := hit["record"].(map[string]any)
		if !ok || hitRecord["id"] != recordID {
			t.Fatalf("recall hit record = %#v, want id %q", hit["record"], recordID)
		}
		rendered, _ := recallData["rendered"].(string)
		if !strings.Contains(rendered, `<experience-context version="1">`) ||
			!strings.Contains(rendered, "Fix parser flow task") ||
			!strings.Contains(rendered, "</experience-context>") {
			t.Fatalf("recall rendered missing expected block content:\n%s", rendered)
		}
		if len([]byte(rendered)) > cfg.MaxPromptBytes {
			t.Fatalf("rendered is %d bytes, exceeds %d", len([]byte(rendered)), cfg.MaxPromptBytes)
		}
		evoTestAssertNoLeak(t, recallRes, cfg.ProjectID, cfgDir, queryPath, e.workspace, e.dataDir, e.base)

		retireRes := evoTestRun(t, deps,
			"experience", "retire",
			"--id", recordID, "--reason", "user_request", "--actor", "human",
			"--config-dir", cfgDir)
		wantRetire := fmt.Sprintf(
			`{"ok":true,"command":"retire","data":{"id":%q,"reason_code":"user_request","actor":"human","retired":true}}`+"\n",
			recordID,
		)
		if retireRes.stdout != wantRetire {
			t.Fatalf("retire stdout = %q, want %q", retireRes.stdout, wantRetire)
		}
		retireData := evoTestAssertSuccess(t, retireRes, "retire", 0)
		evoTestAssertKeys(t, retireData, "id", "reason_code", "actor", "retired")
		if retireData["retired"] != true {
			t.Fatalf("retire.retired = %v, want true", retireData["retired"])
		}
		if strings.Contains(retireRes.stdout, "Fix parser flow task") {
			t.Fatalf("retire output leaked record body: %s", retireRes.stdout)
		}
		evoTestAssertNoLeak(t, retireRes, cfg.ProjectID, cfgDir, capturePath, e.workspace, e.dataDir, e.base)

		listAfter := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgDir)
		listAfterData := evoTestAssertSuccess(t, listAfter, "list", 0)
		evoTestAssertKeys(t, listAfterData, "records")
		if got, ok := listAfterData["records"].([]any); !ok || len(got) != 0 {
			t.Fatalf("post-retire list records = %#v, want []", listAfterData["records"])
		}
		if !strings.Contains(listAfter.stdout, `"records":[]`) {
			t.Fatalf("empty list did not encode []: %s", listAfter.stdout)
		}
		if strings.Contains(listAfter.stdout, "Fix parser flow task") {
			t.Fatalf("post-retire list leaked retired record content: %s", listAfter.stdout)
		}

		statusRes := evoTestRun(t, deps,
			"experience", "status", "--config-dir", cfgDir)
		wantStatus := `{"ok":true,"command":"status","data":{"mode":"observe","kill_switch":false,"lock_busy":false,"corrupt":false,"store_exists":true}}` + "\n"
		if statusRes.stdout != wantStatus {
			t.Fatalf("status stdout = %q, want %q", statusRes.stdout, wantStatus)
		}
		evoTestStatusData(t, statusRes, 0, "observe", false, false, false, true)
		evoTestAssertNoLeak(t, statusRes, cfg.ProjectID, cfgDir, capturePath, e.workspace, e.dataDir, e.base)
	})

	t.Run("empty list and recall encode arrays", func(t *testing.T) {
		e := evoTestNewEnv(t)
		cfg := evoTestDefaultConfig("observe", e.dataDir, "project-cli-empty")
		cfgDir := filepath.Join(e.base, "config-empty")
		evoTestWriteConfig(t, cfgDir, cfg)
		deps := e.deps()

		listRes := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgDir)
		listData := evoTestAssertSuccess(t, listRes, "list", 0)
		evoTestAssertKeys(t, listData, "records")
		if got, ok := listData["records"].([]any); !ok || len(got) != 0 {
			t.Fatalf("empty list records = %#v, want []", listData["records"])
		}
		if !strings.Contains(listRes.stdout, `"records":[]`) {
			t.Fatalf("empty list raw JSON missing []: %s", listRes.stdout)
		}

		queryPath := evoTestQueryFile(t, e, "query-empty.json", "", "", "no match", []string{})
		recallRes := evoTestRun(t, deps,
			"experience", "recall", "--query-file", queryPath, "--config-dir", cfgDir)
		recallData := evoTestAssertSuccess(t, recallRes, "recall", 0)
		evoTestAssertKeys(t, recallData, "hits", "rendered")
		if got, ok := recallData["hits"].([]any); !ok || len(got) != 0 {
			t.Fatalf("empty recall hits = %#v, want []", recallData["hits"])
		}
		if recallData["rendered"] != "" {
			t.Fatalf("empty recall rendered = %#v, want empty string", recallData["rendered"])
		}
		if !strings.Contains(recallRes.stdout, `"hits":[]`) {
			t.Fatalf("empty recall raw JSON missing []: %s", recallRes.stdout)
		}
		if _, statErr := os.Stat(e.dataDir); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("list/recall created data dir: %v", statErr)
		}
	})

	t.Run("expired retired and superseded excluded from list", func(t *testing.T) {
		e := evoTestNewEnv(t)
		const projectID = "project-cli-life"
		cfg := evoTestDefaultConfig("observe", e.dataDir, projectID)
		cfgDir := filepath.Join(e.base, "config-life")
		evoTestWriteConfig(t, cfgDir, cfg)
		deps := e.deps()

		keepFile := evoTestCaptureFile(t, e, "capture-keep.json",
			evoTestCaptureInput("evt_cli_life_0001", "bugfix", "Keep active summary"))
		keepRes := evoTestRun(t, deps,
			"experience", "capture", "--file", keepFile, "--config-dir", cfgDir)
		keepData := evoTestAssertSuccess(t, keepRes, "capture", 0)

		retireFile := evoTestCaptureFile(t, e, "capture-retire.json",
			evoTestCaptureInput("evt_cli_life_0002", "bugfix", "Retire hidden summary"))
		retireRes := evoTestRun(t, deps,
			"experience", "capture", "--file", retireFile, "--config-dir", cfgDir)
		retireData := evoTestAssertSuccess(t, retireRes, "capture", 0)
		retireID, _ := retireData["id"].(string)
		runRetire := evoTestRun(t, deps,
			"experience", "retire", "--id", retireID, "--reason", "user_request", "--actor", "human",
			"--config-dir", cfgDir)
		evoTestAssertSuccess(t, runRetire, "retire", 0)

		oldFile := evoTestCaptureFile(t, e, "capture-old.json",
			evoTestCaptureInput("evt_cli_life_0003", "bugfix", "Old superseded hidden summary"))
		oldRes := evoTestRun(t, deps,
			"experience", "capture", "--file", oldFile, "--config-dir", cfgDir)
		oldData := evoTestAssertSuccess(t, oldRes, "capture", 0)
		oldID, _ := oldData["id"].(string)

		seedSvc, err := experience.NewService(experience.Config{
			Mode:           experience.ModeObserve,
			Dir:            e.dataDir,
			RetentionDays:  30,
			TopK:           3,
			MaxPromptBytes: 2048,
			ProjectID:      projectID,
		}, experience.Dependencies{
			WorkspaceDir: e.workspace,
			Clock:        evoTestClock{now: e.now},
		})
		if err != nil {
			t.Fatalf("seed NewService: %v", err)
		}
		replacement := evoTestCaptureInput("evt_cli_life_sup_0001", "bugfix", "Replacement visible summary")
		newRec, err := seedSvc.Supersede(context.Background(), oldID, replacement)
		if err != nil {
			t.Fatalf("seed Supersede: %v", err)
		}

		listRes := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgDir)
		listData := evoTestAssertSuccess(t, listRes, "list", 0)
		records, ok := listData["records"].([]any)
		if !ok || len(records) != 2 {
			t.Fatalf("lifecycle list records = %#v, want 2 active records", listData["records"])
		}
		ids := map[string]bool{}
		for _, rawRec := range records {
			rec, recordOK := rawRec.(map[string]any)
			if !recordOK {
				t.Fatalf("lifecycle list record = %#v, want object", rawRec)
			}
			id, idOK := rec["id"].(string)
			if !idOK {
				t.Fatalf("lifecycle list record id = %#v, want string", rec["id"])
			}
			ids[id] = true
		}
		keepID, ok := keepData["id"].(string)
		if !ok {
			t.Fatalf("lifecycle keep id = %#v, want string", keepData["id"])
		}
		if !ids[keepID] || !ids[newRec.ID] || ids[oldID] || ids[retireID] {
			t.Fatalf("lifecycle list ids = %v, want keep=%v and replacement=%v only", ids, keepData["id"], newRec.ID)
		}
		for _, hidden := range []string{"Retire hidden summary", "Old superseded hidden summary"} {
			if strings.Contains(listRes.stdout, hidden) {
				t.Fatalf("lifecycle list leaked %q: %s", hidden, listRes.stdout)
			}
		}
		if !strings.Contains(listRes.stdout, "Replacement visible summary") {
			t.Fatalf("lifecycle list did not include replacement record: %s", listRes.stdout)
		}

		expiredFile := evoTestCaptureFile(t, e, "capture-expired.json",
			evoTestCaptureInput("evt_cli_life_0004", "bugfix", "Expired hidden summary"))
		expiredRes := evoTestRun(t, deps,
			"experience", "capture", "--file", expiredFile, "--config-dir", cfgDir)
		evoTestAssertSuccess(t, expiredRes, "capture", 0)
		beforeExpiry := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgDir)
		evoTestAssertSuccess(t, beforeExpiry, "list", 0)
		if !strings.Contains(beforeExpiry.stdout, "Expired hidden summary") {
			t.Fatalf("fresh record missing before expiry: %s", beforeExpiry.stdout)
		}
		after := evoTestRun(t, e.depsAt(e.now.Add(31*24*time.Hour)),
			"experience", "list", "--config-dir", cfgDir)
		afterData := evoTestAssertSuccess(t, after, "list", 0)
		if got, ok := afterData["records"].([]any); !ok || len(got) != 0 {
			t.Fatalf("expired list records = %#v, want []", afterData["records"])
		}
		if strings.Contains(after.stdout, "Expired hidden summary") || strings.Contains(after.stdout, "Keep active summary") {
			t.Fatalf("expired list leaked record content: %s", after.stdout)
		}
	})

	t.Run("usage errors map to invalid_arguments", func(t *testing.T) {
		e := evoTestNewEnv(t)
		cfgDir := filepath.Join(e.base, "config-usage")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, "project-cli-usage"))
		deps := e.deps()
		const rawFlagSentinel = "RAW_FLAG_VALUE_SENTINEL_77"
		const rawPositionalSentinel = "RAW_POSITIONAL_SENTINEL_88"
		const rawSubcommandSentinel = "RAW_SUBCOMMAND_SENTINEL_99"

		cases := []struct {
			name    string
			args    []string
			command string
		}{
			{name: "no args", args: nil, command: "experience"},
			{name: "missing subcommand", args: []string{"experience"}, command: "experience"},
			{name: "unknown subcommand", args: []string{"experience", rawSubcommandSentinel}, command: "experience"},
			{name: "wrong root command", args: []string{"other", "list"}, command: "experience"},
			{name: "missing required config-dir", args: []string{"experience", "list"}, command: "list"},
			{name: "malformed flag missing value", args: []string{"experience", "status", "--config-dir"}, command: "status"},
			{name: "unknown flag", args: []string{"experience", "list", "--config-dir", cfgDir, "--bogus", rawFlagSentinel}, command: "list"},
			{name: "extra positional", args: []string{"experience", "list", "--config-dir", cfgDir, rawPositionalSentinel}, command: "list"},
			{name: "capture missing file", args: []string{"experience", "capture", "--config-dir", cfgDir}, command: "capture"},
			{name: "recall missing query-file", args: []string{"experience", "recall", "--config-dir", cfgDir}, command: "recall"},
			{name: "retire missing id", args: []string{"experience", "retire", "--config-dir", cfgDir, "--reason", "user_request", "--actor", "human"}, command: "retire"},
			{name: "retire missing reason", args: []string{"experience", "retire", "--config-dir", cfgDir, "--id", "exp_" + strings.Repeat("a", 32), "--actor", "human"}, command: "retire"},
			{name: "retire missing actor", args: []string{"experience", "retire", "--config-dir", cfgDir, "--id", "exp_" + strings.Repeat("a", 32), "--reason", "user_request"}, command: "retire"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := evoTestRun(t, deps, tc.args...)
				evoTestAssertFailure(t, res, tc.command, "invalid_arguments", "invalid command arguments", 2)
				evoTestAssertNoLeak(t, res, rawFlagSentinel, rawPositionalSentinel, rawSubcommandSentinel, cfgDir, e.base)
			})
		}
	})

	t.Run("config errors map to invalid_config", func(t *testing.T) {
		e := evoTestNewEnv(t)
		deps := e.deps()

		missingDir := filepath.Join(e.base, "missing-config-path-sentinel")
		res := evoTestRun(t, deps, "experience", "status", "--config-dir", missingDir)
		evoTestAssertFailure(t, res, "status", "invalid_config", "configuration rejected", 2)
		evoTestAssertNoLeak(t, res, missingDir, "missing-config-path-sentinel", e.base)

		malformedDir := filepath.Join(e.base, "config-malformed")
		evoTestWriteFile(t, filepath.Join(malformedDir, "config.yaml"), "experience:\n  mode: [broken\n")
		res = evoTestRun(t, deps, "experience", "status", "--config-dir", malformedDir)
		evoTestAssertFailure(t, res, "status", "invalid_config", "configuration rejected", 2)
		evoTestAssertNoLeak(t, res, malformedDir, e.base)

		wrongTypeDir := filepath.Join(e.base, "config-wrong-type")
		body := fmt.Sprintf("experience:\n  mode: \"observe\"\n  dir: %q\n  topK: \"not-an-int\"\n  projectId: \"project-cli-bad\"\n", e.dataDir)
		evoTestWriteFile(t, filepath.Join(wrongTypeDir, "config.yaml"), body)
		res = evoTestRun(t, deps, "experience", "status", "--config-dir", wrongTypeDir)
		evoTestAssertFailure(t, res, "status", "invalid_config", "configuration rejected", 2)
		evoTestAssertNoLeak(t, res, wrongTypeDir, e.dataDir, e.base, "project-cli-bad")

		unknownKeyDir := filepath.Join(e.base, "config-unknown-key")
		body = fmt.Sprintf("experience:\n  mode: \"observe\"\n  dir: %q\n  projectId: \"project-cli-bad\"\n  unknownField: 1\n", e.dataDir)
		evoTestWriteFile(t, filepath.Join(unknownKeyDir, "config.yaml"), body)
		res = evoTestRun(t, deps, "experience", "status", "--config-dir", unknownKeyDir)
		evoTestAssertFailure(t, res, "status", "invalid_config", "configuration rejected", 2)
		evoTestAssertNoLeak(t, res, unknownKeyDir, e.dataDir, e.base, "project-cli-bad")

		invalidNumericDir := filepath.Join(e.base, "config-invalid-numeric")
		cfg := evoTestDefaultConfig("observe", e.dataDir, "project-cli-bad")
		cfg.RetentionDays = 999
		evoTestWriteConfig(t, invalidNumericDir, cfg)
		res = evoTestRun(t, deps, "experience", "list", "--config-dir", invalidNumericDir)
		evoTestAssertFailure(t, res, "list", "invalid_config", "configuration rejected", 2)
		evoTestAssertNoLeak(t, res, invalidNumericDir, e.dataDir, e.base, "project-cli-bad")
		if _, statErr := os.Stat(e.dataDir); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("invalid config created data dir: %v", statErr)
		}
	})

	t.Run("off and unknown modes short-circuit", func(t *testing.T) {
		e := evoTestNewEnv(t)
		cfgDir := filepath.Join(e.base, "config-off")
		cfg := evoTestDefaultConfig("off", e.dataDir, "project-cli-off")
		cfg.RetentionDays = 999 // off must not validate numerics
		evoTestWriteConfig(t, cfgDir, cfg)
		deps := e.deps()

		capturePath := evoTestCaptureFile(t, e, "capture-off.json",
			evoTestCaptureInput("evt_cli_off_0001", "bugfix", "Off mode capture summary"))
		queryPath := evoTestQueryFile(t, e, "query-off.json", "", "bugfix", "off", []string{})

		operational := [][]string{
			{"experience", "capture", "--file", capturePath, "--config-dir", cfgDir},
			{"experience", "list", "--config-dir", cfgDir},
			{"experience", "recall", "--query-file", queryPath, "--config-dir", cfgDir},
			{"experience", "retire", "--id", "exp_" + strings.Repeat("a", 32), "--reason", "user_request", "--actor", "human", "--config-dir", cfgDir},
		}
		for i, args := range operational {
			t.Run(fmt.Sprintf("off-operational-%d", i), func(t *testing.T) {
				res := evoTestRun(t, deps, args...)
				evoTestAssertFailure(t, res, args[1], "mode_disabled", "experience disabled", 2)
				evoTestAssertNoLeak(t, res, cfg.ProjectID, cfgDir, capturePath, queryPath, e.workspace, e.dataDir, e.base)
			})
		}

		statusRes := evoTestRun(t, deps, "experience", "status", "--config-dir", cfgDir)
		evoTestStatusData(t, statusRes, 0, "off", false, false, false, false)
		evoTestAssertNoLeak(t, statusRes, cfg.ProjectID, cfgDir, e.workspace, e.dataDir, e.base)

		unknownDir := filepath.Join(e.base, "config-unknown-mode")
		evoTestWriteConfig(t, unknownDir, evoTestDefaultConfig("mystery-mode", e.dataDir, "project-cli-unknown"))
		listRes := evoTestRun(t, deps, "experience", "list", "--config-dir", unknownDir)
		evoTestAssertFailure(t, listRes, "list", "mode_disabled", "experience disabled", 2)
		statusUnknown := evoTestRun(t, deps, "experience", "status", "--config-dir", unknownDir)
		evoTestStatusData(t, statusUnknown, 0, "off", false, false, false, false)

		if _, statErr := os.Stat(e.dataDir); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("off/unknown commands created data dir: %v", statErr)
		}
	})

	t.Run("kill switch maps to kill_switch", func(t *testing.T) {
		e := evoTestNewEnv(t)
		const projectID = "project-cli-ks"
		cfgDir := filepath.Join(e.base, "config-ks")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, projectID))
		if err := os.MkdirAll(e.dataDir, 0o700); err != nil {
			t.Fatalf("mkdir data dir: %v", err)
		}
		flagPath := filepath.Join(e.dataDir, "DISABLE_EVOLUTION")
		evoTestWriteFile(t, flagPath, "disabled\n")
		deps := e.deps()

		capturePath := evoTestCaptureFile(t, e, "capture-ks.json",
			evoTestCaptureInput("evt_cli_ks_0001", "bugfix", "Kill switch capture"))
		queryPath := evoTestQueryFile(t, e, "query-ks.json", "", "bugfix", "kill switch", []string{})

		operational := []struct {
			name string
			args []string
		}{
			{name: "capture", args: []string{"experience", "capture", "--file", capturePath, "--config-dir", cfgDir}},
			{name: "list", args: []string{"experience", "list", "--config-dir", cfgDir}},
			{name: "recall", args: []string{"experience", "recall", "--query-file", queryPath, "--config-dir", cfgDir}},
			{name: "retire", args: []string{"experience", "retire", "--id", "exp_" + strings.Repeat("a", 32), "--reason", "user_request", "--actor", "human", "--config-dir", cfgDir}},
		}
		for _, tc := range operational {
			t.Run(tc.name, func(t *testing.T) {
				res := evoTestRun(t, deps, tc.args...)
				evoTestAssertFailure(t, res, tc.name, "kill_switch", "kill switch active", 2)
				evoTestAssertNoLeak(t, res, projectID, cfgDir, e.dataDir, e.workspace, e.base)
			})
		}
		statusRes := evoTestRun(t, deps, "experience", "status", "--config-dir", cfgDir)
		evoTestStatusData(t, statusRes, 0, "observe", true, false, false, false)
		if data, err := os.ReadFile(flagPath); err != nil || string(data) != "disabled\n" {
			t.Fatalf("kill switch flag changed: data=%q err=%v", data, err)
		}
	})

	t.Run("lock busy maps to store_busy and preserves lock", func(t *testing.T) {
		e := evoTestNewEnv(t)
		const projectID = "project-cli-lock"
		cfgDir := filepath.Join(e.base, "config-lock")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, projectID))
		projectDir, _, lockPath := evoTestProjectPaths(e, projectID)
		if err := os.MkdirAll(projectDir, 0o700); err != nil {
			t.Fatalf("mkdir project dir: %v", err)
		}
		const lockContent = "LOCK_SENTINEL_CONTENT_501\n"
		evoTestWriteFile(t, lockPath, lockContent)
		deps := e.deps()

		listRes := evoTestRun(t, deps, "experience", "list", "--config-dir", cfgDir)
		evoTestAssertFailure(t, listRes, "list", "store_busy", "store busy", 3)
		evoTestAssertNoLeak(t, listRes, projectID, cfgDir, e.dataDir, lockPath, lockContent, e.base)

		statusRes := evoTestRun(t, deps, "experience", "status", "--config-dir", cfgDir)
		evoTestStatusData(t, statusRes, 3, "observe", false, true, false, false)
		evoTestAssertNoLeak(t, statusRes, projectID, cfgDir, e.dataDir, lockPath, lockContent, e.base)

		data, err := os.ReadFile(lockPath)
		if err != nil {
			t.Fatalf("pre-existing lock was removed: %v", err)
		}
		if string(data) != lockContent {
			t.Fatalf("pre-existing lock was modified: got %q want %q", data, lockContent)
		}
	})

	t.Run("corrupt store maps to corrupt_store and status data", func(t *testing.T) {
		e := evoTestNewEnv(t)
		const projectID = "project-cli-corrupt"
		cfgDir := filepath.Join(e.base, "config-corrupt")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, projectID))
		_, eventsPath := evoTestWriteCorruptStore(t, e, projectID)
		deps := e.deps()

		listRes := evoTestRun(t, deps, "experience", "list", "--config-dir", cfgDir)
		evoTestAssertFailure(t, listRes, "list", "corrupt_store", "store corrupt", 3)
		evoTestAssertNoLeak(t, listRes, projectID, cfgDir, e.dataDir, eventsPath, "corrupt log json", e.base)

		queryPath := evoTestQueryFile(t, e, "query-corrupt.json", "", "bugfix", "corrupt", []string{})
		recallRes := evoTestRun(t, deps,
			"experience", "recall", "--query-file", queryPath, "--config-dir", cfgDir)
		evoTestAssertFailure(t, recallRes, "recall", "corrupt_store", "store corrupt", 3)
		evoTestAssertNoLeak(t, recallRes, projectID, cfgDir, e.dataDir, queryPath, eventsPath, e.base)

		statusRes := evoTestRun(t, deps, "experience", "status", "--config-dir", cfgDir)
		evoTestStatusData(t, statusRes, 3, "observe", false, false, true, true)
		evoTestAssertNoLeak(t, statusRes, projectID, cfgDir, e.dataDir, eventsPath, e.base)
		_, _, lockPath := evoTestProjectPaths(e, projectID)
		if _, err := os.Lstat(lockPath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("status left a lock behind after corrupt load: %v", err)
		}
	})

	t.Run("io failure maps to io_error", func(t *testing.T) {
		e := evoTestNewEnv(t)
		const projectID = "project-cli-io"
		cfgDir := filepath.Join(e.base, "config-io")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, projectID))
		projectDir, eventsPath, _ := evoTestProjectPaths(e, projectID)
		if err := os.MkdirAll(eventsPath, 0o700); err != nil {
			t.Fatalf("mkdir events path dir: %v", err)
		}
		evoTestWriteFile(t, filepath.Join(eventsPath, "marker"), "IO_SENTINEL_CONTENT_601")
		deps := e.deps()

		listRes := evoTestRun(t, deps, "experience", "list", "--config-dir", cfgDir)
		evoTestAssertFailure(t, listRes, "list", "io_error", "store io failed", 3)
		evoTestAssertNoLeak(t, listRes, projectID, cfgDir, e.dataDir, projectDir, eventsPath, e.base)

		statusRes := evoTestRun(t, deps, "experience", "status", "--config-dir", cfgDir)
		evoTestAssertFailure(t, statusRes, "status", "io_error", "store io failed", 3)
		evoTestAssertNoLeak(t, statusRes, projectID, cfgDir, e.dataDir, projectDir, eventsPath, e.base)
	})

	t.Run("validation secret conflict query and not-found exit codes", func(t *testing.T) {
		e := evoTestNewEnv(t)
		const projectID = "project-cli-errors"
		cfgDir := filepath.Join(e.base, "config-errors")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, projectID))
		deps := e.deps()

		validFile := evoTestCaptureFile(t, e, "capture-errors.json",
			evoTestCaptureInput("evt_cli_err_0001", "bugfix", "First conflict summary"))

		badCapture := evoTestFile(t, e, "capture-invalid.json", `{"task_summary":"INVALID_CAPTURE_SENTINEL_301"}`)
		res := evoTestRun(t, deps,
			"experience", "capture", "--file", badCapture, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "invalid_capture", "input rejected", 4)
		evoTestAssertNoLeak(t, res, "INVALID_CAPTURE_SENTINEL_301", badCapture, cfgDir, e.dataDir, e.base)

		secretInput := evoTestCaptureInput("evt_cli_err_secret_0001", "bugfix", "Fix parser")
		secretInput.Outcome.Evidence = "Authorization: FAKE_TEST_ONLY_AUTH_0001"
		secretFile := evoTestCaptureFile(t, e, "capture-secret.json", secretInput)
		res = evoTestRun(t, deps,
			"experience", "capture", "--file", secretFile, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "sensitive_data", "sensitive data rejected", 4)
		evoTestAssertNoLeak(t, res, "FAKE_TEST_ONLY_AUTH_0001", "Authorization", secretFile, cfgDir, e.dataDir, e.base)

		first := evoTestRun(t, deps,
			"experience", "capture", "--file", validFile, "--config-dir", cfgDir)
		evoTestAssertSuccess(t, first, "capture", 0)

		conflictFile := evoTestCaptureFile(t, e, "capture-conflict.json",
			evoTestCaptureInput("evt_cli_err_0001", "bugfix", "Different conflict summary"))
		res = evoTestRun(t, deps,
			"experience", "capture", "--file", conflictFile, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "id_conflict", "identifier conflict", 4)
		evoTestAssertNoLeak(t, res, "Different conflict summary", conflictFile, cfgDir, e.dataDir, e.base)

		badQueryFile := evoTestFile(t, e, "query-bad.json", `{"project_id":"","task_class":"BAD CLASS","tags":[],"query":"x"}`)
		res = evoTestRun(t, deps,
			"experience", "recall", "--query-file", badQueryFile, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "recall", "invalid_query", "query rejected", 4)
		evoTestAssertNoLeak(t, res, "BAD CLASS", badQueryFile, cfgDir, e.dataDir, e.base)

		malformedQuery := evoTestFile(t, e, "query-malformed.json", `{"project_id":"","task_class":`)
		res = evoTestRun(t, deps,
			"experience", "recall", "--query-file", malformedQuery, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "recall", "invalid_query", "query rejected", 4)
		evoTestAssertNoLeak(t, res, malformedQuery, cfgDir, e.dataDir, e.base)

		unknownID := "exp_" + strings.Repeat("f", 32)
		res = evoTestRun(t, deps,
			"experience", "retire", "--id", unknownID, "--reason", "user_request", "--actor", "human",
			"--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "retire", "not_found", "target not found", 4)
		evoTestAssertNoLeak(t, res, unknownID, cfgDir, e.dataDir, e.base)

		res = evoTestRun(t, deps,
			"experience", "retire", "--id", "not-a-record-id", "--reason", "user_request", "--actor", "human",
			"--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "retire", "invalid_query", "query rejected", 4)
		evoTestAssertNoLeak(t, res, "not-a-record-id", cfgDir, e.dataDir, e.base)

		res = evoTestRun(t, deps,
			"experience", "retire", "--id", unknownID, "--reason", "bogus", "--actor", "human",
			"--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "retire", "invalid_query", "query rejected", 4)

		res = evoTestRun(t, deps,
			"experience", "retire", "--id", unknownID, "--reason", "user_request", "--actor", "bogus",
			"--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "retire", "invalid_query", "query rejected", 4)
	})

	t.Run("query required keys", func(t *testing.T) {
		e := evoTestNewEnv(t)
		cfgDir := filepath.Join(e.base, "config-query-keys")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, "project-cli-query-keys"))
		deps := e.deps()

		cases := []struct {
			name string
			raw  string
		}{
			{name: "empty object", raw: `{}`},
			{name: "missing project_id", raw: `{"task_class":"bugfix","tags":[],"query":"x"}`},
			{name: "missing task_class", raw: `{"project_id":"","tags":[],"query":"x"}`},
			{name: "missing tags", raw: `{"project_id":"","task_class":"bugfix","query":"x"}`},
			{name: "missing query", raw: `{"project_id":"","task_class":"bugfix","tags":[]}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				path := evoTestFile(t, e, "query-missing-"+strings.ReplaceAll(tc.name, " ", "-")+".json", tc.raw)
				res := evoTestRun(t, deps,
					"experience", "recall", "--query-file", path, "--config-dir", cfgDir)
				evoTestAssertFailure(t, res, "recall", "invalid_query", "query rejected", 4)
				evoTestAssertNoLeak(t, res, path, cfgDir, e.dataDir, e.base)
			})
		}
	})
}

func TestEvolutionCLI_ExitCodeContract(t *testing.T) {
	contractExits := map[int]bool{0: true, 2: true, 3: true, 4: true}
	assertContractExit := func(t *testing.T, name string, exit int) {
		t.Helper()
		if !contractExits[exit] {
			t.Fatalf("%s exit = %d, want one of {0, 2, 3, 4}", name, exit)
		}
	}

	t.Run("failure table uses only contract exits", func(t *testing.T) {
		cases := []struct {
			name    string
			failure cliFailure
			code    string
			message string
			exit    int
		}{
			{"invalid arguments", cliFailureInvalidArguments, "invalid_arguments", "invalid command arguments", 2},
			{"invalid config", cliFailureInvalidConfig, "invalid_config", "configuration rejected", 2},
			{"mode disabled", cliFailureModeDisabled, "mode_disabled", "experience disabled", 2},
			{"scope rejected", cliFailureScopeRejected, "scope_rejected", "scope rejected", 2},
			{"kill switch", cliFailureKillSwitch, "kill_switch", "kill switch active", 2},
			{"store busy", cliFailureStoreBusy, "store_busy", "store busy", 3},
			{"corrupt store", cliFailureCorruptStore, "corrupt_store", "store corrupt", 3},
			{"io error", cliFailureIO, "io_error", "store io failed", 3},
			{"invalid capture", cliFailureInvalidCapture, "invalid_capture", "input rejected", 4},
			{"sensitive data", cliFailureSensitiveData, "sensitive_data", "sensitive data rejected", 4},
			{"id conflict", cliFailureIDConflict, "id_conflict", "identifier conflict", 4},
			{"invalid query", cliFailureInvalidQuery, "invalid_query", "query rejected", 4},
			{"not found", cliFailureNotFound, "not_found", "target not found", 4},
			{"internal", cliFailureInternal, "internal_error", "command failed", 3},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if tc.failure.code != tc.code || tc.failure.message != tc.message || tc.failure.exit != tc.exit {
					t.Fatalf("failure = %+v, want code=%q message=%q exit=%d", tc.failure, tc.code, tc.message, tc.exit)
				}
				assertContractExit(t, tc.name, tc.failure.exit)
				var buf bytes.Buffer
				exit := writeCLIFailure(&buf, "list", tc.failure)
				if exit != tc.exit {
					t.Fatalf("writeCLIFailure exit = %d, want %d", exit, tc.exit)
				}
				assertContractExit(t, tc.name, exit)
				if !strings.HasSuffix(buf.String(), "\n") || strings.Count(buf.String(), "\n") != 1 {
					t.Fatalf("failure envelope is not one line: %q", buf.String())
				}
			})
		}
	})

	t.Run("mapCLIError covers every sentinel and default branch", func(t *testing.T) {
		sentinels := []struct {
			name    string
			err     error
			code    string
			message string
			exit    int
		}{
			{"ErrInvalidConfig", experience.ErrInvalidConfig, "invalid_config", "configuration rejected", 2},
			{"ErrDisabled", experience.ErrDisabled, "mode_disabled", "experience disabled", 2},
			{"ErrScopeRejected", experience.ErrScopeRejected, "scope_rejected", "scope rejected", 2},
			{"ErrKillSwitch", experience.ErrKillSwitch, "kill_switch", "kill switch active", 2},
			{"ErrStoreBusy", experience.ErrStoreBusy, "store_busy", "store busy", 3},
			{"ErrCorruptStore", experience.ErrCorruptStore, "corrupt_store", "store corrupt", 3},
			{"ErrIO", experience.ErrIO, "io_error", "store io failed", 3},
			{"ErrSensitiveData", experience.ErrSensitiveData, "sensitive_data", "sensitive data rejected", 4},
			{"ErrInvalidCapture", experience.ErrInvalidCapture, "invalid_capture", "input rejected", 4},
			{"ErrIDConflict", experience.ErrIDConflict, "id_conflict", "identifier conflict", 4},
			{"ErrInvalidQuery", experience.ErrInvalidQuery, "invalid_query", "query rejected", 4},
			{"ErrNotFound", experience.ErrNotFound, "not_found", "target not found", 4},
		}
		for _, tc := range sentinels {
			for _, wrapped := range []bool{false, true} {
				name := tc.name
				err := tc.err
				if wrapped {
					name += "/wrapped"
					err = fmt.Errorf("wrapped: %w", tc.err)
				}
				t.Run(name, func(t *testing.T) {
					got := mapCLIError(err)
					if got.code != tc.code || got.message != tc.message || got.exit != tc.exit {
						t.Fatalf("mapCLIError(%v) = %+v, want code=%q message=%q exit=%d", err, got, tc.code, tc.message, tc.exit)
					}
					assertContractExit(t, name, got.exit)
				})
			}
		}

		internalSentinel := "CLI_INTERNAL_MAP_SENTINEL_4d8c"
		internalErr := errors.New(internalSentinel)
		internalCases := []struct {
			name string
			err  error
		}{
			{"arbitrary non-sentinel error", internalErr},
			{"wrapped non-sentinel error", fmt.Errorf("outer: %w", internalErr)},
			{"nil error", nil},
		}
		for _, tc := range internalCases {
			t.Run(tc.name, func(t *testing.T) {
				got := mapCLIError(tc.err)
				if got.code != "internal_error" || got.message != "command failed" || got.exit != 3 {
					t.Fatalf("mapCLIError(%v) = %+v, want internal_error/command failed/exit 3", tc.err, got)
				}
				assertContractExit(t, tc.name, got.exit)
				var buf bytes.Buffer
				exit := writeCLIFailure(&buf, "list", got)
				if exit != 3 {
					t.Fatalf("writeCLIFailure internal exit = %d, want 3", exit)
				}
				if strings.Contains(buf.String(), internalSentinel) {
					t.Fatalf("internal error output leaked raw error: %q", buf.String())
				}
			})
		}

		t.Run("deterministic sentinel priority", func(t *testing.T) {
			priorityCases := []struct {
				name string
				err  error
				code string
				exit int
			}{
				{"corrupt before io", fmt.Errorf("%w: %w", experience.ErrCorruptStore, experience.ErrIO), "corrupt_store", 3},
				{"io before validation", fmt.Errorf("%w: %w", experience.ErrIO, experience.ErrInvalidCapture), "io_error", 3},
				{"sensitive before capture", fmt.Errorf("%w: %w", experience.ErrSensitiveData, experience.ErrInvalidCapture), "sensitive_data", 4},
			}
			for _, tc := range priorityCases {
				got := mapCLIError(tc.err)
				if got.code != tc.code || got.exit != tc.exit {
					t.Fatalf("%s: mapCLIError = %+v, want code=%q exit=%d", tc.name, got, tc.code, tc.exit)
				}
				assertContractExit(t, tc.name, got.exit)
			}
		})
	})

	t.Run("normalizeCLIExit keeps documented codes only", func(t *testing.T) {
		for _, exit := range []int{0, 2, 3, 4} {
			if got := normalizeCLIExit(exit); got != exit {
				t.Fatalf("normalizeCLIExit(%d) = %d, want %d", exit, got, exit)
			}
		}
		for _, exit := range []int{-1, 1, 5, 99} {
			if got := normalizeCLIExit(exit); got != 3 {
				t.Fatalf("normalizeCLIExit(%d) = %d, want 3", exit, got)
			}
		}
	})

	t.Run("write failures stay in the contract table", func(t *testing.T) {
		writeSentinel := "CLI_OUTPUT_WRITE_SENTINEL_8a1f"
		failing := evoTestFailingWriter{err: errors.New(writeSentinel)}
		statusData := cliStatusData{Mode: "observe"}

		if got := writeCLISuccess(failing, "status", statusData, 0); got != 3 {
			t.Fatalf("writeCLISuccess with failing writer = %d, want 3", got)
		}
		if got := writeCLISuccess(failing, "status", statusData, 3); got != 3 {
			t.Fatalf("writeCLISuccess with failing writer and exit 3 = %d, want 3", got)
		}
		if got := writeCLISuccess(io.Discard, "status", statusData, 1); got != 3 {
			t.Fatalf("writeCLISuccess with undocumented exit 1 = %d, want 3", got)
		}
		if got := writeCLISuccess(io.Discard, "status", statusData, 7); got != 3 {
			t.Fatalf("writeCLISuccess with undocumented exit 7 = %d, want 3", got)
		}
		if got := writeCLISuccess(io.Discard, "status", make(chan int), 0); got != 3 {
			t.Fatalf("writeCLISuccess with unmarshalable data = %d, want 3", got)
		}
		if got := writeCLIFailure(failing, "experience", cliFailureInvalidArguments); got != 2 {
			t.Fatalf("writeCLIFailure with failing writer = %d, want 2", got)
		}
		if got := writeCLIFailure(io.Discard, "status", cliFailure{code: "internal_error", message: "command failed", exit: 1}); got != 3 {
			t.Fatalf("writeCLIFailure with undocumented exit 1 = %d, want 3", got)
		}

		e := evoTestNewEnv(t)
		cfgDir := filepath.Join(e.base, "config-output-write")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, "project-cli-output-write"))
		var stderr bytes.Buffer
		exit := runEvolutionCLI(
			[]string{"experience", "status", "--config-dir", cfgDir},
			strings.NewReader(""), failing, &stderr, e.deps(),
		)
		if exit != 3 {
			t.Fatalf("runEvolutionCLI successful status with failing writer = %d, want 3", exit)
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr must stay empty on output write failure, got %q", stderr.String())
		}
		exit = runEvolutionCLI(
			[]string{"experience", "status"},
			strings.NewReader(""), failing, &stderr, e.deps(),
		)
		if exit != 2 {
			t.Fatalf("runEvolutionCLI usage failure with failing writer = %d, want 2", exit)
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr must stay empty on failure envelope write error, got %q", stderr.String())
		}
		if strings.Contains(stderr.String(), writeSentinel) {
			t.Fatalf("stderr leaked raw write error: %q", stderr.String())
		}
	})
}

func TestEvolutionCLI_InputAvailabilityAndExitCodes(t *testing.T) {
	e := evoTestNewEnv(t)
	const (
		projectID    = "project-cli-input-availability"
		pathSentinel = "CLI_INPUT_AVAILABILITY_PATH_SENTINEL_3f9a"
	)
	cfgDir := filepath.Join(e.base, "config-input-availability")
	evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, projectID))
	deps := e.deps()

	t.Run("nonexistent capture file is invalid_arguments exit 2", func(t *testing.T) {
		missing := filepath.Join(e.base, "missing-capture", pathSentinel+".json")
		res := evoTestRun(t, deps,
			"experience", "capture", "--file", missing, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, pathSentinel, missing, cfgDir, e.dataDir, e.workspace, e.base, projectID)
	})

	t.Run("nonexistent query file is invalid_arguments exit 2", func(t *testing.T) {
		missing := filepath.Join(e.base, "missing-query", "query-"+pathSentinel+".json")
		res := evoTestRun(t, deps,
			"experience", "recall", "--query-file", missing, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "recall", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, pathSentinel, missing, cfgDir, e.dataDir, e.workspace, e.base, projectID)
	})

	t.Run("directory input paths are invalid_arguments exit 2", func(t *testing.T) {
		dir := filepath.Join(e.base, "input-directory-"+pathSentinel)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir input directory: %v", err)
		}
		res := evoTestRun(t, deps,
			"experience", "capture", "--file", dir, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, pathSentinel, dir, cfgDir, e.dataDir, e.workspace, e.base, projectID)

		res = evoTestRun(t, deps,
			"experience", "recall", "--query-file", dir, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "recall", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, pathSentinel, dir, cfgDir, e.dataDir, e.workspace, e.base, projectID)
	})

	t.Run("stdin read failure is invalid_arguments exit 2", func(t *testing.T) {
		const readSentinel = "CLI_STDIN_READ_SENTINEL_6b2d"
		reader := evoTestFailingReader{err: errors.New(readSentinel)}
		res := evoTestRunWithReader(t, deps, reader,
			"experience", "capture", "--file", "-", "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, readSentinel, cfgDir, e.dataDir, e.workspace, e.base, projectID)

		res = evoTestRunWithReader(t, deps, reader,
			"experience", "recall", "--query-file", "-", "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "recall", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, readSentinel, cfgDir, e.dataDir, e.workspace, e.base, projectID)
	})

	t.Run("readable malformed JSON remains validation exit 4", func(t *testing.T) {
		const malformedSentinel = "CLI_INPUT_MALFORMED_SENTINEL_5c8e"
		capturePath := evoTestFile(t, e, "capture-input-malformed.json",
			`{"task_summary":"`+malformedSentinel+`",`)
		res := evoTestRun(t, deps,
			"experience", "capture", "--file", capturePath, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "invalid_capture", "input rejected", 4)
		evoTestAssertNoLeak(t, res, malformedSentinel, capturePath, cfgDir, e.dataDir, e.workspace, e.base, projectID)

		queryPath := evoTestFile(t, e, "query-input-malformed.json",
			`{"query":"`+malformedSentinel+`",`)
		res = evoTestRun(t, deps,
			"experience", "recall", "--query-file", queryPath, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "recall", "invalid_query", "query rejected", 4)
		evoTestAssertNoLeak(t, res, malformedSentinel, queryPath, cfgDir, e.dataDir, e.workspace, e.base, projectID)
	})
}

func TestEvolutionCLI_DoesNotExposeSecrets(t *testing.T) {
	e := evoTestNewEnv(t)
	deps := e.deps()
	const (
		authSentinel       = "Authorization: FAKE_TEST_ONLY_AUTH_0001"
		assignmentSentinel = "api_key = \"FAKE_TEST_ONLY_ASSIGNMENT_APIKEY_0013\""
		passwordSentinel   = "password: FAKE_TEST_ONLY_ASSIGNMENT_PASSWORD_0014"
		malformedSentinel  = "CLI_MALFORMED_JSON_SENTINEL_8a7f"
		flagSentinel       = "CLI_RAW_FLAG_SENTINEL_9c2d"
		filePathSentinel   = "CLI_BAD_FILE_PATH_SENTINEL_7e1b"
		configPathSentinel = "CLI_BAD_CONFIG_PATH_SENTINEL_5d3c"
	)

	t.Run("capture secret and private evidence rejected without echo", func(t *testing.T) {
		cfgDir := filepath.Join(e.base, "config-secret")
		const projectID = "project-cli-secret-raw-id"
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, projectID))

		in := evoTestCaptureInput("evt_cli_secret_0001", "bugfix", "Fix parser for "+authSentinel)
		in.FinalAnswer = "Answer includes " + assignmentSentinel
		in.Outcome.Evidence = authSentinel
		path := evoTestCaptureFile(t, e, "capture-secret-input.json", in)
		res := evoTestRun(t, deps,
			"experience", "capture", "--file", path, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "sensitive_data", "sensitive data rejected", 4)
		evoTestAssertNoLeak(t, res, authSentinel, "FAKE_TEST_ONLY_AUTH_0001", assignmentSentinel,
			"FAKE_TEST_ONLY_ASSIGNMENT_APIKEY_0013", "Fix parser for", path, cfgDir, e.dataDir, e.workspace, e.base, projectID)

		in2 := evoTestCaptureInput("evt_cli_secret_0002", "bugfix", "Fix parser for private evidence")
		in2.Outcome.Evidence = passwordSentinel
		path2 := evoTestCaptureFile(t, e, "capture-secret-input-2.json", in2)
		res = evoTestRun(t, deps,
			"experience", "capture", "--file", path2, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "sensitive_data", "sensitive data rejected", 4)
		evoTestAssertNoLeak(t, res, passwordSentinel, "FAKE_TEST_ONLY_ASSIGNMENT_PASSWORD_0014",
			"private evidence", path2, cfgDir, e.dataDir, e.workspace, e.base, projectID)
	})

	t.Run("config projectId credentials rejected without echo", func(t *testing.T) {
		cfgDir := filepath.Join(e.base, "config-credential")
		const credentialID = "https://fake-user:FAKE_TEST_ONLY_URL_PASS_0017@example.invalid/repo.git"
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, credentialID))
		res := evoTestRun(t, deps, "experience", "list", "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "list", "scope_rejected", "scope rejected", 2)
		evoTestAssertNoLeak(t, res, credentialID, "fake-user", "FAKE_TEST_ONLY_URL_PASS_0017",
			"example.invalid", cfgDir, e.dataDir, e.workspace, e.base)
	})

	t.Run("malformed JSON sentinel not echoed", func(t *testing.T) {
		cfgDir := filepath.Join(e.base, "config-malformed-sentinel")
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, "project-cli-malformed"))

		capturePath := evoTestFile(t, e, "capture-malformed-sentinel.json",
			`{"task_summary":"`+malformedSentinel+`",`)
		res := evoTestRun(t, deps,
			"experience", "capture", "--file", capturePath, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "invalid_capture", "input rejected", 4)
		evoTestAssertNoLeak(t, res, malformedSentinel, capturePath, cfgDir, e.dataDir, e.workspace, e.base)

		queryPath := evoTestFile(t, e, "query-malformed-sentinel.json",
			`{"query":"`+malformedSentinel+`",`)
		res = evoTestRun(t, deps,
			"experience", "recall", "--query-file", queryPath, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "recall", "invalid_query", "query rejected", 4)
		evoTestAssertNoLeak(t, res, malformedSentinel, queryPath, cfgDir, e.dataDir, e.workspace, e.base)
	})

	t.Run("bad paths flags and arguments not echoed", func(t *testing.T) {
		cfgDir := filepath.Join(e.base, "config-safe-paths")
		const projectID = "project-cli-safe-paths-raw"
		evoTestWriteConfig(t, cfgDir, evoTestDefaultConfig("observe", e.dataDir, projectID))

		badCapturePath := filepath.Join(e.base, "missing", filePathSentinel+".json")
		res := evoTestRun(t, deps,
			"experience", "capture", "--file", badCapturePath, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "capture", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, filePathSentinel, badCapturePath, cfgDir, e.dataDir, e.workspace, e.base, projectID)

		badQueryPath := filepath.Join(e.base, "missing", "query-"+filePathSentinel+".json")
		res = evoTestRun(t, deps,
			"experience", "recall", "--query-file", badQueryPath, "--config-dir", cfgDir)
		evoTestAssertFailure(t, res, "recall", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, filePathSentinel, badQueryPath, cfgDir, e.dataDir, e.workspace, e.base, projectID)

		badConfigDir := filepath.Join(e.base, "missing", configPathSentinel)
		res = evoTestRun(t, deps, "experience", "status", "--config-dir", badConfigDir)
		evoTestAssertFailure(t, res, "status", "invalid_config", "configuration rejected", 2)
		evoTestAssertNoLeak(t, res, configPathSentinel, badConfigDir, e.dataDir, e.workspace, e.base)

		res = evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgDir, "--unknown-flag", flagSentinel)
		evoTestAssertFailure(t, res, "list", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, flagSentinel, cfgDir, e.dataDir, e.workspace, e.base, projectID)

		res = evoTestRun(t, deps,
			"experience", "status", "--config-dir", cfgDir, flagSentinel)
		evoTestAssertFailure(t, res, "status", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, flagSentinel, cfgDir, e.dataDir, e.workspace, e.base, projectID)

		res = evoTestRun(t, deps, "experience", flagSentinel)
		evoTestAssertFailure(t, res, "experience", "invalid_arguments", "invalid command arguments", 2)
		evoTestAssertNoLeak(t, res, flagSentinel, cfgDir, e.dataDir, e.workspace, e.base)
	})
}

func TestEvolutionCLI_ProjectIsolation(t *testing.T) {
	e := evoTestNewEnv(t)
	const (
		projectA = "project-cli-ALPHA-raw-id-42"
		projectB = "project-cli-BETA-raw-id-99"
	)
	cfgA := filepath.Join(e.base, "config-a")
	cfgB := filepath.Join(e.base, "config-b")
	cfgEmpty := filepath.Join(e.base, "config-empty-project")
	evoTestWriteConfig(t, cfgA, evoTestDefaultConfig("observe", e.dataDir, projectA))
	evoTestWriteConfig(t, cfgB, evoTestDefaultConfig("observe", e.dataDir, projectB))
	evoTestWriteConfig(t, cfgEmpty, evoTestDefaultConfig("observe", e.dataDir, ""))
	deps := e.deps()

	secretAlphaSummary := "Alpha-only task summary 7f3a"
	capturePath := evoTestCaptureFile(t, e, "capture-alpha.json",
		evoTestCaptureInput("evt_cli_alpha_0001", "bugfix", secretAlphaSummary))
	captureRes := evoTestRun(t, deps,
		"experience", "capture", "--file", capturePath, "--config-dir", cfgA)
	captureData := evoTestAssertSuccess(t, captureRes, "capture", 0)
	recordA, _ := captureData["id"].(string)
	if recordA == "" {
		t.Fatal("capture A returned empty record id")
	}
	evoTestAssertNoLeak(t, captureRes, projectA, projectB, cfgA, capturePath, e.workspace, e.dataDir, e.base)

	t.Run("A sees only A and B sees no A data", func(t *testing.T) {
		resA := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgA, "--project-id", projectA)
		dataA := evoTestAssertSuccess(t, resA, "list", 0)
		recordsA, ok := dataA["records"].([]any)
		if !ok || len(recordsA) != 1 {
			t.Fatalf("A list records = %#v, want record %q", dataA["records"], recordA)
		}
		record, ok := recordsA[0].(map[string]any)
		if !ok || record["id"] != recordA {
			t.Fatalf("A list records = %#v, want record %q", dataA["records"], recordA)
		}
		if !strings.Contains(resA.stdout, secretAlphaSummary) {
			t.Fatalf("A list missing A content: %s", resA.stdout)
		}
		evoTestAssertNoLeak(t, resA, projectA, projectB, cfgA, e.dataDir, e.workspace, e.base)

		resB := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgB)
		dataB := evoTestAssertSuccess(t, resB, "list", 0)
		if got, ok := dataB["records"].([]any); !ok || len(got) != 0 {
			t.Fatalf("B list records = %#v, want []", dataB["records"])
		}
		if strings.Contains(resB.stdout, secretAlphaSummary) || strings.Contains(resB.stdout, recordA) {
			t.Fatalf("B list leaked A data: %s", resB.stdout)
		}
		evoTestAssertNoLeak(t, resB, projectA, projectB, cfgB, e.dataDir, e.workspace, e.base)

		queryB := evoTestQueryFile(t, e, "query-b.json", "", "bugfix", "Alpha-only", []string{})
		recallB := evoTestRun(t, deps,
			"experience", "recall", "--query-file", queryB, "--config-dir", cfgB)
		dataRecallB := evoTestAssertSuccess(t, recallB, "recall", 0)
		if got, ok := dataRecallB["hits"].([]any); !ok || len(got) != 0 {
			t.Fatalf("B recall hits = %#v, want []", dataRecallB["hits"])
		}
		if strings.Contains(recallB.stdout, secretAlphaSummary) || strings.Contains(recallB.stdout, recordA) {
			t.Fatalf("B recall leaked A data: %s", recallB.stdout)
		}
		evoTestAssertNoLeak(t, recallB, projectA, projectB, cfgB, queryB, e.dataDir, e.workspace, e.base)

		statusB := evoTestRun(t, deps,
			"experience", "status", "--config-dir", cfgB)
		evoTestStatusData(t, statusB, 0, "observe", false, false, false, false)
		evoTestAssertNoLeak(t, statusB, projectA, projectB, cfgB, e.dataDir, e.workspace, e.base)

		statusA := evoTestRun(t, deps,
			"experience", "status", "--config-dir", cfgA)
		evoTestStatusData(t, statusA, 0, "observe", false, false, false, true)
	})
}

func TestEvolutionCLI_ProjectIsolation_FlagsAndQueryScope(t *testing.T) {
	e := evoTestNewEnv(t)
	const (
		projectA = "project-cli-SCOPE-ALPHA-raw"
		projectB = "project-cli-SCOPE-BETA-raw"
	)
	cfgA := filepath.Join(e.base, "config-scope-a")
	cfgB := filepath.Join(e.base, "config-scope-b")
	cfgEmpty := filepath.Join(e.base, "config-scope-empty")
	evoTestWriteConfig(t, cfgA, evoTestDefaultConfig("observe", e.dataDir, projectA))
	evoTestWriteConfig(t, cfgB, evoTestDefaultConfig("observe", e.dataDir, projectB))
	evoTestWriteConfig(t, cfgEmpty, evoTestDefaultConfig("observe", e.dataDir, ""))
	deps := e.deps()

	const summary = "Scoped alpha task summary c41b"
	capturePath := evoTestCaptureFile(t, e, "capture-scope-alpha.json",
		evoTestCaptureInput("evt_cli_scope_0001", "bugfix", summary))
	captureRes := evoTestRun(t, deps,
		"experience", "capture", "--file", capturePath, "--config-dir", cfgA, "--project-id", projectA)
	evoTestAssertSuccess(t, captureRes, "capture", 0)
	evoTestAssertNoLeak(t, captureRes, projectA, projectB, cfgA, capturePath, e.dataDir, e.workspace, e.base)

	t.Run("config fixed projectId requires identical flag", func(t *testing.T) {
		mismatch := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgA, "--project-id", projectB)
		evoTestAssertFailure(t, mismatch, "list", "scope_rejected", "scope rejected", 2)
		evoTestAssertNoLeak(t, mismatch, projectA, projectB, cfgA, cfgB, e.dataDir, e.workspace, e.base)

		emptyFlag := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgA, "--project-id", "")
		evoTestAssertFailure(t, emptyFlag, "list", "scope_rejected", "scope rejected", 2)
		evoTestAssertNoLeak(t, emptyFlag, projectA, projectB, cfgA, e.dataDir, e.workspace, e.base)

		equalFlag := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgA, "--project-id", projectA)
		data := evoTestAssertSuccess(t, equalFlag, "list", 0)
		if got, ok := data["records"].([]any); !ok || len(got) != 1 {
			t.Fatalf("equal project flag list records = %#v, want 1", data["records"])
		}
		evoTestAssertNoLeak(t, equalFlag, projectA, projectB, cfgA, e.dataDir, e.workspace, e.base)
	})

	t.Run("empty config projectId uses explicit flag", func(t *testing.T) {
		res := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgEmpty, "--project-id", projectA)
		data := evoTestAssertSuccess(t, res, "list", 0)
		if got, ok := data["records"].([]any); !ok || len(got) != 1 {
			t.Fatalf("empty-config explicit flag list records = %#v, want 1", data["records"])
		}
		if !strings.Contains(res.stdout, summary) {
			t.Fatalf("empty-config explicit flag list missing A record: %s", res.stdout)
		}
		evoTestAssertNoLeak(t, res, projectA, projectB, cfgEmpty, e.dataDir, e.workspace, e.base)

		empty := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgEmpty, "--project-id", "")
		evoTestAssertFailure(t, empty, "list", "scope_rejected", "scope rejected", 2)
		evoTestAssertNoLeak(t, empty, projectA, projectB, cfgEmpty, e.dataDir, e.workspace, e.base)
	})

	t.Run("query file project_id mismatch is scope_rejected", func(t *testing.T) {
		mismatchQuery := evoTestQueryFile(t, e, "query-scope-mismatch.json", projectB, "bugfix", "Scoped alpha", []string{})
		res := evoTestRun(t, deps,
			"experience", "recall", "--query-file", mismatchQuery, "--config-dir", cfgA)
		evoTestAssertFailure(t, res, "recall", "scope_rejected", "scope rejected", 2)
		evoTestAssertNoLeak(t, res, projectA, projectB, cfgA, mismatchQuery, e.dataDir, e.workspace, e.base)

		emptyProjectQuery := evoTestQueryFile(t, e, "query-scope-empty.json", "", "bugfix", "Scoped alpha", []string{})
		res = evoTestRun(t, deps,
			"experience", "recall", "--query-file", emptyProjectQuery, "--config-dir", cfgA)
		data := evoTestAssertSuccess(t, res, "recall", 0)
		if got, ok := data["hits"].([]any); !ok || len(got) != 1 {
			t.Fatalf("empty-project query hits = %#v, want 1", data["hits"])
		}
		if !strings.Contains(res.stdout, summary) {
			t.Fatalf("empty-project query did not bind A project: %s", res.stdout)
		}
		evoTestAssertNoLeak(t, res, projectA, projectB, cfgA, emptyProjectQuery, e.dataDir, e.workspace, e.base)

		matchProjectQuery := evoTestQueryFile(t, e, "query-scope-match.json", projectA, "bugfix", "Scoped alpha", []string{})
		res = evoTestRun(t, deps,
			"experience", "recall", "--query-file", matchProjectQuery, "--config-dir", cfgA)
		data = evoTestAssertSuccess(t, res, "recall", 0)
		if got, ok := data["hits"].([]any); !ok || len(got) != 1 {
			t.Fatalf("matching-project query hits = %#v, want 1", data["hits"])
		}
		evoTestAssertNoLeak(t, res, projectA, projectB, cfgA, matchProjectQuery, e.dataDir, e.workspace, e.base)
	})

	t.Run("config isolation ignores decoy config files", func(t *testing.T) {
		// Decoy config files outside the explicit --config-dir must be ignored.
		evoTestWriteFile(t, filepath.Join(e.workspace, "config.yaml"),
			fmt.Sprintf("experience:\n  mode: \"off\"\n  dir: %q\n  projectId: \"decoy-workspace-project\"\n", e.dataDir))
		evoTestWriteFile(t, filepath.Join(e.base, "config.yaml"),
			fmt.Sprintf("experience:\n  mode: \"off\"\n  dir: %q\n  projectId: \"decoy-base-project\"\n", e.dataDir))

		res := evoTestRun(t, deps,
			"experience", "list", "--config-dir", cfgA)
		data := evoTestAssertSuccess(t, res, "list", 0)
		if got, ok := data["records"].([]any); !ok || len(got) != 1 {
			t.Fatalf("explicit config-dir was ignored or decoy used: records=%#v", data["records"])
		}
		if !strings.Contains(res.stdout, summary) {
			t.Fatalf("explicit config-dir A did not read A data: %s", res.stdout)
		}
		statusRes := evoTestRun(t, deps,
			"experience", "status", "--config-dir", cfgA)
		evoTestStatusData(t, statusRes, 0, "observe", false, false, false, true)
		evoTestAssertNoLeak(t, res, "decoy-workspace-project", "decoy-base-project", projectA, projectB, cfgA, e.dataDir, e.workspace, e.base)
		evoTestAssertNoLeak(t, statusRes, "decoy-workspace-project", "decoy-base-project", projectA, projectB, cfgA, e.dataDir, e.workspace, e.base)
	})
}
