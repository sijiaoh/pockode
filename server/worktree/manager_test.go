package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/process"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
	"github.com/pockode/server/watch"
	"github.com/pockode/server/work"
)

// Deleting a worktree must not destroy the conversations that happened in it.
// A work usually runs in a worktree of its own and that worktree is cleaned up
// once the work is done, so removing the data here threw away the record of the
// work as part of tidying up after it.
func TestForceShutdown_KeepsSessionData(t *testing.T) {
	dataDir := t.TempDir()
	m := &Manager{dataDir: dataDir, worktrees: make(map[string]*Worktree)}
	createSessionIn(t, m, "feature-1", "sess-1")

	m.ForceShutdown("feature-1")

	reader, err := m.SessionReader("feature-1")
	if err != nil {
		t.Fatalf("SessionReader: %v", err)
	}
	sessions, err := reader.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(sessions) != 1 || sessions[0].ID != "sess-1" {
		t.Errorf("sessions after deleting the worktree = %+v, want the one that was there", sessions)
	}
}

// stubWorkSource answers which work item a session runs, which is all the
// session list reads from the work layer.
type stubWorkSource struct{ works []work.Work }

func (s *stubWorkSource) List() ([]work.Work, error) { return s.works, nil }

func (s *stubWorkSource) WatchedBy(sessionID string) ([]work.Work, error) {
	return work.WatchedBySession(s.works)[sessionID], nil
}

func (s *stubWorkSource) FindBySessionID(sessionID string) (work.Work, bool, error) {
	for _, w := range s.works {
		if w.SessionID == sessionID {
			return w, true, nil
		}
	}
	return work.Work{}, false, nil
}

type capturingNotifier struct {
	mu    sync.Mutex
	count int
}

func (n *capturingNotifier) Notify(context.Context, watch.Notification) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.count++
	return nil
}

func (n *capturingNotifier) calls() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.count
}

// A session names the work item it runs — on its list row and on its detail —
// so the worktree that work lives in has to hear when the relation changes. The
// manager is what routes it there, and it is the only thing that knows which
// worktrees exist.
func TestOnWorkChange_ReachesTheSessionWatchersOfTheWorksWorktree(t *testing.T) {
	dataDir := t.TempDir()
	sessionStore, err := session.NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("session.NewFileStore: %v", err)
	}
	if _, err := sessionStore.Create(context.Background(), "sess-1", session.CreateSpec{}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	item := work.Work{ID: "work-1", SessionID: "sess-1", Worktree: "feature-1"}
	works := &stubWorkSource{works: []work.Work{item}}
	listWatcher := watch.NewSessionListWatcher(sessionStore, works)
	listWatcher.Start()
	defer listWatcher.Stop()
	detailWatcher := watch.NewSessionDetailWatcher(sessionStore, works)
	detailWatcher.Start()
	defer detailWatcher.Stop()

	m := &Manager{
		worktrees: map[string]*Worktree{
			"feature-1": {
				Name:                 "feature-1",
				SessionStore:         sessionStore,
				SessionListWatcher:   listWatcher,
				SessionDetailWatcher: detailWatcher,
			},
		},
	}

	listNotifier := &capturingNotifier{}
	if _, err := listWatcher.Subscribe("client-1", listNotifier, watch.SessionListFilter{}); err != nil {
		t.Fatalf("subscribe to the list: %v", err)
	}
	detailNotifier := &capturingNotifier{}
	if _, err := detailWatcher.Subscribe("client-2", "sess-1", detailNotifier); err != nil {
		t.Fatalf("subscribe to the detail: %v", err)
	}

	// A work in a worktree nobody has loaded reaches nobody; the event that
	// follows is what proves the first one was handled and dropped.
	m.OnWorkChange(work.ChangeEvent{
		Op:   work.OperationUpdate,
		Work: work.Work{ID: "work-2", SessionID: "sess-1", Worktree: "feature-2"},
	})
	m.OnWorkChange(work.ChangeEvent{Op: work.OperationUpdate, Work: item})

	deadline := time.Now().Add(2 * time.Second)
	for listNotifier.calls() == 0 || detailNotifier.calls() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the work's own worktree was never notified: list %d, detail %d",
				listNotifier.calls(), detailNotifier.calls())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := listNotifier.calls(); got != 1 {
		t.Errorf("notified the list %d times, want once — a work belongs to one worktree", got)
	}
	if got := detailNotifier.calls(); got != 1 {
		t.Errorf("notified the detail %d times, want once — a work belongs to one worktree", got)
	}
}

