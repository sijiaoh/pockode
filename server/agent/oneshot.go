package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"

	"github.com/pockode/server/session"
)

// OneShotRunner is implemented by an agent that can answer a single prompt
// outside any session: no history, no process kept afterwards, and no tools.
//
// It exists for features where the user asks for one piece of text and gets it
// back — drafting a commit message is the first — and where nothing the agent
// does may reach the project. "No tools" is the contract an implementation owes
// its caller: it switches off every tool its CLI lets it switch off, and fails
// with ErrOneShotToolUse rather than return an answer from a run in which the
// model called one anyway.
type OneShotRunner interface {
	RunOneShot(ctx context.Context, req OneShotRequest) (string, error)
}

// OneShotRequest is one prompt for a OneShotRunner.
type OneShotRequest struct {
	// WorkDir is where the CLI runs. It reads its project-level settings and
	// instructions from there (CLAUDE.md, AGENTS.md), which is what a question
	// about the project should be answered with.
	WorkDir string
	// Prompt is handed over on stdin, never on the command line: it can be far
	// longer than a command line may be (32 KiB on Windows, 8 KiB through the
	// .cmd wrapper npm installs), and the wrapper refuses newlines outright.
	Prompt string
	// Model and Effort are the agent-specific ids a session takes
	// (session.ModelsForAgent, session.EffortsForAgent), validated by the
	// caller. Empty passes nothing and lets the CLI decide.
	Model  string
	Effort string
	// Recorder, when set, is handed the run as it happens
	// (docs/helper-sessions.md). Nil runs it unrecorded.
	Recorder OneShotRecorder
}

// OneShotRecorder keeps the record of one-shot runs.
//
// A runner calls StartRecording once its CLI has started and before it hands
// the CLI the prompt — a run that fails before then called no AI and is not
// recorded, and one whose recording cannot start is stopped before it costs
// anything. Through the returned recording it then hands every event its CLI
// produced, parsed as a session of that agent parses them, the usage the CLI
// reported, and last, End with the error it is about to return.
//
// A runner that cannot record yet runs as if Recorder were nil.
type OneShotRecorder interface {
	StartRecording(ctx context.Context, run OneShotRun) (OneShotRecording, error)
}

// OneShotRun is what a recording is made for: the request as the CLI is about
// to be handed it, and who runs it.
type OneShotRun struct {
	AgentType session.AgentType
	// ProfileID is the account the CLI runs as.
	ProfileID string
	Prompt    string
	Model     string
	Effort    string
}

// OneShotRecording is one run being recorded. Its methods take no context:
// what they write already happened, and a run its caller gave up on is one
// whose record matters most.
type OneShotRecording interface {
	Record(event AgentEvent)
	AddUsage(report session.UsageReport)
	// End closes the record with what the runner returns: nil for an answer,
	// otherwise the error the caller gets.
	End(runErr error)
}

// ErrOneShotToolUse reports a one-shot run in which the model called a tool.
// The run is stopped there and its answer discarded.
var ErrOneShotToolUse = errors.New("the AI CLI tried to use a tool, which a one-shot request does not allow")

// OneShotAuthError reports a one-shot run the CLI's provider refused for its
// credentials: the CLI is not signed in, or its sign-in has expired.
type OneShotAuthError struct {
	Agent session.AgentType
	// Message is the CLI's own account of the refusal.
	Message string
}

func (e *OneShotAuthError) Error() string {
	return fmt.Sprintf("%s is not signed in: %s", e.Agent, e.Message)
}

// OneShotFailedError reports a one-shot run the CLI ended without an answer,
// carrying what it said about why.
type OneShotFailedError struct {
	Message string
}

func (e *OneShotFailedError) Error() string { return e.Message }

// maxOneShotStderr bounds what is kept of a one-shot CLI's stderr: it is only
// read to explain a failure, and the explanation is at its tail.
const maxOneShotStderr = 16 << 10

