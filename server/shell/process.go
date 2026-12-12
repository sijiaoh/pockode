package shell

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// exitDrain is how long the output a shell printed last is waited for once
// it has exited. A background job still holding the terminal keeps it open,
// so the wait cannot be for the terminal to close.
const exitDrain = 500 * time.Millisecond

// Options start a Process.
type Options struct {
	// Dir is the directory the shell starts in.
	Dir string
	// Integration is the directory WriteIntegration returned.
	Integration string
	// Lock is the Shell's lock. Every method of the Process is called with it
	// held, and the Process takes it itself before touching its state from
	// its own goroutines (output, exit, timers), so the Observer is always
	// called with it held.
	Lock sync.Locker
	// Observer hears about everything the Process does.
	Observer Observer
}

// Process is one shell process of a Shell, from its start until it has
// exited and been reaped: its state, its queue, the block running in it and
// that block's output. A Process is never reused; once it has ended, the
// next command starts a new one.
type Process struct {
	lock sync.Locker
	obs  Observer
	kind Kind
	pty  *ptyProcess

	markers markerParser
	state   State
	// ended: stopped, or exited. Nothing more is accepted or reported but
	// the Exited that follows.
	ended   bool
	lastGen uint64 // the gen of the last R acted on
	cwd     string // the last directory the shell reported
	queue   []Queued
	run     *runningBlock
	// startup is what the shell printed while starting: the last lines of it
	// are what a start_failed record keeps.
	startup    *output
	readyTimer *time.Timer

	writesMu sync.Mutex
	writes   []pendingWrite // commands, input and keys, in order
	// interrupt: the started block a Ctrl-C is waiting for, to be written
	// before any of writes.
	interrupt *runningBlock
	// missed: the last Ctrl-C written, if it may have reached the shell in
	// place of the command (passOnInterrupt).
	missed missedInterrupt
	// writingText: the write in progress is from writes, which a Ctrl-C may
	// cut short.
	writingText bool
	writeSignal chan struct{}

	stopDone chan struct{} // closed when Stop's grace period is settled; nil until Stop
	reaped   chan struct{}
	done     chan struct{}
}

// missedInterrupt is a Ctrl-C written for run at at, while group held the
// terminal: the shell's own, or one led by a process the shell forked that
// had not yet exec'd the command.
type missedInterrupt struct {
	run   *runningBlock
	group int
	at    time.Time
}

// procInfo is a process as the OS lists it.
type procInfo struct {
	pid, ppid, pgrp int
	// name is the program it runs, which exec changes: the executable's file
	// name, cut to 15 bytes (Linux) or 16 (macOS).
	name    string
	started time.Time
	zombie  bool
}

type runningBlock struct {
	head   RunningHead
	out    *output // from S on
	masked bool
}

// Start starts a shell in opts.Dir. It fails with ErrNoSupportedShell when
// there is no bash or zsh, with ErrUnsupportedPlatform on Windows, and with
// an error of the server's when the PTY or the shell cannot be started.
// The Process is Starting; commands Run before its first R are queued.
func Start(opts Options) (*Process, error) {
	kind, path, err := findShell()
	if err != nil {
		return nil, err
	}
	nonce, err := newNonce()
	if err != nil {
		return nil, err
	}
	var args []string
	switch kind {
	case Bash:
		args = []string{"--rcfile", filepath.Join(opts.Integration, bashIntegrationFile), "-i"}
	case Zsh:
		args = []string{"-l", "-i"}
	}
	nonceFile, err := nonceReader(nonce)
	if err != nil {
		return nil, err
	}
	pty, err := spawnPTY(path, args, opts.Dir, func(env []string) []string {
		return shellEnv(env, kind, opts.Integration)
	}, []*os.File{nonceFile})
	nonceFile.Close() // the child has its own; ours would only keep the pipe open
	if err != nil {
		return nil, err
	}

	p := &Process{
		lock:        opts.Lock,
		obs:         opts.Observer,
		kind:        kind,
		pty:         pty,
		markers:     markerParser{nonce: nonce},
		state:       Starting,
		cwd:         opts.Dir,
		startup:     newOutput(nonce),
		writeSignal: make(chan struct{}, 1),
		reaped:      make(chan struct{}),
		done:        make(chan struct{}),
	}
	p.readyTimer = time.AfterFunc(readyTimeout, p.readyTimedOut)
	readerDone := make(chan struct{})
	go p.readLoop(readerDone)
	go p.writeLoop()
	go p.waitLoop(readerDone)
	return p, nil
}

