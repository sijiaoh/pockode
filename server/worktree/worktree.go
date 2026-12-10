package worktree

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/pockode/server/chat"
	"github.com/pockode/server/permreview"
	"github.com/pockode/server/process"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/session"
	"github.com/pockode/server/shell"
	"github.com/pockode/server/watch"
)

// Worktree holds all resources (session store, watchers, processes) for a single worktree.
type Worktree struct {
	Name    string
	WorkDir string
	// DataDir is this worktree's own data directory — where its session store
	// and everything that hangs off a session (history, attachments) lives. The
	// main worktree's is the server's data dir; a named one gets a directory of
	// its own under it.
	DataDir      string
	SessionStore session.Store
	// Projections is what SessionStore's histories say, kept current as they
	// are written for the sessions a process or a chat subscriber holds
	// (projection.Live).
	Projections          *projection.Live
	FSWatcher            *watch.FSWatcher
	GitWatcher           *watch.GitWatcher
	GitDiffWatcher       *watch.GitDiffWatcher
	SessionListWatcher   *watch.SessionListWatcher
	SessionDetailWatcher *watch.SessionDetailWatcher
	ChatMessagesWatcher  *watch.ChatMessagesWatcher
	ShellListWatcher     *watch.ShellListWatcher
	ShellWatcher         *watch.ShellWatcher
	ProcessManager       *process.Manager
	ChatClient           *chat.Client
	PermissionReviews    *permreview.Service
	// Shells are the worktree's Shells (docs/shell.md). A Shell's process
	// keeps the worktree loaded, and is stopped with it. Nil only for a
	// worktree built outside the manager, which Stop allows for.
	Shells *shell.Store
	// shellsGen is Manager.shellsDeleted for this name before Shells was read.
	shellsGen uint64

	watchers []watch.Watcher // for unified lifecycle management

	// writer is the claim on DataDir this worktree's store was opened under,
	// given up once it has stopped (Manager.stopUnloaded). Nil for a worktree
	// built outside the manager.
	writer *dataDirWriter

	// deleted is set when the worktree this holds was removed from disk. The
	// object outlives that moment — connections are still bound to it, and its
	// session store still reads — so it is what tells those connections that
	// nothing here may be written to or talked to any more. See
	// Manager.ForceShutdown and the guard in ws.
	deleted atomic.Bool

	mu          sync.Mutex // protects subscribers only
	refCount    int        // protected by Manager.mu, not Worktree.mu
	subscribers map[watch.Notifier]struct{}
}

// MarkDeleted records that the worktree is gone from disk.
func (w *Worktree) MarkDeleted() {
	w.deleted.Store(true)
}

// Deleted reports whether the worktree this object stands for is gone.
//
// The answer is about this instance and not about the name: deleting a worktree
// drops it from the manager's map, so a worktree recreated under the same name
// is a new object that is not deleted, while this one stays deleted for as long
// as anything still holds it.
func (w *Worktree) Deleted() bool {
	return w.deleted.Load()
}

// DeleteSession stops the session's process and deletes it, together with its
// permission reviewer, whose process is stopped too. The store removes the
// reviewer on its own (session.Store.Delete); only the worktree has the
// processes, so this is the one way a session with a live process is deleted.
func (w *Worktree) DeleteSession(ctx context.Context, sessionID string) error {
	reviewer, hasReviewer, err := session.FindPermissionReviewer(w.SessionStore, sessionID)
	if err != nil {
		return fmt.Errorf("find permission reviewer of %s: %w", sessionID, err)
	}
	if hasReviewer {
		w.ProcessManager.Close(reviewer.ID)
	}
	w.ProcessManager.Close(sessionID)
	return w.SessionStore.Delete(ctx, sessionID)
}

func (w *Worktree) Subscribe(notifier watch.Notifier) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.subscribers[notifier] = struct{}{}
}

func (w *Worktree) Unsubscribe(notifier watch.Notifier) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.subscribers, notifier)
}

func (w *Worktree) NotifyAll(ctx context.Context, method string, params any) {
	w.mu.Lock()
	notifiers := make([]watch.Notifier, 0, len(w.subscribers))
	for notifier := range w.subscribers {
		notifiers = append(notifiers, notifier)
	}
	w.mu.Unlock()

	n := watch.Notification{Method: method, Params: params}
	for _, notifier := range notifiers {
		notifier.Notify(ctx, n)
	}
}

func (w *Worktree) SubscriberCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.subscribers)
}

func (w *Worktree) Start() error {
	for i, watcher := range w.watchers {
		if err := watcher.Start(); err != nil {
			// Rollback: stop already started watchers
			for j := i - 1; j >= 0; j-- {
				w.watchers[j].Stop()
			}
			return fmt.Errorf("start watcher: %w", err)
		}
	}
	return nil
}

// Stop blocks until nothing under this worktree is still running: both halves
// wait for their own background goroutines to return, so a returned Stop means
// the data directory and the work tree are free to be torn down. Watchers go
// first because they are the half that polls the work tree; the processes then
// get however long they need to drain. The permission reviews go before
// them, so that no timeout fires into a process on its way out. The session
// store closes last, after the processes' endings have been folded into it, so
// what it still held in memory is on disk before anything reads the file in its
// place. The Shells' processes are told to stop first and waited for last, so
// their grace period runs beside the rest rather than before it.
func (w *Worktree) Stop() {
	waitShells := func() {}
	if w.Shells != nil {
		waitShells = w.Shells.Close()
	}
	defer waitShells()
	for _, watcher := range w.watchers {
		watcher.Stop()
	}
	if w.PermissionReviews != nil {
		w.PermissionReviews.Close()
	}
	w.ProcessManager.Shutdown()
	if w.SessionStore != nil {
		if err := w.SessionStore.Close(); err != nil {
			slog.Error("failed to write the session index on worktree stop", "worktree", w.Name, "error", err)
		}
	}
}

// Watchers returns all watchers managed by this worktree.
func (w *Worktree) Watchers() []watch.Watcher {
	return w.watchers
}
