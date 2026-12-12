//go:build !windows

package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
	"github.com/pockode/server/shell"
)

func shellManager(t *testing.T, name string) (*Manager, *Registry) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", bash)
	repo := initGitRepo(t)
	dataDir := t.TempDir()
	registry := NewRegistry(repo, dataDir)
	if _, _, err := registry.EnsureWorktree(name); err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}
	m := NewManager(registry, agent.NewRegistry(), dataDir, session.LeaseBudgets{})
	t.Cleanup(m.Shutdown)
	return m, registry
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

func shellProcess(s *shell.Shell) shell.State { return s.Item().Process }

// outputHas reports whether the running block has printed line.
func outputHas(s *shell.Shell, line string) bool {
	var has bool
	s.Snapshot(0, func(sn shell.Snapshot) {
		has = sn.Output != nil && slices.Contains(sn.Output.Lines, line)
	})
	return has
}

// A Shell's process keeps its worktree loaded with nobody bound to it, and
// its end lets the worktree go.
func TestShellProcessKeepsTheWorktreeLoaded(t *testing.T) {
	m, _ := shellManager(t, "feature-x")
	wt, err := m.Get("feature-x")
	if err != nil {
		t.Fatal(err)
	}
	s, err := wt.Shells.Create()
	if err != nil {
		t.Fatal(err)
	}
	// Busy comes as the command is written, and its S before the shell has
	// handed the terminal to the command's group: a Kill before then is
	// refused, or ends the shell (docs/shell.md, "Kill"). So the command
	// says once it holds the terminal.
	if _, _, err := s.Run(`sh -c 'echo started; exec sleep 30'`); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the command to start", func() bool { return outputHas(s, "started") })
	if n := m.RunningShellCommands(); n != 1 {
		t.Errorf("RunningShellCommands = %d, want 1", n)
	}

	m.Release(wt)
	m.maybeCleanup(wt)
	if _, ok := m.loaded("feature-x"); !ok {
		t.Fatal("the worktree was unloaded under a running Shell")
	}

	if err := s.Kill(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "ready", func() bool { return shellProcess(s) == shell.Ready })
	if n := m.RunningShellCommands(); n != 0 {
		t.Errorf("RunningShellCommands = %d at the prompt, want 0", n)
	}
	if _, _, err := s.Run("exit"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the worktree to be unloaded", func() bool {
		_, ok := m.loaded("feature-x")
		return !ok
	})
}

func TestDeletingAWorktreeStopsAndDeletesItsShells(t *testing.T) {
	m, registry := shellManager(t, "feature-x")
	wt, err := m.Get("feature-x")
	if err != nil {
		t.Fatal(err)
	}
	s, err := wt.Shells.Create()
	if err != nil {
		t.Fatal(err)
	}
	runID, _, err := s.Run("sleep 30")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "busy", func() bool { return shellProcess(s) == shell.Busy })

	// A removal that fails: the Shells stay stopped, with their history, and
	// are usable again.
	abort := m.StopShells("feature-x")
	if live := shellProcess(s); live != shell.None {
		t.Errorf("StopShells returned with the process %s", live)
	}
	records, _, err := s.Records(0, 10)
	if err != nil || len(records) != 1 || records[0].RunID != runID || records[0].Outcome != shell.OutcomeStopped {
		t.Fatalf("records = %+v, %v; want the block stopped", records, err)
	}
	if _, err := wt.Shells.Create(); !errors.Is(err, shell.ErrWorktreeDeleting) {
		t.Errorf("Create while deleting = %v, want ErrWorktreeDeleting", err)
	}
	if _, _, err := s.Run("true"); !errors.Is(err, shell.ErrWorktreeDeleting) {
		t.Errorf("Run while deleting = %v, want ErrWorktreeDeleting", err)
	}
	abort()
	if _, _, err := s.Run("true"); err != nil {
		t.Errorf("Run after the deletion was aborted = %v", err)
	}

	// A removal that succeeds.
	m.StopShells("feature-x")
	if err := registry.Delete("feature-x"); err != nil {
		t.Fatal(err)
	}
	m.Release(wt)
	m.ForceShutdown("feature-x")
	if _, err := os.Stat(filepath.Join(m.dataDirFor("feature-x"), "shells")); !os.IsNotExist(err) {
		t.Errorf("the deleted worktree's shells are still on disk: %v", err)
	}
	if err := m.shellsAllowed("feature-x"); err != nil {
		t.Errorf("a worktree created again under the name is refused Shells: %v", err)
	}
}

