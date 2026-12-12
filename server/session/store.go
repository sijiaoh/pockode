package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pockode/server/attachments"
	"github.com/pockode/server/filestore"
	"github.com/pockode/server/htmlpage"
)

type Store interface {
	// Reader is the looking half: List, Get and GetHistory. Embedded rather
	// than restated so that a store and the read-only view of a data directory
	// nobody has open cannot drift apart — one read path serves both.
	Reader

	// Session metadata (with I/O)
	Create(ctx context.Context, sessionID string, spec CreateSpec) (SessionMeta, error)
	// CreateFork creates a session that begins life as a copy of another one.
	CreateFork(ctx context.Context, sessionID string, fork ForkSpec) (SessionMeta, error)
	// EnsurePermissionReviewer returns the permission reviewer of the main
	// session, creating it under newSessionID if it has none yet. created says
	// which happened. Find and create are one step under the store lock, so two
	// requests racing for the first review get the same reviewer.
	EnsurePermissionReviewer(ctx context.Context, mainSessionID, newSessionID string) (reviewer SessionMeta, created bool, err error)
	// CreateHelper creates a helper session (SessionMeta.HelperFor) under
	// sessionID. Writing what the call did into it is process.HelperRun's.
	CreateHelper(ctx context.Context, sessionID string, spec HelperSpec) (SessionMeta, error)
	// Delete removes the session and, with it, its permission reviewer if it
	// has one: a reviewer outliving its main session would answer for nothing.
	Delete(ctx context.Context, sessionID string) error
	Update(ctx context.Context, sessionID string, title string) error
	Activate(ctx context.Context, sessionID string) error
	SetAgentType(ctx context.Context, sessionID string, agentType AgentType) error
	SetMode(ctx context.Context, sessionID string, mode Mode) error
	SetModel(ctx context.Context, sessionID string, model string) error
	SetEffort(ctx context.Context, sessionID string, effort string) error
	// SetHTMLFirst refuses with ErrSessionStarted once the session has started.
	SetHTMLFirst(ctx context.Context, sessionID string, htmlFirst bool) error
	// MarkStarted sets Started — idempotently — and returns the session as it
	// stands afterwards, whose HTMLFirst can no longer change.
	MarkStarted(ctx context.Context, sessionID string) (SessionMeta, error)
	// ApplyTurn folds one thing that happened into the session's TurnState and
	// returns what changed. It is the only way turn state is ever written; see
	// ReduceTurn.
	//
	// An error writing the index comes with the transition: the store holds
	// the new state anyway and retries the write (see persistIndex), so the
	// caller acts on what happened. Only an error that applied nothing — the
	// session is gone — comes with the zero transition.
	ApplyTurn(ctx context.Context, sessionID string, in TurnInput) (TurnTransition, error)
	SetUnread(ctx context.Context, sessionID string, unread bool) error
	// AddUsage folds one agent report into the session's running consumption.
	// A report that says nothing (UsageReport.IsEmpty) is a no-op; any other
	// report for a session that no longer exists returns ErrSessionNotFound.
	AddUsage(ctx context.Context, sessionID string, report UsageReport) error

	// History persistence
	// AppendToHistory appends a record to history (does not update timestamp)
	// and returns the sequence number it was stored under, one past the newest
	// record's. Sending that number to clients is the only way they can name a
	// record — see HistorySeq.
	//
	// After Delete, it and WriteHistory fail with ErrSessionNotFound and write
	// nothing, the session's directory included.
	//
	// Every record written while the server runs goes through chatstream's
	// Sequencer, which calls this and puts the record on the session's live
	// stream in one step; an append made around it would take a seq no client
	// is ever sent. The one caller that does not is this store's own repair on
	// load (abortTurnsTheLastRunLeftOpen), which runs before anything can
	// subscribe to a session, so there is no stream to order it in.
	//
	// turn is stored in the record's envelope, and is the caller's to decide:
	// which turn a record belongs to is a fact about when it was written
	// relative to the turn's opening and ending, which only the writer ordering
	// the two knows (chatstream.Sequencer).
	AppendToHistory(ctx context.Context, sessionID string, record HistoryRecord, turn HistoryTurn) (HistorySeq, error)
	// WriteHistory replaces a session's whole history with records, numbered
	// from 1 whatever seqs they carried. The turns they were tagged with are
	// kept: a copy holds the same turns.
	//
	// For a session nothing is streaming to yet — a fork's copied history, written
	// once rather than appended record by record. It does not coordinate with
	// AppendToHistory, so it must not be called on a session that has a live
	// process.
	WriteHistory(ctx context.Context, sessionID string, records []json.RawMessage) error
	// Touch updates the session's UpdatedAt and notifies listeners.
	Touch(ctx context.Context, sessionID string) error

	// Change notification
	AddOnChangeListener(listener OnChangeListener)

	// Close writes what is still held in memory. The store goes on working
	// afterwards, writing every change as it happens.
	Close() error
}

type indexData struct {
	// Version is the generation of the file on disk, and is here so that a
	// one-time repair of what is already stored can run once instead of on every
	// start. An index written before the field existed reads back as 0, which is
	// exactly the set of files a first repair has to reach.
	Version  int           `json:"version"`
	Sessions []SessionMeta `json:"sessions"`
}

