package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/attachments"
	"github.com/pockode/server/session"
)

// oneShotArgs runs a single prompt read from stdin with nothing the model
// could reach the project through. Measured on claude 2.1.311:
//
//   - `--tools ""` removes every built-in tool — asked to name its tools, the
//     model answers that it has none.
//   - --strict-mcp-config with no --mcp-config drops the MCP servers of the
//     user's and the project's settings, whose tools --tools does not cover.
//   - --disable-slash-commands keeps skills out of the tool list as well.
//
// --bare would go further but cannot be used: it reads credentials from
// ANTHROPIC_API_KEY alone, so a CLI signed in with OAuth fails under it.
// stream-json rather than json because only it marks an auth refusal as such
// (the assistant frame's `error`), and because a tool call shows up in it
// while the run is still going.
var oneShotArgs = []string{
	"--print",
	"--output-format", "stream-json",
	"--verbose",
	"--tools", "",
	"--strict-mcp-config",
	"--disable-slash-commands",
	"--no-session-persistence",
}

var _ agent.OneShotRunner = (*Agent)(nil)

// RunOneShot implements agent.OneShotRunner.
func (a *Agent) RunOneShot(ctx context.Context, req agent.OneShotRequest) (answer string, err error) {
	log := slog.With("cli", Binary, "purpose", "one-shot")
	args := slices.Clone(oneShotArgs)
	// The same flags a session takes its model and effort from (buildArgs).
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	// Held until the CLI has exited, so that a removal of the profile waits
	// for it rather than delete the directory under it.
	profile, release, err := a.profiles.LaunchOneShot(session.AgentTypeClaude)
	if err != nil {
		return "", err
	}
	defer release()

	reader := newOneShotReader(log)
	var onStart func() error
	if req.Recorder != nil {
		onStart = func() error {
			recording, err := req.Recorder.StartRecording(ctx, agent.OneShotRun{
				AgentType: session.AgentTypeClaude,
				ProfileID: profile.ProfileID,
				Prompt:    req.Prompt,
				Model:     req.Model,
				Effort:    req.Effort,
			})
			if err != nil {
				return fmt.Errorf("could not start recording the run, so it was stopped: %w", err)
			}
			reader.record(recording)
			return nil
		}
	}
	defer func() {
		if reader.recording != nil {
			reader.recording.End(err)
		}
	}()

	res, err := agent.RunStream(ctx, log, Binary, req.WorkDir, profile.Env, args, req.Prompt, onStart, reader.line)
	if err != nil {
		return "", err
	}
	return reader.answer(res)
}

// oneShotReader reads the stream-json output of a one-shot run: whether the
// model called a tool, and how the run ended.
//
// Every frame also goes through the session's own parser and usage observer
// (streamOutput), with per-run trackers as streamOutput keeps per process: a
// one-shot run prints the frames a session's turn does. What it parses is
// handed to the recording, when there is one, and the parser's ending is what
// tells an auth refusal from another failure — so the caller and the history
// can never disagree on which it was.
//
// It is called from the one goroutine reading the CLI, as streamOutput is.
type oneShotReader struct {
	log *slog.Logger
	// recording is nil for a run nobody records.
	recording       agent.OneShotRecording
	usage           *usageObserver
	backgroundTasks *backgroundTaskTracker
	callNames       *toolCallNames
	authFailures    *authFailureTracker
	pendingRequests *sync.Map
	thinking        thinkingClock
	refusals        controlRefusals

	authFailed bool
	ended      bool
	isError    bool
	result     string
	// failure is the CLI's account of an error result, in the parser's words.
	failure string
}

