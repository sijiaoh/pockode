package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/contents"
	"github.com/pockode/server/session"
)

// newTestSession creates an appSession with a buffered events channel for unit
// tests. Every session Start builds has a usage observer and a resume store, and
// notifications are dispatched straight to them — a test session without them
// turns the first usage notification into a nil dereference instead of a failed
// assertion.
func newTestSession() *appSession {
	ctx, cancel := context.WithCancel(context.Background())
	opts := agent.StartOptions{}
	return &appSession{
		log:               testLogger(),
		events:            make(chan agent.AgentEvent, 100),
		procCtx:           ctx,
		cancel:            cancel,
		stdin:             &discardWriteCloser{},
		pendingRPCResults: &sync.Map{},
		pendingApprovals:  &sync.Map{},
		toolInputs:        map[string]json.RawMessage{},
		resume:            newResumeStateStore(opts, testLogger()),
		usage:             newUsageObserver(testLogger(), opts),
	}
}

// notify feeds the session one server notification, as the read loop would.
func (s *appSession) notify(method, params string) {
	s.handleNotification(rpcMessage{Method: method, Params: json.RawMessage(params)})
}

// drainEvents reads all currently buffered events from the channel.
func drainEvents(ch <-chan agent.AgentEvent) []agent.AgentEvent {
	var events []agent.AgentEvent
	for {
		select {
		case ev := <-ch:
			events = append(events, ev)
		default:
			return events
		}
	}
}

// storedFields reads the fields several record types share off the line an
// event is stored as — the form a fork's anchor search and a replay read. A
// field the event's record type does not have reads as empty.
func storedFields(t *testing.T, event agent.AgentEvent) recordFields {
	t.Helper()
	rec, ok := event.Encode().(agent.Record)
	if !ok {
		t.Fatalf("%T is not recorded", event)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal %T: %v", event, err)
	}
	var fields recordFields
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("read back %s: %v", raw, err)
	}
	return fields
}

type recordFields struct {
	ToolUseID         string `json:"tool_use_id"`
	ParentToolUseID   string `json:"parent_tool_use_id"`
	ProviderMessageID string `json:"provider_message_id"`
	MessageID         string `json:"message_id"`
}

// waitForEvent reads the next event, failing if it never arrives.
func waitForEvent(t *testing.T, sess *appSession) agent.AgentEvent {
	t.Helper()
	select {
	case ev := <-sess.events:
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for an event")
		return nil
	}
}

// testLogger keeps unit tests from writing the CLI's chatter to the test output.
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// discardWriteCloser is a no-op writer for tests that don't send data to a real process.
type discardWriteCloser struct{}

func (d *discardWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardWriteCloser) Close() error                { return nil }

// recordingWriteCloser captures what the session writes to the CLI's stdin.
type recordingWriteCloser struct {
	mu     sync.Mutex
	writes [][]byte
}

func (r *recordingWriteCloser) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes = append(r.writes, append([]byte(nil), p...))
	return len(p), nil
}

func (r *recordingWriteCloser) Close() error { return nil }

// requests returns the requests written so far. Replies, which carry no method,
// are skipped. It takes no *testing.T because the scripted responder polls it
// from a goroutine, where failing a test is not allowed.
func (r *recordingWriteCloser) requests() []rpcRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	reqs := make([]rpcRequest, 0, len(r.writes))
	for _, w := range r.writes {
		var req rpcRequest
		if err := json.Unmarshal(w, &req); err != nil || req.Method == "" {
			continue
		}
		reqs = append(reqs, req)
	}
	return reqs
}

// waitForRequest returns the first request written with the given method.
// Requests are written from goroutines, so they can trail the call that caused
// them.
func (r *recordingWriteCloser) waitForRequest(t *testing.T, method string) rpcRequest {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, req := range r.requests() {
			if req.Method == method {
				return req
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for a %s request", method)
	return rpcRequest{}
}

// --- Thread parameters ---

func TestBuildThreadParams_MCPServers(t *testing.T) {
	// A named worktree splits DataDir (session state) from MCPServerDir (where
	// server.json lives). The MCP proxy must point at the server dir; otherwise it
	// would look for server.json in the worktree dir, which has none.
	sess := &appSession{
		opts: agent.StartOptions{
			WorkDir:      "/tmp/work",
			DataDir:      "/tmp/data/worktrees/feature-x",
			MCPServerDir: "/tmp/data",
			Mode:         session.ModeDefault,
		},
		exe: "/usr/local/bin/pockode",
	}

	params := sess.buildThreadParams()

	if params["cwd"] != "/tmp/work" {
		t.Errorf("cwd = %v, want the work dir", params["cwd"])
	}

	cfgObj, ok := params["config"].(map[string]interface{})
	if !ok {
		t.Fatal("expected config key in thread params")
	}
	mcpServers, ok := cfgObj["mcp_servers"].(map[string]interface{})
	if !ok {
		t.Fatal("expected mcp_servers in config")
	}
	pockode, ok := mcpServers["pockode"].(map[string]interface{})
	if !ok {
		t.Fatal("expected pockode server in mcp_servers")
	}
	if pockode["command"] != "/usr/local/bin/pockode" {
		t.Errorf("expected command to be exe path, got %v", pockode["command"])
	}
	args, ok := pockode["args"].([]string)
	if !ok {
		t.Fatal("expected args to be []string")
	}
	if len(args) != 3 || args[0] != "mcp" || args[1] != "--data-dir" || args[2] != "/tmp/data" {
		t.Errorf("unexpected args: %v", args)
	}
}

// The proxy is spawned per thread, so the session it speaks for is named right
// in the spawn; a tool call then arrives at the server knowing who made it.
func TestBuildThreadParams_MCPArgsCarryIdentity(t *testing.T) {
	sess := &appSession{
		opts: agent.StartOptions{
			WorkDir:   "/tmp/work",
			DataDir:   "/tmp/data",
			SessionID: "s1",
			Worktree:  "feature-x",
			Mode:      session.ModeDefault,
		},
		exe: "/usr/local/bin/pockode",
	}

	args := sess.buildThreadParams()["config"].(map[string]interface{})["mcp_servers"].(map[string]interface{})["pockode"].(map[string]interface{})["args"].([]string)
	for _, want := range [][2]string{{"--session-id", "s1"}, {"--worktree", "feature-x"}} {
		if !hasFlagValue(args, want[0], want[1]) {
			t.Errorf("args %v missing %s %s", args, want[0], want[1])
		}
	}
}

// The main worktree has no name, so it is not passed: an empty --worktree would
// make the flags depend on where the session happens to run.
func TestBuildThreadParams_MainWorktreeIsUnnamed(t *testing.T) {
	sess := &appSession{
		opts: agent.StartOptions{WorkDir: "/tmp/work", DataDir: "/tmp/data", SessionID: "s1"},
		exe:  "/usr/local/bin/pockode",
	}

	args := sess.buildThreadParams()["config"].(map[string]interface{})["mcp_servers"].(map[string]interface{})["pockode"].(map[string]interface{})["args"].([]string)
	for _, arg := range args {
		if arg == "--worktree" {
			t.Errorf("main worktree session passed --worktree: %v", args)
		}
	}
}

// The proxy's instructions describe the tools, the same in every session: an
// HTML-first session differs in its developer instructions, not in the proxy
// it spawns.
func TestBuildThreadParams_ProxyIsTheSameInEveryMode(t *testing.T) {
	proxy := func(htmlFirst bool) []string {
		sess := &appSession{
			opts: agent.StartOptions{WorkDir: "/tmp/work", DataDir: "/tmp/data", SessionID: "s1", HTMLFirst: htmlFirst},
			exe:  "/usr/local/bin/pockode",
		}
		return sess.buildThreadParams()["config"].(map[string]interface{})["mcp_servers"].(map[string]interface{})["pockode"].(map[string]interface{})["args"].([]string)
	}
	if plain, htmlFirst := proxy(false), proxy(true); !slices.Equal(plain, htmlFirst) {
		t.Errorf("proxy args differ by mode: %v vs %v", plain, htmlFirst)
	}
}

// hasFlagValue reports whether args contains flag followed by value.
func hasFlagValue(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestBuildThreadParams_MCPDirFallsBackToDataDir(t *testing.T) {
	// Without a split (single-dir setups), the MCP proxy uses DataDir.
	sess := &appSession{
		opts: agent.StartOptions{WorkDir: "/tmp/work", DataDir: "/tmp/data", Mode: session.ModeDefault},
		exe:  "/usr/local/bin/pockode",
	}

	args := sess.buildThreadParams()["config"].(map[string]interface{})["mcp_servers"].(map[string]interface{})["pockode"].(map[string]interface{})["args"].([]string)
	if len(args) != 3 || args[2] != "/tmp/data" {
		t.Errorf("expected --data-dir to fall back to DataDir, got %v", args)
	}
}

func TestBuildThreadParams_DisableMCP(t *testing.T) {
	// Tests run against the test binary, which is not an MCP server; pointing
	// Codex at it only produces startup failures.
	sess := &appSession{
		opts: agent.StartOptions{WorkDir: "/tmp/work", DataDir: "/tmp/data", DisableMCP: true},
		exe:  "/usr/local/bin/pockode",
	}

	cfgObj := sess.buildThreadParams()["config"].(map[string]interface{})
	if _, ok := cfgObj["mcp_servers"]; ok {
		t.Error("expected no mcp_servers when MCP is disabled")
	}
}

func TestBuildThreadParams_ApprovalPolicy(t *testing.T) {
	tests := []struct {
		mode session.Mode
		want map[string]string
	}{
		// Default omits both, leaving them to the user's Codex config.
		{session.ModeDefault, map[string]string{}},
		{session.ModeYolo, map[string]string{"approvalPolicy": "never", "sandbox": "danger-full-access"}},
		// Unattended launches exactly as yolo, under which Codex raises no
		// request for a reviewer to answer.
		{session.ModeUnattended, map[string]string{"approvalPolicy": "never", "sandbox": "danger-full-access"}},
	}

	for _, tt := range tests {
		t.Run(string(tt.mode), func(t *testing.T) {
			sess := &appSession{
				opts: agent.StartOptions{WorkDir: "/tmp/work", DataDir: "/tmp/data", DisableMCP: true, Mode: tt.mode},
				exe:  "/usr/local/bin/pockode",
			}

			params := sess.buildThreadParams()
			for _, key := range []string{"approvalPolicy", "sandbox"} {
				got, sent := params[key]
				want, wantSent := tt.want[key]
				if sent != wantSent || (sent && got != want) {
					t.Errorf("%s = %v (sent: %v), want %q (sent: %v)", key, got, sent, want, wantSent)
				}
			}
		})
	}
}

func TestBuildThreadParams_Model(t *testing.T) {
	sess := &appSession{opts: agent.StartOptions{DisableMCP: true, Model: "gpt-5.1-codex"}}
	if got := sess.buildThreadParams()["model"]; got != "gpt-5.1-codex" {
		t.Errorf("model = %v, want the requested model", got)
	}

	sess = &appSession{opts: agent.StartOptions{DisableMCP: true}}
	if _, ok := sess.buildThreadParams()["model"]; ok {
		t.Error("expected no model key when none was requested")
	}
}

// Effort has no field of its own on thread/start, so it rides in as a config
// override under config.toml's key.
func TestBuildThreadParams_Effort(t *testing.T) {
	sess := &appSession{opts: agent.StartOptions{DisableMCP: true, Effort: "low"}}
	cfg := sess.buildThreadParams()["config"].(map[string]interface{})
	if cfg["model_reasoning_effort"] != "low" {
		t.Errorf("model_reasoning_effort = %v, want %q", cfg["model_reasoning_effort"], "low")
	}

	sess = &appSession{opts: agent.StartOptions{DisableMCP: true}}
	cfg = sess.buildThreadParams()["config"].(map[string]interface{})
	if _, ok := cfg["model_reasoning_effort"]; ok {
		t.Error("expected no effort override when none was requested")
	}
}

// Without a summary configured a reasoning item completes empty, and every
// thinking row would be a bare duration.
func TestBuildThreadParams_ReasoningSummary(t *testing.T) {
	sess := &appSession{opts: agent.StartOptions{DisableMCP: true}}
	cfg := sess.buildThreadParams()["config"].(map[string]interface{})
	if cfg["model_reasoning_summary"] != "auto" {
		t.Errorf("model_reasoning_summary = %v, want %q", cfg["model_reasoning_summary"], "auto")
	}
}

// --- Reasoning ---

// Shapes measured on codex-cli 0.160.0 with a summary configured: the item
// starts empty, the summary streams in as deltas tagged with their part, and
// the item completes holding the whole of it.
func TestReasoning_RecordedWithTheEnginesDuration(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	sess.notify("turn/started", `{"threadId":"t","turn":{"id":"u","items":[],"status":"inProgress"}}`)

	sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1000,"item":{"type":"reasoning","id":"rs","summary":[],"content":[]}}`)
	sess.notify("item/completed", `{"threadId":"t","turnId":"u","completedAtMs":3500,"item":{"type":"reasoning","id":"rs",
		"summary":["**Counting**\n\nMultiples of 3 first.","**Checking**"],"content":["raw"]}}`)

	events := drainEvents(sess.events)
	want := agent.ThinkingEvent{
		Content:           "**Counting**\n\nMultiples of 3 first.\n\n**Checking**",
		FullReasoning:     "raw",
		DurationMs:        2500,
		ProviderMessageID: "u",
	}
	// The start is the signal, before any text arrives.
	if len(events) != 2 || events[0] != (agent.ThinkingDeltaEvent{}) || events[1] != want {
		t.Errorf("events = %+v, want the signal and then %+v", events, want)
	}
}

// An empty item is still a thinking that happened; a start never seen leaves
// nothing to measure from.
func TestReasoning_EmptyAndUnmeasured(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	sess.notify("turn/started", `{"threadId":"t","turn":{"id":"u","items":[],"status":"inProgress"}}`)

	sess.notify("item/completed", `{"threadId":"t","turnId":"u","completedAtMs":3500,"item":{"type":"reasoning","id":"rs","summary":[],"content":[]}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 || events[0] != (agent.ThinkingEvent{ProviderMessageID: "u"}) {
		t.Errorf("events = %+v, want one empty, unmeasured thinking", events)
	}
}

// The deltas concatenate into exactly the text the record will hold, so a part
// that begins carries its separator — once per part boundary crossed.
func TestReasoning_DeltasBuildTheRecordedText(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":{"type":"reasoning","id":"rs","summary":[],"content":[]}}`)
	sess.notify("item/reasoning/summaryTextDelta", `{"threadId":"t","turnId":"u","itemId":"rs","summaryIndex":0,"delta":"**Counting**"}`)
	sess.notify("item/reasoning/summaryTextDelta", `{"threadId":"t","turnId":"u","itemId":"rs","summaryIndex":0,"delta":" multiples"}`)
	sess.notify("item/reasoning/summaryPartAdded", `{"threadId":"t","turnId":"u","itemId":"rs","summaryIndex":1}`)
	sess.notify("item/reasoning/summaryTextDelta", `{"threadId":"t","turnId":"u","itemId":"rs","summaryIndex":2,"delta":"**Done**"}`)
	sess.notify("item/reasoning/textDelta", `{"threadId":"t","turnId":"u","itemId":"rs","contentIndex":0,"delta":"raw"}`)

	var summary, full strings.Builder
	for _, ev := range drainEvents(sess.events) {
		delta, ok := ev.(agent.ThinkingDeltaEvent)
		if !ok {
			t.Fatalf("unexpected event %+v", ev)
		}
		summary.WriteString(delta.ContentDelta)
		full.WriteString(delta.FullReasoningDelta)
	}
	if got, want := summary.String(), strings.Join([]string{"**Counting** multiples", "", "**Done**"}, "\n\n"); got != want {
		t.Errorf("summary so far = %q, want %q", got, want)
	}
	if full.String() != "raw" {
		t.Errorf("full reasoning so far = %q, want %q", full.String(), "raw")
	}
}

// A subagent's thinking is described in its own row; the main agent's tail line
// must not say the main agent is thinking. Its record is still kept, filed under
// the spawn.
func TestReasoning_SubagentThinkingIsRecordedButNotSignalled(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"child","turnId":"turn-child","startedAtMs":10,"item":{"type":"reasoning","id":"rs","summary":[],"content":[]}}`)
	sess.notify("item/reasoning/summaryTextDelta", `{"threadId":"child","turnId":"turn-child","itemId":"rs","summaryIndex":0,"delta":"hm"}`)
	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":40,"item":{"type":"reasoning","id":"rs","summary":["hm"],"content":[]}}`)

	events := drainEvents(sess.events)
	want := agent.ThinkingEvent{Content: "hm", DurationMs: 30, ParentToolUseID: "call_spawn"}
	if len(events) != 1 || events[0] != want {
		t.Errorf("events = %+v, want only the record %+v", events, want)
	}
}

// A turn ending forgets what it cut off, and only its own: a subagent may still
// be reasoning when its parent's turn is over.
func TestReasoning_TurnEndForgetsOnlyItsOwnThread(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"main","turnId":"turn-main","startedAtMs":10,"item":{"type":"reasoning","id":"rs-main","summary":[],"content":[]}}`)
	sess.notify("item/started", `{"threadId":"child","turnId":"turn-child","startedAtMs":10,"item":{"type":"reasoning","id":"rs-child","summary":[],"content":[]}}`)
	sess.notify("turn/completed", `{"threadId":"main","turn":{"id":"turn-main","items":[],"status":"interrupted"}}`)
	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":50,"item":{"type":"reasoning","id":"rs-child","summary":[],"content":[]}}`)

	if _, ok := sess.reasoningItems["rs-main"]; ok {
		t.Error("the reasoning the interrupt cut off outlived its turn")
	}
	var got []agent.ThinkingEvent
	for _, ev := range drainEvents(sess.events) {
		if th, ok := ev.(agent.ThinkingEvent); ok {
			got = append(got, th)
		}
	}
	if len(got) != 1 || got[0].DurationMs != 40 {
		t.Errorf("thinking records = %+v, want the subagent's, still measured", got)
	}
}

