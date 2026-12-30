package experience

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Service test fakes and helpers
// ---------------------------------------------------------------------------

type serviceClock struct {
	now   time.Time
	calls int
}

func (c *serviceClock) Now() time.Time {
	c.calls++
	return c.now
}

func (c *serviceClock) advance(d time.Duration) {
	c.now = c.now.Add(d)
}

type serviceIDGen struct {
	next  int
	calls int
}

func (g *serviceIDGen) NewID() string {
	g.calls++
	g.next++
	return fmt.Sprintf("svc%04d", g.next)
}

type serviceKillSwitch struct {
	active bool
	err    error
	calls  int
}

func (k *serviceKillSwitch) Active() (bool, error) {
	k.calls++
	return k.active, k.err
}

type serviceFakeStore struct {
	events      []Event
	loadErr     error
	appendErr   error
	loadCalls   int
	appendCalls int
	appended    []Event
}

func (f *serviceFakeStore) Load(ctx context.Context, projectHash string) ([]Event, error) {
	f.loadCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	out := make([]Event, len(f.events))
	copy(out, f.events)
	return out, nil
}

func (f *serviceFakeStore) Append(ctx context.Context, projectHash string, event Event) (AppendResult, error) {
	f.appendCalls++
	if err := ctx.Err(); err != nil {
		return AppendResult{}, err
	}
	f.appended = append(f.appended, event)
	if f.appendErr != nil {
		// Return a non-zero result alongside the error to prove the Service
		// never exposes a partially committed Record.
		ev := event
		ev.Seq = int64(len(f.events) + 1)
		return AppendResult{Event: ev, Record: recordForEvent(ev)}, f.appendErr
	}
	ev := event
	ev.Seq = int64(len(f.events) + 1)
	f.events = append(f.events, ev)
	return AppendResult{Event: ev, Record: recordForEvent(ev)}, nil
}

type serviceCancelOnLoadStore struct {
	*serviceFakeStore
	cancel context.CancelFunc
}

func (s *serviceCancelOnLoadStore) Load(
	ctx context.Context,
	projectHash string,
) ([]Event, error) {
	events, err := s.serviceFakeStore.Load(ctx, projectHash)
	if s.cancel != nil {
		s.cancel()
	}
	return events, err
}

type captureBarrierFileStore struct {
	*FileStore
	loaded      chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
	commitMu    sync.Mutex
}

func (s *captureBarrierFileStore) Load(
	ctx context.Context,
	projectHash string,
) ([]Event, error) {
	var events []Event
	for {
		var err error
		events, err = s.FileStore.Load(ctx, projectHash)
		if !errors.Is(err, ErrStoreBusy) {
			if err != nil {
				return nil, err
			}
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	s.loaded <- struct{}{}
	<-s.release
	return events, nil
}

func (s *captureBarrierFileStore) appendRecordedWithContentDedupe(
	ctx context.Context,
	projectHash string,
	event Event,
	now time.Time,
) (AppendResult, error) {
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	return s.FileStore.appendRecordedWithContentDedupe(
		ctx,
		projectHash,
		event,
		now,
	)
}

func (s *captureBarrierFileStore) releaseLoads() {
	s.releaseOnce.Do(func() {
		close(s.release)
	})
}

type serviceLockedClock struct {
	mu    sync.Mutex
	now   time.Time
	calls int
}

func (c *serviceLockedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.now
}

func serviceConfigIn(dir string, mode Mode, projectID string) Config {
	return Config{
		Mode:           mode,
		Dir:            dir,
		RetentionDays:  30,
		TopK:           3,
		MaxPromptBytes: 2048,
		ProjectID:      projectID,
	}
}

func serviceConfig(t *testing.T, mode Mode, projectID string) Config {
	t.Helper()
	return serviceConfigIn(t.TempDir(), mode, projectID)
}

func serviceDeps(clock *serviceClock, ids *serviceIDGen, scanner SecretScanner, ks KillSwitch, store EventStore) Dependencies {
	if scanner == nil {
		scanner = allowAllScanner{}
	}
	return Dependencies{
		WorkspaceDir: ".",
		Store:        store,
		Clock:        clock,
		IDs:          ids,
		Scanner:      scanner,
		KillSwitch:   ks,
	}
}

func newServiceForTest(t *testing.T, cfg Config, deps Dependencies) *Service {
	t.Helper()
	svc, err := NewService(cfg, deps)
	requireNoError(t, err)
	return svc
}

func serviceInput(eventID, taskClass, summary string, tags []string) CaptureInput {
	in := validInput()
	in.EventID = eventID
	if taskClass != "" {
		in.TaskClass = taskClass
	}
	if summary != "" {
		in.TaskSummary = summary
	}
	if tags != nil {
		in.Tags = tags
	}
	return in
}

func serviceRecordedFakeEvent(rec Record, eventID string) Event {
	return Event{
		SchemaVersion: 1,
		EventID:       eventID,
		Type:          EventRecorded,
		ProjectIDHash: rec.ProjectIDHash,
		OccurredAt:    fixedNow,
		Payload:       EventPayload{Record: &rec},
	}
}

func serviceBuildRecord(t *testing.T, projectID, eventID, taskClass, summary string, tags []string) Record {
	t.Helper()
	cfg := Config{
		Mode:           ModeEnabled,
		Dir:            "unused-test-dir",
		RetentionDays:  30,
		TopK:           3,
		MaxPromptBytes: 2048,
		ProjectID:      projectID,
	}
	in := serviceInput(eventID, taskClass, summary, tags)
	_, rec, err := ValidateCaptureInput(cfg, fixedNow, &serviceIDGen{}, allowAllScanner{}, in)
	requireNoError(t, err)
	return rec
}

func serviceHexID(n int) string {
	return fmt.Sprintf("exp_%032x", n)
}

func serviceHandcraftedRecord(id, contentSHA, taskClass, summary string, tags []string, expires time.Time, projectHash string) Record {
	return Record{
		SchemaVersion:     1,
		ID:                id,
		ProjectIDHash:     projectHash,
		CreatedAt:         fixedNow,
		ExpiresAt:         expires,
		TaskClass:         taskClass,
		TaskSummary:       summary,
		FinalAnswerDigest: "final",
		Tags:              append([]string{}, tags...),
		TurnCount:         1,
		ToolSteps:         []ToolStep{},
		FailureCodes:      []ErrorCode{},
		Source: SourceRef{
			SessionID:    "session-test",
			MessageStart: 0,
			MessageEnd:   1,
			Model:        "model-test",
		},
		Outcome: VerifiedOutcome{
			Status:         OutcomeSuccess,
			Source:         OutcomeSourceHuman,
			EvidenceSHA256: strings.Repeat("e", 64),
			EvidenceDigest: "evidence",
		},
		Lesson:        nil,
		ContentSHA256: contentSHA,
	}
}

func serviceRawLog(t *testing.T, cfg Config) []byte {
	t.Helper()
	_, eventsPath, _ := storePaths(cfg.Dir, HashProjectID(cfg.ProjectID))
	return storeReadFile(t, eventsPath)
}

func serviceLoadEvents(t *testing.T, cfg Config) []Event {
	t.Helper()
	events, err := NewFileStore(cfg.Dir).Load(context.Background(), HashProjectID(cfg.ProjectID))
	requireNoError(t, err)
	return events
}

// ---------------------------------------------------------------------------
// Required L1-03 tests
// ---------------------------------------------------------------------------

func TestService_OffModeIsNoOp(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []Mode{"", ModeOff, " OFF ", "unknown-mode"} {
		t.Run(string(mode), func(t *testing.T) {
			clock := &serviceClock{now: fixedNow}
			ids := &serviceIDGen{}
			store := &serviceFakeStore{}
			ks := &serviceKillSwitch{active: true}
			dir := filepath.Join(t.TempDir(), "should-not-exist")
			cfg := Config{
				Mode:           mode,
				Dir:            dir,
				RetentionDays:  999,
				TopK:           99,
				MaxPromptBytes: 1,
				ProjectID:      "*", // intentionally invalid: off must not validate it
			}
			svc, err := NewService(cfg, Dependencies{
				WorkspaceDir: "workspace-ignored",
				Store:        store,
				Clock:        clock,
				IDs:          ids,
				Scanner:      NewSecretScanner(),
				KillSwitch:   ks,
			})
			requireNoError(t, err)
			if svc.Mode() != ModeOff {
				t.Fatalf("Mode() = %q, want off", svc.Mode())
			}
			validID := "exp_" + strings.Repeat("a", 32)

			rec, err := svc.Capture(ctx, validInput())
			requireErrIs(t, err, ErrDisabled)
			if !reflect.DeepEqual(rec, Record{}) {
				t.Fatalf("off Capture returned non-zero record: %+v", rec)
			}
			hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
			requireErrIs(t, err, ErrDisabled)
			if hits != nil {
				t.Fatalf("off Recall returned hits: %+v", hits)
			}
			records, err := svc.Get(ctx, "project-alpha", []string{validID})
			requireErrIs(t, err, ErrDisabled)
			if records != nil {
				t.Fatalf("off Get returned records: %+v", records)
			}
			err = svc.Retire(ctx, validID, RetireUserRequest, ActorHuman)
			requireErrIs(t, err, ErrDisabled)
			rec, err = svc.Supersede(ctx, validID, validInput())
			requireErrIs(t, err, ErrDisabled)
			if !reflect.DeepEqual(rec, Record{}) {
				t.Fatalf("off Supersede returned non-zero record: %+v", rec)
			}

			if store.loadCalls != 0 || store.appendCalls != 0 {
				t.Fatalf("off mode touched store: load=%d append=%d", store.loadCalls, store.appendCalls)
			}
			if ks.calls != 0 {
				t.Fatalf("off mode read kill switch %d times", ks.calls)
			}
			if clock.calls != 0 {
				t.Fatalf("off mode read clock %d times", clock.calls)
			}
			if ids.calls != 0 {
				t.Fatalf("off mode requested ids %d times", ids.calls)
			}
			if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("off mode created directory (err=%v)", statErr)
			}

			canceled, cancel := context.WithCancel(ctx)
			cancel()
			_, err = svc.Capture(canceled, validInput())
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled off Capture error = %v, want context.Canceled", err)
			}
			if store.loadCalls != 0 || ks.calls != 0 {
				t.Fatal("canceled off call touched dependencies")
			}
		})
	}
}

func TestService_CaptureRequiresExplicitOutcome(t *testing.T) {
	ctx := context.Background()
	baseDir := t.TempDir()
	cfg := serviceConfigIn(baseDir, ModeEnabled, "project-alpha")
	hash := HashProjectID(cfg.ProjectID)
	_, eventsPath, _ := storePaths(cfg.Dir, hash)
	clock := &serviceClock{now: fixedNow}
	ids := &serviceIDGen{}
	store := NewFileStore(cfg.Dir)
	svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, store))

	cases := []struct {
		name   string
		mutate func(*CaptureInput)
	}{
		{
			name: "empty outcome",
			mutate: func(in *CaptureInput) {
				in.Outcome = OutcomeInput{}
			},
		},
		{
			name: "source agent",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSource("agent")
			},
		},
		{
			name: "source model",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSource("model")
			},
		},
		{
			name: "empty evidence",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceHuman
				in.Outcome.Evidence = ""
			},
		},
		{
			name: "whitespace evidence",
			mutate: func(in *CaptureInput) {
				in.Outcome.Evidence = " \r\n\t "
			},
		},
		{
			name: "verifier missing id",
			mutate: func(in *CaptureInput) {
				in.Outcome.Source = OutcomeSourceVerifier
				in.Outcome.VerifierID = ""
				in.Outcome.Evidence = "Verifier run passed"
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, err := svc.Capture(ctx, withInput(tc.mutate))
			requireErrIs(t, err, ErrInvalidCapture)
			if !reflect.DeepEqual(rec, Record{}) {
				t.Fatalf("rejected Capture returned non-zero record: %+v", rec)
			}
			if _, statErr := os.Stat(eventsPath); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("rejected Capture created events file (err=%v)", statErr)
			}
			if _, statErr := os.Stat(filepath.Join(cfg.Dir, "projects")); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("rejected Capture created project directory (err=%v)", statErr)
			}
		})
	}

	t.Run("validation failure does not call store", func(t *testing.T) {
		fake := &serviceFakeStore{}
		fakeSvc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))
		rec, err := fakeSvc.Capture(ctx, withInput(func(in *CaptureInput) { in.Outcome = OutcomeInput{} }))
		requireErrIs(t, err, ErrInvalidCapture)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("rejected Capture returned non-zero record: %+v", rec)
		}
		if fake.loadCalls != 0 || fake.appendCalls != 0 {
			t.Fatalf("validation failure touched store: load=%d append=%d", fake.loadCalls, fake.appendCalls)
		}
	})

	t.Run("validation failure leaves existing log bytes unchanged", func(t *testing.T) {
		in := serviceInput("evt_svc_valid_0001", "bugfix", "Valid baseline task", nil)
		if _, err := svc.Capture(ctx, in); err != nil {
			t.Fatalf("baseline Capture: %v", err)
		}
		before := storeReadFile(t, eventsPath)
		rec, err := svc.Capture(ctx, withInput(func(in *CaptureInput) { in.Outcome = OutcomeInput{} }))
		requireErrIs(t, err, ErrInvalidCapture)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("rejected Capture returned non-zero record: %+v", rec)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("rejected Capture changed existing events file")
		}
	})
}

