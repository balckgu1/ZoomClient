package evolution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/build"
	"reflect"
	"strings"
	"testing"
	"time"

	"zoomClient/clients"
	"zoomClient/tools"
)

const (
	testProposerModel  = "DeepSeek-V4.1-Flash-1214"
	testPromptVersion  = "l2-proposer-v1"
	testPromptGuidance = "Check results carefully.\n"
)

var hiddenProposalSentinels = []string{
	"D_promo/private/hidden-verifier.py",
	"D_final/private/hidden-verifier.py",
	"hidden_tests/private_cases.json",
	"tools.ToolRegister/run_bash",
	"subagent.SubAgent",
	"raw_tool_output",
	"ReasoningContent",
	"authorization: Bearer abcdef0123456789",
	"sk-live-abcdefghijklmnop",
}

var normalizedHiddenProposalSentinels = []string{
	`D_promo\\private\\hidden-verifier.py`,
	"D_promo//private/other.txt",
	"D_final/./private/other.txt",
	`tools\ToolRegister\run_bash`,
	"tools/ToolRegister/run_bash",
	"subagent/SubAgent",
	"\uff54\uff4f\uff4f\uff4c\uff53.ToolRegister/run_bash",
	"\uff32\u200beasoningContent",
}

const (
	testDevCaseBudget      = 10000
	testCaseListBudget     = 1024
	testPublicAssetBudget  = 4096
	testProposalJSONBudget = 8 << 20
)