// indexVersion is the generation this build writes. Bump it when a stored value
// has to be repaired rather than merely defaulted — a missing field can be
// filled in unconditionally (see readIndexFromDisk), a wrong one cannot be told
// from a right one without knowing which build wrote it.
const indexVersion = 1

// FileStore is NOT safe for multiple instances sharing the same dataDir.
// Use a single instance per data directory (e.g., via dependency injection).
// Across processes that is enforced, not assumed: a server claims its data
// directory, worktrees' data under it included, at startup (datadir.Lock), and
// a second server on the same one refuses to start.
type FileStore struct {
	dataDir string

	// writeMu serializes everything that changes the index — the mutation,
	// its write to disk and its notification are one step under it — and
	// guards sessions, listeners and the persistence fields below. Readers
	// never take it: a write can hold it across an fsync, and nearly every
	// RPC lists or gets a session.
	writeMu sync.Mutex
	// sessions is the writers' working copy.
	sessions  []SessionMeta
	listeners []OnChangeListener
	// published is what List and Get read: a copy of sessions taken once a
	// write has finished with it (see publishLocked). It is never modified
	// after it is stored, and neither is anything it points to — the turn
	// reducer and usage folding build new values rather than editing stored
	// ones — so a reader shares it without a lock and without a copy.
	published atomic.Pointer[[]SessionMeta]

	// histories holds each session's history state and lock (see
	// sessionHistory); historiesMu guards only the map. Readers of history take
	// neither — see GetHistory.
	//
	// Lock order is writeMu then a session's sessionHistory.fileMu (Delete and
	// insertLocked take both). Never take writeMu while holding the latter.
	historiesMu sync.Mutex
	histories   map[string]*sessionHistory
	// countHistory finds the newest seq already in a session's history the
	// first time it is appended to; a test holds a count in flight through it.
	countHistory func(sessionID string) (HistorySeq, error)
	// historyObserver is told of every history write, under the session's
	// fileMu; nil for none. See SetHistoryObserver.
	historyObserver HistoryObserver

	// dirty says the index in memory has changes the file does not; flushTimer
	// is what will write them. Both guarded by writeMu — see persistLocked.
	dirty      bool
	flushTimer *time.Timer
	// flushGen names the timer currently armed — see disarmFlushLocked.
	flushGen   uint64
	flushDelay time.Duration
	// closed is set by Close, after which nothing is held back.
	closed bool
	// writeIndex is filestore.WriteFileAtomic; a test holds a write in
	// flight through it.
	writeIndex func(path string, data []byte, perm os.FileMode) error
}

func NewFileStore(dataDir string) (*FileStore, error) {
	sessionsDir := filepath.Join(dataDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0755); err != nil {
		return nil, err
	}

	store := &FileStore{
		dataDir:    dataDir,
		histories:  make(map[string]*sessionHistory),
		flushDelay: recoverableFlushDelay,
		writeIndex: filestore.WriteFileAtomic,
	}
	store.countHistory = store.countHistoryOnDisk

	idx, err := store.readIndexFromDisk()
	if err != nil {
		return nil, err
	}
	store.sessions = idx.Sessions
	store.abortTurnsTheLastRunLeftOpen()
	store.publishLocked(store.sessions)

	return store, nil
}

// HistoryRecord is one line of a session's history.jsonl: agent.Record, and
// the one record this package writes itself (processEndedRecord).
//
// The marker method is what it is for. The agent package also serializes
// events that report a latest value and must never be stored (agent.LiveEvent);
// those marshal to JSON just as well, so taking any value that does would let
// one be written by mistake. Declared here rather than taking agent.Record
// because agent is built on top of this package.
type HistoryRecord interface {
	json.Marshaler
	HistoryRecord()
}

// processEndedRecord is agent.ProcessEndedRecord with no moment, written by a
// restarted server for a run nobody saw end.
type processEndedRecord struct{}

func (processEndedRecord) MarshalJSON() ([]byte, error) {
	return []byte(`{"type":"` + HistoryTypeProcessEnded + `"}`), nil
}

func (processEndedRecord) HistoryRecord() {}

// HistoryTypeProcessEnded is the record that says a session's agent process is
// gone. Spelled out here rather than imported: the agent package owns the event
// vocabulary but is built on top of this one, so the dependency cannot go that
// way. It is exported so that agent's own test can assert the two spellings are
// the same — see agent.TestProcessEndedRecordTypeMatchesTheSessionStores.
const HistoryTypeProcessEnded = "process_ended"

