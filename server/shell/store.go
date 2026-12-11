package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/pockode/server/filestore"
	"github.com/pockode/server/internal/fsperm"
)

// Where a worktree's Shells are kept (docs/shell.md, "Files").
const (
	dirName    = "shells"
	listFile   = "shells.json"
	historyExt = ".jsonl"
)

// The history file's cap (docs/shell.md, "Caps and clearing"): past either
// limit it is cut down to the lower pair, so the rewrite happens once per many
// commands rather than on every one.
const (
	maxRecords       = 300
	maxHistoryBytes  = 16 << 20
	trimRecords      = 250
	trimHistoryBytes = 12 << 20
)

var (
	// ErrNotFound: no Shell of the worktree has that id. The caller's
	// InvalidParams, like every ErrInvalid.
	ErrNotFound error = invalidError("shell not found")
	// ErrWorktreeDeleting: the worktree is being deleted, so no Shell is
	// created and no process started in it (docs/shell.md, "Worktree
	// deletion").
	ErrWorktreeDeleting = errors.New("the worktree is being deleted")
	// ErrClosed: the worktree's Shells were stopped with the worktree.
	ErrClosed = errors.New("the worktree's shells have been stopped")
)

// None is a Shell with no process.
const None State = "none"

// RecordType is a history record's type.
type RecordType string

const (
	RecordBlock       RecordType = "block"
	RecordRestart     RecordType = "restart"
	RecordStartFailed RecordType = "start_failed"
	RecordCleared     RecordType = "cleared"
)

// Record is one line of a Shell's history: an event, never rewritten
// (docs/shell.md, "Records"). Which fields a type carries is in the doc;
// zero values are absent.
type Record struct {
	Type RecordType `json:"type"`
	Seq  int64      `json:"seq"`
	// At: restart, start_failed, cleared.
	At time.Time `json:"at,omitzero"`

	RunID       string    `json:"run_id,omitempty"`
	Command     string    `json:"command,omitempty"`
	Cwd         string    `json:"cwd,omitempty"`
	SubmittedAt time.Time `json:"submitted_at,omitzero"`
	StartedAt   time.Time `json:"started_at,omitzero"`
	EndedAt     time.Time `json:"ended_at,omitzero"`
	Outcome     Outcome   `json:"outcome,omitempty"`
	// ExitCode: a block that exited with F's status, or a start_failed whose
	// process exited.
	ExitCode   *int     `json:"exit_code,omitempty"`
	EndCwd     string   `json:"end_cwd,omitempty"`
	Output     []string `json:"output,omitempty"`
	Omitted    *Omitted `json:"omitted,omitempty"`
	FullScreen bool     `json:"full_screen,omitempty"`

	CwdMissing bool            `json:"cwd_missing,omitempty"`
	Reason     StartFailReason `json:"reason,omitempty"`
}

func blockRecord(b Block) Record {
	return Record{
		Type:        RecordBlock,
		RunID:       b.RunID,
		Command:     b.Command,
		Cwd:         b.Cwd,
		SubmittedAt: b.SubmittedAt,
		StartedAt:   b.StartedAt,
		EndedAt:     b.EndedAt,
		Outcome:     b.Outcome,
		ExitCode:    b.ExitCode,
		EndCwd:      b.EndCwd,
		Output:      b.Output,
		Omitted:     b.Omitted,
		FullScreen:  b.FullScreen,
	}
}

// ListItem is a Shell as the list shows it. A Shell has no name of its own:
// the UI names it by the running command, or else by its cwd (docs/shell.md,
// "What a Shell is").
type ListItem struct {
	ID        string
	CreatedAt time.Time
	Process   State
	// Ended: as ShellLive's.
	Ended bool
	// Command is the running block's, while busy.
	Command string
	Cwd     string
}

// ShellLive is what a Shell is doing now (docs/shell.md, "Live state"):
// its process's part, State None without one, and the Shell's own.
type ShellLive struct {
	Live
	// Ended: a process ran before and none runs now, whatever ended it —
	// exit, Kill, a Pockode stop, a failed start. Never true for a Shell that
	// never had one.
	Ended bool
	Cwd   string
}

