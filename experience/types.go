// Package experience provides bounded, project-scoped capture, persistence,
// retrieval, and lifecycle management for L1 evolution.
package experience

import (
	"context"
	"time"
)

// Mode is the runtime mode of the experience library.
type Mode string

const (
	ModeOff     Mode = "off"
	ModeObserve Mode = "observe"
	ModeEnabled Mode = "enabled"
)

// Config is the injected configuration for NewService. Values are normalized
// by the service constructor; off returns a no-op before validating values.
type Config struct {
	Mode           Mode
	Dir            string
	RetentionDays  int
	TopK           int
	MaxPromptBytes int
	ProjectID      string
}

// Clock supplies the current time to the service.
type Clock interface {
	Now() time.Time
}

// IDGenerator supplies event identifiers when a capture input does not carry one.
type IDGenerator interface {
	NewID() string
}

// SecretScanner rejects text that contains high-confidence secrets or
// forbidden hidden-test sentinels.
type SecretScanner interface {
	Validate(text string) error
}

// KillSwitch reports whether evolution is disabled for a data root.
type KillSwitch interface {
	Active() (bool, error)
}

// EventStore persists append-only project events.
type EventStore interface {
	Load(ctx context.Context, projectHash string) ([]Event, error)
	Append(ctx context.Context, projectHash string, event Event) (AppendResult, error)
}

// Dependencies are the injectable collaborators of the experience service.
// Nil Clock/IDs/Scanner/KillSwitch use production defaults; nil Store uses
// NewFileStore(cfg.Dir) for observe/enabled.
type Dependencies struct {
	WorkspaceDir string
	Store        EventStore
	Clock        Clock
	IDs          IDGenerator
	Scanner      SecretScanner
	KillSwitch   KillSwitch
}

type OutcomeStatus string

const (
	OutcomeSuccess OutcomeStatus = "success"
	OutcomeFailure OutcomeStatus = "failure"
)

type OutcomeSource string

const (
	OutcomeSourceHuman    OutcomeSource = "human"
	OutcomeSourceVerifier OutcomeSource = "verifier"
)

type LessonKind string

const (
	LessonAdvice  LessonKind = "advice"
	LessonCaution LessonKind = "caution"
)

type ErrorCode string

const (
	ErrorBuildFailed        ErrorCode = "build_failed"
	ErrorTestFailed         ErrorCode = "test_failed"
	ErrorRuntime            ErrorCode = "runtime_error"
	ErrorTool               ErrorCode = "tool_error"
	ErrorPermissionDenied   ErrorCode = "permission_denied"
	ErrorTimeout            ErrorCode = "timeout"
	ErrorVerificationFailed ErrorCode = "verification_failed"
	ErrorUserRejected       ErrorCode = "user_rejected"
	ErrorOther              ErrorCode = "other"
)

type RetireReason string

const (
	RetireUserRequest RetireReason = "user_request"
	RetireIncorrect   RetireReason = "incorrect"
	RetireSensitive   RetireReason = "sensitive"
	RetirePolicy      RetireReason = "policy"
	RetireOther       RetireReason = "other"
)

type Actor string

const (
	ActorHuman    Actor = "human"
	ActorOperator Actor = "operator"
)

// CaptureInput is the allow-listed input for Service.Capture. It never carries
// raw conversations, ReasoningContent, full tool outputs, or file contents.
type CaptureInput struct {
	EventID          string          `json:"event_id"`
	TaskClass        string          `json:"task_class"`
	TaskSummary      string          `json:"task_summary"`
	Tags             []string        `json:"tags"`
	FinalAnswer      string          `json:"final_answer"`
	TurnCount        int             `json:"turn_count"`
	ToolSteps        []ToolStepInput `json:"tool_steps"`
	FailureCodes     []ErrorCode     `json:"failure_codes"`
	SessionID        string          `json:"session_id"`
	MessageStart     int             `json:"message_start"`
	MessageEnd       int             `json:"message_end"`
	Model            string          `json:"model"`
	PromptVersion    string          `json:"prompt_version"`
	EvolutionVersion string          `json:"evolution_version"`
	Outcome          OutcomeInput    `json:"outcome"`
	Lesson           *LessonInput    `json:"lesson"`
}