func testSHA256(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func testBaseFingerprint(label string) BaseFingerprint {
	return BaseFingerprint{
		BasePromptSHA256:       testSHA256(label + ":prompt"),
		BaseSkillsSHA256:       testSHA256(label + ":skills"),
		ToolSchemaSHA256:       testSHA256(label + ":tools"),
		PermissionPolicySHA256: testSHA256(label + ":permission"),
		ModelIdentitySHA256:    testSHA256(label + ":model"),
		RuntimeSchemaSHA256:    testSHA256(label + ":runtime"),
	}
}

func testValidProposalRequest() ProposalRequest {
	return ProposalRequest{
		ProjectIDHash:   testSHA256("proposal-project"),
		ParentVersionID: "base",
		Evidence: []ExperienceExcerpt{{
			ID:                "exp_00000000000000000000000000000001",
			Outcome:           "success",
			TaskClass:         "coding",
			Summary:           "A prior task completed with a verified check.",
			FinalAnswerDigest: "A concise verified answer.",
			Caution:           "Recheck generated files before finishing.",
		}},
		DevCases: []DevCaseView{{
			CaseID:          "case-001",
			TaskClass:       "coding",
			PublicTask:      "Implement the documented public behavior.",
			PublicTestNames: []string{"TestPublicBehavior"},
			FailureCodes:    []string{"test_failed"},
		}},
		BaseFingerprint: testBaseFingerprint("proposal-base"),
		BaseAssets: []PublicAssetInfo{{
			Kind:   "prompt",
			Name:   "core",
			SHA256: testSHA256("proposal-prompt"),
			Size:   128,
		}},
	}
}

func testRawCandidateForRequest(req ProposalRequest) Candidate {
	createdAt := time.Date(2026, time.December, 28, 8, 0, 0, 0, time.UTC)
	return Candidate{
		SchemaVersion:         candidateSchemaVersion,
		ID:                    "cand_" + testSHA256("model-forged-id"),
		ProjectIDHash:         req.ProjectIDHash,
		CreatedAt:             createdAt,
		ParentVersionID:       req.ParentVersionID,
		ProposerModel:         "placeholder-model",
		ProposerPromptVersion: "",
		ProposalRequestSHA256: testSHA256("model-forged-request"),
		EvidenceIDs:           []string{req.Evidence[0].ID},
		Diagnosis:             "Reduce repeated verification mistakes",
		ExpectedEffect:        "Improve deterministic task completion",
		Artifacts: []Artifact{{
			Kind:    ArtifactPromptGuidance,
			Name:    promptGuidanceName,
			Content: testPromptGuidance,
			SHA256:  testSHA256("model-forged-artifact"),
			Size:    999,
		}},
		CandidateFingerprint: CandidateFingerprint{
			Base:             testBaseFingerprint("model-forged-base"),
			DevDatasetSHA256: testSHA256("model-forged-dev"),
		},
		ContentSHA256: testSHA256("model-forged-content"),
	}
}

func testRawCandidateJSON(t *testing.T, req ProposalRequest) string {
	t.Helper()
	encoded, err := json.Marshal(testRawCandidateForRequest(req))
	if err != nil {
		t.Fatalf("marshal raw candidate: %v", err)
	}
	return string(encoded)
}

func testDevCasesForBudget(count int) []DevCaseView {
	cases := make([]DevCaseView, count)
	for i := range cases {
		cases[i] = DevCaseView{
			CaseID:     fmt.Sprintf("case-%05d", i),
			TaskClass:  "coding",
			PublicTask: "public task",
		}
	}
	return cases
}

func testListValuesForBudget(prefix string, count int) []string {
	values := make([]string, count)
	for i := range values {
		values[i] = fmt.Sprintf("%s-%05d", prefix, i)
	}
	return values
}

func testPublicAssetsForBudget(kind string, count int) []PublicAssetInfo {
	assets := make([]PublicAssetInfo, count)
	for i := range assets {
		assets[i] = PublicAssetInfo{
			Kind:   kind,
			Name:   fmt.Sprintf("asset-%05d", i),
			SHA256: testSHA256(fmt.Sprintf("%s-asset-%05d", kind, i)),
			Size:   1,
		}
	}
	return assets
}

func testProposalRequestWithCompactJSONSize(
	t *testing.T,
	request ProposalRequest,
	wantBytes int,
) ProposalRequest {
	t.Helper()
	request.DevCases = testDevCasesForBudget(128)
	for i := range request.DevCases {
		request.DevCases[i].PublicTask = "a"
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal proposal request fixture: %v", err)
	}
	remaining := wantBytes - len(encoded)
	if remaining < 0 {
		t.Fatalf("proposal request fixture baseline is %d bytes, want <= %d", len(encoded), wantBytes)
	}
	for i := range request.DevCases {
		if remaining == 0 {
			break
		}
		room := maxPublicTaskBytes - len(request.DevCases[i].PublicTask)
		ampersands := remaining / 6
		if ampersands > room {
			ampersands = room
		}
		if ampersands > 0 {
			request.DevCases[i].PublicTask += strings.Repeat("&", ampersands)
			remaining -= ampersands * 6
			room -= ampersands
		}
		if remaining > 0 && remaining < 6 && room > 0 {
			add := remaining
			if add > room {
				add = room
			}
			request.DevCases[i].PublicTask += strings.Repeat("a", add)
			remaining -= add
		}
	}
	if remaining != 0 {
		t.Fatalf("proposal request fixture could not place %d more bytes", remaining)
	}
	encoded, err = json.Marshal(request)
	if err != nil {
		t.Fatalf("remarshal proposal request fixture: %v", err)
	}
	if len(encoded) != wantBytes {
		t.Fatalf("proposal request fixture is %d bytes, want %d", len(encoded), wantBytes)
	}
	return request
}

func testStructuredProposerForRequest(
	t *testing.T,
	request ProposalRequest,
) (*StructuredProposer, *fakeChatClient) {
	t.Helper()
	chat := &fakeChatClient{response: &clients.ChatResponse{
		Model:        testProposerModel,
		Done:         true,
		FinishReason: "stop",
		Message: clients.Message{
			Role:    "assistant",
			Content: testRawCandidateJSON(t, request),
		},
	}}
	proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
	if err != nil {
		t.Fatalf("NewStructuredProposer: %v", err)
	}
	return proposer, chat
}

func testSummarizeFailures(failures []string) string {
	const maxShown = 8
	shown := failures
	if len(shown) > maxShown {
		shown = shown[:maxShown]
	}
	suffix := ""
	if len(failures) > len(shown) {
		suffix = fmt.Sprintf(", ... and %d more", len(failures)-len(shown))
	}
	return fmt.Sprintf("%d failures: %s%s", len(failures), strings.Join(shown, "; "), suffix)
}

type fakeChatCall struct {
	model       string
	messages    []clients.Message
	tools       []tools.Tool
	toolsWasNil bool
	options     map[string]interface{}
}

type fakeChatClient struct {
	calls    []fakeChatCall
	response *clients.ChatResponse
	err      error
	onCall   func()
}

func (f *fakeChatClient) Chat(
	model string,
	messages []clients.Message,
	toolList []tools.Tool,
	options map[string]interface{},
) (*clients.ChatResponse, error) {
	call := fakeChatCall{
		model:       model,
		messages:    append([]clients.Message(nil), messages...),
		toolsWasNil: toolList == nil,
		options:     options,
	}
	if toolList != nil {
		call.tools = append([]tools.Tool(nil), toolList...)
	}
	f.calls = append(f.calls, call)
	if f.onCall != nil {
		f.onCall()
	}
	return f.response, f.err
}

func TestProposalScope_ExcludesHiddenDatasetsAndTools(t *testing.T) {
	assertExactFields(t, reflect.TypeOf(ProposalRequest{}), []string{
		"ProjectIDHash",
		"ParentVersionID",
		"Evidence",
		"DevCases",
		"BaseFingerprint",
		"BaseAssets",
		"ActiveVersion",
	})
	assertExactFields(t, reflect.TypeOf(ProposalDraft{}), []string{
		"EvidenceIDs",
		"DevDatasetID",
		"DevDatasetVersion",
	})
	assertExactFields(t, reflect.TypeOf(DevDatasetSnapshot{}), []string{"Ref", "Cases"})
	assertExactFields(t, reflect.TypeOf(BaseAssetSnapshot{}), []string{"Fingerprint", "Assets"})
	assertNoUntypedEscapeHatches(t, reflect.TypeOf(ProposalRequest{}), make(map[reflect.Type]bool))
	assertNoUntypedEscapeHatches(t, reflect.TypeOf(DevDatasetSnapshot{}), make(map[reflect.Type]bool))
	assertNoUntypedEscapeHatches(t, reflect.TypeOf(BaseAssetSnapshot{}), make(map[reflect.Type]bool))

	request := testValidProposalRequest()
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal proposal request: %v", err)
	}
	assertTextExcludesHiddenSentinels(t, "proposal request JSON", string(encoded))
	for _, forbiddenField := range []string{"tool_list", "hidden_tests", "verifier_source", "raw_tool_output", "reasoning_content"} {
		if strings.Contains(string(encoded), `"`+forbiddenField+`"`) {
			t.Fatalf("proposal request JSON contains forbidden field %q", forbiddenField)
		}
	}
}

