package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/chat"
	"github.com/pockode/server/internal/pathutil"
	"github.com/pockode/server/permreview"
	"github.com/pockode/server/process"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/session"
	"github.com/pockode/server/shell"
	"github.com/pockode/server/watch"
	"github.com/pockode/server/work"
)

const idleReleaseDelay = 30 * time.Second

// writerReleaseTimeout bounds how long claimDataDir waits for the previous
// writer of a worktree's data directory to let go. That writer is a session
// deletion on a worktree that is gone, which takes an index write, or a
// worktree still stopping, which takes as long as its processes take to drain —
// bounded by process.Manager's own drain timeout — so this only runs out on a
// stream that outlived the kill of its CLI. Failing then is the rule's point:
// a second writer would be overwritten by the first.
const writerReleaseTimeout = 30 * time.Second

// Manager manages the lifecycle of worktrees with lazy creation and reference-counted cleanup.
type Manager struct {
	registry        *Registry
	agents          *agent.Registry
	dataDir         string
	leaseBudgets    session.LeaseBudgets
	WorktreeWatcher *watch.WorktreeWatcher

	workEngine *work.Engine
	// workStore is read by every worktree's session list: a row names the work
	// item its session runs, and that relation lives on the work item.
	workStore work.Store
	// sessionChangeListeners are registered on every worktree's session store,
	// the ones already built and the ones built later.
	sessionChangeListeners []session.OnChangeListener
	// questions is the project-wide index of request ids still waiting for an
	// answer. It is one of the manager's own session listeners rather than
	// something main wires up: it is what makes LocateQuestions answerable, and
	// a manager whose index nobody registered would answer "no such question"
	// about every question there is.
	questions *questionIndex
	// reviewerEngine is the engine permission reviewers are launched with,
	// read at review time; see SetPermissionReviewerEngine.
	reviewerEngine permreview.EngineFunc
	// folds keeps what SessionProjections folded of worktrees that are not
	// loaded, across calls: paging such a session would otherwise fold its
	// whole history again for every page.
	folds *projection.Folds

	mu        sync.Mutex
	worktrees map[string]*Worktree
	// stopping is every worktree taken out of worktrees whose Stop has not yet
	// returned: its processes may still be running, and ReleaseProfile has to
	// see them. Guarded by mu; see unloadLocked.
	stopping map[*Worktree]struct{}
	// writers holds the one claim each worktree data directory may have, keyed
	// by the directory: at most one session store writes a directory at a time.
	// A claim is taken before the store is opened and given up only once the
	// store is closed and nothing of its worktree can write any more — which is
	// after the worktree left both worktrees and stopping, since Stop may give
	// up waiting for a stream that still writes. What writes a directory with no
	// store — a session deletion of a worktree that is gone, the pruning of its
	// directory — holds a claim of its own for as long. Guarded by mu; see
	// claimDataDir.
	writers map[string]*dataDirWriter
	// shellsDeleting counts, by worktree name, the deletions under way whose
	// Shells are stopped: from StopShells until ForceShutdown has deleted
	// their data, or the removal failed. A count, so one deletion failing does
	// not lift what another still needs; by name, so a Worktree loaded in
	// that window is refused too. Guarded by mu.
	shellsDeleting map[string]int
	// shellsDeleted is bumped, by worktree name, as ForceShutdown starts
	// deleting a worktree's Shells and again once it has: odd while it is
	// under way. A worktree whose Shells were read while it was, or before it
	// was, forgets them as it is inserted (Get). Guarded by mu.
	shellsDeleted map[string]uint64

	// shellIntegrationDir is where shell.WriteIntegration wrote the scripts,
	// once a Shell first needed them. Guarded by shellIntegrationMu.
	shellIntegrationMu  sync.Mutex
	shellIntegrationDir string

	// dataDirMu keeps pruning a deleted worktree's data directory from removing
	// a directory a store is being opened under: openSessionStore holds it for
	// reading, the removing half of pruneEmptySessionData for writing. Separate
	// from mu, because both sides do file I/O.
	dataDirMu sync.RWMutex
}

func NewManager(registry *Registry, agents *agent.Registry, dataDir string, budgets session.LeaseBudgets) *Manager {
	m := &Manager{
		registry:        registry,
		agents:          agents,
		dataDir:         dataDir,
		leaseBudgets:    budgets,
		WorktreeWatcher: watch.NewWorktreeWatcher(registry.Refresh),
		worktrees:       make(map[string]*Worktree),
		questions:       newQuestionIndex(),
		folds:           projection.NewFolds(projection.DefaultLinger),
	}
	m.sessionChangeListeners = append(m.sessionChangeListeners, m.questions)
	return m
}

// AgentForkSupports returns what every registered agent declares about being
// forked. Agents are registered once per process, so the answer is the same for
// every worktree.
func (m *Manager) AgentForkSupports() map[session.AgentType]agent.ForkSupport {
	return m.agents.ForkSupports()
}

// AgentOneShot returns the registered agent of agentType as a one-shot runner.
func (m *Manager) AgentOneShot(agentType session.AgentType) (agent.OneShotRunner, error) {
	return m.agents.OneShot(agentType)
}

func (m *Manager) Registry() *Registry {
	return m.registry
}

// SetWorkEngine installs what drives work items. Every worktree built after
// this call reports its settled turn endings to it — the engine's main input —
// and its deleted sessions.
func (m *Manager) SetWorkEngine(e *work.Engine) {
	m.workEngine = e
}

// SetPermissionReviewerEngine installs where every worktree's permission
// reviews read the reviewer's model and effort, at review time. Unset, each
// CLI picks its own. Like SetWorkEngine, it reaches worktrees built after the
// call.
func (m *Manager) SetPermissionReviewerEngine(engine permreview.EngineFunc) {
	m.reviewerEngine = engine
}

// ResolvePermissionReviews hands back the named worktree's permission review
// service and the release func to call when done with it — for
// permission_verdict, which answers a request in the worktree of the reviewer
// calling it.
func (m *Manager) ResolvePermissionReviews(name string) (*permreview.Service, func(), error) {
	wt, err := m.Get(name)
	if err != nil {
		return nil, nil, fmt.Errorf("get worktree %q for permission reviews: %w", name, err)
	}
	return wt.PermissionReviews, func() { m.Release(wt) }, nil
}

// SetWorkStore installs where a session's work item is looked up. Every worktree
// built after this call resolves its rows' work ids through it.
func (m *Manager) SetWorkStore(s work.Store) {
	m.workStore = s
}

// OnWorkChange implements work.OnChangeListener: a session names the work item
// it runs and counts the stories it watches — on its list row and on its
// detail — and nothing about the session moves when either relation does.
//
// The change goes to the work's own worktree and to the worktrees of the
// story's watcher before and after it, each once: a chat in main may watch a
// story running in a worktree of its own.
//
// Routed through the manager rather than each worktree's watcher registering on
// the work store itself, because that store is global and keeps its listeners
// for the life of the process, while worktrees are built and dropped as clients
// come and go — a watcher registered there would outlive its worktree and hold
// it alive.
//
// Only loaded worktrees are looked at: an unloaded one has no subscribers, so
// there is nobody to notify, and building it here would defeat the cleanup that
// unloaded it.
func (m *Manager) OnWorkChange(event work.ChangeEvent) {
	names := []string{event.Work.Worktree}
	for _, watcher := range []*work.Watcher{event.Work.Watcher, event.PrevWatcher} {
		if watcher != nil && !slices.Contains(names, watcher.Worktree) {
			names = append(names, watcher.Worktree)
		}
	}
	for _, name := range names {
		if wt, ok := m.loaded(name); ok {
			wt.SessionListWatcher.HandleWorkChange(event)
			wt.SessionDetailWatcher.HandleWorkChange(event)
		}
	}
}