// abortTurnsTheLastRunLeftOpen repairs the sessions whose process was still
// running when the server stopped, and is why there is no migration script for
// the session index.
//
// Nothing survives a restart: every process is gone, so every blocker one of
// them raised is unanswerable, every turn one of them was carrying was aborted,
// and every background task one of them was running died with it. A graceful
// shutdown records that itself, as each process's process_ended; after a crash
// or a kill the server had no chance to write anything on the way out, so the
// stored state still says otherwise and there is nothing else to learn it from
// either. The CLI's own transcript cannot be asked: it is killed with SIGKILL,
// so it may hold a question's tool_use with no answer, a half-written last
// line, or no trace of the question at all.
//
// So the repair is Pockode's own record, in two parts. The state is reduced with
// SignalProcessEnded — the same rule that handles a process dying while the
// server runs, which is the point of there being one rule — and the history gets
// the process_ended record that the killed run never wrote. That record is what
// a client replaying the transcript reads to mark a pending permission card
// expired and a backgrounded call settled; without it a restarted server shows
// prompts that look answerable and work that looks like it is still running.
//
// Which sessions get the record is decided by the history, not by the turn: a
// run that was closed out — reaped, stopped or shut down gracefully alike —
// writes process_ended, nearly always as its history's last record, so a
// history that ends on anything else is a run the last server never closed out
// or one of the harmless cases below. The turn alone misses one: a turn that
// went idle on its background budget while the tasks went on running. Only the
// last record is read, because this runs over every session at every start.
// No other state is needed to keep it from repairing a session twice: the
// record it writes is the last record the next start reads. A turn the
// reduction aborts gets the record whatever its history ends on — the
// reduction has already said a process was cut off.
//
// A history can also end on something written after its process was gone — a
// fork's copied transcript, a question withdrawn after its process was reaped,
// the expiry of a permission request the ending took down with it, which is
// recorded after the process_ended — and gets the record too. That is harmless
// by what the record says: no process is running for the session, which is
// true of every session at startup, and the client
// only retires on it what no process could still report back on. A posted
// question is not among them; it belongs to the session. A session with no
// history at all never ran and is left alone.
//
// Runs during construction and takes no lock: nothing else can reach the store
// yet, and there are no listeners to notify.
func (s *FileStore) abortTurnsTheLastRunLeftOpen() {
	now := time.Now()
	repaired, closed := 0, 0

	for i := range s.sessions {
		transition := NormalizeTurn(s.sessions[i].Turn, now)
		// Assigned before the Changed check, not after it: an entry written by a
		// build from before turn state existed reads back with an empty phase,
		// which the reducer treats as idle without calling that a change. The
		// phase is on the wire now, so the in-memory session has to carry the
		// value the reducer read, rather than the blank the file held.
		s.sessions[i].Turn = transition.State
		if transition.Changed {
			repaired++
		}

		// A session merely holding a stale phase — nothing was streaming — is not
		// owed a record for that, only for a run its history left open.
		aborted := transition.Ended || len(transition.Expired) > 0
		if !aborted && !s.historyLeftRunOpen(s.sessions[i].ID) {
			continue
		}
		if _, err := s.AppendToHistory(context.Background(), s.sessions[i].ID, processEndedRecord{}, NoTurn); err != nil {
			slog.Warn("failed to record the end of a session interrupted by a restart",
				"sessionId", s.sessions[i].ID, "error", err)
			continue
		}
		closed++
	}

	if closed > 0 {
		slog.Info("closed out runs the previous run left open", "sessions", closed)
	}
	if repaired == 0 {
		return
	}
	// Persisted now rather than left to the next write: a session that is never
	// touched again would otherwise be repaired from scratch on every start, and
	// append another process_ended record each time.
	if err := s.persistIndex(); err != nil {
		slog.Warn("failed to persist repaired session turn state", "error", err)
	}
	slog.Info("aborted turns left open by the previous run", "sessions", repaired)
}

// historyLeftRunOpen reports whether a session's history ends on anything but
// its process having ended. An empty history ran nothing, so it left nothing
// open. One that cannot be read is left for the next start rather than guessed
// at.
func (s *FileStore) historyLeftRunOpen(sessionID string) bool {
	last, err := filestore.ReadLastJSONL(s.historyPath(sessionID), filestore.DefaultMaxLineBytes)
	if err != nil {
		slog.Warn("failed to read the end of a session's history",
			"sessionId", sessionID, "error", err)
		return false
	}
	if last == nil {
		return false
	}
	var record struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(last, &record); err != nil {
		// Valid JSON that is not a record object is not process_ended either.
		return true
	}
	return record.Type != HistoryTypeProcessEnded
}

func (s *FileStore) indexPath() string {
	return indexPath(s.dataDir)
}

// indexPath locates a data directory's session index without a store, so that
// the store and ReadUsages — which deliberately has none — cannot disagree
// about where it is.
func indexPath(dataDir string) string {
	return filepath.Join(dataDir, "sessions", "index.json")
}

func (s *FileStore) readIndexFromDisk() (indexData, error) {
	// A corrupt index must not make every session unreachable: it is quarantined
	// for hand recovery and the store starts from an empty list.
	var idx indexData
	found, err := filestore.ReadJSONOrQuarantine(s.indexPath(), "session index", &idx)
	if err != nil {
		return indexData{}, err
	}
	if !found {
		return indexData{Sessions: []SessionMeta{}}, nil
	}

	migrateIndex(&idx)

	return idx, nil
}

// migrateIndex brings what was read off disk up to what this build expects,
// in memory. Shared by the store and by the readers that have none
// (readIndexFile), so that a session reads the same either way.
func migrateIndex(idx *indexData) {
	// Ensure all sessions have valid defaults.
	for i := range idx.Sessions {
		idx.Sessions[i].AgentType = ResolveAgentType(idx.Sessions[i].AgentType)
		if idx.Sessions[i].Mode == "" {
			idx.Sessions[i].Mode = ModeDefault
		}
		// Started is younger than Activated; a session that has run has started.
		if idx.Sessions[i].Activated {
			idx.Sessions[i].Started = true
		}
	}

	// Against the version that introduced this repair, not against indexVersion:
	// a later generation must not re-run it, and would if this said "older than
	// current".
	if idx.Version < 1 {
		dropStaleClaudeContext(idx.Sessions)
	}
}