func TestStructuredProposer_CallsChatWithoutTools(t *testing.T) {
	request := testValidProposalRequest()
	chat := &fakeChatClient{response: &clients.ChatResponse{
		Model:        testProposerModel,
		Done:         true,
		FinishReason: "stop",
		Message: clients.Message{
			Role:    "assistant",
			Content: testRawCandidateJSON(t, request),
		},
	}}
	proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
	if err != nil {
		t.Fatalf("NewStructuredProposer: %v", err)
	}

	candidate, err := proposer.Propose(context.Background(), request)
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if len(chat.calls) != 1 {
		t.Fatalf("Chat calls = %d, want exactly 1", len(chat.calls))
	}
	call := chat.calls[0]
	if call.model != testProposerModel {
		t.Fatalf("Chat model = %q, want %q", call.model, testProposerModel)
	}
	if !call.toolsWasNil {
		t.Fatalf("Chat tool list was non-nil: %#v, want nil", call.tools)
	}
	if call.options != nil {
		t.Fatalf("Chat options = %#v, want nil", call.options)
	}
	if len(call.messages) != 2 {
		t.Fatalf("Chat message count = %d, want 2", len(call.messages))
	}
	if call.messages[0].Role != "system" || call.messages[1].Role != "user" {
		t.Fatalf("Chat roles = [%q, %q], want [system, user]", call.messages[0].Role, call.messages[1].Role)
	}
	system, ok := call.messages[0].Content.(string)
	if !ok || strings.TrimSpace(system) == "" {
		t.Fatalf("system message content is not a non-empty string: %#v", call.messages[0].Content)
	}
	wantRequestJSON, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	userContent, ok := call.messages[1].Content.(string)
	if !ok {
		t.Fatalf("user message content type = %T, want string", call.messages[1].Content)
	}
	if userContent != string(wantRequestJSON) {
		t.Fatalf("user message JSON = %s, want %s", userContent, wantRequestJSON)
	}
	assertTextExcludesHiddenSentinels(t, "system message", system)
	assertTextExcludesHiddenSentinels(t, "user message", userContent)
	if candidate.ProposerModel != testProposerModel {
		t.Fatalf("candidate proposer model = %q, want %q", candidate.ProposerModel, testProposerModel)
	}
	if candidate.ProposerPromptVersion != testPromptVersion {
		t.Fatalf("candidate prompt version = %q, want %q", candidate.ProposerPromptVersion, testPromptVersion)
	}
	if candidate.ID != "cand_"+candidate.ContentSHA256 {
		t.Fatalf("candidate ID = %q, want local content-addressed ID", candidate.ID)
	}
	if candidate.ContentSHA256 == testSHA256("model-forged-content") {
		t.Fatal("candidate retained model-supplied content hash")
	}
	if len(candidate.Artifacts) != 1 {
		t.Fatalf("candidate artifact count = %d, want 1", len(candidate.Artifacts))
	}
	if got := candidate.Artifacts[0]; got.SHA256 != testSHA256(testPromptGuidance) ||
		got.Size != len(testPromptGuidance) {
		t.Fatalf("candidate artifact derived fields = %#v, want locally recomputed", got)
	}
	if err := ValidateCandidate(candidate); err != nil {
		t.Fatalf("ValidateCandidate(proposer result): %v", err)
	}
}

