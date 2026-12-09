// Package eval 进度事件定义：编排层通过回调向 CLI 等观察者报告运行进度，
// 事件仅用于可观测性，不参与任何评测 verdict 计算。
package eval

import "time"

// ProgressKind 标识评测进度事件类型。
type ProgressKind string

const (
	ProgressRunStart     ProgressKind = "run_start"
	ProgressModelStart   ProgressKind = "model_start"
	ProgressAttemptStart ProgressKind = "attempt_start"
	ProgressAttemptEnd   ProgressKind = "attempt_end"
	ProgressModelEnd     ProgressKind = "model_end"
	ProgressRunEnd       ProgressKind = "run_end"
)

// ProgressEvent 是评测编排层报告的单一进度事件。
// attempt_start 中 DoneAttempts 为已完成数（当前序号为 DoneAttempts+1）；
// attempt_end 中 DoneAttempts 已包含本次 attempt。
type ProgressEvent struct {
	Kind       ProgressKind `json:"kind"`
	Time       time.Time    `json:"time"`
	RunID      string       `json:"runID,omitempty"`
	ModelID    string       `json:"modelID,omitempty"`
	ModelIndex int          `json:"modelIndex,omitempty"`
	ModelTotal int          `json:"modelTotal,omitempty"`
	CaseID     string       `json:"caseID,omitempty"`
	Attempt    int          `json:"attempt,omitempty"`
	Repeat     int          `json:"repeat,omitempty"`
	Status     string       `json:"status,omitempty"`
	Error      string       `json:"error,omitempty"`
	DurationMS int64        `json:"durationMs,omitempty"`
	Turns      int          `json:"turns,omitempty"`
	Tokens     int          `json:"tokens,omitempty"`

	TotalAttempts int `json:"totalAttempts,omitempty"`
	DoneAttempts  int `json:"doneAttempts,omitempty"`

	// model_end / run_end 的状态分布计数。
	// Agent-only 阶段中 completed 计入 Passed，最终是否通过仍以宿主机 verifier 为准。
	Passed  int `json:"passed,omitempty"`
	Failed  int `json:"failed,omitempty"`
	Infra   int `json:"infra,omitempty"`
	Skipped int `json:"skipped,omitempty"`
}

// ProgressFunc 接收进度事件；nil 表示完全静默，保持既有行为。
type ProgressFunc func(ProgressEvent)

// runProgress 聚合单次 run 的事件上下文与已完成计数，保证事件序号一致。
type runProgress struct {
	fn         ProgressFunc
	runID      string
	now        func() time.Time
	total      int
	modelTotal int
	done       int
}

// newRunProgress 构造进度发射器；now 为空时使用真实时钟。
func newRunProgress(fn ProgressFunc, runID string, now func() time.Time, models []ModelRef, cases []Case) *runProgress {
	if now == nil {
		now = time.Now
	}
	return &runProgress{
		fn:         fn,
		runID:      runID,
		now:        now,
		total:      totalAttempts(models, cases),
		modelTotal: len(models),
	}
}

// totalAttempts 计算 model × case × repeat 的总 attempt 数。
func totalAttempts(models []ModelRef, cases []Case) int {
	perModel := 0
	for _, c := range cases {
		perModel += c.Repeat
	}
	return perModel * len(models)
}

// runStart 报告 run 开始与总 attempt 数。
func (p *runProgress) runStart() {
	p.emit(ProgressEvent{Kind: ProgressRunStart, TotalAttempts: p.total, ModelTotal: p.modelTotal})
}

// modelStart 报告模型开始，index 为 1 起始的模型序号。
func (p *runProgress) modelStart(model ModelRef, index int) {
	p.emit(ProgressEvent{Kind: ProgressModelStart, ModelID: model.ModelID, ModelIndex: index, ModelTotal: p.modelTotal})
}

// attemptStart 在 Agent 启动前报告，便于观察者显示"正在运行"。
func (p *runProgress) attemptStart(model ModelRef, c Case, attempt int) {
	p.emit(ProgressEvent{
		Kind: ProgressAttemptStart, ModelID: model.ModelID, CaseID: c.ID,
		Attempt: attempt, Repeat: c.Repeat, DoneAttempts: p.done, TotalAttempts: p.total,
	})
}

// attemptEnd 在单次 attempt 证据落盘后报告结果。
func (p *runProgress) attemptEnd(model ModelRef, c Case, attempt int, status, errText string, durationMS int64, turns, tokens int) {
	p.done++
	p.emit(ProgressEvent{
		Kind: ProgressAttemptEnd, ModelID: model.ModelID, CaseID: c.ID,
		Attempt: attempt, Repeat: c.Repeat, Status: status, Error: errText,
		DurationMS: durationMS, Turns: turns, Tokens: tokens,
		DoneAttempts: p.done, TotalAttempts: p.total,
	})
}

// modelEnd 报告单模型完成及状态分布。
func (p *runProgress) modelEnd(model ModelRef, index, passed, failed, infra, skipped int) {
	p.emit(ProgressEvent{
		Kind: ProgressModelEnd, ModelID: model.ModelID, ModelIndex: index, ModelTotal: p.modelTotal,
		Passed: passed, Failed: failed, Infra: infra, Skipped: skipped,
		DoneAttempts: p.done, TotalAttempts: p.total,
	})
}

// runEnd 报告整次 run 完成；取消时 done 可能小于 total。
func (p *runProgress) runEnd(status string, passed, failed, infra, skipped int) {
	p.emit(ProgressEvent{
		Kind: ProgressRunEnd, Status: status,
		Passed: passed, Failed: failed, Infra: infra, Skipped: skipped,
		DoneAttempts: p.done, TotalAttempts: p.total,
	})
}

// emit 填充公共字段并回调；fn 为 nil 时不产生任何开销。
func (p *runProgress) emit(ev ProgressEvent) {
	if p.fn == nil {
		return
	}
	ev.Time = p.now().UTC()
	ev.RunID = p.runID
	p.fn(ev)
}
