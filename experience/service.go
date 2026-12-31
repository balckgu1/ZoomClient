package experience

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// wallClock is the production default Clock. Tests must inject a deterministic
// Clock instead of relying on it.
type wallClock struct{}

func (wallClock) Now() time.Time {
	return time.Now().UTC()
}

// Service orchestrates capture, lifecycle, recall, and project isolation over
// an EventStore. It reconstructs projections from Store.Load on every call and
// retains no in-memory record/event cache.
type Service struct {
	cfg          Config
	projectID    string
	projectHash  string
	dir          string
	workspaceDir string
	store        EventStore
	clock        Clock
	ids          IDGenerator
	scanner      SecretScanner
	killSwitch   KillSwitch
}

// NewService validates and normalizes cfg. Off and unknown modes construct a
// no-op Service without validating numeric/dir/project values and without
// reading the kill switch or touching disk. Observe/enabled require a valid
// bound ProjectID and a data directory outside the workspace; they resolve and
// validate scope without creating directories or reading the kill switch.
func NewService(cfg Config, deps Dependencies) (*Service, error) {
	mode := normalizeMode(cfg.Mode)
	if mode == ModeOff {
		normalized := cfg
		normalized.Mode = ModeOff
		return &Service{
			cfg:          normalized,
			projectID:    normalized.ProjectID,
			dir:          normalized.Dir,
			workspaceDir: deps.WorkspaceDir,
		}, nil
	}

	norm, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	if norm.Mode == ModeOff {
		return &Service{
			cfg:          norm,
			projectID:    norm.ProjectID,
			dir:          norm.Dir,
			workspaceDir: deps.WorkspaceDir,
		}, nil
	}
	if err = validateProjectID(norm.ProjectID); err != nil {
		return nil, err
	}
	resolvedDir, err := ResolveDataDir(deps.WorkspaceDir, norm.Dir)
	if err != nil {
		return nil, err
	}
	norm.Dir = resolvedDir

	store := deps.Store
	if store == nil {
		store = NewFileStore(norm.Dir)
	}
	clock := deps.Clock
	if clock == nil {
		clock = wallClock{}
	}
	ids := resolveIDs(deps.IDs)
	scanner := resolveScanner(deps.Scanner)
	killSwitch := deps.KillSwitch
	if killSwitch == nil {
		killSwitch = NewFileKillSwitch(norm.Dir)
	}

	return &Service{
		cfg:          norm,
		projectID:    norm.ProjectID,
		projectHash:  HashProjectID(norm.ProjectID),
		dir:          norm.Dir,
		workspaceDir: deps.WorkspaceDir,
		store:        store,
		clock:        clock,
		ids:          ids,
		scanner:      scanner,
		killSwitch:   killSwitch,
	}, nil
}

// Mode returns the effective normalized mode.
func (s *Service) Mode() Mode {
	if s == nil {
		return ModeOff
	}
	if s.cfg.Mode != ModeObserve && s.cfg.Mode != ModeEnabled {
		return ModeOff
	}
	return s.cfg.Mode
}

func (s *Service) isOff() bool {
	if s == nil {
		return true
	}
	return s.cfg.Mode != ModeObserve && s.cfg.Mode != ModeEnabled
}

func (s *Service) checkKillSwitch() error {
	if s.killSwitch == nil {
		return nil
	}
	active, err := s.killSwitch.Active()
	if err != nil || active {
		return fmt.Errorf("%w: kill switch blocks experience operations", ErrKillSwitch)
	}
	return nil
}

