package experience

import (
	"bytes"
	"context"
	"errors"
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
// Store test helpers
// ---------------------------------------------------------------------------

func storeHash() string {
	return HashProjectID("project-alpha")
}

func storePaths(root, projectHash string) (projectDir, eventsPath, lockPath string) {
	projectDir = filepath.Join(root, "projects", projectHash)
	return projectDir, filepath.Join(projectDir, "events.jsonl"), filepath.Join(projectDir, ".lock")
}

func storeRecord(t *testing.T, eventID, taskSummary string) Record {
	t.Helper()
	in := withInput(func(in *CaptureInput) {
		in.EventID = eventID
		in.TaskSummary = taskSummary
	})
	_, rec, err := ValidateCaptureInput(testConfig(), fixedNow, &fixedIDGen{}, allowAllScanner{}, in)
	requireNoError(t, err)
	return rec
}

func storeEvent(t *testing.T, rec Record, eventID string) Event {
	t.Helper()
	event := buildRecordedEvent(t, rec, eventID)
	event.Seq = 0 // Append must assign the contiguous sequence number.
	return event
}

func storeReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	requireNoError(t, err)
	return data
}

func storeLineCount(data []byte) int {
	return bytes.Count(data, []byte{'\n'})
}

func storeAssertNoLock(t *testing.T, lockPath string) {
	t.Helper()
	if _, err := os.Stat(lockPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock file still present at %s (err=%v)", lockPath, err)
	}
}

func storeWriteLog(t *testing.T, eventsPath string, lines ...[]byte) {
	t.Helper()
	var buf bytes.Buffer
	for _, line := range lines {
		buf.Write(line)
		if len(line) == 0 || line[len(line)-1] != '\n' {
			buf.WriteByte('\n')
		}
	}
	requireNoError(t, os.MkdirAll(filepath.Dir(eventsPath), 0700))
	requireNoError(t, os.WriteFile(eventsPath, buf.Bytes(), 0600))
}

func storeEventLine(t *testing.T, event Event) []byte {
	t.Helper()
	line, err := EncodeCompactJSON(event)
	requireNoError(t, err)
	return append(line, '\n')
}

// faultFile wraps a real storeFile so tests can force write/Sync/Truncate
// failures while still exercising real filesystem bytes where needed.
type faultFile struct {
	storeFile
	writeFn    func([]byte) (int, error)
	syncFn     func() error
	truncateFn func(int64) error
	closeFn    func() error
}

func (f *faultFile) Write(p []byte) (int, error) {
	if f.writeFn != nil {
		return f.writeFn(p)
	}
	return f.storeFile.Write(p)
}

func (f *faultFile) Sync() error {
	if f.syncFn != nil {
		return f.syncFn()
	}
	return f.storeFile.Sync()
}

func (f *faultFile) Truncate(size int64) error {
	if f.truncateFn != nil {
		return f.truncateFn(size)
	}
	return f.storeFile.Truncate(size)
}

func (f *faultFile) Close() error {
	if f.closeFn != nil {
		return f.closeFn()
	}
	return f.storeFile.Close()
}

func storeWithEventsFaults(store *FileStore, eventsPath string, configure func(*faultFile)) {
	ops := store.ops
	baseOpen := ops.openFile
	ops.openFile = func(name string, flag int, perm fs.FileMode) (storeFile, error) {
		f, err := baseOpen(name, flag, perm)
		if err != nil {
			return nil, err
		}
		if name != eventsPath || flag&(os.O_WRONLY|os.O_RDWR) == 0 {
			return f, nil
		}
		ff := &faultFile{storeFile: f}
		configure(ff)
		return ff, nil
	}
	store.ops = ops
}

// ---------------------------------------------------------------------------
// Required L1-02 tests
// ---------------------------------------------------------------------------