// --- Item translation ---

func TestItemStarted_CommandExecution(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":{
		"type":"commandExecution","id":"exec-1",
		"command":"/bin/bash -lc 'echo hi'","cwd":"/tmp/work","status":"inProgress"}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	call, ok := events[0].(agent.ToolCallEvent)
	if !ok {
		t.Fatalf("expected ToolCallEvent, got %T", events[0])
	}
	if call.ToolName != "Bash" || call.ToolUseID != "exec-1" {
		t.Errorf("unexpected call: %+v", call)
	}
	var input map[string]string
	if err := json.Unmarshal(call.ToolInput, &input); err != nil {
		t.Fatalf("tool input is not an object: %v", err)
	}
	if input["command"] != "/bin/bash -lc 'echo hi'" || input["cwd"] != "/tmp/work" {
		t.Errorf("unexpected tool input: %v", input)
	}
}

func TestItemCompleted_CommandExecution(t *testing.T) {
	tests := []struct {
		name        string
		item        string
		wantResult  string
		wantIsError bool
	}{
		{
			name:       "output",
			item:       `{"type":"commandExecution","id":"e","status":"completed","exitCode":0,"aggregatedOutput":"hello\n"}`,
			wantResult: "hello\n",
		},
		{
			// Measured on codex-cli 0.153.0: a command that writes nothing
			// reports aggregatedOutput as null, and it succeeded.
			name:       "silent success",
			item:       `{"type":"commandExecution","id":"e","status":"completed","exitCode":0,"aggregatedOutput":null}`,
			wantResult: "",
		},
		{
			// A silent failure would otherwise render as an empty result with
			// no hint that the command did not succeed.
			name:        "silent failure",
			item:        `{"type":"commandExecution","id":"e","status":"failed","exitCode":2,"aggregatedOutput":null}`,
			wantResult:  "(no output, exit code 2)",
			wantIsError: true,
		},
		{
			name:        "declined",
			item:        `{"type":"commandExecution","id":"e","status":"declined","exitCode":null,"aggregatedOutput":null}`,
			wantResult:  deniedByUser,
			wantIsError: true,
		},
		{
			name:        "failed with output",
			item:        `{"type":"commandExecution","id":"e","status":"failed","exitCode":1,"aggregatedOutput":"boom\n"}`,
			wantResult:  "boom\n",
			wantIsError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()

			sess.notify("item/completed", `{"threadId":"t","turnId":"u","completedAtMs":1,"item":`+tt.item+`}`)

			events := drainEvents(sess.events)
			if len(events) != 1 {
				t.Fatalf("expected 1 event, got %d", len(events))
			}
			result := events[0].(agent.ToolResultEvent)
			if result.ToolResult != tt.wantResult {
				t.Errorf("ToolResult = %q, want %q", result.ToolResult, tt.wantResult)
			}
			if result.IsError != tt.wantIsError {
				t.Errorf("IsError = %v, want %v", result.IsError, tt.wantIsError)
			}
		})
	}
}

// The patch comes across as Codex sent it, because web/src/lib/codexChanges.ts
// renders that shape; file_path is what the collapsed row shows.
func TestItemStarted_FileChange(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":{
		"type":"fileChange","id":"patch-1","status":"inProgress","changes":[
		{"path":"/tmp/work/a.txt","kind":{"type":"update","move_path":null},"diff":"@@ -1 +1 @@\n-a\n+b\n"}]}}`)

	call := drainEvents(sess.events)[0].(agent.ToolCallEvent)
	if call.ToolName != "Edit" || call.ToolUseID != "patch-1" {
		t.Errorf("unexpected call: %+v", call)
	}
	var input struct {
		FilePath string            `json:"file_path"`
		Changes  []json.RawMessage `json:"changes"`
	}
	if err := json.Unmarshal(call.ToolInput, &input); err != nil {
		t.Fatalf("tool input is not the expected object: %v", err)
	}
	if input.FilePath != "/tmp/work/a.txt" {
		t.Errorf("file_path = %q", input.FilePath)
	}
	if len(input.Changes) != 1 {
		t.Errorf("changes = %v, want the patch passed through", input.Changes)
	}
}

func TestItemCompleted_FileChange(t *testing.T) {
	tests := []struct {
		status      string
		wantResult  string
		wantIsError bool
	}{
		// A patch reports no output, so a successful one says nothing and the
		// call's own input is what the user reads.
		{"completed", "", false},
		{"declined", deniedByUser, true},
		{"failed", "The patch could not be applied.", true},
	}

	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()

			sess.notify("item/completed", `{"threadId":"t","turnId":"u","completedAtMs":1,"item":{
				"type":"fileChange","id":"patch-1","status":"`+tt.status+`","changes":[]}}`)

			result := drainEvents(sess.events)[0].(agent.ToolResultEvent)
			if result.ToolResult != tt.wantResult || result.IsError != tt.wantIsError {
				t.Errorf("got %+v, want %q / %v", result, tt.wantResult, tt.wantIsError)
			}
		})
	}
}

func TestItemStarted_MCPToolCall(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":{
		"type":"mcpToolCall","id":"call-1","server":"pockode","tool":"work_get",
		"status":"inProgress","arguments":{"id":"w1"}}}`)

	call := drainEvents(sess.events)[0].(agent.ToolCallEvent)
	if call.ToolName != "pockode:work_get" {
		t.Errorf("ToolName = %q, want server:tool", call.ToolName)
	}
	if string(call.ToolInput) != `{"id":"w1"}` {
		t.Errorf("ToolInput = %s, want the arguments verbatim", call.ToolInput)
	}
}

// An argument-less tool must still produce valid JSON input, not an empty
// string the frontend cannot parse. `arguments` is typed as any JSON, so both
// ways of saying "none" have to land on the same object.
func TestItemStarted_MCPToolCallWithoutArguments(t *testing.T) {
	tests := []struct {
		name string
		item string
	}{
		{"omitted", `{"type":"mcpToolCall","id":"call-1","server":"pockode","tool":"story_list","status":"inProgress"}`},
		{"null", `{"type":"mcpToolCall","id":"call-1","server":"pockode","tool":"story_list","status":"inProgress","arguments":null}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()

			sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":`+tt.item+`}`)

			call := drainEvents(sess.events)[0].(agent.ToolCallEvent)
			if string(call.ToolInput) != `{}` {
				t.Errorf("ToolInput = %s, want an empty object", call.ToolInput)
			}
		})
	}
}