func TestStructuredProposer_RejectsMalformedProposalRequest(t *testing.T) {
	verID := "ver_" + testSHA256("request-active")
	active := &ActiveVersionSummary{
		VersionID: verID,
		Artifacts: []PublicAssetInfo{{
			Kind:   "prompt",
			Name:   promptGuidanceName,
			SHA256: testSHA256("request-active-artifact"),
			Size:   128,
		}},
	}
	cases := []struct {
		name   string
		mutate func(*ProposalRequest)
		check  func(error) bool
	}{
		{
			name: "version parent without active metadata",
			mutate: func(req *ProposalRequest) {
				req.ParentVersionID = verID
			},
			check: func(err error) bool { return errors.Is(err, ErrInvalidCandidate) },
		},
		{
			name: "base parent with active metadata",
			mutate: func(req *ProposalRequest) {
				req.ActiveVersion = active
			},
			check: func(err error) bool { return errors.Is(err, ErrInvalidCandidate) },
		},
		{
			name: "active version mismatch",
			mutate: func(req *ProposalRequest) {
				req.ParentVersionID = verID
				req.ActiveVersion = &ActiveVersionSummary{
					VersionID: "ver_" + testSHA256("different-active"),
					Artifacts: append([]PublicAssetInfo(nil), active.Artifacts...),
				}
			},
			check: func(err error) bool { return errors.Is(err, ErrInvalidCandidate) },
		},
		{
			name: "control path asset name",
			mutate: func(req *ProposalRequest) {
				req.BaseAssets[0].Name = "private/control-assets.json"
			},
			check: func(err error) bool { return errors.Is(err, ErrInvalidCandidate) },
		},
		{
			name: "secret in public case text",
			mutate: func(req *ProposalRequest) {
				req.DevCases[0].PublicTask = hiddenProposalSentinels[8]
			},
			check: func(err error) bool {
				return errors.Is(err, ErrInvalidCandidate) && errors.Is(err, ErrSensitiveData)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := testValidProposalRequest()
			tc.mutate(&request)
			chat := &fakeChatClient{response: &clients.ChatResponse{
				Done:         true,
				FinishReason: "stop",
				Message: clients.Message{
					Role:    "assistant",
					Content: testRawCandidateJSON(t, request),
				},
			}}
			proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
			if err != nil {
				t.Fatalf("NewStructuredProposer: %v", err)
			}
			_, err = proposer.Propose(context.Background(), request)
			if !tc.check(err) {
				t.Fatalf("Propose error = %v, want matching validation error", err)
			}
			if len(chat.calls) != 0 {
				t.Fatalf("Chat calls = %d, want 0 for rejected request", len(chat.calls))
			}
		})
	}
}