// On shutdown every Shell of every worktree is stopped at once, so the 2 s
// grace a command ignoring the hangup gets is waited out once, not once per
// worktree.
func TestShutdownStopsEveryShellAtOnce(t *testing.T) {
	m, registry := shellManager(t, "feature-x")
	if _, _, err := registry.EnsureWorktree("feature-y"); err != nil {
		t.Fatal(err)
	}
	var shells []*shell.Shell
	for _, name := range []string{"feature-x", "feature-y"} {
		wt, err := m.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		s, err := wt.Shells.Create()
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Run(`trap "" HUP; echo armed; sleep 30`); err != nil {
			t.Fatal(err)
		}
		shells = append(shells, s)
	}
	for _, s := range shells {
		waitUntil(t, "the trap", func() bool { return outputHas(s, "armed") })
	}

	start := time.Now()
	m.Shutdown()
	// One grace is 2 s; two in turn would be 4.
	if elapsed := time.Since(start); elapsed > 3900*time.Millisecond {
		t.Errorf("Shutdown took %s; the worktrees' Shells were stopped one after another", elapsed)
	}
	for _, s := range shells {
		records, _, err := s.Records(0, 10)
		if err != nil || len(records) != 1 || records[0].Outcome != shell.OutcomeStopped {
			t.Errorf("records = %+v, %v; want the block stopped", records, err)
		}
	}
}

// Two deletions of one worktree at once: the one that fails must not lift
// what the other still needs.
func TestStopShellsCountsDeletions(t *testing.T) {
	m, _ := shellManager(t, "feature-x")
	abortA := m.StopShells("feature-x")
	abortB := m.StopShells("feature-x")
	abortB()
	abortB()
	if err := m.shellsAllowed("feature-x"); !errors.Is(err, shell.ErrWorktreeDeleting) {
		t.Errorf("after one of two deletions failed: %v, want still refused", err)
	}
	abortA()
	if err := m.shellsAllowed("feature-x"); err != nil {
		t.Errorf("after both failed: %v", err)
	}
}

// A worktree whose Shells were read before its deletion deleted them is not
// loaded with them, and can have Shells of its own.
func TestAWorktreeLoadedAcrossItsDeletionWritesNoShells(t *testing.T) {
	m, _ := shellManager(t, "feature-x")
	wt, err := m.Get("feature-x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Shells.Create(); err != nil {
		t.Fatal(err)
	}
	m.Release(wt)
	m.ForceShutdown("feature-x")

	// The deletion lands while this load is under way: after its Shells were
	// read (shell.Open comes before the session store is opened).
	open := newFileStore
	newFileStore = func(dir string) (*session.FileStore, error) {
		m.bumpShellsDeleted("feature-x")
		m.bumpShellsDeleted("feature-x")
		return open(dir)
	}
	t.Cleanup(func() { newFileStore = open })
	wt, err = m.Get("feature-x")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Release(wt)
	if items := wt.Shells.List(); len(items) != 0 {
		t.Errorf("List = %+v, want the deleted Shell forgotten", items)
	}
	s, err := wt.Shells.Create()
	if err != nil {
		t.Fatal(err)
	}
	if items := wt.Shells.List(); len(items) != 1 || items[0].ID != s.ID() {
		t.Errorf("List = %+v, want the new Shell alone", items)
	}
}