func TestFileStore_AppendReplayIdempotency(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileStore(root)
	hash := storeHash()
	projectDir, eventsPath, lockPath := storePaths(root, hash)

	t.Run("load of missing project is empty and creates no paths", func(t *testing.T) {
		events, err := store.Load(ctx, hash)
		requireNoError(t, err)
		if len(events) != 0 {
			t.Fatalf("Load on missing project returned %d events, want 0", len(events))
		}
		if events != nil {
			t.Fatalf("Load on missing project returned non-nil empty events")
		}
		if _, err := os.Stat(projectDir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("project dir was created by Load (err=%v)", err)
		}
		if _, err := os.Stat(filepath.Join(root, "projects")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("projects root was created by Load (err=%v)", err)
		}
	})

	rec := storeRecord(t, "evt_store_0001", "Fix build failure in parser")
	event := storeEvent(t, rec, "evt_store_0001")

	res, err := store.Append(ctx, hash, event)
	requireNoError(t, err)
	if res.Idempotent {
		t.Fatal("first Append must not be idempotent")
	}
	if res.Event.Seq != 1 {
		t.Fatalf("assigned seq = %d, want 1", res.Event.Seq)
	}
	if res.Event.EventID != "evt_store_0001" || res.Event.Type != EventRecorded {
		t.Fatalf("unexpected stored event identity: %+v", res.Event)
	}
	if res.Record == nil || !reflect.DeepEqual(*res.Record, rec) {
		t.Fatalf("AppendResult.Record mismatch")
	}
	storeAssertNoLock(t, lockPath)

	raw := storeReadFile(t, eventsPath)
	if storeLineCount(raw) != 1 || raw[len(raw)-1] != '\n' {
		t.Fatalf("events file must contain exactly one newline-terminated line, got %d lines", storeLineCount(raw))
	}
	wantLine := storeEventLine(t, res.Event)
	if !bytes.Equal(raw, wantLine) {
		t.Fatalf("events file bytes mismatch:\n got=%s\nwant=%s", raw, wantLine)
	}

	// Same event_id with same type + project hash + dedupe is idempotent even
	// when the retry carries a different timestamp (and even a different Seq).
	retry := event
	retry.Seq = 99
	retry.OccurredAt = fixedNow.Add(2 * time.Hour)
	resRetry, err := store.Append(ctx, hash, retry)
	requireNoError(t, err)
	if !resRetry.Idempotent {
		t.Fatal("retry with same event identity must be idempotent")
	}
	if !reflect.DeepEqual(resRetry.Event, res.Event) {
		t.Fatalf("idempotent retry must return original event:\n got=%+v\nwant=%+v", resRetry.Event, res.Event)
	}
	if resRetry.Record == nil || resRetry.Record.ID != rec.ID {
		t.Fatal("idempotent retry returned wrong record")
	}
	if got := storeReadFile(t, eventsPath); !bytes.Equal(got, raw) {
		t.Fatal("idempotent retry rewrote the events file")
	}
	if storeLineCount(storeReadFile(t, eventsPath)) != 1 {
		t.Fatal("idempotent retry appended a second line")
	}
	storeAssertNoLock(t, lockPath)

	events, err := store.Load(ctx, hash)
	requireNoError(t, err)
	if len(events) != 1 || !reflect.DeepEqual(events[0], res.Event) {
		t.Fatalf("Load replay mismatch after idempotent retry: %+v", events)
	}

	// A new event gets the next contiguous seq regardless of caller-supplied Seq.
	rec2 := storeRecord(t, "evt_store_0002", "Fix build failure in parser again")
	event2 := storeEvent(t, rec2, "evt_store_0002")
	event2.Seq = 77
	res2, err := store.Append(ctx, hash, event2)
	requireNoError(t, err)
	if res2.Idempotent || res2.Event.Seq != 2 {
		t.Fatalf("second append seq=%d idempotent=%v, want seq 2 non-idempotent", res2.Event.Seq, res2.Idempotent)
	}
	events, err = store.Load(ctx, hash)
	requireNoError(t, err)
	if len(events) != 2 || events[0].Seq != 1 || events[1].Seq != 2 || !reflect.DeepEqual(events[1], res2.Event) {
		t.Fatalf("unexpected replayed events after second append: %+v", events)
	}
	storeAssertNoLock(t, lockPath)
}

func TestFileStore_RejectsIDConflict(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileStore(root)
	hash := storeHash()
	_, eventsPath, lockPath := storePaths(root, hash)

	rec := storeRecord(t, "evt_conflict_0001", "Fix build failure in parser")
	res, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_conflict_0001"))
	requireNoError(t, err)
	before := storeReadFile(t, eventsPath)

	t.Run("same event_id different dedupe", func(t *testing.T) {
		recOther := storeRecord(t, "evt_conflict_0001", "Totally different summary for the same event id")
		if recOther.ContentSHA256 == rec.ContentSHA256 {
			t.Fatal("test setup: content hashes must differ")
		}
		conflict := storeEvent(t, recOther, "evt_conflict_0001")
		if conflict.DedupeSHA256 == res.Event.DedupeSHA256 {
			t.Fatal("test setup: dedupe hashes must differ")
		}
		got, err := store.Append(ctx, hash, conflict)
		requireErrIs(t, err, ErrIDConflict)
		if !reflect.DeepEqual(got, AppendResult{}) {
			t.Fatalf("conflict returned non-zero result: %+v", got)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("ID conflict mutated the events file")
		}
		storeAssertNoLock(t, lockPath)
	})

	t.Run("same event_id different type", func(t *testing.T) {
		retired := buildRetiredEvent(t, rec, 0, "evt_conflict_0001")
		got, err := store.Append(ctx, hash, retired)
		requireErrIs(t, err, ErrIDConflict)
		if !reflect.DeepEqual(got, AppendResult{}) {
			t.Fatalf("conflict returned non-zero result: %+v", got)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("type conflict mutated the events file")
		}
	})

	t.Run("same event_id different project hash identity", func(t *testing.T) {
		conflict := storeEvent(t, rec, "evt_conflict_0001")
		conflict.ProjectIDHash = HashProjectID("other-project")
		got, err := store.Append(ctx, hash, conflict)
		requireErrIs(t, err, ErrIDConflict)
		if !reflect.DeepEqual(got, AppendResult{}) {
			t.Fatalf("conflict returned non-zero result: %+v", got)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("project identity conflict mutated the events file")
		}
	})

	events, err := store.Load(ctx, hash)
	requireNoError(t, err)
	if len(events) != 1 || !reflect.DeepEqual(events[0], res.Event) {
		t.Fatalf("log changed after conflicts: %+v", events)
	}
	storeAssertNoLock(t, lockPath)
}

