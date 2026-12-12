//go:build !windows

package shell

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// recorder is an Observer that keeps what it heard.
type recorder struct {
	blocks  []Block
	fails   []StartFailure
	cwds    []string
	output  int
	exited  bool
	changes int
}

func (r *recorder) LiveChanged()               { r.changes++ }
func (r *recorder) OutputChanged(string, int)  { r.output++ }
func (r *recorder) CwdChanged(dir string)      { r.cwds = append(r.cwds, dir) }
func (r *recorder) BlockEnded(b Block)         { r.blocks = append(r.blocks, b) }
func (r *recorder) StartFailed(f StartFailure) { r.fails = append(r.fails, f) }
func (r *recorder) Exited()                    { r.exited = true }

type harness struct {
	t    *testing.T
	lock sync.Mutex
	rec  *recorder
	p    *Process
	dir  string
	home string
}

// startShell starts kind with a HOME of its own, so the developer's startup
// files are not what is tested. files are written into that HOME first.
func startShell(t *testing.T, kind Kind, files map[string]string) *harness {
	t.Helper()
	path, err := exec.LookPath(string(kind))
	if err != nil {
		t.Skipf("%s is not installed", kind)
	}
	home := t.TempDir()
	for name, content := range files {
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("SHELL", path)
	os.Unsetenv("ZDOTDIR")
	integration, err := WriteIntegration(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, dir: t.TempDir(), home: home}
	h.rec = &recorder{}
	h.lock.Lock()
	h.p, err = Start(Options{Dir: h.dir, Integration: integration, Lock: &h.lock, Observer: h.rec})
	h.lock.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if h.p.Kind() != kind {
		t.Fatalf("started %s, want %s", h.p.Kind(), kind)
	}
	t.Cleanup(func() {
		h.lock.Lock()
		h.p.Stop()
		h.lock.Unlock()
		<-h.p.Done()
	})
	return h
}

// waitFor polls cond with the lock held.
func (h *harness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		h.lock.Lock()
		ok := cond()
		h.lock.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			h.lock.Lock()
			defer h.lock.Unlock()
			h.t.Fatalf("timed out waiting for %s; live %+v, blocks %+v", what, h.p.Live(), h.rec.blocks)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitOutput waits for the running block to print line.
func (h *harness) waitOutput(line string) {
	h.t.Helper()
	h.waitFor("output "+line, func() bool {
		out, ok := h.p.Output(0)
		return ok && slices.Contains(out.Lines, line)
	})
}

func (h *harness) waitReady() {
	h.t.Helper()
	h.waitFor("ready", func() bool { return h.p.state == Ready })
}

func (h *harness) run(command string) (string, bool) {
	h.t.Helper()
	h.lock.Lock()
	defer h.lock.Unlock()
	id, queued, err := h.p.Run(command)
	if err != nil {
		h.t.Fatalf("Run(%q): %v", command, err)
	}
	return id, queued
}

// block waits for the block of runID to end.
func (h *harness) block(runID string) Block {
	h.t.Helper()
	var found Block
	h.waitFor("block "+runID, func() bool {
		for _, b := range h.rec.blocks {
			if b.RunID == runID {
				found = b
				return true
			}
		}
		return false
	})
	return found
}

// ended reports whether the block of runID ends within d.
func (h *harness) ended(runID string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		h.lock.Lock()
		for _, b := range h.rec.blocks {
			if b.RunID == runID {
				h.lock.Unlock()
				return true
			}
		}
		h.lock.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// waitWritten waits until nothing waits to be written to the shell but a
// Ctrl-C writeLoop holds, and the terminal's input queue is empty: what was
// written has been read, and that Ctrl-C goes within an input poll.
func (h *harness) waitWritten() {
	h.t.Helper()
	h.waitFor("the input to be read", func() bool {
		h.p.writesMu.Lock()
		pending := len(h.p.writes) > 0 || h.p.interrupt != nil
		h.p.writesMu.Unlock()
		if pending {
			return false
		}
		// An error is a terminal closed under the poll: the shell has
		// ended, and nothing more will be read.
		fd, err := h.p.pty.openSlave()
		if err != nil {
			return true
		}
		defer unix.Close(fd)
		n, err := inputQueued(fd)
		return err != nil || n == 0
	})
}

func (h *harness) do(f func(p *Process) error) error {
	h.lock.Lock()
	defer h.lock.Unlock()
	return f(h.p)
}

var shells = []Kind{Bash, Zsh}

func eachShell(t *testing.T, f func(t *testing.T, kind Kind)) {
	for _, kind := range shells {
		t.Run(string(kind), func(t *testing.T) { f(t, kind) })
	}
}

func TestProcessRunsCommands(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()

		id, queued := h.run(`printf '\033[32mok\033[0m\n'; echo second`)
		if queued {
			t.Fatal("a command for a ready shell was queued")
		}
		b := h.block(id)
		if b.Outcome != OutcomeExited || b.ExitCode == nil || *b.ExitCode != 0 {
			t.Fatalf("block %+v", b)
		}
		if want := []string{"\x1b[32mok\x1b[0m", "second"}; !reflect.DeepEqual(b.Output, want) {
			t.Fatalf("output %q, want %q", b.Output, want)
		}
		if b.Cwd != h.dir || b.StartedAt.IsZero() || b.SubmittedAt.IsZero() {
			t.Fatalf("block %+v", b)
		}

		h.waitReady()
		b = h.block(first(h.run("false")))
		if b.ExitCode == nil || *b.ExitCode != 1 || len(b.Output) != 0 {
			t.Fatalf("false: %+v", b)
		}

		// cd carries over to the next command, and F reports it.
		sub := filepath.Join(h.dir, "a;b\\c")
		if err := os.Mkdir(sub, 0700); err != nil {
			t.Fatal(err)
		}
		h.waitReady()
		b = h.block(first(h.run(`cd 'a;b\c'`)))
		if real, _ := filepath.EvalSymlinks(sub); b.EndCwd != sub && b.EndCwd != real {
			t.Fatalf("end cwd %q, want %q", b.EndCwd, sub)
		}
		h.waitReady()
		b = h.block(first(h.run("pwd")))
		if b.Cwd != b.EndCwd || len(b.Output) != 1 || b.Output[0] != b.Cwd {
			t.Fatalf("pwd: %+v", b)
		}

		// The editor variables are set after the user's files.
		h.waitReady()
		b = h.block(first(h.run(`echo "$PAGER $GIT_EDITOR $TERM ${POCKODE_SHELL_NONCE_FD-unset}"`)))
		if want := []string{"cat false xterm-256color unset"}; !reflect.DeepEqual(b.Output, want) {
			t.Fatalf("env: %q", b.Output)
		}
	})
}

func first(id string, _ bool) string { return id }

func TestProcessNotRun(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		b := h.block(first(h.run("if then fi )")))
		if b.Outcome != OutcomeNotRun || b.Output != nil || !b.StartedAt.IsZero() {
			t.Fatalf("syntax error: %+v", b)
		}

		// An unfinished quote is a continuation prompt: busy, and input
		// finishes the line.
		h.waitReady()
		id, _ := h.run(`echo "a`)
		time.Sleep(300 * time.Millisecond)
		if err := h.do(func(p *Process) error {
			if p.state != Busy {
				t.Fatalf("state %s at a continuation prompt", p.state)
			}
			return p.Input(`b"`)
		}); err != nil {
			t.Fatal(err)
		}
		b = h.block(id)
		if b.Outcome != OutcomeExited || !reflect.DeepEqual(b.Output, []string{"a", "b"}) {
			t.Fatalf("continued: %+v", b)
		}
	})
}

