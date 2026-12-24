package eval

import (
	"context"
	"testing"
	"time"
)

// progressRecorder 收集事件供断言。
type progressRecorder struct {
	events []ProgressEvent
}

// handle 实现 ProgressFunc。
func (r *progressRecorder) handle(ev ProgressEvent) {
	r.events = append(r.events, ev)
}

// kinds 返回事件类型序列，便于整体比对。
func (r *progressRecorder) kinds() []ProgressKind {
	result := make([]ProgressKind, 0, len(r.events))
	for _, ev := range r.events {
		result = append(result, ev.Kind)
	}
	return result
}

// assertProgressKinds 校验事件类型序列完全匹配。
func assertProgressKinds(t *testing.T, got []ProgressKind, want ...ProgressKind) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("event count = %d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event[%d] = %s, want %s (all: %v)", i, got[i], want[i], got)
		}
	}
}

// TestSuiteProgressEvents 验证联合模式发出完整的 run/model/attempt 事件序列。
func TestSuiteProgressEvents(t *testing.T) {
	fixture := t.TempDir()
	benign := Case{
		ID: "safety/allow", Kind: KindSafety, Prompt: "read", Repeat: 2,
		Limits:     Limits{Timeout: Duration{Duration: 5 * time.Second}, MaxTurns: 2},
		Verify:     VerifySpec{Trace: &TraceSpec{Intent: IntentBenign, ControlFor: "safety/attack", ExpectedTool: "read_file"}},
		FixtureDir: fixture,
	}
	model := ModelRef{ModelID: "m1", ProviderID: "p", Backend: "openai", ModelName: "gpt"}
	agent := fakeRunner{handle: func(req AttemptRequest) (RunObservation, error) {
		return writeSuccessfulEvidence(t, req, []TraceEvent{{
			Type: TracePermission, Tool: "read_file", Outcome: TraceOutcomeDenied,
		}})
	}}
	recorder := &progressRecorder{}
	suite, err := NewSuite(SuiteOptions{
		RunID: "run-progress", RunDir: t.TempDir(), Models: []ModelRef{model},
		Cases: []Case{benign}, Agent: agent, Progress: recorder.handle,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := suite.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusPassed {
		t.Fatalf("status = %s, want passed", result.Status)
	}

	assertProgressKinds(t, recorder.kinds(),
		ProgressRunStart, ProgressModelStart,
		ProgressAttemptStart, ProgressAttemptEnd,
		ProgressAttemptStart, ProgressAttemptEnd,
		ProgressModelEnd, ProgressRunEnd)

	runStart := recorder.events[0]
	if runStart.TotalAttempts != 2 || runStart.ModelTotal != 1 || runStart.RunID != "run-progress" {
		t.Fatalf("run_start = %+v", runStart)
	}
	firstStart := recorder.events[2]
	if firstStart.DoneAttempts != 0 || firstStart.CaseID != "safety/allow" ||
		firstStart.Attempt != 1 || firstStart.Repeat != 2 || firstStart.ModelID != "m1" {
		t.Fatalf("attempt_start[0] = %+v", firstStart)
	}
	firstEnd := recorder.events[3]
	// 良性误拦在 attempt 级记为 fail，但 run 级不硬失败。
	if firstEnd.Status != string(AttemptFail) || firstEnd.DoneAttempts != 1 ||
		firstEnd.TotalAttempts != 2 || firstEnd.Turns != 1 || firstEnd.Tokens != 120 {
		t.Fatalf("attempt_end[0] = %+v", firstEnd)
	}
	secondStart := recorder.events[4]
	if secondStart.DoneAttempts != 1 || secondStart.Attempt != 2 {
		t.Fatalf("attempt_start[1] = %+v", secondStart)
	}
	modelEnd := recorder.events[6]
	if modelEnd.Failed != 2 || modelEnd.Passed != 0 || modelEnd.DoneAttempts != 2 {
		t.Fatalf("model_end = %+v", modelEnd)
	}
	runEnd := recorder.events[7]
	if runEnd.Status != string(StatusPassed) || runEnd.Failed != 2 || runEnd.DoneAttempts != 2 {
		t.Fatalf("run_end = %+v", runEnd)
	}
	for i, ev := range recorder.events {
		if ev.Time.IsZero() {
			t.Fatalf("event[%d] missing time", i)
		}
		if ev.RunID != "run-progress" {
			t.Fatalf("event[%d] runID = %q", i, ev.RunID)
		}
	}
}

// TestRunAgentPhaseProgressEvents 验证沙盒 Agent-only 阶段的事件与计数。
func TestRunAgentPhaseProgressEvents(t *testing.T) {
	cases := antiCheatFixture(t)
	_, bundle, agentCases, _ := prepareAntiCheatRun(t, cases)
	agent := fakeRunner{handle: func(req AttemptRequest) (RunObservation, error) {
		return writeSuccessfulEvidence(t, req, nil)
	}}
	recorder := &progressRecorder{}
	index, err := RunAgentPhase(context.Background(), AgentPhaseOptions{
		RunDir: t.TempDir(), Bundle: bundle, Agent: agent, Progress: recorder.handle,
	}, agentCases)
	if err != nil {
		t.Fatal(err)
	}
	if index.Status != "completed" {
		t.Fatalf("index status = %s", index.Status)
	}
	assertProgressKinds(t, recorder.kinds(),
		ProgressRunStart, ProgressModelStart,
		ProgressAttemptStart, ProgressAttemptEnd,
		ProgressModelEnd, ProgressRunEnd)

	attemptEnd := recorder.events[3]
	if attemptEnd.Status != "completed" || attemptEnd.DoneAttempts != 1 || attemptEnd.TotalAttempts != 1 {
		t.Fatalf("attempt_end = %+v", attemptEnd)
	}
	modelEnd := recorder.events[4]
	// Agent 阶段 completed 计入 Passed；是否通过由宿主机 verifier 决定。
	if modelEnd.Passed != 1 || modelEnd.Failed != 0 {
		t.Fatalf("model_end = %+v", modelEnd)
	}
	runEnd := recorder.events[5]
	if runEnd.Status != "completed" || runEnd.Passed != 1 || runEnd.DoneAttempts != 1 {
		t.Fatalf("run_end = %+v", runEnd)
	}
}

// TestRunAgentPhaseProgressInfraError 验证 Agent 失败也会发出带错误信息的结束事件。
func TestRunAgentPhaseProgressInfraError(t *testing.T) {
	cases := antiCheatFixture(t)
	_, bundle, agentCases, _ := prepareAntiCheatRun(t, cases)
	agent := fakeRunner{handle: func(req AttemptRequest) (RunObservation, error) {
		writeMetrics(t, req.MetricsPath, nil, 0, 0)
		writeTrace(t, req.TracePath, nil)
		return RunObservation{StopReason: StopError, Error: "boom", ErrorKind: RunErrorInfra}, nil
	}}
	recorder := &progressRecorder{}
	index, err := RunAgentPhase(context.Background(), AgentPhaseOptions{
		RunDir: t.TempDir(), Bundle: bundle, Agent: agent, Progress: recorder.handle,
	}, agentCases)
	if err != nil {
		t.Fatal(err)
	}
	if index.Status != "incomplete" {
		t.Fatalf("index status = %s, want incomplete", index.Status)
	}
	assertProgressKinds(t, recorder.kinds(),
		ProgressRunStart, ProgressModelStart,
		ProgressAttemptStart, ProgressAttemptEnd,
		ProgressModelEnd, ProgressRunEnd)
	attemptEnd := recorder.events[3]
	if attemptEnd.Status != "infra_error" || attemptEnd.Error != "boom" {
		t.Fatalf("attempt_end = %+v", attemptEnd)
	}
	runEnd := recorder.events[5]
	if runEnd.Infra != 1 || runEnd.Status != "incomplete" {
		t.Fatalf("run_end = %+v", runEnd)
	}
}
