package worktree

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/agent/claude"
	"github.com/pockode/server/agent/codex"
	"github.com/pockode/server/agentrole"
	"github.com/pockode/server/cliprofile/cliprofiletest"
	"github.com/pockode/server/session"
	"github.com/pockode/server/settings"
	"github.com/pockode/server/work"
)

// How a fake CLI ends the turn of a prompt that says `fake-turn=<one of these>`.
// Only a process's first prompt is read for it; a later one — a nudge, which
// quotes the work's title too — is left unanswered, its turn open.
const (
	diesBySIGKILL = "sigkill"
	diesBySIGTERM = "sigterm"
	exitsWithCode = "exit-1"
	exitsCleanly  = "exit-0"
	reportsError  = "error"
	// Never ends it; exits with a code once asked to stop, acknowledging nothing.
	diesWhenStopped = "dies-when-stopped"
	// Asks for a permission, and exits with a code once told to (diesNow).
	diesAsking = "dies-asking"
	// The turn ends first, then the process exits with a code.
	finishesThenDies  = "done-then-exit"
	failsAuthThenDies = "auth-then-exit"
)

// diedComment is what only the comment about a process that died says.
const diedComment = "process ended unexpectedly"

const (
	fakeCrashStderr = "fake CLI: out of memory"
	fakeLiveError   = "fake CLI: overloaded"
)

// The test binary plays a CLI when it is started under one's name
// (cliprofiletest.FakeOnPath).
func TestMain(m *testing.M) {
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case claude.Binary:
		runFakeCLI(fakeClaudeLine)
	case codex.Binary:
		runFakeCLI(fakeCodexLine)
	default:
		os.Exit(m.Run())
	}
}

func runFakeCLI(onLine func(line []byte)) {
	if slices.Contains(os.Args[1:], "--version") {
		fmt.Println("2.1.283")
		return
	}
	if slices.Contains(os.Args[1:], "--help") {
		fmt.Println("Commands:\n  app-server        Run the app server")
		return
	}
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			return
		}
		onLine(line)
	}
}

var fakeTurnDone bool

// diesNow is the file, in the CLI's working directory, whose appearance tells
// a fake CLI of this kind to die.
func diesNow(cli string) string { return "die-now-" + cli }

func crash() {
	fmt.Fprintln(os.Stderr, fakeCrashStderr)
	os.Exit(1)
}

var fakeTurn = regexp.MustCompile(`fake-turn=([a-z0-9-]+)`)

// fakeFrames is what a CLI prints for the things its turns do.
type fakeFrames struct {
	failed, done, authFailed, askPermission string
}

// endTurn carries out what the prompt asked for.
func endTurn(cli string, prompt []byte, frames fakeFrames) {
	m := fakeTurn.FindSubmatch(prompt)
	if m == nil || fakeTurnDone {
		return
	}
	fakeTurnDone = true
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		panic(err)
	}
	switch string(m[1]) {
	case diesBySIGKILL:
		if self.Kill() == nil {
			select {}
		}
	case diesBySIGTERM:
		if self.Signal(syscall.SIGTERM) == nil {
			select {}
		}
		// Windows has no SIGTERM to send.
		os.Exit(1)
	case exitsWithCode:
		crash()
	case exitsCleanly:
		os.Exit(0)
	case reportsError:
		fmt.Println(frames.failed)
	case diesAsking:
		fmt.Println(frames.askPermission)
		for {
			if _, err := os.Stat(diesNow(cli)); err == nil {
				crash()
			}
			time.Sleep(10 * time.Millisecond)
		}
	case finishesThenDies:
		fmt.Println(frames.done)
		crash()
	case failsAuthThenDies:
		fmt.Println(frames.authFailed)
		crash()
	}
}

