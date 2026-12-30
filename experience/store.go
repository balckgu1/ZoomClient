package experience

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// storeFile is the minimal file handle abstraction used by FileStore.
// *os.File satisfies this interface directly.
type storeFile interface {
	Write(p []byte) (int, error)
	Sync() error
	Truncate(size int64) error
	Seek(offset int64, whence int) (int64, error)
	Close() error
}

// fileOps is the unexported filesystem operation seam. Production code uses
// defaultFileOps; package tests replace individual hooks to inject write,
// Sync, truncate, or read failures without widening the public API.
type fileOps struct {
	openFile func(name string, flag int, perm fs.FileMode) (storeFile, error)
	readFile func(name string) ([]byte, error)
	remove   func(name string) error
	stat     func(name string) (fs.FileInfo, error)
	mkdirAll func(path string, perm fs.FileMode) error
}

func defaultFileOps() fileOps {
	return fileOps{
		openFile: func(name string, flag int, perm fs.FileMode) (storeFile, error) {
			return os.OpenFile(name, flag, perm)
		},
		readFile: os.ReadFile,
		remove:   os.Remove,
		stat:     os.Stat,
		mkdirAll: os.MkdirAll,
	}
}

// FileStore is the append-only JSONL implementation of EventStore.
// Layout: <root>/projects/<64-lower-hex-project-hash>/{events.jsonl,.lock}.
type FileStore struct {
	rootDir string
	ops     fileOps
}

var _ EventStore = (*FileStore)(nil)

// NewFileStore returns a FileStore rooted at rootDir. It performs no
// filesystem operations until Load or Append is called.
func NewFileStore(rootDir string) *FileStore {
	return &FileStore{rootDir: rootDir, ops: defaultFileOps()}
}

func (s *FileStore) projectPaths(projectHash string) (projectDir, eventsPath, lockPath string, err error) {
	if s == nil || s.rootDir == "" {
		return "", "", "", fmt.Errorf("%w: root dir", ErrInvalidConfig)
	}
	if !isLowerHex64(projectHash) {
		return "", "", "", fmt.Errorf("%w: project hash", ErrScopeRejected)
	}
	projectDir = filepath.Join(s.rootDir, "projects", projectHash)
	eventsPath = filepath.Join(projectDir, "events.jsonl")
	lockPath = filepath.Join(projectDir, ".lock")
	return projectDir, eventsPath, lockPath, nil
}

func corruptStore(detail string) error {
	return fmt.Errorf("%w: %s", ErrCorruptStore, detail)
}

func (s *FileStore) removeIfPresent(path string) error {
	err := s.ops.remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *FileStore) closeAndMaybeRemove(f storeFile, path string, remove bool) error {
	closeErr := f.Close()
	if !remove {
		return closeErr
	}
	return errors.Join(closeErr, s.removeIfPresent(path))
}

// acquireLock creates the short-lived exclusive lock with O_CREATE|O_EXCL.
// An existing lock immediately returns ErrStoreBusy; locks are never broken,
// overwritten, or waited on.
func (s *FileStore) acquireLock(lockPath string) (func() error, error) {
	f, err := s.ops.openFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("%w: lock exists", ErrStoreBusy)
		}
		return nil, fmt.Errorf("%w: lock create failed", ErrIO)
	}
	content := fmt.Sprintf("%s pid=%d\n", time.Now().UTC().Format(time.RFC3339Nano), os.Getpid())
	n, werr := f.Write([]byte(content))
	if werr != nil || n != len(content) {
		if cleanupErr := s.closeAndMaybeRemove(f, lockPath, true); cleanupErr != nil {
			return nil, fmt.Errorf("%w: lock write failed and cleanup failed", ErrIO)
		}
		return nil, fmt.Errorf("%w: lock write failed", ErrIO)
	}
	if cerr := f.Close(); cerr != nil {
		if cleanupErr := s.removeIfPresent(lockPath); cleanupErr != nil {
			return nil, fmt.Errorf("%w: lock close failed and cleanup failed", ErrIO)
		}
		return nil, fmt.Errorf("%w: lock close failed", ErrIO)
	}
	released := false
	return func() error {
		if released {
			return nil
		}
		released = true
		if err := s.ops.remove(lockPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: lock remove failed", ErrIO)
		}
		return nil
	}, nil
}