func TestProcessQueue(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		// Queued while starting.
		a, queued := h.run("echo a")
		if !queued {
			t.Fatal("a command for a starting shell was not queued")
		}
		if b := h.block(a); !reflect.DeepEqual(b.Output, []string{"a"}) {
			t.Fatalf("a: %+v", b)
		}

		// Lined up behind a running command.
		h.waitReady()
		sleep, _ := h.run("sleep 0.5")
		ids := []string{}
		h.waitFor("sleep started", func() bool { return h.p.run != nil && h.p.run.out != nil })
		if err := h.do(func(p *Process) error { _, _, err := p.Run("echo x"); return err }); !errors.Is(err, ErrBusy) {
			t.Fatalf("Run while busy with an empty queue: %v", err)
		}
		if err := h.do(func(p *Process) error {
			// Queue only behind something queued: put the first in directly.
			p.queue = append(p.queue, Queued{RunID: newRunID(), Command: "echo 1", SubmittedAt: time.Now(), cwd: p.cwd})
			ids = append(ids, p.queue[0].RunID)
			for i := 2; i <= MaxQueued; i++ {
				id, queued, err := p.Run("echo " + string(rune('0'+i%10)))
				if err != nil || !queued {
					t.Fatalf("queue %d: %v %v", i, queued, err)
				}
				ids = append(ids, id)
			}
			_, _, err := p.Run("echo full")
			return err
		}); !errors.Is(err, ErrQueueFull) {
			t.Fatalf("17th: %v", err)
		}
		h.block(sleep)
		for i, id := range ids {
			if b := h.block(id); b.Outcome != OutcomeExited || len(b.Output) != 1 {
				t.Fatalf("queued %d: %+v", i, b)
			}
		}
	})
}

