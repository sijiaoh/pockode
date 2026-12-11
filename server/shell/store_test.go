//go:build !windows

package shell

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// listenerLog is a Listener that keeps what it heard.
type listenerLog struct {
	mu      sync.Mutex
	events  []string // "create none", "update none ended", "record block", "deleted", ...
	records []Record
	items   []ListItem
}

func (l *listenerLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *listenerLog) ListChanged(op ListOp, item ListItem) {
	l.mu.Lock()
	l.items = append(l.items, item)
	l.mu.Unlock()
	event := string(op) + " " + string(item.Process)
	if item.Ended {
		event += " ended"
	}
	l.add(event)
}

func (l *listenerLog) RecordWritten(_ *Shell, r Record) {
	l.mu.Lock()
	l.records = append(l.records, r)
	l.mu.Unlock()
	l.add("record " + string(r.Type) + " " + string(r.Outcome))
}

func (l *listenerLog) Flushed(*Shell, Changes) {}
func (l *listenerLog) Deleted(*Shell)          { l.add("deleted") }

func (l *listenerLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

type storeEnv struct {
	t        *testing.T
	cfg      Config
	ended    atomic.Int32
	deleting atomic.Bool
}

// newStoreEnv is a worktree for a Store: a data dir, a work dir, and a shell
// (bash) with a HOME of its own.
func newStoreEnv(t *testing.T) *storeEnv {
	t.Helper()
	path, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", path)
	integration, err := WriteIntegration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := &storeEnv{t: t}
	env.cfg = Config{
		DataDir:     t.TempDir(),
		WorkDir:     workDir,
		Integration: func() (string, error) { return integration, nil },
		Allowed: func() error {
			if env.deleting.Load() {
				return ErrWorktreeDeleting
			}
			return nil
		},
		OnProcessEnd: func() { env.ended.Add(1) },
	}
	return env
}

func (env *storeEnv) open() (*Store, *listenerLog) {
	env.t.Helper()
	st := Open(env.cfg)
	log := &listenerLog{}
	st.SetListener(log)
	env.t.Cleanup(func() { st.Close()() })
	return st, log
}

func (env *storeEnv) create(st *Store) *Shell {
	env.t.Helper()
	s, err := st.Create()
	if err != nil {
		env.t.Fatalf("Create: %v", err)
	}
	return s
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func records(t *testing.T, s *Shell) []Record {
	t.Helper()
	rs, _, err := s.Records(0, 1000)
	if err != nil {
		t.Fatalf("Records: %v", err)
	}
	return rs
}

// waitRecord waits for the record of runID to be written, and returns it.
func waitRecord(t *testing.T, s *Shell, runID string) Record {
	t.Helper()
	var found Record
	eventually(t, "the record of "+runID, func() bool {
		for _, r := range records(t, s) {
			if r.RunID == runID {
				found = r
				return true
			}
		}
		return false
	})
	return found
}

func run(t *testing.T, s *Shell, command string) string {
	t.Helper()
	id, _, err := s.Run(command)
	if err != nil {
		t.Fatalf("Run(%q): %v", command, err)
	}
	return id
}

func process(s *Shell) State {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.LiveLocked().State
}

func TestStoreListsShells(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	one, two := env.create(st), env.create(st)
	if err := st.Delete(one.ID()); err != nil {
		t.Fatal(err)
	}
	three := env.create(st)
	var ids []string
	for _, item := range st.List() {
		ids = append(ids, item.ID)
	}
	if want := []string{two.ID(), three.ID()}; !slices.Equal(ids, want) {
		t.Errorf("list = %v, want %v (oldest first)", ids, want)
	}
	if item := three.Item(); item.Process != None || item.Ended || item.Cwd != env.cfg.WorkDir {
		t.Errorf("a new Shell = %+v, want no process, not ended, in the worktree root", item)
	}
	if _, err := st.Get(one.ID()); !errors.Is(err, ErrNotFound) || !errors.Is(err, ErrInvalid) {
		t.Errorf("Get of a deleted Shell = %v, want ErrNotFound (InvalidParams)", err)
	}
}

func TestStoreFilesAreOwnerOnly(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	waitRecord(t, s, run(t, s, "echo hi"))

	dir := filepath.Join(env.cfg.DataDir, dirName)
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0700 {
		t.Errorf("shells/ mode = %o, want 0700", perm)
	}
	for _, name := range []string{listFile, s.ID() + historyExt} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Errorf("%s mode = %o, want 0600", name, perm)
		}
	}
}

