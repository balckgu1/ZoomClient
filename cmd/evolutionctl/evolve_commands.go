package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"zoomClient/evolution"
	"zoomClient/experience"
)

const (
	maxCandidateJSONBytes = 32768
	maxRawReportJSONBytes = 8 << 20
	maxJSONDepth          = 64
)

var errEvolveCLIInputTooLarge = errors.New("evolve cli input exceeds byte limit")

// evolveCLIDeps carries injectable collaborators for the offline evolution
// command surface. Zero values use production file-backed services and the
// current workspace/clock. ServiceDependencies supplies L2-only collaborators
// such as Proposer, DevDatasets, and BaseAssets without a CLI-side fake.
type evolveCLIDeps struct {
	WorkspaceDir string
	ProjectID    string
	Store        evolution.VersionStore
	Clock        evolution.Clock
	Now          func() time.Time
	Experience   evolution.ExperienceReader

	ExperienceDependencies experience.Dependencies
	ServiceDependencies    evolution.ServiceDependencies
}

type evolveCLISession struct {
	rawExperience cliRawExperienceConfig
	workspace     string
	projectID     string
	dataRoot      string
	clock         evolution.Clock
	service       *evolution.Service
	status        *evolution.StatusReport
}

type evolveProposeData struct {
	CandidateID     string `json:"candidate_id"`
	ContentSHA256   string `json:"content_sha256"`
	ParentVersionID string `json:"parent_version_id"`
}

type evolveValidateData struct {
	Valid         bool   `json:"valid"`
	CandidateID   string `json:"candidate_id"`
	ContentSHA256 string `json:"content_sha256"`
}

type evolveRawReportData struct {
	RawSHA256 string `json:"raw_sha256"`
}

type evolveEvaluationData struct {
	ReportID    string   `json:"report_id"`
	Decision    string   `json:"decision"`
	ReasonCodes []string `json:"reason_codes"`
	VersionID   string   `json:"version_id,omitempty"`
}

type evolveActiveData struct {
	Generation            int64  `json:"generation"`
	ActiveVersionID       string `json:"active_version_id"`
	PreviousGoodVersionID string `json:"previous_good_version_id"`
}

var (
	cliFailureEvolveDisabled = cliFailure{
		code:    "disabled",
		message: "evolution disabled",
		exit:    2,
	}
	cliFailureInvalidCandidate = cliFailure{
		code:    "invalid_candidate",
		message: "invalid candidate",
		exit:    4,
	}
	cliFailureEvolveNotFound = cliFailureNotFound
	cliFailureCASConflict    = cliFailure{
		code:    "cas_conflict",
		message: "cas conflict",
		exit:    3,
	}
	cliFailureStale = cliFailure{
		code:    "stale",
		message: "stale evolution dependency",
		exit:    4,
	}
	cliFailureIsolationUnverified = cliFailure{
		code:    "isolation_unverified",
		message: "isolation unverified",
		exit:    2,
	}
	cliFailureRunnerUnavailable = cliFailure{
		code:    "runner_unavailable",
		message: "runner unavailable",
		exit:    2,
	}
	cliFailureGateNotPromoted = cliFailure{
		code:    "gate_not_promoted",
		message: "gate did not promote",
		exit:    4,
	}
	cliFailureFinalConfirmationFailed = cliFailure{
		code:    "final_confirmation_failed",
		message: "final confirmation failed",
		exit:    4,
	}
	cliFailureAutomaticPromotionUnavailable = cliFailure{
		code:    "automatic_promotion_unavailable",
		message: "automatic promotion unavailable",
		exit:    2,
	}
	cliFailureStaleEvidence = cliFailure{
		code:    "stale_evidence",
		message: "stale evidence",
		exit:    4,
	}
	cliFailureUntrustedEvaluator = cliFailure{
		code:    "untrusted_evaluator",
		message: "untrusted evaluator",
		exit:    4,
	}
	cliFailureDatasetRoleMismatch = cliFailure{
		code:    "dataset_role_mismatch",
		message: "dataset role mismatch",
		exit:    4,
	}
)

var evolveCLISubcommandFlags = map[string][]string{
	"propose":       {"file", "config-dir"},
	"validate":      {"file", "config-dir"},
	"import-report": {"file", "config-dir"},
	"gate":          {"raw-report", "config-dir"},
	"confirm-final": {"file", "expected-version", "config-dir"},
	"publish":       {"version", "expected-parent", "approve", "config-dir"},
	"rollback":      {"expected-active", "approve", "config-dir"},
	"status":        {"config-dir"},
}