// nonceFD is the descriptor the shell reads its nonce from: the first of
// exec.Cmd.ExtraFiles.
const nonceFD = 3

// nonceReader is a pipe holding the nonce and a newline, its writing end
// already closed. The nonce goes to the shell this way rather than in its
// environment, which every process of the same user can read
// (/proc/<pid>/environ) for as long as the shell runs.
func nonceReader(nonce string) (*os.File, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("make the nonce pipe: %w", err)
	}
	_, werr := w.WriteString(nonce + "\n")
	cerr := w.Close()
	if err := errors.Join(werr, cerr); err != nil {
		r.Close()
		return nil, fmt.Errorf("write the nonce pipe: %w", err)
	}
	return r, nil
}

// shellEnv is the shell's environment (docs/shell.md, "Environment"): the
// one Pockode runs with, plus TERM, where the nonce is, and for zsh the shim.
func shellEnv(env []string, kind Kind, integration string) []string {
	userZDOTDIR, hasZDOTDIR := lookupEnv(env, "ZDOTDIR")
	drop := []string{"TERM", "POCKODE_SHELL_NONCE_FD", "POCKODE_USER_ZDOTDIR"}
	if kind == Zsh {
		drop = append(drop, "ZDOTDIR")
	}
	out := make([]string, 0, len(env)+4)
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if !containsString(drop, key) {
			out = append(out, kv)
		}
	}
	out = append(out, "TERM=xterm-256color", fmt.Sprintf("POCKODE_SHELL_NONCE_FD=%d", nonceFD))
	if kind == Zsh {
		out = append(out, "ZDOTDIR="+filepath.Join(integration, zshShimDir))
		if hasZDOTDIR {
			out = append(out, "POCKODE_USER_ZDOTDIR="+userZDOTDIR)
		}
	}
	return out
}