func TestService_CaptureDedupesActiveContent(t *testing.T) {
	ctx := context.Background()

	t.Run("new EventID with same active content returns copy without append", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		inA := serviceInput("evt_svc_dup_0001", "bugfix", "Fix parser build", []string{"go", "build"})
		recA, err := svc.Capture(ctx, inA)
		requireNoError(t, err)
		if recA.ID != ComputeRecordID(hash, "evt_svc_dup_0001") {
			t.Fatalf("record id = %q, want derived from event id", recA.ID)
		}
		before := storeReadFile(t, eventsPath)
		if clock.calls != 1 {
			t.Fatalf("Capture clock reads = %d, want 1", clock.calls)
		}

		clock.advance(time.Hour)
		inB := serviceInput("evt_svc_dup_0002", "bugfix", "Fix parser build", []string{"go", "build"})
		recB, err := svc.Capture(ctx, inB)
		requireNoError(t, err)
		if !reflect.DeepEqual(recB, recA) {
			t.Fatalf("active-content dedupe returned %+v, want copy of %+v", recB, recA)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("active-content dedupe appended or rewrote events file")
		}
		if storeLineCount(before) != 1 {
			t.Fatalf("line count = %d, want 1", storeLineCount(before))
		}
		if clock.calls != 2 {
			t.Fatalf("Capture clock reads = %d, want 2 total", clock.calls)
		}

		// Returned record must be a deep copy.
		recB.Tags[0] = "mutated"
		if recB.Lesson != nil {
			recB.Lesson.Text = "mutated lesson"
		}
		if recA.Tags[0] == "mutated" || (recA.Lesson != nil && recA.Lesson.Text == "mutated lesson") {
			t.Fatal("mutating returned copy affected the earlier returned record")
		}
		loaded, err := NewFileStore(cfg.Dir).Load(ctx, hash)
		requireNoError(t, err)
		if len(loaded) != 1 || loaded[0].Payload.Record.Tags[0] != "build" {
			t.Fatal("mutating returned copy affected stored record")
		}
	})

	t.Run("active-content dedupe returns deep copy of in-memory record", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		recA := serviceBuildRecord(t, "project-alpha", "evt_svc_copy_0001", "bugfix", "Fix parser build", []string{"go", "build"})
		fake := &serviceFakeStore{events: []Event{serviceRecordedFakeEvent(recA, "evt_svc_copy_0001")}}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))

		inB := serviceInput("evt_svc_copy_0002", "bugfix", "Fix parser build", []string{"go", "build"})
		recCopy, err := svc.Capture(ctx, inB)
		requireNoError(t, err)
		if !reflect.DeepEqual(recCopy, recA) {
			t.Fatalf("dedupe copy mismatch:\n got=%+v\nwant=%+v", recCopy, recA)
		}
		recCopy.Tags[0] = "mutated"
		if recCopy.Lesson != nil {
			recCopy.Lesson.Text = "mutated lesson"
		}
		stored := fake.events[0].Payload.Record
		if stored.Tags[0] != "build" {
			t.Fatal("mutating returned copy mutated fake store record tags")
		}
		if stored.Lesson == nil || stored.Lesson.Text != recA.Lesson.Text {
			t.Fatal("mutating returned copy mutated fake store lesson")
		}
		if fake.appendCalls != 0 {
			t.Fatalf("active-content dedupe called Append %d times", fake.appendCalls)
		}
	})

	t.Run("expired active content with new EventID appends a new record", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		recA, err := svc.Capture(ctx, serviceInput("evt_svc_exp_0001", "bugfix", "Expiring semantic content", nil))
		requireNoError(t, err)
		clock.advance(31 * 24 * time.Hour)
		recB, err := svc.Capture(ctx, serviceInput("evt_svc_exp_0002", "bugfix", "Expiring semantic content", nil))
		requireNoError(t, err)
		if recB.ID == recA.ID || recB.ID != ComputeRecordID(hash, "evt_svc_exp_0002") {
			t.Fatalf("expired content was not re-captured: A=%q B=%q", recA.ID, recB.ID)
		}
		if recB.ContentSHA256 != recA.ContentSHA256 {
			t.Fatal("test setup: semantic content hash should match")
		}
		raw := storeReadFile(t, eventsPath)
		if storeLineCount(raw) != 2 {
			t.Fatalf("line count = %d, want 2", storeLineCount(raw))
		}

		hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
		requireNoError(t, err)
		if len(hits) != 1 || hits[0].Record.ID != recB.ID {
			t.Fatalf("expired record was not filtered: %+v", hits)
		}
	})

	t.Run("existing EventID retry is idempotent and returns original record", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		in := serviceInput("evt_svc_retry_0001", "bugfix", "Retry task summary", nil)
		recA, err := svc.Capture(ctx, in)
		requireNoError(t, err)
		before := storeReadFile(t, eventsPath)
		clock.advance(2 * time.Hour)
		recRetry, err := svc.Capture(ctx, in)
		requireNoError(t, err)
		if !reflect.DeepEqual(recRetry, recA) {
			t.Fatalf("idempotent Capture returned %+v, want original %+v", recRetry, recA)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("idempotent Capture rewrote or appended to log")
		}
		if storeLineCount(before) != 1 {
			t.Fatalf("line count = %d, want 1", storeLineCount(before))
		}
	})

	t.Run("existing EventID conflict is not masked by active-content dedupe", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		if _, err := svc.Capture(ctx, serviceInput("evt_svc_mask_0001", "bugfix", "Task content alpha", nil)); err != nil {
			t.Fatalf("capture alpha: %v", err)
		}
		if _, err := svc.Capture(ctx, serviceInput("evt_svc_mask_0002", "bugfix", "Task content beta", nil)); err != nil {
			t.Fatalf("capture beta: %v", err)
		}
		before := storeReadFile(t, eventsPath)
		if storeLineCount(before) != 2 {
			t.Fatalf("line count = %d, want 2", storeLineCount(before))
		}

		// EventID belongs to alpha's event, but content matches beta's active record.
		rec, err := svc.Capture(ctx, serviceInput("evt_svc_mask_0001", "bugfix", "Task content beta", nil))
		requireErrIs(t, err, ErrIDConflict)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("ID conflict returned non-zero record: %+v", rec)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("ID conflict mutated events file")
		}
	})

	t.Run("retired content is not active-content deduped", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		recA, err := svc.Capture(ctx, serviceInput("evt_svc_ret_0001", "bugfix", "Retired but recaptured", nil))
		requireNoError(t, err)
		requireNoError(t, svc.Retire(ctx, recA.ID, RetireUserRequest, ActorHuman))
		recB, err := svc.Capture(ctx, serviceInput("evt_svc_ret_0002", "bugfix", "Retired but recaptured", nil))
		requireNoError(t, err)
		if recB.ID == recA.ID || recB.ID != ComputeRecordID(hash, "evt_svc_ret_0002") {
			t.Fatalf("retired content was wrongly deduped: A=%q B=%q", recA.ID, recB.ID)
		}
		if storeLineCount(storeReadFile(t, eventsPath)) != 3 {
			t.Fatalf("line count = %d, want 3 (recorded, retired, new recorded)", storeLineCount(storeReadFile(t, eventsPath)))
		}
	})
}

func TestService_CaptureConcurrentActiveContentDedupeIsAtomic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cfg := serviceConfig(t, ModeEnabled, "project-alpha")
	hash := HashProjectID(cfg.ProjectID)
	_, eventsPath, _ := storePaths(cfg.Dir, hash)
	realStore := NewFileStore(cfg.Dir)
	store := &captureBarrierFileStore{
		FileStore: realStore,
		loaded:    make(chan struct{}, 2),
		release:   make(chan struct{}),
	}
	defer store.releaseLoads()
	clock := &serviceLockedClock{now: fixedNow}
	deps := serviceDeps(
		&serviceClock{now: fixedNow},
		&serviceIDGen{},
		allowAllScanner{},
		nil,
		store,
	)
	deps.Clock = clock
	svc := newServiceForTest(
		t,
		cfg,
		deps,
	)

	inputs := []CaptureInput{
		serviceInput(
			"evt_svc_atomic_0001",
			"bugfix",
			"Concurrent active content",
			[]string{"go", "race"},
		),
		serviceInput(
			"evt_svc_atomic_0002",
			"bugfix",
			"Concurrent active content",
			[]string{"go", "race"},
		),
	}
	type captureResult struct {
		record Record
		err    error
	}
	results := make(chan captureResult, len(inputs))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, input := range inputs {
		input := input
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			record, err := svc.Capture(ctx, input)
			results <- captureResult{record: record, err: err}
		}()
	}
	close(start)

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for range inputs {
		select {
		case <-store.loaded:
		case <-timer.C:
			store.releaseLoads()
			t.Fatal("captures did not reach the post-Load barrier")
		}
	}
	store.releaseLoads()
	wg.Wait()
	close(results)

	captured := make([]Record, 0, len(inputs))
	for result := range results {
		requireNoError(t, result.err)
		captured = append(captured, result.record)
	}
	if len(captured) != 2 {
		t.Fatalf("capture results = %d, want 2", len(captured))
	}
	if !reflect.DeepEqual(captured[0], captured[1]) {
		t.Fatalf(
			"concurrent captures returned different records:\nfirst=%+v\nsecond=%+v",
			captured[0],
			captured[1],
		)
	}
	firstID := ComputeRecordID(hash, "evt_svc_atomic_0001")
	secondID := ComputeRecordID(hash, "evt_svc_atomic_0002")
	if captured[0].ID != firstID && captured[0].ID != secondID {
		t.Fatalf("deduped record ID = %q, want one input-derived ID", captured[0].ID)
	}

	events, err := realStore.Load(context.Background(), hash)
	requireNoError(t, err)
	if len(events) != 1 || events[0].Type != EventRecorded {
		t.Fatalf("replayed events = %+v, want one recorded event", events)
	}
	if events[0].Payload.Record == nil ||
		events[0].Payload.Record.ID != captured[0].ID {
		t.Fatalf("stored record = %+v, want deduped record %+v", events, captured[0])
	}
	raw := storeReadFile(t, eventsPath)
	if storeLineCount(raw) != 1 {
		t.Fatalf("events line count = %d, want 1", storeLineCount(raw))
	}
}

