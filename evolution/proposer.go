package evolution

import (
	"context"
	"fmt"
	"strings"

	"zoomClient/clients"
)

// ExperienceExcerpt is the only L1 experience shape visible to the Proposer.
type ExperienceExcerpt struct {
	ID                string `json:"id"`
	Outcome           string `json:"outcome"`
	TaskClass         string `json:"task_class"`
	Summary           string `json:"summary"`
	FinalAnswerDigest string `json:"final_answer_digest"`
	Caution           string `json:"caution,omitempty"`
}

// DevCaseView is the public dev-dataset view visible to the Proposer.
type DevCaseView struct {
	CaseID          string   `json:"case_id"`
	TaskClass       string   `json:"task_class"`
	PublicTask      string   `json:"public_task"`
	PublicTestNames []string `json:"public_test_names"`
	FailureCodes    []string `json:"failure_codes"`
}

// PublicAssetInfo is sanitized, public metadata for a base or active asset.
type PublicAssetInfo struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

// ActiveVersionSummary exposes only public metadata from the active version.
type ActiveVersionSummary struct {
	VersionID string            `json:"version_id"`
	Artifacts []PublicAssetInfo `json:"artifacts"`
}

// ProposalRequest is the complete Proposer-visible input. It intentionally has
// no hidden datasets, verifier source, control paths, raw outputs, or tools.
type ProposalRequest struct {
	ProjectIDHash   string                `json:"project_id_sha256"`
	ParentVersionID string                `json:"parent_version_id"`
	Evidence        []ExperienceExcerpt   `json:"evidence"`
	DevCases        []DevCaseView         `json:"dev_cases"`
	BaseFingerprint BaseFingerprint       `json:"base_fingerprint"`
	BaseAssets      []PublicAssetInfo     `json:"base_assets"`
	ActiveVersion   *ActiveVersionSummary `json:"active_version"`
}

// Proposer produces an untrusted Candidate proposal from a sanitized view.
type Proposer interface {
	Propose(ctx context.Context, req ProposalRequest) (Candidate, error)
}

// ProposerMetadata records the model and prompt identity used for traceability.
type ProposerMetadata struct {
	Model         string
	PromptVersion string
}

const structuredProposerSystemPrompt = `You are a tool-free evolution proposer.
Return exactly one complete JSON object matching the Candidate schema and no other text.
Do not use Markdown fences, narration, or tools.
The object must contain schema_version, project_id_sha256, created_at,
parent_version_id, proposer_model, proposer_prompt_version,
proposal_request_sha256, evidence_ids, diagnosis, expected_effect, artifacts,
candidate_fingerprint, and content_sha256.
Candidate_fingerprint must contain a base object with base_prompt_sha256,
base_skills_sha256, tool_schema_sha256, permission_policy_sha256,
model_identity_sha256, runtime_schema_sha256, plus dev_dataset_sha256.
Mirror project_id_sha256 and parent_version_id from the user JSON, and set
evidence_ids to the IDs in the user evidence array in the same order.
Use syntactically valid placeholder values for timestamps, server-generated
hashes, fingerprints, and metadata; the trusted wrapper replaces and finalizes
those fields locally.
Use only the closed artifact kinds prompt_guidance and skill. Never emit tool
calls, approval fields, scores, decisions, or active-state fields.`

// StructuredProposer is the sole model-backed Proposer implementation. It makes
// one tool-free ChatClient call and accepts one strict JSON Candidate value.
type StructuredProposer struct {
	chat          clients.ChatClient
	model         string
	promptVersion string
}

// NewStructuredProposer validates the model, prompt identity, and ChatClient.
func NewStructuredProposer(
	chat clients.ChatClient,
	model, promptVersion string,
) (*StructuredProposer, error) {
	if chat == nil {
		return nil, fmt.Errorf("%w: proposer chat client", ErrInvalidConfig)
	}
	if !identifierRe.MatchString(model) || len(model) > maxIdentifierBytes {
		return nil, fmt.Errorf("%w: proposer model", ErrInvalidConfig)
	}
	if promptVersion != "" &&
		(!identifierRe.MatchString(promptVersion) || len(promptVersion) > maxIdentifierBytes) {
		return nil, fmt.Errorf("%w: proposer prompt version", ErrInvalidConfig)
	}
	return &StructuredProposer{
		chat:          chat,
		model:         model,
		promptVersion: promptVersion,
	}, nil
}

// ProposerMetadata implements the Service's traceability capability.
func (p *StructuredProposer) ProposerMetadata() ProposerMetadata {
	if p == nil {
		return ProposerMetadata{}
	}
	return ProposerMetadata{
		Model:         p.model,
		PromptVersion: p.promptVersion,
	}
}

// Propose builds a fixed system message plus one strict JSON user message,
// calls ChatClient.Chat once without tools, checks context around the call,
// and strictly decodes and finalizes the returned Candidate.
func (p *StructuredProposer) Propose(
	ctx context.Context,
	req ProposalRequest,
) (Candidate, error) {
	if err := checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	if p == nil || p.chat == nil {
		return Candidate{}, fmt.Errorf("%w: proposer dependency", ErrInvalidConfig)
	}
	if !identifierRe.MatchString(p.model) || len(p.model) > maxIdentifierBytes ||
		(p.promptVersion != "" &&
			(!identifierRe.MatchString(p.promptVersion) || len(p.promptVersion) > maxIdentifierBytes)) {
		return Candidate{}, fmt.Errorf("%w: proposer metadata", ErrInvalidConfig)
	}
	if err := validateProposalRequestShape(req); err != nil {
		return Candidate{}, err
	}

	requestJSON, err := encodeProposalRequest(req)
	if err != nil {
		return Candidate{}, err
	}
	messages := []clients.Message{
		{
			Role:    "system",
			Content: structuredProposerSystemPrompt,
		},
		{
			Role:    "user",
			Content: string(requestJSON),
		},
	}

	if err := checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	response, chatErr := p.chat.Chat(p.model, messages, nil, nil)
	if err := checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	if chatErr != nil {
		return Candidate{}, fmt.Errorf("%w: proposer chat failed", ErrIO)
	}
	if response == nil {
		return Candidate{}, invalidCandidate("missing chat response")
	}
	if len(response.Message.ToolCalls) != 0 || response.Message.ToolCallID != "" ||
		response.Message.IsError {
		return Candidate{}, invalidCandidate("tool call returned without tools")
	}
	if !response.Done || !completeChatResponse(response.FinishReason) {
		return Candidate{}, invalidCandidate("incomplete chat response")
	}
	content, ok := response.Message.Content.(string)
	if !ok {
		return Candidate{}, invalidCandidate("candidate content type")
	}

	candidate, err := DecodeCandidate([]byte(content))
	if err != nil {
		return Candidate{}, err
	}
	// Model-supplied metadata is untrusted; bind it to the validated constructor
	// values and recompute the content hash after replacing those fields.
	candidate.ProposerModel = p.model
	candidate.ProposerPromptVersion = p.promptVersion
	candidate, err = FinalizeCandidate(candidate)
	if err != nil {
		return Candidate{}, err
	}
	if err := checkExecutionContext(ctx); err != nil {
		return Candidate{}, err
	}
	return candidate, nil
}

func completeChatResponse(finishReason string) bool {
	switch strings.ToLower(strings.TrimSpace(finishReason)) {
	case "", "stop", "end_turn", "completed":
		return true
	default:
		return false
	}
}

func checkExecutionContext(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrInvalidConfig)
	}
	return ctx.Err()
}