// lookupEnv finds key in env; the last entry wins, as exec passes it on.
func lookupEnv(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func newNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func newRunID() string {
	return uuid.Must(uuid.NewV7()).String()
}

// Kind is the shell that runs.
func (p *Process) Kind() Kind { return p.kind }

// Ended reports whether the shell has exited or been stopped: it accepts
// nothing more, and the next command needs a new Process.
func (p *Process) Ended() bool { return p.ended }

// Done is closed once the shell has been reaped and, after a Stop, its
// grace period is over. It is waited on without the lock.
func (p *Process) Done() <-chan struct{} { return p.done }

// Live is the Process's part of the Shell's live state.
func (p *Process) Live() Live {
	live := Live{State: p.state, Shell: p.kind, Queued: append([]Queued(nil), p.queue...)}
	if p.run != nil {
		head := p.run.head
		live.Running = &head
		live.MaskedInput = p.run.masked
		live.FullScreen = p.run.out != nil && p.run.out.alt
	}
	return live
}

// Output is the running block's kept lines from `from` on, and false when no
// block runs. A block that has not reached its S has no lines yet.
func (p *Process) Output(from int) (RunningOutput, bool) {
	if p.run == nil {
		return RunningOutput{}, false
	}
	if p.run.out == nil {
		return RunningOutput{RunID: p.run.head.RunID, From: from}, true
	}
	return p.run.out.snapshot(p.run.head.RunID, from), true
}

// Run writes a command, or queues it (docs/shell.md, "Commands"): it is
// written now when the shell is ready and nothing waits before it. queued
// says it waits. It is refused with ErrBusy while a command runs and nothing
// is queued — what the user types then is for the command's stdin — and with
// ErrQueueFull when MaxQueued already wait.
func (p *Process) Run(command string) (runID string, queued bool, err error) {
	if err := ValidateCommand(command); err != nil {
		return "", false, err
	}
	if p.ended {
		return "", false, ErrEnded
	}
	q := Queued{RunID: newRunID(), Command: command, SubmittedAt: time.Now(), cwd: p.cwd}
	switch {
	case p.state == Ready && len(p.queue) == 0:
		p.write(q)
		p.obs.LiveChanged()
		return q.RunID, false, nil
	case p.state == Busy && p.run != nil && len(p.queue) == 0:
		return "", false, ErrBusy
	case len(p.queue) >= MaxQueued:
		return "", false, ErrQueueFull
	}
	p.queue = append(p.queue, q)
	p.obs.LiveChanged()
	return q.RunID, true, nil
}

// Input writes text and \r to the running command's stdin. It is never
// logged or kept.
func (p *Process) Input(text string) error {
	if err := ValidateInput(text); err != nil {
		return err
	}
	if p.ended {
		return ErrEnded
	}
	if p.run == nil {
		return ErrNotRunning
	}
	p.enqueue(pendingWrite{b: []byte(text + "\r")})
	return nil
}

// Control writes Ctrl-C or Ctrl-D: while busy, or while starting, where a
// startup file waiting for input can be interrupted.
func (p *Process) Control(key Control) error {
	var b byte
	switch key {
	case Interrupt:
		b = 0x03
	case EOF:
		b = 0x04
	default:
		return invalidError("unknown control key")
	}
	if p.ended {
		return ErrEnded
	}
	if p.state != Busy && p.state != Starting {
		return ErrNotRunning
	}
	if key == Interrupt && p.run != nil && p.run.out != nil {
		p.enqueueInterrupt(p.run)
	} else {
		// In order: Ctrl-D ends what was typed before it. Before a command's
		// S the reader is the line editor, and a Ctrl-C there cancels the
		// line — if the Enter that would accept it has not been written yet,
		// it never is. The line discipline acts on a \x03 the moment it
		// arrives, flushing what the editor has not read yet, which would
		// leave half a command in it: so the \x03 waits for the editor to
		// have read everything before it.
		if key == Interrupt {
			p.dropLineEnd()
		}
		w := pendingWrite{b: []byte{b}}
		if key == Interrupt {
			w.afterRead, w.interrupts = true, p.run
		}
		p.enqueue(w)
	}
	return nil
}

// Kill sends SIGKILL to the PTY's foreground process group, once the running
// command has started: before its S the group is the shell's own.
func (p *Process) Kill() error {
	if p.ended {
		return ErrEnded
	}
	if p.run == nil || p.run.out == nil {
		return ErrNotRunning
	}
	pgrp, err := p.pty.foreground()
	if err != nil {
		return err
	}
	return killGroup(pgrp)
}

// Stop stops the process (docs/shell.md, "How a process is stopped"): the
// running block ends "stopped" and the queue is dropped, then the foreground
// group gets SIGHUP and the terminal is closed. It returns without waiting;
// Done is closed once the shell is reaped and whatever ignored the hangup
// has had its 2 seconds and been killed.
func (p *Process) Stop() {
	if p.ended {
		return
	}
	p.ended = true
	p.readyTimer.Stop()
	if p.run != nil {
		p.endRun(OutcomeStopped, nil, "")
	}
	p.dropQueue()
	p.obs.LiveChanged()

	// Read while the master is still open: it says nothing once closed.
	pgrp, err := p.pty.foreground()
	if err != nil {
		pgrp = 0
	}
	_ = hangupGroup(pgrp) // the closed terminal hangs the shell up anyway
	p.pty.close()
	p.stopDone = make(chan struct{})
	go p.finishStop(pgrp)
}

func (p *Process) finishStop(pgrp int) {
	defer close(p.stopDone)
	groups := []int{p.pty.pid(), pgrp}
	timer := time.NewTimer(stopGrace)
	defer timer.Stop()
	select {
	case <-p.reaped:
		alive := false
		for _, g := range groups {
			alive = alive || groupExists(g)
		}
		if !alive {
			return
		}
		<-timer.C
	case <-timer.C:
	}
	for _, g := range groups {
		_ = killGroup(g) // nothing more can be done about a group that cannot be killed
	}
}

func (p *Process) readLoop(done chan<- struct{}) {
	defer close(done)
	buf := make([]byte, 32*1024)
	for {
		n, err := p.pty.master.Read(buf)
		if n > 0 {
			p.lock.Lock()
			p.feed(buf[:n])
			p.lock.Unlock()
		}
		if err != nil {
			// EIO once the terminal hangs up, or the master closed by
			// waitLoop or Stop: either way the shell is ending, which
			// waitLoop reports.
			return
		}
	}
}

func (p *Process) waitLoop(readerDone <-chan struct{}) {
	state, _ := p.pty.wait()
	close(p.reaped)
	select {
	case <-readerDone:
	case <-time.After(exitDrain):
	}
	p.pty.close()
	<-readerDone

	status := -1
	if state != nil {
		status = exitStatus(state)
	}
	p.lock.Lock()
	p.exited(status)
	stopDone := p.stopDone
	p.lock.Unlock()
	if stopDone != nil {
		<-stopDone
	}
	close(p.done)
}

func (p *Process) exited(status int) {
	if !p.ended {
		p.ended = true
		p.readyTimer.Stop()
		switch {
		case p.state == Starting:
			p.obs.StartFailed(StartFailure{
				At:       time.Now(),
				Reason:   StartExited,
				ExitCode: &status,
				Output:   p.startup.lastLines(startFailedLines),
			})
		case p.run != nil:
			p.endRun(OutcomeShellExited, nil, "")
		}
		p.dropQueue()
	}
	p.obs.Exited()
}

func (p *Process) readyTimedOut() {
	p.lock.Lock()
	defer p.lock.Unlock()
	if p.ended || p.state != Starting {
		return
	}
	p.obs.StartFailed(StartFailure{
		At:     time.Now(),
		Reason: StartNoReady,
		Output: p.startup.lastLines(startFailedLines),
	})
	p.Stop()
}

// feed takes what the PTY printed.
func (p *Process) feed(b []byte) {
	if p.ended {
		return
	}
	p.markers.feed(b, p.onData, p.onMarker)
	if p.run != nil && p.run.out != nil {
		if from := p.run.out.takeChanged(); from >= 0 {
			p.obs.OutputChanged(p.run.head.RunID, from)
		}
	}
}

// onData routes output: while starting it is kept for a start_failed
// record; between S and F it is the block's; anything else — the prompt, the
// line editor echoing the command, a background job's output at the prompt
// — is discarded without being parsed.
func (p *Process) onData(b []byte) {
	switch {
	case p.state == Starting:
		p.startup.write(b)
	case p.run != nil && p.run.out != nil:
		alt := p.run.out.alt
		p.run.out.write(b)
		if p.run.out.alt != alt {
			p.obs.LiveChanged()
		}
	}
}

func (p *Process) onMarker(m marker) {
	switch m.kind {
	case markerReady:
		// A prompt redrawn without a new line being read repeats its gen.
		if m.gen <= p.lastGen {
			return
		}
		p.lastGen = m.gen
		p.setCwd(m.cwd)
		switch {
		case p.state == Starting:
			p.readyTimer.Stop()
			p.startup = nil
		case p.run != nil && p.run.out == nil:
			// Written, and a new prompt with no S: the line never executed.
			p.endRun(OutcomeNotRun, nil, "")
		case p.run != nil:
			// Started and never finished: a precmd hook that did not run.
			// The block is over all the same, without an exit status.
			p.endRun(OutcomeExited, nil, m.cwd)
		}
		p.state = Ready
		if len(p.queue) > 0 {
			q := p.queue[0]
			p.queue = p.queue[1:]
			p.write(q)
		}
		p.obs.LiveChanged()

	case markerStarted:
		now := time.Now()
		switch {
		case p.state == Busy && p.run != nil && p.run.out == nil:
			p.run.head.StartedAt = now
		case p.state == Ready || (p.state == Busy && p.run == nil):
			// A line Pockode did not write: text typed ahead into a command
			// that ended before reading it.
			p.run = &runningBlock{head: RunningHead{RunID: newRunID(), Cwd: p.cwd, StartedAt: now}}
			p.forgetMissedInterrupt()
			p.state = Busy
		default:
			return
		}
		p.run.out = newOutput(p.markers.nonce)
		p.obs.LiveChanged()
		go p.pollTerminal(p.run)

	case markerFinished:
		p.setCwd(m.cwd)
		if p.run != nil && p.run.out != nil {
			exit := m.exit
			p.endRun(OutcomeExited, &exit, m.cwd)
			// Busy until the next R: a command written before the line
			// editor reads again would be taken for a line that never ran.
			p.obs.LiveChanged()
		}
	}
}

func (p *Process) setCwd(dir string) {
	if dir != "" && dir != p.cwd {
		p.cwd = dir
		p.obs.CwdChanged(dir)
	}
}

// write writes a command to the shell, which is ready for it.
func (p *Process) write(q Queued) {
	p.run = &runningBlock{head: RunningHead{
		RunID:       q.RunID,
		Command:     q.Command,
		Cwd:         q.cwd,
		SubmittedAt: q.SubmittedAt,
	}}
	p.forgetMissedInterrupt()
	p.state = Busy
	// The Enter apart, so a Ctrl-C can still take it back (Control).
	p.enqueue(pendingWrite{b: []byte(q.Command)})
	p.enqueue(pendingWrite{b: []byte{'\r'}, lineEnd: true})
}

func (p *Process) endRun(outcome Outcome, exit *int, endCwd string) {
	r := p.run
	p.run = nil
	p.forgetMissedInterrupt()
	b := Block{
		RunID:       r.head.RunID,
		Command:     r.head.Command,
		Cwd:         r.head.Cwd,
		SubmittedAt: r.head.SubmittedAt,
		StartedAt:   r.head.StartedAt,
		EndedAt:     time.Now(),
		Outcome:     outcome,
		ExitCode:    exit,
		EndCwd:      endCwd,
	}
	if r.out != nil {
		b.Output, b.Omitted = r.out.final()
		b.FullScreen = r.out.fullScreen
	}
	p.obs.BlockEnded(b)
}

func (p *Process) dropQueue() {
	now := time.Now()
	for _, q := range p.queue {
		p.obs.BlockEnded(Block{
			RunID:       q.RunID,
			Command:     q.Command,
			Cwd:         q.cwd,
			SubmittedAt: q.SubmittedAt,
			EndedAt:     now,
			Outcome:     OutcomeDropped,
		})
	}
	p.queue = nil
}

// pollTerminal polls the terminal while r runs: there is no event for a
// program turning echo off, nor for one taking the terminal.
func (p *Process) pollTerminal(r *runningBlock) {
	ticker := time.NewTicker(terminalPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
		case <-p.done:
			return
		}
		p.lock.Lock()
		if p.ended || p.run != r {
			p.lock.Unlock()
			return
		}
		// An error is a terminal being closed under the poll, which ends it
		// at the next tick.
		if masked, err := p.pty.masked(); err == nil && masked != r.masked {
			r.masked = masked
			p.obs.LiveChanged()
		}
		p.passOnInterrupt(r)
		p.lock.Unlock()
	}
}