func fakeClaudeLine(line []byte) {
	var msg struct {
		Type    string `json:"type"`
		Request struct {
			Subtype string `json:"subtype"`
		} `json:"request"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	if msg.Request.Subtype == "interrupt" {
		crash()
	}
	if msg.Type != "user" {
		return
	}
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"working"}]}}`)
	endTurn(claude.Binary, line, fakeFrames{
		failed: fmt.Sprintf(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":[%q]}`, fakeLiveError),
		done:   `{"type":"result","subtype":"success","is_error":false,"result":"working"}`,
		authFailed: `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","type":"message","content":[{"type":"text","text":"Not logged in"}]},"error":"authentication_failed","is_api_error_message":true}` + "\n" +
			`{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error","result":"Not logged in"}`,
		askPermission: `{"type":"control_request","request_id":"ask-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"},"tool_use_id":"tool-1"}}`,
	})
}

func fakeCodexLine(line []byte) {
	var req struct {
		ID     *int64 `json:"id"`
		Method string `json:"method"`
	}
	if json.Unmarshal(line, &req) != nil || req.ID == nil {
		return
	}
	if req.Method == "turn/interrupt" {
		crash()
	}
	result := `{}`
	switch req.Method {
	case "thread/start", "thread/resume":
		result = `{"thread":{"id":"thread-1"}}`
	case "turn/start":
		result = `{"turn":{"id":"turn-1"}}`
	}
	fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":%s}`+"\n", *req.ID, result)
	if req.Method != "turn/start" {
		return
	}
	fmt.Println(`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}}`)
	ended := func(turn string) string {
		return `{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thread-1","turn":{"id":"turn-1","items":[],` + turn + `}}}`
	}
	endTurn(codex.Binary, line, fakeFrames{
		failed:        ended(fmt.Sprintf(`"status":"failed","error":{"message":%q}`, fakeLiveError)),
		done:          ended(`"status":"completed"`),
		authFailed:    ended(`"status":"failed","error":{"message":"Not logged in","codexErrorInfo":"unauthorized"}`),
		askPermission: `{"jsonrpc":"2.0","id":900,"method":"item/commandExecution/requestApproval","params":{"threadId":"thread-1","turnId":"turn-1","itemId":"ask-1","command":"ls"}}`,
	})
}

// workEnv is the work engine, the worktree manager and the two CLIs' adapters
// wired together as main does it.
type workEnv struct {
	manager  *Manager
	works    *work.FileStore
	ops      *work.Operations
	roles    agentrole.Store
	sessions session.Store
	worktree *Worktree
}

func newWorkEnv(t *testing.T) workEnv {
	t.Helper()
	profiles := cliprofiletest.New(t).Store
	cliprofiletest.FakeOnPath(t, claude.Binary)
	cliprofiletest.FakeOnPath(t, codex.Binary)

	dataDir := t.TempDir()
	works, err := work.NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("work.NewFileStore: %v", err)
	}
	roles, err := agentrole.NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("agentrole.NewFileStore: %v", err)
	}
	settingsStore, err := settings.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("settings.NewStore: %v", err)
	}

	agents := agent.NewRegistry()
	agents.Register(session.AgentTypeClaude, claude.New(profiles))
	agents.Register(session.AgentTypeCodex, codex.New(profiles))

	steps := agentrole.Reader{Store: roles}
	engine := work.NewEngine(works, work.DefaultMaxNudges)
	engine.SetRoleProvider(steps)
	manager := NewManager(NewRegistry(initGitRepo(t), dataDir), agents, dataDir, session.LeaseBudgets{})
	t.Cleanup(func() {
		engine.Stop()
		manager.Shutdown()
	})
	manager.SetWorkEngine(engine)
	manager.SetWorkStore(works)
	works.AddOnChangeListener(manager)
	engine.SetSenderResolver(manager)
	engine.SetSessionTerminator(manager)
	engine.SetTurnSource(manager)
	engine.SetEndingSource(manager)
	works.AddOnChangeListener(engine)

	wt, err := manager.Get("")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	t.Cleanup(func() { manager.Release(wt) })
	return workEnv{
		manager:  manager,
		works:    works,
		ops:      work.NewOperations(works, NewWorkStarter(manager, roles, settingsStore), engine, steps),
		roles:    roles,
		sessions: wt.SessionStore,
		worktree: wt,
	}
}

// start runs a work whose kickoff has the fake CLI end its turn as turn says.
func (e workEnv) start(t *testing.T, agentType session.AgentType, turn string) work.Work {
	t.Helper()
	role := newRole(t, e.roles, agentrole.AgentRole{Name: string(agentType) + " " + turn, AgentType: agentType})
	w, err := e.works.Create(context.Background(), work.Work{
		AgentRoleID: role.ID, Title: "fake-turn=" + turn,
	})
	if err != nil {
		t.Fatalf("create work: %v", err)
	}
	w, err = e.ops.StartWork(context.Background(), w.ID, nil)
	if err != nil {
		t.Fatalf("start work: %v", err)
	}
	return w
}

func (e workEnv) work(t *testing.T, id string) work.Work {
	t.Helper()
	w, found, err := e.works.Get(id)
	if err != nil || !found {
		t.Fatalf("Get work: found=%v err=%v", found, err)
	}
	return w
}

func (e workEnv) comments(t *testing.T, workID string) []string {
	t.Helper()
	comments, err := e.works.ListComments(workID)
	if err != nil {
		t.Fatalf("ListComments: %v", err)
	}
	var bodies []string
	for _, c := range comments {
		bodies = append(bodies, c.Body)
	}
	return bodies
}

func (e workEnv) turn(t *testing.T, sessionID string) session.TurnState {
	t.Helper()
	meta, found, err := e.sessions.Get(sessionID)
	if err != nil || !found {
		t.Fatalf("Get session: found=%v err=%v", found, err)
	}
	return meta.Turn
}