// What a restart of Pockode finds: the Shells, where each was, and its
// history; no process.
func TestStoreReopens(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	sub := filepath.Join(env.cfg.WorkDir, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	r := waitRecord(t, s, run(t, s, "cd sub && echo hi"))
	if r.Type != RecordBlock || r.Outcome != OutcomeExited || r.Seq != 1 || r.EndCwd != sub {
		t.Fatalf("block record = %+v", r)
	}
	st.Close()()

	st2, _ := env.open()
	list := st2.List()
	if len(list) != 1 || list[0].ID != s.ID() || list[0].Process != None {
		t.Fatalf("list after reopening = %+v", list)
	}
	s2, _ := st2.Get(s.ID())
	if cwd := live(s2).Cwd; cwd != sub {
		t.Errorf("cwd after reopening = %q, want %q", cwd, sub)
	}
	if rs := records(t, s2); len(rs) != 1 || rs[0].RunID != r.RunID {
		t.Errorf("records after reopening = %+v", rs)
	}
	if err := s2.Clear(); err != nil {
		t.Fatal(err)
	}
	if rs := records(t, s2); len(rs) != 1 || rs[0].Seq != 2 {
		t.Errorf("seq after reopening = %+v, want the next one", rs)
	}
}

func live(s *Shell) ShellLive {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.LiveLocked()
}

// Ended is live state: true once a process ran and none runs, for every way
// one ends — exit, a Pockode stop — and across a restart of Pockode, and
// never for a Shell that never ran one.
func TestStoreTellsAnEndedProcessFromNone(t *testing.T) {
	env := newStoreEnv(t)
	st, log := env.open()
	s, never := env.create(st), env.create(st)
	if live(s).Ended || s.Item().Ended {
		t.Fatal("a new Shell is ended")
	}

	waitRecord(t, s, run(t, s, "true"))
	if live(s).Ended {
		t.Error("ended while its process runs")
	}
	waitRecord(t, s, run(t, s, "exit"))
	eventually(t, "the process to end", func() bool { return process(s) == None })
	if !live(s).Ended || !s.Item().Ended {
		t.Errorf("after exit: live %+v, item %+v; want ended", live(s), s.Item())
	}
	if events := log.snapshot(); !slices.Contains(events, "update none ended") {
		t.Errorf("the list was never told the Shell ended: %q", events)
	}

	waitRecord(t, s, run(t, s, "true"))
	if live(s).Ended {
		t.Error("still ended after the next command started a new shell")
	}

	// An idle Shell whose process a Pockode stop ended.
	st.Close()()
	st2, _ := env.open()
	s2, _ := st2.Get(s.ID())
	never2, _ := st2.Get(never.ID())
	if !live(s2).Ended || !s2.Item().Ended {
		t.Errorf("after reopening: live %+v, item %+v; want ended", live(s2), s2.Item())
	}
	if live(never2).Ended || never2.Item().Ended {
		t.Error("a Shell that never ran a process is ended after reopening")
	}
}

// The list item carries the cwd, which the UI names an idle Shell by, and is
// updated when it changes.
func TestStoreListItemFollowsTheCwd(t *testing.T) {
	env := newStoreEnv(t)
	st, log := env.open()
	s := env.create(st)
	sub := filepath.Join(env.cfg.WorkDir, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	waitRecord(t, s, run(t, s, "cd sub"))
	eventually(t, "the list to be told the cwd", func() bool {
		log.mu.Lock()
		defer log.mu.Unlock()
		for _, item := range log.items {
			if item.Cwd == sub {
				return true
			}
		}
		return false
	})
	if item := s.Item(); item.Cwd != sub {
		t.Errorf("item cwd = %q, want %q", item.Cwd, sub)
	}
}

// A record appended and shells.json not rewritten (a crash between the two)
// must not have its seq handed out again.
func TestStoreSeqSurvivesACrashBetweenTheTwoWrites(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	st.Close()()

	line, _ := json.Marshal(Record{Type: RecordCleared, Seq: 7, At: time.Now()})
	f, err := os.OpenFile(filepath.Join(env.cfg.DataDir, dirName, s.ID()+historyExt), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Write(append(line, '\n'))
	f.Close()

	st2, _ := env.open()
	s2, _ := st2.Get(s.ID())
	if err := s2.Clear(); err != nil {
		t.Fatal(err)
	}
	if rs := records(t, s2); rs[0].Seq != 8 {
		t.Errorf("seq = %d, want 8", rs[0].Seq)
	}
}

// The next command after the process ended starts a new one where the last
// was, after a restart record; the worktree root when that is gone.
func TestStoreRestartsAfterTheProcessEnded(t *testing.T) {
	env := newStoreEnv(t)
	st, log := env.open()
	s := env.create(st)
	gone := filepath.Join(env.cfg.WorkDir, "gone")
	kept := filepath.Join(env.cfg.WorkDir, "kept")
	for _, d := range []string{gone, kept} {
		if err := os.Mkdir(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	waitRecord(t, s, run(t, s, "cd kept"))
	exit := waitRecord(t, s, run(t, s, "exit"))
	if exit.Outcome != OutcomeShellExited {
		t.Fatalf("exit = %+v", exit)
	}
	eventually(t, "the process to end", func() bool { return process(s) == None && env.ended.Load() == 1 })
	if st.ProcessCount() != 0 {
		t.Errorf("ProcessCount = %d after the process ended", st.ProcessCount())
	}

	echo := waitRecord(t, s, run(t, s, "pwd"))
	rs := records(t, s)
	restart := rs[len(rs)-2]
	if restart.Type != RecordRestart || restart.Cwd != kept || restart.CwdMissing || echo.Output[0] != kept {
		t.Errorf("restart = %+v, then %+v; want a restart in %s", restart, echo, kept)
	}

	waitRecord(t, s, run(t, s, "cd ../gone"))
	waitRecord(t, s, run(t, s, "exit"))
	eventually(t, "the process to end", func() bool { return process(s) == None })
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	waitRecord(t, s, run(t, s, "pwd"))
	rs = records(t, s)
	restart = rs[len(rs)-2]
	if restart.Type != RecordRestart || restart.Cwd != env.cfg.WorkDir || !restart.CwdMissing {
		t.Errorf("restart = %+v, want the worktree root with cwd_missing", restart)
	}

	// The list follows the process: none, then busy with the command.
	events := strings.Join(log.snapshot(), "\n")
	for _, want := range []string{"update starting", "update busy", "update none ended"} {
		if !strings.Contains(events, want) {
			t.Errorf("the list was never told %q:\n%s", want, events)
		}
	}
}

func TestStoreCountsBusyShells(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	a, b := env.create(st), env.create(st)
	run(t, a, "sleep 30")
	waitRecord(t, b, run(t, b, "true"))
	eventually(t, "a busy and b ready", func() bool { return process(a) == Busy && process(b) == Ready })
	if n := st.BusyCount(); n != 1 {
		t.Errorf("BusyCount = %d, want 1", n)
	}
	if n := st.ProcessCount(); n != 2 {
		t.Errorf("ProcessCount = %d, want 2", n)
	}
	if item := a.Item(); item.Command != "sleep 30" {
		t.Errorf("list item = %+v, want the running command", item)
	}
}

func TestStoreDeleteStopsTheProcess(t *testing.T) {
	env := newStoreEnv(t)
	st, log := env.open()
	s := env.create(st)
	runID := run(t, s, "sleep 30")
	eventually(t, "busy", func() bool { return process(s) == Busy })

	if err := st.Delete(s.ID()); err != nil {
		t.Fatal(err)
	}
	events := log.snapshot()
	stopped := slices.Index(events, "record block stopped")
	deleted := slices.Index(events, "delete none ended")
	if stopped < 0 || deleted < stopped || events[len(events)-1] != "deleted" {
		t.Errorf("events %q, want the stopped record, then the deletion", events)
	}
	log.mu.Lock()
	last := log.records[len(log.records)-1]
	log.mu.Unlock()
	if last.RunID != runID {
		t.Errorf("the last record %+v is not the running block's", last)
	}
	if _, err := os.Stat(filepath.Join(env.cfg.DataDir, dirName, s.ID()+historyExt)); !os.IsNotExist(err) {
		t.Errorf("the history file is still there: %v", err)
	}
	if _, _, err := s.Run("true"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Run on a deleted Shell = %v, want ErrNotFound", err)
	}
	eventually(t, "the process to be reaped", func() bool { return st.ProcessCount() == 0 })
}

func TestStoreRefusesWhileTheWorktreeIsDeleted(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	env.deleting.Store(true)
	if _, err := st.Create(); !errors.Is(err, ErrWorktreeDeleting) {
		t.Errorf("Create = %v, want ErrWorktreeDeleting", err)
	}
	if _, _, err := s.Run("true"); !errors.Is(err, ErrWorktreeDeleting) {
		t.Errorf("Run = %v, want ErrWorktreeDeleting", err)
	}
	env.deleting.Store(false)
	waitRecord(t, s, run(t, s, "true"))
}

func TestStoreStopProcessesAndClose(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	runID := run(t, s, "sleep 30")
	eventually(t, "busy", func() bool { return process(s) == Busy })

	st.StopProcesses()()
	if r := waitRecord(t, s, runID); r.Outcome != OutcomeStopped {
		t.Errorf("record = %+v, want stopped", r)
	}
	if st.ProcessCount() != 0 || process(s) != None {
		t.Errorf("after the wait: ProcessCount %d, process %q", st.ProcessCount(), process(s))
	}
	// Stopped, not closed: the next command starts a process again.
	waitRecord(t, s, run(t, s, "true"))

	st.Close()()
	if _, _, err := s.Run("true"); !errors.Is(err, ErrClosed) {
		t.Errorf("Run after Close = %v, want ErrClosed", err)
	}
	if _, err := st.Create(); !errors.Is(err, ErrClosed) {
		t.Errorf("Create after Close = %v, want ErrClosed", err)
	}
}

func TestStoreClear(t *testing.T) {
	env := newStoreEnv(t)
	st, log := env.open()
	s := env.create(st)
	waitRecord(t, s, run(t, s, "echo secret"))
	running := run(t, s, "sleep 1; echo after")
	eventually(t, "busy", func() bool { return process(s) == Busy })

	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(env.cfg.DataDir, dirName, s.ID()+historyExt))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret") {
		t.Errorf("the history still holds what was cleared: %s", data)
	}
	// The running block is written after the cleared record.
	r := waitRecord(t, s, running)
	rs := records(t, s)
	if len(rs) != 2 || rs[0].Type != RecordCleared || rs[0].Seq != 2 || rs[1].Seq != 3 || r.Output[0] != "after" {
		t.Errorf("records = %+v", rs)
	}
	if !slices.Contains(log.snapshot(), "record cleared ") {
		t.Errorf("the cleared record was not told: %v", log.snapshot())
	}
}

func TestStoreCapsTheHistory(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	s.lock.Lock()
	for i := 0; i < maxRecords+1; i++ {
		s.writeLogged(Record{Type: RecordCleared, At: time.Now()})
	}
	s.lock.Unlock()
	rs := records(t, s)
	if len(rs) != trimRecords || rs[0].Seq != maxRecords+1-trimRecords+1 || rs[len(rs)-1].Seq != maxRecords+1 {
		t.Errorf("after %d records: %d kept, seq %d..%d", maxRecords+1, len(rs), rs[0].Seq, rs[len(rs)-1].Seq)
	}

	// By size: a few large records.
	big := strings.Repeat("x", 1<<20)
	s.lock.Lock()
	for i := 0; i < 17; i++ {
		s.writeLogged(Record{Type: RecordBlock, RunID: "r", Output: []string{big}})
	}
	s.lock.Unlock()
	info, err := os.Stat(filepath.Join(env.cfg.DataDir, dirName, s.ID()+historyExt))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > trimHistoryBytes+(1<<20)+1024 || info.Size() > maxHistoryBytes {
		t.Errorf("history is %d bytes after the size cap", info.Size())
	}
}

func TestStoreSnapshotAndPages(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	for i := 0; i < 5; i++ {
		if err := s.Clear(); err != nil {
			t.Fatal(err)
		}
	}
	// Clear leaves one record; append four more by hand.
	s.lock.Lock()
	for i := 0; i < 4; i++ {
		s.writeLogged(Record{Type: RecordRestart, At: time.Now()})
	}
	s.lock.Unlock()

	var snap Snapshot
	if err := s.Snapshot(3, func(sn Snapshot) { snap = sn }); err != nil {
		t.Fatal(err)
	}
	if len(snap.Records) != 3 || snap.Records[0].Seq != 7 || !snap.HasMore || snap.Live.State != None || snap.Output != nil {
		t.Errorf("snapshot = %+v", snap)
	}
	page, more, err := s.Records(7, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || page[0].Seq != 5 || page[1].Seq != 6 || more {
		t.Errorf("page before 7 = %+v, more %v", page, more)
	}
}

func TestDeleteDataRemovesOnlyTheStoresFiles(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	waitRecord(t, s, run(t, s, "true"))
	st.Close()()

	dir := filepath.Join(env.cfg.DataDir, dirName)
	for _, name := range []string{s.ID() + historyExt + ".tmp", listFile + ".corrupt", "other.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A nested worktree's data dir can be this directory.
	if err := os.Mkdir(filepath.Join(dir, "sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := DeleteData(env.cfg.DataDir); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if want := []string{"other.txt", "sessions"}; !slices.Equal(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}

	os.Remove(filepath.Join(dir, "other.txt"))
	os.Remove(filepath.Join(dir, "sessions"))
	if err := DeleteData(env.cfg.DataDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("an emptied shells/ was kept: %v", err)
	}
}

// A Shell deleted while its command ignores the hangup is still being
// stopped for its grace period, and a stop of the Store waits for it.
func TestStoreStopWaitsForADeletedShellsProcess(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	run(t, s, `trap "" HUP; echo armed; sleep 30`)
	eventually(t, "the trap", func() bool {
		var armed bool
		s.Snapshot(0, func(sn Snapshot) { armed = sn.Output != nil && slices.Contains(sn.Output.Lines, "armed") })
		return armed
	})
	if err := st.Delete(s.ID()); err != nil {
		t.Fatal(err)
	}
	if st.ProcessCount() != 1 {
		t.Errorf("ProcessCount = %d right after the deletion, want the process still being stopped", st.ProcessCount())
	}
	start := time.Now()
	st.StopProcesses()()
	if elapsed := time.Since(start); elapsed < time.Second {
		t.Errorf("the stop returned after %s, before the deleted Shell's grace was over", elapsed)
	}
	eventually(t, "the count", func() bool { return st.ProcessCount() == 0 && env.ended.Load() == 1 })
}

// Once closed, a Store writes nothing: the worktree's data may be deleted
// next, and must not come back.
func TestStoreClosedWritesNothing(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	s := env.create(st)
	st.Close()()
	if err := DeleteData(env.cfg.DataDir); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(); !errors.Is(err, ErrClosed) {
		t.Errorf("Clear = %v, want ErrClosed", err)
	}
	if err := st.Delete(s.ID()); !errors.Is(err, ErrClosed) {
		t.Errorf("Delete = %v, want ErrClosed", err)
	}
	s.lock.Lock()
	s.cwd = "/elsewhere"
	s.saveLogged()
	s.writeLogged(Record{Type: RecordCleared, At: time.Now()})
	s.lock.Unlock()
	if _, err := os.Stat(filepath.Join(env.cfg.DataDir, dirName)); !os.IsNotExist(err) {
		t.Errorf("a closed Store wrote its directory back: %v", err)
	}
}

// A shells.json that cannot be read leaves the Shells unavailable, and is
// not written over.
func TestStoreUnreadableList(t *testing.T) {
	env := newStoreEnv(t)
	st, _ := env.open()
	env.create(st)
	st.Close()()
	list := filepath.Join(env.cfg.DataDir, dirName, listFile)
	if err := os.Chmod(list, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(list, 0600) })
	if f, err := os.Open(list); err == nil {
		f.Close()
		t.Skip("running as a user every file is readable to")
	}

	st2 := Open(env.cfg)
	if st2.Unavailable() == nil {
		t.Error("Unavailable = nil, want the read error")
	}
	if items := st2.List(); len(items) != 0 {
		t.Errorf("List = %+v, want none", items)
	}
	if _, err := st2.Create(); err == nil || errors.Is(err, ErrClosed) {
		t.Errorf("Create = %v, want the read error", err)
	}
}

// A worktree being deleted closes its Store as well; a create or a run that
// arrives then is told the deletion, not the closing it caused.
func TestStoreClosedByADeletionSaysSo(t *testing.T) {
	dir := t.TempDir()
	st := Open(Config{DataDir: dir, WorkDir: dir, Allowed: func() error { return ErrWorktreeDeleting }})
	st.Close()()
	if _, err := st.Create(); !errors.Is(err, ErrWorktreeDeleting) {
		t.Errorf("Create = %v, want ErrWorktreeDeleting", err)
	}
}
