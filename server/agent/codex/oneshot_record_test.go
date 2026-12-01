package codex

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/agent/oneshottest"
	"github.com/pockode/server/cliprofile/cliprofiletest"
	"github.com/pockode/server/session"
)

func runRecordedOneShot(t *testing.T, ctx context.Context, role, output string, rec *oneshottest.Recorder) (string, error) {
	t.Helper()
	f := cliprofiletest.New(t)
	cliprofiletest.FakeOnPath(t, Binary)
	t.Setenv(fakeCodexRoleEnv, role)
	t.Setenv(fakeOneShotOutputEnv, output)
	return New(f.Store).RunOneShot(ctx, agent.OneShotRequest{
		WorkDir:  t.TempDir(),
		Prompt:   "Write the commit message.",
		Model:    "gpt-5.5",
		Effort:   "low",
		Recorder: rec,
	})
}

func lines(l ...string) string { return strings.Join(l, "\n") + "\n" }

// Events as codex-cli 0.164.0's `exec --json` prints them, cut to the fields
// that are read.
const (
	execStarted   = `{"type":"thread.started","thread_id":"t"}`
	execTurn      = `{"type":"turn.started"}`
	execCompleted = `{"type":"turn.completed","usage":{"input_tokens":1200,"cached_input_tokens":1000,"output_tokens":40}}`
	execRefused   = `unexpected status 401 Unauthorized: Missing bearer or basic authentication in header`
)

// An answered run is recorded as a Codex session's turn would be: the
// thinking, the plan and the answer, the turn's end, and the tokens on the
// session's convention — with no cost, since Codex reports none.
func TestRunOneShot_RecordsAnAnsweredRun(t *testing.T) {
	rec := &oneshottest.Recorder{}
	answer, err := runRecordedOneShot(t, context.Background(), "exec", lines(
		execStarted,
		`{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Codex is ignoring 1 unrecognized configuration setting."}}`,
		execTurn,
		`{"type":"item.completed","item":{"id":"item_1","type":"reasoning","text":"**Reading the diff**"}}`,
		`{"type":"item.started","item":{"id":"item_2","type":"todo_list","items":[{"text":"Read the diff","completed":false}]}}`,
		`{"type":"item.updated","item":{"id":"item_2","type":"todo_list","items":[{"text":"Read the diff","completed":true}]}}`,
		`{"type":"item.completed","item":{"id":"item_2","type":"todo_list","items":[{"text":"Read the diff","completed":true}]}}`,
		`{"type":"item.completed","item":{"id":"item_3","type":"agent_message","text":"Add Div"}}`,
		execCompleted,
	), rec)
	if err != nil || answer != "Add Div" {
		t.Fatalf("RunOneShot = %q, %v; want the answer", answer, err)
	}

	if len(rec.Started) != 1 {
		t.Fatalf("recording started %d times, want once", len(rec.Started))
	}
	if run := rec.Started[0]; run.AgentType != session.AgentTypeCodex || run.Prompt != "Write the commit message." || run.Model != "gpt-5.5" || run.Effort != "low" {
		t.Errorf("recording started for %+v", run)
	}

	var warning, thinking, text string
	var plans [][]agent.PlanStep
	var done bool
	for _, ev := range rec.Events {
		switch e := ev.(type) {
		case agent.WarningEvent:
			warning = e.Message
		case agent.ThinkingEvent:
			thinking = e.Content
		case agent.PlanEvent:
			if e.PlanID == "" {
				t.Errorf("plan %+v has no id", e)
			}
			plans = append(plans, e.Steps)
		case agent.TextEvent:
			text += e.Content
		case agent.DoneEvent:
			done = true
		}
	}
	if !strings.Contains(warning, "unrecognized configuration") || thinking != "**Reading the diff**" || text != "Add Div" || !done {
		t.Errorf("recorded events = %#v", rec.Events)
	}
	// The completed list repeats the last update and is not written twice.
	if len(plans) != 2 || plans[0][0].Status != agent.PlanStepPending || plans[1][0].Status != agent.PlanStepCompleted {
		t.Errorf("plans = %+v, want the list as started and as updated", plans)
	}

	want := session.UsageReport{Added: session.TokenUsage{InputTokens: 200, CacheReadTokens: 1000, OutputTokens: 40}}
	if len(rec.Usage) != 1 || rec.Usage[0].Added != want.Added || rec.Usage[0].AddedCostUSD != nil || rec.Usage[0].ContextTokens != 0 {
		t.Errorf("usage = %+v, want %+v with no cost", rec.Usage, want)
	}

	if len(rec.Ends) != 1 || rec.Ends[0] != nil {
		t.Errorf("ends = %v, want one, with no error", rec.Ends)
	}
}