// dropStaleClaudeContext forgets a context reading taken by the build that read
// it wrong.
//
// Claude's reading used to be the sum of every API request the turn made rather
// than the size of the last prompt, so a turn of nine requests was stored as
// nine times the context the session actually held — the reading that started
// this was 9,039,777 against a 1,000,000 window, and the session it belonged to
// had 178,508 tokens of conversation. Nothing here can recompute the right
// figure: the per-request counts it should have come from were never stored.
//
// So it is dropped rather than corrected. The figure is a cached measurement,
// not history — no one is owed the number the agent said last month — and a
// session with none says it has not measured its context yet, which is true,
// where a wrong one goes on claiming 904%. The window is kept: it was always
// read correctly, and it is what tells the reader which agent's window the next
// measurement will be against. Codex's reading was the last prompt all along
// (see agent/codex/usage.go), so it survives.
func dropStaleClaudeContext(sessions []SessionMeta) {
	for i := range sessions {
		if sessions[i].AgentType == AgentTypeClaude {
			sessions[i].Usage.ContextTokens = 0
		}
	}
}

func (s *FileStore) AddOnChangeListener(listener OnChangeListener) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.listeners = append(s.listeners, listener)
}

// notifyChange must be called with writeMu held — that is the contract listeners are
// written against (see OnChangeListener).
func (s *FileStore) notifyChange(event SessionChangeEvent) {
	for _, l := range s.listeners {
		l.OnSessionChange(event)
	}
}

// publishLocked makes a copy of sessions what readers see — a copy, because
// writers go on assigning the fields of the slice they pass. It is called once
// a write is done with the disk, so a reader never sees a durable change
// before its write has finished, nor one half applied. Done with it either
// way: a write the disk refuses leaves the change in the store, dirty and
// retried (see persistIndex), and readers see what the store holds — though
// listeners never hear of it, since the caller was told it failed. Deletion is
// the one change shown early; see Delete. Caller must hold writeMu, except
// during construction.
func (s *FileStore) publishLocked(sessions []SessionMeta) {
	snapshot := slices.Clone(sessions)
	s.published.Store(&snapshot)
}

func (s *FileStore) List() ([]SessionMeta, error) {
	sessions := *s.published.Load()
	result := make([]SessionMeta, len(sessions))
	copy(result, sessions)

	sort.Slice(result, ListOrder(result, SessionMeta.Cursor))

	return result, nil
}

func (s *FileStore) Get(sessionID string) (SessionMeta, bool, error) {
	for _, sess := range *s.published.Load() {
		if sess.ID == sessionID {
			return sess, true, nil
		}
	}
	return SessionMeta{}, false, nil
}