// Load strictly replays the project's event log under a short-lived exclusive
// lock. A missing project or empty file is an empty state (nil events, nil
// error) and does not create any directory. Any corruption returns (nil, err)
// where err wraps ErrCorruptStore.
func (s *FileStore) Load(ctx context.Context, projectHash string) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	projectDir, eventsPath, lockPath, err := s.projectPaths(projectHash)
	if err != nil {
		return nil, err
	}
	if _, err = s.ops.stat(projectDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: project dir stat failed", ErrIO)
	}

	unlock, err := s.acquireLock(lockPath)
	if err != nil {
		return nil, err
	}
	state, loadErr := s.loadLocked(ctx, eventsPath, projectHash)
	if unlockErr := unlock(); unlockErr != nil && loadErr == nil {
		return nil, unlockErr
	}
	if loadErr != nil {
		return nil, loadErr
	}
	if len(state.events) == 0 {
		return nil, nil
	}
	return state.events, nil
}

type loadState struct {
	events  []Event
	rawLen  int64
	existed bool
}

func (s *FileStore) loadLocked(ctx context.Context, eventsPath, projectHash string) (loadState, error) {
	if err := ctx.Err(); err != nil {
		return loadState{}, err
	}
	raw, err := s.ops.readFile(eventsPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return loadState{}, nil
		}
		return loadState{}, fmt.Errorf("%w: events read failed", ErrIO)
	}
	state := loadState{rawLen: int64(len(raw)), existed: true}
	if len(raw) == 0 {
		return state, nil
	}
	if err = ctx.Err(); err != nil {
		return loadState{}, err
	}
	events, err := replayEvents(ctx, raw, projectHash)
	if err != nil {
		return loadState{}, err
	}
	state.events = events
	return state, nil
}

// Append strictly validates the existing log, assigns the next contiguous
// sequence number, appends exactly one compact JSON line, flushes it with
// Sync, and closes the file. Same-event_id retries with identical
// type+project_id_sha256+dedupe_sha256 are idempotent; any other identity
// mismatch is ErrIDConflict. Write/Sync failures attempt to truncate back to
// the original byte length before returning ErrIO.
func (s *FileStore) Append(ctx context.Context, projectHash string, event Event) (AppendResult, error) {
	return s.appendEvent(ctx, projectHash, event, nil)
}

func (s *FileStore) appendRecordedWithContentDedupe(
	ctx context.Context,
	projectHash string,
	event Event,
	now time.Time,
) (AppendResult, error) {
	if event.Type != EventRecorded || event.Payload.Record == nil {
		return AppendResult{}, fmt.Errorf(
			"%w: invalid recorded event",
			ErrInvalidCapture,
		)
	}
	return s.appendEvent(ctx, projectHash, event, &now)
}

func (s *FileStore) appendEvent(
	ctx context.Context,
	projectHash string,
	event Event,
	contentDedupeAt *time.Time,
) (AppendResult, error) {
	if err := ctx.Err(); err != nil {
		return AppendResult{}, err
	}
	projectDir, eventsPath, lockPath, err := s.projectPaths(projectHash)
	if err != nil {
		return AppendResult{}, err
	}
	if err = s.ops.mkdirAll(projectDir, 0700); err != nil {
		return AppendResult{}, fmt.Errorf("%w: project dir create failed", ErrIO)
	}
	unlock, err := s.acquireLock(lockPath)
	if err != nil {
		return AppendResult{}, err
	}
	result, appendErr := s.appendLocked(
		ctx,
		eventsPath,
		projectHash,
		event,
		contentDedupeAt,
	)
	if unlockErr := unlock(); unlockErr != nil && appendErr == nil {
		return AppendResult{}, unlockErr
	}
	if appendErr != nil {
		return AppendResult{}, appendErr
	}
	return result, nil
}

func (s *FileStore) appendLocked(
	ctx context.Context,
	eventsPath,
	projectHash string,
	event Event,
	contentDedupeAt *time.Time,
) (AppendResult, error) {
	if err := ctx.Err(); err != nil {
		return AppendResult{}, err
	}
	state, err := s.loadLocked(ctx, eventsPath, projectHash)
	if err != nil {
		return AppendResult{}, err
	}
	if err = ctx.Err(); err != nil {
		return AppendResult{}, err
	}

	for i := range state.events {
		existing := state.events[i]
		if existing.EventID != event.EventID {
			continue
		}
		if existing.Type == event.Type &&
			existing.ProjectIDHash == event.ProjectIDHash &&
			existing.DedupeSHA256 == event.DedupeSHA256 {
			return AppendResult{Event: existing, Record: recordForEvent(existing), Idempotent: true}, nil
		}
		return AppendResult{}, fmt.Errorf("%w: event identity mismatch", ErrIDConflict)
	}

	if contentDedupeAt != nil {
		rec := event.Payload.Record
		proj := projectEvents(state.events, projectHash)
		if existing, ok := findActiveByContentForProject(
			proj.active,
			projectHash,
			rec.ContentSHA256,
			*contentDedupeAt,
		); ok {
			existingCopy := cloneRecord(existing)
			return AppendResult{
				Record:     &existingCopy,
				Idempotent: true,
			}, nil
		}
	}

	candidate := event
	candidate.Seq = int64(len(state.events) + 1)
	if candidate.ProjectIDHash != projectHash {
		return AppendResult{}, fmt.Errorf("%w: event project hash mismatch", ErrInvalidCapture)
	}
	if err = validateEventStructure(candidate); err != nil {
		return AppendResult{}, fmt.Errorf("%w: invalid event", ErrInvalidCapture)
	}
	if err = validateAppendLifecycle(state.events, candidate); err != nil {
		return AppendResult{}, err
	}
	line, err := EncodeCompactJSON(candidate)
	if err != nil {
		return AppendResult{}, fmt.Errorf("%w: event encode failed", ErrInvalidCapture)
	}
	line = append(line, '\n')
	if err = s.appendLine(eventsPath, line, state.rawLen, state.existed); err != nil {
		return AppendResult{}, err
	}
	return AppendResult{Event: candidate, Record: recordForEvent(candidate), Idempotent: false}, nil
}