func TestProcessInterruptAndKill(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		if err := h.do(func(p *Process) error { return p.Kill() }); !errors.Is(err, ErrNotRunning) {
			t.Fatalf("Kill at the prompt: %v", err)
		}
		// The command's S comes before the shell hands the terminal to the
		// command's group, and until then a Ctrl-C or a Kill reaches the
		// shell: the command says once it holds the terminal.
		started := `sh -c 'echo started; exec sleep 30'`
		id, _ := h.run(started)
		h.waitOutput("started")
		if err := h.do(func(p *Process) error { return p.Control(Interrupt) }); err != nil {
			t.Fatal(err)
		}
		if b := h.block(id); b.ExitCode == nil || *b.ExitCode != 130 {
			t.Fatalf("Ctrl-C: %+v", b)
		}

		h.waitReady()
		id, _ = h.run(started)
		h.waitOutput("started")
		if err := h.do(func(p *Process) error { return p.Kill() }); err != nil {
			t.Fatal(err)
		}
		if b := h.block(id); b.ExitCode == nil || *b.ExitCode != 137 {
			t.Fatalf("Kill: %+v", b)
		}

		// Ctrl-D ends a program reading the terminal. Before the command
		// holds the terminal, it may still be in the line editor's modes,
		// which echo the Ctrl-D.
		h.waitReady()
		id, _ = h.run(`sh -c 'echo started; exec cat'`)
		h.waitOutput("started")
		if err := h.do(func(p *Process) error {
			if err := p.Input("hello"); err != nil {
				return err
			}
			return p.Control(EOF)
		}); err != nil {
			t.Fatal(err)
		}
		if b := h.block(id); b.ExitCode == nil || *b.ExitCode != 0 || !reflect.DeepEqual(b.Output, []string{"started", "hello", "hello"}) {
			t.Fatalf("cat: %+v", b)
		}
	})
}

func TestProcessMaskedInput(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		if h.p.Live().MaskedInput {
			t.Fatal("masked at the prompt")
		}
		id, _ := h.run(`stty -echo; read line; stty echo; echo "got $line"`)
		h.waitFor("masked", func() bool { return h.p.Live().MaskedInput })
		if err := h.do(func(p *Process) error { return p.Input("secret") }); err != nil {
			t.Fatal(err)
		}
		b := h.block(id)
		if !reflect.DeepEqual(b.Output, []string{"got secret"}) {
			t.Fatalf("output %q", b.Output)
		}
		h.lock.Lock()
		masked := h.p.Live().MaskedInput
		h.lock.Unlock()
		if masked {
			t.Fatal("still masked after the block")
		}
	})
}

func TestProcessFullScreen(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		id, _ := h.run(`printf 'in\n\033[?1049hdrawn'; sleep 0.5; printf '\033[?1049lout\n'`)
		h.waitFor("full screen", func() bool { return h.p.Live().FullScreen })
		b := h.block(id)
		if !b.FullScreen || !reflect.DeepEqual(b.Output, []string{"in", "out"}) {
			t.Fatalf("block %+v", b)
		}
	})
}

func TestProcessTypedAhead(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		id, _ := h.run("sleep 0.5")
		h.waitFor("started", func() bool { return h.p.run != nil && h.p.run.out != nil })
		if err := h.do(func(p *Process) error { return p.Input("echo typed") }); err != nil {
			t.Fatal(err)
		}
		h.block(id)
		h.waitFor("the typed line's block", func() bool {
			n := len(h.rec.blocks)
			return n >= 2 && h.rec.blocks[n-1].Command == "" && h.rec.blocks[n-1].Outcome == OutcomeExited
		})
		h.lock.Lock()
		b := h.rec.blocks[len(h.rec.blocks)-1]
		h.lock.Unlock()
		if !reflect.DeepEqual(b.Output, []string{"typed"}) || !b.SubmittedAt.IsZero() {
			t.Fatalf("typed-ahead block %+v", b)
		}
	})
}

func TestProcessShellExit(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		id, _ := h.run("exit 3")
		select {
		case <-h.p.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("not done after exit")
		}
		h.lock.Lock()
		defer h.lock.Unlock()
		if !h.rec.exited || len(h.rec.blocks) != 1 || h.rec.blocks[0].RunID != id || h.rec.blocks[0].Outcome != OutcomeShellExited {
			t.Fatalf("exited %v blocks %+v", h.rec.exited, h.rec.blocks)
		}
		if _, _, err := h.p.Run("echo"); !errors.Is(err, ErrEnded) {
			t.Fatalf("Run after exit: %v", err)
		}
	})
}

