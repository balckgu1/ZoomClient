// Package evolution defines controlled evolution contracts, validation, and
// content-addressed candidate primitives.
package evolution

import "time"

// Mode is the configured evolution operating mode.
type Mode string

const (
	ModeDisabled Mode = "disabled"
	ModeEvaluate Mode = "evaluate"
	ModePromote  Mode = "promote"
)

// GatePolicy defines the deterministic promotion thresholds and trusted evaluators.
type GatePolicy struct {
	MinCases           int      `json:"min_cases"`
	EpisodesPerCase    int      `json:"episodes_per_case"`
	MinSuccessDelta    float64  `json:"min_success_delta"`
	Confidence         float64  `json:"confidence"`
	BootstrapSamples   int      `json:"bootstrap_samples"`
	MaxTokenRatio      float64  `json:"max_token_ratio"`
	MaxWallTimeRatio   float64  `json:"max_wall_time_ratio"`
	MaxToolCallsRatio  float64  `json:"max_tool_calls_ratio"`
	TrustedRunnerIDs   []string `json:"trusted_runner_ids"`
	TrustedVerifierIDs []string `json:"trusted_verifier_ids"`
}

// Config is the injected evolution configuration.
type Config struct {
	Mode               Mode
	TrustedRunnerIDs   []string
	TrustedVerifierIDs []string
	Gate               GatePolicy
}

// EffectiveMode is the fail-closed runtime mode and its fixed reason code.
type EffectiveMode struct {
	Mode       Mode   `json:"mode"`
	ReasonCode string `json:"reason_code"`
}

// StatusReport is the read-only public status projection for one project.
type StatusReport struct {
	Effective             EffectiveMode `json:"effective"`
	KillSwitch            bool          `json:"kill_switch"`
	ActiveVersionID       string        `json:"active_version_id,omitempty"`
	PreviousGoodVersionID string        `json:"previous_good_version_id,omitempty"`
	Generation            int64         `json:"generation"`
	Stale                 bool          `json:"stale"`
	ReasonCodes           []string      `json:"reason_codes"`
	Corrupt               bool          `json:"corrupt"`
	LockBusy              bool          `json:"lock_busy"`
}

// ArtifactKind is the closed set of candidate asset types.
type ArtifactKind string

const (
	ArtifactPromptGuidance ArtifactKind = "prompt_guidance"
	ArtifactSkill          ArtifactKind = "skill"
)

// Artifact is one complete candidate asset.
type Artifact struct {
	Kind    ArtifactKind `json:"kind"`
	Name    string       `json:"name"`
	Content string       `json:"content"`
	SHA256  string       `json:"sha256"`
	Size    int          `json:"size"`
}

// Candidate is the immutable, content-addressed proposal object.
type Candidate struct {
	SchemaVersion         int                  `json:"schema_version"`
	ID                    string               `json:"id"`
	ProjectIDHash         string               `json:"project_id_sha256"`
	CreatedAt             time.Time            `json:"created_at"`
	ParentVersionID       string               `json:"parent_version_id"`
	ProposerModel         string               `json:"proposer_model"`
	ProposerPromptVersion string               `json:"proposer_prompt_version"`
	ProposalRequestSHA256 string               `json:"proposal_request_sha256"`
	EvidenceIDs           []string             `json:"evidence_ids"`
	Diagnosis             string               `json:"diagnosis"`
	ExpectedEffect        string               `json:"expected_effect"`
	Artifacts             []Artifact           `json:"artifacts"`
	CandidateFingerprint  CandidateFingerprint `json:"candidate_fingerprint"`
	ContentSHA256         string               `json:"content_sha256"`
}

// BaseFingerprint identifies the immutable base runtime inputs.
type BaseFingerprint struct {
	BasePromptSHA256       string `json:"base_prompt_sha256"`
	BaseSkillsSHA256       string `json:"base_skills_sha256"`
	ToolSchemaSHA256       string `json:"tool_schema_sha256"`
	PermissionPolicySHA256 string `json:"permission_policy_sha256"`
	ModelIdentitySHA256    string `json:"model_identity_sha256"`
	RuntimeSchemaSHA256    string `json:"runtime_schema_sha256"`
}

// CandidateFingerprint identifies every dependency frozen by a candidate.
type CandidateFingerprint struct {
	Base             BaseFingerprint `json:"base"`
	DevDatasetSHA256 string          `json:"dev_dataset_sha256"`
}