func TestItemCompleted_MCPToolCall(t *testing.T) {
	tests := []struct {
		name        string
		item        string
		wantResult  string
		wantIsError bool
	}{
		{
			name:       "ok",
			item:       `{"type":"mcpToolCall","id":"c","server":"s","tool":"t","status":"completed","result":{"content":[{"type":"text","text":"done"}]}}`,
			wantResult: "done",
		},
		{
			name:       "several content parts",
			item:       `{"type":"mcpToolCall","id":"c","server":"s","tool":"t","status":"completed","result":{"content":[{"type":"text","text":"one"},{"type":"text","text":"two"}]}}`,
			wantResult: "one\ntwo",
		},
		{
			name:        "failed",
			item:        `{"type":"mcpToolCall","id":"c","server":"s","tool":"t","status":"failed","error":{"message":"tool not found"}}`,
			wantResult:  "tool not found",
			wantIsError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()

			sess.notify("item/completed", `{"threadId":"t","turnId":"u","completedAtMs":1,"item":`+tt.item+`}`)

			result := drainEvents(sess.events)[0].(agent.ToolResultEvent)
			if result.ToolResult != tt.wantResult || result.IsError != tt.wantIsError {
				t.Errorf("got %+v, want %q / %v", result, tt.wantResult, tt.wantIsError)
			}
		})
	}
}

func TestItemCompleted_AgentMessage(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/completed", `{"threadId":"t","turnId":"u","completedAtMs":1,"item":{
		"type":"agentMessage","id":"msg_1","text":"hello there","phase":"final_answer"}}`)

	text, ok := drainEvents(sess.events)[0].(agent.TextEvent)
	if !ok || text.Content != "hello there" {
		t.Errorf("expected the message text, got %v", text)
	}
}

// The turn every event came out of is stamped on it, which is the whole
// prerequisite for forking: a fork can only name the point it was taken at in
// Codex's own terms, and a turn id is the anchor `thread/fork` accepts. Without
// this a Codex fork carries nothing (see carriableThread).
func TestEventsCarryTheirTurnID(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	// No turn/started: the id must come from the notification each item arrived
	// in, so that a record still names its turn after the session has moved on.
	sess.notify("item/started", `{"threadId":"t","turnId":"turn-7","startedAtMs":1,"item":{
		"type":"commandExecution","id":"exec-1","command":"echo hi","cwd":"/tmp","status":"inProgress"}}`)
	sess.notify("item/completed", `{"threadId":"t","turnId":"turn-7","completedAtMs":2,"item":{
		"type":"commandExecution","id":"exec-1","status":"completed","exitCode":0,"aggregatedOutput":"hi\n"}}`)
	sess.notify("item/completed", `{"threadId":"t","turnId":"turn-7","completedAtMs":3,"item":{
		"type":"fileChange","id":"patch-1","status":"completed","changes":[]}}`)
	sess.notify("item/completed", `{"threadId":"t","turnId":"turn-7","completedAtMs":4,"item":{
		"type":"mcpToolCall","id":"mcp-1","server":"pockode","tool":"work_get","status":"completed",
		"result":{"content":[{"type":"text","text":"ok"}]}}}`)
	sess.notify("item/completed", `{"threadId":"t","turnId":"turn-7","completedAtMs":5,"item":{
		"type":"agentMessage","id":"msg-1","text":"done","phase":"final_answer"}}`)

	// Read as records, because that is the form a fork's anchor is searched in.
	events := drainEvents(sess.events)
	if len(events) != 5 {
		t.Fatalf("expected the call and the four results, got %v", events)
	}
	for _, event := range events {
		if got := storedFields(t, event).ProviderMessageID; got != "turn-7" {
			t.Errorf("%T carries provider message id %q, want the turn id", event, got)
		}
	}
}

// Nothing Pockode raises by itself belongs to a turn, and saying one anyway
// would anchor a fork on a turn the record did not come out of.
func TestEventsOutsideATurnCarryNoTurnID(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("warning", `{"message":"heads up"}`)

	if got := storedFields(t, drainEvents(sess.events)[0]).ProviderMessageID; got != "" {
		t.Errorf("provider message id = %q, want none", got)
	}
}

// --- Subagent threads ---

// newSubagentTestSession is a session on thread "main" whose model has spawned
// a subagent on thread "child" through call "call_spawn", in the order
// codex-cli 0.159.3 reports it: the spawn on the parent's thread first, then the
// child's own turn. The spawn's own call is drained, so each test sees only
// what follows it.
func newSubagentTestSession() *appSession {
	sess := newTestSession()
	sess.stateMu.Lock()
	sess.threadID = "main"
	sess.stateMu.Unlock()
	sess.notify("turn/started", `{"threadId":"main","turn":{"id":"turn-main","items":[],"status":"inProgress"}}`)
	sess.notify("item/started", `{"threadId":"main","turnId":"turn-main","startedAtMs":1,"item":{
		"type":"subAgentActivity","id":"call_spawn","kind":"started","agentThreadId":"child","agentPath":"/root/reader"}}`)
	sess.notify("turn/started", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"inProgress"}}`)
	drainEvents(sess.events)
	return sess
}

// The spawn is drawn as a subagent call, once, though both halves of its item
// report it — it is the row the child's records are filed under.
func TestSubagentSpawnIsATaskCall(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	sess.stateMu.Lock()
	sess.threadID = "main"
	sess.stateMu.Unlock()

	spawn := `{"threadId":"main","turnId":"turn-main","startedAtMs":1,"item":{
		"type":"subAgentActivity","id":"call_spawn","kind":"started","agentThreadId":"child","agentPath":"/root/reader"}}`
	sess.notify("item/started", spawn)
	sess.notify("item/completed", spawn)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected one call for the spawn, got %v", events)
	}
	call, ok := events[0].(agent.ToolCallEvent)
	if !ok {
		t.Fatalf("event = %#v, want a tool call", events[0])
	}
	if call.ToolUseID != "call_spawn" || call.ToolName != "Task" ||
		string(call.ToolInput) != `{"agent_path":"/root/reader"}` ||
		call.ParentToolUseID != "" || call.ProviderMessageID != "turn-main" {
		t.Errorf("call = %+v, want a Task named after the agent, in the session's own turn", call)
	}
}

// The other shape a spawn comes in on codex-cli 0.159.3 (measured with
// gpt-5.6-luna): a spawnAgent collabAgentToolCall, which names the new thread
// only on completion and carries the prompt. The child's items that follow are
// filed under it like the other shape's.
func TestSpawnAgentCallIsATaskCall(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	sess.stateMu.Lock()
	sess.threadID = "main"
	sess.stateMu.Unlock()

	sess.notify("item/started", `{"threadId":"main","turnId":"turn-main","startedAtMs":1,"item":{
		"type":"collabAgentToolCall","id":"exec-spawn","tool":"spawnAgent","status":"inProgress",
		"senderThreadId":"main","receiverThreadIds":[],"prompt":"Read a.go","agentsStates":{}}}`)
	sess.notify("item/completed", `{"threadId":"main","turnId":"turn-main","completedAtMs":2,"item":{
		"type":"collabAgentToolCall","id":"exec-spawn","tool":"spawnAgent","status":"completed",
		"senderThreadId":"main","receiverThreadIds":["child"],"prompt":"Read a.go",
		"agentsStates":{"child":{"status":"pendingInit","message":null}}}}`)
	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":3,"item":{
		"type":"agentMessage","id":"msg-1","text":"it is retry1","phase":"final_answer"}}`)

	events := drainEvents(sess.events)
	if len(events) != 2 {
		t.Fatalf("expected the spawn's call and the child's text, got %v", events)
	}
	call, ok := events[0].(agent.ToolCallEvent)
	if !ok || call.ToolUseID != "exec-spawn" || call.ToolName != "Task" ||
		string(call.ToolInput) != `{"prompt":"Read a.go"}` {
		t.Errorf("first event = %+v, want a Task carrying the prompt", events[0])
	}
	if parent := storedFields(t, events[1]).ParentToolUseID; parent != "exec-spawn" {
		t.Errorf("child text names parent %q, want the spawn", parent)
	}
}

// What a subagent does arrives on the same connection as the session's own
// thread, and is told apart only by the thread it names.
func TestSubagentItemsNameTheSpawningCall(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"child","turnId":"turn-child","startedAtMs":2,"item":{
		"type":"commandExecution","id":"exec-1","command":"cat a.txt","cwd":"/tmp","status":"inProgress"}}`)
	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":3,"item":{
		"type":"commandExecution","id":"exec-1","status":"completed","exitCode":0,"aggregatedOutput":"hi\n"}}`)
	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":4,"item":{
		"type":"agentMessage","id":"msg-1","text":"it says hi","phase":"final_answer"}}`)

	events := drainEvents(sess.events)
	if len(events) != 3 {
		t.Fatalf("expected the call, its result and the text, got %v", events)
	}
	for _, event := range events {
		record := storedFields(t, event)
		if record.ParentToolUseID != "call_spawn" {
			t.Errorf("%T names parent %q, want the spawning call", event, record.ParentToolUseID)
		}
		// The child's turn is not one this thread can be forked at.
		if record.ProviderMessageID != "" {
			t.Errorf("%T carries provider message id %q, want none", event, record.ProviderMessageID)
		}
	}
}

// The session's own items stay where they were.
func TestOwnThreadItemsNameNoParent(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/completed", `{"threadId":"main","turnId":"turn-main","completedAtMs":5,"item":{
		"type":"agentMessage","id":"msg-2","text":"the subagent says hi","phase":"final_answer"}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected the session's own text alone, got %v", events)
	}
	record := storedFields(t, events[0])
	if record.ParentToolUseID != "" || record.ProviderMessageID != "turn-main" {
		t.Errorf("record = %+v, want no parent and the session's own turn", record)
	}
}

// A subagent the session never saw spawned — one a previous process started —
// is still not the session's own thread.
func TestUnknownSubagentItemsAreStillSetApart(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/completed", `{"threadId":"stranger","turnId":"turn-x","completedAtMs":2,"item":{
		"type":"agentMessage","id":"msg-1","text":"hello","phase":"final_answer"}}`)

	record := storedFields(t, drainEvents(sess.events)[0])
	if record.ParentToolUseID != "" || record.ProviderMessageID != "" {
		t.Errorf("record = %+v, want neither a parent nor a turn", record)
	}
}

// The subagent's turn ends while the parent is still waiting on it. Taken for
// the session's own, it would end the turn early and point a stop at the
// wrong thread; what it does end is the spawn's row.
func TestSubagentTurnsDoNotDriveTheSessionsTurn(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	if threadID, turnID := sess.currentTurn(); threadID != "main" || turnID != "turn-main" {
		t.Fatalf("currentTurn() = %q/%q after the subagent's turn started, want main/turn-main", threadID, turnID)
	}

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"completed"}}`)
	if events := drainEvents(sess.events); len(events) != 1 {
		t.Errorf("the subagent's turn ending produced %v, want only the spawn's result", events)
	} else if _, ok := events[0].(agent.ToolResultEvent); !ok {
		t.Errorf("the subagent's turn ending produced %#v, want the spawn's result", events[0])
	}
	if _, turnID := sess.currentTurn(); turnID != "turn-main" {
		t.Errorf("turn id = %q after the subagent's turn ended, want turn-main", turnID)
	}

	sess.notify("turn/completed", `{"threadId":"main","turn":{"id":"turn-main","items":[],"status":"completed"}}`)
	events := drainEvents(sess.events)
	if len(events) != 1 || events[0].EventType() != agent.EventTypeDone {
		t.Errorf("expected the session's own turn to end it, got %v", events)
	}
}

// A finished subagent's last words are its report, as a Claude Task's result
// is — and a later turn that says nothing leaves them standing.
func TestSubagentTurnSettlesTheSpawnWithItsLastWords(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":2,"item":{
		"type":"agentMessage","id":"msg-1","text":"Reading it.","phase":"commentary"}}`)
	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":3,"item":{
		"type":"agentMessage","id":"msg-2","text":"It says hi.","phase":"final_answer"}}`)
	drainEvents(sess.events)

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"completed"}}`)
	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected the spawn's result, got %v", events)
	}
	result, ok := events[0].(agent.ToolResultEvent)
	if !ok || result.ToolUseID != "call_spawn" || result.ToolResult != "It says hi." || result.IsError {
		t.Errorf("event = %#v, want call_spawn settled with the child's last words", events[0])
	}

	// Given more work, the same subagent runs another turn under the same spawn.
	sess.notify("turn/started", `{"threadId":"child","turn":{"id":"turn-child-2","items":[],"status":"inProgress"}}`)
	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child-2","items":[],"status":"completed"}}`)
	events = drainEvents(sess.events)
	if len(events) != 2 {
		t.Fatalf("expected the resume and the second turn's result, got %v", events)
	}
	if result := events[1].(agent.ToolResultEvent); result.ToolResult != "It says hi." {
		t.Errorf("second turn reported %q, want the subagent's last words still", result.ToolResult)
	}
}