var evolveCLISubcommandRequiredFlags = map[string][]string{
	"propose":       {"file", "config-dir"},
	"validate":      {"file", "config-dir"},
	"import-report": {"file", "config-dir"},
	"gate":          {"raw-report", "config-dir"},
	"confirm-final": {"file", "expected-version", "config-dir"},
	"publish":       {"version", "expected-parent", "config-dir"},
	"rollback":      {"expected-active", "config-dir"},
	"status":        {"config-dir"},
}

// runEvolveCLI is the standalone evolve command seam. args may begin with
// "evolve" for direct top-level dispatch or begin with the subcommand name.
func runEvolveCLI(
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	deps evolveCLIDeps,
) int {
	if stdout == nil {
		stdout = io.Discard
	}

	subcommand, flagArgs, ok := resolveEvolveCLICommand(args)
	if !ok {
		return writeCLIFailure(stdout, "evolve", cliFailureInvalidArguments)
	}
	command := evolveCLICommandName(subcommand)
	flags, ok := parseEvolveCLIFlags(subcommand, flagArgs)
	if !ok {
		return writeCLIFailure(stdout, command, cliFailureInvalidArguments)
	}

	result := executeEvolveCommand(subcommand, flags, stdin, deps)
	if result.failure != nil {
		return writeCLIFailure(stdout, command, *result.failure)
	}
	return writeCLISuccess(stdout, command, result.data, result.exit)
}

// resolveEvolveCLICommand is shared with the future main.go integration.
func resolveEvolveCLICommand(args []string) (string, []string, bool) {
	if len(args) == 0 {
		return "", nil, false
	}
	if args[0] == "evolve" {
		args = args[1:]
		if len(args) == 0 {
			return "", nil, false
		}
	}
	subcommand := args[0]
	if _, ok := evolveCLISubcommandFlags[subcommand]; !ok {
		return "", nil, false
	}
	return subcommand, args[1:], true
}

