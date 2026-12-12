// Package shell runs the user's own shell for a Shell: one persistent bash or
// zsh in a PTY, the integration that makes it report where each command
// starts and ends, and the output of each command cut into a block and
// cleaned for a browser. The contract is docs/shell.md.
//
// This package is the process side only. A Process is one shell process and
// what it is doing now; the Shell that outlives it — its list entry, its
// history on disk, its subscribers — is the caller's, which hears about every
// change through an Observer.
package shell

import (
	"errors"
	"fmt"
	"time"
)

// Kind is the shell that runs.
type Kind string

const (
	Bash Kind = "bash"
	Zsh  Kind = "zsh"
)

// State is what a Process is doing. A Shell without a process is "none",
// which is the caller's to say: a Process never is.
type State string

const (
	Starting State = "starting"
	Ready    State = "ready"
	Busy     State = "busy"
)

// Outcome says how a block ended.
type Outcome string

const (
	// OutcomeExited: F arrived.
	OutcomeExited Outcome = "exited"
	// OutcomeNotRun: a new R arrived with no S — the line never executed.
	OutcomeNotRun Outcome = "not_run"
	// OutcomeDropped: still queued when the queue was dropped.
	OutcomeDropped Outcome = "dropped"
	// OutcomeShellExited: the process ended under it.
	OutcomeShellExited Outcome = "shell_exited"
	// OutcomeStopped: the process was stopped (Process.Stop).
	OutcomeStopped Outcome = "stopped"
)

// Limits from docs/shell.md.
const (
	// MaxCommandBytes is the longest command shell.run accepts.
	MaxCommandBytes = 16 * 1024
	// MaxInputBytes is the longest line shell.input accepts: a program reading
	// the terminal line by line gets at most MAX_CANON bytes of one line (1024
	// on macOS), and the \r that ends it has to fit too.
	MaxInputBytes = 1000
	// MaxQueued is how many commands may wait behind a running one.
	MaxQueued = 16

	ptyCols = 100
	ptyRows = 50

	stopGrace            = 2 * time.Second
	terminalPollInterval = 200 * time.Millisecond
	// A Ctrl-C that reached the shell as it started a command is passed on to
	// a command forked this close to it, or to a forked shell seen to have
	// exec'd this soon after it (passOnInterrupt). Fork to exec is a few
	// milliseconds even on a loaded runner, and Linux dates a process to
	// 10 ms; anything later is a command the shell started after dealing with
	// the Ctrl-C itself. An exec is only seen at a poll, so this leaves room
	// for two of them.
	missedWindow = 500 * time.Millisecond
	// A Ctrl-C before a command's S waits for the line editor to read the
	// command written before it, for as long as it goes on reading: zsh takes
	// about 2 s for a 16 KiB line on an idle machine, in steps of up to half
	// a second, and a Ctrl-C landing before it has read everything leaves it
	// waiting for one more key with no prompt drawn. It stops waiting once
	// nothing has been read for inputReadStall — what is left is then input
	// for a command that is not reading, which only a Ctrl-C typed before the
	// command's S can meet.
	inputPollInterval = 10 * time.Millisecond
	inputReadStall    = 10 * time.Second
	startFailedLines  = 20
)

// readyTimeout is how long a starting shell has to print its first R. A
// variable so a test need not wait it out.
var readyTimeout = 20 * time.Second

// Refusals: nobody's failure, each answered with its own reason
// (docs/shell.md, "Errors").
var (
	ErrUnsupportedPlatform = errors.New("shells are not supported on this platform")
	ErrNoSupportedShell    = errors.New("neither $SHELL, zsh nor bash could be found")
	ErrBusy                = errors.New("a command is running; type into it instead")
	ErrQueueFull           = errors.New("too many commands are already waiting")
	ErrNotRunning          = errors.New("nothing is running to send it to")
	// ErrEnded is returned by a Process whose shell has exited or been
	// stopped. The caller starts a new one; it is never shown to a user.
	ErrEnded = errors.New("the shell process has ended")
	// ErrInvalid is matched (errors.Is) by every error ValidateCommand,
	// ValidateInput and Process.Control return for what was sent: the
	// caller's InvalidParams, with the error's own message.
	ErrInvalid = errors.New("invalid")
)

// Control is a key shell.control sends.
type Control string