func TestFileStore_RejectsLockConflict(t *testing.T) {
	ctx := context.Background()
	hash := storeHash()

	t.Run("existing log with manual lock", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		_, eventsPath, lockPath := storePaths(root, hash)

		rec := storeRecord(t, "evt_lock_0001", "Initial task summary")
		res, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_lock_0001"))
		requireNoError(t, err)
		before := storeReadFile(t, eventsPath)
		lockContent := []byte("manual lock content\n")
		requireNoError(t, os.WriteFile(lockPath, lockContent, 0600))

		events, err := store.Load(ctx, hash)
		requireErrIs(t, err, ErrStoreBusy)
		if events != nil {
			t.Fatalf("busy Load returned non-nil events: %+v", events)
		}

		rec2 := storeRecord(t, "evt_lock_0002", "Second task summary")
		got, err := store.Append(ctx, hash, storeEvent(t, rec2, "evt_lock_0002"))
		requireErrIs(t, err, ErrStoreBusy)
		if !reflect.DeepEqual(got, AppendResult{}) {
			t.Fatalf("busy Append returned non-zero result: %+v", got)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("busy Append mutated the events file")
		}
		if gotLock := storeReadFile(t, lockPath); !bytes.Equal(gotLock, lockContent) {
			t.Fatalf("busy operations modified the existing lock: %q", gotLock)
		}
		if _, err := os.Stat(lockPath); err != nil {
			t.Fatalf("busy operation removed existing lock: %v", err)
		}

		// Removing the manual lock restores normal operation and replay.
		requireNoError(t, os.Remove(lockPath))
		events, err = store.Load(ctx, hash)
		requireNoError(t, err)
		if len(events) != 1 || !reflect.DeepEqual(events[0], res.Event) {
			t.Fatalf("log invalid after lock release: %+v", events)
		}
	})

	t.Run("lock in empty project dir does not create events file", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		projectDir, eventsPath, lockPath := storePaths(root, hash)
		requireNoError(t, os.MkdirAll(projectDir, 0700))
		lockContent := []byte("manual empty-project lock\n")
		requireNoError(t, os.WriteFile(lockPath, lockContent, 0600))

		events, err := store.Load(ctx, hash)
		requireErrIs(t, err, ErrStoreBusy)
		if events != nil {
			t.Fatalf("busy Load returned non-nil events: %+v", events)
		}
		rec := storeRecord(t, "evt_lock_0003", "Third task summary")
		got, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_lock_0003"))
		requireErrIs(t, err, ErrStoreBusy)
		if !reflect.DeepEqual(got, AppendResult{}) {
			t.Fatalf("busy Append returned non-zero result: %+v", got)
		}
		if _, err := os.Stat(eventsPath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("busy Append created events file (err=%v)", err)
		}
		if gotLock := storeReadFile(t, lockPath); !bytes.Equal(gotLock, lockContent) {
			t.Fatal("busy Append modified existing lock")
		}

		requireNoError(t, os.Remove(lockPath))
		events, err = store.Load(ctx, hash)
		requireNoError(t, err)
		if len(events) != 0 {
			t.Fatalf("empty locked project replayed %d events", len(events))
		}
		res, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_lock_0003"))
		requireNoError(t, err)
		if res.Event.Seq != 1 {
			t.Fatalf("first append seq = %d, want 1", res.Event.Seq)
		}
	})
}

func TestFileStore_RemainsValidAfterBusy(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileStore(root)
	hash := storeHash()
	_, eventsPath, lockPath := storePaths(root, hash)

	recA := storeRecord(t, "evt_busy_0001", "First task summary")
	resA, err := store.Append(ctx, hash, storeEvent(t, recA, "evt_busy_0001"))
	requireNoError(t, err)
	before := storeReadFile(t, eventsPath)

	requireNoError(t, os.WriteFile(lockPath, []byte("busy lock\n"), 0600))
	for i := 0; i < 2; i++ {
		events, err := store.Load(ctx, hash)
		requireErrIs(t, err, ErrStoreBusy)
		if events != nil {
			t.Fatalf("busy Load returned events: %+v", events)
		}
		rec := storeRecord(t, "evt_busy_0002", "Second task summary")
		got, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_busy_0002"))
		requireErrIs(t, err, ErrStoreBusy)
		if !reflect.DeepEqual(got, AppendResult{}) {
			t.Fatalf("busy Append returned non-zero result: %+v", got)
		}
	}
	if !bytes.Equal(storeReadFile(t, eventsPath), before) {
		t.Fatal("busy attempts changed committed bytes")
	}

	requireNoError(t, os.Remove(lockPath))
	recB := storeRecord(t, "evt_busy_0002", "Second task summary")
	resB, err := store.Append(ctx, hash, storeEvent(t, recB, "evt_busy_0002"))
	requireNoError(t, err)
	if resB.Event.Seq != 2 {
		t.Fatalf("append after busy got seq %d, want 2", resB.Event.Seq)
	}

	events, err := store.Load(ctx, hash)
	requireNoError(t, err)
	if len(events) != 2 || events[0].Seq != 1 || events[1].Seq != 2 {
		t.Fatalf("unexpected replay after busy: %+v", events)
	}
	if !reflect.DeepEqual(events[0], resA.Event) || !reflect.DeepEqual(events[1], resB.Event) {
		t.Fatal("replayed events differ from appended events")
	}
	if !bytes.HasPrefix(storeReadFile(t, eventsPath), before) {
		t.Fatal("append after busy rewrote earlier history")
	}
	storeAssertNoLock(t, lockPath)
}