// parseEvolveCLIFlags enforces the fixed per-command flag set from
// DATA_CONTRACTS section 9.
func parseEvolveCLIFlags(
	subcommand string,
	args []string,
) (cliFlagValues, bool) {
	allowed, ok := evolveCLISubcommandFlags[subcommand]
	if !ok {
		return cliFlagValues{}, false
	}

	fs := flag.NewFlagSet("evolve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	ptrs := make(map[string]*string, len(allowed))
	for _, name := range allowed {
		value := new(string)
		ptrs[name] = value
		fs.StringVar(value, name, "", "")
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return cliFlagValues{}, false
	}

	present := make(map[string]bool, len(allowed))
	fs.Visit(func(f *flag.Flag) {
		present[f.Name] = true
	})
	for _, name := range evolveCLISubcommandRequiredFlags[subcommand] {
		if !present[name] || *ptrs[name] == "" {
			return cliFlagValues{}, false
		}
	}

	values := make(map[string]string, len(allowed))
	for _, name := range allowed {
		values[name] = *ptrs[name]
	}
	return cliFlagValues{values: values, present: present}, true
}

func evolveCLICommandName(subcommand string) string {
	return "evolve." + subcommand
}

// executeEvolveCommand returns a safe cliCommandResult so main.go can either
// use runEvolveCLI or reuse the existing envelope writers directly.
func executeEvolveCommand(
	subcommand string,
	flags cliFlagValues,
	stdin io.Reader,
	deps evolveCLIDeps,
) cliCommandResult {
	session, fail := setupEvolveCLISession(
		subcommand,
		flags.value("config-dir"),
		deps,
	)
	if fail != nil {
		return cliFailureResult(*fail)
	}

	switch subcommand {
	case "propose":
		return runEvolvePropose(session, flags, stdin)
	case "validate":
		return runEvolveValidate(session, flags, stdin)
	case "import-report":
		return runEvolveImportReport(session, flags, stdin)
	case "gate":
		return runEvolveGate(session, flags)
	case "confirm-final":
		return runEvolveConfirmFinal(session, flags, stdin)
	case "publish":
		return runEvolvePublish(session, flags)
	case "rollback":
		return runEvolveRollback(session, flags)
	case "status":
		return runEvolveStatus(session)
	default:
		return cliFailureResult(cliFailureInvalidArguments)
	}
}

type evolveCLICommandPlan struct {
	forward     bool
	rollback    bool
	status      bool
	store       bool
	experience  bool
	killSwitch  bool
	clock       bool
	baseAssets  bool
	proposer    bool
	devDatasets bool
}

func evolveCLICommandPlanFor(
	subcommand string,
) (evolveCLICommandPlan, bool) {
	switch subcommand {
	case "propose":
		return evolveCLICommandPlan{
			forward:     true,
			store:       true,
			experience:  true,
			killSwitch:  true,
			clock:       true,
			baseAssets:  true,
			proposer:    true,
			devDatasets: true,
		}, true
	case "validate", "import-report", "gate", "confirm-final":
		return evolveCLICommandPlan{
			forward:    true,
			store:      true,
			experience: true,
			killSwitch: true,
			clock:      true,
		}, true
	case "publish":
		return evolveCLICommandPlan{
			forward:    true,
			store:      true,
			experience: true,
			killSwitch: true,
			clock:      true,
			baseAssets: true,
		}, true
	case "rollback":
		return evolveCLICommandPlan{
			rollback:   true,
			store:      true,
			experience: true,
			killSwitch: true,
			clock:      true,
			baseAssets: true,
		}, true
	case "status":
		return evolveCLICommandPlan{
			status:     true,
			store:      true,
			experience: true,
			killSwitch: true,
			clock:      true,
			baseAssets: true,
		}, true
	default:
		return evolveCLICommandPlan{}, false
	}
}

type evolveCLIModeExperience struct {
	mode experience.Mode
}

func (r evolveCLIModeExperience) Get(
	context.Context,
	string,
	[]string,
) ([]experience.Record, error) {
	return nil, fmt.Errorf(
		"%w: mode experience unavailable",
		evolution.ErrInvalidConfig,
	)
}

func (r evolveCLIModeExperience) Mode() experience.Mode {
	return r.mode
}

type evolveCLIResolver struct {
	deps              evolveCLIDeps
	rawExperience     cliRawExperienceConfig
	workspace         string
	workspaceResolved bool
	dataRoot          string
	dataRootResolved  bool
}

func (r *evolveCLIResolver) resolveWorkspace() (string, error) {
	if r.workspaceResolved {
		return r.workspace, nil
	}
	workspaceInput := r.deps.WorkspaceDir
	if workspaceInput == "" {
		workspaceInput = r.deps.ExperienceDependencies.WorkspaceDir
	}
	workspace, err := cliWorkspaceDir(evolutionCLIDeps{
		WorkspaceDir: workspaceInput,
		Now:          r.deps.Now,
	})
	if err != nil {
		return "", err
	}
	r.workspace = workspace
	r.workspaceResolved = true
	return workspace, nil
}

func (r *evolveCLIResolver) resolveDataRoot() (string, error) {
	if r.dataRootResolved {
		return r.dataRoot, nil
	}
	workspace, err := r.resolveWorkspace()
	if err != nil {
		return "", err
	}
	dataRoot, err := experience.ResolveDataDir(
		workspace,
		r.rawExperience.Dir,
	)
	if err != nil {
		return "", err
	}
	r.dataRoot = dataRoot
	r.dataRootResolved = true
	return dataRoot, nil
}

func setupEvolveCLISession(
	subcommand string,
	configDir string,
	deps evolveCLIDeps,
) (*evolveCLISession, *cliFailure) {
	plan, ok := evolveCLICommandPlanFor(subcommand)
	if !ok {
		failure := cliFailureInvalidArguments
		return nil, &failure
	}
	rawEvolution, err := loadCLIEvolutionConfig(configDir)
	if err != nil {
		f := mapEvolveCLIError(err)
		return nil, &f
	}
	evolutionConfig, err := rawEvolution.toEvolutionConfig()
	if err != nil {
		f := mapEvolveCLIError(err)
		return nil, &f
	}
	rawExperience, err := loadCLIExperienceConfig(configDir)
	if err != nil {
		f := mapExperienceSetupError(err)
		return nil, &f
	}

	serviceDeps := deps.ServiceDependencies
	if deps.Store != nil {
		serviceDeps.Store = deps.Store
	}
	if deps.Experience != nil {
		serviceDeps.Experience = deps.Experience
	}
	resolver := &evolveCLIResolver{
		deps:          deps,
		rawExperience: rawExperience,
	}
	configuredMode, configuredValid := evolveConfiguredMode(
		evolutionConfig.Mode,
	)

	if plan.rollback {
		return setupEvolveRollbackSession(
			plan,
			configDir,
			evolutionConfig,
			rawExperience,
			configuredMode,
			configuredValid,
			resolver,
			serviceDeps,
			deps,
		)
	}

	// Disabled, reserved promote, and unknown configured modes never inspect
	// the kill switch or experience service, so they also never need workspace,
	// project, or evolution data-root resolution.
	if !configuredValid || configuredMode != evolution.ModeEvaluate {
		effective, effectiveErr := observeEvolveEffectiveMode(
			evolutionConfig,
			"",
			serviceDeps,
		)
		if effectiveErr != nil {
			f := mapEvolveCLIError(effectiveErr)
			return nil, &f
		}
		if plan.forward {
			if failure := evolveForwardFailure(effective); failure != nil {
				return nil, failure
			}
		}
		if plan.status {
			return &evolveCLISession{
				rawExperience: rawExperience,
				status:        evolveEarlyStatusReport(effective),
			}, nil
		}
		failure := cliFailureInvalidArguments
		return nil, &failure
	}

	killSwitch, fail := resolveEvolveKillSwitch(
		resolver,
		&serviceDeps,
		deps,
	)
	if fail != nil {
		return nil, fail
	}

	probeDeps := serviceDeps
	probeDeps.KillSwitch = killSwitch
	probeDeps.Experience = evolvePreflightExperience(
		rawExperience,
		serviceDeps.Experience,
	)
	effective, err := observeEvolveEffectiveMode(
		evolutionConfig,
		evolveCLIPreflightProjectID,
		probeDeps,
	)
	if err != nil {
		f := mapEvolveCLIError(err)
		return nil, &f
	}
	if plan.forward {
		if failure := evolveForwardFailure(effective); failure != nil {
			return nil, failure
		}
	}
	if plan.status &&
		effective.Mode != evolution.ModeEvaluate {
		return &evolveCLISession{
			rawExperience: rawExperience,
			status:        evolveEarlyStatusReport(effective),
		}, nil
	}

	return assembleEvolveCLISession(
		plan,
		configDir,
		evolutionConfig,
		rawExperience,
		resolver,
		serviceDeps,
		deps,
	)
}

func setupEvolveRollbackSession(
	plan evolveCLICommandPlan,
	configDir string,
	evolutionConfig evolution.Config,
	rawExperience cliRawExperienceConfig,
	configuredMode evolution.Mode,
	configuredValid bool,
	resolver *evolveCLIResolver,
	serviceDeps evolution.ServiceDependencies,
	deps evolveCLIDeps,
) (*evolveCLISession, *cliFailure) {
	killSwitch, fail := resolveEvolveKillSwitch(
		resolver,
		&serviceDeps,
		deps,
	)
	if fail != nil {
		return nil, fail
	}
	killSwitchActive, err := killSwitch.Active()
	if err != nil {
		failure := cliFailureKillSwitch
		return nil, &failure
	}
	if !killSwitchActive &&
		(!configuredValid || configuredMode != evolution.ModeEvaluate) {
		failure := cliFailureEvolveDisabled
		return nil, &failure
	}
	switch evolvePreflightExperience(
		rawExperience,
		serviceDeps.Experience,
	).Mode() {
	case experience.ModeObserve, experience.ModeEnabled:
	case experience.ModeOff:
		failure := cliFailureEvolveDisabled
		return nil, &failure
	default:
		failure := cliFailureInvalidConfig
		return nil, &failure
	}

	return assembleEvolveCLISession(
		plan,
		configDir,
		evolutionConfig,
		rawExperience,
		resolver,
		serviceDeps,
		deps,
	)
}

func assembleEvolveCLISession(
	plan evolveCLICommandPlan,
	configDir string,
	evolutionConfig evolution.Config,
	rawExperience cliRawExperienceConfig,
	resolver *evolveCLIResolver,
	serviceDeps evolution.ServiceDependencies,
	deps evolveCLIDeps,
) (*evolveCLISession, *cliFailure) {
	workspace, err := resolver.resolveWorkspace()
	if err != nil {
		f := mapExperienceSetupError(err)
		return nil, &f
	}
	projectCandidate := deps.ProjectID
	if projectCandidate == "" {
		projectCandidate = rawExperience.ProjectID
	}
	projectID, err := experience.ResolveProjectID(workspace, projectCandidate)
	if err != nil {
		f := mapExperienceSetupError(err)
		return nil, &f
	}

	clock := resolveEvolveClock(workspace, deps)
	if plan.clock {
		serviceDeps.Clock = clock
	}

	if plan.experience && serviceDeps.Experience == nil {
		experienceDeps := deps.ExperienceDependencies
		if experienceDeps.WorkspaceDir == "" {
			experienceDeps.WorkspaceDir = workspace
		}
		if experienceDeps.Clock == nil {
			experienceDeps.Clock = clock
		}
		experienceService, setupErr := experience.NewService(
			rawExperience.toExperienceConfig(
				rawExperience.effectiveMode(),
				projectID,
			),
			experienceDeps,
		)
		if setupErr != nil {
			f := mapExperienceSetupError(setupErr)
			return nil, &f
		}
		serviceDeps.Experience = experienceService
	}

	dataRoot := resolver.dataRoot
	if plan.store && serviceDeps.Store == nil {
		dataRoot, err = resolver.resolveDataRoot()
		if err != nil {
			f := mapExperienceSetupError(err)
			return nil, &f
		}
		serviceDeps.Store = evolution.NewFileVersionStore(dataRoot)
	}

	needBaseAssets := plan.baseAssets && serviceDeps.BaseAssets == nil
	needProposer := plan.proposer && serviceDeps.Proposer == nil
	if needBaseAssets || needProposer {
		bundle, assetErr := assembleCLIRuntimeAssets(
			cliRuntimeAssetRequest{
				ConfigDir:      configDir,
				WorkspaceDir:   workspace,
				NeedBaseAssets: needBaseAssets,
				NeedProposer:   needProposer,
			},
		)
		if assetErr != nil {
			f := mapEvolveCLIError(assetErr)
			return nil, &f
		}
		if needBaseAssets {
			serviceDeps.BaseAssets = bundle.BaseAssets
		}
		if needProposer {
			serviceDeps.Proposer = bundle.Proposer
		}
	}

	if plan.devDatasets && serviceDeps.DevDatasets == nil {
		dataRoot, err = resolver.resolveDataRoot()
		if err != nil {
			f := mapExperienceSetupError(err)
			return nil, &f
		}
		serviceDeps.DevDatasets = newDevDatasetSource(dataRoot)
	}

	service, err := evolution.NewService(
		evolutionConfig,
		projectID,
		serviceDeps,
	)
	if err != nil {
		f := mapEvolveCLIError(err)
		return nil, &f
	}

	return &evolveCLISession{
		rawExperience: rawExperience,
		workspace:     workspace,
		projectID:     projectID,
		dataRoot:      dataRoot,
		clock:         clock,
		service:       service,
	}, nil
}

const evolveCLIPreflightProjectID = "path:evolutionctl-preflight"

func evolveConfiguredMode(
	mode evolution.Mode,
) (evolution.Mode, bool) {
	switch evolution.Mode(strings.ToLower(strings.TrimSpace(string(mode)))) {
	case evolution.ModeDisabled:
		return evolution.ModeDisabled, true
	case evolution.ModeEvaluate:
		return evolution.ModeEvaluate, true
	case evolution.ModePromote:
		return evolution.ModePromote, true
	default:
		return evolution.ModeDisabled, false
	}
}

func evolvePreflightExperience(
	rawExperience cliRawExperienceConfig,
	experienceReader evolution.ExperienceReader,
) evolution.ExperienceReader {
	if experienceReader != nil {
		return experienceReader
	}
	return evolveCLIModeExperience{mode: rawExperience.effectiveMode()}
}

func observeEvolveEffectiveMode(
	evolutionConfig evolution.Config,
	projectID string,
	serviceDeps evolution.ServiceDependencies,
) (evolution.EffectiveMode, error) {
	service, err := evolution.NewService(
		evolutionConfig,
		projectID,
		serviceDeps,
	)
	if err != nil {
		return evolution.EffectiveMode{}, err
	}
	return service.EffectiveMode(context.Background())
}

func resolveEvolveKillSwitch(
	resolver *evolveCLIResolver,
	serviceDeps *evolution.ServiceDependencies,
	deps evolveCLIDeps,
) (evolution.KillSwitch, *cliFailure) {
	if serviceDeps.KillSwitch != nil {
		return serviceDeps.KillSwitch, nil
	}
	if deps.ExperienceDependencies.KillSwitch != nil {
		serviceDeps.KillSwitch = evolveExperienceKillSwitch{
			inner: deps.ExperienceDependencies.KillSwitch,
		}
		return serviceDeps.KillSwitch, nil
	}
	dataRoot, err := resolver.resolveDataRoot()
	if err != nil {
		f := mapExperienceSetupError(err)
		return nil, &f
	}
	serviceDeps.KillSwitch = evolution.NewFileKillSwitch(dataRoot)
	return serviceDeps.KillSwitch, nil
}

func evolveEarlyStatusReport(
	effective evolution.EffectiveMode,
) *evolution.StatusReport {
	report := evolution.StatusReport{
		Effective:   effective,
		ReasonCodes: []string{},
	}
	if effective.ReasonCode == "kill_switch" {
		report.KillSwitch = true
	}
	return &report
}

type evolveExperienceKillSwitch struct {
	inner experience.KillSwitch
}

func (k evolveExperienceKillSwitch) Active() (bool, error) {
	if k.inner == nil {
		return true, fmt.Errorf("%w: kill switch", experience.ErrInvalidConfig)
	}
	active, err := k.inner.Active()
	if err != nil {
		return true, fmt.Errorf("%w: kill switch", evolution.ErrKillSwitch)
	}
	return active, nil
}

func resolveEvolveClock(
	workspace string,
	deps evolveCLIDeps,
) evolution.Clock {
	switch {
	case deps.Clock != nil:
		return deps.Clock
	case deps.Now != nil:
		return evolutionCLIClock{deps: evolutionCLIDeps{Now: deps.Now}}
	case deps.ServiceDependencies.Clock != nil:
		return deps.ServiceDependencies.Clock
	case deps.ExperienceDependencies.Clock != nil:
		return deps.ExperienceDependencies.Clock
	default:
		return evolutionCLIClock{
			deps: evolutionCLIDeps{WorkspaceDir: workspace},
		}
	}
}

func ensureEvolveForwardAllowed(
	session *evolveCLISession,
) *cliFailure {
	effective, err := session.service.EffectiveMode(context.Background())
	if err != nil {
		f := mapEvolveCLIError(err)
		return &f
	}
	return evolveForwardFailure(effective)
}

func evolveForwardFailure(
	effective evolution.EffectiveMode,
) *cliFailure {
	if effective.Mode == evolution.ModeEvaluate &&
		effective.ReasonCode == "ok" {
		return nil
	}

	var failure cliFailure
	switch effective.ReasonCode {
	case "automatic_promotion_unavailable":
		failure = cliFailureAutomaticPromotionUnavailable
	case "kill_switch":
		failure = cliFailureKillSwitch
	case "invalid_config":
		failure = cliFailureInvalidConfig
	default:
		failure = cliFailureEvolveDisabled
	}
	return &failure
}

func runEvolvePropose(
	session *evolveCLISession,
	flags cliFlagValues,
	stdin io.Reader,
) cliCommandResult {
	if fail := ensureEvolveForwardAllowed(session); fail != nil {
		return cliFailureResult(*fail)
	}
	data, err := readEvolveCLIInput(
		flags.value("file"),
		stdin,
		maxCandidateJSONBytes,
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIInputError(err))
	}
	draft, err := decodeEvolveProposalDraft(data)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	candidate, err := session.service.Propose(context.Background(), draft)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	return cliCommandResult{data: evolveProposeData{
		CandidateID:     candidate.ID,
		ContentSHA256:   candidate.ContentSHA256,
		ParentVersionID: candidate.ParentVersionID,
	}}
}