// The spawn's result says what Codex reported of the child, in the frames of
// codex-cli 0.171.0: who it was, how long its turn ran, and its context at its
// last request — the `last` total, not the thread's running `total`. The
// child's usage never reaches the session's own totals.
func TestSubagentResultCarriesItsReport(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()
	var sessionUsage []session.UsageReport
	sess.usage = newUsageObserver(testLogger(), agent.StartOptions{
		OnUsage: func(r session.UsageReport) { sessionUsage = append(sessionUsage, r) },
	})

	sess.notify("thread/tokenUsage/updated", `{"threadId":"child","turnId":"turn-child","tokenUsage":{
		"total":{"totalTokens":17936,"inputTokens":17888,"cachedInputTokens":17024,"outputTokens":48},
		"last":{"totalTokens":17936,"inputTokens":17888,"cachedInputTokens":17024,"outputTokens":48},
		"modelContextWindow":475000}}`)
	sess.notify("thread/tokenUsage/updated", `{"threadId":"child","turnId":"turn-child","tokenUsage":{
		"total":{"totalTokens":36005,"inputTokens":35930,"cachedInputTokens":34816,"outputTokens":75},
		"last":{"totalTokens":18069,"inputTokens":18042,"cachedInputTokens":17792,"outputTokens":27},
		"modelContextWindow":475000}}`)
	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"completed","durationMs":7684}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected only the spawn's result, got %v", events)
	}
	result := events[0].(agent.ToolResultEvent)
	if result.DurationMs != 7684 {
		t.Errorf("DurationMs = %d, want the child turn's 7684", result.DurationMs)
	}
	report := result.Subagent
	if report == nil || report.AgentID != "child" || report.AgentType != "/root/reader" ||
		report.TotalTokens == nil || *report.TotalTokens != 18069 || report.ToolUses != nil {
		t.Errorf("Subagent = %+v, want child at /root/reader with 18069 tokens and no tool-use count", report)
	}
	if len(sessionUsage) != 0 {
		t.Errorf("session usage = %+v, want the subagent's tokens kept out of it", sessionUsage)
	}
}

// A child that never reported usage, spawned in the shape that names no agent
// path, still says which thread it was — and nothing it was not told.
func TestSubagentResultWithoutUsageOrPath(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	sess.stateMu.Lock()
	sess.threadID = "main"
	sess.stateMu.Unlock()

	sess.notify("item/completed", `{"threadId":"main","turnId":"turn-main","completedAtMs":2,"item":{
		"type":"collabAgentToolCall","id":"exec-spawn","tool":"spawnAgent","status":"completed",
		"senderThreadId":"main","receiverThreadIds":["child"],"prompt":"Read a.go","agentsStates":{}}}`)
	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"interrupted"}}`)

	events := drainEvents(sess.events)
	result := events[len(events)-1].(agent.ToolResultEvent)
	if want := (agent.SubagentReport{AgentID: "child"}); result.Subagent == nil || *result.Subagent != want {
		t.Errorf("Subagent = %+v, want only the thread id", result.Subagent)
	}
	if result.DurationMs != 0 {
		t.Errorf("DurationMs = %d, want none reported", result.DurationMs)
	}
}

// A subagent's own subagent names the call that spawned *it*, so the records
// nest rather than flatten onto the outermost spawn — the inner spawn's row
// included.
func TestNestedSubagentNamesItsOwnSpawn(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"child","turnId":"turn-child","startedAtMs":2,"item":{
		"type":"subAgentActivity","id":"call_inner","kind":"started","agentThreadId":"grandchild","agentPath":"/root/reader/deeper"}}`)
	sess.notify("item/completed", `{"threadId":"grandchild","turnId":"turn-g","completedAtMs":3,"item":{
		"type":"agentMessage","id":"msg-1","text":"deep","phase":"final_answer"}}`)
	sess.notify("turn/completed", `{"threadId":"grandchild","turn":{"id":"turn-g","items":[],"status":"completed"}}`)

	events := drainEvents(sess.events)
	if len(events) != 3 {
		t.Fatalf("expected the inner spawn, its text and its result, got %v", events)
	}
	call, ok := events[0].(agent.ToolCallEvent)
	if !ok {
		t.Fatalf("first event = %T, want the inner spawn's call", events[0])
	}
	if rec := call.ToRecord(); rec.ToolUseID != "call_inner" || rec.ParentToolUseID != "call_spawn" || rec.ProviderMessageID != "" {
		t.Errorf("inner spawn = %+v, want call_inner under call_spawn with no turn", rec)
	}
	text, ok := events[1].(agent.TextEvent)
	if !ok {
		t.Fatalf("second event = %T, want the grandchild's text", events[1])
	}
	if rec := text.ToRecord(); rec.ParentToolUseID != "call_inner" {
		t.Errorf("grandchild's text = %+v, want it under the inner spawn", rec)
	}
	result, ok := events[2].(agent.ToolResultEvent)
	if !ok {
		t.Fatalf("third event = %T, want the inner spawn's result", events[2])
	}
	if rec := result.ToRecord(); rec.ToolUseID != "call_inner" || rec.ToolResult != "deep" || rec.ParentToolUseID != "call_spawn" {
		t.Errorf("result = %+v, want call_inner settled with the grandchild's words, under call_spawn", rec)
	}
}

// Either half of the spawn item is enough to learn it from, and only the
// report of a spawn says which call a thread belongs to.
func TestSubagentSpawnIsLearnedFromEitherHalf(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	sess.stateMu.Lock()
	sess.threadID = "main"
	sess.stateMu.Unlock()

	sess.notify("item/completed", `{"threadId":"main","turnId":"turn-main","completedAtMs":1,"item":{
		"type":"subAgentActivity","id":"call_spawn","kind":"started","agentThreadId":"child","agentPath":"/root/reader"}}`)
	// The completion report reuses the thread and must not re-point it.
	sess.notify("item/completed", `{"threadId":"main","turnId":"turn-main","completedAtMs":2,"item":{
		"type":"subAgentActivity","id":"subagent-completed-turn-child","kind":"completed","agentThreadId":"child","agentPath":"/root/reader"}}`)
	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":3,"item":{
		"type":"agentMessage","id":"msg-1","text":"hi","phase":"final_answer"}}`)

	events := drainEvents(sess.events)
	if len(events) != 2 || storedFields(t, events[0]).ToolUseID != "call_spawn" || storedFields(t, events[1]).ParentToolUseID != "call_spawn" {
		t.Errorf("expected the spawn's call and the child's text under it, got %v", events)
	}
}

// A failed subagent fails its row, without ending the session's turn.
func TestSubagentFailureFailsTheSpawn(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"failed","error":{"message":"rate limited"}}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected the spawn's result, got %v", events)
	}
	result, ok := events[0].(agent.ToolResultEvent)
	if !ok || result.ToolUseID != "call_spawn" || !result.IsError || !strings.Contains(result.ToolResult, "rate limited") {
		t.Errorf("event = %#v, want call_spawn failed quoting the error", events[0])
	}
	if _, turnID := sess.currentTurn(); turnID != "turn-main" {
		t.Errorf("turn id = %q, want the session's turn still running", turnID)
	}
}

// A subagent caught by the user's Stop is left for the turn's interrupted
// ending to settle, which reads as interrupted like any call still running
// then, rather than failed. Nothing follows the ending: output after it would
// open a turn nothing ends.
func TestSubagentInterruptedWithTheTurnIsLeftToItsEnding(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"interrupted","durationMs":40}}`)
	sess.notify("turn/completed", `{"threadId":"main","turn":{"id":"turn-main","items":[],"status":"interrupted"}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected only the turn's ending, got %v", events)
	}
	if _, ok := events[0].(agent.InterruptedEvent); !ok {
		t.Errorf("event = %#v, want the turn's interrupted ending", events[0])
	}
}

// What a Stop did not stop goes on reporting after the interrupted ending:
// Codex answers turn/interrupt at once and leaves a running command, and a
// subagent's own, to finish (measured on codex-cli 0.171.0). Those are the
// ended turn's stragglers, flagged so they do not open a turn no
// turn/completed will ever end; content inside a turn is not flagged.
func TestContentAfterTheTurnEndedIsMarkedAfterTurn(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"main","turnId":"turn-main","startedAtMs":2,"item":{
		"type":"commandExecution","id":"exec-main","command":"sleep 45","cwd":"/tmp","status":"inProgress"}}`)
	for _, ev := range drainEvents(sess.events) {
		if agent.ArrivedAfterTurn(ev) {
			t.Errorf("event inside the turn %#v is marked after turn", ev)
		}
	}

	sess.notify("turn/completed", `{"threadId":"main","turn":{"id":"turn-main","items":[],"status":"interrupted"}}`)
	drainEvents(sess.events)

	sess.notify("item/completed", `{"threadId":"main","turnId":"turn-main","completedAtMs":3,"item":{
		"type":"commandExecution","id":"exec-main","status":"completed","exitCode":0,"aggregatedOutput":"main-done\n"}}`)
	sess.notify("item/completed", `{"threadId":"child","turnId":"turn-child","completedAtMs":4,"item":{
		"type":"agentMessage","id":"msg-child","text":"sub-done"}}`)
	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"completed","durationMs":50}}`)

	events := drainEvents(sess.events)
	if len(events) != 3 {
		t.Fatalf("expected the command's result, the child's text and the spawn's result, got %v", events)
	}
	for _, ev := range events {
		if !agent.ArrivedAfterTurn(ev) {
			t.Errorf("straggler %#v is not marked after turn", ev)
		}
	}
}

// A subagent interrupted while the turn goes on and then ends was stopped by
// the model, which reads as its failure, settled inside the turn.
func TestSubagentInterruptedByTheModelFailsTheSpawn(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"interrupted"}}`)
	sess.notify("turn/completed", `{"threadId":"main","turn":{"id":"turn-main","items":[],"status":"completed"}}`)

	events := drainEvents(sess.events)
	if len(events) != 2 {
		t.Fatalf("expected the spawn's result and then the ending, got %v", events)
	}
	if result, ok := events[0].(agent.ToolResultEvent); !ok || result.ToolUseID != "call_spawn" || !result.IsError ||
		!strings.Contains(result.ToolResult, "interrupted") {
		t.Errorf("first event = %#v, want call_spawn failed, saying it was interrupted", events[0])
	}
	if _, ok := events[1].(agent.DoneEvent); !ok {
		t.Errorf("second event = %#v, want the turn's ending", events[1])
	}
}

// A subagent interrupted to be given more work starts another turn under the
// same spawn: its row is running again, and only that turn settles it.
func TestSubagentInterruptedAndResumedSettlesOnce(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"interrupted"}}`)
	sess.notify("turn/started", `{"threadId":"child","turn":{"id":"turn-child-2","items":[],"status":"inProgress"}}`)
	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child-2","items":[],"status":"completed"}}`)
	sess.notify("turn/completed", `{"threadId":"main","turn":{"id":"turn-main","items":[],"status":"interrupted"}}`)

	events := drainEvents(sess.events)
	if len(events) != 2 {
		t.Fatalf("expected the spawn's one result and then the ending, got %v", events)
	}
	if result, ok := events[0].(agent.ToolResultEvent); !ok || result.ToolUseID != "call_spawn" || result.IsError {
		t.Errorf("first event = %#v, want call_spawn completed", events[0])
	}
	if _, ok := events[1].(agent.InterruptedEvent); !ok {
		t.Errorf("second event = %#v, want the turn's ending", events[1])
	}
}