// A chat may watch a story running in a worktree of its own, and its row counts
// that story — so the change has to reach the watcher's worktree as well as the
// story's, including when the story's worktree is not loaded at all.
func TestOnWorkChange_ReachesTheWatchersWorktree(t *testing.T) {
	sessionStore, err := session.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("session.NewFileStore: %v", err)
	}
	if _, err := sessionStore.Create(context.Background(), "sess-chat", session.CreateSpec{}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	story := work.Work{
		ID: "story-1", Status: work.StatusActive, SessionID: "sess-story", Worktree: "feature-1",
		Watcher: &work.Watcher{SessionID: "sess-chat"},
	}
	listWatcher := watch.NewSessionListWatcher(sessionStore, &stubWorkSource{works: []work.Work{story}})
	listWatcher.Start()
	defer listWatcher.Stop()

	m := &Manager{
		worktrees: map[string]*Worktree{
			"": {SessionStore: sessionStore, SessionListWatcher: listWatcher, SessionDetailWatcher: watch.NewSessionDetailWatcher(sessionStore, nil)},
		},
	}
	listNotifier := &capturingNotifier{}
	if _, err := listWatcher.Subscribe("client-1", listNotifier, watch.SessionListFilter{}); err != nil {
		t.Fatalf("subscribe to the list: %v", err)
	}

	m.OnWorkChange(work.ChangeEvent{Op: work.OperationUpdate, Work: story})

	deadline := time.Now().Add(2 * time.Second)
	for listNotifier.calls() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the watcher's worktree was never notified")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// createSessionIn records a session in the on-disk index of the given worktree,
// the way a real session start does.
func createSessionIn(t *testing.T, m *Manager, worktree, sessionID string) {
	t.Helper()
	store, err := session.NewFileStore(m.dataDirFor(worktree))
	if err != nil {
		t.Fatalf("session store for worktree %q: %v", worktree, err)
	}
	if _, err := store.Create(context.Background(), sessionID, session.CreateSpec{}); err != nil {
		t.Fatalf("create session %s: %v", sessionID, err)
	}
}

// Sessions are stored per worktree, so anything holding a bare session id — an
// MCP caller's identity, a record keyed by session — can only reach the store
// that owns it through this.
func TestResolveSessionWorktree(t *testing.T) {
	repo := initGitRepo(t)
	dataDir := t.TempDir()
	registry := NewRegistry(repo, dataDir)
	if _, _, err := registry.EnsureWorktree("feature-x"); err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}

	m := &Manager{registry: registry, dataDir: dataDir, worktrees: make(map[string]*Worktree)}
	createSessionIn(t, m, "", "main-session")
	createSessionIn(t, m, "feature-x", "feature-session")

	for sessionID, want := range map[string]string{"main-session": "", "feature-session": "feature-x"} {
		got, err := m.ResolveSessionWorktree(sessionID)
		if err != nil {
			t.Fatalf("ResolveSessionWorktree(%q): %v", sessionID, err)
		}
		if got != want {
			t.Errorf("ResolveSessionWorktree(%q) = %q, want %q", sessionID, got, want)
		}
	}

	if _, err := m.ResolveSessionWorktree("no-such-session"); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("unknown session: err = %v, want ErrSessionNotFound", err)
	}
	// An empty id belongs to nobody; it must not resolve to the main worktree.
	if _, err := m.ResolveSessionWorktree(""); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("empty session id: err = %v, want ErrSessionNotFound", err)
	}
}