// waitComments waits for the comment that explains a stop, which the engine
// adds just after it.
func (e workEnv) waitComments(t *testing.T, w work.Work) []string {
	t.Helper()
	waitUntil(t, "a comment", func() bool { return len(e.comments(t, w.ID)) > 0 })
	return e.comments(t, w.ID)
}

func (e workEnv) waitStopped(t *testing.T, w work.Work) {
	t.Helper()
	waitUntil(t, "the work to stop", func() bool {
		return e.work(t, w.ID).Status == work.StatusStopped
	})
}

// transcript reads the errors a session shows, and whether a nudge
// was sent into it.
func (e workEnv) transcript(t *testing.T, sessionID string) (errors []string, nudged bool) {
	t.Helper()
	lines, err := e.sessions.GetHistory(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	for _, line := range lines {
		rec, err := agent.DecodeRecord(line)
		if err != nil {
			t.Fatalf("decode %s: %v", line, err)
		}
		switch r := rec.(type) {
		case agent.ErrorRecord:
			errors = append(errors, r.Error)
		case agent.MessageRecord:
			nudged = nudged || r.Subtype == work.MessageSubtypeAutoContinue
		}
	}
	return errors, nudged
}

// A work's CLI process dying mid-turn stops the work at once, however it died
// and whichever CLI it was, and the session keeps saying what went wrong. The
// error that reports the death arrives ahead of the process's end, so this runs
// the whole path: a real process, its adapter, the turn, the engine.
func TestWorkStopsWhenItsAgentProcessDiesMidTurn(t *testing.T) {
	env := newWorkEnv(t)
	for _, agentType := range []session.AgentType{session.AgentTypeClaude, session.AgentTypeCodex} {
		for _, tc := range []struct {
			turn string
			// wantError is what the transcript shows; "" for no error at all,
			// "*" for one in the OS's own words.
			wantError string
		}{
			{diesBySIGKILL, "*"},
			{diesBySIGTERM, "*"},
			{exitsWithCode, fakeCrashStderr},
			{exitsCleanly, ""},
		} {
			t.Run(string(agentType)+"/"+tc.turn, func(t *testing.T) {
				t.Parallel()
				w := env.start(t, agentType, tc.turn)
				env.waitStopped(t, w)

				if got := env.waitComments(t, w); len(got) != 1 || !strings.Contains(got[0], diedComment) {
					t.Errorf("comments = %q, want one saying the process died", got)
				}
				if got := env.work(t, w.ID); got.NudgeCount != 0 {
					t.Errorf("nudges = %d, want none", got.NudgeCount)
				}
				errors, nudged := env.transcript(t, w.SessionID)
				if nudged {
					t.Error("the work was nudged")
				}
				switch {
				case tc.wantError == "" && len(errors) != 0:
					t.Errorf("errors = %q, want none", errors)
				case tc.wantError != "" && len(errors) != 1:
					t.Errorf("errors = %q, want exactly one", errors)
				case len(errors) == 1 && tc.wantError != "*" && !strings.Contains(errors[0], tc.wantError):
					t.Errorf("error = %q, want it to hold %q", errors[0], tc.wantError)
				}
				// What the session list marks a row as failed by.
				if got := env.turn(t, w.SessionID).LastOutcome; got != session.OutcomeProcessDied || !got.Failed() {
					t.Errorf("last outcome = %q, want %q, read as a failure", got, session.OutcomeProcessDied)
				}
			})
		}
	}
}

// An error the CLI reports and lives through is worth carrying on from.
func TestWorkIsNudgedAfterAnErrorItsCLISurvives(t *testing.T) {
	env := newWorkEnv(t)
	for _, agentType := range []session.AgentType{session.AgentTypeClaude, session.AgentTypeCodex} {
		t.Run(string(agentType), func(t *testing.T) {
			t.Parallel()
			w := env.start(t, agentType, reportsError)
			waitUntil(t, "the nudge", func() bool {
				_, nudged := env.transcript(t, w.SessionID)
				return nudged
			})
			if got := env.work(t, w.ID); got.Status != work.StatusActive || got.NudgeCount != 1 {
				t.Errorf("status = %q with %d nudges, want active with 1", got.Status, got.NudgeCount)
			}
			if errors, _ := env.transcript(t, w.SessionID); !slices.Equal(errors, []string{fakeLiveError}) {
				t.Errorf("errors = %q, want %q", errors, fakeLiveError)
			}
		})
	}
}

// An end somebody asked for stops the work without a comment: Pockode closing
// the process, and a stop whose CLI dies before acknowledging it — which still
// shows what the CLI said as it went.
func TestWorkStoppedOnPurposeGetsNoComment(t *testing.T) {
	env := newWorkEnv(t)
	var worksMu sync.Mutex
	var works []work.Work
	t.Run("stops", func(t *testing.T) {
		for _, agentType := range []session.AgentType{session.AgentTypeClaude, session.AgentTypeCodex} {
			for _, tc := range []struct {
				name       string
				stop       func(sessionID string) error
				wantErrors int
			}{
				{"stop, then death", func(id string) error {
					return env.worktree.ChatClient.Interrupt(context.Background(), id)
				}, 1},
				{"process closed", func(id string) error {
					env.worktree.ProcessManager.Close(id)
					return nil
				}, 0},
			} {
				t.Run(string(agentType)+"/"+tc.name, func(t *testing.T) {
					t.Parallel()
					w := env.start(t, agentType, diesWhenStopped)
					worksMu.Lock()
					works = append(works, w)
					worksMu.Unlock()
					waitUntil(t, "the turn", func() bool { return env.turn(t, w.SessionID).Open })
					if err := tc.stop(w.SessionID); err != nil {
						t.Fatalf("stop: %v", err)
					}
					env.waitStopped(t, w)

					if got := env.turn(t, w.SessionID).LastOutcome; got != session.OutcomeAborted {
						t.Errorf("last outcome = %q, want %q", got, session.OutcomeAborted)
					}
					if errors, _ := env.transcript(t, w.SessionID); len(errors) != tc.wantErrors {
						t.Errorf("errors = %q, want %d", errors, tc.wantErrors)
					}
				})
			}
		}
	})

	// A comment follows its stop, so one still on its way is given the time it
	// takes another work to die and be explained. Stopping the engine instead
	// would cancel the very write this looks for.
	env.waitComments(t, env.start(t, session.AgentTypeClaude, exitsWithCode))
	for _, w := range works {
		if got := env.comments(t, w.ID); len(got) != 0 {
			t.Errorf("%s: comments = %q, want none", w.ID, got)
		}
	}
}

// A process that dies once its turn is over changes nothing about how the turn
// ended: a finished one is nudged, a refused credential keeps its own comment.
func TestProcessDyingAfterItsTurnAddsNoComment(t *testing.T) {
	env := newWorkEnv(t)
	for _, agentType := range []session.AgentType{session.AgentTypeClaude, session.AgentTypeCodex} {
		t.Run(string(agentType)+"/finished", func(t *testing.T) {
			t.Parallel()
			w := env.start(t, agentType, finishesThenDies)
			waitUntil(t, "the nudge", func() bool { return env.work(t, w.ID).NudgeCount > 0 })
			if got := env.comments(t, w.ID); len(got) != 0 {
				t.Errorf("comments = %q, want none", got)
			}
		})
		t.Run(string(agentType)+"/auth failed", func(t *testing.T) {
			t.Parallel()
			w := env.start(t, agentType, failsAuthThenDies)
			env.waitStopped(t, w)
			if got := env.waitComments(t, w); len(got) != 1 || !strings.Contains(got[0], "couldn't authenticate") {
				t.Errorf("comments = %q, want only the auth failure's", got)
			}
		})
	}
}

// A permission request on screen when its process dies expires saying so,
// whichever event reports the death first.
func TestPermissionRequestSaysItsProcessDied(t *testing.T) {
	env := newWorkEnv(t)
	for _, agentType := range []session.AgentType{session.AgentTypeClaude, session.AgentTypeCodex} {
		t.Run(string(agentType), func(t *testing.T) {
			t.Parallel()
			binary := map[session.AgentType]string{session.AgentTypeClaude: claude.Binary, session.AgentTypeCodex: codex.Binary}[agentType]
			w := env.start(t, agentType, diesAsking)
			waitUntil(t, "the request", func() bool { return env.turn(t, w.SessionID).AwaitingAnswerTo("ask-1") })
			if err := os.WriteFile(filepath.Join(env.worktree.WorkDir, diesNow(binary)), nil, 0o600); err != nil {
				t.Fatal(err)
			}

			var reasons []agent.CancelReason
			waitUntil(t, "the request to expire", func() bool {
				reasons = nil
				lines, err := env.sessions.GetHistory(context.Background(), w.SessionID)
				if err != nil {
					t.Fatalf("GetHistory: %v", err)
				}
				for _, line := range lines {
					rec, err := agent.DecodeRecord(line)
					if err != nil {
						t.Fatalf("decode %s: %v", line, err)
					}
					if r, ok := rec.(agent.RequestCancelledRecord); ok {
						reasons = append(reasons, r.Reason)
					}
				}
				return len(reasons) > 0
			})
			if !slices.Equal(reasons, []agent.CancelReason{agent.ReasonProcessEnded}) {
				t.Errorf("reasons = %q, want %q once", reasons, agent.ReasonProcessEnded)
			}
		})
	}
}