func TestFileStore_FailsClosedOnCorruptOrOutOfOrderLog(t *testing.T) {
	ctx := context.Background()
	hash := storeHash()
	fixtures := []string{
		"corrupt_unknown_field.jsonl",
		"corrupt_duplicate_key.jsonl",
		"corrupt_seq.jsonl",
		"future_schema.jsonl",
	}
	for _, fixture := range fixtures {
		t.Run(fixture, func(t *testing.T) {
			root := t.TempDir()
			store := NewFileStore(root)
			projectDir, eventsPath, lockPath := storePaths(root, hash)
			data, err := os.ReadFile(filepath.Join("testdata", fixture))
			requireNoError(t, err)
			if len(data) == 0 || data[len(data)-1] != '\n' {
				t.Fatalf("fixture %s must be non-empty and newline-terminated", fixture)
			}
			requireNoError(t, os.MkdirAll(projectDir, 0700))
			requireNoError(t, os.WriteFile(eventsPath, data, 0600))

			events, err := store.Load(ctx, hash)
			requireErrIs(t, err, ErrCorruptStore)
			if events != nil {
				t.Fatalf("corrupt fixture %s returned non-nil events", fixture)
			}
			storeAssertNoLock(t, lockPath)

			rec := storeRecord(t, "evt_after_corrupt_0001", "Should not be appended")
			res, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_after_corrupt_0001"))
			requireErrIs(t, err, ErrCorruptStore)
			if !reflect.DeepEqual(res, AppendResult{}) {
				t.Fatalf("append on corrupt log returned non-zero result: %+v", res)
			}
			if !bytes.Equal(storeReadFile(t, eventsPath), data) {
				t.Fatal("append on corrupt log mutated the file")
			}
			storeAssertNoLock(t, lockPath)
		})
	}

	recA := storeRecord(t, "evt_replay_0001", "Replay task A")
	eventA := buildRecordedEvent(t, recA, "evt_replay_0001")
	validLineA := storeEventLine(t, eventA)

	corruptCases := []struct {
		name  string
		setup func(t *testing.T, eventsPath string)
	}{
		{
			name: "missing trailing newline",
			setup: func(t *testing.T, eventsPath string) {
				line := bytes.TrimSuffix(validLineA, []byte{'\n'})
				storeWriteRaw(t, eventsPath, line)
			},
		},
		{
			name: "duplicate event id",
			setup: func(t *testing.T, eventsPath string) {
				second := eventA
				second.Seq = 2
				storeWriteRaw(t, eventsPath, append(append([]byte{}, validLineA...), storeEventLine(t, second)...))
			},
		},
		{
			name: "out of order seq",
			setup: func(t *testing.T, eventsPath string) {
				recB := storeRecord(t, "evt_replay_0002", "Replay task B")
				eventB := buildRecordedEvent(t, recB, "evt_replay_0002")
				eventB.Seq = 3
				storeWriteRaw(t, eventsPath, append(append([]byte{}, validLineA...), storeEventLine(t, eventB)...))
			},
		},
		{
			name: "payload hash tampered",
			setup: func(t *testing.T, eventsPath string) {
				tampered := eventA
				tampered.PayloadSHA256 = strings.Repeat("0", 64)
				storeWriteRaw(t, eventsPath, storeEventLine(t, tampered))
			},
		},
		{
			name: "retired target missing",
			setup: func(t *testing.T, eventsPath string) {
				retired := buildRetiredEvent(t, recA, 1, "evt_retire_missing")
				storeWriteRaw(t, eventsPath, storeEventLine(t, retired))
			},
		},
		{
			name: "retired target already inactive",
			setup: func(t *testing.T, eventsPath string) {
				firstRetire := buildRetiredEvent(t, recA, 2, "evt_retire_first")
				secondRetire := buildRetiredEvent(t, recA, 3, "evt_retire_second")
				data := append(append(append([]byte{}, validLineA...), storeEventLine(t, firstRetire)...), storeEventLine(t, secondRetire)...)
				storeWriteRaw(t, eventsPath, data)
			},
		},
		{
			name: "retired record hash mismatch",
			setup: func(t *testing.T, eventsPath string) {
				payload := EventPayload{
					RecordID:     recA.ID,
					RecordSHA256: strings.Repeat("f", 64),
					ReasonCode:   RetireIncorrect,
					Actor:        ActorHuman,
				}
				payloadHash, err := ComputePayloadHash(payload)
				requireNoError(t, err)
				dedupe, err := ComputeDedupeHash(EventRetired, recA.ProjectIDHash, payload)
				requireNoError(t, err)
				retired := Event{
					SchemaVersion: 1,
					Seq:           2,
					EventID:       "evt_retire_badhash",
					Type:          EventRetired,
					ProjectIDHash: recA.ProjectIDHash,
					OccurredAt:    fixedNow,
					Payload:       payload,
					DedupeSHA256:  dedupe,
					PayloadSHA256: payloadHash,
				}
				storeWriteRaw(t, eventsPath, append(append([]byte{}, validLineA...), storeEventLine(t, retired)...))
			},
		},
		{
			name: "event project hash mismatch",
			setup: func(t *testing.T, eventsPath string) {
				storeWriteRaw(t, eventsPath, validLineA)
			},
		},
	}

	for _, tc := range corruptCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			store := NewFileStore(root)
			loadHash := hash
			if tc.name == "event project hash mismatch" {
				loadHash = HashProjectID("project-beta")
			}
			_, eventsPath, _ := storePaths(root, loadHash)
			if tc.name == "event project hash mismatch" {
				requireNoError(t, os.MkdirAll(filepath.Dir(eventsPath), 0700))
			}
			tc.setup(t, eventsPath)
			events, err := store.Load(ctx, loadHash)
			requireErrIs(t, err, ErrCorruptStore)
			if events != nil {
				t.Fatalf("corrupt replay returned non-nil events: %+v", events)
			}
		})
	}
}