// An upload or a fetch names a worktree and a session over HTTP, so both names
// are vouched for here before either becomes a path. Only an upload needs the
// worktree to still exist.
func TestAttachmentDataDir(t *testing.T) {
	repo := initGitRepo(t)
	dataDir := t.TempDir()
	registry := NewRegistry(repo, dataDir)
	if _, _, err := registry.EnsureWorktree("feature-x"); err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}

	// The main worktree is loaded and answers from its live store; feature-x is
	// not, and answers from its index on disk.
	mainStore, err := session.NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("session.NewFileStore: %v", err)
	}
	if _, err := mainStore.Create(context.Background(), "main-session", session.CreateSpec{}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	m := &Manager{
		registry:  registry,
		dataDir:   dataDir,
		worktrees: map[string]*Worktree{"": {SessionStore: mainStore}},
	}
	createSessionIn(t, m, "feature-x", "feature-session")
	// A deleted worktree keeps its sessions readable, but none can take a file.
	createSessionIn(t, m, "gone", "gone-session")

	featureDir := filepath.Join(dataDir, "worktrees", "feature-x")
	goneDir := filepath.Join(dataDir, "worktrees", "gone")
	tests := []struct {
		name      string
		worktree  string
		sessionID string
		// wantDir is the answer from whichever method has no error to give.
		wantDir       string
		wantUploadErr error
		wantStoredErr error
	}{
		{"loaded worktree", "", "main-session", dataDir, nil, nil},
		{"unloaded worktree", "feature-x", "feature-session", featureDir, nil, nil},
		{"unknown worktree", "no-such-worktree", "feature-session", "", ErrWorktreeNotFound, ErrSessionNotFound},
		{"deleted worktree", "gone", "gone-session", goneDir, ErrWorktreeNotFound, nil},
		{"name that is not a directory name", "../gone", "gone-session", "", ErrWorktreeNotFound, ErrWorktreeNotFound},
		{"session of another worktree", "feature-x", "main-session", "", ErrSessionNotFound, ErrSessionNotFound},
		{"unknown session", "feature-x", "no-such-session", "", ErrSessionNotFound, ErrSessionNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := func(method string, got string, err, wantErr error) {
				t.Helper()
				if wantErr != nil {
					if !errors.Is(err, wantErr) {
						t.Errorf("%s: err = %v, want %v", method, err, wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("%s: %v", method, err)
				}
				if got != tt.wantDir {
					t.Errorf("%s: dir = %q, want %q", method, got, tt.wantDir)
				}
			}
			got, err := m.AttachmentDataDir(tt.worktree, tt.sessionID)
			check("AttachmentDataDir", got, err, tt.wantUploadErr)
			got, err = m.StoredAttachmentDataDir(tt.worktree, tt.sessionID)
			check("StoredAttachmentDataDir", got, err, tt.wantStoredErr)
		})
	}
}

// StartupTurns is what work.Engine.RecoverStartup reads, and it runs before any
// Manager exists — so it has to answer for the main worktree and the named ones
// alike, straight off the file, with nothing built.
func TestStartupTurns_ReadsEveryWorktreesIndexFromDisk(t *testing.T) {
	dataDir := t.TempDir()
	m := &Manager{dataDir: dataDir, worktrees: make(map[string]*Worktree)}
	createSessionIn(t, m, "", "sess-main")
	createSessionIn(t, m, "feature-x", "sess-feature")

	turns := StartupTurns{DataDir: dataDir}
	for _, tt := range []struct{ worktree, sessionID string }{
		{"", "sess-main"},
		{"feature-x", "sess-feature"},
	} {
		got, err := turns.SessionTurns(tt.worktree)
		if err != nil {
			t.Fatalf("SessionTurns(%q): %v", tt.worktree, err)
		}
		if _, found := got[tt.sessionID]; !found {
			t.Errorf("SessionTurns(%q) = %+v, want it to name %s", tt.worktree, got, tt.sessionID)
		}
	}

	// A worktree with no sessions is not an error; a name that is not a
	// directory name is, because it is about to become a path.
	if got, err := turns.SessionTurns("nobody"); err != nil || len(got) != 0 {
		t.Errorf("SessionTurns(\"nobody\") = %+v/%v, want empty/nil", got, err)
	}
	if _, err := turns.SessionTurns(filepath.Join("..", "escape")); err == nil {
		t.Error("a name that escapes the data dir was accepted")
	}
}

// The sessions of a deleted work go with it. Before this they only went while
// their worktree still existed — and a work whose worktree was cleaned up when
// it finished is exactly the work most likely to be deleted afterwards, so the
// data kept past the worktree's deletion had no way out at all.
func TestDeleteSessions_ReachesAWorktreeThatIsGone(t *testing.T) {
	m, dataDir := managerOverDeletedWorktree(t, "feature-x", "sess-1", "sess-2")

	m.DeleteSessions(context.Background(), "feature-x", []string{"sess-1"})

	if got := sessionIDsIn(t, m, "feature-x"); len(got) != 1 || got[0] != "sess-2" {
		t.Errorf("sessions after deleting a work's session = %v, want only sess-2", got)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "worktrees", "feature-x", "sessions", "sess-1")); !os.IsNotExist(err) {
		t.Errorf("the deleted session's directory is still there: %v", err)
	}
}