func (s *FileStore) Create(ctx context.Context, sessionID string, spec CreateSpec) (SessionMeta, error) {
	if err := ctx.Err(); err != nil {
		return SessionMeta{}, err
	}

	agentType := ResolveAgentType(spec.AgentType)
	mode := spec.Mode
	if mode == "" {
		mode = ModeDefault
	}

	// Judged before the session exists rather than through SetModel/SetEffort
	// afterwards: a session that is briefly listed with a model its agent cannot
	// run is one a client can see, and one the kickoff message can race.
	if !IsValidModel(agentType, spec.Model) {
		return SessionMeta{}, fmt.Errorf("%w: model %q, agent %q", ErrModelNotAvailable, spec.Model, agentType)
	}
	if !IsValidEffort(agentType, spec.Effort) {
		return SessionMeta{}, fmt.Errorf("%w: effort %q, agent %q", ErrEffortNotAvailable, spec.Effort, agentType)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	now := time.Now()
	session := SessionMeta{
		ID:        sessionID,
		Title:     "New Chat",
		CreatedAt: now,
		UpdatedAt: now,
		AgentType: agentType,
		Mode:      mode,
		Model:     spec.Model,
		Effort:    spec.Effort,
		Turn:      NewTurnState(now),
	}

	if err := s.insertLocked(session); err != nil {
		return SessionMeta{}, err
	}
	return session, nil
}

// insertLocked puts a new session at the front of the list, persists the index and
// announces it, restoring the in-memory list if the write fails. Caller must hold writeMu.
func (s *FileStore) insertLocked(session SessionMeta) error {
	s.sessions = append([]SessionMeta{session}, s.sessions...)

	if err := s.persistIndex(); err != nil {
		s.sessions = s.sessions[1:]
		return err
	}

	// Lifted only once the session exists, so a failed create leaves a late
	// write from the deleted one refused; and before it is published, since
	// nothing but such a write can reach the id until then — a reader that
	// gets the session must be able to write to it.
	h := s.historyState(session.ID)
	h.fileMu.Lock()
	h.deleted = false
	// Anything derived from the deleted session's history — a read that
	// raced the deletion and loaded the old file — is not this one's.
	s.historyReset(session.ID)
	h.fileMu.Unlock()

	s.publishLocked(s.sessions)
	s.notifyChange(SessionChangeEvent{Op: OperationCreate, Session: session})
	return nil
}

func (s *FileStore) CreateFork(ctx context.Context, sessionID string, fork ForkSpec) (SessionMeta, error) {
	if err := ctx.Err(); err != nil {
		return SessionMeta{}, err
	}

	title := fork.Title
	if title == "" {
		title = fork.Source.Title
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	now := time.Now()
	session := SessionMeta{
		ID:        sessionID,
		Title:     title,
		CreatedAt: now,
		UpdatedAt: now,
		Activated: fork.Activated,
		// The engine choice — agent, mode, model, effort — is inherited rather
		// than taken from the defaults: a conversation continued under a
		// different agent, or answered by a different model, is not a fork of
		// this one. No validation is needed on the way in, because the source's
		// values were already judged against the agent the fork also runs.
		AgentType: fork.Source.AgentType,
		Mode:      fork.Source.Mode,
		Model:     fork.Source.Model,
		Effort:    fork.Source.Effort,
		// The guidance goes with the engine, for the same reason, and the fork
		// is started from birth: its copied history was told under the source's
		// guidance, so there is no first message left for a switch to precede.
		HTMLFirst:  fork.Source.HTMLFirst,
		Started:    true,
		ForkedFrom: &ForkOrigin{SessionID: fork.Source.ID},
		// The fork starts idle, and the source's turn is not consulted. A fork
		// can be cut from a session that is mid-turn, and what the source is in
		// the middle of belongs to the source's process: nothing is producing
		// output for the fork, and nothing can answer a prompt copied into it,
		// because only the process that raised one takes its answer. A fork that
		// inherited a running phase would sit there waiting for an ending no
		// process owes it.
		//
		// Unanswered questions are the one thing that does cross, and for the
		// opposite reason: they belong to the session rather than to a process,
		// and the ones that cross are exactly the ones still open *at the cut* —
		// read out of the copied records by the caller, not off the source's
		// live state, which has moved on since (ForkSpec.Unanswered).
		Turn: NewTurnState(now).withUnanswered(fork.Unanswered),
	}

	if err := s.insertLocked(session); err != nil {
		return SessionMeta{}, err
	}

	// The history this fork is about to be given names its attachments by id,
	// and an id resolves inside the session's own directory — so the content
	// has to be here too, or every image in the copied transcript would point
	// at a session the fork does not own. Not fatal: a fork that loses its
	// images is still the conversation the user asked for, and refusing to
	// create it would be the worse trade.
	//
	// Under the lock, so a Delete of the new session cannot land between its
	// creation and the copy and leave an orphaned directory behind. Clone hard
	// links, which is instant; only a filesystem that refuses links makes it a
	// copy, and then the store waits on it.
	if err := attachments.Clone(s.dataDir, fork.Source.ID, sessionID); err != nil {
		slog.Warn("failed to copy attachments into forked session",
			"sessionId", sessionID, "sourceSessionId", fork.Source.ID, "error", err)
	}
	// The same holds for the pages the copied tool results name, and the same
	// trade: a fork whose cards cannot be fetched still has the conversation.
	if err := htmlpage.Clone(s.dataDir, fork.Source.ID, sessionID, fork.PagesThrough); err != nil {
		slog.Warn("failed to copy html pages into forked session",
			"sessionId", sessionID, "sourceSessionId", fork.Source.ID, "error", err)
	}

	return session, nil
}

// EnsurePermissionReviewer: see Store.
//
// The reviewer runs on the main session's agent, and nothing else of the main
// session's engine is copied: its model and effort come from the server's
// permission reviewer settings, read at review time, so they are not fixed
// here. Its mode is left at the default — the reviewer is launched for its own
// job, not under the main session's permissions.
func (s *FileStore) EnsurePermissionReviewer(ctx context.Context, mainSessionID, newSessionID string) (SessionMeta, bool, error) {
	if err := ctx.Err(); err != nil {
		return SessionMeta{}, false, err
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var main *SessionMeta
	for i := range s.sessions {
		switch {
		case s.sessions[i].PermissionReviewerOf == mainSessionID:
			return s.sessions[i], false, nil
		case s.sessions[i].ID == mainSessionID:
			main = &s.sessions[i]
		}
	}
	if main == nil {
		return SessionMeta{}, false, fmt.Errorf("%w: main session %s", ErrSessionNotFound, mainSessionID)
	}
	if main.IsPermissionReviewer() {
		return SessionMeta{}, false, fmt.Errorf("%w: %s", ErrReviewerOfReviewer, mainSessionID)
	}

	now := time.Now()
	reviewer := SessionMeta{
		ID:                   newSessionID,
		Title:                PermissionReviewerTitle,
		CreatedAt:            now,
		UpdatedAt:            now,
		AgentType:            main.AgentType,
		Mode:                 ModeDefault,
		Turn:                 NewTurnState(now),
		PermissionReviewerOf: mainSessionID,
	}
	if err := s.insertLocked(reviewer); err != nil {
		return SessionMeta{}, false, err
	}
	return reviewer, true, nil
}

// CreateHelper: see Store.
//
// The session is born started, so its HTMLFirst is fixed at the false it is
// born with: the prompt is the feature's, written before anything could switch
// it. Its mode is the default and means nothing — a helper's call runs with the
// one-shot path's own restrictions, not a session's permission mode.
func (s *FileStore) CreateHelper(ctx context.Context, sessionID string, spec HelperSpec) (SessionMeta, error) {
	if err := ctx.Err(); err != nil {
		return SessionMeta{}, err
	}
	agentType := ResolveAgentType(spec.AgentType)
	if !IsValidModel(agentType, spec.Model) {
		return SessionMeta{}, fmt.Errorf("%w: model %q, agent %q", ErrModelNotAvailable, spec.Model, agentType)
	}
	if !IsValidEffort(agentType, spec.Effort) {
		return SessionMeta{}, fmt.Errorf("%w: effort %q, agent %q", ErrEffortNotAvailable, spec.Effort, agentType)
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	now := time.Now()
	helper := SessionMeta{
		ID:        sessionID,
		Title:     helperTitle(spec.For),
		CreatedAt: now,
		UpdatedAt: now,
		AgentType: agentType,
		Mode:      ModeDefault,
		Model:     spec.Model,
		Effort:    spec.Effort,
		Started:   true,
		Turn:      NewTurnState(now),
		HelperFor: spec.For,
	}
	if err := s.insertLocked(helper); err != nil {
		return SessionMeta{}, err
	}
	return helper, nil
}

func (s *FileStore) Delete(ctx context.Context, sessionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	doomed := withPermissionReviewers(s.sessions, sessionID)
	// Unlisted before its directory goes rather than after the index is
	// written: a reader handed a session whose files are being removed could
	// write into it again — an attachment, a page — and leave an orphan
	// directory nothing lists. Shown early because nothing is owed back: a
	// deletion that fails to reach the index still stands in the store.
	s.publishLocked(withoutSessions(s.sessions, doomed))
	if err := s.removeSessionDirs(doomed); err != nil {
		// Still in the index, so listed again; tombstoned all the same.
		s.publishLocked(s.sessions)
		return err
	}

	s.sessions = withoutSessions(s.sessions, doomed)
	if err := s.persistIndex(); err != nil {
		return err
	}

	for _, id := range doomed {
		s.notifyChange(SessionChangeEvent{Op: OperationDelete, Session: SessionMeta{ID: id}})
	}
	return nil
}

// removeSessionDirs tombstones the sessions, then removes their directories
// (see sessionHistory for why in that order). The removal runs after each
// session's lock is released, so a large directory does not hold up a late
// writer that only needs to be refused. A session whose removal fails stays
// tombstoned, so it takes no further writes into a directory that may already
// be half gone.
func (s *FileStore) removeSessionDirs(ids []string) error {
	for _, id := range ids {
		h := s.historyState(id)
		h.fileMu.Lock()
		h.deleted = true
		h.counted = false
		s.historyReset(id)
		h.fileMu.Unlock()
	}

	for _, id := range ids {
		if err := os.RemoveAll(filepath.Join(s.dataDir, "sessions", id)); err != nil {
			return err
		}
	}
	return nil
}

// updateMeta applies a mutation to one session's metadata under the store lock.
// It persists — as soon as the change apply reports needs (see metaChange) —
// and notifies only when there is a change, so callers that write the value a
// session already has cost nothing. An apply that rejects the write returns the
// error to the caller unchanged.
func (s *FileStore) updateMeta(ctx context.Context, sessionID string, apply func(*SessionMeta) (metaChange, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	for i := range s.sessions {
		if s.sessions[i].ID != sessionID {
			continue
		}
		change, err := apply(&s.sessions[i])
		if err != nil {
			return err
		}
		if change == unchanged {
			return nil
		}
		err = s.persistLocked(change)
		s.publishLocked(s.sessions)
		if err != nil {
			return err
		}
		s.notifyChange(SessionChangeEvent{Op: OperationUpdate, Session: s.sessions[i]})
		return nil
	}

	return ErrSessionNotFound
}

func (s *FileStore) Update(ctx context.Context, sessionID string, title string) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		meta.Title = title
		meta.UpdatedAt = time.Now()
		return durable, nil
	})
}

// Activate is durable only the first time: Activated is what keeps a session
// that has run from being switched to another agent. Every later call is a
// Touch, since a process is activated once per incarnation.
func (s *FileStore) Activate(ctx context.Context, sessionID string) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		change := recoverable
		if !meta.Activated {
			change = durable
		}
		meta.Activated = true
		meta.UpdatedAt = time.Now()
		return change, nil
	})
}