func storeWriteRaw(t *testing.T, eventsPath string, data []byte) {
	t.Helper()
	requireNoError(t, os.MkdirAll(filepath.Dir(eventsPath), 0700))
	requireNoError(t, os.WriteFile(eventsPath, data, 0600))
}

func TestFileStore_PreservesAppendOnlyHistory(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileStore(root)
	hash := storeHash()
	_, eventsPath, lockPath := storePaths(root, hash)

	recOld := storeRecord(t, "evt_history_0001", "Original task summary")
	recorded := buildRecordedEvent(t, recOld, "evt_history_0001")
	recorded.Seq = 0
	resRecorded, err := store.Append(ctx, hash, recorded)
	requireNoError(t, err)
	if resRecorded.Event.Seq != 1 || resRecorded.Record == nil || resRecorded.Record.ID != recOld.ID {
		t.Fatalf("unexpected recorded append result: %+v", resRecorded)
	}
	bytes1 := storeReadFile(t, eventsPath)

	recNew := storeRecord(t, "evt_history_0002", "Replacement task summary")
	superseded := buildSupersededEvent(t, recOld, recNew, 0, "evt_history_0002")
	resSuperseded, err := store.Append(ctx, hash, superseded)
	requireNoError(t, err)
	if resSuperseded.Event.Seq != 2 || resSuperseded.Record == nil || resSuperseded.Record.ID != recNew.ID {
		t.Fatalf("unexpected superseded append result: %+v", resSuperseded)
	}
	bytes2 := storeReadFile(t, eventsPath)
	if !bytes.HasPrefix(bytes2, bytes1) || len(bytes2) <= len(bytes1) {
		t.Fatal("superseded append rewrote or removed prior bytes")
	}

	retired := buildRetiredEvent(t, recNew, 0, "evt_history_0003")
	resRetired, err := store.Append(ctx, hash, retired)
	requireNoError(t, err)
	if resRetired.Event.Seq != 3 || resRetired.Record != nil {
		t.Fatalf("unexpected retired append result: %+v", resRetired)
	}
	bytes3 := storeReadFile(t, eventsPath)
	if !bytes.HasPrefix(bytes3, bytes2) || len(bytes3) <= len(bytes2) {
		t.Fatal("retired append rewrote or removed prior bytes")
	}
	if storeLineCount(bytes3) != 3 {
		t.Fatalf("history line count = %d, want 3", storeLineCount(bytes3))
	}
	if !bytes.Equal(bytes3[:len(bytes1)], bytes1) || !bytes.Equal(bytes3[:len(bytes2)], bytes2) {
		t.Fatal("prior committed rows changed after later appends")
	}

	events, err := store.Load(ctx, hash)
	requireNoError(t, err)
	if len(events) != 3 {
		t.Fatalf("replayed %d events, want 3", len(events))
	}
	if events[0].Type != EventRecorded || events[1].Type != EventSuperseded || events[2].Type != EventRetired {
		t.Fatalf("unexpected event type history: %v, %v, %v", events[0].Type, events[1].Type, events[2].Type)
	}
	if events[0].Seq != 1 || events[1].Seq != 2 || events[2].Seq != 3 {
		t.Fatalf("unexpected seq history: %d, %d, %d", events[0].Seq, events[1].Seq, events[2].Seq)
	}
	if events[0].Payload.Record == nil || events[0].Payload.Record.ID != recOld.ID {
		t.Fatal("recorded history payload lost")
	}
	if events[1].Payload.Replacement == nil || events[1].Payload.Replacement.ID != recNew.ID ||
		events[1].Payload.OldRecordID != recOld.ID {
		t.Fatal("superseded history payload lost")
	}
	if events[2].Payload.RecordID != recNew.ID {
		t.Fatal("retired history payload lost")
	}
	storeAssertNoLock(t, lockPath)
}