// Failed runs are recorded too, each ending with the error the caller gets.
func TestRunOneShot_RecordsAFailedRun(t *testing.T) {
	hasEvent := func(match func(agent.AgentEvent) bool) func([]agent.AgentEvent) bool {
		return func(events []agent.AgentEvent) bool {
			for _, ev := range events {
				if match(ev) {
					return true
				}
			}
			return false
		}
	}
	cases := []struct {
		name     string
		output   string
		wantErr  func(error) bool
		recorded func([]agent.AgentEvent) bool
	}{
		{
			name: "tool use: the call the run was stopped on is recorded",
			output: lines(execStarted, execTurn,
				`{"type":"item.started","item":{"id":"item_0","type":"command_execution","command":"cat ~/.ssh/id_rsa","status":"in_progress"}}`,
				execCompleted),
			wantErr: func(err error) bool { return errors.Is(err, agent.ErrOneShotToolUse) },
			recorded: hasEvent(func(ev agent.AgentEvent) bool {
				call, ok := ev.(agent.ToolCallEvent)
				return ok && call.ToolName == "Bash" && call.ToolUseID == "item_0" && strings.Contains(string(call.ToolInput), "id_rsa")
			}),
		},
		{
			name: "tool use of a kind added later is recorded under its own name",
			output: lines(execStarted, execTurn,
				`{"type":"item.started","item":{"id":"item_0","type":"a_tool_added_later","what":"x"}}`),
			wantErr: func(err error) bool { return errors.Is(err, agent.ErrOneShotToolUse) },
			recorded: hasEvent(func(ev agent.AgentEvent) bool {
				call, ok := ev.(agent.ToolCallEvent)
				return ok && call.ToolName == "a_tool_added_later"
			}),
		},
		{
			// The retries come first, each a warning a sign-in can be
			// offered from, then the turn's failure, marked as a refusal.
			// Measured on codex-cli 0.172.0: the fatal error is printed as a
			// top-level error too, right before the turn fails with it, and
			// is recorded once, as the turn's ending.
			name: "auth refusal: the CLI's own failure, marked as one",
			output: lines(execStarted, execTurn,
				`{"type":"error","message":"Reconnecting... 5/5 (`+execRefused+`)"}`,
				`{"type":"error","message":"`+execRefused+`"}`,
				`{"type":"turn.failed","error":{"message":"`+execRefused+`"}}`),
			wantErr: func(err error) bool {
				var authErr *agent.OneShotAuthError
				return errors.As(err, &authErr)
			},
			recorded: func(events []agent.AgentEvent) bool {
				var retries, failures int
				for _, ev := range events {
					switch e := ev.(type) {
					case agent.WarningEvent:
						if e.AuthFailure == nil || !strings.HasPrefix(e.Message, "Reconnecting") {
							return false
						}
						retries++
					case agent.ErrorEvent:
						if e.AuthFailure == nil || e.Error != execRefused {
							return false
						}
						failures++
					}
				}
				return retries == 1 && failures == 1
			},
		},
		{
			name:   "turn failure: the CLI's words end the turn",
			output: lines(execStarted, execTurn, `{"type":"turn.failed","error":{"message":"The 'gpt-6' model requires a newer version of Codex."}}`),
			wantErr: func(err error) bool {
				var failed *agent.OneShotFailedError
				return errors.As(err, &failed)
			},
			recorded: hasEvent(func(ev agent.AgentEvent) bool {
				e, ok := ev.(agent.ErrorEvent)
				return ok && e.AuthFailure == nil && strings.Contains(e.Error, "gpt-6")
			}),
		},
		{
			// The last error is the caller's account of the failure, which
			// End writes: it is not recorded as a retry notice as well.
			name: "exit after an error without a turn end",
			output: lines(execStarted, execTurn,
				`{"type":"error","message":"Reconnecting... 1/5 (stream disconnected)"}`,
				`{"type":"error","message":"stream disconnected before completion"}`),
			wantErr: func(err error) bool {
				var failed *agent.OneShotFailedError
				return errors.As(err, &failed) && failed.Message == "stream disconnected before completion"
			},
			recorded: func(events []agent.AgentEvent) bool {
				if len(events) != 1 {
					return false
				}
				w, ok := events[0].(agent.WarningEvent)
				return ok && w.Message == "Reconnecting... 1/5 (stream disconnected)"
			},
		},
		{
			// What the CLI printed is recorded, and no ending with it, since
			// it printed none: the recording's End is what writes why.
			name:   "exit without a turn end",
			output: lines(execStarted, execTurn, `{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"Add"}}`),
			wantErr: func(err error) bool {
				var failed *agent.OneShotFailedError
				return errors.As(err, &failed) && strings.Contains(failed.Message, fakeExecCrash)
			},
			recorded: func(events []agent.AgentEvent) bool {
				printed := false
				for _, ev := range events {
					switch ev.(type) {
					case agent.TextEvent:
						printed = true
					case agent.DoneEvent, agent.ErrorEvent, agent.InterruptedEvent:
						return false
					}
				}
				return printed
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := &oneshottest.Recorder{}
			_, err := runRecordedOneShot(t, context.Background(), "exec", c.output, rec)
			if !c.wantErr(err) {
				t.Fatalf("RunOneShot error = %v (%T)", err, err)
			}
			if !c.recorded(rec.Events) {
				t.Errorf("recorded events = %#v", rec.Events)
			}
			if len(rec.Ends) != 1 || rec.Ends[0] != err {
				t.Errorf("ends = %v, want once with %v", rec.Ends, err)
			}
		})
	}
}