const (
	Interrupt Control = "interrupt" // Ctrl-C
	EOF       Control = "eof"       // Ctrl-D
)

// Queued is a command waiting to be written.
type Queued struct {
	RunID       string
	Command     string
	SubmittedAt time.Time

	cwd string
}

// RunningHead describes the block running now. Command and SubmittedAt are
// empty for a line Pockode did not write; StartedAt is zero until S.
type RunningHead struct {
	RunID       string
	Command     string
	Cwd         string
	SubmittedAt time.Time
	StartedAt   time.Time
}

// Live is a Process's part of the Shell's live state. The Shell's cwd is not
// here: it is the caller's, kept up to date through Observer.CwdChanged.
type Live struct {
	State   State
	Shell   Kind
	Queued  []Queued
	Running *RunningHead // while a block runs
	// MaskedInput: the running program reads a line with echo off.
	MaskedInput bool
	// FullScreen: the running program is on the alternate screen.
	FullScreen bool
}

// RunningOutput is a running block's kept lines: [0, HeadEnd) then
// [TailStart, Total), or those of them from some line on (Process.Output).
type RunningOutput struct {
	RunID     string
	HeadEnd   int
	TailStart int
	Total     int
	From      int
	Lines     []string
}

// Omitted says where a block's output was cut: Output[After] is the first
// tail line, and Lines lines were left out before it.
type Omitted struct {
	After int `json:"after"`
	Lines int `json:"lines"`
}

// Block is a block that is over: what the caller writes as a `block` record.
// Zero times and empty strings are absent fields.
type Block struct {
	RunID       string
	Command     string
	Cwd         string
	SubmittedAt time.Time
	StartedAt   time.Time
	EndedAt     time.Time
	Outcome     Outcome
	ExitCode    *int   // only with OutcomeExited, and only when F carried it
	EndCwd      string // only with OutcomeExited
	Output      []string
	Omitted     *Omitted
	FullScreen  bool
}

// StartFailReason is why a process never became ready.
type StartFailReason string

const (
	// StartNoReady: no R within 20 seconds of the start.
	StartNoReady StartFailReason = "no_ready"
	// StartExited: the process ended before its first R.
	StartExited StartFailReason = "exited"
)

// StartFailure is what the caller writes as a `start_failed` record.
type StartFailure struct {
	At       time.Time
	Reason   StartFailReason
	ExitCode *int // with StartExited
	Output   []string
}

// Observer hears about everything a Process does. Every method is called with
// the Process's lock held, in the order things happened, and must not call
// back into the Process — it records, marks a Flusher, and returns.
type Observer interface {
	// LiveChanged: Process.Live would now return something else.
	LiveChanged()
	// OutputChanged: the running block's lines from `from` on changed, or are
	// new. The caller reads them with Process.Output.
	OutputChanged(runID string, from int)
	// CwdChanged: the shell reported its directory (an R or an F).
	CwdChanged(dir string)
	// BlockEnded: a block is over and is to be written as a record. A queue
	// dropped all at once ends each of its blocks in order.
	BlockEnded(Block)
	// StartFailed: the process never became ready. Called before the queued
	// commands it cost are ended as dropped.
	StartFailed(StartFailure)
	// Exited: the process is gone and reaped; the Process is over. Every block
	// it had has been ended before this.
	Exited()
}

// ValidateCommand checks a command for shell.run: one line, at most 16 KiB,
// with no C0 byte (tab included) and no DEL — a tab would trigger
// completion, a \x03 or \x15 would be read by the line editor as a key.
func ValidateCommand(command string) error {
	if command == "" {
		return invalidError("command is empty")
	}
	if len(command) > MaxCommandBytes {
		return invalidError(fmt.Sprintf("command is longer than %d bytes", MaxCommandBytes))
	}
	if hasControl(command, false) {
		return invalidError("command has a control character")
	}
	return nil
}

// ValidateInput checks text for shell.input: at most 1000 bytes, with no
// control character but tab. Empty is a bare Enter.
func ValidateInput(text string) error {
	if len(text) > MaxInputBytes {
		return invalidError(fmt.Sprintf("input is longer than %d bytes", MaxInputBytes))
	}
	if hasControl(text, true) {
		return invalidError("input has a control character")
	}
	return nil
}

func hasControl(s string, allowTab bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == 0x7f || (c < 0x20 && !(allowTab && c == '\t')) {
			return true
		}
	}
	return false
}