// Capture validates and normalizes input, builds an experience_recorded event,
// enforces existing EventID idempotency/conflict and active-content dedupe, and
// returns the committed Record only after Store.Append succeeds.
func (s *Service) Capture(ctx context.Context, input CaptureInput) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if s.isOff() {
		return Record{}, fmt.Errorf("%w: capture disabled", ErrDisabled)
	}
	if err := s.checkKillSwitch(); err != nil {
		return Record{}, err
	}

	now := s.clock.Now().UTC()
	normalized, record, err := ValidateCaptureInput(s.cfg, now, s.ids, s.scanner, input)
	if err != nil {
		return Record{}, err
	}
	event, err := s.newRecordedEvent(normalized.EventID, record, now)
	if err != nil {
		return Record{}, err
	}

	events, err := s.store.Load(ctx, s.projectHash)
	if err != nil {
		return Record{}, err
	}
	if err = ctx.Err(); err != nil {
		return Record{}, err
	}
	proj := s.project(events)

	if existing, ok := proj.eventsByID[normalized.EventID]; ok {
		// Existing EventID is routed through Append so the store decides between
		// idempotent retry and ErrIDConflict; active-content dedupe must not mask it.
		if err = ctx.Err(); err != nil {
			return Record{}, err
		}
		var res AppendResult
		res, err = s.store.Append(ctx, s.projectHash, event)
		if err != nil {
			return Record{}, err
		}
		committed, ok := committedRecord(res, existing)
		if !ok {
			return Record{}, fmt.Errorf("%w: append returned no record", ErrIO)
		}
		return cloneRecord(committed), nil
	}

	if existing, ok := s.findActiveByContent(proj.active, record.ContentSHA256, now); ok {
		return cloneRecord(existing), nil
	}

	if err = ctx.Err(); err != nil {
		return Record{}, err
	}
	var res AppendResult
	if store, ok := s.store.(activeContentDedupeStore); ok {
		res, err = store.appendRecordedWithContentDedupe(
			ctx,
			s.projectHash,
			event,
			now,
		)
	} else {
		res, err = s.store.Append(ctx, s.projectHash, event)
	}
	if err != nil {
		return Record{}, err
	}
	committed, ok := committedRecord(res, event)
	if !ok {
		return Record{}, fmt.Errorf("%w: append returned no record", ErrIO)
	}
	return cloneRecord(committed), nil
}

// Recall reconstructs the active, unexpired projection, scores records, and
// returns deterministic topK hits. No hits or an all-empty query returns a
// non-nil empty slice.
func (s *Service) Recall(ctx context.Context, query Query) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.isOff() {
		return nil, fmt.Errorf("%w: recall disabled", ErrDisabled)
	}
	if query.ProjectID != s.projectID {
		return nil, fmt.Errorf("%w: query project mismatch", ErrScopeRejected)
	}
	if err := s.checkKillSwitch(); err != nil {
		return nil, err
	}
	if query.TaskClass != "" && !taskClassRe.MatchString(query.TaskClass) {
		return nil, fmt.Errorf("%w: invalid task class", ErrInvalidQuery)
	}
	if !utf8.ValidString(query.Query) {
		return nil, fmt.Errorf("%w: invalid query text", ErrInvalidQuery)
	}
	queryTags, err := normalizeServiceTags(query.Tags)
	if err != nil {
		return nil, err
	}
	queryText := strings.ToLower(strings.TrimSpace(query.Query))
	if query.TaskClass == "" && len(queryTags) == 0 && queryText == "" {
		return []Hit{}, nil
	}

	now := s.clock.Now().UTC()
	events, err := s.store.Load(ctx, s.projectHash)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proj := s.project(events)

	hits := make([]Hit, 0, len(proj.active))
	for _, rec := range proj.active {
		if !s.recordRetrievable(rec, now) {
			continue
		}
		score := scoreRecord(rec, query.TaskClass, queryTags, queryText)
		if score <= 0 {
			continue
		}
		hits = append(hits, Hit{Record: cloneRecord(rec), Score: score})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if hits[i].Record.ContentSHA256 != hits[j].Record.ContentSHA256 {
			return hits[i].Record.ContentSHA256 < hits[j].Record.ContentSHA256
		}
		return hits[i].Record.ID < hits[j].Record.ID
	})
	if len(hits) > s.cfg.TopK {
		hits = hits[:s.cfg.TopK]
	}
	if len(hits) == 0 {
		return []Hit{}, nil
	}
	return hits, nil
}

// Get returns active, unexpired records for exact projectID in first-request
// ID order after deduplication. Missing/inactive/expired IDs return ErrNotFound
// with no partial result. Malformed or empty ID requests return ErrInvalidQuery.
func (s *Service) Get(ctx context.Context, projectID string, ids []string) ([]Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.isOff() {
		return nil, fmt.Errorf("%w: get disabled", ErrDisabled)
	}
	if projectID != s.projectID {
		return nil, fmt.Errorf("%w: get project mismatch", ErrScopeRejected)
	}
	if err := s.checkKillSwitch(); err != nil {
		return nil, err
	}
	unique, err := validateGetIDs(ids)
	if err != nil {
		return nil, err
	}

	now := s.clock.Now().UTC()
	events, err := s.store.Load(ctx, s.projectHash)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proj := s.project(events)

	records := make([]Record, 0, len(unique))
	for _, id := range unique {
		rec, ok := proj.active[id]
		if !ok || !s.recordRetrievable(rec, now) {
			return nil, fmt.Errorf("%w: requested record not found", ErrNotFound)
		}
		records = append(records, cloneRecord(rec))
	}
	return records, nil
}

