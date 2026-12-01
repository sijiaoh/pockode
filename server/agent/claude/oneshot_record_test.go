package claude

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/agent/oneshottest"
	"github.com/pockode/server/cliprofile/cliprofiletest"
	"github.com/pockode/server/session"
)

func runRecordedOneShot(t *testing.T, output string, rec *oneshottest.Recorder) (string, error) {
	t.Helper()
	f := cliprofiletest.New(t)
	cliprofiletest.FakeOnPath(t, Binary)
	t.Setenv(fakeClaudeRoleEnv, fakeSession)
	t.Setenv(fakeClaudeDirEnv, t.TempDir())
	t.Setenv(fakeOneShotOutputEnv, output)
	return New(f.Store).RunOneShot(context.Background(), agent.OneShotRequest{
		WorkDir:  t.TempDir(),
		Prompt:   "Write the commit message.",
		Model:    "sonnet",
		Recorder: rec,
	})
}

// Frames as claude 2.1.311 prints them under oneShotArgs, cut to the fields
// that are read.
const (
	recordInit     = `{"type":"system","subtype":"init","model":"claude-sonnet-5-5"}`
	recordAnswered = `{"type":"assistant","message":{"content":[{"type":"text","text":"Add Div"}],"usage":{"input_tokens":12,"cache_read_input_tokens":3}}}`
	recordResult   = `{"type":"result","subtype":"success","is_error":false,"result":"Add Div","total_cost_usd":0.002,"modelUsage":{"claude-sonnet-5-5":{"inputTokens":12,"outputTokens":4,"cacheReadInputTokens":3,"contextWindow":200000}}}`
)

// An answered run is recorded through the session parser: the answer as the
// text a session's turn would hold, the turn's ending, and what the CLI said
// it cost.
func TestRunOneShot_RecordsAnAnsweredRun(t *testing.T) {
	rec := &oneshottest.Recorder{}
	answer, err := runRecordedOneShot(t, strings.Join([]string{recordInit, recordAnswered, recordResult}, "\n")+"\n", rec)
	if err != nil || answer != "Add Div" {
		t.Fatalf("RunOneShot = %q, %v; want the answer", answer, err)
	}

	if len(rec.Started) != 1 {
		t.Fatalf("recording started %d times, want once", len(rec.Started))
	}
	run := rec.Started[0]
	if run.AgentType != session.AgentTypeClaude || run.Prompt != "Write the commit message." || run.Model != "sonnet" {
		t.Errorf("recording started for %+v", run)
	}

	var text string
	var done bool
	for _, ev := range rec.Events {
		switch e := ev.(type) {
		case agent.TextEvent:
			text += e.Content
		case agent.DoneEvent:
			done = true
		}
	}
	if text != "Add Div" || !done {
		t.Errorf("recorded events = %#v, want the answer and the turn's end", rec.Events)
	}

	if len(rec.Usage) != 1 {
		t.Fatalf("usage = %+v, want one report", rec.Usage)
	}
	u := rec.Usage[0]
	if u.Added.InputTokens != 12 || u.Added.OutputTokens != 4 || u.AddedCostUSD == nil || *u.AddedCostUSD != 0.002 || u.ContextTokens != 15 || u.ContextWindow != 200000 {
		t.Errorf("usage = %+v", u)
	}

	if len(rec.Ends) != 1 || rec.Ends[0] != nil {
		t.Errorf("ends = %v, want one, with no error", rec.Ends)
	}
}

// Failed runs are recorded too, each ending with the error the caller gets.
func TestRunOneShot_RecordsAFailedRun(t *testing.T) {
	cases := []struct {
		name    string
		output  string
		wantErr func(error) bool
		// recorded checks the events the run left behind.
		recorded func([]agent.AgentEvent) bool
	}{
		{
			name:    "tool use: the call the run was stopped on is recorded",
			output:  recordInit + "\n" + `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}` + "\n",
			wantErr: func(err error) bool { return errors.Is(err, agent.ErrOneShotToolUse) },
			recorded: func(events []agent.AgentEvent) bool {
				for _, ev := range events {
					if call, ok := ev.(agent.ToolCallEvent); ok && call.ToolName == "Bash" {
						return true
					}
				}
				return false
			},
		},
		{
			name: "auth refusal: the CLI's own failure, marked as one",
			output: recordInit + "\n" +
				`{"type":"assistant","error":"authentication_failed","message":{"model":"<synthetic>","content":[{"type":"text","text":"Not logged in · Please run /login"}]}}` + "\n" +
				`{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login","terminal_reason":"api_error"}` + "\n",
			wantErr: func(err error) bool {
				var authErr *agent.OneShotAuthError
				return errors.As(err, &authErr)
			},
			recorded: func(events []agent.AgentEvent) bool {
				for _, ev := range events {
					if e, ok := ev.(agent.ErrorEvent); ok && e.AuthFailure != nil {
						return true
					}
				}
				return false
			},
		},
		{
			name:   "exit without an answer",
			output: recordInit + "\n" + recordAnswered + "\n",
			wantErr: func(err error) bool {
				var failed *agent.OneShotFailedError
				return errors.As(err, &failed) && strings.Contains(failed.Message, "fake claude: crashed")
			},
			// What the CLI printed is recorded, and no ending with it, since it
			// printed none: the recording's End is what writes why the run
			// failed.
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
			_, err := runRecordedOneShot(t, c.output, rec)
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

// A run whose record cannot be kept is not run: the caller is told why, and
// there is no recording to end.
func TestRunOneShot_StopsWhenRecordingCannotStart(t *testing.T) {
	refused := errors.New("session store is read-only")
	rec := &oneshottest.Recorder{StartErr: refused}
	_, err := runRecordedOneShot(t, recordInit+"\n"+recordAnswered+"\n"+recordResult+"\n", rec)
	if !errors.Is(err, refused) {
		t.Fatalf("RunOneShot error = %v, want the recording's", err)
	}
	if len(rec.Events) != 0 || len(rec.Ends) != 0 {
		t.Errorf("events %v, ends %v; want nothing recorded", rec.Events, rec.Ends)
	}
}