// ListOp is what happened to a Shell in the list.
type ListOp string

const (
	ListCreate ListOp = "create"
	ListUpdate ListOp = "update"
	ListDelete ListOp = "delete"
)

// Listener hears about a Store's Shells: what the subscriptions are built
// on. Every method is called with that Shell's lock held, and must not call
// a Shell method that takes it; inside one, LiveLocked and OutputLocked read
// the Shell.
type Listener interface {
	// ListChanged: a Shell was created or deleted, or its list item changed.
	ListChanged(op ListOp, item ListItem)
	// RecordWritten: a record was written, in seq order. It is sent at the
	// Shell's next Flushed, before that flush's live state and output.
	RecordWritten(s *Shell, r Record)
	// Flushed: the Shell's coalesced changes (Flusher), at most every
	// FlushInterval.
	Flushed(s *Shell, c Changes)
	// Deleted: the Shell is gone. Its last records were flushed before this.
	Deleted(s *Shell)
}

type nopListener struct{}

func (nopListener) ListChanged(ListOp, ListItem) {}
func (nopListener) RecordWritten(*Shell, Record) {}
func (nopListener) Flushed(*Shell, Changes)      {}
func (nopListener) Deleted(*Shell)               {}

// Config opens a Store.
type Config struct {
	// DataDir is the worktree's data directory; the Shells are in its
	// shells/ subdirectory.
	DataDir string
	// WorkDir is the worktree root: where a Shell starts when the directory
	// it was last in is gone.
	WorkDir string
	// Integration returns the directory WriteIntegration wrote.
	Integration func() (string, error)
	// Allowed is asked whenever a Shell is created or a process started;
	// ErrWorktreeDeleting refuses it. Nil allows everything.
	Allowed func() error
	// OnProcessEnd is called, in a goroutine of its own and with no lock
	// held, each time a process is over — reaped, and done with the grace a
	// stop gives what it started: the worktree may be unloadable now
	// (docs/shell.md, "Loaded worktrees").
	OnProcessEnd func()
}

// Store is the Shells of one worktree: the list, each Shell's process, and
// what is on disk (docs/shell.md, "What a Shell is", "Persistence").
//
// Locks: each Shell has its own, which its process shares. The store's
// storeMu guards the list and the writing of shells.json, and is only ever
// taken inside a Shell's lock, never around one.
type Store struct {
	cfg      Config
	dir      string
	listener Listener
	// running counts the processes in processes: read without a lock by
	// whoever decides to unload the worktree.
	running atomic.Int64

	storeMu sync.Mutex
	shells  []*Shell
	// processes is every process started and not yet Done, with its Shell —
	// one being stopped included, after its Shell's next process replaced it
	// or its Shell was deleted: a stop waits for those too.
	processes map[*Process]*Shell
	// closing: Close was called, and nothing is created, started, cleared or
	// deleted any more. closed: Close has stopped every process, and nothing
	// is written to disk any more — the worktree's data may be deleted next.
	closing bool
	closed  bool
	// unavailable: shells.json could not be read, so this Store has no
	// Shells and refuses everything rather than write over the file.
	unavailable error
}

// shellsFile is shells.json.
type shellsFile struct {
	Shells []shellEntry `json:"shells"`
}

// shellEntry is one Shell in shells.json. A "number" earlier versions wrote,
// when Shells were named "Shell N", is ignored and dropped at the next write.
type shellEntry struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Cwd       string    `json:"cwd"`
	Spawned   bool      `json:"spawned"`
	NextSeq   int64     `json:"next_seq"`
}