// StopSession implements work.SessionTerminator: a work that stopped has no
// lease left, so its process goes now.
//
// Only worktrees that are already loaded are looked at, and that is exact rather
// than best-effort: a worktree holding a live process is never cleaned up (see
// shouldCleanupLocked), so an unloaded worktree provably has no process to
// stop. Building one here would mean starting watchers and a process manager
// for every work a restart stops.
func (m *Manager) StopSession(worktree, sessionID string) {
	if wt, ok := m.loaded(worktree); ok {
		wt.ProcessManager.Close(sessionID)
	}
}

// RetireSession implements work.SessionTerminator: a closed work's session may
// finish what it was saying and then ends. See process.Manager.RetireSession.
//
// The process half only touches a worktree that is already loaded, for the
// reason StopSession gives; the questions half cannot work that way, for the
// reason WithdrawQuestions gives. A question on a closed work is one the user
// can never clear, because the surfaces that offer it are gone with the work.
func (m *Manager) RetireSession(worktree, sessionID string) {
	if wt, ok := m.loaded(worktree); ok {
		wt.ProcessManager.RetireSession(sessionID)
	}
	m.WithdrawQuestions(worktree, sessionID, agent.ReasonWorkClosed)
}

// WithdrawQuestions implements work.QuestionWithdrawer: it takes back every
// question the session is still waiting on, saying why.
//
// A worktree that is not loaded is loaded for this, and only for this — but only
// when the index on disk already says there is something to withdraw, so the
// ordinary case still costs one file read. That is the opposite of StopSession's
// rule and has to be: a process cannot exist in an unloaded worktree, while a
// posted question outlives every process and is just as likely to be sitting in
// one nobody has opened.
func (m *Manager) WithdrawQuestions(worktree, sessionID string, reason agent.CancelReason) {
	turns, err := m.SessionTurns(worktree)
	if err != nil {
		slog.Warn("could not read sessions to withdraw a session's questions",
			"worktree", worktree, "sessionId", sessionID, "reason", reason, "error", err)
		return
	}
	// Delivered only ever lives in a loaded worktree's memory, which is the
	// branch of SessionTurns that reports it.
	if turn := turns[sessionID]; len(turn.Unanswered) == 0 && len(turn.Delivered) == 0 {
		return
	}

	wt, err := m.Get(worktree)
	if err != nil {
		slog.Warn("could not get worktree to withdraw a session's questions",
			"worktree", worktree, "sessionId", sessionID, "reason", reason, "error", err)
		return
	}
	defer m.Release(wt)

	wt.ChatClient.WithdrawQuestions(context.Background(), sessionID, reason)
}

// ResolveQuestions returns the named worktree's question service plus the
// release func that drops the worktree reference once the call completes. It is
// how the MCP executor reaches the session a tool call came from: an agent's
// caller identity names a worktree, and the sessions live per worktree.
func (m *Manager) ResolveQuestions(name string) (chat.Questions, func(), error) {
	wt, err := m.Get(name)
	if err != nil {
		return nil, nil, fmt.Errorf("get worktree %q for questions: %w", name, err)
	}
	return wt.ChatClient, func() { m.Release(wt) }, nil
}

// DeleteSessions implements work.SessionDeleter: the sessions of a deleted work
// go with it, processes first.
//
// Unlike StopSession and RetireSession this one reaches sessions nobody has
// open, because the records to remove are on disk whether or not anybody has
// the worktree open — and a session left behind is unreachable, its work being
// the only way into it. That includes a worktree that no longer exists: its
// sessions are deliberately kept (ForceShutdown), so this is one of the two
// outlets that keep what is kept from being everything.
func (m *Manager) DeleteSessions(ctx context.Context, worktree string, sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}

	deleteOne, done, err := m.sessionDeleter(worktree)
	if err != nil {
		slog.Warn("could not reach a worktree's sessions for cleanup", "worktree", worktree, "error", err)
		return
	}
	defer done()

	for _, sid := range sessionIDs {
		if err := deleteOne(ctx, sid); err != nil {
			slog.Warn("failed to delete session during work cleanup", "sessionId", sid, "error", err)
		}
	}
}

// DeleteSession removes one session's stored data, whatever became of the
// worktree it belongs to. It is how a session is deleted by hand, including one
// whose worktree is gone: what cannot be continued must still be discardable,
// or the data a deletion keeps is kept forever.
func (m *Manager) DeleteSession(ctx context.Context, worktree, sessionID string) error {
	deleteOne, done, err := m.sessionDeleter(worktree)
	if err != nil {
		return err
	}
	defer done()

	return deleteOne(ctx, sessionID)
}

// sessionDeleter resolves how the named worktree's sessions are deleted, and
// what has to happen once the caller is finished.
//
// A worktree that still exists is loaded and deleted through, because a session
// there may have a live process to close, and its store owns the directory —
// writing underneath it would be undone by its next write. One that is gone is
// deleted through its store too while that is still loaded: git can lose the
// worktree before Pockode unloads it. Only once no store is left is its index
// rewritten on disk directly, under the directory's claim (see writers) so that
// none opens meanwhile, and the directory itself is then dropped if that was
// its last session.
func (m *Manager) sessionDeleter(name string) (func(context.Context, string) error, func(), error) {
	wt, err := m.Get(name)
	if err == nil {
		return wt.DeleteSession, func() {
			m.Release(wt)
		}, nil
	}
	if !errors.Is(err, ErrWorktreeNotFound) {
		// Anything else — a directory that is no longer a git repository, a
		// worktree that exists but could not be built — is not "it was deleted",
		// and deleting its sessions from under a store that may yet open is not
		// the way to handle it.
		return nil, nil, fmt.Errorf("get worktree %q to delete a session: %w", name, err)
	}

	dir, dirErr := m.SessionDataDir(name)
	if dirErr != nil {
		return nil, nil, dirErr
	}
	// A spelling that reaches a live worktree's directory is that worktree, not a
	// gone one (see existingWorktreeWithDataAt). The claim below is keyed by the
	// path as spelled, so going on would rewrite the index underneath its store.
	if existing, ok := m.existingWorktreeWithDataAt(dir); ok {
		return nil, nil, fmt.Errorf("delete a session of worktree %q: that is worktree %q spelled otherwise; use %q", name, existing, existing)
	}
	claim, live, claimErr := m.claimDataDir(name, dir)
	if claimErr != nil {
		return nil, nil, fmt.Errorf("delete a session of worktree %q: %w", name, claimErr)
	}
	if live != nil {
		return live.DeleteSession, func() {
			m.Release(live)
		}, nil
	}
	// Nothing is built under this claim, so there is no load to wait for: a Get
	// arriving meanwhile waits for the release instead.
	m.mu.Lock()
	claim.loadedLocked()
	m.mu.Unlock()

	// No store is open here to notify anyone, and the watchers stopped with the
	// worktree. The work engine is still told: a chat here may have been
	// watching a story that lives elsewhere and is still open.
	return func(ctx context.Context, sessionID string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			deleted, err := session.DeleteInDir(dir, sessionID)
			// Only a session that was here: the id is the caller's, and telling
			// the engine about one that named nothing would act on whatever
			// session elsewhere carries it.
			if deleted && m.workEngine != nil {
				m.workEngine.OnSessionDeleted(name, sessionID)
			}
			return err
		}, func() {
			m.pruneEmptySessionData(name, dir)
			m.releaseDataDir(dir, claim)
		}, nil
}