func (s *FileStore) SetAgentType(ctx context.Context, sessionID string, agentType AgentType) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		meta.AgentType = agentType
		// Models are agent-specific and no two agents share one, so a model
		// selected for the previous agent would only make the CLI fail to start.
		// Falling back to the empty model hands the choice back to the CLI.
		if !IsValidModel(agentType, meta.Model) {
			meta.Model = ""
		}
		// Same for effort: the levels are per agent and the new agent may not
		// offer the stored one — or may have no effort concept at all.
		if !IsValidEffort(agentType, meta.Effort) {
			meta.Effort = ""
		}
		meta.UpdatedAt = time.Now()
		return durable, nil
	})
}

func (s *FileStore) SetMode(ctx context.Context, sessionID string, mode Mode) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		meta.Mode = mode
		meta.UpdatedAt = time.Now()
		return durable, nil
	})
}

// SetModel rejects a model the session's agent cannot run with
// (ErrModelNotAvailable). The check belongs here rather than in the caller: the
// agent type it has to be judged against is only stable under the store lock,
// so a caller that validated beforehand could still write a model the agent
// type it saw no longer has.
func (s *FileStore) SetModel(ctx context.Context, sessionID string, model string) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		if !IsValidModel(meta.AgentType, model) {
			return unchanged, fmt.Errorf("%w: model %q, agent %q", ErrModelNotAvailable, model, meta.AgentType)
		}
		meta.Model = model
		meta.UpdatedAt = time.Now()
		return durable, nil
	})
}