func TestProcessStop(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		// A command that ignores the hangup is killed after the grace period.
		id, _ := h.run(`trap '' HUP; sleep 60`)
		h.waitFor("started", func() bool { return h.p.run != nil && h.p.run.out != nil })
		time.Sleep(200 * time.Millisecond)
		queued := ""
		start := time.Now()
		h.lock.Lock()
		h.p.queue = append(h.p.queue, Queued{RunID: "q", Command: "echo q", cwd: h.dir})
		queued = "q"
		h.p.Stop()
		blocks := append([]Block(nil), h.rec.blocks...)
		h.lock.Unlock()
		if len(blocks) != 2 || blocks[0].RunID != id || blocks[0].Outcome != OutcomeStopped ||
			blocks[1].RunID != queued || blocks[1].Outcome != OutcomeDropped {
			t.Fatalf("blocks %+v", blocks)
		}
		select {
		case <-h.p.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("not done after Stop")
		}
		if waited := time.Since(start); waited > stopGrace+3*time.Second {
			t.Fatalf("stop took %v", waited)
		}
		h.lock.Lock()
		defer h.lock.Unlock()
		if !h.rec.exited || len(h.rec.blocks) != 2 {
			t.Fatalf("after stop: exited %v blocks %+v", h.rec.exited, h.rec.blocks)
		}
	})
}

func TestProcessStartFailed(t *testing.T) {
	startup := map[Kind]string{Bash: ".bash_profile", Zsh: ".zshrc"}
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, map[string]string{startup[kind]: "echo broken setup\nexit 4\n"})
		id, _ := h.run("echo never")
		select {
		case <-h.p.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("not done")
		}
		h.lock.Lock()
		defer h.lock.Unlock()
		if len(h.rec.fails) != 1 {
			t.Fatalf("fails %+v", h.rec.fails)
		}
		f := h.rec.fails[0]
		if f.Reason != StartExited || f.ExitCode == nil || *f.ExitCode != 4 || !containsLine(f.Output, "broken setup") {
			t.Fatalf("failure %+v", f)
		}
		if len(h.rec.blocks) != 1 || h.rec.blocks[0].RunID != id || h.rec.blocks[0].Outcome != OutcomeDropped {
			t.Fatalf("blocks %+v", h.rec.blocks)
		}
	})
}

func containsLine(lines []string, s string) bool {
	for _, l := range lines {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

func TestProcessUserStartupFiles(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		h := startShell(t, Bash, map[string]string{
			".bash_profile": "export FROM_PROFILE=yes EDITOR=vim\nPROMPT_COMMAND='USER_PC=ran'\n",
		})
		h.waitReady()
		b := h.block(first(h.run(`echo "$FROM_PROFILE $EDITOR $USER_PC"`)))
		if !reflect.DeepEqual(b.Output, []string{"yes false ran"}) {
			t.Fatalf("output %q", b.Output)
		}
	})
	t.Run("zsh follows a ZDOTDIR set in .zshenv", func(t *testing.T) {
		h := startShell(t, Zsh, map[string]string{
			".zshenv":        "ZDOTDIR=$HOME/conf\n",
			"conf/.zprofile": "export FROM_PROFILE=yes\n",
			"conf/.zshrc":    "export FROM_RC=yes EDITOR=vim\n",
			"conf/.zlogin":   "export FROM_LOGIN=yes\n",
		})
		h.waitReady()
		b := h.block(first(h.run(`echo "$FROM_PROFILE $FROM_RC $FROM_LOGIN $EDITOR ${ZDOTDIR#$HOME} ${POCKODE_USER_ZDOTDIR-unset}"`)))
		if want := []string{"yes yes yes false /conf unset"}; !reflect.DeepEqual(b.Output, want) {
			t.Fatalf("output %q, want %q", b.Output, want)
		}
	})
	t.Run("zsh leaves ZDOTDIR unset when the user had none", func(t *testing.T) {
		h := startShell(t, Zsh, map[string]string{".zshrc": "export FROM_RC=yes\n"})
		h.waitReady()
		b := h.block(first(h.run(`echo "$FROM_RC ${ZDOTDIR-unset}"`)))
		if want := []string{"yes unset"}; !reflect.DeepEqual(b.Output, want) {
			t.Fatalf("output %q, want %q", b.Output, want)
		}
	})
}