func TestStructuredProposer_RejectsHiddenSentinelsAcrossPublicTextProjections(t *testing.T) {
	projections := []struct {
		name   string
		mutate func(*ProposalRequest, string)
	}{
		{
			name: "PublicTask",
			mutate: func(req *ProposalRequest, value string) {
				req.DevCases[0].PublicTask = value
			},
		},
		{
			name: "Summary",
			mutate: func(req *ProposalRequest, value string) {
				req.Evidence[0].Summary = value
			},
		},
		{
			name: "FinalAnswerDigest",
			mutate: func(req *ProposalRequest, value string) {
				req.Evidence[0].FinalAnswerDigest = value
			},
		},
		{
			name: "Caution",
			mutate: func(req *ProposalRequest, value string) {
				req.Evidence[0].Caution = value
			},
		},
		{
			name: "PublicTestNames",
			mutate: func(req *ProposalRequest, value string) {
				req.DevCases[0].PublicTestNames = []string{value}
			},
		},
		{
			name: "FailureCodes",
			mutate: func(req *ProposalRequest, value string) {
				req.DevCases[0].FailureCodes = []string{value}
			},
		},
	}

	var failures []string
	for _, sentinel := range hiddenProposalSentinels {
		for _, projection := range projections {
			request := testValidProposalRequest()
			projection.mutate(&request, sentinel)
			proposer, chat := testStructuredProposerForRequest(t, request)
			_, err := proposer.Propose(context.Background(), request)
			if !errors.Is(err, ErrInvalidCandidate) ||
				!errors.Is(err, ErrSensitiveData) ||
				len(chat.calls) != 0 {
				failures = append(failures, fmt.Sprintf(
					"%s=%q(error=%v, chat_calls=%d)",
					projection.name,
					sentinel,
					err,
					len(chat.calls),
				))
			}
		}
	}
	if len(failures) != 0 {
		t.Fatalf(
			"hidden sentinels crossed direct Proposer validation: %s",
			testSummarizeFailures(failures),
		)
	}
}

func TestStructuredProposer_RejectsNormalizedHiddenMarkers(t *testing.T) {
	variants := make([]string, 0, 5+len(normalizedHiddenProposalSentinels))
	variants = append(variants,
		strings.ToUpper(hiddenProposalSentinels[3]),
		`D_promo\private\hidden-verifier.py`,
		"D_final\\private\\hidden-verifier.py",
		"Ｔｏｏｌｓ.ToolRegister/run_bash",
		"R\u200beasoningContent",
	)
	variants = append(variants, normalizedHiddenProposalSentinels...)
	var failures []string
	for _, variant := range variants {
		request := testValidProposalRequest()
		request.DevCases[0].PublicTask = variant
		proposer, chat := testStructuredProposerForRequest(t, request)
		_, err := proposer.Propose(context.Background(), request)
		if !errors.Is(err, ErrInvalidCandidate) ||
			!errors.Is(err, ErrSensitiveData) ||
			len(chat.calls) != 0 {
			failures = append(failures, fmt.Sprintf(
				"%q(error=%v, chat_calls=%d)",
				variant,
				err,
				len(chat.calls),
			))
		}
	}
	if len(failures) != 0 {
		t.Fatalf(
			"normalized hidden markers crossed direct Proposer validation: %s",
			testSummarizeFailures(failures),
		)
	}
}