// InspectRecords is the read-only control-plane counterpart to Get. It keeps
// the same project, ID, projection, and expiry boundaries but does not consult
// the L1 kill switch, so L2 stale/status/rollback validation can inspect
// evidence during an explicit recovery operation.
func (s *Service) InspectRecords(
	ctx context.Context,
	projectID string,
	ids []string,
) ([]Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.isOff() {
		return nil, fmt.Errorf("%w: inspect disabled", ErrDisabled)
	}
	if projectID != s.projectID {
		return nil, fmt.Errorf("%w: inspect project mismatch", ErrScopeRejected)
	}
	unique, err := validateGetIDs(ids)
	if err != nil {
		return nil, err
	}

	now := s.clock.Now().UTC()
	events, err := s.store.Load(ctx, s.projectHash)
	if err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return nil, contextErr
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proj := s.project(events)

	records := make([]Record, 0, len(unique))
	for _, id := range unique {
		rec, ok := proj.active[id]
		if !ok || !s.recordRetrievable(rec, now) {
			return nil, fmt.Errorf("%w: requested record not found", ErrNotFound)
		}
		records = append(records, cloneRecord(rec))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

// Retire validates the target and appends exactly one experience_retired
// tombstone event. Targets that are missing, inactive, or expired return
// ErrNotFound without appending.
func (s *Service) Retire(ctx context.Context, id string, reason RetireReason, actor Actor) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.isOff() {
		return fmt.Errorf("%w: retire disabled", ErrDisabled)
	}
	if err := s.checkKillSwitch(); err != nil {
		return err
	}
	if !recordIDRe.MatchString(id) {
		return fmt.Errorf("%w: invalid record id", ErrInvalidQuery)
	}
	if !isValidRetireReason(reason) || !isValidActor(actor) {
		return fmt.Errorf("%w: invalid retire request", ErrInvalidQuery)
	}

	now := s.clock.Now().UTC()
	events, err := s.store.Load(ctx, s.projectHash)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	proj := s.project(events)
	target, ok := proj.active[id]
	if !ok || !s.recordRetrievable(target, now) {
		return fmt.Errorf("%w: retire target not found", ErrNotFound)
	}

	event, err := s.newRetiredEvent(s.nextEventID(), id, target.ContentSHA256, reason, actor, now)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if _, err = s.store.Append(ctx, s.projectHash, event); err != nil {
		return err
	}
	return nil
}

// Supersede validates oldID and the replacement input, appends one atomic
// experience_superseded event, and returns the committed replacement Record.
// Existing replacement EventIDs are routed through Append before old-target
// activity is evaluated so retries are idempotent and mismatches conflict.
func (s *Service) Supersede(ctx context.Context, oldID string, next CaptureInput) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if s.isOff() {
		return Record{}, fmt.Errorf("%w: supersede disabled", ErrDisabled)
	}
	if err := s.checkKillSwitch(); err != nil {
		return Record{}, err
	}
	if !recordIDRe.MatchString(oldID) {
		return Record{}, fmt.Errorf("%w: invalid old record id", ErrInvalidQuery)
	}
	if next.EventID == "" {
		return Record{}, fmt.Errorf("%w: supersede requires event_id", ErrInvalidCapture)
	}

	now := s.clock.Now().UTC()
	normalized, replacement, err := ValidateCaptureInput(s.cfg, now, s.ids, s.scanner, next)
	if err != nil {
		return Record{}, err
	}

	events, err := s.store.Load(ctx, s.projectHash)
	if err != nil {
		return Record{}, err
	}
	if err = ctx.Err(); err != nil {
		return Record{}, err
	}
	proj := s.project(events)

	if existing, ok := proj.eventsByID[normalized.EventID]; ok {
		oldSHA := proj.allHashes[oldID]
		var candidate Event
		candidate, err = s.newSupersededEvent(normalized.EventID, oldID, oldSHA, replacement, now)
		if err != nil {
			return Record{}, err
		}
		if err = ctx.Err(); err != nil {
			return Record{}, err
		}
		var res AppendResult
		res, err = s.store.Append(ctx, s.projectHash, candidate)
		if err != nil {
			return Record{}, err
		}
		committed, ok := committedRecord(res, existing)
		if !ok {
			return Record{}, fmt.Errorf("%w: append returned no replacement", ErrIO)
		}
		return cloneRecord(committed), nil
	}

	oldRec, ok := proj.active[oldID]
	if !ok || !s.recordRetrievable(oldRec, now) {
		return Record{}, fmt.Errorf("%w: supersede target not found", ErrNotFound)
	}
	candidate, err := s.newSupersededEvent(normalized.EventID, oldID, oldRec.ContentSHA256, replacement, now)
	if err != nil {
		return Record{}, err
	}
	if err = ctx.Err(); err != nil {
		return Record{}, err
	}
	res, err := s.store.Append(ctx, s.projectHash, candidate)
	if err != nil {
		return Record{}, err
	}
	committed, ok := committedRecord(res, candidate)
	if !ok {
		return Record{}, fmt.Errorf("%w: append returned no replacement", ErrIO)
	}
	return cloneRecord(committed), nil
}