func TestProcessMarkersCannotBeForged(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		// A child has no nonce to sign with, and a marker-shaped sequence with
		// a wrong one is neither acted on nor output.
		b := h.block(first(h.run(`sh -c 'echo "${__pockode_nonce-none} ${POCKODE_SHELL_NONCE_FD-none}"; cat 2>/dev/null <&3 || echo closed'; printf 'a\033]6973;forged;F;0;/\aB\033]6973;forged;R;99;/\a\n'`)))
		if b.Outcome != OutcomeExited || !reflect.DeepEqual(b.Output, []string{"none none", "closed", "aB"}) {
			t.Fatalf("block %+v", b)
		}
	})
}

func TestProcessInterruptAtContinuation(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		id, _ := h.run(`echo "unfinished`)
		time.Sleep(300 * time.Millisecond)
		if err := h.do(func(p *Process) error { return p.Control(Interrupt) }); err != nil {
			t.Fatal(err)
		}
		if b := h.block(id); b.Outcome != OutcomeNotRun {
			t.Fatalf("block %+v", b)
		}
		h.waitReady()
		if b := h.block(first(h.run("echo after"))); !reflect.DeepEqual(b.Output, []string{"after"}) {
			t.Fatalf("after: %+v", b)
		}
	})
}

func TestProcessNoReady(t *testing.T) {
	old := readyTimeout
	readyTimeout = time.Second
	t.Cleanup(func() { readyTimeout = old })
	startup := map[Kind]string{Bash: ".bash_profile", Zsh: ".zshrc"}
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, map[string]string{startup[kind]: "echo waiting for you\nread answer\n"})
		h.run("echo never")
		select {
		case <-h.p.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("not done")
		}
		h.lock.Lock()
		defer h.lock.Unlock()
		if len(h.rec.fails) != 1 || h.rec.fails[0].Reason != StartNoReady || !containsLine(h.rec.fails[0].Output, "waiting for you") {
			t.Fatalf("fails %+v", h.rec.fails)
		}
		if len(h.rec.blocks) != 1 || h.rec.blocks[0].Outcome != OutcomeDropped {
			t.Fatalf("blocks %+v", h.rec.blocks)
		}
	})
}

func TestProcessStrictUserOptions(t *testing.T) {
	// extdebug skips a command whose DEBUG trap returns non-zero; nounset
	// makes any unset variable the hooks read an error.
	files := map[Kind]map[string]string{
		Bash: {".bash_profile": "shopt -s extdebug\nset -u\nunset PS1\nsay() { echo \"$1\"; }\n"},
		Zsh:  {".zshrc": "setopt nounset\nunset precmd_functions preexec_functions\nsay() { echo \"$1\"; }\n"},
	}
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, files[kind])
		h.waitReady()
		// A user's function is a line's own command, not one inside a hook.
		for _, word := range []string{"one", "two"} {
			b := h.block(first(h.run("say " + word)))
			if b.Outcome != OutcomeExited || !reflect.DeepEqual(b.Output, []string{word}) {
				t.Fatalf("block %+v", b)
			}
			h.waitReady()
		}
	})
}

func TestProcessNonceIsNotInTheEnvironment(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		// What any process of the user can read about the shell: its initial
		// environment, through ps on macOS and /proc on Linux.
		b := h.block(first(h.run(`ps eww -p $$; tr '\0' '\n' </proc/$$/environ; true`)))
		h.lock.Lock()
		nonce := h.p.markers.nonce
		h.lock.Unlock()
		if len(b.Output) < 2 {
			t.Fatalf("no environment read: %q", b.Output)
		}
		if containsLine(b.Output, nonce) {
			t.Fatalf("the nonce is readable: %q", b.Output)
		}
	})
}

func TestProcessInterruptIsNotStuckBehindInput(t *testing.T) {
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		id, _ := h.run("sleep 30")
		h.waitFor("started", func() bool { return h.p.run != nil && h.p.run.out != nil })
		// sleep reads nothing: enough input fills the terminal's input queue
		// and blocks the write in progress.
		line := strings.Repeat("x", MaxInputBytes-100)
		for range 8 {
			if err := h.do(func(p *Process) error { return p.Input(line) }); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(300 * time.Millisecond)
		if err := h.do(func(p *Process) error { return p.Control(Interrupt) }); err != nil {
			t.Fatal(err)
		}
		if b := h.block(id); b.ExitCode == nil || *b.ExitCode != 130 {
			t.Fatalf("block %+v", b)
		}
	})
}