func recordForEvent(event Event) *Record {
	switch event.Type {
	case EventRecorded:
		return event.Payload.Record
	case EventSuperseded:
		return event.Payload.Replacement
	default:
		return nil
	}
}

// validateAppendLifecycle keeps Append consistent with replayEvents: it
// refuses to persist an event that strict replay would immediately reject
// (duplicate record ID, dangling/inactive tombstone or supersede target,
// mismatched target hash, or already-used replacement ID).
func validateAppendLifecycle(existing []Event, event Event) error {
	allRecords := make(map[string]string, len(existing))
	activeRecords := make(map[string]string, len(existing))
	for _, e := range existing {
		switch e.Type {
		case EventRecorded:
			if e.Payload.Record != nil {
				allRecords[e.Payload.Record.ID] = e.Payload.Record.ContentSHA256
				activeRecords[e.Payload.Record.ID] = e.Payload.Record.ContentSHA256
			}
		case EventRetired:
			delete(activeRecords, e.Payload.RecordID)
		case EventSuperseded:
			if e.Payload.Replacement != nil {
				allRecords[e.Payload.Replacement.ID] = e.Payload.Replacement.ContentSHA256
				delete(activeRecords, e.Payload.OldRecordID)
				activeRecords[e.Payload.Replacement.ID] = e.Payload.Replacement.ContentSHA256
			}
		}
	}
	switch event.Type {
	case EventRecorded:
		rec := event.Payload.Record
		if rec == nil {
			return fmt.Errorf("%w: invalid event", ErrInvalidCapture)
		}
		if _, exists := allRecords[rec.ID]; exists {
			return fmt.Errorf("%w: record id exists", ErrIDConflict)
		}
	case EventRetired:
		hash, active := activeRecords[event.Payload.RecordID]
		if !active {
			return fmt.Errorf("%w: retire target not found", ErrNotFound)
		}
		if hash != event.Payload.RecordSHA256 {
			return fmt.Errorf("%w: retire target hash mismatch", ErrInvalidCapture)
		}
	case EventSuperseded:
		hash, active := activeRecords[event.Payload.OldRecordID]
		if !active {
			return fmt.Errorf("%w: supersede target not found", ErrNotFound)
		}
		if hash != event.Payload.OldRecordSHA256 {
			return fmt.Errorf("%w: supersede target hash mismatch", ErrInvalidCapture)
		}
		replacement := event.Payload.Replacement
		if replacement == nil {
			return fmt.Errorf("%w: invalid event", ErrInvalidCapture)
		}
		if _, exists := allRecords[replacement.ID]; exists {
			return fmt.Errorf("%w: replacement id exists", ErrIDConflict)
		}
	}
	return nil
}

func (s *FileStore) appendLine(eventsPath string, line []byte, oldLen int64, existed bool) error {
	// O_APPEND is deliberately avoided: on Windows, handles opened for append
	// reject Truncate (access denied), which would break rollback. The exclusive
	// lock guarantees no concurrent writer, so seeking to the end is equivalent
	// to append and keeps truncate rollback portable.
	f, err := s.ops.openFile(eventsPath, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("%w: events open failed", ErrIO)
	}
	if _, serr := f.Seek(0, io.SeekEnd); serr != nil {
		if cleanupErr := s.closeAndMaybeRemove(f, eventsPath, !existed); cleanupErr != nil {
			return fmt.Errorf("%w: events seek failed and cleanup failed", ErrIO)
		}
		return fmt.Errorf("%w: events seek failed", ErrIO)
	}
	n, werr := f.Write(line)
	if werr != nil || n != len(line) {
		return s.appendFailure(f, eventsPath, oldLen, existed, "events write failed")
	}
	if serr := f.Sync(); serr != nil {
		return s.appendFailure(f, eventsPath, oldLen, existed, "events sync failed")
	}
	if cerr := f.Close(); cerr != nil {
		if rerr := s.rollbackClosed(eventsPath, oldLen, existed); rerr != nil {
			return fmt.Errorf("%w: events close failed and rollback failed", ErrIO)
		}
		return fmt.Errorf("%w: events close failed", ErrIO)
	}
	return nil
}