// ---------------------------------------------------------------------------
// Event construction
// ---------------------------------------------------------------------------

func (s *Service) nextEventID() string {
	return "evt_" + s.ids.NewID()
}

func (s *Service) buildEvent(eventType EventType, eventID string, payload EventPayload, occurredAt time.Time) (Event, error) {
	payloadHash, err := ComputePayloadHash(payload)
	if err != nil {
		return Event{}, fmt.Errorf("%w: event payload hash failed", ErrIO)
	}
	dedupe, err := ComputeDedupeHash(eventType, s.projectHash, payload)
	if err != nil {
		return Event{}, fmt.Errorf("%w: event dedupe hash failed", ErrIO)
	}
	return Event{
		SchemaVersion: schemaVersion,
		EventID:       eventID,
		Type:          eventType,
		ProjectIDHash: s.projectHash,
		OccurredAt:    occurredAt.UTC(),
		Payload:       payload,
		DedupeSHA256:  dedupe,
		PayloadSHA256: payloadHash,
	}, nil
}

func (s *Service) newRecordedEvent(eventID string, record Record, occurredAt time.Time) (Event, error) {
	return s.buildEvent(EventRecorded, eventID, EventPayload{Record: &record}, occurredAt)
}

func (s *Service) newRetiredEvent(eventID, recordID, recordSHA string, reason RetireReason, actor Actor, occurredAt time.Time) (Event, error) {
	payload := EventPayload{
		RecordID:     recordID,
		RecordSHA256: recordSHA,
		ReasonCode:   reason,
		Actor:        actor,
	}
	return s.buildEvent(EventRetired, eventID, payload, occurredAt)
}

func (s *Service) newSupersededEvent(eventID, oldID, oldSHA string, replacement Record, occurredAt time.Time) (Event, error) {
	payload := EventPayload{
		OldRecordID:     oldID,
		OldRecordSHA256: oldSHA,
		Replacement:     &replacement,
	}
	return s.buildEvent(EventSuperseded, eventID, payload, occurredAt)
}

// ---------------------------------------------------------------------------
// Projection, validation, and retrieval helpers
// ---------------------------------------------------------------------------

type serviceProjection struct {
	active     map[string]Record
	allHashes  map[string]string
	eventsByID map[string]Event
}

// activeContentDedupeStore is an internal FileStore fast path for Capture.
// Public EventStore.Append keeps its per-event contract unchanged.
type activeContentDedupeStore interface {
	appendRecordedWithContentDedupe(
		ctx context.Context,
		projectHash string,
		event Event,
		now time.Time,
	) (AppendResult, error)
}

// project reconstructs the lifecycle projection from Load output, filtering
// events and records to the Service's exact project hash.
func (s *Service) project(events []Event) serviceProjection {
	return projectEvents(events, s.projectHash)
}