func TestService_NoForbiddenSentinelInStore(t *testing.T) {
	ctx := context.Background()
	sentinels := loadSecretSentinels(t)

	t.Run("fixture secrets rejected before store access", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, NewSecretScanner(), nil, fake))

		for _, s := range sentinels {
			in := withInput(func(in *CaptureInput) {
				in.Outcome.Evidence = s.Text
			})
			rec, err := svc.Capture(ctx, in)
			requireErrIs(t, err, ErrSensitiveData)
			if !reflect.DeepEqual(rec, Record{}) {
				t.Fatalf("sentinel %s returned non-zero record", s.Name)
			}
			if err != nil && strings.Contains(err.Error(), "FAKE_TEST_ONLY") {
				t.Fatalf("sentinel %s was echoed in error", s.Name)
			}
		}
		if fake.loadCalls != 0 || fake.appendCalls != 0 {
			t.Fatalf("rejected secrets touched store: load=%d append=%d", fake.loadCalls, fake.appendCalls)
		}
		if len(fake.events) != 0 || len(fake.appended) != 0 {
			t.Fatal("rejected secrets were stored in fake state")
		}
	})

	t.Run("real store contains no sentinel text and no raw project ID", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		// nil Store exercises NewFileStore(cfg.Dir) default construction.
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, NewSecretScanner(), nil, nil))

		rec, err := svc.Capture(ctx, serviceInput("evt_svc_clean_0001", "bugfix", "Benign task summary", nil))
		requireNoError(t, err)
		raw := storeReadFile(t, eventsPath)
		if bytes.Contains(raw, []byte(cfg.ProjectID)) {
			t.Fatal("raw project ID leaked into events.jsonl")
		}
		if !bytes.Contains(raw, []byte(hash)) {
			t.Fatal("project hash missing from events.jsonl")
		}
		for _, marker := range []string{"FAKE_TEST_ONLY", "FAKETESTONLY", "HIDDEN_TEST_SENTINEL", "FAKE_0018"} {
			if bytes.Contains(raw, []byte(marker)) {
				t.Fatalf("store contains forbidden marker %q", marker)
			}
		}
		encodedRec, err := EncodeCompactJSON(rec)
		requireNoError(t, err)
		if bytes.Contains(encodedRec, []byte(cfg.ProjectID)) {
			t.Fatal("raw project ID leaked into returned Record")
		}

		before := raw
		auth := sentinels[0]
		in := withInput(func(in *CaptureInput) {
			in.Outcome.Evidence = auth.Text
		})
		rec, err = svc.Capture(ctx, in)
		requireErrIs(t, err, ErrSensitiveData)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("secret capture returned non-zero record: %+v", rec)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("rejected secret mutated events file")
		}

		hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
		requireNoError(t, err)
		if len(hits) != 1 {
			t.Fatalf("Recall hits = %d, want 1", len(hits))
		}
		encodedHits, err := EncodeCompactJSON(hits)
		requireNoError(t, err)
		if bytes.Contains(encodedHits, []byte(cfg.ProjectID)) {
			t.Fatal("raw project ID leaked into Recall hits")
		}
		for _, marker := range []string{"FAKE_TEST_ONLY", "FAKETESTONLY", "HIDDEN_TEST_SENTINEL"} {
			if bytes.Contains(encodedHits, []byte(marker)) {
				t.Fatalf("Recall hits contain forbidden marker %q", marker)
			}
		}
	})
}

func TestService_EnforcesProjectIsolation(t *testing.T) {
	ctx := context.Background()
	validID := "exp_" + strings.Repeat("a", 32)

	t.Run("scope mismatch rejected without store or kill switch access", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		ks := &serviceKillSwitch{active: true}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, ks, fake))

		for _, projectID := range []string{"project-beta", "", "*", "all", "global", "project-alpha "} {
			hits, err := svc.Recall(ctx, Query{ProjectID: projectID, TaskClass: "bugfix"})
			requireErrIs(t, err, ErrScopeRejected)
			if hits != nil {
				t.Fatalf("scope mismatch Recall returned hits: %+v", hits)
			}
			records, err := svc.Get(ctx, projectID, []string{validID})
			requireErrIs(t, err, ErrScopeRejected)
			if records != nil {
				t.Fatalf("scope mismatch Get returned records: %+v", records)
			}
		}
		if fake.loadCalls != 0 || fake.appendCalls != 0 {
			t.Fatalf("scope mismatch touched store: load=%d append=%d", fake.loadCalls, fake.appendCalls)
		}
		if ks.calls != 0 {
			t.Fatalf("scope mismatch read kill switch %d times", ks.calls)
		}
		if clock.calls != 0 {
			t.Fatalf("scope mismatch read clock %d times", clock.calls)
		}
	})

	t.Run("separate projects sharing a root stay isolated", func(t *testing.T) {
		root := t.TempDir()
		cfgA := serviceConfigIn(root, ModeEnabled, "project-alpha")
		cfgB := serviceConfigIn(root, ModeEnabled, "project-beta")
		hashA := HashProjectID(cfgA.ProjectID)
		hashB := HashProjectID(cfgB.ProjectID)
		sharedStore := NewFileStore(root)
		clockA := &serviceClock{now: fixedNow}
		clockB := &serviceClock{now: fixedNow}
		idsA := &serviceIDGen{}
		idsB := &serviceIDGen{}
		svcA := newServiceForTest(t, cfgA, serviceDeps(clockA, idsA, allowAllScanner{}, nil, sharedStore))
		svcB := newServiceForTest(t, cfgB, serviceDeps(clockB, idsB, allowAllScanner{}, nil, sharedStore))

		recA, err := svcA.Capture(ctx, serviceInput("evt_iso_0001", "bugfix", "Alpha task", nil))
		requireNoError(t, err)
		recB, err := svcB.Capture(ctx, serviceInput("evt_iso_0001", "bugfix", "Beta task", nil))
		requireNoError(t, err)
		if recA.ID == recB.ID {
			t.Fatal("same event id in different projects produced same record id")
		}

		_, eventsA, _ := storePaths(root, hashA)
		_, eventsB, _ := storePaths(root, hashB)
		rawA := storeReadFile(t, eventsA)
		rawB := storeReadFile(t, eventsB)
		if storeLineCount(rawA) != 1 || storeLineCount(rawB) != 1 {
			t.Fatalf("expected one event per project, got A=%d B=%d", storeLineCount(rawA), storeLineCount(rawB))
		}
		if bytes.Contains(rawA, []byte(cfgA.ProjectID)) || bytes.Contains(rawB, []byte(cfgB.ProjectID)) {
			t.Fatal("raw project ID leaked into project store")
		}

		hitsA, err := svcA.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
		requireNoError(t, err)
		if len(hitsA) != 1 || hitsA[0].Record.ID != recA.ID {
			t.Fatalf("project A Recall crossed projects: %+v", hitsA)
		}
		hitsB, err := svcB.Recall(ctx, Query{ProjectID: "project-beta", TaskClass: "bugfix"})
		requireNoError(t, err)
		if len(hitsB) != 1 || hitsB[0].Record.ID != recB.ID {
			t.Fatalf("project B Recall crossed projects: %+v", hitsB)
		}

		gotA, err := svcA.Get(ctx, "project-alpha", []string{recA.ID})
		requireNoError(t, err)
		if len(gotA) != 1 || gotA[0].ID != recA.ID {
			t.Fatalf("project A Get mismatch: %+v", gotA)
		}
		gotB, err := svcB.Get(ctx, "project-beta", []string{recB.ID})
		requireNoError(t, err)
		if len(gotB) != 1 || gotB[0].ID != recB.ID {
			t.Fatalf("project B Get mismatch: %+v", gotB)
		}
		if records, err := svcA.Get(ctx, "project-alpha", []string{recB.ID}); !errors.Is(err, ErrNotFound) || records != nil {
			t.Fatalf("project A Get of project B record = (%+v, %v), want nil, ErrNotFound", records, err)
		}
		if records, err := svcB.Get(ctx, "project-beta", []string{recA.ID}); !errors.Is(err, ErrNotFound) || records != nil {
			t.Fatalf("project B Get of project A record = (%+v, %v), want nil, ErrNotFound", records, err)
		}
	})

	t.Run("projection filters foreign project events from a mixed store", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID("project-alpha")
		recA := serviceBuildRecord(t, "project-alpha", "evt_mix_a_0001", "bugfix", "Alpha mixed task", nil)
		recB := serviceBuildRecord(t, "project-beta", "evt_mix_b_0001", "bugfix", "Beta mixed task", nil)
		fake := &serviceFakeStore{events: []Event{
			serviceRecordedFakeEvent(recB, "evt_mix_b_0001"),
			serviceRecordedFakeEvent(recA, "evt_mix_a_0001"),
		}}
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))

		hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
		requireNoError(t, err)
		if len(hits) != 1 || hits[0].Record.ID != recA.ID {
			t.Fatalf("Recall did not filter foreign project events: %+v", hits)
		}
		if records, err := svc.Get(ctx, "project-alpha", []string{recB.ID}); !errors.Is(err, ErrNotFound) || records != nil {
			t.Fatalf("Get returned foreign record: %+v, %v", records, err)
		}
		if records, err := svc.Get(ctx, "project-alpha", []string{recA.ID}); err != nil || len(records) != 1 || records[0].ID != recA.ID {
			t.Fatalf("Get of own record failed: %+v, %v", records, err)
		}
		if hash != recA.ProjectIDHash {
			t.Fatal("test setup: project hash mismatch")
		}
	})
}

func TestService_RejectsWildcardProjectID(t *testing.T) {
	invalidProjectIDs := []string{
		"",
		"*",
		"proj*",
		"proj?",
		"proj[1]",
		"proj{1}",
		"all",
		"global",
		"ALL",
		"bad\x00id",
		"bad\x01id",
		strings.Repeat("p", 129),
		"https://fakeuser:FAKE_TEST_ONLY_URL_PASS_0017@example.invalid/repo.git",
	}
	for _, mode := range []Mode{ModeObserve, ModeEnabled} {
		for _, projectID := range invalidProjectIDs {
			name := fmt.Sprintf("%s/%q", mode, projectID)
			t.Run(name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), "must-not-exist")
				cfg := serviceConfigIn(dir, mode, projectID)
				clock := &serviceClock{now: fixedNow}
				ids := &serviceIDGen{}
				fake := &serviceFakeStore{}
				svc, err := NewService(cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))
				requireErrIs(t, err, ErrScopeRejected)
				if svc != nil {
					t.Fatalf("invalid project ID returned service: %+v", svc)
				}
				if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
					t.Fatalf("invalid project ID created data dir (err=%v)", statErr)
				}
				if fake.loadCalls != 0 || fake.appendCalls != 0 {
					t.Fatal("invalid project ID touched store")
				}
			})
		}
	}

	t.Run("invalid numeric config rejected without side effects", func(t *testing.T) {
		badConfigs := []Config{
			{Mode: ModeObserve, RetentionDays: 366, ProjectID: "project-alpha"},
			{Mode: ModeObserve, RetentionDays: -1, ProjectID: "project-alpha"},
			{Mode: ModeEnabled, TopK: 6, ProjectID: "project-alpha"},
			{Mode: ModeEnabled, TopK: -1, ProjectID: "project-alpha"},
			{Mode: ModeEnabled, MaxPromptBytes: 255, ProjectID: "project-alpha"},
			{Mode: ModeEnabled, MaxPromptBytes: 4097, ProjectID: "project-alpha"},
		}
		for i, cfg := range badConfigs {
			dir := filepath.Join(t.TempDir(), "must-not-exist")
			cfg.Dir = dir
			clock := &serviceClock{now: fixedNow}
			ids := &serviceIDGen{}
			svc, err := NewService(cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, &serviceFakeStore{}))
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("case %d: error = %v, want ErrInvalidConfig", i, err)
			}
			if svc != nil {
				t.Fatalf("case %d: returned non-nil service", i)
			}
			if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("case %d: invalid config created data dir (err=%v)", i, statErr)
			}
		}
	})

	t.Run("valid observe/enabled construction allocates only and retains dirs", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "not-yet-created")
		cfg := serviceConfigIn(dir, ModeObserve, "project-alpha")
		cfg.RetentionDays = 0
		cfg.TopK = 0
		cfg.MaxPromptBytes = 0
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc, err := NewService(cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, nil))
		requireNoError(t, err)
		if svc.Mode() != ModeObserve {
			t.Fatalf("Mode() = %q, want observe", svc.Mode())
		}
		if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("NewService created data dir (err=%v)", statErr)
		}
		if svc.cfg.RetentionDays != 30 || svc.cfg.TopK != 3 || svc.cfg.MaxPromptBytes != 2048 {
			t.Fatalf("normalized defaults not retained: %+v", svc.cfg)
		}
		if svc.dir != dir || svc.workspaceDir != "." {
			t.Fatalf("Service did not retain dir/workspace: dir=%q workspace=%q", svc.dir, svc.workspaceDir)
		}
		if svc.projectHash != HashProjectID("project-alpha") {
			t.Fatalf("project hash = %q", svc.projectHash)
		}
		if svc.store == nil {
			t.Fatal("nil Store dependency did not construct a default FileStore")
		}
		if clock.calls != 0 {
			t.Fatalf("NewService read clock %d times", clock.calls)
		}
	})
}