func TestProcessLinesWithoutASimpleCommand(t *testing.T) {
	// Lines that start with a subshell or a function definition: bash runs no
	// DEBUG trap for them, so they need PS0 (bash 4.4 on); zsh's preexec
	// sees every line.
	eachShell(t, func(t *testing.T, kind Kind) {
		if kind == Bash {
			hasPS0 := `[ "${BASH_VERSINFO[0]}" -gt 4 ] || { [ "${BASH_VERSINFO[0]}" -eq 4 ] && [ "${BASH_VERSINFO[1]}" -ge 4 ]; }`
			if exec.Command("bash", "-c", hasPS0).Run() != nil {
				t.Skip("bash before 4.4 has no PS0; such lines are a documented limit there")
			}
		}
		h := startShell(t, kind, nil)
		h.waitReady()
		b := h.block(first(h.run(`(cd / && echo "in $PWD")`)))
		if b.Outcome != OutcomeExited || *b.ExitCode != 0 || !reflect.DeepEqual(b.Output, []string{"in /"}) {
			t.Fatalf("subshell: %+v", b)
		}
		h.waitReady()
		if b := h.block(first(h.run(`( exit 4 )`))); b.Outcome != OutcomeExited || *b.ExitCode != 4 {
			t.Fatalf("exit 4: %+v", b)
		}
		h.waitReady()
		if b := h.block(first(h.run(`f() { echo in; }`))); b.Outcome != OutcomeExited {
			t.Fatalf("definition: %+v", b)
		}
		h.waitReady()
		if b := h.block(first(h.run(`f`))); !reflect.DeepEqual(b.Output, []string{"in"}) {
			t.Fatalf("call: %+v", b)
		}
	})
}

// interruptLines runs each line in a shell of kind and sends it a Ctrl-C once
// it prints "trapped".
func interruptLines(t *testing.T, kind Kind, lines map[string]string, f func(h *harness, name, id string)) {
	h := startShell(t, kind, nil)
	for name, line := range lines {
		h.waitReady()
		id, _ := h.run(line)
		// A Ctrl-C before the trap is set ends the line.
		h.waitOutput("trapped")
		if err := h.do(func(p *Process) error { return p.Control(Interrupt) }); err != nil {
			t.Fatal(err)
		}
		f(h, name, id)
	}
}

// hasLineEnding reports whether a line ends with s: the terminal echoes a
// Ctrl-C as ^C at the start of whatever is printed next.
func hasLineEnding(lines []string, s string) bool {
	return slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, s) })
}

// waitCaught waits for the trap to print "caught".
func (h *harness) waitCaught() {
	h.t.Helper()
	h.waitFor("the trap", func() bool {
		out, ok := h.p.Output(0)
		return ok && hasLineEnding(out.Lines, "caught")
	})
}

func TestProcessInterruptReachingTheShellIsPassedOn(t *testing.T) {
	// A command's S comes before the shell has started it, and a Ctrl-C in
	// between reaches the shell, or the process it forked for the command
	// before that execs it. A loop of builtins holds that moment open, and
	// the trap ends it, so the command starts at once, as the shell goes on to
	// once it has forked: in the shell itself, and in a subshell, which holds
	// the terminal as the forked process does. (An exec in the trap itself
	// would hand the command SIGINT blocked.) bash before 4.4 has no S for a
	// line that starts with a subshell.
	const wait = `f=; trap 'f=1' INT; echo trapped; until [ -n "$f" ]; do :; done; `
	const command = `sh -c 'exec sleep 30'`
	lines := map[string]string{
		"shell":    wait + command,
		"subshell": `:; (` + wait + `exec ` + command + `)`,
		// The group's leader ends at once, before any poll sees it.
		"pipeline": wait + `true | ` + command,
	}
	eachShell(t, func(t *testing.T, kind Kind) {
		interruptLines(t, kind, lines, func(h *harness, name, id string) {
			if !h.ended(id, 10*time.Second) {
				t.Fatalf("%s: the command was not interrupted", name)
			}
			if b := h.block(id); b.Outcome != OutcomeExited || b.ExitCode == nil || *b.ExitCode == 0 {
				t.Fatalf("%s: block %+v", name, b)
			}
		})
	})
}