// A child given more work after its spawn settled runs again under that spawn:
// its new turn announces the call again, as resumed, and its ending settles it
// again. Only a turn after a settle does: the first turn's start announces
// nothing, the call having been announced by the spawn itself.
func TestSubagentGivenMoreWorkResumesTheSpawn(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"completed"}}`)
	sess.notify("turn/started", `{"threadId":"child","turn":{"id":"turn-child-2","items":[],"status":"inProgress"}}`)
	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child-2","items":[],"status":"completed"}}`)

	events := drainEvents(sess.events)
	if len(events) != 3 {
		t.Fatalf("expected a result, the resume and a second result, got %v", events)
	}
	if result, ok := events[0].(agent.ToolResultEvent); !ok || result.ToolUseID != "call_spawn" {
		t.Errorf("first event = %#v, want call_spawn's result", events[0])
	}
	call, ok := events[1].(agent.ToolCallEvent)
	if !ok || call.ToolUseID != "call_spawn" || call.Subtype != agent.ToolCallResumed || call.ToolName != subagentToolName {
		t.Fatalf("second event = %#v, want call_spawn announced again as resumed", events[1])
	}
	if string(call.ToolInput) != `{"agent_path":"/root/reader"}` {
		t.Errorf("resumed input = %s, want the spawn's own", call.ToolInput)
	}
	if result, ok := events[2].(agent.ToolResultEvent); !ok || result.ToolUseID != "call_spawn" {
		t.Errorf("third event = %#v, want call_spawn's second result", events[2])
	}
}

// A row the user's Stop settled is settled too: the child given more work in a
// later turn resumes it, though no result was ever sent for it.
func TestSubagentInterruptedWithTheTurnResumesLater(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"interrupted"}}`)
	sess.notify("turn/completed", `{"threadId":"main","turn":{"id":"turn-main","items":[],"status":"interrupted"}}`)
	sess.notify("turn/started", `{"threadId":"main","turn":{"id":"turn-main-2","items":[],"status":"inProgress"}}`)
	sess.notify("turn/started", `{"threadId":"child","turn":{"id":"turn-child-2","items":[],"status":"inProgress"}}`)

	events := drainEvents(sess.events)
	if len(events) != 2 {
		t.Fatalf("expected the ending and then the resume, got %v", events)
	}
	if call, ok := events[1].(agent.ToolCallEvent); !ok || call.ToolUseID != "call_spawn" || call.Subtype != agent.ToolCallResumed {
		t.Errorf("second event = %#v, want call_spawn announced again as resumed", events[1])
	}
}

// A failure Codex gives no words for is still said to be one.
func TestSubagentFailureWithoutAMessage(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("turn/completed", `{"threadId":"child","turn":{"id":"turn-child","items":[],"status":"failed","error":null}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected the spawn's result, got %v", events)
	}
	if result, ok := events[0].(agent.ToolResultEvent); !ok || !result.IsError || result.ToolResult != "The subagent failed: no message" {
		t.Errorf("event = %#v, want call_spawn failed with no message", events[0])
	}
}

// A subagent whose spawn was never seen has no row, so its failure is said as
// a warning; anything else it ends with explains itself.
func TestUnknownSubagentFailureIsAWarning(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("turn/completed", `{"threadId":"stranger","turn":{"id":"turn-x","items":[],"status":"interrupted"}}`)
	if events := drainEvents(sess.events); len(events) != 0 {
		t.Errorf("an interrupted stranger produced %v, want nothing", events)
	}

	sess.notify("turn/completed", `{"threadId":"stranger","turn":{"id":"turn-x","items":[],"status":"failed","error":{"message":"rate limited"}}}`)
	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected one warning, got %v", events)
	}
	warning, ok := events[0].(agent.WarningEvent)
	if !ok || warning.Code != "subagent_failed" || !strings.Contains(warning.Message, "rate limited") {
		t.Errorf("event = %#v, want a subagent_failed warning quoting the error", events[0])
	}
}

// A subagent's prompt is not a message anyone sent this session.
func TestSubagentUserMessageIsNoReadPoint(t *testing.T) {
	sess := newSubagentTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"child","turnId":"turn-child","startedAtMs":2,"item":{
		"type":"userMessage","id":"m1","clientId":null,"content":[{"type":"text","text":"read a.txt"}]}}`)
	sess.notify("item/started", `{"threadId":"child","turnId":"turn-child","startedAtMs":3,"item":{
		"type":"userMessage","id":"m2","clientId":null,"content":[{"type":"text","text":"and b.txt"}]}}`)

	if events := drainEvents(sess.events); len(events) != 0 {
		t.Errorf("expected no events, got %v", events)
	}
}

// Notifications that duplicate content rendered elsewhere, or that describe
// bookkeeping, must not reach the transcript: Codex sends dozens per turn.
func TestBookkeepingNotificationsAreDropped(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	drops := []struct{ method, params string }{
		{"thread/started", `{"thread":{"id":"t"}}`},
		{"thread/status/changed", `{"threadId":"t","status":{"type":"idle"}}`},
		{"item/agentMessage/delta", `{"threadId":"t","turnId":"u","itemId":"m","delta":"par"}`},
		{"item/reasoning/summaryPartAdded", `{"threadId":"t","turnId":"u","itemId":"r","summaryIndex":1}`},
		{"turn/diff/updated", `{"threadId":"t","turnId":"u","diff":""}`},
		{"account/rateLimits/updated", `{"rateLimits":{"limitId":"codex"}}`},
		{"serverRequest/resolved", `{"threadId":"t","requestId":0}`},
		{"deprecationNotice", `{"message":"upgrade"}`},
		// The message that opened the turn, echoed back as an item, and the
		// second half of that echo — see TestUserMessageEcho_* for the echo that
		// is not dropped.
		{"item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":{"type":"userMessage","id":"m","content":[{"type":"text","text":"hi"}]}}`},
		{"item/completed", `{"threadId":"t","turnId":"u","completedAtMs":1,"item":{"type":"userMessage","id":"m","content":[{"type":"text","text":"hi"}]}}`},
		// Real information with no surface in Pockode yet.
		{"item/completed", `{"threadId":"t","turnId":"u","completedAtMs":1,"item":{"type":"plan","id":"p","text":"1. go"}}`},
	}
	for _, d := range drops {
		sess.notify(d.method, d.params)
	}

	if events := drainEvents(sess.events); len(events) != 0 {
		t.Errorf("expected no events, got %v", events)
	}
}

// --- Turn lifecycle ---

func TestTurnCompleted_EndsTheTurn(t *testing.T) {
	tests := []struct {
		name     string
		turn     string
		want     agent.EventType
		wantText string
	}{
		{
			name: "completed",
			turn: `{"id":"u","items":[],"status":"completed"}`,
			want: agent.EventTypeDone,
		},
		{
			name: "interrupted",
			turn: `{"id":"u","items":[],"status":"interrupted"}`,
			want: agent.EventTypeInterrupted,
		},
		{
			name:     "failed",
			turn:     `{"id":"u","items":[],"status":"failed","error":{"message":"unauthorized"}}`,
			want:     agent.EventTypeError,
			wantText: "unauthorized",
		},
		{
			// A failure with nothing to say still has to be reported as one.
			name:     "failed without a message",
			turn:     `{"id":"u","items":[],"status":"failed","error":null}`,
			want:     agent.EventTypeError,
			wantText: "codex reported an error without a message",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()
			sess.adoptTurn("u")

			sess.notify("turn/completed", `{"threadId":"t","turn":`+tt.turn+`}`)

			events := drainEvents(sess.events)
			if len(events) != 1 {
				t.Fatalf("expected exactly one event to end the turn, got %v", events)
			}
			if got := events[0].EventType(); got != tt.want {
				t.Fatalf("event = %s, want %s", got, tt.want)
			}
			if tt.wantText != "" {
				if got := events[0].(agent.ErrorEvent).Error; got != tt.wantText {
					t.Errorf("Error = %q, want %q", got, tt.wantText)
				}
			}
			if _, turnID := sess.currentTurn(); turnID != "" {
				t.Errorf("turn id = %q, want it cleared", turnID)
			}
		})
	}
}

// A turn ending in a frame we cannot read is still a turn that ended; leaving it
// pending would hang the session on an event that is never coming.
func TestTurnCompleted_UnreadableFrameStillEndsTheTurn(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	sess.adoptTurn("u")

	sess.notify("turn/completed", `not json`)

	events := drainEvents(sess.events)
	if len(events) != 1 || events[0].EventType() != agent.EventTypeDone {
		t.Fatalf("expected the turn to end, got %v", events)
	}
}

func TestTurnStarted_RecordsTheTurn(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	sess.stateMu.Lock()
	sess.threadID = "t"
	sess.stateMu.Unlock()

	sess.notify("turn/started", `{"threadId":"t","turn":{"id":"turn-7","items":[],"status":"inProgress"}}`)

	threadID, turnID := sess.currentTurn()
	if threadID != "t" || turnID != "turn-7" {
		t.Errorf("currentTurn() = %q/%q, want t/turn-7", threadID, turnID)
	}
}

// An item the turn never completed — because the turn was interrupted while it
// ran — would otherwise sit in the map for the life of the process.
func TestTurnCompleted_ForgetsUnfinishedItems(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":{
		"type":"commandExecution","id":"exec-1","command":"sleep 100","cwd":"/tmp","status":"inProgress"}}`)
	if _, ok := sess.toolInput("exec-1"); !ok {
		t.Fatal("expected the started item to be remembered")
	}

	sess.notify("turn/completed", `{"threadId":"t","turn":{"id":"u","items":[],"status":"interrupted"}}`)

	if _, ok := sess.toolInput("exec-1"); ok {
		t.Error("expected the unfinished item to be forgotten")
	}
}

// --- Errors and warnings ---

// A fatal failure is reported by turn/completed, which also covers the failures
// that produce no error notification at all; emitting here as well would show
// the user the same failure twice.
func TestErrorNotification_FatalIsLeftToTheTurn(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("error", `{"threadId":"t","turnId":"u","willRetry":false,"error":{"message":"unauthorized"}}`)

	if events := drainEvents(sess.events); len(events) != 0 {
		t.Errorf("expected no events, got %v", events)
	}
}

// A retry is the one case turn/completed will not report, because the turn goes
// on — and it is what explains a turn that has stalled.
func TestErrorNotification_RetryBecomesAWarning(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("error", `{"threadId":"t","turnId":"u","willRetry":true,"error":{"message":"stream disconnected, retrying"}}`)

	warning := drainEvents(sess.events)[0].(agent.WarningEvent)
	if warning.Message != "stream disconnected, retrying" || warning.Code != "stream_error" {
		t.Errorf("unexpected warning: %+v", warning)
	}
}

func TestWarningNotifications(t *testing.T) {
	tests := []struct {
		method   string
		params   string
		wantCode string
		wantText string
	}{
		{"warning", `{"message":"a warning"}`, "warning", "a warning"},
		{"guardianWarning", `{"threadId":"t","message":"guardrail tripped"}`, "guardian_warning", "guardrail tripped"},
		// configWarning words the same thing differently.
		{"configWarning", `{"summary":"bubblewrap is missing","details":null}`, "config_warning", "bubblewrap is missing"},
	}

	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()

			sess.notify(tt.method, tt.params)

			warning := drainEvents(sess.events)[0].(agent.WarningEvent)
			if warning.Code != tt.wantCode || warning.Message != tt.wantText {
				t.Errorf("got %+v, want %q / %q", warning, tt.wantCode, tt.wantText)
			}
		})
	}
}

// A server that fails to start silently removes its tools from the session —
// for the pockode server that means no work_* tools at all.
func TestMCPServerStartupFailureWarns(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("mcpServer/startupStatus/updated", `{"threadId":"t","name":"pockode","status":"starting"}`)
	sess.notify("mcpServer/startupStatus/updated", `{"threadId":"t","name":"pockode","status":"ready"}`)
	if events := drainEvents(sess.events); len(events) != 0 {
		t.Fatalf("expected progress to be silent, got %v", events)
	}

	sess.notify("mcpServer/startupStatus/updated",
		`{"threadId":"t","name":"pockode","status":"failed","error":"handshaking with MCP server failed"}`)

	warning := drainEvents(sess.events)[0].(agent.WarningEvent)
	if warning.Code != "mcp_startup_failed" {
		t.Errorf("Code = %q", warning.Code)
	}
	if !strings.Contains(warning.Message, "pockode") {
		t.Errorf("Message = %q, want it to name the server", warning.Message)
	}
}

// --- Approvals ---

// A file change approval names only the item, so its patch has to come from the
// item/started that preceded it — the same rendering already on screen.
func TestApproval_FileChangeUsesTheStartedItem(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer

	sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":{
		"type":"fileChange","id":"patch-1","status":"inProgress","changes":[
		{"path":"/tmp/work/a.txt","kind":{"type":"add"},"diff":"hello\n"}]}}`)
	if _, ok := drainEvents(sess.events)[0].(agent.ToolCallEvent); !ok {
		t.Fatal("expected the patch to be rendered as a tool call")
	}

	id := int64(9)
	go sess.handleApproval(rpcMessage{
		ID:     &id,
		Method: "item/fileChange/requestApproval",
		Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"patch-1","startedAtMs":1}`),
	})

	request := waitForEvent(t, sess).(agent.PermissionRequestEvent)
	if request.RequestID != "patch-1" || request.ToolUseID != "patch-1" {
		t.Errorf("unexpected request ids: %+v", request)
	}
	if request.ToolName != "Edit" {
		t.Errorf("ToolName = %q, want Edit", request.ToolName)
	}
	if !strings.Contains(string(request.ToolInput), "/tmp/work/a.txt") {
		t.Errorf("ToolInput = %s, want the patch from the started item", request.ToolInput)
	}

	if err := sess.SendPermissionResponse(agent.PermissionRequestData{RequestID: "patch-1"}, agent.PermissionAllow); err != nil {
		t.Fatalf("SendPermissionResponse error: %v", err)
	}
	assertDecision(t, writer, decisionAccept)
}

// A command approval carries the command itself, so it does not depend on
// having seen the item start.
func TestApproval_CommandWithoutAStartedItem(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer

	id := int64(3)
	go sess.handleApproval(rpcMessage{
		ID:     &id,
		Method: "item/commandExecution/requestApproval",
		Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"exec-1","startedAtMs":1,
			"command":"/bin/bash -lc 'rm -rf x'","cwd":"/tmp/work","kind":"command"}`),
	})

	request := waitForEvent(t, sess).(agent.PermissionRequestEvent)
	if request.ToolName != "Bash" {
		t.Errorf("ToolName = %q, want Bash", request.ToolName)
	}
	if !strings.Contains(string(request.ToolInput), "rm -rf x") {
		t.Errorf("ToolInput = %s, want the command from the request", request.ToolInput)
	}

	if err := sess.SendPermissionResponse(agent.PermissionRequestData{RequestID: "exec-1"}, agent.PermissionDeny); err != nil {
		t.Fatalf("SendPermissionResponse error: %v", err)
	}
	assertDecision(t, writer, decisionDecline)
}