// passOnInterrupt passes the Ctrl-C on to r's command if the last one may
// have reached the shell in its place. A command's S comes before the shell
// has started it: the shell forks, the child takes the terminal for its
// group, and only at exec does it stop being the shell's code. A Ctrl-C in
// between reaches the shell, which leaves the forked command to run to its end
// (bash), or the child, which catches it as the shell would and forgets it at
// exec: the Ctrl-C is written again once the command holds the terminal.
// bash 5.3, interrupted as it forks, also takes the terminal back from the
// child, which then runs in a group of its own that no key reaches while the
// shell waits for it: that group is sent SIGINT itself. A shell that takes
// the Ctrl-C before it forks gives up the line, or runs the user's trap — and
// the commands it starts afterwards were not what the Ctrl-C was for: only a
// command forked within missedWindow of the Ctrl-C, or a forked shell that
// execs within it, is passed it.
func (p *Process) passOnInterrupt(r *runningBlock) {
	p.writesMu.Lock()
	m := p.missed
	p.writesMu.Unlock()
	if m.run != r {
		return
	}
	// An error is a terminal being closed under the poll.
	fg, err := p.pty.foreground()
	if err != nil {
		return
	}
	shell := p.pty.pid()
	late := time.Since(m.at) > missedWindow
	var next missedInterrupt
	pass, stray := false, 0
	switch {
	case fg == shell && m.group == shell:
		// An error is a shell that has exited or a process table that could
		// not be read: the Ctrl-C is not passed on.
		stray, err = p.pty.strayGroup(m.at.Add(-missedWindow), m.at.Add(missedWindow))
		if err == nil && stray == 0 && !late {
			next = m
		}
	case fg == shell:
		// The forked shell gave the terminal back without exec: it ran the
		// line itself, and took the Ctrl-C as its own.
	case m.group == shell || m.group == fg:
		// An error is a group that has ended, or a shell that has exited.
		leader, err := p.pty.groupLeader(fg)
		if err != nil {
			break
		}
		if m.group == shell {
			if d := leader.started.Sub(m.at); d < -missedWindow || d > missedWindow {
				// Not the command the shell was starting: one it started
				// after dealing with the Ctrl-C itself.
				break
			}
		}
		forked, err := p.pty.runsShell(leader)
		switch {
		case err != nil:
			// The shell has exited.
		case late && m.group == fg:
			// When it exec'd, if it has, is not known.
		case forked:
			next = missedInterrupt{r, fg, m.at}
		default:
			pass = true
		}
	}
	p.writesMu.Lock()
	if p.missed != m {
		// A Ctrl-C written meanwhile.
		p.writesMu.Unlock()
		return
	}
	p.missed = next
	p.writesMu.Unlock()
	switch {
	case pass:
		p.enqueueInterrupt(r)
	case stray != 0:
		// A command that changed its user (sudo) refuses the signal, which
		// the terminal's Ctrl-C would have delivered: that Ctrl-C stays lost,
		// as before this, and Kill is left — there is no one to tell but the
		// user, who sees the command run on.
		_ = interruptGroup(stray)
	}
}