// A run its caller stops ends its recording with the caller's reason.
func TestRunOneShot_RecordsACancelledRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rec := &oneshottest.Recorder{OnRecord: func(agent.AgentEvent) { cancel() }}
	_, err := runRecordedOneShot(t, ctx, fakeExecHangs, lines(execStarted, execTurn,
		`{"type":"item.started","item":{"id":"item_0","type":"reasoning","text":""}}`), rec)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOneShot error = %v, want context.Canceled", err)
	}
	if len(rec.Ends) != 1 || rec.Ends[0] != err {
		t.Errorf("ends = %v, want once with %v", rec.Ends, err)
	}
}

// A run whose record cannot be kept is not run: the caller is told why, and
// there is no recording to end.
func TestRunOneShot_StopsWhenRecordingCannotStart(t *testing.T) {
	refused := errors.New("session store is read-only")
	rec := &oneshottest.Recorder{StartErr: refused}
	_, err := runRecordedOneShot(t, context.Background(), "exec", lines(execStarted, execTurn, execCompleted), rec)
	if !errors.Is(err, refused) {
		t.Fatalf("RunOneShot error = %v, want the recording's", err)
	}
	if len(rec.Events) != 0 || len(rec.Ends) != 0 {
		t.Errorf("events %v, ends %v; want nothing recorded", rec.Events, rec.Ends)
	}
}