func TestFileStore_AppendErrorLeavesCorruptLogFailClosed(t *testing.T) {
	ctx := context.Background()
	hash := storeHash()

	t.Run("write error with rollback failure leaves corrupt log fail-closed", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		projectDir, eventsPath, lockPath := storePaths(root, hash)
		requireNoError(t, os.MkdirAll(projectDir, 0700))

		recBase := storeRecord(t, "evt_fault_base_0001", "Baseline task summary")
		_, err := store.Append(ctx, hash, storeEvent(t, recBase, "evt_fault_base_0001"))
		requireNoError(t, err)
		before := storeReadFile(t, eventsPath)

		faultStore := NewFileStore(root)
		storeWithEventsFaults(faultStore, eventsPath, func(ff *faultFile) {
			ff.writeFn = func(p []byte) (int, error) {
				n, _ := ff.storeFile.Write(p[:10]) // write a partial corrupt residue
				return n, errors.New("injected write failure")
			}
			ff.truncateFn = func(int64) error {
				return errors.New("injected truncate failure")
			}
		})

		recB := storeRecord(t, "evt_fault_base_0002", "Should not commit")
		res, err := faultStore.Append(ctx, hash, storeEvent(t, recB, "evt_fault_base_0002"))
		requireErrIs(t, err, ErrIO)
		if !reflect.DeepEqual(res, AppendResult{}) {
			t.Fatalf("failed Append returned non-zero result: %+v", res)
		}
		storeAssertNoLock(t, lockPath)

		after := storeReadFile(t, eventsPath)
		if bytes.Equal(after, before) {
			t.Fatal("test setup: expected partial corrupt residue on disk")
		}
		if len(after) <= len(before) || bytes.HasSuffix(after, []byte{'\n'}) {
			t.Fatalf("expected unterminated partial residue after failed rollback; len=%d", len(after))
		}

		cleanStore := NewFileStore(root)
		events, err := cleanStore.Load(ctx, hash)
		requireErrIs(t, err, ErrCorruptStore)
		if events != nil {
			t.Fatalf("corrupt residue replayed as %+v, want nil", events)
		}
		storeAssertNoLock(t, lockPath)
	})

	t.Run("write error with successful rollback restores original bytes", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		projectDir, eventsPath, lockPath := storePaths(root, hash)
		requireNoError(t, os.MkdirAll(projectDir, 0700))
		recBase := storeRecord(t, "evt_fault_rollback_0001", "Baseline rollback summary")
		baseline, err := store.Append(ctx, hash, storeEvent(t, recBase, "evt_fault_rollback_0001"))
		requireNoError(t, err)
		before := storeReadFile(t, eventsPath)

		faultStore := NewFileStore(root)
		storeWithEventsFaults(faultStore, eventsPath, func(ff *faultFile) {
			ff.writeFn = func(p []byte) (int, error) {
				n, _ := ff.storeFile.Write(p[:10])
				return n, errors.New("injected write failure")
			}
		})
		recNext := storeRecord(t, "evt_fault_rollback_0002", "Must roll back")
		res, err := faultStore.Append(ctx, hash, storeEvent(t, recNext, "evt_fault_rollback_0002"))
		requireErrIs(t, err, ErrIO)
		if !reflect.DeepEqual(res, AppendResult{}) {
			t.Fatalf("failed Append returned non-zero result: %+v", res)
		}
		storeAssertNoLock(t, lockPath)
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("successful truncate rollback did not restore original bytes")
		}
		events, err := store.Load(ctx, hash)
		requireNoError(t, err)
		if len(events) != 1 || !reflect.DeepEqual(events[0], baseline.Event) {
			t.Fatalf("unexpected events after rollback: %+v", events)
		}
	})

	t.Run("sync error with successful rollback restores original bytes", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		projectDir, eventsPath, lockPath := storePaths(root, hash)
		requireNoError(t, os.MkdirAll(projectDir, 0700))
		recBase := storeRecord(t, "evt_sync_0001", "Baseline sync summary")
		baseline, err := store.Append(ctx, hash, storeEvent(t, recBase, "evt_sync_0001"))
		requireNoError(t, err)
		before := storeReadFile(t, eventsPath)

		faultStore := NewFileStore(root)
		storeWithEventsFaults(faultStore, eventsPath, func(ff *faultFile) {
			ff.syncFn = func() error {
				return errors.New("injected sync failure")
			}
		})
		recNext := storeRecord(t, "evt_sync_0002", "Must roll back after sync failure")
		res, err := faultStore.Append(ctx, hash, storeEvent(t, recNext, "evt_sync_0002"))
		requireErrIs(t, err, ErrIO)
		if !reflect.DeepEqual(res, AppendResult{}) {
			t.Fatalf("failed Append returned non-zero result: %+v", res)
		}
		storeAssertNoLock(t, lockPath)
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("sync failure rollback did not restore original bytes")
		}
		events, err := store.Load(ctx, hash)
		requireNoError(t, err)
		if len(events) != 1 || !reflect.DeepEqual(events[0], baseline.Event) {
			t.Fatalf("unexpected events after sync rollback: %+v", events)
		}
	})

	t.Run("first append write error rollback removes new file", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		projectDir, eventsPath, lockPath := storePaths(root, hash)
		requireNoError(t, os.MkdirAll(projectDir, 0700))

		faultStore := NewFileStore(root)
		storeWithEventsFaults(faultStore, eventsPath, func(ff *faultFile) {
			ff.writeFn = func(p []byte) (int, error) {
				n, _ := ff.storeFile.Write(p[:10])
				return n, errors.New("injected write failure")
			}
		})
		rec := storeRecord(t, "evt_first_fail_0001", "First append should fail cleanly")
		res, err := faultStore.Append(ctx, hash, storeEvent(t, rec, "evt_first_fail_0001"))
		requireErrIs(t, err, ErrIO)
		if !reflect.DeepEqual(res, AppendResult{}) {
			t.Fatalf("failed Append returned non-zero result: %+v", res)
		}
		storeAssertNoLock(t, lockPath)
		if _, err := os.Stat(eventsPath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("failed first append left events file behind (err=%v)", err)
		}
		events, err := store.Load(ctx, hash)
		requireNoError(t, err)
		if len(events) != 0 {
			t.Fatalf("failed first append replayed %d events", len(events))
		}
	})
}