func projectEvents(events []Event, projectHash string) serviceProjection {
	proj := serviceProjection{
		active:     make(map[string]Record),
		allHashes:  make(map[string]string),
		eventsByID: make(map[string]Event),
	}
	for _, event := range events {
		if event.ProjectIDHash != projectHash {
			continue
		}
		if _, exists := proj.eventsByID[event.EventID]; !exists {
			proj.eventsByID[event.EventID] = event
		}
		switch event.Type {
		case EventRecorded:
			rec := event.Payload.Record
			if rec == nil || rec.ProjectIDHash != projectHash {
				continue
			}
			proj.active[rec.ID] = *rec
			proj.allHashes[rec.ID] = rec.ContentSHA256
		case EventRetired:
			delete(proj.active, event.Payload.RecordID)
		case EventSuperseded:
			delete(proj.active, event.Payload.OldRecordID)
			rec := event.Payload.Replacement
			if rec == nil || rec.ProjectIDHash != projectHash {
				continue
			}
			proj.active[rec.ID] = *rec
			proj.allHashes[rec.ID] = rec.ContentSHA256
		}
	}
	return proj
}

func (s *Service) recordRetrievable(rec Record, now time.Time) bool {
	return recordRetrievableForProject(rec, s.projectHash, now)
}

func recordRetrievableForProject(rec Record, projectHash string, now time.Time) bool {
	return rec.ProjectIDHash == projectHash &&
		rec.ExpiresAt.After(now) &&
		isValidOutcomeStatus(rec.Outcome.Status) &&
		isValidOutcomeSource(rec.Outcome.Source)
}

func (s *Service) findActiveByContent(active map[string]Record, contentSHA string, now time.Time) (Record, bool) {
	return findActiveByContentForProject(
		active,
		s.projectHash,
		contentSHA,
		now,
	)
}

func findActiveByContentForProject(
	active map[string]Record,
	projectHash,
	contentSHA string,
	now time.Time,
) (Record, bool) {
	var best Record
	found := false
	for id, rec := range active {
		if rec.ContentSHA256 != contentSHA ||
			!recordRetrievableForProject(rec, projectHash, now) {
			continue
		}
		if !found || id < best.ID {
			best = rec
			found = true
		}
	}
	return best, found
}

func normalizeServiceTags(tags []string) ([]string, error) {
	if len(tags) > maxTags {
		return nil, fmt.Errorf("%w: too many query tags", ErrInvalidQuery)
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if !tagRe.MatchString(tag) {
			return nil, fmt.Errorf("%w: invalid query tag", ErrInvalidQuery)
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	sort.Strings(out)
	return out, nil
}

func scoreRecord(rec Record, taskClass string, queryTags []string, queryText string) int {
	score := 0
	if taskClass != "" && rec.TaskClass == taskClass {
		score += 4
	}
	if len(queryTags) > 0 && len(rec.Tags) > 0 {
		recordTags := make(map[string]struct{}, len(rec.Tags))
		for _, tag := range rec.Tags {
			recordTags[tag] = struct{}{}
		}
		for _, tag := range queryTags {
			if _, ok := recordTags[tag]; ok {
				score += 2
			}
		}
	}
	if queryText != "" {
		if strings.Contains(strings.ToLower(rec.TaskSummary), queryText) {
			score++
		} else {
			for _, tag := range rec.Tags {
				if strings.Contains(strings.ToLower(tag), queryText) {
					score++
					break
				}
			}
		}
	}
	return score
}

func validateGetIDs(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: ids must be non-empty", ErrInvalidQuery)
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !recordIDRe.MatchString(id) {
			return nil, fmt.Errorf("%w: invalid record id", ErrInvalidQuery)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func committedRecord(res AppendResult, fallback Event) (Record, bool) {
	if res.Record != nil {
		return *res.Record, true
	}
	if rec := recordForEvent(res.Event); rec != nil {
		return *rec, true
	}
	if rec := recordForEvent(fallback); rec != nil {
		return *rec, true
	}
	return Record{}, false
}

func cloneRecord(rec Record) Record {
	cloned := rec
	if rec.Tags != nil {
		cloned.Tags = make([]string, len(rec.Tags))
		copy(cloned.Tags, rec.Tags)
	}
	if rec.ToolSteps != nil {
		cloned.ToolSteps = make([]ToolStep, len(rec.ToolSteps))
		copy(cloned.ToolSteps, rec.ToolSteps)
	}
	if rec.FailureCodes != nil {
		cloned.FailureCodes = make([]ErrorCode, len(rec.FailureCodes))
		copy(cloned.FailureCodes, rec.FailureCodes)
	}
	if rec.Lesson != nil {
		lesson := *rec.Lesson
		cloned.Lesson = &lesson
	}
	return cloned
}