// appendFailure attempts to truncate the open file back to oldLen, closes it,
// and removes a newly created file. If truncate fails, the corrupt on-disk
// scene is preserved so subsequent replay fails closed.
func (s *FileStore) appendFailure(f storeFile, eventsPath string, oldLen int64, existed bool, detail string) error {
	if rerr := s.rollbackOpen(f, eventsPath, oldLen, existed); rerr != nil {
		return fmt.Errorf("%w: %s and rollback failed", ErrIO, detail)
	}
	return fmt.Errorf("%w: %s", ErrIO, detail)
}

func (s *FileStore) rollbackOpen(f storeFile, eventsPath string, oldLen int64, existed bool) error {
	terr := f.Truncate(oldLen)
	cerr := f.Close()
	if terr != nil {
		return terr
	}
	if cerr != nil {
		return cerr
	}
	if !existed {
		if err := s.ops.remove(eventsPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *FileStore) rollbackClosed(eventsPath string, oldLen int64, existed bool) error {
	f, err := s.ops.openFile(eventsPath, os.O_WRONLY, 0600)
	if err != nil {
		if !existed && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	terr := f.Truncate(oldLen)
	cerr := f.Close()
	if terr != nil {
		return terr
	}
	if cerr != nil {
		return cerr
	}
	if !existed {
		if err := s.ops.remove(eventsPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// replayEvents implements DATA_CONTRACTS.md section 5.3 strict replay:
// newline-terminated physical lines, strict JSON via DecodeEvent, schema and
// hash checks, contiguous seq starting at 1, unique event IDs, and lifecycle
// consistency (tombstone target active and matching hash; supersede target
// active/match and replacement ID unused). Any failure returns nil, err
// wrapping ErrCorruptStore.
func replayEvents(ctx context.Context, raw []byte, projectHash string) ([]Event, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[len(raw)-1] != '\n' {
		return nil, corruptStore("unterminated log line")
	}
	lines := bytes.Split(raw[:len(raw)-1], []byte{'\n'})
	events := make([]Event, 0, len(lines))
	seenEventIDs := make(map[string]struct{}, len(lines))
	allRecords := make(map[string]string, len(lines))
	activeRecords := make(map[string]string, len(lines))
	expectedSeq := int64(1)

	for _, line := range lines {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		event, err := DecodeEvent(line)
		if err != nil {
			return nil, corruptStore("invalid event")
		}
		if event.ProjectIDHash != projectHash {
			return nil, corruptStore("project hash mismatch")
		}
		if event.Seq != expectedSeq {
			return nil, corruptStore("non-contiguous seq")
		}
		if _, dup := seenEventIDs[event.EventID]; dup {
			return nil, corruptStore("duplicate event id")
		}
		seenEventIDs[event.EventID] = struct{}{}

		switch event.Type {
		case EventRecorded:
			rec := event.Payload.Record
			if rec == nil {
				return nil, corruptStore("missing record")
			}
			if _, exists := allRecords[rec.ID]; exists {
				return nil, corruptStore("duplicate record id")
			}
			allRecords[rec.ID] = rec.ContentSHA256
			activeRecords[rec.ID] = rec.ContentSHA256
		case EventRetired:
			hash, active := activeRecords[event.Payload.RecordID]
			if !active || hash != event.Payload.RecordSHA256 {
				return nil, corruptStore("invalid tombstone target")
			}
			delete(activeRecords, event.Payload.RecordID)
		case EventSuperseded:
			hash, active := activeRecords[event.Payload.OldRecordID]
			if !active || hash != event.Payload.OldRecordSHA256 {
				return nil, corruptStore("invalid supersede target")
			}
			replacement := event.Payload.Replacement
			if replacement == nil {
				return nil, corruptStore("missing replacement")
			}
			if _, exists := allRecords[replacement.ID]; exists {
				return nil, corruptStore("replacement id exists")
			}
			allRecords[replacement.ID] = replacement.ContentSHA256
			delete(activeRecords, event.Payload.OldRecordID)
			activeRecords[replacement.ID] = replacement.ContentSHA256
		default:
			return nil, corruptStore("invalid event type")
		}

		events = append(events, event)
		expectedSeq++
	}
	return events, nil
}