// One item can carry several approval callbacks (subcommand and stdin
// approvals), and approvalId is what keeps two of them from answering each
// other.
func TestApproval_ApprovalIDDistinguishesCallbacks(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	id := int64(4)
	go sess.handleApproval(rpcMessage{
		ID:     &id,
		Method: "item/commandExecution/requestApproval",
		Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"exec-1","approvalId":"cb-2",
			"startedAtMs":1,"command":"ls","cwd":"/tmp"}`),
	})

	request := waitForEvent(t, sess).(agent.PermissionRequestEvent)
	if request.RequestID != "cb-2" {
		t.Errorf("RequestID = %q, want the callback id", request.RequestID)
	}
	if request.ToolUseID != "exec-1" {
		t.Errorf("ToolUseID = %q, want the item id", request.ToolUseID)
	}
}

func TestSendPermissionResponse_Decisions(t *testing.T) {
	tests := []struct {
		choice agent.PermissionChoice
		want   string
	}{
		{agent.PermissionAllow, decisionAccept},
		{agent.PermissionAlwaysAllow, decisionAcceptForSession},
		{agent.PermissionDeny, decisionDecline},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()

			ch := make(chan string, 1)
			sess.pendingApprovals.Store("req-1", ch)

			if err := sess.SendPermissionResponse(agent.PermissionRequestData{RequestID: "req-1"}, tt.choice); err != nil {
				t.Fatalf("SendPermissionResponse error: %v", err)
			}
			select {
			case got := <-ch:
				if got != tt.want {
					t.Errorf("decision = %q, want %q", got, tt.want)
				}
			default:
				t.Fatal("no decision reached the waiting approval")
			}
		})
	}
}

// A deny with a message must leave the turn running — decline, never cancel —
// even though the message itself has no way into Codex's answer.
func TestDenyPermissionWithMessage_Declines(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	ch := make(chan string, 1)
	sess.pendingApprovals.Store("req-1", ch)

	if err := sess.DenyPermissionWithMessage(agent.PermissionRequestData{RequestID: "req-1"}, "rewrite it"); err != nil {
		t.Fatalf("DenyPermissionWithMessage error: %v", err)
	}
	select {
	case got := <-ch:
		if got != decisionDecline {
			t.Errorf("decision = %q, want %q", got, decisionDecline)
		}
	default:
		t.Fatal("no decision reached the waiting approval")
	}
}

// A decision Pockode does not recognise must fail closed.
func TestApprovalResult_FailsClosed(t *testing.T) {
	if got := approvalResult("something else")["decision"]; got != decisionDecline {
		t.Errorf("decision = %v, want %q", got, decisionDecline)
	}
	if got := approvalResult(decisionAcceptForSession)["decision"]; got != decisionAcceptForSession {
		t.Errorf("decision = %v, want it passed through", got)
	}
}

// assertDecision reads the reply the approval goroutine wrote.
func assertDecision(t *testing.T, writer *recordingWriteCloser, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		writer.mu.Lock()
		writes := append([][]byte(nil), writer.writes...)
		writer.mu.Unlock()
		for _, w := range writes {
			var resp struct {
				Result struct {
					Decision string `json:"decision"`
				} `json:"result"`
			}
			if json.Unmarshal(w, &resp) == nil && resp.Result.Decision != "" {
				if resp.Result.Decision != want {
					t.Fatalf("decision = %q, want %q", resp.Result.Decision, want)
				}
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for a %q decision to be written", want)
}

// --- Interrupt ---

// A turn blocked on an approval is not looking at its interrupt request, so
// answering is what unblocks it — and the prompt has to be withdrawn from the
// UI before the turn's own interrupted event lands.
func TestSendInterrupt_CancelsPendingApprovalsFirst(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer
	sess.stateMu.Lock()
	sess.threadID, sess.turnID = "t", "u"
	sess.stateMu.Unlock()

	ch := make(chan string, 1)
	sess.pendingApprovals.Store("req-1", ch)

	if err := sess.SendInterrupt(); err != nil {
		t.Fatalf("SendInterrupt error: %v", err)
	}

	select {
	case got := <-ch:
		// cancel, not decline: both refuse, but only cancel ends the turn.
		if got != decisionCancel {
			t.Errorf("decision = %q, want %q", got, decisionCancel)
		}
	default:
		t.Fatal("the pending approval was not answered")
	}

	cancelled, ok := drainEvents(sess.events)[0].(agent.RequestCancelledEvent)
	if !ok || cancelled.RequestID != "req-1" {
		t.Errorf("expected the prompt to be withdrawn, got %v", cancelled)
	}

	req := writer.waitForRequest(t, "turn/interrupt")
	var params map[string]string
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatalf("interrupt params: %v", err)
	}
	if params["threadId"] != "t" || params["turnId"] != "u" {
		t.Errorf("interrupt params = %v, want the running turn", params)
	}
}

// Interrupting with no turn named must not send an interrupt Codex would refuse
// with "no active turn to interrupt". The stop is remembered rather than sent —
// see TestSendInterrupt_BeforeTheTurnStartsStopsItWhenItDoes for where it goes.
func TestSendInterrupt_NoTurnSendsNothing(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer

	if err := sess.SendInterrupt(); err != nil {
		t.Fatalf("SendInterrupt error: %v", err)
	}

	if reqs := writer.requests(); len(reqs) != 0 {
		t.Errorf("expected nothing to be sent, got %v", reqs)
	}
}

func TestCancelPendingApprovals_NoPendingIsNoop(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.cancelPendingApprovals()

	if events := drainEvents(sess.events); len(events) != 0 {
		t.Errorf("expected 0 events, got %v", events)
	}
}

func TestCancelPendingApprovals_WithdrawsEveryPrompt(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.pendingApprovals.Store("req-a", make(chan string, 1))
	sess.pendingApprovals.Store("req-b", make(chan string, 1))

	sess.cancelPendingApprovals()

	ids := map[string]bool{}
	for _, ev := range drainEvents(sess.events) {
		cancelled, ok := ev.(agent.RequestCancelledEvent)
		if !ok {
			t.Fatalf("expected RequestCancelledEvent, got %T", ev)
		}
		ids[cancelled.RequestID] = true
	}
	if !ids["req-a"] || !ids["req-b"] {
		t.Errorf("expected both prompts to be withdrawn, got %v", ids)
	}
}

// --- Messages ---

func TestSendMessage_StartsATurnOnTheThread(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer
	sess.stateMu.Lock()
	sess.threadID = "thread-1"
	sess.stateMu.Unlock()

	if err := sess.SendMessage(agent.Prompt{Text: "hello"}); err != nil {
		t.Fatalf("SendMessage error: %v", err)
	}

	req := writer.waitForRequest(t, "turn/start")
	var params struct {
		ThreadID string `json:"threadId"`
		Input    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatalf("turn/start params: %v", err)
	}
	if params.ThreadID != "thread-1" {
		t.Errorf("threadId = %q", params.ThreadID)
	}
	if len(params.Input) != 1 || params.Input[0].Type != "text" || params.Input[0].Text != "hello" {
		t.Errorf("input = %+v, want one text item", params.Input)
	}
}

// A message Pockode can name is one whose read point it can recognise later:
// Codex echoes this id back on the userMessage item it emits when the model
// takes the message in (verified on codex-cli 0.153.0).
func TestSendMessage_CarriesPockodesMessageID(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer
	sess.stateMu.Lock()
	sess.threadID = "thread-1"
	sess.stateMu.Unlock()

	if err := sess.SendMessage(agent.Prompt{Text: "hello", ID: "msg-7"}); err != nil {
		t.Fatalf("SendMessage error: %v", err)
	}

	req := writer.waitForRequest(t, "turn/start")
	var params struct {
		ClientUserMessageID string `json:"clientUserMessageId"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatalf("turn/start params: %v", err)
	}
	if params.ClientUserMessageID != "msg-7" {
		t.Errorf("clientUserMessageId = %q, want the message id", params.ClientUserMessageID)
	}
}

// Images go as localImage items codex reads itself; anything else — an image
// past the image ceiling included — is named in the text for the model to open.
func TestSendMessage_Attachments(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer
	sess.stateMu.Lock()
	sess.threadID = "thread-1"
	sess.stateMu.Unlock()

	err := sess.SendMessage(agent.Prompt{Text: "look", Attachments: []agent.Attachment{
		{File: agent.FileBlock{Name: "shot.png", MIME: "image/png"}, Path: "/data/shot"},
		{File: agent.FileBlock{Name: "log.txt", MIME: "text/plain; charset=utf-8"}, Path: "/data/log"},
		{File: agent.FileBlock{Name: "huge.png", MIME: "image/png", Size: contents.MaxImageSize + 1}, Path: "/data/huge"},
	}})
	if err != nil {
		t.Fatalf("SendMessage error: %v", err)
	}

	req := writer.waitForRequest(t, "turn/start")
	var params struct {
		Input []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Path string `json:"path"`
		} `json:"input"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatalf("turn/start params: %v", err)
	}
	if len(params.Input) != 2 {
		t.Fatalf("input = %+v, want an image and a text", params.Input)
	}
	if params.Input[0].Type != "localImage" || params.Input[0].Path != "/data/shot" {
		t.Errorf("first item = %+v, want the image by path", params.Input[0])
	}
	if params.Input[1].Type != "text" || !strings.HasPrefix(params.Input[1].Text, "look\n\n") ||
		!strings.Contains(params.Input[1].Text, "/data/log") || !strings.Contains(params.Input[1].Text, "/data/huge") ||
		strings.Contains(params.Input[1].Text, "/data/shot") {
		t.Errorf("text item = %q, want the message and the paths of the text file and the oversized image", params.Input[1].Text)
	}
}

// A message with no id of its own must not invent one: an echo carrying an id
// nothing in the transcript has would name a message that does not exist.
func TestSendMessage_WithoutAnIDSendsNoClientID(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer
	sess.stateMu.Lock()
	sess.threadID = "thread-1"
	sess.stateMu.Unlock()

	if err := sess.SendMessage(agent.Prompt{Text: "hello"}); err != nil {
		t.Fatalf("SendMessage error: %v", err)
	}

	req := writer.waitForRequest(t, "turn/start")
	var params map[string]json.RawMessage
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatalf("turn/start params: %v", err)
	}
	if _, ok := params["clientUserMessageId"]; ok {
		t.Errorf("turn/start carries a client id: %s", req.Params)
	}
}

// --- The read point ---

// The echo of a message steered into a running turn is the moment Codex took it
// in, and it is the whole reason this session reports its own read point.
func TestUserMessageEcho_MidTurnIsTheReadPoint(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	// The message that opened the turn, which marks no boundary.
	sess.notify("item/started", `{"threadId":"t","turnId":"u","item":{"type":"userMessage","id":"m1","clientId":"msg-1","content":[]}}`)
	sess.notify("item/started", `{"threadId":"t","turnId":"u","item":{"type":"userMessage","id":"m2","clientId":"msg-2","content":[]}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected only the second echo to be reported, got %v", events)
	}
	ingested, ok := events[0].(agent.MessageIngestedEvent)
	if !ok {
		t.Fatalf("expected a message_ingested event, got %T", events[0])
	}
	if ingested.MessageID != "msg-2" {
		t.Errorf("MessageID = %q, want the second message", ingested.MessageID)
	}
}

