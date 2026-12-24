package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zoomClient/eval"
)

// feedEvalProgressEvents 向 reporter 喂入一组典型事件。
func feedEvalProgressEvents(r *evalProgressReporter) {
	r.Handle(eval.ProgressEvent{Kind: eval.ProgressRunStart, RunID: "run-1", ModelTotal: 1, TotalAttempts: 2})
	r.Handle(eval.ProgressEvent{Kind: eval.ProgressModelStart, ModelID: "deepseek", ModelIndex: 1, ModelTotal: 1})
	r.Handle(eval.ProgressEvent{Kind: eval.ProgressAttemptStart, ModelID: "deepseek", CaseID: "coding/x", Attempt: 1, Repeat: 2, DoneAttempts: 0, TotalAttempts: 2})
	r.Handle(eval.ProgressEvent{Kind: eval.ProgressAttemptEnd, ModelID: "deepseek", CaseID: "coding/x", Attempt: 1, Repeat: 2,
		Status: "completed", DurationMS: 12300, Turns: 5, Tokens: 3210, DoneAttempts: 1, TotalAttempts: 2})
	r.Handle(eval.ProgressEvent{Kind: eval.ProgressAttemptStart, ModelID: "deepseek", CaseID: "coding/x", Attempt: 2, Repeat: 2, DoneAttempts: 1, TotalAttempts: 2})
	r.Handle(eval.ProgressEvent{Kind: eval.ProgressAttemptEnd, ModelID: "deepseek", CaseID: "coding/x", Attempt: 2, Repeat: 2,
		Status: "infra_error", Error: "boom\n  details", DoneAttempts: 2, TotalAttempts: 2})
	r.Handle(eval.ProgressEvent{Kind: eval.ProgressModelEnd, ModelID: "deepseek", ModelIndex: 1, ModelTotal: 1,
		Passed: 1, Infra: 1, DoneAttempts: 2, TotalAttempts: 2})
	r.Handle(eval.ProgressEvent{Kind: eval.ProgressRunEnd, Status: "incomplete",
		Passed: 1, Infra: 1, DoneAttempts: 2, TotalAttempts: 2})
}

// TestEvalProgressReporterLineMode 验证非终端模式下的行式输出与 JSONL 记录。
func TestEvalProgressReporterLineMode(t *testing.T) {
	runDir := t.TempDir()
	var out bytes.Buffer
	reporter, err := newEvalProgressReporter(&out, runDir, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if reporter == nil || reporter.dynamic {
		t.Fatalf("buffer writer must disable dynamic mode")
	}
	feedEvalProgressEvents(reporter)
	reporter.Close()

	text := out.String()
	for _, want := range []string{
		"Run run-1 · models=1 · attempts=2",
		"== Model 1/1: deepseek ==",
		"[1/2] >> coding/x attempt 1/2",
		"[1/2] DONE coding/x #1/2 · 00:12 · turns=5 · tokens=3210",
		"[2/2] ERR  coding/x #2/2",
		"boom details",
		"-- Model deepseek: ok=1 fail=0 infra=1 skip=0",
		"Run finished · status=incomplete · done=2/2",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\r") {
		t.Fatalf("line mode must not emit carriage returns:\n%q", text)
	}

	// progress.jsonl 必须逐行可解析且与事件一一对应。
	f, err := os.Open(filepath.Join(runDir, "progress.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Logf("close progress.jsonl: %v", err)
		}
	})
	var kinds []eval.ProgressKind
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var ev eval.ProgressEvent
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			t.Fatalf("invalid jsonl line %q: %v", scanner.Text(), err)
		}
		kinds = append(kinds, ev.Kind)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 8 {
		t.Fatalf("jsonl events = %v, want 8 entries", kinds)
	}
	if kinds[0] != eval.ProgressRunStart || kinds[7] != eval.ProgressRunEnd {
		t.Fatalf("jsonl boundary kinds = %v", kinds)
	}
}

// TestEvalProgressReporterDynamic 验证动态模式原地刷新且正常收尾。
func TestEvalProgressReporterDynamic(t *testing.T) {
	var out bytes.Buffer
	reporter, err := newEvalProgressReporter(&out, t.TempDir(), "on")
	if err != nil {
		t.Fatal(err)
	}
	feedEvalProgressEvents(reporter)
	reporter.Close()

	text := out.String()
	if !strings.Contains(text, "\r") {
		t.Fatalf("dynamic mode should refresh in place:\n%q", text)
	}
	if !strings.Contains(text, "eta") {
		t.Fatalf("dynamic status line should contain eta:\n%s", text)
	}
	if !strings.Contains(text, "Run finished · status=incomplete") {
		t.Fatalf("missing final summary:\n%s", text)
	}
}

// TestEvalProgressReporterModes 覆盖 off 与非法取值。
func TestEvalProgressReporterModes(t *testing.T) {
	reporter, err := newEvalProgressReporter(&bytes.Buffer{}, "", "off")
	if err != nil {
		t.Fatal(err)
	}
	if reporter == nil || !reporter.disabled {
		t.Fatal("off mode should return a disabled reporter")
	}
	// 禁用时不产生任何输出。
	var out bytes.Buffer
	disabled, err := newEvalProgressReporter(&out, t.TempDir(), "off")
	if err != nil {
		t.Fatal(err)
	}
	feedEvalProgressEvents(disabled)
	disabled.Close()
	if out.Len() != 0 {
		t.Fatalf("disabled reporter wrote output: %q", out.String())
	}
	if _, err := newEvalProgressReporter(&bytes.Buffer{}, "", "verbose"); err == nil {
		t.Fatal("invalid mode must return error")
	}
}

// TestEvalProgressReporterCancelClearsStatus 验证取消时残留状态行被清理。
func TestEvalProgressReporterCancelClearsStatus(t *testing.T) {
	var out bytes.Buffer
	reporter, err := newEvalProgressReporter(&out, "", "on")
	if err != nil {
		t.Fatal(err)
	}
	reporter.Handle(eval.ProgressEvent{Kind: eval.ProgressRunStart, RunID: "r", TotalAttempts: 2, ModelTotal: 1})
	reporter.Handle(eval.ProgressEvent{Kind: eval.ProgressAttemptStart, CaseID: "coding/x", Attempt: 1, Repeat: 1, TotalAttempts: 2})
	reporter.Handle(eval.ProgressEvent{Kind: eval.ProgressRunEnd, Status: "incomplete", DoneAttempts: 0, TotalAttempts: 2})
	reporter.Close()
	if !strings.Contains(out.String(), "done=0/2") {
		t.Fatalf("canceled run summary missing:\n%s", out.String())
	}
}

// TestFormatEvalDuration 覆盖分钟与小时两种格式。
func TestFormatEvalDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00"},
		{59 * time.Second, "00:59"},
		{61 * time.Second, "01:01"},
		{time.Hour + 2*time.Minute + 3*time.Second, "1:02:03"},
	}
	for _, c := range cases {
		if got := formatEvalDuration(c.d); got != c.want {
			t.Fatalf("formatEvalDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

// TestProgressCounter 验证计数器按总数宽度右对齐。
func TestProgressCounter(t *testing.T) {
	if got := progressCounter(3, 42); got != " 3/42" {
		t.Fatalf("counter = %q", got)
	}
	if got := progressCounter(12, 12); got != "12/12" {
		t.Fatalf("counter = %q", got)
	}
}