func runEvolveValidate(
	session *evolveCLISession,
	flags cliFlagValues,
	stdin io.Reader,
) cliCommandResult {
	if fail := ensureEvolveForwardAllowed(session); fail != nil {
		return cliFailureResult(*fail)
	}
	data, err := readEvolveCLIInput(
		flags.value("file"),
		stdin,
		maxCandidateJSONBytes,
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIInputError(err))
	}
	if err = inspectEvolveCLIJSON(data); err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	candidate, err := evolution.DecodeCandidate(data)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	if err = session.service.ValidateCandidate(
		context.Background(),
		candidate,
	); err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	return cliCommandResult{data: evolveValidateData{
		Valid:         true,
		CandidateID:   candidate.ID,
		ContentSHA256: candidate.ContentSHA256,
	}}
}

func runEvolveImportReport(
	session *evolveCLISession,
	flags cliFlagValues,
	stdin io.Reader,
) cliCommandResult {
	if fail := ensureEvolveForwardAllowed(session); fail != nil {
		return cliFailureResult(*fail)
	}
	data, err := readEvolveCLIInput(
		flags.value("file"),
		stdin,
		maxRawReportJSONBytes,
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIInputError(err))
	}
	if err = inspectEvolveCLIJSON(data); err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	report, err := evolution.DecodeRunnerReport(data)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	ref, err := session.service.ImportReport(
		context.Background(),
		report,
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	return cliCommandResult{data: evolveRawReportData{
		RawSHA256: ref.RawSHA256,
	}}
}

