package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"zoomClient/experience"
)

const cliDefaultMaxPromptBytes = 2048

type cliExperienceSession struct {
	workspace string
	raw       cliRawExperienceConfig
	mode      experience.Mode
	projectID string
	service   *experience.Service
	deps      evolutionCLIDeps
}

type cliListData struct {
	Records []experience.Record `json:"records"`
}

type cliRecallData struct {
	Hits     []experience.Hit `json:"hits"`
	Rendered string           `json:"rendered"`
}

type cliRetireData struct {
	ID         string                  `json:"id"`
	ReasonCode experience.RetireReason `json:"reason_code"`
	Actor      experience.Actor        `json:"actor"`
	Retired    bool                    `json:"retired"`
}

type cliStatusData struct {
	Mode        string `json:"mode"`
	KillSwitch  bool   `json:"kill_switch"`
	LockBusy    bool   `json:"lock_busy"`
	Corrupt     bool   `json:"corrupt"`
	StoreExists bool   `json:"store_exists"`
}

func cliFailureResult(failure cliFailure) cliCommandResult {
	return cliCommandResult{failure: &failure}
}

func executeExperienceCommand(command string, flags cliFlagValues, stdin io.Reader, deps evolutionCLIDeps) cliCommandResult {
	raw, err := loadCLIExperienceConfig(flags.value("config-dir"))
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	mode := raw.effectiveMode()

	// Project candidate/flag consistency is a pure check (no filesystem or Git
	// access) and applies to every command, including off-mode diagnostics.
	if _, fail := cliProjectCandidate(raw, flags); fail != nil {
		return cliFailureResult(*fail)
	}
	if command != "status" && mode == experience.ModeOff {
		return cliFailureResult(cliFailureModeDisabled)
	}

	session, fail := setupCLIExperienceSession(raw, mode, flags, deps)
	if fail != nil {
		return cliFailureResult(*fail)
	}

	switch command {
	case "capture":
		return runCLICapture(session, flags, stdin)
	case "list":
		return runCLIList(session)
	case "recall":
		return runCLIRecall(session, flags, stdin)
	case "retire":
		return runCLIRetire(session, flags)
	case "status":
		return runCLIStatus(session)
	default:
		return cliFailureResult(cliFailureInvalidArguments)
	}
}

func cliProjectCandidate(raw cliRawExperienceConfig, flags cliFlagValues) (string, *cliFailure) {
	if raw.ProjectID != "" {
		if flags.has("project-id") && flags.value("project-id") != raw.ProjectID {
			f := cliFailureScopeRejected
			return "", &f
		}
		return raw.ProjectID, nil
	}
	if flags.has("project-id") {
		if flags.value("project-id") == "" {
			f := cliFailureScopeRejected
			return "", &f
		}
		return flags.value("project-id"), nil
	}
	return "", nil
}

func cliWorkspaceDir(deps evolutionCLIDeps) (string, error) {
	if deps.WorkspaceDir != "" {
		return deps.WorkspaceDir, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", cliConfigError("workspace")
	}
	return wd, nil
}

func setupCLIExperienceSession(raw cliRawExperienceConfig, mode experience.Mode, flags cliFlagValues, deps evolutionCLIDeps) (*cliExperienceSession, *cliFailure) {
	workspace, err := cliWorkspaceDir(deps)
	if err != nil {
		f := mapCLIError(err)
		return nil, &f
	}
	candidate, fail := cliProjectCandidate(raw, flags)
	if fail != nil {
		return nil, fail
	}
	projectID, err := experience.ResolveProjectID(workspace, candidate)
	if err != nil {
		f := mapCLIError(err)
		return nil, &f
	}
	svc, err := experience.NewService(
		raw.toExperienceConfig(mode, projectID),
		experience.Dependencies{
			WorkspaceDir: workspace,
			Clock:        evolutionCLIClock{deps: deps},
		},
	)
	if err != nil {
		f := mapCLIError(err)
		return nil, &f
	}
	return &cliExperienceSession{
		workspace: workspace,
		raw:       raw,
		mode:      mode,
		projectID: projectID,
		service:   svc,
		deps:      deps,
	}, nil
}

func runCLICapture(session *cliExperienceSession, flags cliFlagValues, stdin io.Reader) cliCommandResult {
	data, err := readCLIInput(flags.value("file"), stdin)
	if err != nil {
		return cliFailureResult(cliFailureInvalidArguments)
	}
	input, err := experience.DecodeCaptureInput(data)
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	record, err := session.service.Capture(context.Background(), input)
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	return cliCommandResult{data: record}
}

func runCLIList(session *cliExperienceSession) cliCommandResult {
	if session.mode != experience.ModeObserve && session.mode != experience.ModeEnabled {
		return cliFailureResult(cliFailureModeDisabled)
	}
	dataDir, err := experience.ResolveDataDir(session.workspace, session.raw.Dir)
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	if killSwitchActive(dataDir) {
		return cliFailureResult(cliFailureKillSwitch)
	}
	projectHash := experience.HashProjectID(session.projectID)
	events, err := experience.NewFileStore(dataDir).Load(context.Background(), projectHash)
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	records, err := activeRecordsFromEvents(events, session.deps.currentTime())
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	if records == nil {
		records = []experience.Record{}
	}
	return cliCommandResult{data: cliListData{Records: records}}
}