// RunStream runs an AI CLI to completion like Run, but writes input to its
// stdin and hands each line of its stdout to onLine as it arrives.
//
// It is the shape of a one-shot request: the prompt is too long for a command
// line, and the output has to be read while the CLI runs so that a run going
// somewhere it must not (a tool call) can be stopped at once instead of being
// waited out. When onLine returns an error the CLI's whole process tree is
// killed and that error is returned; a line longer than MaxLineBytes, which no
// reader could check, ends the run the same way with a *OneShotFailedError.
//
// As with Run, a non-zero exit is not an error: the returned RunResult carries
// the exit code and stderr (Stdout is left empty — it went to onLine). err is
// onLine's error, ctx.Err() when ctx ended first, a *BinaryNotFoundError, or a
// failure to run the CLI at all.
//
// env ("KEY=value") is added to the environment the CLI inherits, as
// StartProcessEnv adds it.
//
// onStart, when not nil, is called once the CLI has started and before it is
// handed input: what a run that never started must not do — be recorded —
// goes there. When it fails the CLI is killed unread and its error returned.
func RunStream(ctx context.Context, log *slog.Logger, name, dir string, env, args []string, input string, onStart func() error, onLine func(line []byte) error) (RunResult, error) {
	procCtx, stop := context.WithCancel(ctx)
	defer stop()

	proc, err := StartProcessEnv(procCtx, log, name, args, dir, env)
	if err != nil {
		return RunResult{}, err
	}
	if onStart != nil {
		if err := onStart(); err != nil {
			// Killed with nothing read: OutputDone lets the pipes go at once.
			stop()
			_ = proc.Wait()
			proc.OutputDone()
			return RunResult{}, err
		}
	}

	go func() {
		// A CLI that dies before reading all of it closes the pipe on us; what it
		// printed on the way out is the account of that, not this write error.
		if _, err := io.WriteString(proc.Stdin, input); err != nil {
			log.Debug("AI CLI stopped reading its input", "cli", name, "error", err)
		}
		if err := proc.Stdin.Close(); err != nil {
			log.Debug("failed to close stdin of AI CLI", "cli", name, "error", err)
		}
	}()

	stderrDone := make(chan string, 1)
	go func() {
		tail := tailBuffer{max: maxOneShotStderr}
		// A read error only ends the account early; what was read is kept.
		_, _ = io.Copy(&tail, proc.Stderr)
		stderrDone <- string(tail.buf)
	}()

	var lineErr error
	scanner := NewLineScanner(proc.Stdout, MaxLineBytes)
	for scanner.Scan() {
		if scanner.Truncated() {
			// Only the line's head is left, so a reader cannot tell whether it
			// was a tool call: the run is stopped as one whose output could
			// not be read, as OneShotUnreadableError stops one.
			lineErr = &OneShotFailedError{Message: fmt.Sprintf("%s printed a line too large to read (%d bytes), so the run was stopped", name, scanner.Len())}
			stop()
			break
		}
		if lineErr = onLine(scanner.Bytes()); lineErr != nil {
			stop()
			break
		}
	}
	if lineErr != nil {
		// Drain so the reader goroutines can finish once the tree is gone.
		_, _ = io.Copy(io.Discard, proc.Stdout)
	}

	waitErr := proc.Wait()
	stderr := <-stderrDone
	proc.OutputDone()

	if lineErr != nil {
		return RunResult{}, lineErr
	}
	if ctx.Err() != nil {
		return RunResult{}, ctx.Err()
	}
	if err := scanner.Err(); err != nil {
		return RunResult{}, fmt.Errorf("read output of %s: %w", name, err)
	}

	result := RunResult{Stderr: stderr}
	var exitErr *exec.ExitError
	switch {
	case waitErr == nil:
	case errors.As(waitErr, &exitErr):
		result.ExitCode = exitErr.ExitCode()
	default:
		return RunResult{}, fmt.Errorf("run %s: %w", name, waitErr)
	}
	return result, nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		// Copied rather than resliced, so the bytes dropped are released.
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}

// OneShotUnreadableError is the error for a line of a one-shot CLI's output
// that is JSON but not in the shape the reader needs to tell whether it is a
// tool call. The run is stopped rather than the line skipped: skipping would
// let exactly the frame that matters through unread.
func OneShotUnreadableError(name string, err error) error {
	return &OneShotFailedError{Message: fmt.Sprintf("could not read the output of %s, so the run was stopped: %v", name, err)}
}

// OneShotExitError is the error for a one-shot CLI that exited without having
// said, in its output, how the run ended — so stderr is all there is to go on.
func OneShotExitError(name string, res RunResult) error {
	msg := strings.TrimSpace(res.Stderr)
	if msg == "" {
		msg = "no output"
	}
	return &OneShotFailedError{Message: fmt.Sprintf("%s exited with status %d without an answer: %s", name, res.ExitCode, msg)}
}