// noteMissedInterrupt records a Ctrl-C about to be written for r as missed
// if the terminal is held by the shell, or by a process it has just forked
// that still runs the shell's program. One the command takes between this
// look and the write reaches it, and may be passed on a second time.
func (p *Process) noteMissedInterrupt(r *runningBlock) {
	m := missedInterrupt{}
	if fg, err := p.pty.foreground(); err == nil {
		if fg == p.pty.pid() {
			m = missedInterrupt{r, fg, time.Now()}
		} else if leader, err := p.pty.groupLeader(fg); err == nil && time.Since(leader.started) <= missedWindow {
			// A copy forked long before is a program that is itself a shell,
			// such as a script, and takes the Ctrl-C as its own.
			if forked, err := p.pty.runsShell(leader); err == nil && forked {
				m = missedInterrupt{r, fg, time.Now()}
			}
		}
	}
	p.writesMu.Lock()
	if m.run != nil || p.missed.run == r {
		p.missed = m
	}
	p.writesMu.Unlock()
}

// forgetMissedInterrupt drops the missed Ctrl-C, which is for an ended block
// once a block ends or starts — recorded after the end, if it was written as
// the block ended — and keeps it from being held.
func (p *Process) forgetMissedInterrupt() {
	p.writesMu.Lock()
	p.missed = missedInterrupt{}
	p.writesMu.Unlock()
}