// Open loads a worktree's Shells. None has a process: shells.json says where
// the next one starts, and the history what happened (docs/shell.md, "What a
// restart of Pockode finds"). Nothing is created on disk until a Shell is.
//
// A shells.json that cannot be read (not one that cannot be parsed, which is
// quarantined) leaves the Store unavailable rather than failing: the
// worktree's sessions still load.
func Open(cfg Config) *Store {
	st := &Store{
		cfg:       cfg,
		dir:       filepath.Join(cfg.DataDir, dirName),
		listener:  nopListener{},
		processes: make(map[*Process]*Shell),
	}
	var file shellsFile
	found, err := filestore.ReadJSONOrQuarantine(filepath.Join(st.dir, listFile), "shells", &file)
	if err != nil {
		slog.Error("failed to read a worktree's shells; they are unavailable until it is loaded again", "dir", st.dir, "error", err)
		st.unavailable = fmt.Errorf("the shells could not be read: %w", err)
		st.closing, st.closed = true, true
		return st
	}
	if !found {
		file = shellsFile{}
	}
	for _, e := range file.Shells {
		// A record is appended and shells.json rewritten as two writes: a
		// crash between them must not hand out a seq twice.
		last, err := filestore.ReadLastJSONL(st.historyPath(e.ID), 0)
		if err != nil {
			// The stored next_seq is the best left; the worktree still loads.
			slog.Error("failed to read the last record of a shell's history", "shell", e.ID, "error", err)
		}
		if last != nil {
			var r struct {
				Seq int64 `json:"seq"`
			}
			if json.Unmarshal(last, &r) == nil {
				e.NextSeq = max(e.NextSeq, r.Seq+1)
			}
		}
		e.NextSeq = max(e.NextSeq, 1)
		st.shells = append(st.shells, newShell(st, e))
	}
	return st
}

// SetListener sets who hears about the Shells. Called once, before any Shell
// is used.
func (st *Store) SetListener(l Listener) {
	st.listener = l
}

// Unavailable is why the Store has no Shells and refuses everything — its
// shells.json could not be read — or nil. The list says so rather than show
// a worktree with no Shells.
func (st *Store) Unavailable() error {
	return st.unavailable
}

// List is every Shell, oldest first.
func (st *Store) List() []ListItem {
	items := make([]ListItem, 0)
	for _, s := range st.snapshotShells() {
		s.lock.Lock()
		if !s.deleted {
			items = append(items, s.itemLocked())
		}
		s.lock.Unlock()
	}
	return items
}

// Get finds a Shell by id.
func (st *Store) Get(id string) (*Shell, error) {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	for _, s := range st.shells {
		if s.id == id {
			return s, nil
		}
	}
	return nil, ErrNotFound
}

// Create makes a Shell with no process.
func (st *Store) Create() (*Shell, error) {
	if !Supported {
		return nil, ErrUnsupportedPlatform
	}
	if err := st.allowed(); err != nil {
		return nil, err
	}
	st.storeMu.Lock()
	if err := st.refusedLocked(); err != nil {
		st.storeMu.Unlock()
		return nil, err
	}
	s := newShell(st, shellEntry{
		ID:        uuid.Must(uuid.NewV7()).String(),
		CreatedAt: time.Now(),
		Cwd:       st.cfg.WorkDir,
		NextSeq:   1,
	})
	if err := st.createHistoryLocked(s.id); err != nil {
		st.storeMu.Unlock()
		return nil, err
	}
	st.shells = append(st.shells, s)
	if err := st.writeListLocked(); err != nil {
		st.shells = st.shells[:len(st.shells)-1]
		st.removeHistory(s.id)
		st.storeMu.Unlock()
		return nil, err
	}
	// Nobody else can hold the new Shell's lock yet, so taking it inside
	// storeMu cannot deadlock; it keeps a command run on the Shell from being
	// told before its creation.
	s.lock.Lock()
	st.storeMu.Unlock()
	defer s.lock.Unlock()
	s.item = s.itemLocked()
	st.listener.ListChanged(ListCreate, s.item)
	return s, nil
}