// Every turn opens with a message of its own, so the first echo of each is the
// opener — not only the first of the session.
func TestUserMessageEcho_EachTurnHasItsOwnOpener(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"t","turnId":"u1","item":{"type":"userMessage","id":"m1","clientId":"msg-1","content":[]}}`)
	sess.notify("item/started", `{"threadId":"t","turnId":"u2","item":{"type":"userMessage","id":"m2","clientId":"msg-2","content":[]}}`)

	if events := drainEvents(sess.events); len(events) != 0 {
		t.Errorf("expected both openers to be passed over, got %v", events)
	}
}

// An echo Pockode cannot name still marks where the boundary is — the cut is
// made where the record sits, not by looking its message up — so a nameless one
// is reported rather than dropped. Older CLIs, and anything that reached the
// thread from outside Pockode, arrive this way.
func TestUserMessageEcho_WithoutAClientIDIsStillReported(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"t","turnId":"u","item":{"type":"userMessage","id":"m1","content":[]}}`)
	sess.notify("item/started", `{"threadId":"t","turnId":"u","item":{"type":"userMessage","id":"m2","clientId":null,"content":[]}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected the second echo to be reported, got %v", events)
	}
	if got := storedFields(t, events[0]).MessageID; got != "" {
		t.Errorf("MessageID = %q, want none", got)
	}
}

// Nothing else ends a turn that never started, so the refusal has to.
func TestSendMessage_RefusedTurnEndsAsAnError(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer
	sess.stateMu.Lock()
	sess.threadID = "thread-1"
	sess.stateMu.Unlock()

	if err := sess.SendMessage(agent.Prompt{Text: "hello"}); err != nil {
		t.Fatalf("SendMessage error: %v", err)
	}
	req := writer.waitForRequest(t, "turn/start")
	sess.handleResponse(rpcMessage{ID: req.ID, Error: &rpcError{Code: -32600, Message: "thread is busy"}})

	ev := waitForEvent(t, sess)
	errEvent, ok := ev.(agent.ErrorEvent)
	if !ok {
		t.Fatalf("expected an error event, got %T", ev)
	}
	if !strings.Contains(errEvent.Error, "thread is busy") {
		t.Errorf("Error = %q, want it to carry Codex's reason", errEvent.Error)
	}
}

// A refusal is about the message refused. The turn under way is an earlier
// message's, and goes on — from the moment Codex accepted it, which is before
// it says the turn has started.
func TestSendMessage_ARefusalLeavesTheTurnUnderWayAlone(t *testing.T) {
	const started, completed = `{"threadId":"thread-1","turn":{"id":"turn-1"}}`, `{"threadId":"thread-1","turn":{"id":"turn-1","status":"completed"}}`
	for _, tc := range []struct {
		name string
		// said is what Codex says between accepting the first message and
		// refusing the second.
		said     func(sess *appSession)
		wantWarn bool
	}{
		{"accepted, not started", func(*appSession) {}, true},
		{"running", func(s *appSession) { s.notify("turn/started", started) }, true},
		{"over", func(s *appSession) { s.notify("turn/started", started); s.notify("turn/completed", completed) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()
			writer := &recordingWriteCloser{}
			sess.stdin = writer
			sess.threadID = "thread-1"
			send := func(text string) *int64 {
				t.Helper()
				if err := sess.SendMessage(agent.Prompt{Text: text}); err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
				requests := writer.requests()
				return requests[len(requests)-1].ID
			}

			sess.handleResponse(rpcMessage{ID: send("work"), Result: json.RawMessage(`{"turn":{"id":"turn-1"}}`)})
			tc.said(sess)
			drainEvents(sess.events)
			sess.handleResponse(rpcMessage{ID: send("more"), Error: &rpcError{Code: -32600, Message: "cannot steer a review"}})

			events := drainEvents(sess.events)
			if len(events) != 1 {
				t.Fatalf("got %#v, want one event", events)
			}
			var reason string
			switch e := events[0].(type) {
			case agent.WarningEvent:
				reason = e.Message
			case agent.ErrorEvent:
				reason = e.Error
			}
			if _, warned := events[0].(agent.WarningEvent); warned != tc.wantWarn || !strings.Contains(reason, "cannot steer a review") {
				t.Errorf("got %#v; want a warning: %v, with Codex's reason", events[0], tc.wantWarn)
			}
		})
	}
}

// A message steered into the running turn is accepted with that turn's id, and
// Codex may say so only once the turn is over: neither leaves a turn expected.
func TestSendMessage_AnAcceptedSteerExpectsNoTurn(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	accept := func() { sess.acceptTurn(json.RawMessage(`{"turn":{"id":"turn-1"}}`)) }
	sess.threadID = "thread-1"
	sess.notify("turn/started", `{"threadId":"thread-1","turn":{"id":"turn-1"}}`)
	accept()
	sess.notify("turn/completed", `{"threadId":"thread-1","turn":{"id":"turn-1","status":"completed"}}`)
	accept()
	if sess.hasTurn() {
		t.Error("a turn is still expected after the only one ended")
	}
}

func TestSendMessage_WithoutAThreadFails(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	if err := sess.SendMessage(agent.Prompt{Text: "hello"}); err == nil {
		t.Error("expected an error when the session has no thread")
	}
}

// --- Startup ---

// process.Manager calls Agent.Start under its worktree-wide process lock, so a
// CLI that never answers must fail on a deadline of its own — one that does not
// take the running process down with it.
func TestInitialize_DeadlineFailsWithoutCancellingProcess(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	ctx, cancel := context.WithTimeout(sess.procCtx, 50*time.Millisecond)
	defer cancel()

	err := sess.initialize(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a deadline error, got %v", err)
	}
	if sess.procCtx.Err() != nil {
		t.Fatalf("handshake deadline cancelled procCtx: %v", sess.procCtx.Err())
	}
}

// The handshake has to declare experimentalApi at the one moment it is
// negotiated; without it the CLI refuses the fields that carry a fork point.
func TestInitialize_DeclaresTheExperimentalAPI(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer

	ctx, cancel := context.WithCancel(sess.procCtx)
	defer cancel()
	go func() {
		req := writer.waitForRequest(t, "initialize")
		sess.handleResponse(rpcMessage{ID: req.ID, Result: json.RawMessage(`{}`)})
	}()
	if err := sess.initialize(ctx); err != nil {
		t.Fatalf("initialize error: %v", err)
	}

	req := writer.waitForRequest(t, "initialize")
	var params struct {
		ClientInfo struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
		Capabilities struct {
			ExperimentalAPI bool `json:"experimentalApi"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatalf("initialize params: %v", err)
	}
	if !params.Capabilities.ExperimentalAPI {
		t.Error("expected experimentalApi to be declared")
	}
	if params.ClientInfo.Name != "pockode" {
		t.Errorf("clientInfo.name = %q", params.ClientInfo.Name)
	}
}

// --- Server requests Pockode does not act on ---

// Every request the CLI makes has to be answered: an unanswered one leaves the
// turn waiting for a reply that is never coming. These are the ones Pockode has
// no surface for, so what matters is that each gets a definite answer.
// requestUserInput is answered too, but with content of its own — see the test
// below it.
func TestServerRequests_AreAlwaysAnswered(t *testing.T) {
	tests := []struct {
		name   string
		method string
		params string
		// want is a fragment of the reply that identifies the right answer.
		want string
	}{
		{
			// An MCP server asking the user to fill in a form. Declining lets the
			// server's call fail instead of hanging the turn forever.
			name:   "mcp elicitation",
			method: "mcpServer/elicitation/request",
			params: `{"serverName":"other","message":"Pick one"}`,
			want:   `"action":"decline"`,
		},
		{
			// Only reachable under the granular approval policy, which Pockode
			// does not set. The reply's shape is the permissions handed over, so
			// granting nothing is the refusal.
			name:   "permissions grant",
			method: "item/permissions/requestApproval",
			params: `{"threadId":"t","turnId":"u","itemId":"i","cwd":"/tmp","startedAtMs":1,"permissions":{}}`,
			want:   `"permissions":{}`,
		},
		{
			// Anything else is refused rather than ignored.
			name:   "unknown method",
			method: "some/futureRequest",
			params: `{}`,
			want:   `"code":-32601`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := newTestSession()
			defer sess.cancel()
			writer := &recordingWriteCloser{}
			sess.stdin = writer

			id := int64(7)
			sess.handleServerRequest(rpcMessage{ID: &id, Method: tt.method, Params: json.RawMessage(tt.params)})

			writer.mu.Lock()
			defer writer.mu.Unlock()
			if len(writer.writes) != 1 {
				t.Fatalf("expected exactly one reply, got %d", len(writer.writes))
			}
			reply := string(writer.writes[0])
			if !strings.Contains(reply, tt.want) {
				t.Errorf("reply = %s, want it to contain %s", reply, tt.want)
			}
		})
	}
}

// Codex's counterpart of AskUserQuestion. It is answered rather than left
// waiting, the answer to every question is the one refusal text both CLIs use,
// and the user gets a record of a question they were never shown — without which
// this refusal is invisible to them, since nothing else in the session says it
// happened.
func TestRequestUserInput_IsAnsweredWithTheRefusalAndWarnsTheUser(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer

	id := int64(11)
	sess.handleServerRequest(rpcMessage{ID: &id, Method: "item/tool/requestUserInput", Params: json.RawMessage(
		`{"threadId":"t","turnId":"u","itemId":"i","isBlocking":true,"questions":[` +
			`{"id":"q1","header":"Library","question":"Which one?"},` +
			`{"id":"q2","header":"Database","question":"Which one?"}]}`)})

	writer.mu.Lock()
	reply := string(writer.writes[len(writer.writes)-1])
	writer.mu.Unlock()

	var parsed struct {
		Result struct {
			Answers map[string]struct {
				Answers []string `json:"answers"`
			} `json:"answers"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(reply), &parsed); err != nil {
		t.Fatalf("parse the reply %s: %v", reply, err)
	}
	if len(parsed.Result.Answers) != 2 {
		t.Fatalf("answers = %+v, want one per question", parsed.Result.Answers)
	}
	for _, qid := range []string{"q1", "q2"} {
		got := parsed.Result.Answers[qid].Answers
		if len(got) != 1 || got[0] != agent.CLIQuestionRefusal {
			t.Errorf("answer for %s = %v, want the shared refusal text", qid, got)
		}
	}

	warned := false
	for _, ev := range drainEvents(sess.events) {
		if w, ok := ev.(agent.WarningEvent); ok && w.Code == agent.CLIQuestionRefusedCode {
			warned = true
		}
	}
	if !warned {
		t.Error("the user was not told the agent had asked them something they never saw")
	}
}

// Two live approvals under one id would let the user's single answer settle one
// of them while the other waits for an answer that can never arrive — a turn
// stuck for the life of the process.
func TestApproval_DuplicateRequestIDIsRefused(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()
	writer := &recordingWriteCloser{}
	sess.stdin = writer

	params := json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"exec-1","startedAtMs":1,"command":"ls","cwd":"/tmp"}`)
	first := int64(1)
	go sess.handleApproval(rpcMessage{ID: &first, Method: "item/commandExecution/requestApproval", Params: params})
	waitForEvent(t, sess) // the first prompt reaches the user

	second := int64(2)
	sess.handleApproval(rpcMessage{ID: &second, Method: "item/commandExecution/requestApproval", Params: params})

	assertDecision(t, writer, decisionDecline)
	if events := drainEvents(sess.events); len(events) != 0 {
		t.Errorf("the refused duplicate should raise no second prompt, got %v", events)
	}
}

// An approval prompt that says nothing is worse than one that says why it was
// raised: the user is being asked to approve something either way.
func TestApproval_WithoutACommandFallsBackToTheReason(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	id := int64(5)
	go sess.handleApproval(rpcMessage{
		ID:     &id,
		Method: "item/commandExecution/requestApproval",
		Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"exec-1","startedAtMs":1,
			"kind":"writeStdin","reason":"May I send input to the running command?"}`),
	})

	request := waitForEvent(t, sess).(agent.PermissionRequestEvent)
	if !strings.Contains(string(request.ToolInput), "May I send input") {
		t.Errorf("ToolInput = %s, want the request's own explanation", request.ToolInput)
	}
}

// A patch is not in its approval request, so an approval for an item we never
// saw start has nothing to render. The user is still being asked to approve it,
// so the request's own explanation has to stand in.
func TestApproval_FileChangeWithoutItemFallsBackToTheReason(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	id := int64(6)
	go sess.handleApproval(rpcMessage{
		ID:     &id,
		Method: "item/fileChange/requestApproval",
		Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"patch-1","startedAtMs":1,
			"reason":"command failed; retry without sandbox?"}`),
	})

	request := waitForEvent(t, sess).(agent.PermissionRequestEvent)
	if request.ToolName != "Edit" {
		t.Errorf("ToolName = %q, want Edit", request.ToolName)
	}
	if !strings.Contains(string(request.ToolInput), "retry without sandbox") {
		t.Errorf("ToolInput = %s, want the request's own explanation", request.ToolInput)
	}
}