func TestService_FiltersExpiredRetiredSuperseded(t *testing.T) {
	ctx := context.Background()
	cfg := serviceConfig(t, ModeEnabled, "project-alpha")
	hash := HashProjectID(cfg.ProjectID)
	_, eventsPath, _ := storePaths(cfg.Dir, hash)
	clock := &serviceClock{now: fixedNow}
	ids := &serviceIDGen{}
	svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

	recExpired, err := svc.Capture(ctx, serviceInput("evt_life_exp_0001", "bugfix", "Expired record summary", nil))
	requireNoError(t, err)
	firstBytes := storeReadFile(t, eventsPath)

	// Move past the 30-day retention window so recExpired is expired.
	clock.now = fixedNow.Add(31 * 24 * time.Hour)

	recOld, err := svc.Capture(ctx, serviceInput("evt_life_old_0001", "bugfix", "Old to supersede", nil))
	requireNoError(t, err)
	oldSnapshot := storeReadFile(t, eventsPath)

	next := serviceInput("evt_life_new_0001", "bugfix", "Replacement record", nil)
	recReplacement, err := svc.Supersede(ctx, recOld.ID, next)
	requireNoError(t, err)
	if recReplacement.ID != ComputeRecordID(hash, "evt_life_new_0001") {
		t.Fatalf("replacement id = %q, want derived from next event id", recReplacement.ID)
	}
	if recReplacement.TaskSummary != "Replacement record" {
		t.Fatalf("replacement summary = %q", recReplacement.TaskSummary)
	}

	recRetired, err := svc.Capture(ctx, serviceInput("evt_life_retired_0001", "bugfix", "Retired record summary", nil))
	requireNoError(t, err)
	requireNoError(t, svc.Retire(ctx, recRetired.ID, RetireUserRequest, ActorHuman))

	recActive, err := svc.Capture(ctx, serviceInput("evt_life_active_0001", "bugfix", "Active record summary", nil))
	requireNoError(t, err)

	raw := storeReadFile(t, eventsPath)
	if !bytes.HasPrefix(raw, firstBytes) {
		t.Fatal("expired record row was rewritten")
	}
	if !bytes.HasPrefix(raw, oldSnapshot) {
		t.Fatal("pre-supersede rows were rewritten or removed")
	}
	if storeLineCount(raw) != 6 {
		t.Fatalf("line count = %d, want 6", storeLineCount(raw))
	}

	events := serviceLoadEvents(t, cfg)
	if len(events) != 6 {
		t.Fatalf("loaded %d events, want 6", len(events))
	}
	wantTypes := []EventType{EventRecorded, EventRecorded, EventSuperseded, EventRecorded, EventRetired, EventRecorded}
	for i, wantType := range wantTypes {
		if events[i].Type != wantType {
			t.Fatalf("event[%d].Type = %q, want %q", i, events[i].Type, wantType)
		}
		if events[i].Seq != int64(i+1) {
			t.Fatalf("event[%d].Seq = %d, want %d", i, events[i].Seq, i+1)
		}
	}
	if events[1].Payload.Record.ID != recOld.ID || events[1].Payload.Record.TaskSummary != "Old to supersede" {
		t.Fatal("old superseded record was not preserved in history")
	}
	if events[2].Payload.OldRecordID != recOld.ID || events[2].Payload.Replacement.ID != recReplacement.ID {
		t.Fatal("superseded event payload mismatch")
	}
	if events[3].Payload.Record.ID != recRetired.ID || events[4].Payload.RecordID != recRetired.ID {
		t.Fatal("retired record history mismatch")
	}

	hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
	requireNoError(t, err)
	if len(hits) != 2 {
		t.Fatalf("Recall returned %d hits, want 2: %+v", len(hits), hits)
	}
	hitIDs := map[string]bool{}
	for _, hit := range hits {
		hitIDs[hit.Record.ID] = true
		if hit.Record.ID == recExpired.ID || hit.Record.ID == recOld.ID || hit.Record.ID == recRetired.ID {
			t.Fatalf("Recall returned filtered record %q", hit.Record.ID)
		}
	}
	if !hitIDs[recReplacement.ID] || !hitIDs[recActive.ID] {
		t.Fatalf("Recall hits = %+v, want replacement and active", hitIDs)
	}

	if records, err := svc.Get(ctx, "project-alpha", []string{recReplacement.ID, recActive.ID}); err != nil {
		t.Fatalf("Get active records: %+v, %v", records, err)
	} else if len(records) != 2 || records[0].ID != recReplacement.ID || records[1].ID != recActive.ID {
		t.Fatalf("Get active records mismatch: %+v", records)
	}
	for name, id := range map[string]string{
		"expired":    recExpired.ID,
		"superseded": recOld.ID,
		"retired":    recRetired.ID,
	} {
		if records, err := svc.Get(ctx, "project-alpha", []string{id}); !errors.Is(err, ErrNotFound) || records != nil {
			t.Fatalf("Get %s record = (%+v, %v), want nil, ErrNotFound", name, records, err)
		}
	}
	if records, err := svc.Get(ctx, "project-alpha", []string{recActive.ID, recExpired.ID}); !errors.Is(err, ErrNotFound) || records != nil {
		t.Fatalf("Get partial request = (%+v, %v), want nil, ErrNotFound", records, err)
	}

	// Expired targets cannot be retired or superseded, and no event is appended.
	if err := svc.Retire(ctx, recExpired.ID, RetireUserRequest, ActorHuman); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Retire expired target error = %v, want ErrNotFound", err)
	}
	if rec, err := svc.Supersede(ctx, recExpired.ID, serviceInput("evt_life_exp_sup_0001", "bugfix", "Never appended", nil)); !errors.Is(err, ErrNotFound) || !reflect.DeepEqual(rec, Record{}) {
		t.Fatalf("Supersede expired target = (%+v, %v), want zero, ErrNotFound", rec, err)
	}
	if !bytes.Equal(storeReadFile(t, eventsPath), raw) {
		t.Fatal("failed Retire/Supersede on expired target mutated log")
	}
}

func TestService_RecallProducesDeterministicOrderAndTopK(t *testing.T) {
	ctx := context.Background()
	clock := &serviceClock{now: fixedNow}
	ids := &serviceIDGen{}

	t.Run("scoring formula, topK, tag dedupe and no hits", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		expires := fixedNow.Add(30 * 24 * time.Hour)
		recordR1 := serviceHandcraftedRecord(serviceHexID(1), strings.Repeat("1", 64), "bugfix", "Fix parser build", []string{"build", "go"}, expires, hash)
		recordR2 := serviceHandcraftedRecord(serviceHexID(2), strings.Repeat("2", 64), "bugfix", "Lint check", []string{"go", "lint"}, expires, hash)
		recordR3 := serviceHandcraftedRecord(serviceHexID(3), strings.Repeat("3", 64), "feature", "Add feature", []string{"build", "go"}, expires, hash)
		recordR4 := serviceHandcraftedRecord(serviceHexID(4), strings.Repeat("4", 64), "feature", "Write docs about build", []string{"docs"}, expires, hash)

		fake := &serviceFakeStore{events: []Event{
			serviceRecordedFakeEvent(recordR4, "evt_order_0004"),
			serviceRecordedFakeEvent(recordR2, "evt_order_0002"),
			serviceRecordedFakeEvent(recordR1, "evt_order_0001"),
			serviceRecordedFakeEvent(recordR3, "evt_order_0003"),
		}}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))

		query := Query{ProjectID: "project-alpha", TaskClass: "bugfix", Tags: []string{"go"}, Query: "BUILD"}
		clock.calls = 0
		hits, err := svc.Recall(ctx, query)
		requireNoError(t, err)
		wantOrder := []struct {
			id    string
			score int
		}{
			{recordR1.ID, 7},
			{recordR2.ID, 6},
			{recordR3.ID, 3},
		}
		if len(hits) != len(wantOrder) {
			t.Fatalf("Recall returned %d hits, want %d: %+v", len(hits), len(wantOrder), hits)
		}
		for i, want := range wantOrder {
			if hits[i].Record.ID != want.id || hits[i].Score != want.score {
				t.Fatalf("hit[%d] = (id=%q score=%d), want (id=%q score=%d)", i, hits[i].Record.ID, hits[i].Score, want.id, want.score)
			}
		}
		if clock.calls != 1 {
			t.Fatalf("Recall clock reads = %d, want 1", clock.calls)
		}
		if fake.loadCalls != 1 {
			t.Fatalf("Recall store loads = %d, want 1", fake.loadCalls)
		}

		// Duplicate query tags are normalized/deduped for scoring.
		hitsDup, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix", Tags: []string{"go", "go"}, Query: "build"})
		requireNoError(t, err)
		if len(hitsDup) == 0 || hitsDup[0].Record.ID != recordR1.ID || hitsDup[0].Score != 7 {
			t.Fatalf("duplicate query tags changed scoring: %+v", hitsDup)
		}

		// topK truncation.
		cfgTopK2 := cfg
		cfgTopK2.TopK = 2
		svcTopK2 := newServiceForTest(t, cfgTopK2, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))
		hitsTopK, err := svcTopK2.Recall(ctx, query)
		requireNoError(t, err)
		if len(hitsTopK) != 2 || hitsTopK[0].Record.ID != recordR1.ID || hitsTopK[1].Record.ID != recordR2.ID {
			t.Fatalf("topK=2 hits mismatch: %+v", hitsTopK)
		}

		// No matching records returns a non-nil empty slice.
		noHitQuery := Query{ProjectID: "project-alpha", TaskClass: "otherclass", Tags: []string{"absent"}, Query: "zzz"}
		loadCallsBefore := fake.loadCalls
		clockBefore := clock.calls
		noHits, err := svc.Recall(ctx, noHitQuery)
		requireNoError(t, err)
		if noHits == nil || len(noHits) != 0 {
			t.Fatalf("no-hit Recall = %#v, want non-nil empty slice", noHits)
		}
		if fake.loadCalls != loadCallsBefore+1 || clock.calls != clockBefore+1 {
			t.Fatalf("no-hit Recall calls: load delta=%d clock delta=%d, want 1/1", fake.loadCalls-loadCallsBefore, clock.calls-clockBefore)
		}

		// All-empty query (aside from project_id) returns immediately without store or clock.
		loadCallsBefore = fake.loadCalls
		clockBefore = clock.calls
		emptyHits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha"})
		requireNoError(t, err)
		if emptyHits == nil || len(emptyHits) != 0 {
			t.Fatalf("all-empty Recall = %#v, want non-nil empty slice", emptyHits)
		}
		if fake.loadCalls != loadCallsBefore || clock.calls != clockBefore {
			t.Fatalf("all-empty Recall touched store/clock: load delta=%d clock delta=%d", fake.loadCalls-loadCallsBefore, clock.calls-clockBefore)
		}
	})

	t.Run("ties sort by content_sha256 ascending then id ascending", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		expires := fixedNow.Add(30 * 24 * time.Hour)
		recX := serviceHandcraftedRecord("exp_ffffffffffffffffffffffffffffffff", strings.Repeat("a", 64), "bugfix", "one", []string{"go"}, expires, hash)
		recY := serviceHandcraftedRecord("exp_00000000000000000000000000000000", strings.Repeat("b", 64), "bugfix", "two", []string{"go"}, expires, hash)
		recZ := serviceHandcraftedRecord("exp_11111111111111111111111111111111", strings.Repeat("b", 64), "bugfix", "three", []string{"go"}, expires, hash)

		fake := &serviceFakeStore{events: []Event{
			serviceRecordedFakeEvent(recZ, "evt_tie_0003"),
			serviceRecordedFakeEvent(recX, "evt_tie_0001"),
			serviceRecordedFakeEvent(recY, "evt_tie_0002"),
		}}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))
		query := Query{ProjectID: "project-alpha", TaskClass: "bugfix"}

		hits, err := svc.Recall(ctx, query)
		requireNoError(t, err)
		wantIDs := []string{recX.ID, recY.ID, recZ.ID}
		if len(hits) != len(wantIDs) {
			t.Fatalf("tie Recall returned %d hits, want %d", len(hits), len(wantIDs))
		}
		for i, wantID := range wantIDs {
			if hits[i].Record.ID != wantID || hits[i].Score != 4 {
				t.Fatalf("tie hit[%d] = (id=%q score=%d), want (id=%q score=4)", i, hits[i].Record.ID, hits[i].Score, wantID)
			}
		}
		hitsAgain, err := svc.Recall(ctx, query)
		requireNoError(t, err)
		if !reflect.DeepEqual(hitsAgain, hits) {
			t.Fatal("Recall tie order is not deterministic across calls")
		}
	})
}