// sessionDeletions tells the work engine about one worktree's deleted sessions.
// The store's event names only the session, and the engine needs the worktree
// too: a story's watcher is a session *in a worktree*.
type sessionDeletions struct {
	engine   *work.Engine
	worktree string
}

// OnSessionChange implements session.OnChangeListener.
func (d sessionDeletions) OnSessionChange(event session.SessionChangeEvent) {
	if event.Op == session.OperationDelete {
		d.engine.OnSessionDeleted(d.worktree, event.Session.ID)
	}
}

// pruneEmptySessionData removes a deleted worktree's data directory once the
// last session in it is gone.
//
// SessionSources already stops offering a worktree with no sessions, so this is
// not what makes it disappear from the list — it is what keeps the deletion
// from leaving an empty directory per worktree that ever existed, growing with
// nothing in it.
//
// Only for a worktree that is gone, which is why it asks the registry rather
// than trusting its caller: an existing worktree's directory holds live state
// beyond the sessions (agent session state, history) and may have a store open
// on it. The main worktree's directory is the project's own and is never
// touched.
//
// The caller holds dir's claim (see writers): a store still writing there
// could add a session after the check, or recreate the index once the
// directory is gone.
func (m *Manager) pruneEmptySessionData(name, dir string) {
	if name == "" {
		return
	}

	// Before the registry, which may have to ask git: a worktree that still has
	// sessions is the ordinary case and is answered by one file read.
	sessions, err := session.NewDirReader(dir).List()
	if err != nil {
		slog.Warn("could not check whether a deleted worktree still has sessions",
			"worktree", name, "error", err)
		return
	}
	if len(sessions) > 0 {
		return
	}

	if _, exists := m.existingWorktreeWithDataAt(dir); exists {
		return
	}

	// From the walk to the last parent removed: what the walk found nested has
	// to still be all there is when the directory goes, and a parent found
	// empty has to still be empty — neither holds while a store may be opening
	// underneath (see openSessionStore).
	m.dataDirMu.Lock()
	defer m.dataDirMu.Unlock()

	// A worktree's directory is entirely its own except where another
	// worktree's name continues it: `fix` and `fix/foo` are both legal names,
	// and the second's data lives inside the first's directory.
	root := m.worktreesDataDir()
	// Only on a complete walk: a directory that could not be read may be
	// exactly where a nested worktree's sessions are.
	nested, complete, err := worktreeDataNames(root, dir)
	if err != nil || !complete {
		slog.Warn("could not check a deleted worktree's data directory for nested worktrees; leaving it in place",
			"worktree", name, "error", err)
		return
	}
	target := dir
	if len(nested) > 0 {
		target = filepath.Join(dir, sessionsDirName)
	}
	if err := os.RemoveAll(target); err != nil {
		slog.Warn("failed to remove the data directory of a deleted worktree",
			"worktree", name, "error", err)
		return
	}
	removeEmptyParents(filepath.Dir(dir), root)
	slog.Info("removed the data directory of a deleted worktree with no sessions left", "worktree", name)
}

// existingWorktreeWithDataAt names the worktree that still exists and has its
// data directory at dir, if there is one. It compares directories, not names:
// a name a caller hands in is its own spelling, and `fix//foo` — or, on a
// case-insensitive file system (Windows, macOS by default), `FIX/foo`, and on
// Windows `fix\foo` — reaches `fix/foo`'s directory while naming no worktree
// the registry lists. Hence os.SameFile rather than a comparison of the paths'
// strings, which no rule of spelling makes agree with the file system.
func (m *Manager) existingWorktreeWithDataAt(dir string) (string, bool) {
	dirInfo, dirErr := os.Stat(dir)
	for _, info := range m.registry.List() {
		if info.IsMain {
			continue
		}
		own := m.dataDirFor(info.Name)
		if pathutil.Equal(own, dir) {
			return info.Name, true
		}
		if dirErr != nil {
			continue
		}
		if ownInfo, err := os.Stat(own); err == nil && os.SameFile(ownInfo, dirInfo) {
			return info.Name, true
		}
	}
	return "", false
}