// pendingWrite is bytes for the terminal. afterRead: written only once what
// was written before has been read. lineEnd: the Enter after a command.
// interrupts: the block a Ctrl-C is for, nil while none is running.
type pendingWrite struct {
	b          []byte
	afterRead  bool
	lineEnd    bool
	interrupts *runningBlock
}

// dropLineEnd takes back the Enter of a command not yet accepted, if it has
// not been written.
func (p *Process) dropLineEnd() {
	p.writesMu.Lock()
	defer p.writesMu.Unlock()
	for i, w := range p.writes {
		if w.lineEnd {
			p.writes = append(p.writes[:i], p.writes[i+1:]...)
			return
		}
	}
}

// enqueue hands bytes to writeLoop. Writes are not made under the lock: a
// program that stops reading fills the terminal's input queue, and a write
// would then block whoever holds it.
func (p *Process) enqueue(w pendingWrite) {
	p.writesMu.Lock()
	p.writes = append(p.writes, w)
	p.writesMu.Unlock()
	select {
	case p.writeSignal <- struct{}{}:
	default:
	}
}

// enqueueInterrupt hands a Ctrl-C for a command that has started to
// writeLoop, ahead of whatever text is waiting — which is then all input for
// the command, since the next command is only written after the next R: Ctrl-C must not wait behind input a program is not reading, which
// fills the terminal's input queue and blocks the write in progress. The line
// discipline answers Ctrl-C by flushing the input queue, so the text not yet
// written is dropped, a text write blocked in progress is cut short, and the
// queue is flushed before the \x03 is written: a queue full of lines has no
// room even for it.
func (p *Process) enqueueInterrupt(r *runningBlock) {
	p.writesMu.Lock()
	p.interrupt = r
	clear(p.writes)
	p.writes = nil
	if p.writingText {
		// An error is a closed terminal, which ends the write anyway.
		_ = p.pty.master.SetWriteDeadline(time.Now())
	}
	p.writesMu.Unlock()
	select {
	case p.writeSignal <- struct{}{}:
	default:
	}
}