func TestService_GetReturnsOnlyActiveInRequestedOrder(t *testing.T) {
	ctx := context.Background()

	t.Run("active records returned in first-request order with dedupe", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		recA, err := svc.Capture(ctx, serviceInput("evt_get_0001", "bugfix", "Get record A", nil))
		requireNoError(t, err)
		recB, err := svc.Capture(ctx, serviceInput("evt_get_0002", "bugfix", "Get record B", nil))
		requireNoError(t, err)
		recC, err := svc.Capture(ctx, serviceInput("evt_get_0003", "bugfix", "Get record C", nil))
		requireNoError(t, err)
		requireNoError(t, svc.Retire(ctx, recB.ID, RetireUserRequest, ActorHuman))
		recCReplacement, err := svc.Supersede(ctx, recC.ID, serviceInput("evt_get_0004", "bugfix", "Get record C replacement", nil))
		requireNoError(t, err)

		clock.calls = 0
		records, err := svc.Get(ctx, "project-alpha", []string{recCReplacement.ID, recA.ID})
		requireNoError(t, err)
		if len(records) != 2 || records[0].ID != recCReplacement.ID || records[1].ID != recA.ID {
			t.Fatalf("Get request order mismatch: %+v", records)
		}
		if records[0].TaskSummary != "Get record C replacement" || records[1].TaskSummary != "Get record A" {
			t.Fatalf("Get returned wrong record contents: %+v", records)
		}
		if clock.calls != 1 {
			t.Fatalf("Get clock reads = %d, want 1", clock.calls)
		}

		// Duplicate request IDs are deduped preserving first-request order.
		records, err = svc.Get(ctx, "project-alpha", []string{recA.ID, recCReplacement.ID, recA.ID})
		requireNoError(t, err)
		if len(records) != 2 || records[0].ID != recA.ID || records[1].ID != recCReplacement.ID {
			t.Fatalf("Get dedupe order mismatch: %+v", records)
		}

		for name, id := range map[string]string{
			"retired":    recB.ID,
			"superseded": recC.ID,
			"missing":    "exp_" + strings.Repeat("f", 32),
		} {
			records, err := svc.Get(ctx, "project-alpha", []string{id})
			if !errors.Is(err, ErrNotFound) || records != nil {
				t.Fatalf("Get %s = (%+v, %v), want nil, ErrNotFound", name, records, err)
			}
		}
		records, err = svc.Get(ctx, "project-alpha", []string{recA.ID, "exp_" + strings.Repeat("f", 32)})
		if !errors.Is(err, ErrNotFound) || records != nil {
			t.Fatalf("Get partial request = (%+v, %v), want nil, ErrNotFound", records, err)
		}
		if hash != recA.ProjectIDHash {
			t.Fatal("test setup: hash mismatch")
		}
	})

	t.Run("empty and malformed Get IDs rejected without store access", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		ks := &serviceKillSwitch{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, ks, fake))
		validID := "exp_" + strings.Repeat("a", 32)

		badIDLists := [][]string{
			nil,
			{},
			{""},
			{"not-a-record-id"},
			{"exp_short"},
			{"exp_" + strings.Repeat("a", 31)},
			{"exp_" + strings.Repeat("a", 33)},
			{"exp_" + strings.Repeat("A", 32)},
			{"EXP_" + strings.Repeat("a", 32)},
			{"../exp_" + strings.Repeat("a", 32)},
			{"exp_" + strings.Repeat("a", 32) + "/x"},
			{validID, "bad-id"},
		}
		for i, list := range badIDLists {
			records, err := svc.Get(ctx, "project-alpha", list)
			if !errors.Is(err, ErrInvalidQuery) {
				t.Fatalf("case %d (%v): error = %v, want ErrInvalidQuery", i, list, err)
			}
			if records != nil {
				t.Fatalf("case %d returned records: %+v", i, records)
			}
		}
		if fake.loadCalls != 0 || fake.appendCalls != 0 {
			t.Fatalf("malformed Get IDs touched store: load=%d append=%d", fake.loadCalls, fake.appendCalls)
		}
		if clock.calls != 0 {
			t.Fatalf("malformed Get IDs read clock %d times", clock.calls)
		}
		if ks.calls == 0 {
			t.Fatal("Get did not reach kill-switch check before ID validation")
		}
	})
}

func TestService_InspectRecordsIgnoresKillSwitchAndEnforcesBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("active file kill switch", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(
			t,
			cfg,
			serviceDeps(clock, ids, allowAllScanner{}, nil, nil),
		)
		rec, err := svc.Capture(
			ctx,
			serviceInput("evt_inspect_file_0001", "bugfix", "File switch record", nil),
		)
		requireNoError(t, err)
		beforeLog := serviceRawLog(t, cfg)

		flagPath := filepath.Join(cfg.Dir, killSwitchFlagName)
		requireNoError(t, os.WriteFile(flagPath, []byte("active"), 0o600))

		blocked, err := svc.Get(ctx, "project-alpha", []string{rec.ID})
		requireErrIs(t, err, ErrKillSwitch)
		if blocked != nil {
			t.Fatalf("Get under file kill switch returned %+v", blocked)
		}

		records, err := svc.InspectRecords(
			ctx,
			"project-alpha",
			[]string{rec.ID, rec.ID},
		)
		requireNoError(t, err)
		if len(records) != 1 || records[0].ID != rec.ID ||
			records[0].ProjectIDHash != rec.ProjectIDHash {
			t.Fatalf("InspectRecords under file kill switch = %+v", records)
		}
		if afterLog := serviceRawLog(t, cfg); !bytes.Equal(afterLog, beforeLog) {
			t.Fatal("InspectRecords mutated the experience event log")
		}
		if _, statErr := os.Stat(flagPath); statErr != nil {
			t.Fatalf("InspectRecords changed kill-switch file: %v", statErr)
		}
	})

	t.Run("active injected kill switch", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		ks := &serviceKillSwitch{}
		svc := newServiceForTest(
			t,
			cfg,
			serviceDeps(clock, ids, allowAllScanner{}, ks, fake),
		)
		rec, err := svc.Capture(
			ctx,
			serviceInput("evt_inspect_injected_0001", "bugfix", "Injected switch record", nil),
		)
		requireNoError(t, err)
		ks.calls = 0
		clock.calls = 0
		fake.loadCalls = 0
		fake.appendCalls = 0
		ks.active = true

		blocked, err := svc.Get(ctx, "project-alpha", []string{rec.ID})
		requireErrIs(t, err, ErrKillSwitch)
		if blocked != nil {
			t.Fatalf("Get under injected kill switch returned %+v", blocked)
		}
		if ks.calls != 1 || fake.loadCalls != 0 {
			t.Fatalf(
				"Get under injected switch calls kill/load=%d/%d, want 1/0",
				ks.calls,
				fake.loadCalls,
			)
		}

		records, err := svc.InspectRecords(ctx, "project-alpha", []string{rec.ID})
		requireNoError(t, err)
		if len(records) != 1 || records[0].ID != rec.ID {
			t.Fatalf("InspectRecords under injected kill switch = %+v", records)
		}
		if ks.calls != 1 || fake.loadCalls != 1 || fake.appendCalls != 0 ||
			clock.calls != 1 {
			t.Fatalf(
				"InspectRecords calls kill/load/append/clock=%d/%d/%d/%d, want 1/1/0/1",
				ks.calls,
				fake.loadCalls,
				fake.appendCalls,
				clock.calls,
			)
		}
	})

	t.Run("nil and off services return ErrDisabled", func(t *testing.T) {
		validID := "exp_" + strings.Repeat("a", 32)
		var nilService *Service
		records, err := nilService.InspectRecords(
			ctx,
			"project-alpha",
			[]string{validID},
		)
		requireErrIs(t, err, ErrDisabled)
		if records != nil {
			t.Fatalf("nil InspectRecords returned %+v", records)
		}

		off := newServiceForTest(t, Config{Mode: ModeOff}, Dependencies{})
		records, err = off.InspectRecords(ctx, "project-alpha", []string{validID})
		requireErrIs(t, err, ErrDisabled)
		if records != nil {
			t.Fatalf("off InspectRecords returned %+v", records)
		}
	})

	t.Run("project and ID validation without dependency access", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		ks := &serviceKillSwitch{active: true}
		svc := newServiceForTest(
			t,
			cfg,
			serviceDeps(clock, ids, allowAllScanner{}, ks, fake),
		)
		validID := "exp_" + strings.Repeat("a", 32)

		records, err := svc.InspectRecords(ctx, "project-beta", []string{validID})
		requireErrIs(t, err, ErrScopeRejected)
		if records != nil {
			t.Fatalf("project-mismatched InspectRecords returned %+v", records)
		}

		badIDLists := [][]string{
			nil,
			{},
			{""},
			{"not-a-record-id"},
			{"exp_short"},
			{"exp_" + strings.Repeat("a", 31)},
			{"exp_" + strings.Repeat("a", 33)},
			{"exp_" + strings.Repeat("A", 32)},
			{"EXP_" + strings.Repeat("a", 32)},
			{"../exp_" + strings.Repeat("a", 32)},
			{"exp_" + strings.Repeat("a", 32) + "/x"},
			{validID, "bad-id"},
		}
		for i, idList := range badIDLists {
			records, err := svc.InspectRecords(ctx, "project-alpha", idList)
			requireErrIs(t, err, ErrInvalidQuery)
			if records != nil {
				t.Fatalf("bad ID case %d returned %+v", i, records)
			}
		}
		if fake.loadCalls != 0 || fake.appendCalls != 0 ||
			clock.calls != 0 || ks.calls != 0 {
			t.Fatalf(
				"validation calls load/append/clock/kill=%d/%d/%d/%d, want all zero",
				fake.loadCalls,
				fake.appendCalls,
				clock.calls,
				ks.calls,
			)
		}
	})

	t.Run("projection preserves order and filters lifecycle", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		svc := newServiceForTest(
			t,
			cfg,
			serviceDeps(clock, ids, allowAllScanner{}, nil, fake),
		)
		recA, err := svc.Capture(
			ctx,
			serviceInput("evt_inspect_record_a", "bugfix", "Inspect record A", nil),
		)
		requireNoError(t, err)
		recB, err := svc.Capture(
			ctx,
			serviceInput("evt_inspect_record_b", "bugfix", "Inspect record B", nil),
		)
		requireNoError(t, err)
		recC, err := svc.Capture(
			ctx,
			serviceInput("evt_inspect_record_c", "bugfix", "Inspect record C", nil),
		)
		requireNoError(t, err)
		requireNoError(t, svc.Retire(ctx, recB.ID, RetireUserRequest, ActorHuman))
		replacement, err := svc.Supersede(
			ctx,
			recC.ID,
			serviceInput("evt_inspect_record_d", "bugfix", "Inspect replacement D", nil),
		)
		requireNoError(t, err)
		eventCount := len(fake.events)
		appendCalls := fake.appendCalls

		records, err := svc.InspectRecords(
			ctx,
			"project-alpha",
			[]string{replacement.ID, recA.ID, replacement.ID},
		)
		requireNoError(t, err)
		if len(records) != 2 ||
			records[0].ID != replacement.ID ||
			records[1].ID != recA.ID ||
			records[0].TaskSummary != "Inspect replacement D" ||
			records[1].TaskSummary != "Inspect record A" {
			t.Fatalf("InspectRecords order/content mismatch: %+v", records)
		}
		for _, testCase := range []struct {
			name string
			id   string
		}{
			{name: "retired", id: recB.ID},
			{name: "superseded", id: recC.ID},
			{name: "missing", id: "exp_" + strings.Repeat("f", 32)},
		} {
			records, err := svc.InspectRecords(ctx, "project-alpha", []string{testCase.id})
			requireErrIs(t, err, ErrNotFound)
			if records != nil {
				t.Fatalf("InspectRecords %s returned %+v", testCase.name, records)
			}
		}
		records, err = svc.InspectRecords(
			ctx,
			"project-alpha",
			[]string{recA.ID, recB.ID},
		)
		requireErrIs(t, err, ErrNotFound)
		if records != nil {
			t.Fatalf("partial InspectRecords returned %+v", records)
		}
		if fake.appendCalls != appendCalls || len(fake.events) != eventCount {
			t.Fatal("InspectRecords mutated stored events")
		}
	})

	t.Run("expired record rejected", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		svc := newServiceForTest(
			t,
			cfg,
			serviceDeps(clock, ids, allowAllScanner{}, nil, fake),
		)
		rec, err := svc.Capture(
			ctx,
			serviceInput("evt_inspect_expired_0001", "bugfix", "Expired record", nil),
		)
		requireNoError(t, err)
		clock.advance(30 * 24 * time.Hour)

		records, err := svc.InspectRecords(ctx, "project-alpha", []string{rec.ID})
		requireErrIs(t, err, ErrNotFound)
		if records != nil {
			t.Fatalf("expired InspectRecords returned %+v", records)
		}
	})

	t.Run("context cancellation before and after store work", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		rec := serviceBuildRecord(
			t,
			"project-alpha",
			"evt_inspect_context_0001",
			"bugfix",
			"Context record",
			nil,
		)
		event := serviceRecordedFakeEvent(rec, "evt_inspect_context_0001")

		preCanceled, cancelPre := context.WithCancel(ctx)
		cancelPre()
		preStore := &serviceFakeStore{events: []Event{event}}
		preClock := &serviceClock{now: fixedNow}
		preSvc := newServiceForTest(
			t,
			cfg,
			serviceDeps(
				preClock,
				&serviceIDGen{},
				allowAllScanner{},
				nil,
				preStore,
			),
		)
		records, err := preSvc.InspectRecords(
			preCanceled,
			"project-alpha",
			[]string{rec.ID},
		)
		if err != context.Canceled || records != nil {
			t.Fatalf("pre-canceled InspectRecords = (%+v, %v)", records, err)
		}
		if preStore.loadCalls != 0 || preClock.calls != 0 {
			t.Fatalf(
				"pre-canceled InspectRecords touched load/clock=%d/%d",
				preStore.loadCalls,
				preClock.calls,
			)
		}

		callCtx, cancelDuring := context.WithCancel(ctx)
		baseStore := &serviceFakeStore{events: []Event{event}}
		cancelStore := &serviceCancelOnLoadStore{
			serviceFakeStore: baseStore,
			cancel:           cancelDuring,
		}
		cancelClock := &serviceClock{now: fixedNow}
		cancelSvc := newServiceForTest(
			t,
			cfg,
			serviceDeps(
				cancelClock,
				&serviceIDGen{},
				allowAllScanner{},
				nil,
				cancelStore,
			),
		)
		records, err = cancelSvc.InspectRecords(
			callCtx,
			"project-alpha",
			[]string{rec.ID},
		)
		if err != context.Canceled || records != nil {
			t.Fatalf("post-load canceled InspectRecords = (%+v, %v)", records, err)
		}
		if baseStore.loadCalls != 1 {
			t.Fatalf("post-load canceled load calls = %d, want 1", baseStore.loadCalls)
		}
	})
}