// removeEmptyParents removes dir and each parent above it up to, not including,
// root, stopping at the first that is not empty. These are the directories a
// slash in a worktree name (`fix/foo`) put there, which hold nothing of their
// own; once the last worktree under one is gone it is only clutter.
//
// os.Remove refuses a directory with anything in it, which is what makes this
// safe, and a refusal is the ordinary way the climb ends — so it is not
// reported.
func removeEmptyParents(dir, root string) {
	for {
		if _, inside := pathutil.ChildName(dir, root); !inside {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// EndingSettling implements work.EndingSource. Only a loaded worktree has
// processes, and so endings to settle; any other has none.
func (m *Manager) EndingSettling(name, sessionID string) bool {
	wt, ok := m.loaded(name)
	return ok && wt.ProcessManager.EndingSettling(sessionID)
}

// SessionTurns implements work.TurnSource, so a work's activity can be derived
// for a worktree nobody has opened.
//
// Loaded worktrees are answered from their store, which is the live value;
// everything else is read off the index on disk, for the reason SessionUsages
// gives — a row in a list must not build a worktree.
func (m *Manager) SessionTurns(name string) (map[string]session.TurnState, error) {
	if wt, ok := m.loaded(name); ok {
		metas, err := wt.SessionStore.List()
		if err != nil {
			return nil, err
		}
		turns := make(map[string]session.TurnState, len(metas))
		for _, meta := range metas {
			turns[meta.ID] = meta.Turn
		}
		return turns, nil
	}

	return readTurns(m.dataDir, name)
}

// readTurns reads one worktree's session index straight off disk.
//
// The name comes from a stored work item rather than from the registry, so it
// is checked before it becomes a path — see SessionUsages.
func readTurns(dataDir, name string) (map[string]session.TurnState, error) {
	if name != "" && !filepath.IsLocal(namePath(name)) {
		return nil, fmt.Errorf("worktree name %q is not a directory name", name)
	}
	return session.ReadTurns(dataDirFor(dataDir, name))
}

// StartupTurns is a work.TurnSource that answers only from disk, for the one
// caller that needs one before a Manager exists: work.Engine.RecoverStartup
// runs before the worktree manager is built, deliberately (see main.go).
//
// Reading the file is not a compromise there, it is the whole truth: no process
// survived the restart, so nothing holds a turn state newer than what was
// written.
type StartupTurns struct{ DataDir string }

func (t StartupTurns) SessionTurns(name string) (map[string]session.TurnState, error) {
	return readTurns(t.DataDir, name)
}

// ErrSessionNotFound reports that no worktree owns the given session.
var ErrSessionNotFound = errors.New("session not found in any worktree")

// ResolveSessionWorktree answers which worktree a session lives in. Sessions are
// stored per worktree and nothing else maps one to the other, so anything holding
// a bare session id — a caller identity reported over MCP, a record keyed by
// session — needs this to reach the store that owns it.
//
// It goes through SessionTurns, so a loaded worktree answers from its live store
// and the rest are read off their index on disk: resolving a session must not
// build every worktree in the project. The scan is over worktrees, not sessions,
// and only runs when something arrives without a worktree name.
func (m *Manager) ResolveSessionWorktree(sessionID string) (string, error) {
	if sessionID == "" {
		return "", ErrSessionNotFound
	}
	for _, info := range m.registry.List() {
		turns, err := m.SessionTurns(info.Name)
		if err != nil {
			// One unreadable worktree must not hide a session another one has.
			slog.Warn("could not read sessions while resolving worktree", "worktree", info.Name, "error", err)
			continue
		}
		if _, ok := turns[sessionID]; ok {
			return info.Name, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
}

// AttachmentDataDir is the data directory a file uploaded to one of the named
// worktree's sessions is stored under (see package attachments), once both the
// worktree and the session are known to exist.
//
// Uploads arrive over HTTP, off the WebSocket connection that would otherwise
// hold the worktree, so this vouches for both names before either becomes a
// path. A session of a deleted worktree is refused: it can be read, never
// continued (SessionReader), and a file sent to it has nowhere to go —
// StoredAttachmentDataDir is the read side, which does answer for one.
func (m *Manager) AttachmentDataDir(name, sessionID string) (string, error) {
	// Any failure to resolve the name is the worktree not being there — a
	// named one in a project that is not a git repository has no worktrees —
	// and is wrapped so a caller can tell it from a fault reading the index.
	if _, err := m.registry.Resolve(name); err != nil {
		if errors.Is(err, ErrWorktreeNotFound) {
			return "", err
		}
		return "", fmt.Errorf("%w: %w", ErrWorktreeNotFound, err)
	}
	return m.StoredAttachmentDataDir(name, sessionID)
}

// PageDataDir is the data directory a page the agent of one of the named
// worktree's sessions draws is stored under (see package htmlpage). The same
// vouching as AttachmentDataDir, for the same reason: the session id becomes a
// path, and a session of a deleted worktree is never continued.
func (m *Manager) PageDataDir(name, sessionID string) (string, error) {
	return m.AttachmentDataDir(name, sessionID)
}

// StoredAttachmentDataDir is the data directory one of the named worktree's
// sessions keeps its attachments under, once the session is known to be stored
// there — whether or not the worktree still exists, since a deleted worktree's
// sessions stay readable (SessionReader) and their images with them.
//
// The session is vouched for, not merely the name checked, because the session
// id picks the directory an attachment is read from: an id this worktree does
// not have must not become a path at all.
func (m *Manager) StoredAttachmentDataDir(name, sessionID string) (string, error) {
	reader, err := m.SessionReader(name)
	if err != nil {
		// The only failure is a name that could never be a worktree's.
		return "", fmt.Errorf("%w: %w", ErrWorktreeNotFound, err)
	}
	_, found, err := reader.Get(sessionID)
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	return m.SessionDataDir(name)
}

// AgentProcessCount is how many sessions have a process of agentType's CLI
// running, across every worktree. Only loaded worktrees are looked at, which is
// exact for the reason StopSession gives.
func (m *Manager) AgentProcessCount(agentType session.AgentType) int {
	m.mu.Lock()
	managers := make([]*process.Manager, 0, len(m.worktrees))
	for _, wt := range m.worktrees {
		managers = append(managers, wt.ProcessManager)
	}
	m.mu.Unlock()

	n := 0
	for _, pm := range managers {
		n += pm.AgentProcessCount(agentType)
	}
	return n
}

// ProfileUser is a session whose process still runs as a profile being
// released, because its turn is not over.
type ProfileUser struct {
	Worktree  string // "" for the main one
	SessionID string
}

// ReleaseProfile is process.Manager.ReleaseProfile across every worktree:
// every session process running agentType's CLI as profileID that nothing is
// waiting on is stopped and waited out, and the sessions still running as it
// mid-turn are returned. profileID must no longer be current
// (process.ErrProfileCurrent). Only loaded worktrees are looked at, and the
// ones still stopping, which is exact: a worktree not loaded has no process,
// and one loaded since starts its processes as the current profile.
//
// What it cannot see is a CLI started by another Pockode process — another
// cluster node, a server for another project. The list of profiles is shared
// by every Pockode process of the OS user, so one of those may still run as
// profileID however this returns.
func (m *Manager) ReleaseProfile(ctx context.Context, agentType session.AgentType, profileID string) ([]ProfileUser, error) {
	m.mu.Lock()
	worktrees := make([]*Worktree, 0, len(m.worktrees)+len(m.stopping))
	for _, wt := range m.worktrees {
		worktrees = append(worktrees, wt)
	}
	for wt := range m.stopping {
		worktrees = append(worktrees, wt)
	}
	m.mu.Unlock()
	slices.SortFunc(worktrees, func(a, b *Worktree) int { return strings.Compare(a.Name, b.Name) })

	var busy []ProfileUser
	for _, wt := range worktrees {
		ids, err := wt.ProcessManager.ReleaseProfile(ctx, agentType, profileID)
		if err != nil {
			return nil, fmt.Errorf("release profile in worktree %q: %w", wt.Name, err)
		}
		for _, id := range ids {
			busy = append(busy, ProfileUser{Worktree: wt.Name, SessionID: id})
		}
	}
	return busy, nil
}

// RunningTurns is how many sessions, across every worktree, have a turn that
// stopping their process would end: one under way, running or blocked, or a
// permission request still waiting for an answer after its turn has ended.
// Only loaded worktrees are looked at, which is exact for the reason
// StopSession gives — every such session has a process.
func (m *Manager) RunningTurns() (int, error) {
	m.mu.Lock()
	worktrees := make([]*Worktree, 0, len(m.worktrees))
	for _, wt := range m.worktrees {
		worktrees = append(worktrees, wt)
	}
	m.mu.Unlock()

	n := 0
	for _, wt := range worktrees {
		metas, err := wt.SessionStore.List()
		if err != nil {
			return 0, fmt.Errorf("list sessions of worktree %q: %w", wt.Name, err)
		}
		for _, meta := range metas {
			if meta.Turn.InProgress() || meta.Turn.AwaitingUserAnswer() {
				n++
			}
		}
	}
	return n, nil
}

// RunningShellCommands is how many Shells, across every worktree, have a
// command running — what a stop would interrupt (docs/shell.md, "Outside the
// namespace: server.version"). Only loaded worktrees are looked at, which is
// exact: a Shell's process keeps its worktree loaded.
func (m *Manager) RunningShellCommands() int {
	m.mu.Lock()
	worktrees := make([]*Worktree, 0, len(m.worktrees))
	for _, wt := range m.worktrees {
		worktrees = append(worktrees, wt)
	}
	m.mu.Unlock()

	n := 0
	for _, wt := range worktrees {
		n += wt.Shells.BusyCount()
	}
	return n
}

// StopShells stops the Shells of a worktree about to be removed from disk,
// before it is (docs/shell.md, "Worktree deletion"): from here on no Shell is
// created and no process started in it, and every Shell process is stopped
// and waited for. ForceShutdown then deletes the Shells and lifts the mark;
// abort lifts it instead, for a removal that failed, leaving the Shells and
// their history as they are.
func (m *Manager) StopShells(name string) (abort func()) {
	m.mu.Lock()
	if m.shellsDeleting == nil {
		m.shellsDeleting = make(map[string]int)
	}
	m.shellsDeleting[name]++
	var stores []*shell.Store
	if wt, ok := m.worktrees[name]; ok {
		stores = append(stores, wt.Shells)
	}
	// One still stopping is waited for as well: its Shells must be gone from
	// the tree before it is removed. One still loading is not here, and needs
	// nothing: it reads the mark whenever it would start a process.
	for wt := range m.stopping {
		if wt.Name == name {
			stores = append(stores, wt.Shells)
		}
	}
	m.mu.Unlock()

	waits := make([]func(), 0, len(stores))
	for _, st := range stores {
		waits = append(waits, st.StopProcesses())
	}
	for _, wait := range waits {
		wait()
	}
	var once sync.Once
	return func() { once.Do(func() { m.allowShells(name) }) }
}

func (m *Manager) bumpShellsDeleted(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bumpShellsDeletedLocked(name)
}

func (m *Manager) bumpShellsDeletedLocked(name string) {
	if m.shellsDeleted == nil {
		m.shellsDeleted = make(map[string]uint64)
	}
	m.shellsDeleted[name]++
}

func (m *Manager) allowShells(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shellsDeleting[name] <= 1 {
		delete(m.shellsDeleting, name)
	} else {
		m.shellsDeleting[name]--
	}
}

// shellsAllowed is the shell.Config.Allowed of a worktree.
func (m *Manager) shellsAllowed(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shellsDeleting[name] > 0 {
		return shell.ErrWorktreeDeleting
	}
	return nil
}

// shellIntegration writes the scripts a Shell's shell loads, the first time
// one starts in this process, so they always match the running binary. A
// failure is retried by the next start.
func (m *Manager) shellIntegration() (string, error) {
	m.shellIntegrationMu.Lock()
	defer m.shellIntegrationMu.Unlock()
	if m.shellIntegrationDir == "" {
		dir, err := shell.WriteIntegration(m.dataDir)
		if err != nil {
			return "", err
		}
		m.shellIntegrationDir = dir
	}
	return m.shellIntegrationDir, nil
}

// loaded reports the worktree of that name only if it already exists, without
// creating one or taking a reference.
func (m *Manager) loaded(name string) (*Worktree, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	wt, ok := m.worktrees[name]
	return wt, ok
}

// ResolveSender returns the named worktree's ChatClient as a message sender for
// the work engine's follow-ups, plus a release func that drops the worktree
// reference once the send completes. Implements work.SenderResolver so each work's
// automatic messages route to the worktree the work runs in.
func (m *Manager) ResolveSender(name string) (work.MessageSender, func(), error) {
	wt, err := m.Get(name)
	if err != nil {
		return nil, nil, fmt.Errorf("get worktree %q for message sender: %w", name, err)
	}
	return wt.ChatClient, func() { m.Release(wt) }, nil
}

// AddSessionChangeListener registers a listener on every worktree's session
// store — the ones already built and the ones built later. For state that is
// keyed by session but owned elsewhere: the work detail's usage aggregation and
// the work list's activity, which have to be told when a session they read
// changed. The work engine is not one of them: it needs to know which worktree
// a deleted session was in, and is wired per worktree instead (sessionDeletions).
//
// The already-built ones are not a formality. Worktrees are created lazily by
// whoever needs one first, and the engine resolves senders for work it restarts
// while the server is still wiring itself up — so the main worktree can exist
// before this call. Skipping it would leave that worktree's usage frozen for the
// whole process, with nothing to show that it happened.
//
// Each listener is added once, while the server wires itself up: a listener
// registered twice would see every session change twice.
func (m *Manager) AddSessionChangeListener(l session.OnChangeListener) {
	// One lock covers both halves, and Get registers a new worktree inside the
	// same critical section that inserts it into the map. Otherwise a worktree
	// being created right now would be missed by both halves or taken by both.
	m.mu.Lock()
	defer m.mu.Unlock()

	m.sessionChangeListeners = append(m.sessionChangeListeners, l)
	for _, wt := range m.worktrees {
		wt.SessionStore.AddOnChangeListener(l)
	}
}

func (m *Manager) Start() error {
	// Before the watcher, so that the first thing anything can ask about a
	// question is answered from disk rather than from an empty map.
	m.rebuildQuestionIndex()
	return m.WorktreeWatcher.Start()
}

// Get returns (or creates) the worktree for the given name and increments the reference count.
//
// Only one worktree is ever built per data directory at a time (see writers):
// a caller that finds another one loading it waits for that load rather than
// build a second store beside it, and one that finds the previous worktree of
// the name still stopping waits for it to let go of the directory.
func (m *Manager) Get(name string) (*Worktree, error) {
	workDir, err := m.registry.Resolve(name)
	if err != nil {
		return nil, err
	}

	dir := m.dataDirFor(name)
	claim, existing, err := m.claimDataDir(name, dir)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	// Create outside the lock to avoid blocking other goroutines; the claim is
	// what keeps them from creating it too.
	wt, err := m.create(name, workDir, claim)
	if err != nil {
		m.mu.Lock()
		claim.loadedLocked()
		m.mu.Unlock()
		return nil, err
	}

	m.mu.Lock()
	claim.loadedLocked()
	if gen := m.shellsDeleted[name]; gen != wt.shellsGen || gen%2 == 1 {
		// Loaded across the deletion of its worktree's Shells: what it read
		// is gone from disk, or going. Nothing else can reach this Store yet,
		// so this takes no lock anybody holds; and no Shell can be created
		// in it before the deletion is over, which keeps it refused.
		wt.Shells.Forget()
	}
	m.worktrees[name] = wt
	wt.refCount = 1
	// In the same critical section as the insertion, for the reason
	// AddSessionChangeListener gives: the two halves must not overlap.
	for _, l := range m.sessionChangeListeners {
		wt.SessionStore.AddOnChangeListener(l)
	}
	slog.Info("worktree created", "name", name, "workDir", workDir)
	m.mu.Unlock()

	return wt, nil
}

// dataDirWriter is the claim one writer — a worktree, or a write made with no
// store — takes on a data directory: see Manager.writers.
type dataDirWriter struct {
	// loading is true from the claim until its worktree is in the loaded map,
	// or failed to open. Guarded by Manager.mu.
	loading bool
	// loaded is closed when loading ends.
	loaded chan struct{}
	// released is closed when the claim is given up: nothing it covered can
	// write to the directory any more.
	released chan struct{}
}

func newDataDirWriter() *dataDirWriter {
	return &dataDirWriter{loading: true, loaded: make(chan struct{}), released: make(chan struct{})}
}

// loadedLocked ends the claim's loading. Must be called with Manager.mu held.
func (c *dataDirWriter) loadedLocked() {
	c.loading = false
	close(c.loaded)
}

// claimDataDir makes the caller the one writer of dir, or hands back the
// worktree already loaded there with a reference taken. While another claim
// holds the directory it waits: for a load in progress, until that worktree is
// loaded (and then returns it) or failed; for any other holder — a worktree
// stopping, a session deletion — until its claim is released, at most
// writerReleaseTimeout.
func (m *Manager) claimDataDir(name, dir string) (*dataDirWriter, *Worktree, error) {
	// One bound for the whole wait, however many writers come and go in it.
	var timeout <-chan time.Time
	for {
		m.mu.Lock()
		if existing, ok := m.worktrees[name]; ok {
			existing.refCount++
			slog.Debug("worktree ref incremented", "name", name, "refCount", existing.refCount)
			m.mu.Unlock()
			return nil, existing, nil
		}
		held, busy := m.writers[dir]
		if !busy {
			claim := m.newClaimLocked(dir)
			m.mu.Unlock()
			return claim, nil, nil
		}
		loading := held.loading
		m.mu.Unlock()

		if loading {
			<-held.loaded
			continue
		}
		slog.Info("waiting for the previous writer to release a worktree's data directory", "name", name)
		if timeout == nil {
			timer := time.NewTimer(writerReleaseTimeout)
			defer timer.Stop()
			timeout = timer.C
		}
		select {
		case <-held.released:
		case <-timeout:
			return nil, nil, fmt.Errorf("the data directory of worktree %q is still held by its previous writer after %s", name, writerReleaseTimeout)
		}
	}
}

// tryClaimDataDir makes the caller the one writer of dir if nothing holds it,
// and otherwise returns nil without waiting. The claim has nothing to load.
func (m *Manager) tryClaimDataDir(dir string) *dataDirWriter {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, busy := m.writers[dir]; busy {
		return nil
	}
	claim := m.newClaimLocked(dir)
	claim.loadedLocked()
	return claim
}

// newClaimLocked records a new, loading claim on dir, which nothing holds.
// Must be called with Manager.mu held.
func (m *Manager) newClaimLocked(dir string) *dataDirWriter {
	claim := newDataDirWriter()
	if m.writers == nil {
		m.writers = make(map[string]*dataDirWriter)
	}
	m.writers[dir] = claim
	return claim
}

// releaseDataDirWhenStopped gives up claim once pm has stopped writing: at
// once, ordinarily, since the caller has just shut it down; otherwise when the
// stream it gave up waiting for ends. The caller has closed the store.
func (m *Manager) releaseDataDirWhenStopped(dir string, claim *dataDirWriter, pm *process.Manager) {
	select {
	case <-pm.Stopped():
		m.releaseDataDir(dir, claim)
	default:
		slog.Warn("a stopped worktree's processes are still writing; its data directory stays claimed until they end", "dir", dir)
		go func() {
			<-pm.Stopped()
			m.releaseDataDir(dir, claim)
		}()
	}
}

// releaseDataDir gives up claim, which nothing writes under any more.
func (m *Manager) releaseDataDir(dir string, claim *dataDirWriter) {
	m.mu.Lock()
	delete(m.writers, dir)
	m.mu.Unlock()
	close(claim.released)
}

// RefCount reports how many holders wt currently has. The counter is the only
// record that a Get was matched by a Release, so without an accessor a leaked
// reference is invisible from outside this package.
func (m *Manager) RefCount(wt *Worktree) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return wt.refCount
}

// Release decrements the reference count and schedules cleanup after idleReleaseDelay.
func (m *Manager) Release(wt *Worktree) {
	m.mu.Lock()
	wt.refCount--
	refCount := wt.refCount
	slog.Debug("worktree ref decremented", "name", wt.Name, "refCount", refCount)
	m.mu.Unlock()

	if refCount == 0 {
		go func() {
			time.Sleep(idleReleaseDelay)
			m.maybeCleanup(wt)
		}()
	}
}

// ForceShutdown immediately shuts down a worktree and notifies all subscribers.
//
// The worktree's data directory is deliberately left in place. A work usually
// runs in a worktree of its own and the worktree is cleaned up once the work is
// done — so removing the data here destroyed the conversation that produced the
// result, with no way back. What is left is readable from anywhere else in the
// project (see SessionReader) and never writable: the worktree is marked
// deleted, which is what refuses everything a connection still bound to it
// might send.
//
// It is not meant to accumulate forever either: a session's data goes when the
// work item that owns it is deleted, or when the session itself is deleted.
// Both outlets go on working afterwards (see DeleteSession), and the directory
// itself goes with the last session in it (pruneEmptySessionData).
func (m *Manager) ForceShutdown(name string) {
	m.mu.Lock()
	wt, exists := m.worktrees[name]
	if exists {
		m.unloadLocked(wt)
	}
	// In the same critical section as the lookup: a load that inserts after
	// it must see the deletion as under way and forget what it read, or its
	// Store would write the deleted Shells back once the mark is lifted.
	m.bumpShellsDeletedLocked(name)
	m.mu.Unlock()

	if exists {
		wt.MarkDeleted()
		wt.NotifyAll(context.Background(), "worktree.deleted", rpc.WorktreeDeletedParams{Name: name})
		m.stopUnloaded(wt)
		slog.Info("worktree force shutdown", "name", name)
	}

	// After stopUnloaded, which is the last thing that writes shells.json,
	// and whether or not anything holds the directory: a worktree recreated
	// under the name must not inherit the Shells and what they printed.
	if err := shell.DeleteData(m.dataDirFor(name)); err != nil {
		slog.Error("failed to delete the shells of a deleted worktree", "worktree", name, "error", err)
	}
	m.bumpShellsDeleted(name)
	m.allowShells(name)

	// The directory is kept for the sessions in it, so a worktree whose sessions
	// were all deleted before it was has nothing to keep. Outside the branch
	// above: a worktree nobody had open is just as likely to be the empty one.
	//
	// Only when the directory has no writer. One that does is either a session
	// deletion, which prunes on its way out, or this worktree's processes still
	// draining past Stop — and the directory then waits for the next deletion.
	dir := m.dataDirFor(name)
	if claim := m.tryClaimDataDir(dir); claim != nil {
		m.pruneEmptySessionData(name, dir)
		m.releaseDataDir(dir, claim)
	} else {
		slog.Info("not pruning a deleted worktree's data directory while something still writes it", "worktree", name)
	}
}

func (m *Manager) Shutdown() {
	m.WorktreeWatcher.Stop()

	m.mu.Lock()
	worktrees := make([]*Worktree, 0, len(m.worktrees))
	for _, wt := range m.worktrees {
		worktrees = append(worktrees, wt)
	}
	for _, wt := range worktrees {
		m.unloadLocked(wt)
	}
	m.mu.Unlock()

	// Every Shell of every worktree at once: stopping the worktrees one after
	// another would wait out each one's Shells' grace period in turn.
	waits := make([]func(), 0, len(worktrees))
	for _, wt := range worktrees {
		waits = append(waits, wt.Shells.Close())
	}
	for _, wait := range waits {
		wait()
	}
	for _, wt := range worktrees {
		m.stopUnloaded(wt)
	}

	slog.Info("manager shutdown complete", "worktreesClosed", len(worktrees))
}

// dataDirFor is where a worktree's own state lives: its session index, its
// agent session state, its history. The main worktree ("") keeps it directly in
// the data dir; the others get a subdirectory each.
func (m *Manager) dataDirFor(name string) string {
	return dataDirFor(m.dataDir, name)
}

func dataDirFor(dataDir, name string) string {
	if name == "" {
		return dataDir
	}
	return filepath.Join(worktreesDataDir(dataDir), namePath(name))
}

func (m *Manager) worktreesDataDir() string {
	return worktreesDataDir(m.dataDir)
}

func worktreesDataDir(dataDir string) string {
	return filepath.Join(dataDir, "worktrees")
}

// sessionsDirName is the one directory every worktree's data directory has
// (see session.NewFileStore), and so what marks a directory under the worktrees
// data dir as a worktree's rather than a step of a name with a slash in it.
const sessionsDirName = "sessions"

// worktreeDataNames walks start, which is root or a directory below it, and
// returns the name of every worktree whose data directory lies beneath start.
// root is the worktrees data dir; a name is the data directory's path relative
// to it, so `fix/foo` comes back whole — with `/` between its segments, as
// every worktree name has (see namePath).
//
// A directory is a worktree's when it has a sessions directory. That is
// ambiguous in exactly one case — a worktree named `x/sessions` stores its data
// where `x` keeps its sessions — and it is read as the latter, which is the
// layout every worktree has rather than one a name would have to choose. The
// walk does not go into a sessions directory either: the sessions are there,
// not further worktrees, and there can be many.
//
// A subdirectory that cannot be read is skipped with a warning, so it does not
// hide the worktrees beside it; complete reports whether any was.
func worktreeDataNames(root, start string) (names []string, complete bool, err error) {
	complete = true
	err = filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == start {
				if errors.Is(err, fs.ErrNotExist) {
					return fs.SkipAll
				}
				return err
			}
			slog.Warn("skipping an unreadable worktree data directory", "path", path, "error", err)
			complete = false
			return fs.SkipDir
		}
		if path == start || !d.IsDir() {
			return nil
		}
		parent := filepath.Dir(path)
		if d.Name() != sessionsDirName || parent == root {
			return nil
		}
		if parent != start {
			name, _ := pathutil.ChildName(parent, root)
			names = append(names, filepath.ToSlash(name))
		}
		return fs.SkipDir
	})
	if err != nil {
		return nil, false, fmt.Errorf("read worktree data directories: %w", err)
	}
	return names, complete, nil
}

// SessionUsages implements work.SessionUsageSource, so a work item's detail can
// add up what its subtree consumed even when part of that subtree lives in a
// worktree nothing is currently using.
//
// It reads the index from disk instead of going through the worktree's session
// store, which is what makes that possible: Get would build the whole worktree —
// watchers, process manager, git watches — and hold it alive on a reference,
// because someone opened a page showing numbers.
func (m *Manager) SessionUsages(name string) (map[string]session.Usage, error) {
	dir, err := m.SessionDataDir(name)
	if err != nil {
		return nil, err
	}
	return session.ReadUsages(dir)
}

// SessionDataDir is where the named worktree's sessions are stored, whether or
// not that worktree still exists.
//
// The name may come from a stored work item or straight off the wire rather
// than from the registry — Get/Resolve is what normally vouches for it, and the
// cross-worktree read paths deliberately skip both, so that a worktree nobody
// is using (or one that is gone) still answers. So the name is checked here
// before it becomes a path: filepath.IsLocal rejects both `..` escapes and
// Windows device names (see server/AGENTS.md).
func (m *Manager) SessionDataDir(name string) (string, error) {
	if name != "" && !filepath.IsLocal(namePath(name)) {
		return "", fmt.Errorf("worktree name %q is not a directory name", name)
	}
	return m.dataDirFor(name), nil
}

// SessionReader is how one worktree reads another's sessions: the live store
// when that worktree is loaded, the index on disk when it is not — which
// includes every worktree that has been deleted.
//
// A Reader and not a Store, and that is the whole design. Sessions belonging to
// a worktree other than the one the client is in are shown, never continued:
// there is no execution environment to continue them in, and for a worktree
// that still exists the client is expected to switch to it rather than talk to
// it from outside. Refusing that is structural here rather than a rule every
// handler has to remember.
//
// Reading through the live store when there is one matters for the same reason
// SessionTurns does it: the store is the current value, and a second FileStore
// over a directory that already has one is exactly what FileStore forbids.
func (m *Manager) SessionReader(name string) (session.Reader, error) {
	if wt, ok := m.loaded(name); ok {
		return wt.SessionStore, nil
	}
	dir, err := m.SessionDataDir(name)
	if err != nil {
		return nil, err
	}
	return session.NewDirReader(dir), nil
}

// SessionProjections is the projection source of the named worktree's
// sessions, as SessionReader is their reader: the loaded worktree's own
// (Worktree.Projections), so a session it holds is read off what it keeps, or
// for a worktree that is not loaded one over its directory that keeps what it
// folds for as long as the file stays as it was folded (projection.Folds).
func (m *Manager) SessionProjections(name string) (projection.Source, error) {
	if wt, ok := m.loaded(name); ok {
		return wt.Projections, nil
	}
	dir, err := m.SessionDataDir(name)
	if err != nil {
		return nil, err
	}
	return m.folds.Source(session.NewDirReader(dir)), nil
}

// SessionSource is one worktree that still has sessions stored under it.
type SessionSource struct {
	// Name is the worktree's name; "" is the main worktree.
	Name string
	// Exists reports whether the worktree itself is still there. A source that
	// does not exist can only be read; one that does can be switched to and
	// used normally.
	//
	// A worktree recreated under the name of a deleted one exists again, and
	// inherits the stored sessions by doing so — the data is keyed by name and
	// nothing moves it. That is deliberate: the alternative is renaming
	// somebody's data behind their back to keep two eras apart, and the two
	// eras are the same branch under the same name.
	Exists bool
	// SessionCount is how many sessions are stored. A source with none is not
	// reported at all, so an emptied directory stops offering itself as a place
	// to look.
	SessionCount int
}

// SessionSources lists every worktree that still has session data, existing or
// deleted, so a client can offer them as places to read from.
func (m *Manager) SessionSources() ([]SessionSource, error) {
	existing := make(map[string]bool)
	for _, info := range m.registry.List() {
		existing[info.Name] = true
	}

	root := m.worktreesDataDir()
	nested, _, err := worktreeDataNames(root, root)
	if err != nil {
		return nil, err
	}
	names := append([]string{""}, nested...)

	sources := make([]SessionSource, 0, len(names))
	for _, name := range names {
		reader, err := m.SessionReader(name)
		if err != nil {
			// A directory whose name is not a worktree name cannot have been
			// written by us; it says nothing about the worktrees that are.
			slog.Warn("skipping an unreadable session source", "worktree", name, "error", err)
			continue
		}
		sessions, err := reader.List()
		if err != nil {
			// One unreadable worktree must not hide the sessions another has.
			slog.Warn("could not read a worktree's sessions", "worktree", name, "error", err)
			continue
		}
		if len(sessions) == 0 {
			continue
		}
		sources = append(sources, SessionSource{
			Name:         name,
			Exists:       existing[name],
			SessionCount: len(sessions),
		})
	}

	sort.Slice(sources, func(i, j int) bool { return sources[i].Name < sources[j].Name })
	return sources, nil
}

// create builds the worktree whose data directory claim holds. On failure it
// gives up the claim itself, once what it opened has stopped.
func (m *Manager) create(name, workDir string, claim *dataDirWriter) (*Worktree, error) {
	wtDataDir := m.dataDirFor(name)

	var wt *Worktree
	m.mu.Lock()
	shellsGen := m.shellsDeleted[name]
	m.mu.Unlock()
	shells := shell.Open(shell.Config{
		DataDir:      wtDataDir,
		WorkDir:      workDir,
		Integration:  m.shellIntegration,
		Allowed:      func() error { return m.shellsAllowed(name) },
		OnProcessEnd: func() { m.maybeCleanup(wt) },
	})

	sessionStore, err := m.openSessionStore(wtDataDir)
	if err != nil {
		m.releaseDataDir(wtDataDir, claim)
		return nil, fmt.Errorf("create session store: %w", err)
	}
	// Before anything can append, so no write goes unreported.
	projections := projection.Track(sessionStore)

	fsWatcher := watch.NewFSWatcher(workDir)
	gitWatcher := watch.NewGitWatcher(workDir)
	gitDiffWatcher := watch.NewGitDiffWatcher(workDir)
	sessionListWatcher := watch.NewSessionListWatcher(sessionStore, m.workStore)
	sessionDetailWatcher := watch.NewSessionDetailWatcher(sessionStore, m.workStore)
	chatMessagesWatcher := watch.NewChatMessagesWatcher(projections)
	shellListWatcher := watch.NewShellListWatcher(shells)
	shellWatcher := watch.NewShellWatcher()
	shells.SetListener(watch.NewShellListener(shellListWatcher, shellWatcher))
	// The process manager's data dir is this worktree's own (wtDataDir), so agent
	// session state lands next to the session store. MCP discovery still points at
	// the main data dir (m.dataDir), the only place server.json is written.
	processManager := process.NewManager(m.agents, name, workDir, wtDataDir, m.dataDir, sessionStore, projections, m.leaseBudgets)
	processManager.SetStreamSink(chatMessagesWatcher)
	processManager.SetWorkLookup(m.workStore)
	sessionListWatcher.SetViewingChecker(chatMessagesWatcher)
	processManager.SetOnStateChange(sessionListWatcher.HandleProcessStateChange)
	if m.workEngine != nil {
		sessionStore.AddOnChangeListener(sessionDeletions{engine: m.workEngine, worktree: name})
	}

	chatClient := chat.NewClient(sessionStore, projections, processManager)
	if m.workEngine != nil {
		// Every way a posted question stops waiting goes through the chat
		// client, whichever caller asked for it, so this is where the engine
		// learns of it — not at each of those callers.
		chatClient.SetOnQuestionsSettled(m.workEngine.HandleQuestionsSettled)
	}

	permissionReviews := permreview.New(permreview.Config{
		Store:       sessionStore,
		Chat:        chatClient,
		Processes:   processManager,
		Engine:      m.reviewerEngine,
		WorkDir:     workDir,
		ProjectRoot: m.registry.MainDir(),
	})
	processManager.SetPermissionRouter(permissionReviews.HandlePermissionRequest)
	engine := m.workEngine
	// The raw change, unsettled: the permission reviews let go of a request
	// that is over, and the work engine retries changes a held turn refused.
	processManager.SetOnTurnChanged(func(sessionID string) {
		permissionReviews.HandleTurnChanged(sessionID)
		if engine != nil {
			engine.HandleTurnChanged(sessionID)
		}
	})
	sessionStore.AddOnChangeListener(permissionReviews)

	// Both hear a turn *ending*, not every state change: a settled ending is
	// the only thing about a session they act on, and the settling is the
	// session layer's job (session.TurnSettler). One settled answer, told to
	// both — the work engine for a work's session, the permission reviews for
	// a reviewer's; neither acts on the other's sessions.
	processManager.SetOnTurnEnded(func(end session.TurnEnd) {
		if engine != nil {
			engine.HandleTurnEnded(end.SessionID, end.Outcome)
		}
		permissionReviews.HandleTurnEnded(end)
	})

	wt = &Worktree{
		Name:                 name,
		WorkDir:              workDir,
		DataDir:              wtDataDir,
		SessionStore:         sessionStore,
		Projections:          projections,
		FSWatcher:            fsWatcher,
		GitWatcher:           gitWatcher,
		GitDiffWatcher:       gitDiffWatcher,
		SessionListWatcher:   sessionListWatcher,
		SessionDetailWatcher: sessionDetailWatcher,
		ChatMessagesWatcher:  chatMessagesWatcher,
		ShellListWatcher:     shellListWatcher,
		ShellWatcher:         shellWatcher,
		ProcessManager:       processManager,
		ChatClient:           chatClient,
		PermissionReviews:    permissionReviews,
		Shells:               shells,
		shellsGen:            shellsGen,
		watchers:             []watch.Watcher{fsWatcher, gitWatcher, gitDiffWatcher, sessionListWatcher, sessionDetailWatcher, chatMessagesWatcher, shellListWatcher, shellWatcher},
		subscribers:          make(map[watch.Notifier]struct{}),
		writer:               claim,
	}

	processManager.SetOnProcessEnd(func() {
		m.maybeCleanup(wt)
	})

	if err := wt.Start(); err != nil {
		// Start has stopped the watchers it started; the rest is what Stop does
		// after them. The store is closed rather than abandoned: it holds the
		// directory's claim, and an abandoned one would keep its flush timer.
		permissionReviews.Close()
		processManager.Shutdown()
		if closeErr := sessionStore.Close(); closeErr != nil {
			slog.Error("failed to write the session index of a worktree that failed to start", "worktree", name, "error", closeErr)
		}
		m.releaseDataDirWhenStopped(wtDataDir, claim, processManager)
		return nil, fmt.Errorf("start worktree: %w", err)
	}

	return wt, nil
}

// openSessionStore opens the store over a worktree's data directory, making the
// directory if it is not there yet.
//
// The making is done under dataDirMu, for reading, because the directory's
// parents may be on their way out: a slash in a name puts this worktree's data
// under directories other worktrees' names run through (`fix/b` under `fix`),
// and pruning one of those removes them once they look empty. Once the sessions
// directory exists the parents are not empty, and every later write lands
// inside a directory pruning will see — so only the making needs covering, and
// the store's own opening (which reads every session's history) is left
// outside, where it holds up nobody.
func (m *Manager) openSessionStore(dir string) (*session.FileStore, error) {
	m.dataDirMu.RLock()
	err := os.MkdirAll(filepath.Join(dir, sessionsDirName), 0755)
	m.dataDirMu.RUnlock()
	if err != nil {
		return nil, err
	}
	return newFileStore(dir)
}

// newFileStore is session.NewFileStore, replaced by tests that need to see when
// a store is opened.
var newFileStore = session.NewFileStore

// maybeCleanup cleans up the worktree if it's idle and matches the given pointer.
func (m *Manager) maybeCleanup(target *Worktree) {
	m.mu.Lock()
	shouldStop := m.shouldCleanupLocked(target)
	m.mu.Unlock()

	if shouldStop {
		m.stopUnloaded(target)
		slog.Info("worktree idle cleanup", "name", target.Name)
	}
}

// shouldCleanupLocked checks if the worktree should be cleaned up and removes it from the map if so.
// Returns true if the caller should call wt.Stop().
// Must be called with m.mu held.
func (m *Manager) shouldCleanupLocked(wt *Worktree) bool {
	current, exists := m.worktrees[wt.Name]
	if !exists || current != wt {
		return false
	}

	if wt.refCount > 0 || wt.ProcessManager.ProcessCount() > 0 || wt.Shells.ProcessCount() > 0 {
		slog.Debug("worktree cleanup skipped",
			"name", wt.Name,
			"refCount", wt.refCount,
			"processCount", wt.ProcessManager.ProcessCount(),
			"shellProcessCount", wt.Shells.ProcessCount())
		return false
	}

	m.unloadLocked(wt)
	return true
}

// unloadLocked takes wt out of the loaded worktrees, to be stopped by
// stopUnloaded. Until then it is still among the worktrees ReleaseProfile
// looks at. Must be called with m.mu held.
func (m *Manager) unloadLocked(wt *Worktree) {
	delete(m.worktrees, wt.Name)
	if m.stopping == nil {
		m.stopping = make(map[*Worktree]struct{})
	}
	m.stopping[wt] = struct{}{}
}

// stopUnloaded stops a worktree unloadLocked took out, and forgets it once
// nothing under it is running — or once Stop gave up waiting on a CLI that
// would not let go of its output (process.Manager.Shutdown's drain timeout),
// which by then has been killed, so ReleaseProfile stops seeing it too.
//
// The data directory's claim outlives that last case: the stream Stop gave up
// on still writes whatever the CLI leaves in its pipe, and a store opened
// beside it would be overwritten. So it is released on the process manager's
// own word, not on Stop's return.
func (m *Manager) stopUnloaded(wt *Worktree) {
	wt.Stop()
	m.mu.Lock()
	delete(m.stopping, wt)
	m.mu.Unlock()
	if wt.writer != nil {
		m.releaseDataDirWhenStopped(wt.DataDir, wt.writer, wt.ProcessManager)
	}
}