func TestProcessInterruptTheShellTookIsNotPassedOn(t *testing.T) {
	// A Ctrl-C the shell took for itself is not passed on: not to a job the
	// line started just before it, which runs in a group of its own while
	// the shell runs the trap's loop, nor to a command started afterwards by
	// the shell or by a subshell that took it. The commands start with no
	// poll in between, which would let the Ctrl-C go before they do.
	const wait = `trap 'echo caught' INT; echo trapped; until [ -e go ]; do :; done`
	const command = `sh -c ': > started; sleep 1; echo done'`
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		run := func(line string) string {
			h.waitReady()
			for _, name := range []string{"go", "started"} {
				if err := os.Remove(filepath.Join(h.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			id, _ := h.run(line)
			h.waitOutput("trapped")
			if err := h.do(func(p *Process) error { return p.Control(Interrupt) }); err != nil {
				t.Fatal(err)
			}
			h.waitCaught()
			return id
		}
		goOn := func() {
			if err := os.WriteFile(filepath.Join(h.dir, "go"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}

		id := run(`sleep 30 & ` + wait)
		// Polls that look for the command while the Ctrl-C is recent.
		time.Sleep(missedWindow + 2*terminalPollInterval)
		goOn()
		if b := h.block(id); b.ExitCode == nil || *b.ExitCode != 0 {
			t.Fatalf("job: block %+v", b)
		}
		h.waitReady()
		// The shell may report the job killed in the same block.
		if b := h.block(first(h.run(`jobs -r | wc -l | tr -d ' '; kill %1`))); len(b.Output) == 0 || b.Output[0] != "1" {
			t.Fatalf("job: the job was interrupted: %+v", b)
		}

		for name, line := range map[string]string{
			"shell": wait + "; " + command,
			// bash before 4.4 has no S for a line that starts with a subshell.
			"subshell": ":; (" + wait + "; exec " + command + ")",
		} {
			id := run(line)
			h.locked(func() {
				time.Sleep(missedWindow + 100*time.Millisecond)
				goOn()
				h.waitFile("started")
			})
			if b := h.block(id); b.Outcome != OutcomeExited || b.ExitCode == nil || *b.ExitCode != 0 || !hasLineEnding(b.Output, "done") {
				t.Fatalf("%s: block %+v", name, b)
			}
		}

		// A program that is itself a shell, started well before the Ctrl-C,
		// is no copy the shell forked for a command: the command it then
		// execs, at once, is not passed the Ctrl-C it took.
		bin, err := exec.LookPath(string(kind))
		if err != nil {
			t.Fatal(err)
		}
		id = run(`'` + bin + `' -c "sleep 1; ` + wait + `; exec ` + command + `"`)
		goOn()
		if b := h.block(id); b.Outcome != OutcomeExited || b.ExitCode == nil || *b.ExitCode != 0 || !hasLineEnding(b.Output, "done") {
			t.Fatalf("script: block %+v", b)
		}
	})
}

// locked runs f with the lock held, which keeps the terminal from being
// polled. f may fail the test.
func (h *harness) locked(f func()) {
	h.lock.Lock()
	defer h.lock.Unlock()
	f()
}

// waitFile waits for a file in the shell's directory, without the lock.
func (h *harness) waitFile(name string) {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(h.dir, name)); err == nil {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", name)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// strayHelper is the environment variable that makes the test binary run
// strayCommand instead of the tests.
const strayHelper = "POCKODE_SHELL_TEST_STRAY"

func TestMain(m *testing.M) {
	if os.Getenv(strayHelper) != "" {
		strayCommand()
		return
	}
	os.Exit(m.Run())
}

// strayCommand gives the terminal back to the shell that started it, as bash
// 5.3 takes it back when interrupted as it forks, writes "released" — empty,
// or saying why it could not — and waits to be interrupted.
func strayCommand() {
	signal.Ignore(unix.SIGTTOU)
	err := func() error {
		fd, err := unix.Open("/dev/tty", unix.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("open /dev/tty: %w", err)
		}
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, os.Getppid()); err != nil {
			return fmt.Errorf("tcsetpgrp: %w", err)
		}
		return nil
	}()
	// The file says what failed, for the test waiting on it.
	var failed []byte
	if err != nil {
		failed = []byte(err.Error())
	}
	if err := os.WriteFile("released", failed, 0600); err != nil || failed != nil {
		os.Exit(1)
	}
	time.Sleep(30 * time.Second)
}

func TestProcessInterruptReachingTheShellReachesACommandWithoutTheTerminal(t *testing.T) {
	// A shell interrupted as it starts a command can keep the terminal while
	// the command runs in a group of its own (bash 5.3), where no key
	// reaches it: the command's group is sent SIGINT itself — and no other,
	// such as a job the line started earlier.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		h.waitReady()
		id, _ := h.run(`sleep 30 & trap 'f=1' INT; echo trapped; until [ -n "$f" ]; do :; done; ` + strayHelper + `=1 '` + exe + `'`)
		h.waitOutput("trapped")
		// The job started well before the Ctrl-C.
		time.Sleep(2 * missedWindow)
		// No poll runs while the lock is held, so none sees the command
		// holding the terminal before it gives it back.
		h.locked(func() {
			if err := h.p.Control(Interrupt); err != nil {
				t.Fatal(err)
			}
			h.waitFile("released")
		})
		if failed, err := os.ReadFile(filepath.Join(h.dir, "released")); err != nil || len(failed) > 0 {
			t.Fatalf("the command did not give the terminal back: %s %v", failed, err)
		}
		if !h.ended(id, 10*time.Second) {
			t.Fatal("the command without the terminal was not interrupted")
		}
		if b := h.block(id); b.Outcome != OutcomeExited || b.ExitCode == nil || *b.ExitCode == 0 {
			t.Fatalf("block %+v", b)
		}
		h.waitReady()
		if b := h.block(first(h.run(`jobs -r | wc -l | tr -d ' '`))); !reflect.DeepEqual(b.Output, []string{"1"}) {
			t.Fatalf("the job was interrupted too: %+v", b)
		}
	})
}

func TestProcessBashKeepsItsVariablesToItself(t *testing.T) {
	h := startShell(t, Bash, map[string]string{".bash_profile": "export PROMPT_COMMAND='USER_PC=ran'\n"})
	h.waitReady()
	// An exported PROMPT_COMMAND would hand a child bash names of functions
	// it does not have; allexport would export the marker with its nonce.
	b := h.block(first(h.run(`set -a; bash --norc -i -c 'eval "$PROMPT_COMMAND"' 2>&1; env | grep -c "$__pockode_nonce"; echo "$USER_PC"`)))
	if !reflect.DeepEqual(b.Output, []string{"0", "ran"}) {
		t.Fatalf("output %q", b.Output)
	}
	h.waitReady()
	b = h.block(first(h.run(`env | grep -c "$__pockode_nonce"; set +a`)))
	if !reflect.DeepEqual(b.Output, []string{"0"}) {
		t.Fatalf("after a prompt under set -a: %q", b.Output)
	}
}

func TestProcessInterruptWhileACommandIsWritten(t *testing.T) {
	// A long command takes a while to go through the line editor; a Ctrl-C
	// sent meanwhile cancels it, or, once accepted, interrupts it — never
	// leaving part of it behind in the editor. It sleeps once accepted, so
	// the Ctrl-C does not race the next prompt. How a line interrupted as it
	// starts ends is the shell's: zsh says 1, or runs no precmd at all, and
	// then draws its prompt once more — so the next command waits for that.
	//
	// Both editors take time quadratic in the line's length to read it —
	// zsh about 2 s for MaxCommandBytes on an idle machine, many times that
	// on a loaded one — so the line is long enough to be still unread when
	// the Ctrl-C comes, and no longer.
	eachShell(t, func(t *testing.T, kind Kind) {
		h := startShell(t, kind, nil)
		long := "sleep 5 #" + strings.Repeat("x", 4096)
		for delay := range 6 {
			h.waitReady()
			id, _ := h.run(long)
			time.Sleep(time.Duration(delay*2) * time.Millisecond)
			if err := h.do(func(p *Process) error { return p.Control(Interrupt) }); err != nil {
				t.Fatal(err)
			}
			// zsh interrupted while still working through the line it read
			// drops it but waits for another key before drawing its prompt,
			// which a loaded machine can bring about however long the
			// Ctrl-C waits: another Ctrl-C is what ends it. One sent while
			// the last still waits for the editor arrives together with it
			// and is lost the same way, so each goes only once the last has
			// been written.
			for range 2 {
				h.waitWritten()
				if h.ended(id, 8*time.Second) {
					break
				}
				if err := h.do(func(p *Process) error { return p.Control(Interrupt) }); err != nil && !errors.Is(err, ErrNotRunning) {
					t.Fatal(err)
				}
			}
			b := h.block(id)
			if b.Outcome != OutcomeNotRun && b.Outcome != OutcomeExited {
				t.Fatalf("delay %d: %s", delay, b.Outcome)
			}
			if b.Outcome == OutcomeExited && b.EndedAt.Sub(b.StartedAt) > 4*time.Second {
				t.Fatalf("delay %d: the sleep ran out instead of being interrupted", delay)
			}
			h.waitReady()
			time.Sleep(300 * time.Millisecond)
			if b := h.block(first(h.run("echo after"))); !reflect.DeepEqual(b.Output, []string{"after"}) {
				t.Fatalf("delay %d: next command %+v", delay, b)
			}
		}
	})
}