func TestStructuredProposer_EnforcesRequestBudgets(t *testing.T) {
	t.Run("dev case count", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			count    int
			accepted bool
		}{
			{name: "at cap", count: testDevCaseBudget, accepted: true},
			{name: "above cap", count: testDevCaseBudget + 1, accepted: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				request := testValidProposalRequest()
				request.DevCases = testDevCasesForBudget(tc.count)
				proposer, chat := testStructuredProposerForRequest(t, request)
				_, err := proposer.Propose(context.Background(), request)
				if tc.accepted {
					if err != nil {
						t.Fatalf("Propose(%d cases) error = %v, want nil", tc.count, err)
					}
					if len(chat.calls) != 1 {
						t.Fatalf("Chat calls = %d, want 1", len(chat.calls))
					}
					return
				}
				if !errors.Is(err, ErrInvalidCandidate) {
					t.Fatalf("Propose(%d cases) error = %v, want ErrInvalidCandidate", tc.count, err)
				}
				if len(chat.calls) != 0 {
					t.Fatalf("Chat calls = %d, want 0 for oversized case count", len(chat.calls))
				}
			})
		}
	})

	t.Run("case list values", func(t *testing.T) {
		fields := []struct {
			name   string
			mutate func(*DevCaseView, []string)
		}{
			{
				name: "PublicTestNames",
				mutate: func(view *DevCaseView, values []string) {
					view.PublicTestNames = values
				},
			},
			{
				name: "FailureCodes",
				mutate: func(view *DevCaseView, values []string) {
					view.FailureCodes = values
				},
			},
		}
		for _, field := range fields {
			for _, tc := range []struct {
				name     string
				count    int
				accepted bool
			}{
				{name: "at cap", count: testCaseListBudget, accepted: true},
				{name: "above cap", count: testCaseListBudget + 1, accepted: false},
			} {
				t.Run(field.name+"/"+tc.name, func(t *testing.T) {
					request := testValidProposalRequest()
					field.mutate(
						&request.DevCases[0],
						testListValuesForBudget("list-value", tc.count),
					)
					proposer, chat := testStructuredProposerForRequest(t, request)
					_, err := proposer.Propose(context.Background(), request)
					if tc.accepted {
						if err != nil {
							t.Fatalf("Propose(%d values) error = %v, want nil", tc.count, err)
						}
						if len(chat.calls) != 1 {
							t.Fatalf("Chat calls = %d, want 1", len(chat.calls))
						}
						return
					}
					if !errors.Is(err, ErrInvalidCandidate) {
						t.Fatalf("Propose(%d values) error = %v, want ErrInvalidCandidate", tc.count, err)
					}
					if len(chat.calls) != 0 {
						t.Fatalf("Chat calls = %d, want 0 for oversized list", len(chat.calls))
					}
				})
			}
		}
	})

	t.Run("public assets", func(t *testing.T) {
		verID := "ver_" + testSHA256("budget-active")
		projections := []struct {
			name   string
			mutate func(*ProposalRequest, []PublicAssetInfo)
		}{
			{
				name: "BaseAssets",
				mutate: func(req *ProposalRequest, assets []PublicAssetInfo) {
					req.BaseAssets = assets
				},
			},
			{
				name: "ActiveVersionArtifacts",
				mutate: func(req *ProposalRequest, assets []PublicAssetInfo) {
					req.ParentVersionID = verID
					req.ActiveVersion = &ActiveVersionSummary{
						VersionID: verID,
						Artifacts: assets,
					}
				},
			},
		}
		for _, projection := range projections {
			for _, tc := range []struct {
				name     string
				count    int
				accepted bool
			}{
				{name: "at cap", count: testPublicAssetBudget, accepted: true},
				{name: "above cap", count: testPublicAssetBudget + 1, accepted: false},
			} {
				t.Run(projection.name+"/"+tc.name, func(t *testing.T) {
					request := testValidProposalRequest()
					kind := "fixture"
					if projection.name == "ActiveVersionArtifacts" {
						kind = "skill"
					}
					projection.mutate(&request, testPublicAssetsForBudget(kind, tc.count))
					proposer, chat := testStructuredProposerForRequest(t, request)
					_, err := proposer.Propose(context.Background(), request)
					if tc.accepted {
						if err != nil {
							t.Fatalf("Propose(%d assets) error = %v, want nil", tc.count, err)
						}
						if len(chat.calls) != 1 {
							t.Fatalf("Chat calls = %d, want 1", len(chat.calls))
						}
						return
					}
					if !errors.Is(err, ErrInvalidCandidate) {
						t.Fatalf("Propose(%d assets) error = %v, want ErrInvalidCandidate", tc.count, err)
					}
					if len(chat.calls) != 0 {
						t.Fatalf("Chat calls = %d, want 0 for oversized assets", len(chat.calls))
					}
				})
			}
		}
	})

	t.Run("compact JSON bytes", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			over     bool
			accepted bool
		}{
			{name: "at cap", accepted: true},
			{name: "above cap", over: true, accepted: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				request := testProposalRequestWithCompactJSONSize(
					t,
					testValidProposalRequest(),
					testProposalJSONBudget,
				)
				if tc.over {
					last := len(request.DevCases) - 1
					request.DevCases[last].PublicTask += "a"
					encoded, err := json.Marshal(request)
					if err != nil {
						t.Fatalf("marshal oversized request: %v", err)
					}
					if len(encoded) != testProposalJSONBudget+1 {
						t.Fatalf("oversized request bytes = %d, want %d", len(encoded), testProposalJSONBudget+1)
					}
				}
				proposer, chat := testStructuredProposerForRequest(t, request)
				_, err := proposer.Propose(context.Background(), request)
				if tc.accepted {
					if err != nil {
						t.Fatalf("Propose(8 MiB request) error = %v, want nil", err)
					}
					if len(chat.calls) != 1 {
						t.Fatalf("Chat calls = %d, want 1", len(chat.calls))
					}
					userContent, ok := chat.calls[0].messages[1].Content.(string)
					if !ok || len(userContent) != testProposalJSONBudget {
						t.Fatalf("captured user JSON bytes = %d, want %d", len(userContent), testProposalJSONBudget)
					}
					return
				}
				if !errors.Is(err, ErrInvalidCandidate) {
					t.Fatalf("Propose(8 MiB + 1 request) error = %v, want ErrInvalidCandidate", err)
				}
				if len(chat.calls) != 0 {
					t.Fatalf("Chat calls = %d, want 0 for oversized request", len(chat.calls))
				}
			})
		}
	})
}