// ---------------------------------------------------------------------------
// Additional L1-02 coverage
// ---------------------------------------------------------------------------

func TestFileStore_RejectsInvalidProjectHash(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileStore(root)
	rec := storeRecord(t, "evt_invalid_hash_0001", "Should never be written")

	invalidHashes := []string{
		"",
		"abc",
		strings.Repeat("a", 63),
		strings.Repeat("a", 65),
		strings.Repeat("A", 64),
		strings.Repeat("g", 64),
		"../" + strings.Repeat("a", 61),
		strings.Repeat("a", 62) + "/z",
	}
	for _, hash := range invalidHashes {
		events, err := store.Load(ctx, hash)
		requireErrIs(t, err, ErrScopeRejected)
		if events != nil {
			t.Fatalf("invalid hash %q returned events", hash)
		}
		res, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_invalid_hash_0001"))
		requireErrIs(t, err, ErrScopeRejected)
		if !reflect.DeepEqual(res, AppendResult{}) {
			t.Fatalf("invalid hash %q returned non-zero result: %+v", hash, res)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "projects")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("invalid project hashes created directories (err=%v)", err)
	}

	emptyRoot := NewFileStore("")
	if _, err := emptyRoot.Load(ctx, storeHash()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("empty root Load error = %v, want ErrInvalidConfig", err)
	}
	if _, err := emptyRoot.Append(ctx, storeHash(), storeEvent(t, rec, "evt_invalid_hash_0001")); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("empty root Append error = %v, want ErrInvalidConfig", err)
	}
}

func TestFileStore_RespectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	root := t.TempDir()
	store := NewFileStore(root)
	hash := storeHash()
	projectDir, eventsPath, lockPath := storePaths(root, hash)

	events, err := store.Load(ctx, hash)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Load error = %v, want context.Canceled", err)
	}
	if events != nil {
		t.Fatalf("canceled Load returned events: %+v", events)
	}
	rec := storeRecord(t, "evt_canceled_0001", "Canceled append")
	res, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_canceled_0001"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Append error = %v, want context.Canceled", err)
	}
	if !reflect.DeepEqual(res, AppendResult{}) {
		t.Fatalf("canceled Append returned non-zero result: %+v", res)
	}
	if _, err := os.Stat(projectDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("canceled operations created project dir (err=%v)", err)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("canceled operations created lock (err=%v)", err)
	}

	// Existing committed log is untouched by canceled operations.
	_, err = store.Append(context.Background(), hash, storeEvent(t, rec, "evt_canceled_0001"))
	requireNoError(t, err)
	before := storeReadFile(t, eventsPath)
	rec2 := storeRecord(t, "evt_canceled_0002", "Canceled second append")
	if _, err := store.Append(ctx, hash, storeEvent(t, rec2, "evt_canceled_0002")); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Append on existing store error = %v, want context.Canceled", err)
	}
	if !bytes.Equal(storeReadFile(t, eventsPath), before) {
		t.Fatal("canceled Append mutated existing log")
	}
	storeAssertNoLock(t, lockPath)
}