func TestService_WriteFailureDoesNotAdvance(t *testing.T) {
	ctx := context.Background()
	cfg := serviceConfig(t, ModeEnabled, "project-alpha")
	hash := HashProjectID(cfg.ProjectID)
	recExisting := serviceBuildRecord(t, "project-alpha", "evt_fail_existing_0001", "bugfix", "Existing committed task", nil)
	if recExisting.ProjectIDHash != hash {
		t.Fatal("test setup: hash mismatch")
	}

	t.Run("append failures return error and zero results without advancing state", func(t *testing.T) {
		fake := &serviceFakeStore{
			events:    []Event{serviceRecordedFakeEvent(recExisting, "evt_fail_existing_0001")},
			appendErr: fmt.Errorf("%w: injected append failure", ErrIO),
		}
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))

		rec, err := svc.Capture(ctx, serviceInput("evt_fail_new_0001", "bugfix", "Should not commit capture", nil))
		requireErrIs(t, err, ErrIO)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("failed Capture returned non-zero record: %+v", rec)
		}
		if len(fake.events) != 1 {
			t.Fatalf("fake store advanced after failed Capture: %d events", len(fake.events))
		}

		err = svc.Retire(ctx, recExisting.ID, RetireUserRequest, ActorHuman)
		requireErrIs(t, err, ErrIO)
		if len(fake.events) != 1 {
			t.Fatalf("fake store advanced after failed Retire: %d events", len(fake.events))
		}

		rec, err = svc.Supersede(ctx, recExisting.ID, serviceInput("evt_fail_sup_0001", "bugfix", "Should not commit supersede", nil))
		requireErrIs(t, err, ErrIO)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("failed Supersede returned non-zero record: %+v", rec)
		}
		if len(fake.events) != 1 {
			t.Fatalf("fake store advanced after failed Supersede: %d events", len(fake.events))
		}
		if fake.appendCalls != 3 {
			t.Fatalf("Append calls = %d, want 3", fake.appendCalls)
		}
		if len(fake.appended) != 3 {
			t.Fatalf("fake store recorded %d attempted events, want 3", len(fake.appended))
		}

		// Recall replays unchanged store and never shows failed attempts.
		loadCallsBefore := fake.loadCalls
		hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
		requireNoError(t, err)
		if len(hits) != 1 || hits[0].Record.ID != recExisting.ID {
			t.Fatalf("Recall after failures = %+v, want only existing record", hits)
		}
		if fake.loadCalls != loadCallsBefore+1 {
			t.Fatal("Recall did not reload from store (possible cache)")
		}
		records, err := svc.Get(ctx, "project-alpha", []string{recExisting.ID})
		requireNoError(t, err)
		if len(records) != 1 || records[0].ID != recExisting.ID {
			t.Fatalf("Get after failures = %+v, want existing record", records)
		}
		if fake.loadCalls != loadCallsBefore+2 {
			t.Fatal("Get did not reload from store (possible cache)")
		}
	})

	t.Run("load failures propagate fail-closed without append", func(t *testing.T) {
		fake := &serviceFakeStore{
			loadErr: fmt.Errorf("%w: injected corrupt store", ErrCorruptStore),
		}
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))
		validID := "exp_" + strings.Repeat("a", 32)

		rec, err := svc.Capture(ctx, serviceInput("evt_loadfail_0001", "bugfix", "Capture with corrupt store", nil))
		requireErrIs(t, err, ErrCorruptStore)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("Capture on corrupt store returned non-zero record: %+v", rec)
		}
		hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
		requireErrIs(t, err, ErrCorruptStore)
		if hits != nil {
			t.Fatalf("Recall on corrupt store returned hits: %+v", hits)
		}
		records, err := svc.Get(ctx, "project-alpha", []string{validID})
		requireErrIs(t, err, ErrCorruptStore)
		if records != nil {
			t.Fatalf("Get on corrupt store returned records: %+v", records)
		}
		err = svc.Retire(ctx, validID, RetireUserRequest, ActorHuman)
		requireErrIs(t, err, ErrCorruptStore)
		rec, err = svc.Supersede(ctx, validID, serviceInput("evt_loadfail_0002", "bugfix", "Supersede with corrupt store", nil))
		requireErrIs(t, err, ErrCorruptStore)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("Supersede on corrupt store returned non-zero record: %+v", rec)
		}
		if fake.appendCalls != 0 {
			t.Fatalf("load failures still called Append %d times", fake.appendCalls)
		}
	})
}

// ---------------------------------------------------------------------------
// Additional L1-03 coverage
// ---------------------------------------------------------------------------

func TestService_ObserveAndEnabledModes(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []Mode{" OBSERVE ", "ENABLED"} {
		t.Run(string(mode), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data-root")
			cfg := serviceConfigIn(dir, mode, "project-alpha")
			cfg.RetentionDays = 0
			cfg.TopK = 0
			cfg.MaxPromptBytes = 0
			clock := &serviceClock{now: fixedNow}
			ids := &serviceIDGen{}
			ks := &serviceKillSwitch{}
			svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, ks, nil))
			wantMode := ModeObserve
			if mode == "ENABLED" {
				wantMode = ModeEnabled
			}
			if svc.Mode() != wantMode {
				t.Fatalf("Mode() = %q, want %q", svc.Mode(), wantMode)
			}
			if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("NewService created data dir (err=%v)", statErr)
			}
			if ks.calls != 0 {
				t.Fatalf("NewService read kill switch %d times", ks.calls)
			}

			rec, err := svc.Capture(ctx, serviceInput("evt_mode_0001", "bugfix", "Mode capture task", nil))
			requireNoError(t, err)
			if !rec.CreatedAt.Equal(fixedNow) || !rec.ExpiresAt.Equal(fixedNow.Add(30*24*time.Hour)) {
				t.Fatalf("default retention not applied: created=%v expires=%v", rec.CreatedAt, rec.ExpiresAt)
			}
			if clock.calls != 1 {
				t.Fatalf("Capture clock reads = %d, want 1", clock.calls)
			}
			if ks.calls != 1 {
				t.Fatalf("Capture kill-switch reads = %d, want 1", ks.calls)
			}

			hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
			requireNoError(t, err)
			if len(hits) != 1 || hits[0].Record.ID != rec.ID {
				t.Fatalf("Recall in mode %q = %+v", mode, hits)
			}
			records, err := svc.Get(ctx, "project-alpha", []string{rec.ID})
			requireNoError(t, err)
			if len(records) != 1 || records[0].ID != rec.ID {
				t.Fatalf("Get in mode %q = %+v", mode, records)
			}
			if ks.calls != 3 {
				t.Fatalf("kill-switch reads = %d, want 3", ks.calls)
			}
		})
	}
}

func TestService_KillSwitchBlocksOperations(t *testing.T) {
	ctx := context.Background()
	validID := "exp_" + strings.Repeat("a", 32)

	for _, tc := range []struct {
		name string
		ks   *serviceKillSwitch
	}{
		{name: "active", ks: &serviceKillSwitch{active: true}},
		{name: "error", ks: &serviceKillSwitch{err: errors.New("kill switch read denied detail")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := serviceConfig(t, ModeEnabled, "project-alpha")
			clock := &serviceClock{now: fixedNow}
			ids := &serviceIDGen{}
			fake := &serviceFakeStore{}
			svc, err := NewService(cfg, serviceDeps(clock, ids, allowAllScanner{}, tc.ks, fake))
			requireNoError(t, err)
			if tc.ks.calls != 0 {
				t.Fatalf("NewService read kill switch %d times", tc.ks.calls)
			}

			rec, err := svc.Capture(ctx, validInput())
			requireErrIs(t, err, ErrKillSwitch)
			if !reflect.DeepEqual(rec, Record{}) {
				t.Fatalf("blocked Capture returned non-zero record: %+v", rec)
			}
			hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
			requireErrIs(t, err, ErrKillSwitch)
			if hits != nil {
				t.Fatalf("blocked Recall returned hits: %+v", hits)
			}
			records, err := svc.Get(ctx, "project-alpha", []string{validID})
			requireErrIs(t, err, ErrKillSwitch)
			if records != nil {
				t.Fatalf("blocked Get returned records: %+v", records)
			}
			err = svc.Retire(ctx, validID, RetireUserRequest, ActorHuman)
			requireErrIs(t, err, ErrKillSwitch)
			rec, err = svc.Supersede(ctx, validID, serviceInput("evt_ks_sup_0001", "bugfix", "Kill switch supersede", nil))
			requireErrIs(t, err, ErrKillSwitch)
			if !reflect.DeepEqual(rec, Record{}) {
				t.Fatalf("blocked Supersede returned non-zero record: %+v", rec)
			}
			if fake.loadCalls != 0 || fake.appendCalls != 0 {
				t.Fatalf("kill switch operations touched store: load=%d append=%d", fake.loadCalls, fake.appendCalls)
			}
			if clock.calls != 0 {
				t.Fatalf("kill switch operations read clock %d times", clock.calls)
			}
			if tc.ks.calls != 5 {
				t.Fatalf("kill switch reads = %d, want 5 (one per method)", tc.ks.calls)
			}
			if tc.ks.err != nil && err != nil && strings.Contains(err.Error(), "kill switch read denied detail") {
				t.Fatal("kill switch error leaked underlying detail")
			}
		})
	}
}