func TestStructuredProposer_RejectsNarrationOrNonJSON(t *testing.T) {
	request := testValidProposalRequest()
	raw := testRawCandidateJSON(t, request)
	cases := []struct {
		name    string
		content any
	}{
		{name: "narration prefix", content: "Here is the candidate:\n" + raw},
		{name: "markdown fence", content: "```json\n" + raw + "\n```"},
		{name: "trailing narration", content: raw + "\nDone."},
		{name: "empty", content: ""},
		{name: "top-level array", content: "[]"},
		{name: "invalid utf8", content: string([]byte{'H', 0xff})},
		{name: "non-string content", content: []string{raw}},
		{name: "nil content", content: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chat := &fakeChatClient{response: &clients.ChatResponse{
				Done: true,
				Message: clients.Message{
					Role:    "assistant",
					Content: tc.content,
				},
			}}
			proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
			if err != nil {
				t.Fatalf("NewStructuredProposer: %v", err)
			}
			_, err = proposer.Propose(context.Background(), request)
			if !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("Propose error = %v, want ErrInvalidCandidate", err)
			}
			if len(chat.calls) != 1 {
				t.Fatalf("Chat calls = %d, want exactly 1", len(chat.calls))
			}
		})
	}
}

func TestStructuredProposer_RechecksContextBeforeAndAfterCall(t *testing.T) {
	request := testValidProposalRequest()

	t.Run("canceled before call", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		chat := &fakeChatClient{response: &clients.ChatResponse{
			Done:    true,
			Message: clients.Message{Role: "assistant", Content: testRawCandidateJSON(t, request)},
		}}
		proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
		if err != nil {
			t.Fatalf("NewStructuredProposer: %v", err)
		}
		_, err = proposer.Propose(ctx, request)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if len(chat.calls) != 0 {
			t.Fatalf("Chat calls = %d, want 0", len(chat.calls))
		}
	})

	t.Run("canceled during call", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		chat := &fakeChatClient{
			response: &clients.ChatResponse{
				Done:    true,
				Message: clients.Message{Role: "assistant", Content: testRawCandidateJSON(t, request)},
			},
			onCall: cancel,
		}
		proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
		if err != nil {
			t.Fatalf("NewStructuredProposer: %v", err)
		}
		_, err = proposer.Propose(ctx, request)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Propose error = %v, want context.Canceled", err)
		}
		if len(chat.calls) != 1 {
			t.Fatalf("Chat calls = %d, want 1", len(chat.calls))
		}
	})
}

type testScriptedContext struct {
	context.Context
	calls     int
	errOnCall int
	err       error
}

func (c *testScriptedContext) Err() error {
	c.calls++
	if c.calls >= c.errOnCall {
		return c.err
	}
	return nil
}

func TestStructuredProposer_RechecksContextImmediatelyBeforeChat(t *testing.T) {
	request := testValidProposalRequest()
	proposer, chat := testStructuredProposerForRequest(t, request)
	ctx := &testScriptedContext{
		Context:   context.Background(),
		errOnCall: 2,
		err:       context.Canceled,
	}

	_, err := proposer.Propose(ctx, request)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Propose error = %v, want context.Canceled", err)
	}
	if len(chat.calls) != 0 {
		t.Fatalf("Chat calls = %d, want 0 when context cancels after initial check", len(chat.calls))
	}
	if ctx.calls < 2 {
		t.Fatalf("context Err calls = %d, want a recheck before Chat", ctx.calls)
	}
}

func TestStructuredProposer_RejectsToolsAndIncompleteResponses(t *testing.T) {
	request := testValidProposalRequest()
	raw := testRawCandidateJSON(t, request)
	cases := []struct {
		name     string
		response *clients.ChatResponse
	}{
		{
			name: "tool call returned without tools",
			response: &clients.ChatResponse{
				Done: true,
				Message: clients.Message{
					Role:      "assistant",
					Content:   raw,
					ToolCalls: []tools.ToolCall{{ID: "call-1", Name: "run_bash"}},
				},
			},
		},
		{
			name: "tool call id returned without tools",
			response: &clients.ChatResponse{
				Done: true,
				Message: clients.Message{
					Role:       "assistant",
					Content:    raw,
					ToolCallID: "call-1",
				},
			},
		},
		{
			name: "truncated finish reason",
			response: &clients.ChatResponse{
				Done:         true,
				FinishReason: "length",
				Message: clients.Message{
					Role:    "assistant",
					Content: raw,
				},
			},
		},
		{
			name: "response not marked done",
			response: &clients.ChatResponse{
				Done:         false,
				FinishReason: "stop",
				Message: clients.Message{
					Role:    "assistant",
					Content: raw,
				},
			},
		},
		{name: "nil response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chat := &fakeChatClient{response: tc.response}
			proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
			if err != nil {
				t.Fatalf("NewStructuredProposer: %v", err)
			}
			_, err = proposer.Propose(context.Background(), request)
			if !errors.Is(err, ErrInvalidCandidate) {
				t.Fatalf("Propose error = %v, want ErrInvalidCandidate", err)
			}
			if len(chat.calls) != 1 {
				t.Fatalf("Chat calls = %d, want exactly 1", len(chat.calls))
			}
		})
	}
}