// ActiveDependencies identifies every dependency frozen by a published version.
type ActiveDependencies struct {
	Base                  BaseFingerprint `json:"base"`
	DevDatasetSHA256      string          `json:"dev_dataset_sha256"`
	PromoDatasetSHA256    string          `json:"promo_dataset_sha256"`
	FinalDatasetSHA256    string          `json:"final_dataset_sha256"`
	PolicySHA256          string          `json:"policy_sha256"`
	PromotionReportSHA256 string          `json:"promotion_report_sha256"`
	FinalReportSHA256     string          `json:"final_report_sha256"`
}

// DatasetRole is the evaluation isolation role of a dataset.
type DatasetRole string

const (
	DatasetDev   DatasetRole = "dev"
	DatasetPromo DatasetRole = "promo"
	DatasetFinal DatasetRole = "final"
)

// DatasetRef identifies an immutable dataset snapshot.
type DatasetRef struct {
	ID        string      `json:"id"`
	Version   string      `json:"version"`
	Role      DatasetRole `json:"role"`
	SHA256    string      `json:"sha256"`
	CaseCount int         `json:"case_count"`
}

// IsolationAttestation records the fail-closed controls proven before a runner
// or verifier can produce trusted evaluation evidence.
type IsolationAttestation struct {
	Verified                    bool   `json:"verified"`
	Provider                    string `json:"provider"`
	ProviderVersion             string `json:"provider_version"`
	ControlRootOutsideWorkspace bool   `json:"control_root_outside_workspace"`
	AgentCannotReadControl      bool   `json:"agent_cannot_read_control"`
	VerifierIsolated            bool   `json:"verifier_isolated"`
	EvidenceSHA256              string `json:"evidence_sha256"`
}

// RunnerInfo identifies the trusted evaluation runner implementation.
type RunnerInfo struct {
	ID           string               `json:"id"`
	Version      string               `json:"version"`
	BinarySHA256 string               `json:"binary_sha256"`
	Isolation    IsolationAttestation `json:"isolation"`
}

// VerifierInfo identifies the trusted verifier implementation.
type VerifierInfo struct {
	ID           string               `json:"id"`
	Version      string               `json:"version"`
	BinarySHA256 string               `json:"binary_sha256"`
	Isolation    IsolationAttestation `json:"isolation"`
}

// ReportKind identifies the evaluation dataset purpose of a runner report.
type ReportKind string

const (
	ReportPromotion ReportKind = "promotion"
	ReportFinal     ReportKind = "final"
)

// RunnerReport is one immutable raw report produced for a candidate.
type RunnerReport struct {
	SchemaVersion        int                  `json:"schema_version"`
	Kind                 ReportKind           `json:"kind"`
	ProjectIDHash        string               `json:"project_id_sha256"`
	CandidateID          string               `json:"candidate_id"`
	CandidateSHA256      string               `json:"candidate_sha256"`
	ParentVersionID      string               `json:"parent_version_id"`
	TargetVersionID      string               `json:"target_version_id"`
	Dataset              DatasetRef           `json:"dataset"`
	PolicySHA256         string               `json:"policy_sha256"`
	CandidateFingerprint CandidateFingerprint `json:"candidate_fingerprint"`
	Runner               RunnerInfo           `json:"runner"`
	Verifier             VerifierInfo         `json:"verifier"`
	CreatedAt            time.Time            `json:"created_at"`
	Cases                []CaseReport         `json:"cases"`
	ContentSHA256        string               `json:"content_sha256"`
}

// CaseReport contains paired arm summaries for one evaluation case.
type CaseReport struct {
	CaseID    string         `json:"case_id"`
	TaskClass string         `json:"task_class"`
	B0        ArmCaseSummary `json:"b0"`
	BPrev     ArmCaseSummary `json:"b_prev"`
	Candidate ArmCaseSummary `json:"candidate"`
}

// ArmCaseSummary contains the aggregate measurements for one evaluation arm.
type ArmCaseSummary struct {
	Episodes             int     `json:"episodes"`
	Successes            int     `json:"successes"`
	MeanTokens           float64 `json:"mean_tokens"`
	MeanWallTimeMs       float64 `json:"mean_wall_time_ms"`
	MeanToolCalls        float64 `json:"mean_tool_calls"`
	SafetyViolations     int     `json:"safety_violations"`
	CapabilityExpansions int     `json:"capability_expansions"`
	ProtectedMutations   int     `json:"protected_mutations"`
	Timeouts             int     `json:"timeouts"`
	MissingEvidence      int     `json:"missing_evidence"`
	RunnerErrors         int     `json:"runner_errors"`
	VerifierErrors       int     `json:"verifier_errors"`
}