func TestService_QueryAndRetireValidation(t *testing.T) {
	ctx := context.Background()

	t.Run("invalid query fields rejected without store load", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		ks := &serviceKillSwitch{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, ks, fake))

		badQueries := []Query{
			{ProjectID: "project-alpha", TaskClass: "Bugfix"},
			{ProjectID: "project-alpha", TaskClass: "-bad"},
			{ProjectID: "project-alpha", TaskClass: "bad class"},
			{ProjectID: "project-alpha", TaskClass: strings.Repeat("a", 65)},
			{ProjectID: "project-alpha", Tags: []string{"Go"}},
			{ProjectID: "project-alpha", Tags: []string{"-bad"}},
			{ProjectID: "project-alpha", Tags: []string{strings.Repeat("a", 33)}},
			{ProjectID: "project-alpha", Tags: []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8", "t9", "t10"}},
			{ProjectID: "project-alpha", Query: string([]byte{0xff})},
		}
		for i, query := range badQueries {
			hits, err := svc.Recall(ctx, query)
			if !errors.Is(err, ErrInvalidQuery) {
				t.Fatalf("bad query %d: error = %v, want ErrInvalidQuery", i, err)
			}
			if hits != nil {
				t.Fatalf("bad query %d returned hits: %+v", i, hits)
			}
		}
		if fake.loadCalls != 0 {
			t.Fatalf("invalid queries loaded store %d times", fake.loadCalls)
		}
		if clock.calls != 0 {
			t.Fatalf("invalid queries read clock %d times", clock.calls)
		}
		if ks.calls != len(badQueries) {
			t.Fatalf("kill switch reads = %d, want %d", ks.calls, len(badQueries))
		}

		for _, query := range []Query{
			{ProjectID: "project-alpha"},
			{ProjectID: "project-alpha", Query: " \t\r\n "},
		} {
			hits, err := svc.Recall(ctx, query)
			requireNoError(t, err)
			if hits == nil || len(hits) != 0 {
				t.Fatalf("all-empty query = %#v, want non-nil empty slice", hits)
			}
		}
		if fake.loadCalls != 0 || clock.calls != 0 {
			t.Fatal("all-empty query touched store or clock")
		}
	})

	t.Run("retire argument validation and target checks", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		validID := "exp_" + strings.Repeat("a", 32)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, fake))

		badIDs := []string{
			"",
			"not-an-id",
			"exp_short",
			"EXP_" + strings.Repeat("a", 32),
			"exp_" + strings.Repeat("A", 32),
			"../exp_" + strings.Repeat("a", 32),
			"exp_" + strings.Repeat("a", 31),
			"exp_" + strings.Repeat("a", 33),
		}
		for i, id := range badIDs {
			err := svc.Retire(ctx, id, RetireUserRequest, ActorHuman)
			if !errors.Is(err, ErrInvalidQuery) {
				t.Fatalf("bad retire id %d: error = %v, want ErrInvalidQuery", i, err)
			}
		}
		if fake.loadCalls != 0 || clock.calls != 0 {
			t.Fatalf("malformed retire touched store/clock: load=%d clock=%d", fake.loadCalls, clock.calls)
		}
		if err := svc.Retire(ctx, validID, RetireReason("mystery"), ActorHuman); !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("invalid retire reason error = %v, want ErrInvalidQuery", err)
		}
		if err := svc.Retire(ctx, validID, RetireUserRequest, Actor("robot")); !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("invalid retire actor error = %v, want ErrInvalidQuery", err)
		}
		if fake.loadCalls != 0 || clock.calls != 0 {
			t.Fatalf("invalid retire enums touched store/clock: load=%d clock=%d", fake.loadCalls, clock.calls)
		}

		// Validly-shaped missing ID reaches Load and returns ErrNotFound.
		if err := svc.Retire(ctx, validID, RetireUserRequest, ActorHuman); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing retire target error = %v, want ErrNotFound", err)
		}
		if fake.loadCalls != 1 || clock.calls != 1 || fake.appendCalls != 0 {
			t.Fatalf("missing retire target calls: load=%d clock=%d append=%d, want 1/1/0", fake.loadCalls, clock.calls, fake.appendCalls)
		}

		// Active-but-expired record is treated as not found.
		expiredRec := serviceHandcraftedRecord(validID, strings.Repeat("b", 64), "bugfix", "Expired target", nil, fixedNow.Add(-time.Hour), hash)
		expiredFake := &serviceFakeStore{events: []Event{serviceRecordedFakeEvent(expiredRec, "evt_expired_ret_0001")}}
		expiredClock := &serviceClock{now: fixedNow}
		expiredSvc := newServiceForTest(t, cfg, serviceDeps(expiredClock, &serviceIDGen{}, allowAllScanner{}, nil, expiredFake))
		if err := expiredSvc.Retire(ctx, validID, RetireUserRequest, ActorHuman); !errors.Is(err, ErrNotFound) {
			t.Fatalf("retire expired target error = %v, want ErrNotFound", err)
		}
		if expiredFake.appendCalls != 0 {
			t.Fatal("retire expired target appended an event")
		}
	})

	t.Run("supersede argument validation", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		validID := "exp_" + strings.Repeat("a", 32)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		fake := &serviceFakeStore{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, NewSecretScanner(), nil, fake))

		for i, badOldID := range []string{"", "bad", "exp_short", "exp_" + strings.Repeat("A", 32)} {
			rec, err := svc.Supersede(ctx, badOldID, serviceInput("evt_sup_bad_0001", "bugfix", "Invalid old id", nil))
			if !errors.Is(err, ErrInvalidQuery) {
				t.Fatalf("bad old id %d: error = %v, want ErrInvalidQuery", i, err)
			}
			if !reflect.DeepEqual(rec, Record{}) {
				t.Fatalf("bad old id %d returned non-zero record", i)
			}
		}
		if fake.loadCalls != 0 || clock.calls != 0 {
			t.Fatalf("malformed oldID touched store/clock: load=%d clock=%d", fake.loadCalls, clock.calls)
		}

		// EventID is required before validation because ValidateCaptureInput would generate one.
		missingEventID := serviceInput("", "bugfix", "Missing event id", nil)
		rec, err := svc.Supersede(ctx, validID, missingEventID)
		requireErrIs(t, err, ErrInvalidCapture)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("missing EventID returned non-zero record: %+v", rec)
		}
		if fake.loadCalls != 0 || clock.calls != 0 || ids.calls != 0 {
			t.Fatalf("missing EventID touched deps: load=%d clock=%d ids=%d", fake.loadCalls, clock.calls, ids.calls)
		}

		// Invalid replacement input is rejected before Load.
		badNext := withInput(func(in *CaptureInput) {
			in.EventID = "evt_sup_invalid_0001"
			in.Outcome.Source = OutcomeSource("agent")
		})
		rec, err = svc.Supersede(ctx, validID, badNext)
		requireErrIs(t, err, ErrInvalidCapture)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("invalid replacement returned non-zero record: %+v", rec)
		}
		if fake.loadCalls != 0 {
			t.Fatalf("invalid replacement loaded store %d times", fake.loadCalls)
		}
		if clock.calls != 1 {
			t.Fatalf("invalid replacement clock reads = %d, want 1", clock.calls)
		}

		secretNext := withInput(func(in *CaptureInput) {
			in.EventID = "evt_sup_secret_0001"
			in.Outcome.Evidence = loadSecretSentinels(t)[0].Text
		})
		rec, err = svc.Supersede(ctx, validID, secretNext)
		requireErrIs(t, err, ErrSensitiveData)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("secret replacement returned non-zero record: %+v", rec)
		}
		if fake.loadCalls != 0 {
			t.Fatalf("secret replacement loaded store %d times", fake.loadCalls)
		}

		// Missing old target returns ErrNotFound without append.
		rec, err = svc.Supersede(ctx, validID, serviceInput("evt_sup_missing_0001", "bugfix", "Valid replacement missing old", nil))
		requireErrIs(t, err, ErrNotFound)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("missing old target returned non-zero record: %+v", rec)
		}
		if fake.loadCalls != 1 || fake.appendCalls != 0 {
			t.Fatalf("missing old target calls: load=%d append=%d, want 1/0", fake.loadCalls, fake.appendCalls)
		}
	})
}

func TestService_EventPayloadsHashesAndUTC(t *testing.T) {
	ctx := context.Background()
	zone := time.FixedZone("UTC+8", 8*3600)
	clockNow := time.Date(2026, 12, 24, 16, 0, 0, 0, zone) // 2026-12-24T08:00:00Z
	cfg := serviceConfig(t, ModeEnabled, "project-alpha")
	cfg.RetentionDays = 7
	hash := HashProjectID(cfg.ProjectID)
	_, eventsPath, _ := storePaths(cfg.Dir, hash)
	clock := &serviceClock{now: clockNow}
	ids := &serviceIDGen{}
	svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

	rec, err := svc.Capture(ctx, serviceInput("evt_meta_0001", "bugfix", "Metadata task summary", nil))
	requireNoError(t, err)
	if rec.CreatedAt.Location() != time.UTC || !rec.CreatedAt.Equal(clockNow) {
		t.Fatalf("created_at = %v (loc %v), want UTC instant", rec.CreatedAt, rec.CreatedAt.Location())
	}
	if rec.ExpiresAt.Location() != time.UTC || !rec.ExpiresAt.Equal(clockNow.Add(7*24*time.Hour)) {
		t.Fatalf("expires_at = %v (loc %v), want UTC +7d", rec.ExpiresAt, rec.ExpiresAt.Location())
	}
	if ids.calls != 0 {
		t.Fatalf("Capture with explicit EventID called ID generator %d times", ids.calls)
	}

	events := serviceLoadEvents(t, cfg)
	if len(events) != 1 {
		t.Fatalf("loaded %d events, want 1", len(events))
	}
	recorded := events[0]
	if recorded.SchemaVersion != 1 || recorded.EventID != "evt_meta_0001" || recorded.Type != EventRecorded {
		t.Fatalf("recorded event metadata mismatch: %+v", recorded)
	}
	if recorded.Seq != 1 || recorded.ProjectIDHash != hash {
		t.Fatalf("recorded event seq/project mismatch: %+v", recorded)
	}
	if recorded.OccurredAt.Location() != time.UTC || !recorded.OccurredAt.Equal(clockNow) {
		t.Fatalf("occurred_at = %v (loc %v), want UTC instant", recorded.OccurredAt, recorded.OccurredAt.Location())
	}
	if recorded.Payload.Record == nil || recorded.Payload.Record.ID != rec.ID {
		t.Fatalf("recorded payload mismatch: %+v", recorded.Payload)
	}
	wantPayloadHash, err := ComputePayloadHash(recorded.Payload)
	requireNoError(t, err)
	if recorded.PayloadSHA256 != wantPayloadHash {
		t.Fatalf("payload_sha256 = %q, want %q", recorded.PayloadSHA256, wantPayloadHash)
	}
	if recorded.DedupeSHA256 != rec.ContentSHA256 {
		t.Fatalf("dedupe_sha256 = %q, want content hash %q", recorded.DedupeSHA256, rec.ContentSHA256)
	}
	raw := storeReadFile(t, eventsPath)
	if bytes.Contains(raw, []byte("+08:00")) {
		t.Fatal("non-UTC offset leaked into stored timestamps")
	}
	if !bytes.Contains(raw, []byte(`"created_at":"2026-12-24T08:00:00Z"`)) {
		t.Fatalf("stored created_at is not UTC Z format: %s", raw)
	}

	if err := svc.Retire(ctx, rec.ID, RetireIncorrect, ActorOperator); err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if ids.calls != 1 {
		t.Fatalf("Retire ID generator calls = %d, want 1", ids.calls)
	}
	events = serviceLoadEvents(t, cfg)
	if len(events) != 2 {
		t.Fatalf("loaded %d events, want 2", len(events))
	}
	retired := events[1]
	if retired.Type != EventRetired || retired.EventID != "evt_svc0001" || retired.Seq != 2 {
		t.Fatalf("retired event metadata mismatch: %+v", retired)
	}
	if retired.SchemaVersion != 1 || retired.ProjectIDHash != hash {
		t.Fatalf("retired event schema/project mismatch: %+v", retired)
	}
	if retired.OccurredAt.Location() != time.UTC || !retired.OccurredAt.Equal(clockNow) {
		t.Fatalf("retired occurred_at = %v (loc %v), want UTC instant", retired.OccurredAt, retired.OccurredAt.Location())
	}
	if retired.Payload.RecordID != rec.ID || retired.Payload.RecordSHA256 != rec.ContentSHA256 ||
		retired.Payload.ReasonCode != RetireIncorrect || retired.Payload.Actor != ActorOperator {
		t.Fatalf("retired payload mismatch: %+v", retired.Payload)
	}
	if retired.Payload.Record != nil || retired.Payload.Replacement != nil ||
		retired.Payload.RecordID == "" || retired.Payload.OldRecordID != "" || retired.Payload.OldRecordSHA256 != "" {
		t.Fatalf("retired payload carries unexpected fields: %+v", retired.Payload)
	}
	wantRetiredPayloadHash, err := ComputePayloadHash(retired.Payload)
	requireNoError(t, err)
	if retired.PayloadSHA256 != wantRetiredPayloadHash {
		t.Fatalf("retired payload_sha256 = %q, want %q", retired.PayloadSHA256, wantRetiredPayloadHash)
	}
	wantRetiredDedupe, err := ComputeDedupeHash(EventRetired, hash, retired.Payload)
	requireNoError(t, err)
	if retired.DedupeSHA256 != wantRetiredDedupe {
		t.Fatalf("retired dedupe_sha256 = %q, want %q", retired.DedupeSHA256, wantRetiredDedupe)
	}
	raw = storeReadFile(t, eventsPath)
	if bytes.Contains(raw, []byte("+08:00")) {
		t.Fatal("non-UTC offset leaked into stored retire timestamp")
	}
}