func TestFileStore_ConcurrentAppendNoCorruption(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := NewFileStore(root)
	hash := storeHash()
	_, _, lockPath := storePaths(root, hash)

	recA := storeRecord(t, "evt_conc_0001", "Concurrent task A")
	recB := storeRecord(t, "evt_conc_0002", "Concurrent task B")
	eventA := storeEvent(t, recA, "evt_conc_0001")
	eventB := storeEvent(t, recB, "evt_conc_0002")

	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, err := store.Append(ctx, hash, eventA)
		results <- err
	}()
	go func() {
		defer wg.Done()
		<-start
		_, err := store.Append(ctx, hash, eventB)
		results <- err
	}()
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	for err := range results {
		if err == nil {
			successes++
			continue
		}
		requireErrIs(t, err, ErrStoreBusy)
	}
	if successes == 0 {
		t.Fatal("no concurrent append succeeded")
	}

	events, err := store.Load(ctx, hash)
	requireNoError(t, err)
	if len(events) != successes {
		t.Fatalf("replayed %d events, want %d successful appends", len(events), successes)
	}
	for i, event := range events {
		if event.Seq != int64(i+1) {
			t.Fatalf("replayed seq at %d = %d, want %d", i, event.Seq, i+1)
		}
	}
	storeAssertNoLock(t, lockPath)
}

func TestFileStore_AppendValidatesLifecycle(t *testing.T) {
	ctx := context.Background()
	hash := storeHash()

	t.Run("retire missing target rejected without writing", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		_, eventsPath, lockPath := storePaths(root, hash)
		rec := storeRecord(t, "evt_life_missing_0001", "Missing retire target")
		retired := buildRetiredEvent(t, rec, 0, "evt_life_missing_0001")
		res, err := store.Append(ctx, hash, retired)
		requireErrIs(t, err, ErrNotFound)
		if !reflect.DeepEqual(res, AppendResult{}) {
			t.Fatalf("rejected retire returned non-zero result: %+v", res)
		}
		if _, statErr := os.Stat(eventsPath); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("rejected retire created events file (err=%v)", statErr)
		}
		storeAssertNoLock(t, lockPath)
	})

	t.Run("retire hash mismatch rejected without mutation", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		_, eventsPath, lockPath := storePaths(root, hash)
		rec := storeRecord(t, "evt_life_hash_0001", "Retire hash mismatch")
		baseline, err := store.Append(ctx, hash, storeEvent(t, rec, "evt_life_hash_0001"))
		requireNoError(t, err)
		before := storeReadFile(t, eventsPath)

		payload := EventPayload{
			RecordID:     rec.ID,
			RecordSHA256: strings.Repeat("f", 64),
			ReasonCode:   RetireIncorrect,
			Actor:        ActorHuman,
		}
		payloadHash, err := ComputePayloadHash(payload)
		requireNoError(t, err)
		dedupe, err := ComputeDedupeHash(EventRetired, rec.ProjectIDHash, payload)
		requireNoError(t, err)
		retired := Event{
			SchemaVersion: 1,
			Seq:           0,
			EventID:       "evt_life_hash_0002",
			Type:          EventRetired,
			ProjectIDHash: rec.ProjectIDHash,
			OccurredAt:    fixedNow,
			Payload:       payload,
			DedupeSHA256:  dedupe,
			PayloadSHA256: payloadHash,
		}
		res, err := store.Append(ctx, hash, retired)
		requireErrIs(t, err, ErrInvalidCapture)
		if !reflect.DeepEqual(res, AppendResult{}) {
			t.Fatalf("rejected retire returned non-zero result: %+v", res)
		}
		if !bytes.Equal(storeReadFile(t, eventsPath), before) {
			t.Fatal("rejected retire hash mismatch mutated events file")
		}
		events, err := store.Load(ctx, hash)
		requireNoError(t, err)
		if len(events) != 1 || !reflect.DeepEqual(events[0], baseline.Event) {
			t.Fatalf("unexpected replay after rejected retire: %+v", events)
		}
		storeAssertNoLock(t, lockPath)
	})

	t.Run("supersede missing target rejected without writing", func(t *testing.T) {
		root := t.TempDir()
		store := NewFileStore(root)
		_, eventsPath, lockPath := storePaths(root, hash)
		oldRec := storeRecord(t, "evt_life_old_0001", "Missing supersede target")
		newRec := storeRecord(t, "evt_life_new_0001", "Replacement record")
		superseded := buildSupersededEvent(t, oldRec, newRec, 0, "evt_life_new_0001")
		res, err := store.Append(ctx, hash, superseded)
		requireErrIs(t, err, ErrNotFound)
		if !reflect.DeepEqual(res, AppendResult{}) {
			t.Fatalf("rejected supersede returned non-zero result: %+v", res)
		}
		if _, statErr := os.Stat(eventsPath); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("rejected supersede created events file (err=%v)", statErr)
		}
		storeAssertNoLock(t, lockPath)
	})
}