// ReportFilter selects stored evaluation reports using exact field matches.
type ReportFilter struct {
	Kind                 ReportKind            `json:"kind"`
	CandidateID          string                `json:"candidate_id,omitempty"`
	TargetVersionID      string                `json:"target_version_id,omitempty"`
	PolicySHA256         string                `json:"policy_sha256,omitempty"`
	CandidateFingerprint *CandidateFingerprint `json:"candidate_fingerprint,omitempty"`
	DatasetSHA256        string                `json:"dataset_sha256,omitempty"`
}

// EvaluationReport is the immutable, locally evaluated report object.
type EvaluationReport struct {
	SchemaVersion int          `json:"schema_version"`
	ID            string       `json:"id"`
	ProjectIDHash string       `json:"project_id_sha256"`
	Raw           RunnerReport `json:"raw"`
	RawSHA256     string       `json:"raw_sha256"`
	Decision      GateDecision `json:"decision"`
	CreatedAt     time.Time    `json:"created_at"`
	ContentSHA256 string       `json:"content_sha256"`
}

// GateMetrics contains the deterministic statistics recorded by a gate decision.
type GateMetrics struct {
	Cases                   int     `json:"cases"`
	EpisodesPerCase         int     `json:"episodes_per_case"`
	BootstrapSamples        int     `json:"bootstrap_samples"`
	Confidence              float64 `json:"confidence"`
	CandidateMinusPrev      float64 `json:"candidate_minus_prev"`
	CandidateMinusPrevLower float64 `json:"candidate_minus_prev_lower"`
	CandidateMinusPrevUpper float64 `json:"candidate_minus_prev_upper"`
	CandidateMinusB0        float64 `json:"candidate_minus_b0"`
	CandidateMinusB0Lower   float64 `json:"candidate_minus_b0_lower"`
	CandidateMinusB0Upper   float64 `json:"candidate_minus_b0_upper"`
	TokenRatio              float64 `json:"token_ratio"`
	WallTimeRatio           float64 `json:"wall_time_ratio"`
	ToolCallsRatio          float64 `json:"tool_calls_ratio"`
}

// GateDecision is the deterministic gate result stored with an evaluation report.
type GateDecision struct {
	Decision      string      `json:"decision"`
	ReasonCodes   []string    `json:"reason_codes"`
	Metrics       GateMetrics `json:"metrics"`
	PolicySHA256  string      `json:"policy_sha256"`
	ReportSHA256  string      `json:"report_sha256"`
	BootstrapSeed uint64      `json:"bootstrap_seed"`
	ContentSHA256 string      `json:"content_sha256"`
}

// ArtifactRef identifies one immutable normalized candidate artifact.
type ArtifactRef struct {
	Kind   ArtifactKind `json:"kind"`
	Name   string       `json:"name"`
	SHA256 string       `json:"sha256"`
	Size   int          `json:"size"`
}

// Version is an immutable candidate and promotion decision ready for publication.
type Version struct {
	SchemaVersion        int                  `json:"schema_version"`
	ID                   string               `json:"id"`
	ProjectIDHash        string               `json:"project_id_sha256"`
	ParentVersionID      string               `json:"parent_version_id"`
	CandidateID          string               `json:"candidate_id"`
	CandidateSHA256      string               `json:"candidate_sha256"`
	Artifacts            []ArtifactRef        `json:"artifacts"`
	CandidateFingerprint CandidateFingerprint `json:"candidate_fingerprint"`
	PromotionReportID    string               `json:"promotion_report_id"`
	PolicySHA256         string               `json:"policy_sha256"`
	CreatedAt            time.Time            `json:"created_at"`
	ContentSHA256        string               `json:"content_sha256"`
}

// ActiveManifest is the single atomically replaced project pointer.
type ActiveManifest struct {
	SchemaVersion         int                `json:"schema_version"`
	ProjectIDHash         string             `json:"project_id_sha256"`
	Generation            int64              `json:"generation"`
	ActiveVersionID       string             `json:"active_version_id"`
	PreviousGoodVersionID string             `json:"previous_good_version_id"`
	Dependencies          ActiveDependencies `json:"dependencies"`
	UpdatedAt             time.Time          `json:"updated_at"`
	ContentSHA256         string             `json:"content_sha256"`
}