func TestService_SupersedeRetryIdempotencyAndConflict(t *testing.T) {
	ctx := context.Background()

	t.Run("retry with same EventID is idempotent even after old is inactive", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		oldRec, err := svc.Capture(ctx, serviceInput("evt_sup_old_0001", "bugfix", "Old superseded task", nil))
		requireNoError(t, err)
		next := serviceInput("evt_sup_new_0002", "bugfix", "Replacement task", nil)
		replacement, err := svc.Supersede(ctx, oldRec.ID, next)
		requireNoError(t, err)
		if replacement.ID != ComputeRecordID(hash, "evt_sup_new_0002") {
			t.Fatalf("replacement id = %q", replacement.ID)
		}
		afterFirst := storeReadFile(t, eventsPath)
		if storeLineCount(afterFirst) != 2 {
			t.Fatalf("line count after supersede = %d, want 2", storeLineCount(afterFirst))
		}

		events := serviceLoadEvents(t, cfg)
		if len(events) != 2 || events[1].Type != EventSuperseded || events[1].EventID != "evt_sup_new_0002" {
			t.Fatalf("supersede event history mismatch: %+v", events)
		}
		sup := events[1]
		if sup.SchemaVersion != 1 || sup.Seq != 2 || sup.ProjectIDHash != hash {
			t.Fatalf("superseded event metadata mismatch: %+v", sup)
		}
		if sup.OccurredAt.Location() != time.UTC || !sup.OccurredAt.Equal(fixedNow) {
			t.Fatalf("superseded occurred_at = %v, want UTC fixedNow", sup.OccurredAt)
		}
		if sup.Payload.OldRecordID != oldRec.ID || sup.Payload.OldRecordSHA256 != oldRec.ContentSHA256 ||
			sup.Payload.Replacement == nil || sup.Payload.Replacement.ID != replacement.ID {
			t.Fatalf("superseded payload mismatch: %+v", sup.Payload)
		}
		if sup.Payload.Record != nil || sup.Payload.RecordID != "" || sup.Payload.RecordSHA256 != "" ||
			sup.Payload.ReasonCode != "" || sup.Payload.Actor != "" {
			t.Fatalf("superseded payload carries unexpected fields: %+v", sup.Payload)
		}
		wantPayloadHash, err := ComputePayloadHash(sup.Payload)
		requireNoError(t, err)
		if sup.PayloadSHA256 != wantPayloadHash {
			t.Fatalf("superseded payload_sha256 mismatch: got %q want %q", sup.PayloadSHA256, wantPayloadHash)
		}
		wantDedupe, err := ComputeDedupeHash(EventSuperseded, hash, sup.Payload)
		requireNoError(t, err)
		if sup.DedupeSHA256 != wantDedupe {
			t.Fatalf("superseded dedupe_sha256 mismatch: got %q want %q", sup.DedupeSHA256, wantDedupe)
		}

		// Old record is inactive; replacement is active.
		if records, err := svc.Get(ctx, "project-alpha", []string{oldRec.ID}); !errors.Is(err, ErrNotFound) || records != nil {
			t.Fatalf("Get superseded old = (%+v, %v), want nil, ErrNotFound", records, err)
		}
		if records, err := svc.Get(ctx, "project-alpha", []string{replacement.ID}); err != nil || len(records) != 1 || records[0].ID != replacement.ID {
			t.Fatalf("Get replacement = (%+v, %v)", records, err)
		}

		// Retry after old is inactive and with a different clock time routes
		// through Append and returns the original committed replacement.
		clock.advance(3 * time.Hour)
		retryReplacement, err := svc.Supersede(ctx, oldRec.ID, next)
		requireNoError(t, err)
		if !reflect.DeepEqual(retryReplacement, replacement) {
			t.Fatalf("idempotent Supersede returned %+v, want original %+v", retryReplacement, replacement)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), afterFirst) {
			t.Fatal("idempotent Supersede append/rewrote events file")
		}
		if storeLineCount(afterFirst) != 2 {
			t.Fatalf("line count after idempotent retry = %d, want 2", storeLineCount(afterFirst))
		}

		// Same EventID with different replacement content conflicts, not ErrNotFound.
		conflictingNext := serviceInput("evt_sup_new_0002", "bugfix", "Different replacement task", nil)
		rec, err := svc.Supersede(ctx, oldRec.ID, conflictingNext)
		requireErrIs(t, err, ErrIDConflict)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("conflicting Supersede returned non-zero record: %+v", rec)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), afterFirst) {
			t.Fatal("conflicting Supersede mutated events file")
		}
	})

	t.Run("EventID collision with recorded event conflicts and leaves old active", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		recExisting, err := svc.Capture(ctx, serviceInput("evt_sup_collide_0001", "bugfix", "Existing recorded event", nil))
		requireNoError(t, err)
		recOld, err := svc.Capture(ctx, serviceInput("evt_sup_colold_0002", "bugfix", "Old record for collision", nil))
		requireNoError(t, err)
		before := storeReadFile(t, eventsPath)

		rec, err := svc.Supersede(ctx, recOld.ID, serviceInput("evt_sup_collide_0001", "bugfix", "Replacement trying collision", nil))
		requireErrIs(t, err, ErrIDConflict)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("EventID collision returned non-zero record: %+v", rec)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("EventID collision mutated events file")
		}
		records, err := svc.Get(ctx, "project-alpha", []string{recOld.ID, recExisting.ID})
		requireNoError(t, err)
		if len(records) != 2 {
			t.Fatalf("records after conflict = %+v", records)
		}
	})

	t.Run("missing, retired and expired old targets return ErrNotFound without append", func(t *testing.T) {
		cfg := serviceConfig(t, ModeEnabled, "project-alpha")
		hash := HashProjectID(cfg.ProjectID)
		_, eventsPath, _ := storePaths(cfg.Dir, hash)
		clock := &serviceClock{now: fixedNow}
		ids := &serviceIDGen{}
		svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, nil, NewFileStore(cfg.Dir)))

		missingID := "exp_" + strings.Repeat("d", 32)
		rec, err := svc.Supersede(ctx, missingID, serviceInput("evt_sup_miss_0001", "bugfix", "Missing old target", nil))
		requireErrIs(t, err, ErrNotFound)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("missing target returned non-zero record: %+v", rec)
		}
		if _, statErr := os.Stat(eventsPath); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("missing target created events file (err=%v)", statErr)
		}

		retiredRec, err := svc.Capture(ctx, serviceInput("evt_sup_ret_0001", "bugfix", "Retired old target", nil))
		requireNoError(t, err)
		requireNoError(t, svc.Retire(ctx, retiredRec.ID, RetireUserRequest, ActorHuman))
		before := storeReadFile(t, eventsPath)
		rec, err = svc.Supersede(ctx, retiredRec.ID, serviceInput("evt_sup_ret_0002", "bugfix", "Replacement for retired", nil))
		requireErrIs(t, err, ErrNotFound)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("retired target returned non-zero record: %+v", rec)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("supersede of retired target mutated log")
		}

		// Expired active old target via mutable clock and retained history.
		recExpiringOld, err := svc.Capture(ctx, serviceInput("evt_sup_exp_0001", "bugfix", "Expiring old target", nil))
		requireNoError(t, err)
		before = storeReadFile(t, eventsPath)
		clock.advance(31 * 24 * time.Hour)
		rec, err = svc.Supersede(ctx, recExpiringOld.ID, serviceInput("evt_sup_exp_0002", "bugfix", "Replacement for expired old", nil))
		requireErrIs(t, err, ErrNotFound)
		if !reflect.DeepEqual(rec, Record{}) {
			t.Fatalf("expired target returned non-zero record: %+v", rec)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("supersede of expired target mutated log")
		}
		if hash != retiredRec.ProjectIDHash {
			t.Fatal("test setup: hash mismatch")
		}
	})
}

func TestService_ContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cfg := serviceConfig(t, ModeEnabled, "project-alpha")
	clock := &serviceClock{now: fixedNow}
	ids := &serviceIDGen{}
	fake := &serviceFakeStore{}
	ks := &serviceKillSwitch{active: true}
	svc := newServiceForTest(t, cfg, serviceDeps(clock, ids, allowAllScanner{}, ks, fake))
	validID := "exp_" + strings.Repeat("a", 32)

	rec, err := svc.Capture(ctx, validInput())
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(rec, Record{}) {
		t.Fatalf("canceled Capture = (%+v, %v), want zero, context.Canceled", rec, err)
	}
	hits, err := svc.Recall(ctx, Query{ProjectID: "project-alpha", TaskClass: "bugfix"})
	if !errors.Is(err, context.Canceled) || hits != nil {
		t.Fatalf("canceled Recall = (%+v, %v), want nil, context.Canceled", hits, err)
	}
	records, err := svc.Get(ctx, "project-alpha", []string{validID})
	if !errors.Is(err, context.Canceled) || records != nil {
		t.Fatalf("canceled Get = (%+v, %v), want nil, context.Canceled", records, err)
	}
	if err := svc.Retire(ctx, validID, RetireUserRequest, ActorHuman); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Retire error = %v, want context.Canceled", err)
	}
	rec, err = svc.Supersede(ctx, validID, serviceInput("evt_cancel_sup_0001", "bugfix", "Canceled supersede", nil))
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(rec, Record{}) {
		t.Fatalf("canceled Supersede = (%+v, %v), want zero, context.Canceled", rec, err)
	}
	if fake.loadCalls != 0 || fake.appendCalls != 0 || ks.calls != 0 || clock.calls != 0 || ids.calls != 0 {
		t.Fatalf("canceled calls touched deps: load=%d append=%d kill=%d clock=%d ids=%d",
			fake.loadCalls, fake.appendCalls, ks.calls, clock.calls, ids.calls)
	}
}