// SetEffort rejects an effort level the session's agent does not offer
// (ErrEffortNotAvailable), for the same reason SetModel judges the model here:
// the agent type it has to be judged against is only stable under the store
// lock. The stored model is left alone — effort is validated per agent, not per
// model (see effort.go).
func (s *FileStore) SetEffort(ctx context.Context, sessionID string, effort string) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		if !IsValidEffort(meta.AgentType, effort) {
			return unchanged, fmt.Errorf("%w: effort %q, agent %q", ErrEffortNotAvailable, effort, meta.AgentType)
		}
		meta.Effort = effort
		meta.UpdatedAt = time.Now()
		return durable, nil
	})
}

// SetHTMLFirst is judged under the store lock against Started, which MarkStarted
// writes under the same lock: a switch either lands before the first message is
// delivered, and the sender sees it, or is refused.
func (s *FileStore) SetHTMLFirst(ctx context.Context, sessionID string, htmlFirst bool) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		if meta.Started {
			return unchanged, ErrSessionStarted
		}
		if meta.HTMLFirst == htmlFirst {
			return unchanged, nil
		}
		meta.HTMLFirst = htmlFirst
		meta.UpdatedAt = time.Now()
		return durable, nil
	})
}

func (s *FileStore) MarkStarted(ctx context.Context, sessionID string) (SessionMeta, error) {
	var started SessionMeta
	err := s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		change := unchanged
		if !meta.Started {
			change = durable
		}
		meta.Started = true
		started = *meta
		return change, nil
	})
	if err != nil {
		return SessionMeta{}, err
	}
	return started, nil
}

// ApplyTurn runs the reducer against the stored state and writes the result.
// The index is only rewritten when the state actually moved, which is what keeps
// a turn's worth of output — dozens of events that all say "still running" —
// from costing a file write each; and most moves are recoverable, so a turn's
// raises, answers and ending share a write (see metaChange for which are not).
func (s *FileStore) ApplyTurn(ctx context.Context, sessionID string, in TurnInput) (TurnTransition, error) {
	var transition TurnTransition
	err := s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		transition = ReduceTurn(meta.Turn, in)
		change := turnChange(meta.Turn, transition)
		meta.Turn = transition.State
		return change, nil
	})
	return transition, err
}

// AddUsage records consumption without touching UpdatedAt: spending tokens is
// not activity in the conversation, and moving the session to the top of the
// list every time a turn is metered would reorder the list behind the user's
// back.
//
// It does notify, which is how the open session's detail view stays live, and
// that notification also reaches SessionListWatcher — where it pushes a row
// whose fields have not changed, because usage is not part of a row
// (rpc.SessionListItem). Accepted rather than designed around: it is one small
// message per report (Claude reports once per turn, Codex a handful of times),
// against the dozens a turn already sends, and the alternative — a second class
// of listener, or rows diffed against the last ones sent — buys that back with
// state that has to be kept correct.
func (s *FileStore) AddUsage(ctx context.Context, sessionID string, report UsageReport) error {
	if report.IsEmpty() {
		return nil
	}
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		if !meta.Usage.apply(report) {
			return unchanged, nil
		}
		return durable, nil
	})
}

func (s *FileStore) SetUnread(ctx context.Context, sessionID string, unread bool) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		if meta.Unread == unread {
			return unchanged, nil
		}
		meta.Unread = unread
		return recoverable, nil
	})
}

func (s *FileStore) historyPath(sessionID string) string {
	return historyPath(s.dataDir, sessionID)
}

// historyPath locates a session's transcript without a store, for the same
// reason indexPath does: the store and the readers that have none must not
// disagree about where it is.
func historyPath(dataDir, sessionID string) string {
	return filepath.Join(dataDir, "sessions", sessionID, "history.jsonl")
}

func (s *FileStore) GetHistory(ctx context.Context, sessionID string) ([]json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// No lock: history lives in an independent per-session file reached via an
	// immutable path, and appends reach it in one write each (filestore.AppendJSONL)
	// while whole-file writes rename into place, so a reader never sees half of
	// either (and filestore.ReadJSONL waits out a rename it arrives during).
	// Taking a lock here would only hold up writers for the whole (potentially
	// large) scan without protecting anything.
	return readHistory(s.dataDir, sessionID)
}

// readHistory reads one session's transcript out of a data directory, skipped
// records reported in the transcript itself. Shared with DirReader, so a
// history read without a store is the same history.
func readHistory(dataDir, sessionID string) ([]json.RawMessage, error) {
	path := historyPath(dataDir, sessionID)
	records, stats, err := filestore.ReadJSONL(path, filestore.DefaultMaxLineBytes)
	if err != nil {
		return nil, err
	}

	if stats.Damaged() {
		slog.Warn("session history has unreadable records",
			"sessionId", sessionID, "path", path,
			"corrupted", stats.Corrupted, "oversized", stats.Oversized)
		records = append(records, historyWarning(stats))
	}

	return records, nil
}