func TestStructuredProposer_RejectsInvalidConfigAndSanitizesChatErrors(t *testing.T) {
	if _, err := NewStructuredProposer(nil, testProposerModel, testPromptVersion); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewStructuredProposer(nil) error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewStructuredProposer(&fakeChatClient{}, "bad model", testPromptVersion); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewStructuredProposer(bad model) error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewStructuredProposer(&fakeChatClient{}, testProposerModel, "bad prompt"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewStructuredProposer(bad prompt) error = %v, want ErrInvalidConfig", err)
	}

	request := testValidProposalRequest()
	chat := &fakeChatClient{err: errors.New("HIDDEN_TOOL_OUTPUT_MUST_NOT_LEAK")}
	proposer, err := NewStructuredProposer(chat, testProposerModel, testPromptVersion)
	if err != nil {
		t.Fatalf("NewStructuredProposer: %v", err)
	}
	_, err = proposer.Propose(context.Background(), request)
	if !errors.Is(err, ErrIO) {
		t.Fatalf("Propose error = %v, want ErrIO", err)
	}
	if err != nil && strings.Contains(err.Error(), "HIDDEN_TOOL_OUTPUT_MUST_NOT_LEAK") {
		t.Fatalf("Propose error leaked dependency text: %v", err)
	}
	if len(chat.calls) != 1 {
		t.Fatalf("Chat calls = %d, want exactly 1", len(chat.calls))
	}
}

func TestEvolutionPackage_DirectImportsStayWithinAllowedBoundary(t *testing.T) {
	pkg, err := build.Default.ImportDir(".", 0)
	if err != nil {
		t.Fatalf("ImportDir: %v", err)
	}
	allowedLocal := map[string]bool{
		"zoomClient/clients":    true,
		"zoomClient/experience": true,
		"zoomClient/skills":     true,
	}
	for _, imported := range pkg.Imports {
		if strings.HasPrefix(imported, "zoomClient/") {
			if !allowedLocal[imported] {
				t.Fatalf("evolution directly imports forbidden local package %q", imported)
			}
			continue
		}
		first := imported
		if slash := strings.IndexByte(first, '/'); slash >= 0 {
			first = first[:slash]
		}
		if !strings.Contains(first, ".") {
			continue
		}
		t.Fatalf("evolution directly imports forbidden third-party package %q", imported)
	}
}

func assertExactFields(t *testing.T, typ reflect.Type, want []string) {
	t.Helper()
	if typ.Kind() != reflect.Struct {
		t.Fatalf("%s is not a struct", typ)
	}
	got := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		got = append(got, typ.Field(i).Name)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s fields = %v, want %v", typ.Name(), got, want)
	}
}

func assertTextExcludesHiddenSentinels(t *testing.T, label, text string) {
	t.Helper()
	for _, sentinel := range hiddenProposalSentinels {
		if strings.Contains(text, sentinel) {
			t.Fatalf("%s unexpectedly contains hidden sentinel %q", label, sentinel)
		}
	}
}

func assertNoUntypedEscapeHatches(t *testing.T, typ reflect.Type, seen map[reflect.Type]bool) {
	t.Helper()
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if seen[typ] {
		return
	}
	seen[typ] = true
	switch typ.Kind() {
	case reflect.Interface, reflect.Map:
		t.Fatalf("%s contains forbidden untyped escape hatch %s", typ.Name(), typ.Kind())
	case reflect.Slice, reflect.Array:
		assertNoUntypedEscapeHatches(t, typ.Elem(), seen)
	case reflect.Struct:
		for i := 0; i < typ.NumField(); i++ {
			assertNoUntypedEscapeHatches(t, typ.Field(i).Type, seen)
		}
	}
}