type ToolStepInput struct {
	Tool      string    `json:"tool"`
	Target    string    `json:"target"`
	OK        bool      `json:"ok"`
	ErrorCode ErrorCode `json:"error_code"`
}

type OutcomeInput struct {
	Status          OutcomeStatus `json:"status"`
	Source          OutcomeSource `json:"source"`
	Evidence        string        `json:"evidence"`
	VerifierID      string        `json:"verifier_id"`
	VerifierVersion string        `json:"verifier_version"`
}

type LessonInput struct {
	Kind LessonKind `json:"kind"`
	Text string     `json:"text"`
}

type Query struct {
	ProjectID string   `json:"project_id"`
	TaskClass string   `json:"task_class"`
	Tags      []string `json:"tags"`
	Query     string   `json:"query"`
}

type ToolStep struct {
	Tool      string    `json:"tool"`
	Target    string    `json:"target"`
	OK        bool      `json:"ok"`
	ErrorCode ErrorCode `json:"error_code"`
}

type Lesson struct {
	Kind LessonKind `json:"kind"`
	Text string     `json:"text"`
}

type SourceRef struct {
	SessionID        string `json:"session_id"`
	MessageStart     int    `json:"message_start"`
	MessageEnd       int    `json:"message_end"`
	Model            string `json:"model"`
	PromptVersion    string `json:"prompt_version"`
	EvolutionVersion string `json:"evolution_version"`
}

type Hit struct {
	Record Record `json:"record"`
	Score  int    `json:"score"`
}

type Record struct {
	SchemaVersion     int             `json:"schema_version"`
	ID                string          `json:"id"`
	ProjectIDHash     string          `json:"project_id_sha256"`
	CreatedAt         time.Time       `json:"created_at"`
	ExpiresAt         time.Time       `json:"expires_at"`
	TaskClass         string          `json:"task_class"`
	TaskSummary       string          `json:"task_summary"`
	FinalAnswerDigest string          `json:"final_answer_digest"`
	Tags              []string        `json:"tags"`
	TurnCount         int             `json:"turn_count"`
	ToolSteps         []ToolStep      `json:"tool_steps"`
	FailureCodes      []ErrorCode     `json:"failure_codes"`
	Source            SourceRef       `json:"source"`
	Outcome           VerifiedOutcome `json:"outcome"`
	Lesson            *Lesson         `json:"lesson"`
	ContentSHA256     string          `json:"content_sha256"`
}

type VerifiedOutcome struct {
	Status          OutcomeStatus `json:"status"`
	Source          OutcomeSource `json:"source"`
	EvidenceSHA256  string        `json:"evidence_sha256"`
	EvidenceDigest  string        `json:"evidence_digest"`
	VerifierID      string        `json:"verifier_id"`
	VerifierVersion string        `json:"verifier_version"`
}

type EventType string

const (
	EventRecorded   EventType = "experience_recorded"
	EventRetired    EventType = "experience_retired"
	EventSuperseded EventType = "experience_superseded"
)

type EventPayload struct {
	Record          *Record      `json:"record,omitempty"`
	RecordID        string       `json:"record_id,omitempty"`
	RecordSHA256    string       `json:"record_sha256,omitempty"`
	ReasonCode      RetireReason `json:"reason_code,omitempty"`
	Actor           Actor        `json:"actor,omitempty"`
	OldRecordID     string       `json:"old_record_id,omitempty"`
	OldRecordSHA256 string       `json:"old_record_sha256,omitempty"`
	Replacement     *Record      `json:"replacement,omitempty"`
}

type Event struct {
	SchemaVersion int          `json:"schema_version"`
	Seq           int64        `json:"seq"`
	EventID       string       `json:"event_id"`
	Type          EventType    `json:"type"`
	ProjectIDHash string       `json:"project_id_sha256"`
	OccurredAt    time.Time    `json:"occurred_at"`
	Payload       EventPayload `json:"payload"`
	DedupeSHA256  string       `json:"dedupe_sha256"`
	PayloadSHA256 string       `json:"payload_sha256"`
}

type AppendResult struct {
	Event      Event   `json:"event"`
	Record     *Record `json:"record"`
	Idempotent bool    `json:"idempotent"`
}