func runEvolveGate(
	session *evolveCLISession,
	flags cliFlagValues,
) cliCommandResult {
	if fail := ensureEvolveForwardAllowed(session); fail != nil {
		return cliFailureResult(*fail)
	}
	result, err := session.service.GateRawReport(
		context.Background(),
		flags.value("raw-report"),
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	return cliCommandResult{data: evolveEvaluationData{
		ReportID:    result.Report.ID,
		Decision:    result.Report.Decision.Decision,
		ReasonCodes: evolveReasonCodes(result.Report.Decision.ReasonCodes),
		VersionID:   result.VersionID,
	}}
}

func runEvolveConfirmFinal(
	session *evolveCLISession,
	flags cliFlagValues,
	stdin io.Reader,
) cliCommandResult {
	if fail := ensureEvolveForwardAllowed(session); fail != nil {
		return cliFailureResult(*fail)
	}
	data, err := readEvolveCLIInput(
		flags.value("file"),
		stdin,
		maxRawReportJSONBytes,
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIInputError(err))
	}
	if err = inspectEvolveCLIJSON(data); err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	report, err := evolution.DecodeRunnerReport(data)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	expectedVersion := flags.value("expected-version")
	if report.Kind != evolution.ReportFinal ||
		report.Dataset.Role != evolution.DatasetFinal ||
		report.TargetVersionID != expectedVersion {
		return cliFailureResult(cliFailureFinalConfirmationFailed)
	}

	stored, err := session.service.ConfirmFinal(
		context.Background(),
		report,
		expectedVersion,
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	return cliCommandResult{data: evolveEvaluationData{
		ReportID:    stored.ID,
		Decision:    stored.Decision.Decision,
		ReasonCodes: evolveReasonCodes(stored.Decision.ReasonCodes),
	}}
}

func runEvolvePublish(
	session *evolveCLISession,
	flags cliFlagValues,
) cliCommandResult {
	if fail := ensureEvolveForwardAllowed(session); fail != nil {
		return cliFailureResult(*fail)
	}
	versionID := flags.value("version")
	approveID := flags.value("approve")
	if approveID != versionID {
		return cliFailureResult(cliFailureInvalidCandidate)
	}
	manifest, err := session.service.Publish(
		context.Background(),
		versionID,
		flags.value("expected-parent"),
		approveID,
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	return cliCommandResult{data: evolveActiveData{
		Generation:            manifest.Generation,
		ActiveVersionID:       manifest.ActiveVersionID,
		PreviousGoodVersionID: manifest.PreviousGoodVersionID,
	}}
}

func runEvolveRollback(
	session *evolveCLISession,
	flags cliFlagValues,
) cliCommandResult {
	approveID := flags.value("approve")
	if approveID == "" || approveID == flags.value("expected-active") {
		return cliFailureResult(cliFailureInvalidCandidate)
	}
	manifest, err := session.service.Rollback(
		context.Background(),
		flags.value("expected-active"),
		approveID,
	)
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	return cliCommandResult{data: evolveActiveData{
		Generation:            manifest.Generation,
		ActiveVersionID:       manifest.ActiveVersionID,
		PreviousGoodVersionID: manifest.PreviousGoodVersionID,
	}}
}

func runEvolveStatus(session *evolveCLISession) cliCommandResult {
	if session.status != nil {
		return evolveStatusResult(*session.status)
	}
	report, err := session.service.Status(context.Background())
	if err != nil {
		return cliFailureResult(mapEvolveCLIError(err))
	}
	return evolveStatusResult(report)
}

func evolveStatusResult(report evolution.StatusReport) cliCommandResult {
	exit := 0
	if report.LockBusy || report.Corrupt {
		exit = 3
	}
	return cliCommandResult{data: report, exit: exit}
}

func evolveReasonCodes(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	return append([]string(nil), values...)
}

func readEvolveCLIInput(
	path string,
	stdin io.Reader,
	maxBytes int64,
) (data []byte, returnErr error) {
	var input io.Reader
	if path == "-" {
		if stdin == nil {
			return nil, fmt.Errorf("%w: stdin", experience.ErrIO)
		}
		input = stdin
	} else {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer func() {
			if closeErr := file.Close(); closeErr != nil && returnErr == nil {
				data = nil
				returnErr = closeErr
			}
		}()
		input = file
	}

	data, readErr := io.ReadAll(io.LimitReader(input, maxBytes+1))
	if readErr != nil {
		return nil, readErr
	}
	if int64(len(data)) > maxBytes {
		return nil, errEvolveCLIInputTooLarge
	}
	return data, nil
}

func mapEvolveCLIInputError(err error) cliFailure {
	if errors.Is(err, errEvolveCLIInputTooLarge) {
		return cliFailureInvalidCandidate
	}
	return cliFailureInvalidArguments
}

func inspectEvolveCLIJSON(data []byte) error {
	if _, err := inspectEvolveStrictJSON(data); err != nil {
		return fmt.Errorf("%w: strict json", evolution.ErrInvalidCandidate)
	}
	return nil
}

func decodeEvolveProposalDraft(
	data []byte,
) (evolution.ProposalDraft, error) {
	if !utf8.Valid(data) {
		return evolution.ProposalDraft{},
			fmt.Errorf("%w: proposal draft utf8", evolution.ErrInvalidCandidate)
	}
	rootKeys, err := inspectEvolveStrictJSON(data)
	if err != nil {
		return evolution.ProposalDraft{},
			fmt.Errorf("%w: proposal draft json", evolution.ErrInvalidCandidate)
	}
	for _, required := range []string{
		"evidence_ids",
		"dev_dataset_id",
		"dev_dataset_version",
	} {
		if _, ok := rootKeys[required]; !ok {
			return evolution.ProposalDraft{},
				fmt.Errorf(
					"%w: proposal draft fields",
					evolution.ErrInvalidCandidate,
				)
		}
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var draft evolution.ProposalDraft
	if err := decoder.Decode(&draft); err != nil {
		return evolution.ProposalDraft{},
			fmt.Errorf("%w: proposal draft json", evolution.ErrInvalidCandidate)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return evolution.ProposalDraft{},
			fmt.Errorf("%w: proposal draft trailing", evolution.ErrInvalidCandidate)
	}
	return draft, nil
}

func inspectEvolveStrictJSON(data []byte) (map[string]struct{}, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("invalid utf-8")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 ||
		(trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, fmt.Errorf("root is not object or array")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	rootKeys := map[string]struct{}(nil)
	if trimmed[0] == '{' {
		rootKeys = make(map[string]struct{})
	}
	if err := inspectEvolveJSONValue(decoder, 1, rootKeys); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("trailing json")
		}
		return nil, err
	}
	return rootKeys, nil
}

func inspectEvolveJSONObjectBody(
	decoder *json.Decoder,
	depth int,
	keys map[string]struct{},
) error {
	if keys == nil {
		keys = make(map[string]struct{})
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("object key is not string")
		}
		if _, duplicate := keys[key]; duplicate {
			return fmt.Errorf("duplicate object key")
		}
		keys[key] = struct{}{}
		if err := inspectEvolveJSONValue(decoder, depth+1, nil); err != nil {
			return err
		}
	}
	return nil
}

func inspectEvolveJSONValue(
	decoder *json.Decoder,
	depth int,
	objectKeys map[string]struct{},
) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		switch token.(type) {
		case nil, bool, json.Number, float64, string:
			return nil
		default:
			return fmt.Errorf("unsupported json value")
		}
	}

	switch delim {
	case '{':
		if depth > maxJSONDepth {
			return fmt.Errorf("json depth exceeds %d", maxJSONDepth)
		}
		if err := inspectEvolveJSONObjectBody(
			decoder,
			depth,
			objectKeys,
		); err != nil {
			return err
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim('}') {
			return fmt.Errorf("unterminated object")
		}
		return nil
	case '[':
		if depth > maxJSONDepth {
			return fmt.Errorf("json depth exceeds %d", maxJSONDepth)
		}
		for decoder.More() {
			if err := inspectEvolveJSONValue(decoder, depth+1, nil); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim(']') {
			return fmt.Errorf("unterminated array")
		}
		return nil
	default:
		return fmt.Errorf("unexpected json delimiter")
	}
}

func mapExperienceSetupError(err error) cliFailure {
	switch {
	case errors.Is(err, experience.ErrInvalidConfig):
		return cliFailureInvalidConfig
	case errors.Is(err, experience.ErrScopeRejected):
		return cliFailureScopeRejected
	case errors.Is(err, experience.ErrKillSwitch):
		return cliFailureKillSwitch
	case errors.Is(err, experience.ErrStoreBusy):
		return cliFailureStoreBusy
	case errors.Is(err, experience.ErrCorruptStore):
		return cliFailureCorruptStore
	case errors.Is(err, experience.ErrIO):
		return cliFailureIO
	default:
		return mapEvolveCLIError(err)
	}
}

func mapEvolveCLIError(err error) cliFailure {
	if err == nil {
		return cliFailureInternal
	}

	switch evolution.ClassifyError(err) {
	case evolution.ErrorClassFinalConfirmationFailed:
		return cliFailureFinalConfirmationFailed
	case evolution.ErrorClassStaleEvidence:
		return cliFailureStaleEvidence
	}

	switch {
	case errors.Is(err, evolution.ErrInvalidConfig):
		return cliFailureInvalidConfig
	case errors.Is(err, evolution.ErrDisabled):
		return cliFailureEvolveDisabled
	case errors.Is(err, evolution.ErrKillSwitch):
		return cliFailureKillSwitch
	case errors.Is(err, evolution.ErrIsolationUnverified):
		return cliFailureIsolationUnverified
	case errors.Is(err, evolution.ErrRunnerUnavailable):
		return cliFailureRunnerUnavailable
	case errors.Is(err, evolution.ErrStoreBusy):
		return cliFailureStoreBusy
	case errors.Is(err, evolution.ErrCorruptStore):
		return cliFailureCorruptStore
	case errors.Is(err, evolution.ErrCASConflict):
		return cliFailureCASConflict
	case errors.Is(err, evolution.ErrSensitiveData):
		return cliFailureSensitiveData
	case errors.Is(err, evolution.ErrGateNotPromoted):
		return cliFailureGateNotPromoted
	case errors.Is(err, evolution.ErrInvalidCandidate):
		return cliFailureInvalidCandidate
	case errors.Is(err, evolution.ErrIDConflict):
		return cliFailureIDConflict
	case errors.Is(err, evolution.ErrStale):
		return cliFailureStale
	case errors.Is(err, evolution.ErrNotFound):
		return cliFailureEvolveNotFound
	case errors.Is(err, evolution.ErrIO):
		return cliFailureIO
	default:
		return cliFailureInternal
	}
}