func newOneShotReader(log *slog.Logger) *oneShotReader {
	// Without --input-format stream-json the CLI asks nothing over stdin, so
	// a control request never comes; one that did could not be answered.
	unanswerable := func(requestID string) {
		log.Warn("one-shot CLI sent a control request it cannot be answered", "requestId", requestID)
	}
	r := &oneShotReader{
		log:             log,
		usage:           newUsageObserver(log, agent.StartOptions{}),
		backgroundTasks: &backgroundTaskTracker{},
		callNames:       &toolCallNames{},
		authFailures:    &authFailureTracker{},
		pendingRequests: &sync.Map{},
		refusals: controlRefusals{
			decline:  func(requestID, _ string) { unanswerable(requestID) },
			denyTool: func(requestID, _, _ string) { unanswerable(requestID) },
		},
	}
	// The prompt is handed over right after this: the model's first quiet
	// starts here, as a session's does when a message is sent.
	r.thinking.messageSent(time.Now())
	return r
}

// record hands everything read from here on to recording, and the usage a
// session's process reports through OnUsage with it.
func (r *oneShotReader) record(recording agent.OneShotRecording) {
	r.recording = recording
	r.usage = newUsageObserver(r.log, agent.StartOptions{OnUsage: recording.AddUsage})
}

// line reads one frame. It is parsed — and recorded — before the tool check,
// so that the tool call a run is stopped on is in the history the user reads
// to see why.
//
// What says whether the frame is a tool call — its type and its content
// blocks' types — is decoded on its own and must decode; the rest is read
// leniently, so a field changing shape in a later CLI version costs that field
// and not the check.
func (r *oneShotReader) line(line []byte) error {
	if len(line) == 0 {
		return nil
	}
	arrived := time.Now()
	var event cliEvent
	if err := json.Unmarshal(line, &event); err != nil {
		r.log.Warn("failed to parse JSON from one-shot CLI", "error", err, "lineLength", len(line))
		r.send(agent.TextEvent{Content: string(line)}, arrived)
	} else {
		r.usage.observe(line, event)
		// A one-shot run has no tools, so there is no tool result for the
		// attachment store to keep: the zero store refuses anything handed
		// to it.
		for _, ev := range parseLine(r.log, line, event, r.pendingRequests, r.backgroundTasks, r.callNames, r.authFailures, r.refusals, attachments.Store{}) {
			if ending, ok := ev.(agent.ErrorEvent); ok && event.Type == "result" {
				r.authFailed = ending.AuthFailure != nil
			}
			r.send(ev, arrived)
		}
	}

	if !json.Valid(line) {
		return nil
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return agent.OneShotUnreadableError(Binary, err)
	}
	switch head.Type {
	case "assistant":
		var blocks struct {
			Message struct {
				Content []struct {
					Type string `json:"type"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &blocks); err != nil {
			return agent.OneShotUnreadableError(Binary, err)
		}
		for _, block := range blocks.Message.Content {
			// server_tool_use is a tool the API runs itself (web search); it is
			// as much a tool as one the CLI runs.
			if block.Type == "tool_use" || block.Type == "server_tool_use" {
				return agent.ErrOneShotToolUse
			}
		}
	case "result":
		var frame resultEvent
		// An unreadable result still ends the run; answer reports it as one
		// without an answer.
		_ = json.Unmarshal(line, &frame)
		r.ended = true
		r.isError = frame.IsError
		r.result = frame.Result
		if frame.IsError {
			r.failure = frame.errorMessage()
		}
	}
	return nil
}

func (r *oneShotReader) send(ev agent.AgentEvent, arrived time.Time) {
	if r.recording == nil {
		return
	}
	if ev, ok := r.thinking.observe(ev, arrived); ok {
		r.recording.Record(ev)
	}
}

func (r *oneShotReader) answer(res agent.RunResult) (string, error) {
	if !r.ended {
		return "", agent.OneShotExitError(Binary, res)
	}
	if r.authFailed {
		return "", &agent.OneShotAuthError{Agent: session.AgentTypeClaude, Message: r.failure}
	}
	if r.isError {
		return "", &agent.OneShotFailedError{Message: r.failure}
	}
	return r.result, nil
}