// Delete stops a Shell's process, then deletes its history and removes it
// from shells.json.
func (st *Store) Delete(id string) error {
	s, err := st.Get(id)
	if err != nil {
		return err
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.deleted {
		return ErrNotFound
	}
	if err := st.refused(); err != nil {
		return err
	}
	if s.proc != nil {
		s.proc.Stop()
	}
	// The history before the entry: a crash or a failure between the two
	// must not leave a history file no entry names, which nothing removes
	// until the worktree goes. A Shell left listed just has an empty history.
	if err := st.removeHistory(s.id); err != nil {
		return fmt.Errorf("delete the history of shell %s: %w", s.id, err)
	}
	s.hist = historyStats{}
	st.storeMu.Lock()
	i := slices.Index(st.shells, s)
	st.shells = slices.Delete(st.shells, i, i+1)
	if err := st.writeListLocked(); err != nil {
		st.shells = slices.Insert(st.shells, i, s)
		st.storeMu.Unlock()
		return err
	}
	st.storeMu.Unlock()

	item := s.itemLocked()
	s.flusher.Close()
	s.deleted = true
	st.listener.ListChanged(ListDelete, item)
	st.listener.Deleted(s)
	return nil
}

// Forget drops the Shells the Store read, for one whose files were deleted
// after it read them and before anything used it: what it read is gone, and
// must not be written back.
func (st *Store) Forget() {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	st.shells = nil
}

// ProcessCount is how many Shell processes there are, counting one still
// being stopped until its grace is over: while it is not zero the worktree
// stays loaded.
func (st *Store) ProcessCount() int {
	return int(st.running.Load())
}

// BusyCount is how many Shells have a command running, started or not
// (docs/shell.md, "Outside the namespace: server.version").
func (st *Store) BusyCount() int {
	n := 0
	for _, s := range st.snapshotShells() {
		s.lock.Lock()
		if s.liveStateLocked() == Busy {
			n++
		}
		s.lock.Unlock()
	}
	return n
}

// StopProcesses stops every Shell's process (docs/shell.md, "How a process
// is stopped") and returns at once, with what waits for them all to be over:
// reaped, and past the grace whatever they started gets. The Shells stay, and a later command starts a new process unless
// Config.Allowed refuses it.
func (st *Store) StopProcesses() (wait func()) {
	return st.stop(false)
}

// Close stops every Shell's process for good, as StopProcesses does, and
// refuses everything that would start one. For the worktree stopping.
func (st *Store) Close() (wait func()) {
	return st.stop(true)
}

func (st *Store) stop(closing bool) func() {
	if closing {
		st.storeMu.Lock()
		st.closing = true
		st.storeMu.Unlock()
	}
	// A process is started with its Shell's lock held, after the start was
	// allowed: once refusals are in place, taking each Shell's lock in turn
	// finds every process a start got in before them.
	for _, s := range st.snapshotShells() {
		s.lock.Lock()
		if s.proc != nil {
			s.proc.Stop()
		}
		if closing {
			s.flusher.Close()
		}
		s.lock.Unlock()
	}
	st.storeMu.Lock()
	if closing {
		st.closed = true
	}
	// Those of deleted Shells, and predecessors, were stopped already.
	done := make([]<-chan struct{}, 0, len(st.processes))
	for p := range st.processes {
		done = append(done, p.Done())
	}
	st.storeMu.Unlock()
	return func() {
		for _, d := range done {
			<-d
		}
	}
}

// track counts p among the Store's processes until it is Done.
func (st *Store) track(p *Process, s *Shell) {
	st.storeMu.Lock()
	st.processes[p] = s
	st.storeMu.Unlock()
	st.running.Add(1)
	go func() {
		<-p.Done()
		st.storeMu.Lock()
		delete(st.processes, p)
		st.storeMu.Unlock()
		st.running.Add(-1)
		if st.cfg.OnProcessEnd != nil {
			st.cfg.OnProcessEnd()
		}
	}()
}

func (st *Store) snapshotShells() []*Shell {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	return slices.Clone(st.shells)
}

// allowed is asked before a Shell is created or a process started.
//
// The worktree's deletion is asked about first: it closes the Store too, and
// the client is owed the reason (worktree_deleting), not the closing it causes.
func (st *Store) allowed() error {
	if st.cfg.Allowed != nil {
		if err := st.cfg.Allowed(); err != nil {
			return err
		}
	}
	return st.refused()
}

func (st *Store) isClosed() bool {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	return st.closed
}

// refused says why nothing may be created, started, cleared or deleted.
func (st *Store) refused() error {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	return st.refusedLocked()
}

func (st *Store) refusedLocked() error {
	switch {
	case st.unavailable != nil:
		return st.unavailable
	case st.closing:
		return ErrClosed
	}
	return nil
}

func (st *Store) historyPath(id string) string {
	return filepath.Join(st.dir, id+historyExt)
}

// createHistoryLocked creates a Shell's history file, empty and owner-only:
// AppendJSONL creates files 0644, but appending keeps the mode of one that
// exists.
func (st *Store) createHistoryLocked(id string) error {
	if err := fsperm.RestrictDir(st.dir); err != nil {
		return fmt.Errorf("create %s: %w", st.dir, err)
	}
	if err := filestore.WriteFileAtomic(st.historyPath(id), nil, 0600); err != nil {
		return fmt.Errorf("create the history of shell %s: %w", id, err)
	}
	return nil
}

// writeListLocked rewrites shells.json from every Shell's saved entry. With
// storeMu held.
func (st *Store) writeListLocked() error {
	if st.closed {
		return ErrClosed
	}
	file := shellsFile{Shells: make([]shellEntry, 0, len(st.shells))}
	for _, s := range st.shells {
		file.Shells = append(file.Shells, s.saved)
	}
	data, err := filestore.MarshalIndex(file)
	if err != nil {
		return fmt.Errorf("marshal shells: %w", err)
	}
	if err := filestore.WriteFileAtomic(filepath.Join(st.dir, listFile), data, 0600); err != nil {
		return fmt.Errorf("write shells: %w", err)
	}
	return nil
}

// removeHistory deletes a Shell's history file and the files filestore keeps
// beside it: a .tmp a crash left mid-rewrite holds history too.
func (st *Store) removeHistory(id string) error {
	base := st.historyPath(id)
	var errs []error
	for _, path := range []string{base, base + ".lock", base + ".tmp"} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// DeleteData deletes the Shells of a worktree that is gone, from its data
// directory alone, whether or not a Store was ever opened on it
// (docs/shell.md, "Worktree deletion"). Only the files the Store knows are
// removed — shells.json, the history files, and filestore's .lock, .tmp and
// .corrupt beside them — and then the directory if that left it empty: a
// worktree named "<name>/shells" has this directory as its own data dir.
func DeleteData(dataDir string) error {
	dir := filepath.Join(dataDir, dirName)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", dir, err)
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() || !isStoreFile(e.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	// Fails, harmlessly, when anything else is in it.
	_ = os.Remove(dir)
	return errors.Join(errs...)
}

// isStoreFile: shells.json or a Shell's history, with any of filestore's
// suffixes. A history file is known by its name being a Shell id.
func isStoreFile(name string) bool {
	for {
		trimmed := name
		for _, suffix := range []string{".lock", ".tmp", ".corrupt"} {
			trimmed = strings.TrimSuffix(trimmed, suffix)
		}
		if trimmed == name {
			break
		}
		name = trimmed
	}
	if name == listFile {
		return true
	}
	id, ok := strings.CutSuffix(name, historyExt)
	if !ok {
		return false
	}
	_, err := uuid.Parse(id)
	return err == nil && len(id) == 36
}

// Shell is one Shell: its list entry, its history, and the process under it
// when there is one. Every method takes its lock.
type Shell struct {
	store     *Store
	id        string
	createdAt time.Time

	lock    sync.Mutex
	cwd     string
	spawned bool
	nextSeq int64
	// proc is the process commands go to, nil when there is none.
	proc    *Process
	flusher *Flusher
	// item is the list item the Listener was last told about.
	item    ListItem
	deleted bool
	hist    historyStats

	// saved is what shells.json holds for this Shell; guarded by storeMu.
	saved shellEntry
}

// historyStats is the history file's size, counted once and then kept up to
// date, for the cap.
type historyStats struct {
	known   bool
	records int
	bytes   int64
}

func newShell(st *Store, e shellEntry) *Shell {
	s := &Shell{
		store:     st,
		id:        e.ID,
		createdAt: e.CreatedAt,
		cwd:       e.Cwd,
		spawned:   e.Spawned,
		nextSeq:   e.NextSeq,
		saved:     e,
	}
	s.flusher = NewFlusher(&s.lock, func(c Changes) {
		st.listener.Flushed(s, c)
	})
	return s
}

// ID is the Shell's id.
func (s *Shell) ID() string { return s.id }

// Item is the Shell as the list shows it.
func (s *Shell) Item() ListItem {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.itemLocked()
}

func (s *Shell) itemLocked() ListItem {
	item := ListItem{
		ID:        s.id,
		CreatedAt: s.createdAt,
		Process:   s.liveStateLocked(),
		Cwd:       s.cwd,
	}
	item.Ended = s.endedLocked(item.Process)
	if item.Process == Busy {
		if live := s.proc.Live(); live.Running != nil {
			item.Command = live.Running.Command
		}
	}
	return item
}

// endedLocked: spawned is persisted, so a Shell whose process a Pockode
// restart ended is still told apart from one that never had a process.
func (s *Shell) endedLocked(state State) bool {
	return s.spawned && state == None
}

func (s *Shell) liveStateLocked() State {
	if s.proc == nil || s.proc.Ended() {
		return None
	}
	return s.proc.state
}

// LiveLocked is the Shell's live state. Only from a Listener method or a
// Snapshot function, which hold the lock.
func (s *Shell) LiveLocked() ShellLive {
	live := Live{State: None}
	if s.liveStateLocked() != None {
		live = s.proc.Live()
	}
	return ShellLive{Live: live, Ended: s.endedLocked(live.State), Cwd: s.cwd}
}

// OutputLocked is the running block's kept lines from `from` on, and false
// when no block runs. Only from a Listener method or a Snapshot function.
func (s *Shell) OutputLocked(from int) (RunningOutput, bool) {
	if s.liveStateLocked() == None {
		return RunningOutput{}, false
	}
	return s.proc.Output(from)
}

// Snapshot is everything a subscriber starts from.
type Snapshot struct {
	Item ListItem
	Live ShellLive
	// Output is the running block's, while one runs.
	Output *RunningOutput
	// Records are the newest records, oldest first; HasMore says older ones
	// exist.
	Records []Record
	HasMore bool
}

// Snapshot calls fn with the Shell's state and its newest limit records,
// under the Shell's lock: a subscriber registered inside fn is told every
// change after the snapshot and none before it.
func (s *Shell) Snapshot(limit int, fn func(Snapshot)) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.deleted {
		return ErrNotFound
	}
	records, more, err := s.recordsLocked(0, limit)
	if err != nil {
		return err
	}
	snap := Snapshot{Item: s.itemLocked(), Live: s.LiveLocked(), Records: records, HasMore: more}
	if out, ok := s.OutputLocked(0); ok {
		snap.Output = &out
	}
	fn(snap)
	return nil
}

// FlushAgainLocked asks for one more flush, FlushInterval after this one,
// whether or not anything changes meanwhile: for a subscriber a flush had to
// skip, which is owed what it missed even if the Shell goes quiet. Only from
// Listener.Flushed.
func (s *Shell) FlushAgainLocked() {
	s.flusher.schedule()
}

// Records is up to limit records with a seq below beforeSeq, oldest first,
// and whether older ones exist.
func (s *Shell) Records(beforeSeq int64, limit int) ([]Record, bool, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.deleted {
		return nil, false, ErrNotFound
	}
	return s.recordsLocked(beforeSeq, limit)
}

// recordsLocked: beforeSeq 0 is the newest.
func (s *Shell) recordsLocked(beforeSeq int64, limit int) ([]Record, bool, error) {
	raws, stats, err := filestore.ReadJSONL(s.store.historyPath(s.id), 0)
	if errors.Is(err, os.ErrNotExist) {
		return []Record{}, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read the history of shell %s: %w", s.id, err)
	}
	if stats.Damaged() {
		slog.Warn("skipped damaged lines in a shell's history", "shell", s.id, "corrupted", stats.Corrupted, "oversized", stats.Oversized)
	}
	records := make([]Record, 0, len(raws))
	for _, raw := range raws {
		var r Record
		if err := json.Unmarshal(raw, &r); err != nil {
			slog.Warn("skipped an unreadable shell record", "shell", s.id, "error", err)
			continue
		}
		if beforeSeq > 0 && r.Seq >= beforeSeq {
			break
		}
		records = append(records, r)
	}
	if len(records) <= limit {
		return records, false, nil
	}
	return records[len(records)-limit:], true, nil
}

// Run runs a command (docs/shell.md, "Commands"), starting a process first
// when the Shell has none — in the directory the last one was in, after a
// restart record when one ran before.
func (s *Shell) Run(command string) (runID string, queued bool, err error) {
	if err := ValidateCommand(command); err != nil {
		return "", false, err
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.deleted {
		return "", false, ErrNotFound
	}
	if s.proc == nil || s.proc.Ended() {
		if err := s.startLocked(); err != nil {
			return "", false, err
		}
	}
	return s.proc.Run(command)
}

func (s *Shell) startLocked() error {
	if err := s.store.allowed(); err != nil {
		return err
	}
	integration, err := s.store.cfg.Integration()
	if err != nil {
		return err
	}
	dir, missing := s.cwd, false
	if info, err := os.Stat(dir); dir == "" || err != nil || !info.IsDir() {
		dir, missing = s.store.cfg.WorkDir, dir != s.store.cfg.WorkDir
	}
	obs := &processObserver{s: s}
	p, err := Start(Options{Dir: dir, Integration: integration, Lock: &s.lock, Observer: obs})
	if err != nil {
		return err
	}
	// Before the process can call obs: its goroutines wait for this lock.
	obs.p = p
	s.proc = p
	s.store.track(p, s)
	if s.spawned {
		s.writeLogged(Record{Type: RecordRestart, At: time.Now(), Cwd: dir, CwdMissing: missing})
	} else {
		s.spawned = true
		s.saveLogged()
	}
	s.liveChangedLocked()
	return nil
}

// Input writes text and Enter to the running command. Never logged or kept.
func (s *Shell) Input(text string) error {
	if err := ValidateInput(text); err != nil {
		return err
	}
	return s.withProcess(func(p *Process) error { return p.Input(text) })
}

// Control sends Ctrl-C or Ctrl-D.
func (s *Shell) Control(key Control) error {
	if key != Interrupt && key != EOF {
		return invalidError("unknown control key")
	}
	return s.withProcess(func(p *Process) error { return p.Control(key) })
}

// Kill sends SIGKILL to the running command's process group.
func (s *Shell) Kill() error {
	return s.withProcess((*Process).Kill)
}

func (s *Shell) withProcess(f func(*Process) error) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.deleted {
		return ErrNotFound
	}
	if s.proc == nil {
		return ErrNotRunning
	}
	err := f(s.proc)
	if errors.Is(err, ErrEnded) {
		return ErrNotRunning
	}
	return err
}

// Clear rewrites the history as a single cleared record. A running or
// queued block is not affected: it is written after it.
func (s *Shell) Clear() error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.deleted {
		return ErrNotFound
	}
	if err := s.store.refused(); err != nil {
		return err
	}
	r := Record{Type: RecordCleared, Seq: s.nextSeq, At: time.Now()}
	s.nextSeq++
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	// WriteFileAtomic would make a missing directory 0755.
	if err := fsperm.RestrictDir(s.store.dir); err != nil {
		return fmt.Errorf("create %s: %w", s.store.dir, err)
	}
	if err := filestore.WriteFileAtomic(s.store.historyPath(s.id), data, 0600); err != nil {
		return fmt.Errorf("clear the history of shell %s: %w", s.id, err)
	}
	s.hist = historyStats{known: true, records: 1, bytes: int64(len(data))}
	err = s.saveLocked()
	s.recordWrittenLocked(r)
	return err
}

// writeLogged writes a record. Its failure is logged, not returned: a
// record is written when something happened, and the record still goes to
// the subscribers.
func (s *Shell) writeLogged(r Record) {
	r.Seq = s.nextSeq
	s.nextSeq++
	if err := s.appendLocked(r); err != nil {
		slog.Error("failed to write a shell record", "shell", s.id, "type", r.Type, "error", err)
	}
	s.saveLogged()
	s.recordWrittenLocked(r)
}

func (s *Shell) recordWrittenLocked(r Record) {
	if s.deleted {
		return
	}
	s.store.listener.RecordWritten(s, r)
	s.flusher.MarkRecord()
}

func (s *Shell) appendLocked(r Record) error {
	if s.store.isClosed() {
		return ErrClosed
	}
	path := s.store.historyPath(s.id)
	if !s.hist.known {
		if err := s.countHistoryLocked(); err != nil {
			return err
		}
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := filestore.AppendJSONL(path, r); err != nil {
		return err
	}
	s.hist.records++
	s.hist.bytes += int64(len(data)) + 1
	if s.hist.records > maxRecords || s.hist.bytes > maxHistoryBytes {
		return s.trimLocked()
	}
	return nil
}

// countHistoryLocked counts the history file's records and bytes, creating
// it owner-only if it is missing.
func (s *Shell) countHistoryLocked() error {
	path := s.store.historyPath(s.id)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := s.store.createHistoryLocked(s.id); err != nil {
			return err
		}
		s.hist = historyStats{known: true}
		return nil
	}
	if err != nil {
		return err
	}
	raws, _, err := filestore.ReadJSONL(path, 0)
	if err != nil {
		return err
	}
	s.hist = historyStats{known: true, records: len(raws), bytes: info.Size()}
	return nil
}

// trimLocked rewrites the history without its oldest records, down to
// trimRecords and trimHistoryBytes.
func (s *Shell) trimLocked() error {
	path := s.store.historyPath(s.id)
	raws, _, err := filestore.ReadJSONL(path, 0)
	if err != nil {
		return err
	}
	var size int64
	for _, raw := range raws {
		size += int64(len(raw)) + 1
	}
	for len(raws) > 0 && (len(raws) > trimRecords || size > trimHistoryBytes) {
		size -= int64(len(raws[0])) + 1
		raws = raws[1:]
	}
	var buf bytes.Buffer
	for _, raw := range raws {
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := filestore.WriteFileAtomic(path, buf.Bytes(), 0600); err != nil {
		return fmt.Errorf("cap the history: %w", err)
	}
	s.hist = historyStats{known: true, records: len(raws), bytes: size}
	return nil
}

// saveLocked writes the Shell's entry in shells.json, if it changed.
func (s *Shell) saveLocked() error {
	if s.deleted {
		return nil
	}
	st := s.store
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	e := s.saved
	e.Cwd, e.Spawned, e.NextSeq = s.cwd, s.spawned, s.nextSeq
	if e == s.saved {
		return nil
	}
	prev := s.saved
	s.saved = e
	if err := st.writeListLocked(); err != nil {
		s.saved = prev
		return err
	}
	return nil
}

func (s *Shell) saveLogged() {
	if err := s.saveLocked(); err != nil {
		slog.Error("failed to write shells.json", "shell", s.id, "error", err)
	}
}

// liveChangedLocked marks the live state for the next flush, and tells the
// list when its item changed.
func (s *Shell) liveChangedLocked() {
	if s.deleted {
		return
	}
	s.flusher.MarkLive()
	if item := s.itemLocked(); item != s.item {
		s.item = item
		s.store.listener.ListChanged(ListUpdate, item)
	}
}

// processObserver is a Shell's Observer of one of its processes.
type processObserver struct {
	s *Shell
	p *Process
}

func (o *processObserver) LiveChanged() { o.s.liveChangedLocked() }

func (o *processObserver) OutputChanged(runID string, from int) {
	if !o.s.deleted {
		o.s.flusher.MarkOutput(runID, from)
	}
}

func (o *processObserver) CwdChanged(dir string) {
	o.s.cwd = dir
	o.s.saveLogged()
	// The live state's cwd and the list item's.
	o.s.liveChangedLocked()
}

func (o *processObserver) BlockEnded(b Block) {
	o.s.writeLogged(blockRecord(b))
}

func (o *processObserver) StartFailed(f StartFailure) {
	o.s.writeLogged(Record{Type: RecordStartFailed, At: f.At, Reason: f.Reason, ExitCode: f.ExitCode, Output: f.Output})
}

func (o *processObserver) Exited() {
	s := o.s
	if s.proc == o.p {
		s.proc = nil
	}
	s.liveChangedLocked()
}