// A session that belongs to no work item is deleted by hand, and a worktree
// that no longer exists is precisely where such a session is stranded: it can
// never be continued, so deleting it is the only thing left to do with it.
func TestDeleteSession_ReachesAWorktreeThatIsGone(t *testing.T) {
	m, _ := managerOverDeletedWorktree(t, "feature-x", "sess-1", "sess-2")

	if err := m.DeleteSession(context.Background(), "feature-x", "sess-1"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	if got := sessionIDsIn(t, m, "feature-x"); len(got) != 1 || got[0] != "sess-2" {
		t.Errorf("sessions after a manual delete = %v, want only sess-2", got)
	}
	sources, err := m.SessionSources()
	if err != nil {
		t.Fatalf("SessionSources: %v", err)
	}
	if len(sources) != 1 || sources[0].Name != "feature-x" || sources[0].SessionCount != 1 || sources[0].Exists {
		t.Errorf("sources = %+v, want the deleted worktree with one session left", sources)
	}
}

// Once the last session of a deleted worktree is gone there is nothing left to
// read there, so the worktree stops being offered as a place to look — and the
// directory it was stored in goes too, rather than staying empty forever.
func TestDeleteSession_LastOneTakesTheDeletedWorktreeWithIt(t *testing.T) {
	m, dataDir := managerOverDeletedWorktree(t, "feature-x", "sess-1")

	if err := m.DeleteSession(context.Background(), "feature-x", "sess-1"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	sources, err := m.SessionSources()
	if err != nil {
		t.Fatalf("SessionSources: %v", err)
	}
	if len(sources) != 0 {
		t.Errorf("sources = %+v, want none: the only worktree with data has none left", sources)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "worktrees", "feature-x")); !os.IsNotExist(err) {
		t.Errorf("the emptied data directory is still there: %v", err)
	}
}

// A session in a worktree that still exists is deleted through that worktree's
// store — the one thing allowed to write its directory, and the only thing that
// can close a process the session may still have running.
func TestDeleteSession_GoesThroughTheStoreOfAnExistingWorktree(t *testing.T) {
	repo := initGitRepo(t)
	dataDir := t.TempDir()
	registry := NewRegistry(repo, dataDir)
	if _, _, err := registry.EnsureWorktree("feature-x"); err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	m := NewManager(registry, agent.NewRegistry(), dataDir, session.LeaseBudgets{})
	t.Cleanup(m.Shutdown)

	wt, err := m.Get("feature-x")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	defer m.Release(wt)
	if _, err := wt.SessionStore.Create(context.Background(), "sess-1", session.CreateSpec{}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	if err := m.DeleteSession(context.Background(), "feature-x", "sess-1"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	// Read back through the live store: a delete written underneath it would be
	// invisible here, and would come back the next time it persisted.
	sessions, err := wt.SessionStore.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(sessions) != 0 {
		t.Errorf("sessions = %+v, want none", sessions)
	}
	if _, err := os.Stat(m.dataDirFor("feature-x")); err != nil {
		t.Errorf("the data directory of a worktree that still exists was removed: %v", err)
	}
}

// A deleted session releases the stories it was watching however it was
// deleted: through a worktree that is still open, or straight off the disk of
// one that is gone. The engine is told which worktree the session was in,
// because a watch names its session by both.
func TestDeleteSession_ReleasesTheSessionsWatches(t *testing.T) {
	live := func(t *testing.T, engine *work.Engine) *Manager {
		repo := initGitRepo(t)
		dataDir := t.TempDir()
		registry := NewRegistry(repo, dataDir)
		if _, _, err := registry.EnsureWorktree("feature-x"); err != nil {
			t.Fatalf("EnsureWorktree: %v", err)
		}
		m := NewManager(registry, agent.NewRegistry(), dataDir, session.LeaseBudgets{})
		m.SetWorkEngine(engine)
		t.Cleanup(m.Shutdown)
		wt, err := m.Get("feature-x")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		t.Cleanup(func() { m.Release(wt) })
		if _, err := wt.SessionStore.Create(context.Background(), "sess-1", session.CreateSpec{}); err != nil {
			t.Fatalf("create session: %v", err)
		}
		return m
	}
	gone := func(t *testing.T, engine *work.Engine) *Manager {
		m, _ := managerOverDeletedWorktree(t, "feature-x", "sess-1")
		m.SetWorkEngine(engine)
		return m
	}

	for name, build := range map[string]func(*testing.T, *work.Engine) *Manager{"live worktree": live, "gone worktree": gone} {
		t.Run(name, func(t *testing.T) {
			store, err := work.NewFileStore(t.TempDir())
			if err != nil {
				t.Fatalf("NewFileStore: %v", err)
			}
			engine := work.NewEngine(store, work.DefaultMaxNudges)
			m := build(t, engine)

			story, err := store.Create(context.Background(), work.Work{Title: "Watched", AgentRoleID: "role"})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if _, _, err := store.Claim(context.Background(), story.ID, &work.Watcher{SessionID: "sess-1", Worktree: "feature-x"}); err != nil {
				t.Fatalf("Claim: %v", err)
			}

			if err := m.DeleteSession(context.Background(), "feature-x", "sess-1"); err != nil {
				t.Fatalf("DeleteSession: %v", err)
			}
			engine.Stop() // waits for the release the deletion set off

			got, found, err := store.Get(story.ID)
			if err != nil || !found {
				t.Fatalf("Get: %v (found=%v)", err, found)
			}
			if got.Watcher != nil {
				t.Errorf("watcher = %+v, want none: its session was deleted", *got.Watcher)
			}
		})
	}
}

// An id that names no session in a deleted worktree deleted nothing, so the
// engine hears nothing: told otherwise, it would stop whatever work runs on a
// session elsewhere that carries the id.
func TestDeleteSession_AnAbsentSessionInAWorktreeThatIsGoneReachesNoWork(t *testing.T) {
	store, err := work.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	engine := work.NewEngine(store, work.DefaultMaxNudges)
	m, _ := managerOverDeletedWorktree(t, "feature-x", "sess-1")
	m.SetWorkEngine(engine)

	story, err := store.Create(context.Background(), work.Work{Title: "Running in main", AgentRoleID: "role"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	running, _, err := store.Claim(context.Background(), story.ID, nil)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}

	if err := m.DeleteSession(context.Background(), "feature-x", running.SessionID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	engine.Stop()

	if got, _, err := store.Get(story.ID); err != nil || got.Status != work.StatusActive {
		t.Errorf("story = %q (%v), want it still active", got.Status, err)
	}
}

// managerOverDeletedWorktree leaves the named worktree's sessions stored with
// the worktree itself gone — the state deleting a worktree leaves behind.
func managerOverDeletedWorktree(t *testing.T, name string, sessionIDs ...string) (*Manager, string) {
	t.Helper()
	repo := initGitRepo(t)
	dataDir := t.TempDir()
	registry := NewRegistry(repo, dataDir)
	if _, _, err := registry.EnsureWorktree(name); err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}

	m := &Manager{registry: registry, dataDir: dataDir, worktrees: make(map[string]*Worktree)}
	for _, sessionID := range sessionIDs {
		createSessionIn(t, m, name, sessionID)
	}

	if err := registry.Delete(name); err != nil {
		t.Fatalf("delete worktree %q: %v", name, err)
	}
	m.ForceShutdown(name)
	return m, dataDir
}

func sessionIDsIn(t *testing.T, m *Manager, worktree string) []string {
	t.Helper()
	reader, err := m.SessionReader(worktree)
	if err != nil {
		t.Fatalf("SessionReader(%q): %v", worktree, err)
	}
	sessions, err := reader.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	ids := make([]string, len(sessions))
	for i, sess := range sessions {
		ids[i] = sess.ID
	}
	return ids
}

// Deleting a worktree keeps its directory for the sessions in it. One whose
// sessions were all deleted while it was still alive has none to keep, and is
// not entitled to an empty directory for the life of the project.
func TestForceShutdown_RemovesADataDirectoryWithNoSessionsLeft(t *testing.T) {
	repo := initGitRepo(t)
	dataDir := t.TempDir()
	registry := NewRegistry(repo, dataDir)
	if _, _, err := registry.EnsureWorktree("feature-x"); err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	m := &Manager{registry: registry, dataDir: dataDir, worktrees: make(map[string]*Worktree)}

	// A store with nothing in it is what a worktree looks like once its last
	// session has been deleted through it.
	if _, err := session.NewFileStore(m.dataDirFor("feature-x")); err != nil {
		t.Fatalf("session.NewFileStore: %v", err)
	}

	if err := registry.Delete("feature-x"); err != nil {
		t.Fatalf("delete worktree: %v", err)
	}
	m.ForceShutdown("feature-x")

	if _, err := os.Stat(m.dataDirFor("feature-x")); !os.IsNotExist(err) {
		t.Errorf("the data directory of a deleted worktree with no sessions is still there: %v", err)
	}
}

// A worktree named after a branch with a slash in it — `fix/foo`, the shape of
// most branch names — keeps its data two levels down. Every such directory is a
// source under its full name, whether the worktree is still there or not, and
// the levels in between are not worktrees of their own; nor does one that is a
// worktree's hide the worktrees below it.
func TestSessionSources_NamesWithSlashes(t *testing.T) {
	repo := initGitRepo(t)
	dataDir := t.TempDir()
	registry := NewRegistry(repo, dataDir)
	live := "fix/live"
	if _, _, err := registry.EnsureWorktree(live); err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	m := &Manager{registry: registry, dataDir: dataDir, worktrees: make(map[string]*Worktree)}

	gone := "fix/gone"
	deep := "feature/a/b"
	createSessionIn(t, m, live, "sess-live")
	createSessionIn(t, m, gone, "sess-gone")
	createSessionIn(t, m, deep, "sess-deep")
	createSessionIn(t, m, "feature", "sess-feature")

	sources, err := m.SessionSources()
	if err != nil {
		t.Fatalf("SessionSources: %v", err)
	}
	got := make(map[string]SessionSource)
	for _, s := range sources {
		got[s.Name] = s
	}
	want := map[string]bool{"feature": false, deep: false, gone: false, live: true}
	if len(got) != len(want) {
		t.Errorf("sources = %+v, want exactly %v", sources, want)
	}
	for name, exists := range want {
		s, ok := got[name]
		if !ok {
			t.Errorf("no source for %q in %+v", name, sources)
			continue
		}
		if s.Exists != exists || s.SessionCount != 1 {
			t.Errorf("source %q = %+v, want Exists=%v with one session", name, s, exists)
		}
	}
}

// Pruning a nested worktree takes the levels its name made with it once
// nothing else is in them — and only then.
func TestDeleteSession_LastOneInANestedWorktreeTakesEmptyParentsWithIt(t *testing.T) {
	name := "fix/a/x"
	m, dataDir := managerOverDeletedWorktree(t, name, "sess-1")
	sibling := "fix/b"
	createSessionIn(t, m, sibling, "sess-sibling")

	if err := m.DeleteSession(context.Background(), name, "sess-1"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	worktrees := filepath.Join(dataDir, "worktrees")
	for _, gone := range []string{name, "fix/a"} {
		if _, err := os.Stat(filepath.Join(worktrees, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", gone, err)
		}
	}
	if got := sessionIDsIn(t, m, sibling); len(got) != 1 {
		t.Errorf("sessions of the sibling worktree = %v, want sess-sibling", got)
	}

	if err := m.DeleteSession(context.Background(), sibling, "sess-sibling"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := os.Stat(filepath.Join(worktrees, "fix")); !os.IsNotExist(err) {
		t.Errorf("fix is still there with nothing under it: %v", err)
	}
	if _, err := os.Stat(worktrees); err != nil {
		t.Errorf("the worktrees data dir itself went: %v", err)
	}
}

// A deletion names its worktree as the caller spells it, and a spelling the
// registry does not list may still reach a live worktree's directory —
// `fix//foo` anywhere, `FIX/foo` on a case-insensitive file system (Windows,
// macOS by default), `fix\foo` too on Windows. That is not a worktree that is
// gone: the deletion is refused rather than rewriting the index under the live
// worktree's store and then pruning its data as a deleted worktree's.
func TestDeleteSession_ANameSpelledOtherwiseLeavesALiveWorktreeAlone(t *testing.T) {
	spellings := []string{"fix//foo"}
	if caseInsensitiveTempDir(t) {
		spellings = append(spellings, "FIX/foo")
	}
	for _, spelling := range spellings {
		t.Run(spelling, func(t *testing.T) {
			repo := initGitRepo(t)
			dataDir := t.TempDir()
			registry := NewRegistry(repo, dataDir)
			if _, _, err := registry.EnsureWorktree("fix/foo"); err != nil {
				t.Fatalf("EnsureWorktree: %v", err)
			}
			m := &Manager{registry: registry, dataDir: dataDir, worktrees: make(map[string]*Worktree)}
			createSessionIn(t, m, "fix/foo", "sess-1")

			if err := m.DeleteSession(context.Background(), spelling, "sess-1"); err == nil {
				t.Error("DeleteSession succeeded, want it refused")
			}

			sessions, err := session.NewDirReader(m.dataDirFor("fix/foo")).List()
			if err != nil {
				t.Fatalf("the live worktree's sessions are unreadable: %v", err)
			}
			if len(sessions) != 1 {
				t.Errorf("live worktree has %d sessions, want its one left alone", len(sessions))
			}
		})
	}
}

// caseInsensitiveTempDir reports whether the file system under t.TempDir
// resolves a name regardless of its case, as Windows and macOS do by default.
func caseInsensitiveTempDir(t *testing.T) bool {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(probe), "PROBE"))
	return err == nil
}

// `fix` and `fix/foo` are both worktree names, and the second's data lives
// inside the first's directory: emptying `fix` must leave `fix/foo` alone.
func TestDeleteSession_PruningKeepsANestedWorktreesData(t *testing.T) {
	m, dataDir := managerOverDeletedWorktree(t, "fix", "sess-1")
	nested := "fix/foo"
	createSessionIn(t, m, nested, "sess-nested")

	if err := m.DeleteSession(context.Background(), "fix", "sess-1"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dataDir, "worktrees", "fix", "sessions")); !os.IsNotExist(err) {
		t.Errorf("the emptied worktree's sessions directory is still there: %v", err)
	}
	if got := sessionIDsIn(t, m, nested); len(got) != 1 || got[0] != "sess-nested" {
		t.Errorf("sessions of the nested worktree = %v, want sess-nested", got)
	}
	sources, err := m.SessionSources()
	if err != nil {
		t.Fatalf("SessionSources: %v", err)
	}
	if len(sources) != 1 || sources[0].Name != nested {
		t.Errorf("sources = %+v, want only %s", sources, nested)
	}
}

// Pruning climbs into directories another worktree's name runs through: a
// deleted `fix` (or `fix/a`) takes `fix` with it once it is empty, at the very
// moment a store may be opening at `fix/b`. The store must open, keep its
// directory, and take its first write, however the two interleave.
func TestPruningEmptyParentsDoesNotBreakAStoreOpeningUnderThem(t *testing.T) {
	repo := initGitRepo(t)
	dataDir := t.TempDir()
	// Nothing is ever created in the registry, so every name resolves as a
	// worktree that is gone — which is what lets pruning go ahead.
	registry := NewRegistry(repo, dataDir)
	m := &Manager{registry: registry, dataDir: dataDir, worktrees: make(map[string]*Worktree)}

	opening := "fix/b"
	for _, deleted := range []string{"fix", "fix/a"} {
		for round := range 50 {
			if err := os.RemoveAll(filepath.Join(dataDir, "worktrees")); err != nil {
				t.Fatal(err)
			}
			// A deleted worktree whose last session is gone.
			if _, err := session.NewFileStore(m.dataDirFor(deleted)); err != nil {
				t.Fatal(err)
			}

			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				m.pruneEmptySessionData(deleted, m.dataDirFor(deleted))
			}()
			store, err := m.openSessionStore(m.dataDirFor(opening))
			if err == nil {
				_, err = store.Create(context.Background(), "sess-1", session.CreateSpec{})
			}
			wg.Wait()
			if err != nil {
				t.Fatalf("deleting %s, round %d: the store at %s failed: %v", deleted, round, opening, err)
			}
			if got := sessionIDsIn(t, m, opening); len(got) != 1 {
				t.Fatalf("deleting %s, round %d: sessions on disk at %s = %v, want sess-1", deleted, round, opening, got)
			}
		}
	}
}

// Stopping a worktree hands its directory to readers that go to the file, so
// whatever its session store was still holding has to be written by then.
func TestWorktreeStop_WritesWhatTheSessionStoreHeld(t *testing.T) {
	dataDir := t.TempDir()
	store, err := session.NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("session.NewFileStore: %v", err)
	}
	if _, err := store.Create(context.Background(), "sess-1", session.CreateSpec{}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := store.SetUnread(context.Background(), "sess-1", true); err != nil {
		t.Fatalf("SetUnread: %v", err)
	}
	wt := &Worktree{
		SessionStore:   store,
		ProcessManager: process.NewManager(agent.NewRegistry(), "", t.TempDir(), dataDir, "", store, projection.FromReader(store), session.LeaseBudgets{}),
	}

	wt.Stop()

	meta, found, err := session.NewDirReader(dataDir).Get("sess-1")
	if err != nil || !found {
		t.Fatalf("Get = found %v, err %v", found, err)
	}
	if !meta.Unread {
		t.Error("the unread change was still only in memory after Stop")
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