func (p *Process) writeLoop() {
	for {
		select {
		case <-p.writeSignal:
		case <-p.done:
			return
		}
		for {
			p.writesMu.Lock()
			var b []byte
			var interrupts *runningBlock
			interrupt := p.interrupt != nil
			afterRead := false
			switch {
			case interrupt:
				b, interrupts = []byte{0x03}, p.interrupt
				p.interrupt = nil
				p.writingText = false
			case len(p.writes) > 0:
				b, afterRead, interrupts = p.writes[0].b, p.writes[0].afterRead, p.writes[0].interrupts
				p.writes[0] = pendingWrite{}
				p.writes = p.writes[1:]
				p.writingText = !afterRead
			default:
				p.writesMu.Unlock()
			}
			if b == nil {
				break
			}
			// Lift a deadline that cut the last write short. Under writesMu,
			// so a Ctrl-C after this point cuts this write instead.
			_ = p.pty.master.SetWriteDeadline(time.Time{})
			p.writesMu.Unlock()
			if interrupt {
				// Failing, the \x03 still goes, and reaches the program unless
				// the queue is full.
				_ = p.pty.flushInput()
			}
			if afterRead {
				p.pty.waitInputRead(inputReadStall)
			}
			if interrupts != nil {
				p.noteMissedInterrupt(interrupts)
			}
			// A failed write is a closed terminal (the process is ending, and
			// that is what is reported) or a write a Ctrl-C cut short.
			_, _ = p.pty.master.Write(b)
			p.writesMu.Lock()
			p.writingText = false
			p.writesMu.Unlock()
		}
	}
}

// invalidError is a command, input or key that is not acceptable: the
// caller's InvalidParams.
type invalidError string

func (e invalidError) Error() string { return string(e) }

func (invalidError) Is(target error) bool { return target == ErrInvalid }