func activeRecordsFromEvents(events []experience.Event, now time.Time) ([]experience.Record, error) {
	active := make(map[string]experience.Record)
	for _, event := range events {
		switch event.Type {
		case experience.EventRecorded:
			if event.Payload.Record == nil {
				return nil, fmt.Errorf("%w: recorded event missing record", experience.ErrCorruptStore)
			}
			active[event.Payload.Record.ID] = *event.Payload.Record
		case experience.EventRetired:
			delete(active, event.Payload.RecordID)
		case experience.EventSuperseded:
			delete(active, event.Payload.OldRecordID)
			if event.Payload.Replacement == nil {
				return nil, fmt.Errorf("%w: superseded event missing replacement", experience.ErrCorruptStore)
			}
			active[event.Payload.Replacement.ID] = *event.Payload.Replacement
		default:
			return nil, fmt.Errorf("%w: unsupported event type", experience.ErrCorruptStore)
		}
	}

	records := make([]experience.Record, 0, len(active))
	for _, record := range active {
		if !record.ExpiresAt.After(now) {
			continue
		}
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		if !records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].CreatedAt.After(records[j].CreatedAt)
		}
		return records[i].ID < records[j].ID
	})
	return records, nil
}

func runCLIRecall(session *cliExperienceSession, flags cliFlagValues, stdin io.Reader) cliCommandResult {
	data, err := readCLIInput(flags.value("query-file"), stdin)
	if err != nil {
		return cliFailureResult(cliFailureInvalidArguments)
	}
	query, err := experience.DecodeQuery(data)
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	if !hasAllQueryKeys(data) {
		return cliFailureResult(cliFailureInvalidQuery)
	}
	if query.ProjectID != "" && query.ProjectID != session.projectID {
		return cliFailureResult(cliFailureScopeRejected)
	}
	if query.ProjectID == "" {
		query.ProjectID = session.projectID
	}

	hits, err := session.service.Recall(context.Background(), query)
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	if hits == nil {
		hits = []experience.Hit{}
	}
	budget := session.raw.MaxPromptBytes
	if budget == 0 {
		budget = cliDefaultMaxPromptBytes
	}
	rendered := experience.RenderPromptSection(hits, budget)
	return cliCommandResult{data: cliRecallData{Hits: hits, Rendered: rendered}}
}

func hasAllQueryKeys(data []byte) bool {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return false
	}
	for _, key := range []string{"project_id", "task_class", "tags", "query"} {
		if _, ok := raw[key]; !ok {
			return false
		}
	}
	return true
}

func runCLIRetire(session *cliExperienceSession, flags cliFlagValues) cliCommandResult {
	id := flags.value("id")
	reason := experience.RetireReason(flags.value("reason"))
	actor := experience.Actor(flags.value("actor"))
	if err := session.service.Retire(context.Background(), id, reason, actor); err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	return cliCommandResult{data: cliRetireData{
		ID:         id,
		ReasonCode: reason,
		Actor:      actor,
		Retired:    true,
	}}
}

func runCLIStatus(session *cliExperienceSession) cliCommandResult {
	dataDir, err := experience.ResolveDataDir(session.workspace, session.raw.Dir)
	if err != nil {
		return cliFailureResult(mapCLIError(err))
	}
	killSwitch := killSwitchActive(dataDir)

	projectHash := experience.HashProjectID(session.projectID)
	projectDir := filepath.Join(dataDir, "projects", projectHash)
	eventsPath := filepath.Join(projectDir, "events.jsonl")
	lockPath := filepath.Join(projectDir, ".lock")

	lockBusy := false
	if _, lerr := os.Lstat(lockPath); lerr == nil {
		lockBusy = true
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return cliFailureResult(mapCLIError(fmt.Errorf("%w: lock stat", experience.ErrIO)))
	}

	storeExists := false
	if _, serr := os.Stat(eventsPath); serr == nil {
		storeExists = true
	} else if !errors.Is(serr, fs.ErrNotExist) {
		return cliFailureResult(mapCLIError(fmt.Errorf("%w: events stat", experience.ErrIO)))
	}

	corrupt := false
	if !lockBusy && storeExists {
		_, loadErr := experience.NewFileStore(dataDir).Load(context.Background(), projectHash)
		switch {
		case loadErr == nil:
		case errors.Is(loadErr, experience.ErrCorruptStore):
			corrupt = true
		case errors.Is(loadErr, experience.ErrStoreBusy):
			lockBusy = true
		default:
			if loadErr != nil {
				return cliFailureResult(mapCLIError(loadErr))
			}
		}
	}

	exit := 0
	if lockBusy || corrupt {
		exit = 3
	}
	return cliCommandResult{
		data: cliStatusData{
			Mode:        string(session.mode),
			KillSwitch:  killSwitch,
			LockBusy:    lockBusy,
			Corrupt:     corrupt,
			StoreExists: storeExists,
		},
		exit: exit,
	}
}

func killSwitchActive(dataDir string) bool {
	ks := experience.NewFileKillSwitch(dataDir)
	if ks == nil {
		return true
	}
	active, err := ks.Active()
	return err != nil || active
}

func readCLIInput(path string, stdin io.Reader) ([]byte, error) {
	if path == "-" {
		if stdin == nil {
			return nil, fmt.Errorf("%w: stdin", experience.ErrIO)
		}
		return io.ReadAll(stdin)
	}
	return os.ReadFile(path)
}