// --- Ending the event stream ---

// TestEmitEvent_AfterTheStreamEndsIsDropped covers the goroutines that are not
// the reader: an approval waiting on the user, or the callback of an async
// request. Either can reach emitEvent for the first time after the reader has
// already ended the stream, and a send on a closed channel would panic on a
// goroutine with no recover — taking the server down, not the session.
func TestEmitEvent_AfterTheStreamEndsIsDropped(t *testing.T) {
	sess := newTestSession()
	sess.closeEvents()

	done := make(chan struct{})
	go func() {
		defer close(done)
		sess.emitEvent(agent.WarningEvent{Message: "late", Code: "late"})
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("emitEvent blocked after the stream ended")
	}

	if _, ok := <-sess.events; ok {
		t.Error("the stream is still open after closeEvents")
	}
}

// TestCloseEvents_WaitsForSendersInFlight is the other half: a sender already
// parked in emitEvent must be let out before the channel closes, and closing
// must not deadlock waiting for it. Cancelling procCtx first is what frees it.
func TestCloseEvents_WaitsForSendersInFlight(t *testing.T) {
	sess := newTestSession()
	// Fill the channel so the next send has to park.
	for i := 0; i < cap(sess.events); i++ {
		sess.events <- agent.DoneEvent{}
	}

	parked := make(chan struct{})
	go func() {
		defer close(parked)
		sess.emitEvent(agent.WarningEvent{Message: "parked", Code: "parked"})
	}()

	// Give the sender time to reach the select before the stream ends.
	time.Sleep(50 * time.Millisecond)

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		sess.closeEvents()
	}()

	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("closeEvents deadlocked behind a sender parked in emitEvent")
	}
	select {
	case <-parked:
	case <-time.After(2 * time.Second):
		t.Fatal("the parked sender was never released")
	}
}

// `reason` is nullable, so the fallback can itself have nothing to fall back
// on. The prompt still has to ask the user something: it blocks the turn either
// way, and the frontend renders an all-empty input as no body at all.
func TestApproval_WithoutAnythingToShowStillAsksSomething(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	id := int64(7)
	go sess.handleApproval(rpcMessage{
		ID:     &id,
		Method: "item/fileChange/requestApproval",
		Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"patch-1","startedAtMs":1}`),
	})

	request := waitForEvent(t, sess).(agent.PermissionRequestEvent)

	var input map[string]string
	if err := json.Unmarshal(request.ToolInput, &input); err != nil {
		t.Fatalf("ToolInput is not an object: %s", request.ToolInput)
	}
	if len(input) == 0 {
		t.Fatalf("ToolInput = %s, want a prompt the user can act on", request.ToolInput)
	}
	for field, value := range input {
		if value == "" {
			t.Errorf("ToolInput.%s is empty; an empty field renders as no prompt at all", field)
		}
	}
}

// A stop pressed before turn/started has arrived used to find no turn to name
// and send nothing at all — silently, so the turn the user wanted stopped ran to
// completion. The id only arrives with turn/started, which trails the prompt by
// however long the CLI takes to get going, so this window is the user's to lose.
func TestSendInterrupt_BeforeTheTurnStartsStopsItWhenItDoes(t *testing.T) {
	writer := &recordingWriteCloser{}
	sess := newTestSession()
	sess.stdin = writer
	defer sess.cancel()

	sess.stateMu.Lock()
	sess.threadID = "thread-1"
	sess.stateMu.Unlock()

	if err := sess.SendInterrupt(); err != nil {
		t.Fatalf("SendInterrupt: %v", err)
	}
	if reqs := writer.requests(); len(reqs) != 0 {
		t.Fatalf("nothing can be interrupted before a turn is named, got %v", reqs)
	}

	sess.notify("turn/started", `{"threadId":"thread-1","turn":{"id":"turn-7","items":[],"status":"inProgress"}}`)

	req := writer.waitForRequest(t, "turn/interrupt")
	var params map[string]string
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatalf("parse turn/interrupt params: %v", err)
	}
	if params["turnId"] != "turn-7" || params["threadId"] != "thread-1" {
		t.Errorf("turn/interrupt params = %v, want the turn that just started", params)
	}
}

// The waiting stop belongs to the turn it was meant for, not to whatever the
// user sends afterwards. A turn that ended on its own leaves nothing to stop.
func TestSendInterrupt_WaitingStopDoesNotOutliveTheTurn(t *testing.T) {
	writer := &recordingWriteCloser{}
	sess := newTestSession()
	sess.stdin = writer
	defer sess.cancel()

	sess.stateMu.Lock()
	sess.threadID = "thread-1"
	sess.stateMu.Unlock()

	if err := sess.SendInterrupt(); err != nil {
		t.Fatalf("SendInterrupt: %v", err)
	}
	// The turn it was waiting for finished before it could be named.
	sess.notify("turn/completed", `{"threadId":"thread-1","turn":{"id":"turn-7","items":[],"status":"completed"}}`)

	// Whatever the user sends next must not be stopped by that stale stop.
	sess.notify("turn/started", `{"threadId":"thread-1","turn":{"id":"turn-8","items":[],"status":"inProgress"}}`)

	time.Sleep(50 * time.Millisecond)
	for _, req := range writer.requests() {
		if req.Method == "turn/interrupt" {
			t.Fatalf("a stop that outlived its turn interrupted the next one: %s", req.Params)
		}
	}
}

// A stop with no turn to name waits for one — but a prompt sent afterwards is
// the user asking for work, not the turn they wanted stopped. Without this, a
// stop pressed while the session was idle would kill the next thing they send.
func TestSendInterrupt_WaitingStopIsRetiredByANewPrompt(t *testing.T) {
	writer := &recordingWriteCloser{}
	sess := newTestSession()
	sess.stdin = writer
	defer sess.cancel()

	sess.stateMu.Lock()
	sess.threadID = "thread-1"
	sess.stateMu.Unlock()

	// Stopped while idle: nothing is running, so nothing is sent.
	if err := sess.SendInterrupt(); err != nil {
		t.Fatalf("SendInterrupt: %v", err)
	}
	if err := sess.SendMessage(agent.Prompt{Text: "have another go"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	sess.notify("turn/started", `{"threadId":"thread-1","turn":{"id":"turn-9","items":[],"status":"inProgress"}}`)

	time.Sleep(50 * time.Millisecond)
	for _, req := range writer.requests() {
		if req.Method == "turn/interrupt" {
			t.Fatalf("the new prompt's turn was killed by an earlier idle stop: %s", req.Params)
		}
	}
}

// --- Live progress on a call that has not returned ---

// The delta is genuine stdout, not a copy of something rendered elsewhere: it is
// the only account of a long command while it runs.
func TestCommandOutputDelta_BecomesActivityOnTheCall(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/commandExecution/outputDelta", `{"threadId":"t","turnId":"u","itemId":"exec-1","delta":"building...\n"}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	activity, ok := events[0].(agent.ToolActivityEvent)
	if !ok {
		t.Fatalf("expected a ToolActivityEvent, got %T", events[0])
	}
	if activity.ToolUseID != "exec-1" || activity.OutputDelta != "building...\n" {
		t.Errorf("unexpected activity: %+v", activity)
	}
	if activity.Activity != "" {
		t.Errorf("a stdout chunk is not a status line, got %q", activity.Activity)
	}
}

func TestMCPToolProgress_BecomesActivityOnTheCall(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/mcpToolCall/progress", `{"threadId":"t","turnId":"u","itemId":"mcp-1","message":"fetching page 2 of 9"}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	activity := events[0].(agent.ToolActivityEvent)
	if activity.ToolUseID != "mcp-1" || activity.Activity != "fetching page 2 of 9" {
		t.Errorf("unexpected activity: %+v", activity)
	}
}

// Nothing to report is not something to report: an empty chunk or a progress
// frame for no item would put a blank line under a running call.
func TestLiveProgress_EmptyFramesProduceNothing(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/commandExecution/outputDelta", `{"threadId":"t","turnId":"u","itemId":"exec-1","delta":""}`)
	sess.notify("item/commandExecution/outputDelta", `{"threadId":"t","turnId":"u","itemId":"","delta":"orphan"}`)
	sess.notify("item/mcpToolCall/progress", `{"threadId":"t","turnId":"u","itemId":"mcp-1","message":""}`)
	sess.notify("item/mcpToolCall/progress", `not json`)

	if events := drainEvents(sess.events); len(events) != 0 {
		t.Errorf("expected no events, got %v", events)
	}
}

// Codex's own parse of the command travels as data, because it is a better
// source for a row's title than re-guessing from the command string — and where
// a title is drawn is not the server's decision.
func TestItemStarted_CommandExecutionCarriesCommandActions(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/started", `{"threadId":"t","turnId":"u","startedAtMs":1,"item":{
		"type":"commandExecution","id":"exec-1","command":"rg -n foo src","cwd":"/tmp/work","status":"inProgress",
		"commandActions":[{"type":"search","command":"rg -n foo src","query":"foo","path":"src"}]}}`)

	events := drainEvents(sess.events)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	var input struct {
		CommandActions []struct {
			Type  string `json:"type"`
			Query string `json:"query"`
		} `json:"command_actions"`
	}
	if err := json.Unmarshal(events[0].(agent.ToolCallEvent).ToolInput, &input); err != nil {
		t.Fatalf("tool input is not an object: %v", err)
	}
	if len(input.CommandActions) != 1 || input.CommandActions[0].Type != "search" || input.CommandActions[0].Query != "foo" {
		t.Errorf("command actions did not survive: %+v", input.CommandActions)
	}
}

// The exit code and the duration are figures Codex reports; folded into prose
// they can only ever be printed, never rendered.
func TestItemCompleted_CommandExecutionCarriesExitCodeAndDuration(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/completed", `{"threadId":"t","turnId":"u","completedAtMs":1,"item":{
		"type":"commandExecution","id":"e","status":"failed","exitCode":2,"durationMs":1234,"aggregatedOutput":"boom\n"}}`)

	result := drainEvents(sess.events)[0].(agent.ToolResultEvent)
	if result.ExitCode == nil || *result.ExitCode != 2 {
		t.Errorf("ExitCode = %v, want 2", result.ExitCode)
	}
	if result.DurationMs != 1234 {
		t.Errorf("DurationMs = %d, want 1234", result.DurationMs)
	}
}

func TestItemCompleted_MCPToolCallCarriesDuration(t *testing.T) {
	sess := newTestSession()
	defer sess.cancel()

	sess.notify("item/completed", `{"threadId":"t","turnId":"u","completedAtMs":1,"item":{
		"type":"mcpToolCall","id":"m","server":"srv","tool":"go","status":"completed","durationMs":42,
		"arguments":{},"result":{"content":[{"type":"text","text":"ok"}]}}}`)

	result := drainEvents(sess.events)[0].(agent.ToolResultEvent)
	if result.DurationMs != 42 {
		t.Errorf("DurationMs = %d, want 42", result.DurationMs)
	}
}