// historyWarning surfaces skipped records in the chat itself, so a user does
// not silently see a shorter history than what actually happened.
//
// It carries seq 0 because it is not in the file: nothing can be resolved back to
// it, and leaving it to be numbered after the record before it would hand out
// the seq the next real append also gets — the client would then name a record
// it never saw. HistorySeqs gives a record carrying 0 no number.
func historyWarning(stats filestore.JSONLStats) json.RawMessage {
	var parts []string
	if stats.Corrupted > 0 {
		parts = append(parts, fmt.Sprintf("%s damaged by an interrupted write", countEntries(stats.Corrupted)))
	}
	if stats.Oversized > 0 {
		parts = append(parts, fmt.Sprintf("%s too large to load", countEntries(stats.Oversized)))
	}

	code := "history_buffer_overflow"
	if stats.Corrupted > 0 {
		code = "history_corrupted"
	}

	// Marshaling plain strings and an int cannot fail.
	warning, _ := json.Marshal(map[string]any{
		"type":    "warning",
		"message": "Skipped " + strings.Join(parts, ", and "),
		"code":    code,
		"seq":     NoHistorySeq,
	})
	return warning
}

func countEntries(n int) string {
	if n == 1 {
		return "1 history entry"
	}
	return fmt.Sprintf("%d history entries", n)
}

func (s *FileStore) AppendToHistory(ctx context.Context, sessionID string, record HistoryRecord, turn HistoryTurn) (HistorySeq, error) {
	if err := ctx.Err(); err != nil {
		return NoHistorySeq, err
	}

	body, err := record.MarshalJSON()
	if err != nil {
		return NoHistorySeq, fmt.Errorf("marshal history record: %w", err)
	}

	h := s.historyState(sessionID)
	h.fileMu.Lock()
	defer h.fileMu.Unlock()

	if err := h.checkNotDeletedLocked(sessionID); err != nil {
		return NoHistorySeq, err
	}

	if !h.counted {
		last, err := s.countHistory(sessionID)
		if err != nil {
			return NoHistorySeq, err
		}
		h.lastSeq, h.counted = last, true
	}

	// Taken under the lock and written before it is released, so seqs reach the
	// file in the order they were handed out.
	seq := h.lastSeq + 1
	line, err := encodeHistoryLine(body, seq, turn)
	if err != nil {
		return NoHistorySeq, fmt.Errorf("encode history record: %w", err)
	}
	if err := filestore.AppendJSONL(s.historyPath(sessionID), json.RawMessage(line)); err != nil {
		// The line may have reached the file anyway (a failed close), and
		// handing its seq out again would store a duplicate, which renumbers
		// every later record (HistorySeqs). The next append asks the file, and
		// so does whoever derived something from the history.
		h.counted = false
		s.historyReset(sessionID)
		return NoHistorySeq, err
	}

	h.lastSeq = seq
	s.historyAppended(sessionID, seq, line)
	return seq, nil
}

// countHistoryOnDisk returns the seq of the newest record in the session's
// history, which the next append's seq follows.
//
// It numbers what GetHistory returns rather than lines in the file, so a record
// a crash damaged — which GetHistory skips — does not shift every later sequence
// number by one against the history the client was given. It is asked once per
// session because only this process appends to the file afterwards.
func (s *FileStore) countHistoryOnDisk(sessionID string) (HistorySeq, error) {
	records, _, err := filestore.ReadJSONL(s.historyPath(sessionID), filestore.DefaultMaxLineBytes)
	if err != nil {
		return NoHistorySeq, err
	}
	return lastHistorySeq(HistorySeqs(records)), nil
}

// WriteHistory writes records as the session's whole history, numbered from 1
// in the order given — whatever seqs they carried before. Its one caller is a
// fork, whose copy is not a prefix of the source (agent.TruncateHistory drops
// what the cut left dangling), so the source's seqs would leave gaps the new
// session never had. A turn id is not an address, so each record keeps the
// turn it was tagged with.
func (s *FileStore) WriteHistory(ctx context.Context, sessionID string, records []json.RawMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	var buf bytes.Buffer
	var compact bytes.Buffer
	for i, record := range records {
		// Compacted rather than copied through: one record per line is the file
		// format, and a record carrying a newline would silently become two lines
		// neither of which parses.
		compact.Reset()
		if err := json.Compact(&compact, record); err != nil {
			return fmt.Errorf("history record %d is not valid JSON: %w", i, err)
		}
		line, err := encodeHistoryLine(compact.Bytes(), HistorySeq(i+1), HistoryTurnOf(compact.Bytes()))
		if err != nil {
			return fmt.Errorf("history record %d: %w", i, err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}

	h := s.historyState(sessionID)
	h.fileMu.Lock()
	defer h.fileMu.Unlock()

	if err := h.checkNotDeletedLocked(sessionID); err != nil {
		return err
	}

	if err := filestore.WriteFileAtomic(s.historyPath(sessionID), buf.Bytes(), 0644); err != nil {
		return err
	}

	h.lastSeq, h.counted = HistorySeq(len(records)), true
	s.historyReset(sessionID)
	return nil
}

func (s *FileStore) Touch(ctx context.Context, sessionID string) error {
	return s.updateMeta(ctx, sessionID, func(meta *SessionMeta) (metaChange, error) {
		meta.UpdatedAt = time.Now()
		return recoverable, nil
	})
}

// turnChange classifies a turn transition; see metaChange for why these two are
// the ones a crash must not take.
func turnChange(before TurnState, transition TurnTransition) metaChange {
	switch {
	case !transition.Changed:
		return unchanged
	case transition.Started, !sameQuestions(before.Unanswered, transition.State.Unanswered):
		return durable
	default:
		return recoverable
	}
}
