package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/pockode/server/agent"
	"github.com/pockode/server/agentrole"
	"github.com/pockode/server/attachments"
	"github.com/pockode/server/authguard"
	"github.com/pockode/server/authsession"
	"github.com/pockode/server/cliauth"
	"github.com/pockode/server/cliauth/cliauthtest"
	"github.com/pockode/server/cliprofile"
	"github.com/pockode/server/cliupdate"
	"github.com/pockode/server/cloudcred"
	"github.com/pockode/server/cloudlogin"
	"github.com/pockode/server/command"
	"github.com/pockode/server/contents"
	"github.com/pockode/server/filetransfer"
	"github.com/pockode/server/git"
	"github.com/pockode/server/internal/authsessiontest"
	"github.com/pockode/server/internal/cloudlinktest"
	"github.com/pockode/server/internal/lanaddr"
	"github.com/pockode/server/internal/restart"
	"github.com/pockode/server/internal/restarttest"
	"github.com/pockode/server/internal/unwritabletest"
	"github.com/pockode/server/projection"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/schedule"
	"github.com/pockode/server/session"
	"github.com/pockode/server/settings"
	"github.com/pockode/server/watch"
	"github.com/pockode/server/work"
	"github.com/pockode/server/worktree"
	"github.com/sourcegraph/jsonrpc2"
)

var bgCtx = context.Background()

// testPassword is what every test environment here authenticates with.
const testPassword = "test-password"

// opTimeout bounds one websocket send or receive. Large enough that a slow
// machine never trips it, small enough that a genuinely stuck server fails with
// the operation named rather than hanging until the test binary panics.
//
// The number is measured, not guessed, from the heaviest exchange in the suite:
// TestFileWrite_AcceptsTheCeilingEvenWhenEveryByteEscapes pushes a ~12 MiB
// deflated frame. On an 8-core machine it takes 6-8s run on its own under
// -race, and 14s/29s/33s/35s/38s over five `go test -race ./...` runs — `-p`
// defaults to GOMAXPROCS, so the spread is how many other test binaries it is
// sharing the machine with, and the budget has to cover the unlucky end.
//
// Most of that wall clock is not under this deadline, which is why 60s is a
// wide margin and not a tight one. Instrumenting the exchange put the send at
// 0.2-2.0s and the reply read — the one that waits out the server's inflate and
// file write — at 5.3-9.7s; the seconds either side are the client marshalling
// 12 MiB of JSON, which no opCtx bounds. So 60s is ~6x the slowest single
// operation observed, and still names a genuinely stuck server an order of
// magnitude before the test binary's own 10-minute panic.
const opTimeout = 60 * time.Second

// dialTestClient dials with compression negotiated, so the suite runs over the
// connection production actually builds rather than one it never uses. It is
// not browser-shaped — this dialer offers a bare permessage-deflate — so the
// tests that turn on the browser's own offer hand-roll a client instead, in
// rpc_compression_test.go.
func dialTestClient(ctx context.Context, serverURL string) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(serverURL, "http"),
		&websocket.DialOptions{CompressionMode: clientCompression})
	return conn, err
}

func mockRegistry(ag agent.Agent) *agent.Registry {
	r := agent.NewRegistry()
	r.Register(session.AgentTypeClaude, ag)
	return r
}

type testEnv struct {
	t               *testing.T
	dataDir         string
	mock            *mockAgent
	worktreeManager *worktree.Manager
	workStore       work.Store
	scheduleStore   schedule.Store
	testRoleID      string                // pre-created agent role ID for tests
	cliAuth         *cliauthtest.Provider // the claude CLI as cli_auth.* sees it
	cliProfiles     *cliprofile.Store     // the CLIs' profiles as cli_auth.* and cli_profile.* see them
	// cliProfilesDir is the configuration directory cliProfiles is kept in; a
	// store of its own there is another Pockode process of the same OS user.
	cliProfilesDir  string
	handler         *RPCHandler
	raw             *rawCapabilitiesStub
	restarter       *restart.Restarter
	releases        *fakeReleaseChecker  // what server.update_check finds published
	installer       *fakeInstaller       // what server.update installs with
	cloud           *cloudlinktest.Cloud // the cloud cloud_link.* links to
	cloudCredential *cloudcred.Store     // cloud.json as cloud_link.* sees it
	server          *httptest.Server
	conn            *websocket.Conn
	ctx             context.Context
	cancel          context.CancelFunc
	reqID           int
	subID           int // names each subscription a test opens; see nextSubID
	authResult      rpc.AuthResult
	// buffered holds frames read while waiting for a reply that had not arrived
	// yet. A notification can overtake the reply to the request that caused it,
	// so call() has to read past it — and dropping it would leave every later
	// readNotification one frame short, waiting for a frame already delivered.
	buffered [][]byte
}

func newTestEnv(t *testing.T, mock *mockAgent) *testEnv {
	return newTestEnvWithWorkDir(t, mock, t.TempDir())
}

func newTestEnvWithWorkDir(t *testing.T, mock *mockAgent, workDir string) *testEnv {
	return newTestEnvWithAgent(t, mock, mock, workDir)
}

// newForkableTestEnv registers an agent whose sessions can be forked. Forking is
// declared by implementing agent.SessionForker, so it takes a different type
// rather than a field on the plain mock; env.mock still reaches the same
// recording mock underneath.
func newForkableTestEnv(t *testing.T) *testEnv {
	mock := &mockAgent{}
	return newTestEnvWithAgent(t, mock, forkableMockAgent{mock}, t.TempDir())
}

// newTestEnvWithAgent registers ag for claude sessions. mock is the same agent in
// every case but the wrapping ones (forkable, attachment-receiving), where it is
// the mock ag records into.
func newTestEnvWithAgent(t *testing.T, mock *mockAgent, ag agent.Agent, workDir string) *testEnv {
	dataDir := t.TempDir()
	cmdStore, err := command.NewStore(dataDir)
	if err != nil {
		t.Fatalf("failed to create command store: %v", err)
	}
	settingsStore, err := settings.NewStore(dataDir)
	if err != nil {
		t.Fatalf("failed to create settings store: %v", err)
	}

	workStore, err := work.NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("failed to create work store: %v", err)
	}

	agentRoleStore, err := agentrole.NewFileStore(dataDir)
	if err != nil {
		t.Fatalf("failed to create agent role store: %v", err)
	}

	// Create a default role for tests
	testRole, err := agentRoleStore.Create(context.Background(), agentrole.AgentRole{
		Name:       "Test Engineer",
		RolePrompt: "You are a test engineer.",
	})
	if err != nil {
		t.Fatalf("failed to create test agent role: %v", err)
	}

	registry := worktree.NewRegistry(workDir, dataDir)
	worktreeManager := worktree.NewManager(registry, mockRegistry(ag), dataDir, session.LeaseBudgets{Idle: 10 * time.Minute})
	// Wired as main.go wires it, so that the env shows the real consequence of a
	// user action on a session — and of the entry points that deliberately are
	// not one. Without the engine any such assertion passes for the wrong reason.
	workEngine := work.NewEngine(workStore, work.DefaultMaxNudges)
	workEngine.SetSessionTerminator(worktreeManager)
	workStore.AddOnChangeListener(workEngine)
	worktreeManager.SetWorkEngine(workEngine)
	worktreeManager.SetWorkStore(workStore)
	workStore.AddOnChangeListener(worktreeManager)
	t.Cleanup(workEngine.Stop)
	workStarter := worktree.NewWorkStarter(worktreeManager, agentRoleStore, settingsStore)
	workOps := work.NewOperations(workStore, workStarter, workEngine, agentrole.Reader{Store: agentRoleStore})
	workOps.SetSessionDeleter(worktreeManager)
	scheduleStore, err := schedule.NewFileStore(dataDir, agentRoleStore)
	if err != nil {
		t.Fatalf("failed to create schedule store: %v", err)
	}
	// Not started: a test fires nothing on a clock, and schedule.run needs no loop.
	scheduler := schedule.NewScheduler(scheduleStore, workOps)
	workOps.SetRunRecorder(scheduler)

	cliAuth := cliauthtest.New(cliauthtest.State{})
	cliProfilesDir := t.TempDir()
	cliProfiles := cliprofile.NewStore(cliProfilesDir, dataDir)
	cliAuthService := cliauth.NewService(slog.Default(), cliProfiles)
	cliAuthService.Register(session.AgentTypeClaude, cliAuth)

	cloud := cloudlinktest.New(t)
	cloudCredential := cloudcred.NewStore(t.TempDir())
	cloudLinks := cloudlogin.NewService(cloud.URL, cloudCredential, nil, slog.Default())
	t.Cleanup(cloudLinks.Close)

	restarter := restart.New(restarttest.Executable(workDir))
	checker, installer := &fakeReleaseChecker{}, &fakeInstaller{}
	raw := &rawCapabilitiesStub{}
	h := NewRPCHandler(testPassword, authguard.New(), authsessiontest.New(), "test", func() string { return "" }, noLANAddresses, 0, authsession.NewTickets(), authsession.NewTickets(), raw, true, cmdStore, worktreeManager, settingsStore, workStore, workOps, workEngine, agentRoleStore, scheduleStore, scheduler, cliAuthService, cliProfiles, cliupdate.NewService(slog.Default(), nil, nil), cloudLinks, restarter, NewUpdater(checker, installer))
	server := httptest.NewServer(h)

	// No deadline of its own: every read and write is bounded individually (see
	// opCtx). A single test-lifetime deadline turns "this machine is busy" into a
	// failure once the accumulated work approaches it.
	ctx, cancel := context.WithCancel(context.Background())

	conn, err := dialTestClient(ctx, server.URL)
	if err != nil {
		cancel()
		server.Close()
		t.Fatalf("failed to connect: %v", err)
	}

	env := &testEnv{
		t:               t,
		dataDir:         dataDir,
		mock:            mock,
		worktreeManager: worktreeManager,
		workStore:       workStore,
		scheduleStore:   scheduleStore,
		testRoleID:      testRole.ID,
		cliAuth:         cliAuth,
		cliProfiles:     cliProfiles,
		cliProfilesDir:  cliProfilesDir,
		restarter:       restarter,
		releases:        checker,
		installer:       installer,
		cloud:           cloud,
		cloudCredential: cloudCredential,
		handler:         h,
		raw:             raw,
		server:          server,
		conn:            conn,
		ctx:             ctx,
		cancel:          cancel,
		reqID:           0,
	}

	// Authenticate
	resp := env.call("auth", rpc.AuthParams{Password: testPassword})
	if resp.Error != nil {
		t.Fatalf("auth failed: %s", resp.Error.Message)
	}
	if err := json.Unmarshal(resp.Result, &env.authResult); err != nil {
		t.Fatalf("unmarshal auth result: %v", err)
	}

	t.Cleanup(func() {
		conn.Close(websocket.StatusNormalClosure, "")
		cancel()
		server.Close()
		worktreeManager.Shutdown()
	})

	return env
}

// getMainWorktree returns the main worktree for tests that need direct access to store/manager.
func (e *testEnv) getMainWorktree() *worktree.Worktree {
	wt, err := e.worktreeManager.Get("")
	if err != nil {
		e.t.Fatalf("failed to get main worktree: %v", err)
	}
	return wt
}

type rpcRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      int         `json:"id"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonrpc2.Error `json:"error,omitempty"`
}

type rpcNotification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (e *testEnv) nextID() int {
	e.reqID++
	return e.reqID
}

// opCtx bounds a single websocket operation. The budget is per operation rather
// than per test: a shared test-lifetime deadline turns "this machine is busy"
// into a test failure once the accumulated work approaches it, which is exactly
// what happens on a loaded CI runner.
func (e *testEnv) opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(e.ctx, opTimeout)
}

func (e *testEnv) read() []byte {
	e.t.Helper()

	ctx, cancel := e.opCtx()
	defer cancel()

	_, data, err := e.conn.Read(ctx)
	if err != nil {
		e.t.Fatalf("failed to read: %v", err)
	}
	return data
}

func (e *testEnv) call(method string, params interface{}) rpcResponse {
	e.t.Helper()

	reqID := e.nextID()
	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      reqID,
		Method:  method,
		Params:  params,
	}
	data, _ := json.Marshal(req)

	ctx, cancel := e.opCtx()
	defer cancel()
	if err := e.conn.Write(ctx, websocket.MessageText, data); err != nil {
		e.t.Fatalf("failed to send: %v", err)
	}

	// Read frames until the reply with the matching ID. Anything read on the way
	// is a notification that overtook it, and is put back for the test to read.
	// Straight off the socket, never through readFrame: a frame already buffered
	// arrived before this request was even sent, so it can never be the reply, and
	// taking it here would only put it back and spin.
	for {
		raw := e.read()

		var resp rpcResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			e.t.Fatalf("failed to unmarshal response: %v", err)
		}
		if resp.ID == reqID {
			return resp
		}
		e.buffered = append(e.buffered, raw)
	}
}

// readFrame returns the next frame the test has not seen yet, taking the ones
// call() read past before going back to the socket. Frames stay in arrival
// order: call() appends in the order it read them, and this drains from the front.
func (e *testEnv) readFrame() []byte {
	if len(e.buffered) > 0 {
		data := e.buffered[0]
		e.buffered = e.buffered[1:]
		return data
	}

	return e.read()
}

func (e *testEnv) readNotification() rpcNotification {
	e.t.Helper()

	var notif rpcNotification
	if err := json.Unmarshal(e.readFrame(), &notif); err != nil {
		e.t.Fatalf("failed to unmarshal notification: %v", err)
	}
	return notif
}

// awaitNotification reads until the named notification arrives. Which
// notifications a session emits, and in which order, is not part of any test's
// contract here — asserting on whatever happens to arrive first makes a test
// fail the moment an unrelated notification is added or reordered.
func (e *testEnv) awaitNotification(method string) rpcNotification {
	e.t.Helper()

	for {
		notif := e.readNotification()
		if notif.Method == method {
			return notif
		}
	}
}

// nextSubID names a subscription the way a client does: the id travels with the
// *.subscribe request, and a watcher refuses one already in use, so every
// subscription a test opens needs one of its own.
func (e *testEnv) nextSubID() string {
	e.subID++
	return fmt.Sprintf("client-%d", e.subID)
}

func (e *testEnv) subscribeChatMessages(sessionID string) rpc.ChatMessagesSubscribeResult {
	return e.subscribeChatMessagesWithLimit(sessionID, 0)
}

// createSession creates a session over the wire and returns both the reply — a
// session list row — and the metadata the session was stored with. A row carries
// only what drawing a row needs (rpc.SessionListItem), so anything a test wants
// to say about the engine a session was born with is read from the store.
func (e *testEnv) createSession() (rpc.SessionListItem, session.SessionMeta) {
	resp := e.call("session.create", nil)
	if resp.Error != nil {
		e.t.Fatalf("session.create failed: %s", resp.Error.Message)
	}
	var row rpc.SessionListItem
	if err := json.Unmarshal(resp.Result, &row); err != nil {
		e.t.Fatalf("failed to unmarshal result: %v", err)
	}
	meta, found, err := e.getMainWorktree().SessionStore.Get(row.ID)
	if err != nil {
		e.t.Fatalf("failed to read back session %q: %v", row.ID, err)
	}
	if !found {
		e.t.Fatalf("created session %q is not in the store", row.ID)
	}
	return row, meta
}

// sendMessage sends content under an id minted here, as a client does, and
// returns the id.
func (e *testEnv) sendMessage(sessionID, content string) string {
	e.t.Helper()
	id := uuid.NewString()
	resp := e.call("chat.message", rpc.MessageParams{SessionID: sessionID, MessageID: id, Content: content})
	if resp.Error != nil {
		e.t.Fatalf("message failed: %s", resp.Error.Message)
	}
	return id
}

// awaitResponseComplete drains notifications until the agent has finished
// answering, which is what callers actually need before inspecting the
// resulting state.
// chatUpdate is a chat.update as a client reads it.
type chatUpdate struct {
	ID string `json:"id"`
	projection.Update
}

// awaitUpdate waits for a chat.update that satisfies match.
func (e *testEnv) awaitUpdate(match func(chatUpdate) bool) chatUpdate {
	e.t.Helper()
	for {
		notif := e.awaitNotification(watch.ChatUpdateMethod)
		var u chatUpdate
		if err := json.Unmarshal(notif.Params, &u); err != nil {
			e.t.Fatalf("unmarshal %s params: %v", notif.Method, err)
		}
		if match(u) {
			return u
		}
	}
}

// awaitItem waits for an update carrying an item of kind and returns the
// first such item.
func (e *testEnv) awaitItem(kind projection.ItemKind) projection.PageItem {
	e.t.Helper()
	var found projection.PageItem
	e.awaitUpdate(func(u chatUpdate) bool {
		for _, it := range u.Items {
			if it.Item.Kind == kind {
				found = it.Item
				return true
			}
		}
		return false
	})
	return found
}

// awaitResponseComplete waits for the update that ends a turn.
func (e *testEnv) awaitResponseComplete() {
	e.t.Helper()
	e.awaitUpdate(func(u chatUpdate) bool {
		for _, t := range u.Turns {
			if t.Turn.Ended {
				return true
			}
		}
		return false
	})
}

// startWorkWaiting starts a story, parks its work on the given wait and returns
// the session the work is bound to. WaitNone leaves it simply active.
func startWorkWaiting(t *testing.T, env *testEnv, wait work.WorkWait) (workID, sessionID string) {
	t.Helper()

	storyResp := env.call("work.create", rpc.WorkCreateParams{
		AgentRoleID: env.testRoleID,
		Title:       "Story",
	})
	var story work.Work
	if err := json.Unmarshal(storyResp.Result, &story); err != nil {
		t.Fatal(err)
	}

	startResp := env.call("work.start", rpc.WorkStartParams{ID: story.ID})
	var started work.Work
	if err := json.Unmarshal(startResp.Result, &started); err != nil {
		t.Fatal(err)
	}
	if started.SessionID == "" {
		t.Fatal("expected a session after start")
	}

	if wait == work.WaitChild {
		// A `child` wait is only ever set when there is a subtask that could end
		// it, so the fixture has to make one — see work.Store.SetChildWait.
		child := createTask(t, env, story.ID, "Subtask")
		if _, err := env.workStore.Start(bgCtx, child.ID, "child-session"); err != nil {
			t.Fatal(err)
		}
		if set, err := env.workStore.SetChildWait(bgCtx, story.ID); err != nil || !set {
			t.Fatalf("SetChildWait = %v/%v, want true/nil", set, err)
		}
	}

	return story.ID, started.SessionID
}

func requireWorkStatus(t *testing.T, env *testEnv, workID string, want work.WorkStatus, why string) {
	t.Helper()

	w := getWorkOrFail(t, env, workID)
	if w.Status != want {
		t.Errorf("status = %q, want %q — %s", w.Status, want, why)
	}
}

func requireWorkWait(t *testing.T, env *testEnv, workID string, want work.WorkWait, why string) {
	t.Helper()

	w := getWorkOrFail(t, env, workID)
	if w.Wait != want {
		t.Errorf("wait = %q, want %q — %s", w.Wait, want, why)
	}
}

// raisePrompt makes a session genuinely blocked on requestID and waits until the
// turn says so, which is what an answer is checked against. Returns once the
// blocker is listed, so the answer that follows cannot race the event that
// raised it.
func raisePrompt(t *testing.T, env *testEnv, sessionID, requestID string, event agent.AgentEvent) {
	t.Helper()

	sess := env.mock.sessionFor(sessionID)
	if sess == nil {
		t.Fatalf("no mock session for %s", sessionID)
	}
	sess.emit(event)

	deadline := time.Now().Add(2 * time.Second)
	for {
		meta, found, err := env.getMainWorktree().SessionStore.Get(sessionID)
		if err == nil && found && meta.Turn.AwaitingAnswerTo(requestID) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("session %s never blocked on %s", sessionID, requestID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitForWorkStatus is requireWorkStatus for the transitions the engine makes
// off the RPC's own goroutine — a work stopped because its session was deleted,
// say. Polls rather than sleeps: the transition is usually there on the first
// read, and the deadline is only there so a failure reports rather than hangs.
func waitForWorkStatus(t *testing.T, env *testEnv, workID string, want work.WorkStatus, why string) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if getWorkOrFail(t, env, workID).Status == want {
			return
		}
		if time.Now().After(deadline) {
			requireWorkStatus(t, env, workID, want, why)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func getWorkOrFail(t *testing.T, env *testEnv, workID string) work.Work {
	t.Helper()

	w, found, err := env.workStore.Get(workID)
	if err != nil || !found {
		t.Fatalf("get work: %v, found=%v", err, found)
	}
	return w
}

// newAuthTestServer builds the smallest handler that can answer an auth
// request, for the tests that need a connection that has NOT authenticated —
// which newTestEnv, by construction, cannot give them.
func newAuthTestServer(t *testing.T, password, remoteURL string, sessions SessionStore) *httptest.Server {
	t.Helper()
	return newTicketTestServer(t, password, func() string { return remoteURL }, sessions, authsession.NewTickets())
}

// newLoginTicketTestServer is newAuthTestServer with the login ticket set
// chosen by the caller, so a test can issue the tickets it logs in with.
func newLoginTicketTestServer(t *testing.T, sessions SessionStore, loginTickets LoginTickets) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(newMinimalTestHandlerWith(t, testPassword, func() string { return "" }, sessions, authsession.NewTickets(), loginTickets))
	t.Cleanup(server.Close)
	return server
}

// newTicketTestServer is newAuthTestServer with the preview ticket set chosen
// by the caller, which is the only way a test can redeem what it was handed.
func newTicketTestServer(t *testing.T, password string, remoteURL func() string, sessions SessionStore, tickets PreviewTickets) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(newMinimalTestHandler(t, password, remoteURL, sessions, tickets))
	t.Cleanup(server.Close)
	return server
}

// newMinimalTestHandler is the handler behind newTicketTestServer, for a test
// that has to call it directly, as the relay does.
func newMinimalTestHandler(t *testing.T, password string, remoteURL func() string, sessions SessionStore, tickets PreviewTickets) *RPCHandler {
	t.Helper()
	return newMinimalTestHandlerWith(t, password, remoteURL, sessions, tickets, authsession.NewTickets())
}

func newMinimalTestHandlerWith(t *testing.T, password string, remoteURL func() string, sessions SessionStore, tickets PreviewTickets, loginTickets LoginTickets) *RPCHandler {
	t.Helper()
	return newMinimalTestHandlerWithLAN(t, password, remoteURL, noLANAddresses, 0, sessions, tickets, loginTickets)
}

// noLANAddresses stands in for a lanaddr.Monitor wherever a test is not about
// LAN addresses, so that none depends on this machine's network interfaces.
func noLANAddresses() ([]lanaddr.Address, error) { return nil, nil }

func newMinimalTestHandlerWithLAN(t *testing.T, password string, remoteURL func() string, lanAddresses func() ([]lanaddr.Address, error), port int, sessions SessionStore, tickets PreviewTickets, loginTickets LoginTickets) *RPCHandler {
	t.Helper()
	dataDir := t.TempDir()
	workDir := t.TempDir()
	cmdStore, _ := command.NewStore(dataDir)
	settingsStore, _ := settings.NewStore(dataDir)
	workStore, _ := work.NewFileStore(dataDir)
	registry := worktree.NewRegistry(workDir, dataDir)
	worktreeManager := worktree.NewManager(registry, mockRegistry(&mockAgent{}), dataDir, session.LeaseBudgets{Idle: 10 * time.Minute})
	t.Cleanup(worktreeManager.Shutdown)
	agentRoleStore, _ := agentrole.NewFileStore(dataDir)
	workStarter := worktree.NewWorkStarter(worktreeManager, agentRoleStore, settingsStore)
	workOps := work.NewOperations(workStore, workStarter, nil, nil)
	scheduleStore, _ := schedule.NewFileStore(dataDir, agentRoleStore)
	scheduler := schedule.NewScheduler(scheduleStore, workOps)
	workOps.SetRunRecorder(scheduler)

	cliProfiles := cliprofile.NewStore(t.TempDir(), t.TempDir())
	h := NewRPCHandler(password, authguard.NewFrozen(), sessions, "test", remoteURL, lanAddresses, port, tickets, loginTickets, &rawCapabilitiesStub{}, true, cmdStore, worktreeManager, settingsStore, workStore, workOps, work.NewEngine(workStore, work.DefaultMaxNudges), agentRoleStore, scheduleStore, scheduler, cliauth.NewService(slog.Default(), cliProfiles), cliProfiles, cliupdate.NewService(slog.Default(), nil, nil), nil, restart.New(restarttest.Executable(workDir)), NewUpdater(&fakeReleaseChecker{}, &fakeInstaller{}))
	t.Cleanup(h.Stop)
	return h
}

// callOnce sends one request over a fresh connection and returns the reply. A
// fresh connection per call is the point: every refusal below closes the
// connection, and the first request is the only one a connection gets.
func callOnce(t *testing.T, serverURL, method string, params any) rpcResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	conn, err := dialTestClient(ctx, serverURL)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	return exchange(t, ctx, conn, 1, method, params)
}

// exchange sends one request on conn and reads the frame that answers it, for
// connections that see nothing but replies: nothing is subscribed on them.
func exchange(t *testing.T, ctx context.Context, conn *websocket.Conn, id int, method string, params any) rpcResponse {
	t.Helper()
	data, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("failed to send %s: %v", method, err)
	}

	_, respData, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("failed to read %s reply: %v", method, err)
	}
	var resp rpcResponse
	if err := json.Unmarshal(respData, &resp); err != nil {
		t.Fatalf("failed to unmarshal %s reply: %v", method, err)
	}
	return resp
}

func authReason(t *testing.T, resp rpcResponse) string {
	t.Helper()
	if resp.Error == nil {
		t.Fatalf("expected an error reply, got result %s", resp.Result)
	}
	if resp.Error.Data == nil {
		t.Fatalf("error %q carries no data; clients branch on data.reason", resp.Error.Message)
	}
	var data rpc.AuthErrorData
	if err := json.Unmarshal(*resp.Error.Data, &data); err != nil {
		t.Fatalf("unmarshal error data: %v", err)
	}
	return data.Reason
}

// A refusal must say which kind it is in a field, because the two kinds lead to
// different UI: a wrong password is the user's mistake and is shown, an expired
// session is not and is swallowed.
func TestHandler_Auth_Refusals(t *testing.T) {
	sessions := authsessiontest.New()
	live, err := sessions.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	server := newAuthTestServer(t, testPassword, "", sessions)

	tests := []struct {
		name       string
		method     string
		params     any
		wantReason string
	}{
		{
			name:       "wrong password",
			method:     "auth",
			params:     rpc.AuthParams{Password: "wrong-password"},
			wantReason: rpc.AuthReasonInvalidPassword,
		},
		{
			name:       "unknown session token",
			method:     "auth",
			params:     rpc.AuthParams{SessionToken: live + "-tampered"},
			wantReason: rpc.AuthReasonSessionExpired,
		},
		{
			name:       "some other method first",
			method:     "chat.messages.subscribe",
			params:     rpc.ChatMessagesSubscribeParams{ID: "client-1", SessionID: "sess"},
			wantReason: rpc.AuthReasonNotAuthenticated,
		},
		{
			// The one refusal the credential was fine for. It is named so that
			// the client's retry against main is driven by this reason being
			// present, not by the credential reasons being absent.
			name:       "worktree that no longer exists",
			method:     "auth",
			params:     rpc.AuthParams{Password: testPassword, Worktree: "gone"},
			wantReason: rpc.AuthReasonWorktreeNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := callOnce(t, server.URL, tt.method, tt.params)
			if got := authReason(t, resp); got != tt.wantReason {
				t.Errorf("reason = %q, want %q", got, tt.wantReason)
			}
		})
	}
}

// Sending both credentials has no safe reading: whichever the server picked,
// the client would believe it was authenticated by the other one.
func TestHandler_Auth_BothCredentialsRefused(t *testing.T) {
	sessions := authsessiontest.New()
	live, err := sessions.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	server := newAuthTestServer(t, testPassword, "", sessions)

	resp := callOnce(t, server.URL, "auth", rpc.AuthParams{Password: testPassword, SessionToken: live})
	if resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams {
		t.Fatalf("got %+v, want an invalid-params error", resp.Error)
	}
}

// A lockout stops password guessing without locking out the devices already
// logged in. The token is tried before the correct password, so the password's
// refusal proves the token was accepted while the lockout was in force.
func TestHandler_Auth_RateLimitedPasswordKeepsSessionTokens(t *testing.T) {
	sessions := authsessiontest.New()
	live, err := sessions.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	server := newAuthTestServer(t, testPassword, "", sessions)

	// authguard tolerates 5 failures; the 6th starts a 1s lockout. An invalid
	// session token in between must not count towards it.
	for range 5 {
		callOnce(t, server.URL, "auth", rpc.AuthParams{Password: "wrong-password"})
	}
	if got := authReason(t, callOnce(t, server.URL, "auth", rpc.AuthParams{SessionToken: live + "-tampered"})); got != rpc.AuthReasonSessionExpired {
		t.Fatalf("tampered token: reason = %q, want %q", got, rpc.AuthReasonSessionExpired)
	}
	if got := authReason(t, callOnce(t, server.URL, "auth", rpc.AuthParams{Password: "wrong-password"})); got != rpc.AuthReasonInvalidPassword {
		t.Fatalf("6th wrong password: reason = %q, want %q", got, rpc.AuthReasonInvalidPassword)
	}

	if resp := callOnce(t, server.URL, "auth", rpc.AuthParams{SessionToken: live}); resp.Error != nil {
		t.Fatalf("session token refused while passwords are locked out: %v", resp.Error)
	}

	resp := callOnce(t, server.URL, "auth", rpc.AuthParams{Password: testPassword})
	if got := authReason(t, resp); got != rpc.AuthReasonRateLimited {
		t.Fatalf("correct password while locked: reason = %q, want %q", got, rpc.AuthReasonRateLimited)
	}
	// Decoded by its wire name, which the frontends read.
	var data struct {
		RetryAfterMS int64 `json:"retry_after_ms"`
	}
	if err := json.Unmarshal(*resp.Error.Data, &data); err != nil {
		t.Fatalf("unmarshal error data: %v", err)
	}
	if data.RetryAfterMS <= 0 || data.RetryAfterMS > 1000 {
		t.Errorf("retry_after_ms = %d, want within the 1s lockout", data.RetryAfterMS)
	}
}

// The whole point of the exchange: the password buys a token, and the token is
// what every later connection sends — handed back unchanged, so a client can
// store the field without tracking how it authenticated.
func TestHandler_Auth_PasswordIssuesReusableSessionToken(t *testing.T) {
	server := newAuthTestServer(t, testPassword, "", authsessiontest.New())

	resp := callOnce(t, server.URL, "auth", rpc.AuthParams{Password: testPassword})
	if resp.Error != nil {
		t.Fatalf("auth with password failed: %v", resp.Error)
	}
	var first rpc.AuthResult
	if err := json.Unmarshal(resp.Result, &first); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if first.SessionToken == "" {
		t.Fatal("auth with a password returned no session token")
	}

	resp = callOnce(t, server.URL, "auth", rpc.AuthParams{SessionToken: first.SessionToken})
	if resp.Error != nil {
		t.Fatalf("auth with the issued session token failed: %v", resp.Error)
	}
	var second rpc.AuthResult
	if err := json.Unmarshal(resp.Result, &second); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if second.SessionToken != first.SessionToken {
		t.Errorf("session token = %q, want it returned unchanged (%q)", second.SessionToken, first.SessionToken)
	}
}

// The size limits are sent so a client never keeps its own copy of them; each
// has to arrive under the name the web client reads.
func TestHandler_Auth_ReportsSizeLimits(t *testing.T) {
	server := newAuthTestServer(t, testPassword, "", authsessiontest.New())

	resp := callOnce(t, server.URL, "auth", rpc.AuthParams{Password: testPassword})
	if resp.Error != nil {
		t.Fatalf("auth failed: %v", resp.Error)
	}
	// Decoded by wire name rather than into rpc.AuthResult, which would agree
	// with itself even if a tag drifted from what the web client reads.
	var result map[string]any
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for field, want := range map[string]int64{
		"max_upload_size":        filetransfer.MaxUploadSize,
		"max_attachment_size":    attachments.MaxSize,
		"max_image_preview_size": contents.MaxImageSize,
	} {
		if got, _ := result[field].(float64); int64(got) != want {
			t.Errorf("%s = %v, want %d", field, result[field], want)
		}
	}
}

// The remote URL can change mid-run when the relay credentials are renewed, so
// auth reports the one current at the time rather than the one at startup.
func TestHandler_Auth_ReportsCurrentRemoteURL(t *testing.T) {
	const (
		oldURL = "https://abc123.cloud.pockode.com"
		newURL = "https://def456.cloud.pockode.com"
	)
	var remoteURLMu sync.Mutex
	remoteURL := oldURL
	server := newTicketTestServer(t, testPassword, func() string {
		remoteURLMu.Lock()
		defer remoteURLMu.Unlock()
		return remoteURL
	}, authsessiontest.New(), authsession.NewTickets())

	authRemoteURL := func() string {
		t.Helper()
		resp := callOnce(t, server.URL, "auth", rpc.AuthParams{Password: testPassword})
		if resp.Error != nil {
			t.Fatalf("auth failed: %v", resp.Error)
		}
		// Decoded by its wire name rather than into rpc.AuthResult, which would
		// agree with itself even if the tag drifted from what the web client reads.
		var result struct {
			RemoteURL string `json:"remote_url"`
		}
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return result.RemoteURL
	}

	if got := authRemoteURL(); got != oldURL {
		t.Errorf("remote_url = %q, want %q", got, oldURL)
	}

	remoteURLMu.Lock()
	remoteURL = newURL
	remoteURLMu.Unlock()

	if got := authRemoteURL(); got != newURL {
		t.Errorf("remote_url after the change = %q, want %q", got, newURL)
	}
}

// A client tells that history seqs may have been reused by server_instance
// changing (see rpc.AuthResult.ServerInstance): every connection to one server
// process has to see the same value, and a server started afresh — a new
// handler, since main builds one per process — a different one.
func TestHandler_Auth_ReportsServerInstance(t *testing.T) {
	authInstance := func(serverURL string) string {
		t.Helper()
		resp := callOnce(t, serverURL, "auth", rpc.AuthParams{Password: testPassword})
		if resp.Error != nil {
			t.Fatalf("auth failed: %v", resp.Error)
		}
		// Decoded by its wire name, as in TestHandler_Auth_ReportsSizeLimits.
		var result struct {
			ServerInstance string `json:"server_instance"`
		}
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return result.ServerInstance
	}

	server := newAuthTestServer(t, testPassword, "", authsessiontest.New())
	first := authInstance(server.URL)
	if first == "" {
		t.Fatal("server_instance is empty")
	}
	if again := authInstance(server.URL); again != first {
		t.Errorf("server_instance on a second connection = %q, want the same %q", again, first)
	}

	restarted := newAuthTestServer(t, testPassword, "", authsessiontest.New())
	if got := authInstance(restarted.URL); got == first {
		t.Errorf("server_instance of a restarted server = %q, want it to differ from %q", got, first)
	}
}

// A PWA cached on a phone before the rename still sends `token`, and must keep
// working for the deprecation period.
func TestHandler_Auth_AcceptsDeprecatedTokenParam(t *testing.T) {
	server := newAuthTestServer(t, testPassword, "", authsessiontest.New())

	resp := callOnce(t, server.URL, "auth", rpc.AuthParams{Token: testPassword})
	if resp.Error != nil {
		t.Fatalf("auth with the deprecated token param failed: %v", resp.Error)
	}
}

func TestHandler_ChatMessagesSubscribe(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	env.getMainWorktree().SessionStore.Create(bgCtx, "sess", session.CreateSpec{})

	result := env.subscribeChatMessages("sess")

	if result.Turn.Phase != session.PhaseIdle {
		t.Errorf("expected an idle turn before any message, got %q", result.Turn.Phase)
	}
}

func TestHandler_ChatMessagesSubscribe_TurnState(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.TextEvent{Content: "Response"},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	wt := env.getMainWorktree()
	wt.SessionStore.Create(bgCtx, "sess", session.CreateSpec{})

	// Start process by sending message
	env.subscribeChatMessages("sess")
	env.sendMessage("sess", "hello")
	env.awaitResponseComplete()

	// Verify process is still running
	if !wt.ProcessManager.HasProcess("sess") {
		t.Fatal("expected process to be running")
	}

	// The turn the process just finished is over, so the transcript's own
	// subscription reports idle — which is what tells the client that the last
	// streaming bubble has stopped.
	result := env.subscribeChatMessages("sess")
	if result.Turn.Phase != session.PhaseIdle {
		t.Errorf("expected an idle turn after the response, got %q", result.Turn.Phase)
	}
	if result.Turn.LastOutcome != session.OutcomeCompleted {
		t.Errorf("last outcome = %q, want completed", result.Turn.LastOutcome)
	}
}

// The other half of what a reconnecting client needs: a tool_activity event is
// never recorded, so a client that subscribes after one arrived can only learn
// what a long-running call is doing from the reply itself. On a phone that is
// the normal case — see rpc.ChatMessagesSubscribeResult.Streams.
func TestHandler_ChatMessagesSubscribe_CarriesLiveStreams(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.ToolCallEvent{ToolUseID: "call-1", ToolName: "Bash"},
			agent.ToolActivityEvent{ToolUseID: "call-1", Activity: "tick 3 of 6"},
			// A backgrounded call returns a placeholder and keeps working.
			agent.ToolResultEvent{ToolUseID: "call-1", ToolResult: "running in background", Subtype: agent.ToolResultBackgroundStarted},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	env.getMainWorktree().SessionStore.Create(bgCtx, "sess", session.CreateSpec{})

	env.subscribeChatMessages("sess")
	env.sendMessage("sess", "start it")
	env.awaitResponseComplete()

	// A second client, arriving after every one of those events.
	result := env.subscribeChatMessages("sess")
	if got := result.Streams.Tools["call-1"].Activity; got != "tick 3 of 6" {
		t.Errorf("streams.tools[call-1].activity = %q, want the last thing the call reported", got)
	}
}

func TestHandler_ChatMessagesSubscribe_InvalidSession(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("chat.messages.subscribe", rpc.ChatMessagesSubscribeParams{ID: "client-1", SessionID: "non-existent"})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "session not found") {
		t.Errorf("expected session not found error, got %+v", resp)
	}
}

func TestHandler_WebSocketConnection(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.TextEvent{Content: "Hello"},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	env.getMainWorktree().SessionStore.Create(bgCtx, "sess", session.CreateSpec{})

	const subID = "client-chat"
	if resp := env.call("chat.messages.subscribe", rpc.ChatMessagesSubscribeParams{
		ID: subID, SessionID: "sess",
	}); resp.Error != nil {
		t.Fatalf("subscribe failed: %s", resp.Error.Message)
	}
	env.sendMessage("sess", "Hello AI")

	// The agent's output must reach the client in order: awaiting the text first
	// fails if the turn's end overtakes it, because it would be consumed on the
	// way.
	var updates []chatUpdate
	env.awaitUpdate(func(u chatUpdate) bool {
		updates = append(updates, u)
		for _, it := range u.Items {
			return it.Item.Kind == projection.KindText
		}
		return false
	})
	env.awaitUpdate(func(u chatUpdate) bool {
		updates = append(updates, u)
		return len(u.Turns) > 0 && u.Turns[0].Turn.Ended
	})

	// Addressed to the id the client chose: the client routes chat updates by
	// it alone, and it is the only id either side ever had for this
	// subscription.
	for _, u := range updates {
		if u.ID != subID {
			t.Errorf("update through %d addressed to %q, want %q", u.ThroughSeq, u.ID, subID)
		}
	}
}

func TestHandler_MultipleSessions(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.TextEvent{Content: "Response"},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "session-A", session.CreateSpec{})
	store.Create(bgCtx, "session-B", session.CreateSpec{})

	env.subscribeChatMessages("session-A")
	env.subscribeChatMessages("session-B")
	env.sendMessage("session-A", "Hello from A")
	env.awaitResponseComplete()
	env.sendMessage("session-B", "Hello from B")
	env.awaitResponseComplete()
	env.sendMessage("session-A", "Second from A")
	env.awaitResponseComplete()

	if got := mock.sentMessagesFor("session-A"); len(got) != 2 {
		t.Errorf("expected 2 messages for session A, got %d", len(got))
	}
	if got := mock.sentMessagesFor("session-B"); len(got) != 1 {
		t.Errorf("expected 1 message for session B, got %d", len(got))
	}
}

func TestHandler_PermissionRequest(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.PermissionRequestEvent{
				RequestID: "req-123",
				ToolName:  "Bash",
				ToolInput: []byte(`{"command":"ls"}`),
				ToolUseID: "toolu_perm",
			},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	env.getMainWorktree().SessionStore.Create(bgCtx, "sess", session.CreateSpec{})

	env.subscribeChatMessages("sess")
	env.sendMessage("sess", "run ls")
	// The request reaches the client as the call it holds back.
	item := env.awaitItem(projection.KindTool)
	if item.Tool.Status != projection.ItemAwaitingPermission || item.Tool.Permission == nil {
		t.Fatalf("tool item = %+v, want it awaiting its permission", item.Tool)
	}
	if item.Tool.Permission.RequestID != "req-123" {
		t.Errorf("expected request_id 'req-123', got %q", item.Tool.Permission.RequestID)
	}
	if item.Tool.ToolName != "Bash" {
		t.Errorf("expected tool_name 'Bash', got %q", item.Tool.ToolName)
	}
}

func TestHandler_AgentStartError(t *testing.T) {
	mock := &mockAgent{
		startErr: fmt.Errorf("failed to start agent"),
	}
	env := newTestEnv(t, mock)
	env.getMainWorktree().SessionStore.Create(bgCtx, "sess", session.CreateSpec{})

	env.subscribeChatMessages("sess")
	resp := env.call("chat.message", rpc.MessageParams{SessionID: "sess", Content: "hello"})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "failed to start agent") {
		t.Errorf("expected agent start error, got %+v", resp)
	}
}

func TestHandler_Interrupt(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.TextEvent{Content: "Response"},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	env.getMainWorktree().SessionStore.Create(bgCtx, "sess", session.CreateSpec{})

	env.subscribeChatMessages("sess")
	env.sendMessage("sess", "hello")
	env.awaitResponseComplete()

	sess := mock.sessionFor("sess")
	if sess == nil {
		t.Fatal("session should exist")
	}

	resp := env.call("chat.interrupt", rpc.InterruptParams{SessionID: "sess"})
	if resp.Error != nil {
		t.Errorf("unexpected error: %s", resp.Error.Message)
	}

	select {
	case <-sess.interruptCh:
	case <-time.After(opTimeout):
		t.Fatal("timeout waiting for interrupt")
	}
}

func TestHandler_Interrupt_InvalidSession(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("chat.interrupt", rpc.InterruptParams{SessionID: "non-existent"})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "session not found") {
		t.Errorf("expected session not found error, got %+v", resp)
	}
}

func TestHandler_NewSession_ResumeFalse(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.TextEvent{Content: "Response"},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "new-session", session.CreateSpec{})

	env.subscribeChatMessages("new-session")
	env.sendMessage("new-session", "hello")
	env.awaitResponseComplete()

	if starts := mock.starts(); len(starts) != 1 || starts[0].resume {
		t.Errorf("expected resume=false, got %+v", starts)
	}

	sess, _, _ := store.Get("new-session")
	if !sess.Activated {
		t.Error("expected session to be activated")
	}
}

// TestHandler_FailedFirstTurn_KeepsAgentTypeSwitchable covers the escape hatch a
// session needs when its very first turn fails before the agent says anything.
// Nothing was started, so the session must not be treated as started: the user
// can still move it to another agent instead of being stuck retrying the one
// whose login expired.
func TestHandler_FailedFirstTurn_KeepsAgentTypeSwitchable(t *testing.T) {
	mock := &mockAgent{
		// What Claude emits for a first message it cannot deliver, measured on
		// 2.1.259 against an endpoint answering 401: retry banners (system events),
		// the CLI's own account of the failure, then a result flagged as an error
		// (subtype "success", is_error set — the flag is what counts). The account
		// comes over the wire as an assistant message and only reaches this layer
		// as a warning because the Claude parser keeps synthetic messages off the
		// text path — read as agent output it would start the session and take the
		// escape hatch away in precisely this scenario.
		events: []agent.AgentEvent{
			agent.SystemEvent{Content: `{"subtype":"api_retry"}`},
			agent.WarningEvent{
				Message: "Invalid API key \u00b7 Fix external API key",
				Code:    "authentication_failed",
			},
			agent.ErrorEvent{Error: "Invalid API key \u00b7 Fix external API key"},
		},
	}
	env := newTestEnv(t, mock)
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "failed-session", session.CreateSpec{AgentType: session.AgentTypeClaude})

	env.subscribeChatMessages("failed-session")
	env.sendMessage("failed-session", "hello")
	env.awaitResponseComplete()

	sess, _, _ := store.Get("failed-session")
	if sess.Activated {
		t.Error("expected session to stay unactivated after a turn with no agent output")
	}

	resp := env.call("session.set_agent_type", rpc.SessionSetAgentTypeParams{
		SessionID: "failed-session",
		AgentType: session.AgentTypeCodex,
	})
	if resp.Error != nil {
		t.Errorf("expected agent type change to be allowed, got %s", resp.Error.Message)
	}

	// The failed turn's process can still be alive — Codex's app-server outlives
	// a turn it could not run. Reusing it would send the next message to the
	// agent the user just switched away from.
	if env.getMainWorktree().ProcessManager.HasProcess("failed-session") {
		t.Error("expected the old agent's process to be closed by the switch")
	}
}

// TestHandler_SessionWithAgentOutput_LocksAgentType is the other half: once the
// agent has actually produced output there is a conversation on the agent's side,
// and switching backends would silently abandon it.
func TestHandler_SessionWithAgentOutput_LocksAgentType(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.TextEvent{Content: "Response"},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "started-session", session.CreateSpec{AgentType: session.AgentTypeClaude})

	env.subscribeChatMessages("started-session")
	env.sendMessage("started-session", "hello")
	env.awaitResponseComplete()

	resp := env.call("session.set_agent_type", rpc.SessionSetAgentTypeParams{
		SessionID: "started-session",
		AgentType: session.AgentTypeCodex,
	})
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "cannot change agent type after session has started") {
		t.Errorf("expected rejection for a session the agent has answered in, got %+v", resp)
	}
}

func TestHandler_ActivatedSession_ResumeTrue(t *testing.T) {
	mock := &mockAgent{
		events: []agent.AgentEvent{
			agent.TextEvent{Content: "Response"},
			agent.DoneEvent{},
		},
	}
	env := newTestEnv(t, mock)
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "activated-session", session.CreateSpec{})
	store.Activate(bgCtx, "activated-session")

	env.subscribeChatMessages("activated-session")
	env.sendMessage("activated-session", "hello")
	env.awaitResponseComplete()

	if starts := mock.starts(); len(starts) != 1 || !starts[0].resume {
		t.Errorf("expected resume=true, got %+v", starts)
	}
}

func TestHandler_UnknownMethod(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("unknown_method", nil)

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "method not found") {
		t.Errorf("expected method not found error, got %+v", resp)
	}
}

func TestHandler_Message_SessionNotInStore(t *testing.T) {
	mock := &mockAgent{}
	env := newTestEnv(t, mock)

	// Try to send message to non-existent session
	resp := env.call("chat.message", rpc.MessageParams{SessionID: "non-existent-session", Content: "hello"})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "session not found") {
		t.Errorf("expected session not found error, got %+v", resp)
	}
}

// Session management tests

func TestHandler_SessionListSubscribe(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "session-1", session.CreateSpec{})
	store.Create(bgCtx, "session-2", session.CreateSpec{})

	resp := env.call("session.list.subscribe", rpc.SubscribeParams{ID: "client-1"})

	if resp.Error != nil {
		t.Errorf("unexpected error: %s", resp.Error.Message)
	}

	var result struct {
		Sessions []session.SessionMeta `json:"sessions"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	if len(result.Sessions) != 2 {
		t.Errorf("expected 2 sessions, got %d", len(result.Sessions))
	}
}

// The session list answers "which of these belong to work" itself, from the
// relation stored on the work item. A client used to need the whole work list
// to know, which made the sidebar wrong for as long as that list was
// incomplete — and a paged work list is never complete.
func TestHandler_SessionListSubscribe_RowsCarryTheirWorkID(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	env.getMainWorktree().SessionStore.Create(bgCtx, "plain-chat", session.CreateSpec{})
	_, workSessionID := startWorkWaiting(t, env, work.WaitNone)

	resp := env.call("session.list.subscribe", rpc.SessionListSubscribeParams{ID: "client-1"})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.SessionListSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	byID := map[string]string{}
	for _, item := range result.Sessions {
		byID[item.ID] = item.WorkID
	}
	if byID[workSessionID] == "" {
		t.Errorf("the work's session carries no work id: %+v", result.Sessions)
	}
	if byID["plain-chat"] != "" {
		t.Errorf("a plain chat session carries work id %q", byID["plain-chat"])
	}
}

func TestHandler_SessionListSubscribe_ExcludeWorkSessions(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	env.getMainWorktree().SessionStore.Create(bgCtx, "plain-chat", session.CreateSpec{})
	_, workSessionID := startWorkWaiting(t, env, work.WaitNone)

	resp := env.call("session.list.subscribe", rpc.SessionListSubscribeParams{
		ID:                  "client-1",
		ExcludeWorkSessions: true,
	})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.SessionListSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	if len(result.Sessions) != 1 || result.Sessions[0].ID != "plain-chat" {
		t.Errorf("expected only the plain chat session, got %+v", result.Sessions)
	}
	for _, item := range result.Sessions {
		if item.ID == workSessionID {
			t.Errorf("the work's session survived the filter")
		}
	}
}

func TestHandler_SessionDetailSubscribe(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "session-1", session.CreateSpec{})

	resp := env.call("session.detail.subscribe", rpc.SessionDetailSubscribeParams{ID: "client-1", SessionID: "session-1"})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.SessionDetailSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}
	if result.Session.ID != "session-1" {
		t.Errorf("session = %+v, want session-1", result.Session)
	}

	// The id the client sent is the one the subscription answers to, with nothing
	// in the reply to learn it from.
	if resp := env.call("session.detail.unsubscribe", unsubscribeParams{ID: "client-1"}); resp.Error != nil {
		t.Errorf("unsubscribe failed: %s", resp.Error.Message)
	}
}

// The session a client has open says which work item it runs — the same fact the
// row carries, for the session whose row the sidebar filter is hiding.
func TestHandler_SessionDetailSubscribe_CarriesTheWorkID(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	env.getMainWorktree().SessionStore.Create(bgCtx, "plain-chat", session.CreateSpec{})
	workID, workSessionID := startWorkWaiting(t, env, work.WaitNone)

	resp := env.call("session.detail.subscribe", rpc.SessionDetailSubscribeParams{ID: "client-1", SessionID: workSessionID})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	var result rpc.SessionDetailSubscribeResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}
	if result.Session.WorkID != workID {
		t.Errorf("work session's detail work_id = %q, want %q", result.Session.WorkID, workID)
	}

	resp = env.call("session.detail.subscribe", rpc.SessionDetailSubscribeParams{ID: "client-2", SessionID: "plain-chat"})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	// A fresh value, because work_id is omitted rather than sent empty: decoding
	// over the previous reply would leave the work session's id standing.
	var plain rpc.SessionDetailSubscribeResult
	if err := json.Unmarshal(resp.Result, &plain); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}
	if plain.Session.WorkID != "" {
		t.Errorf("plain chat session's detail carries work_id %q, want none", plain.Session.WorkID)
	}
}

func TestHandler_SessionDetailSubscribe_UnknownSession(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("session.detail.subscribe", rpc.SessionDetailSubscribeParams{ID: "client-1", SessionID: "nope"})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "session not found") {
		t.Errorf("expected session not found error, got %+v", resp)
	}
}

func TestHandler_SessionCreate(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	row, created := env.createSession()

	// The row is what the client draws the new session with, so it is checked as
	// the reply rather than through the store.
	if row.ID == "" {
		t.Error("expected non-empty session ID")
	}
	if row.Title != "New Chat" {
		t.Errorf("expected title 'New Chat', got %q", row.Title)
	}
	if row.Turn.Phase != session.PhaseIdle {
		t.Errorf("turn phase = %q, want idle for a session with no process yet", row.Turn.Phase)
	}
	// Asserted on the stored session: a row carries no activated flag, so the
	// same check against the reply would read false for a session that had been
	// activated and prove nothing.
	if created.Activated {
		t.Error("expected activated=false for new session")
	}
}

// A create that fails on disk (full disk, unwritable .pockode) used to reply
// with a bare "failed to create session" and log nothing, leaving the failure
// without a trace on either side of the connection.
func TestHandler_SessionCreate_ReportsUnderlyingCause(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	// A read-only sessions dir stands in for any I/O failure the store hits.
	unwritabletest.Make(t, filepath.Join(env.dataDir, "sessions"))

	resp := env.call("session.create", nil)

	if resp.Error == nil {
		t.Fatal("expected an error when the sessions dir is not writable")
	}
	if !strings.Contains(resp.Error.Message, "failed to create session") {
		t.Errorf("expected the message to say what failed, got %q", resp.Error.Message)
	}
	if !strings.Contains(resp.Error.Message, "permission denied") {
		t.Errorf("expected the message to carry the underlying cause, got %q", resp.Error.Message)
	}
}

func TestHandler_SessionDelete(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	sess, _ := store.Create(bgCtx, "to-delete", session.CreateSpec{})

	resp := env.call("session.delete", rpc.SessionDeleteParams{SessionID: sess.ID})

	if resp.Error != nil {
		t.Errorf("unexpected error: %s", resp.Error.Message)
	}

	sessions, _ := store.List()
	if len(sessions) != 0 {
		t.Errorf("expected 0 sessions after delete, got %d", len(sessions))
	}
}

func TestHandler_SessionDelete_ClosesProcess(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	wt := env.getMainWorktree()
	sess, _ := wt.SessionStore.Create(bgCtx, "to-delete-with-process", session.CreateSpec{})
	env.sendMessage(sess.ID, "hello")

	if !wt.ProcessManager.HasProcess(sess.ID) {
		t.Fatal("expected process to be running after message")
	}

	resp := env.call("session.delete", rpc.SessionDeleteParams{SessionID: sess.ID})

	if resp.Error != nil {
		t.Errorf("unexpected error: %s", resp.Error.Message)
	}
	if wt.ProcessManager.HasProcess(sess.ID) {
		t.Error("expected process to be closed after session delete")
	}
}

func TestHandler_SessionUpdateTitle(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	sess, _ := store.Create(bgCtx, "to-update", session.CreateSpec{})

	resp := env.call("session.update_title", rpc.SessionUpdateTitleParams{
		SessionID: sess.ID,
		Title:     "New Title",
	})

	if resp.Error != nil {
		t.Errorf("unexpected error: %s", resp.Error.Message)
	}

	updated, _, _ := store.Get(sess.ID)
	if updated.Title != "New Title" {
		t.Errorf("expected title 'New Title', got %q", updated.Title)
	}
}

func TestHandler_SessionUpdateTitle_EmptyTitle(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	sess, _ := env.getMainWorktree().SessionStore.Create(bgCtx, "to-update", session.CreateSpec{})

	resp := env.call("session.update_title", rpc.SessionUpdateTitleParams{
		SessionID: sess.ID,
		Title:     "",
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "title required") {
		t.Errorf("expected title required error, got %+v", resp)
	}
}

func TestHandler_SessionUpdateTitle_NotFound(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("session.update_title", rpc.SessionUpdateTitleParams{
		SessionID: "non-existent",
		Title:     "Title",
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "session not found") {
		t.Errorf("expected session not found error, got %+v", resp)
	}
}

func TestHandler_SessionSetAgentType(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	sess, _ := store.Create(bgCtx, "sess", session.CreateSpec{AgentType: session.AgentTypeClaude})

	resp := env.call("session.set_agent_type", rpc.SessionSetAgentTypeParams{
		SessionID: sess.ID,
		AgentType: session.AgentTypeCodex,
	})

	if resp.Error != nil {
		t.Errorf("unexpected error: %s", resp.Error.Message)
	}

	updated, _, _ := store.Get(sess.ID)
	if updated.AgentType != session.AgentTypeCodex {
		t.Errorf("expected agent type 'codex', got %q", updated.AgentType)
	}
}

func TestHandler_SessionSetAgentType_ActivatedSession(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "activated", session.CreateSpec{AgentType: session.AgentTypeClaude})
	store.Activate(bgCtx, "activated")

	resp := env.call("session.set_agent_type", rpc.SessionSetAgentTypeParams{
		SessionID: "activated",
		AgentType: session.AgentTypeCodex,
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "cannot change agent type after session has started") {
		t.Errorf("expected rejection for activated session, got %+v", resp)
	}
}

func TestHandler_SessionSetAgentType_NotFound(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("session.set_agent_type", rpc.SessionSetAgentTypeParams{
		SessionID: "non-existent",
		AgentType: session.AgentTypeClaude,
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "session not found") {
		t.Errorf("expected session not found error, got %+v", resp)
	}
}

// TestHandler_SessionFork covers the wiring: a fork asked for over the wire comes
// back as a session of its own, carrying the anchored conversation and pointing at
// the session it came from.
func TestHandler_SessionFork(t *testing.T) {
	env := newForkableTestEnv(t)
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "source", session.CreateSpec{AgentType: session.AgentTypeClaude, Mode: session.ModeYolo})
	store.Update(bgCtx, "source", "Fix the parser")
	store.AppendToHistory(bgCtx, "source", agent.MessageRecord{Content: "keep me"}, session.HistoryTurn{})
	anchor, _ := store.AppendToHistory(bgCtx, "source", agent.TextRecord{Content: "keep me too"}, session.HistoryTurn{})
	store.AppendToHistory(bgCtx, "source", agent.TextRecord{Content: "drop me"}, session.HistoryTurn{})

	resp := env.call("session.fork", rpc.SessionForkParams{SessionID: "source", AnchorSeq: anchor})
	if resp.Error != nil {
		t.Fatalf("fork failed: %s", resp.Error.Message)
	}

	var forked rpc.SessionListItem
	if err := json.Unmarshal(resp.Result, &forked); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	if forked.ID == "source" || forked.ID == "" {
		t.Fatalf("forked session ID = %q, want a new one", forked.ID)
	}
	if forked.Title != "Fix the parser" {
		t.Errorf("title = %q, want the source's", forked.Title)
	}
	if forked.ForkedFrom == nil || forked.ForkedFrom.SessionID != "source" {
		t.Errorf("forkedFrom = %+v, want the source", forked.ForkedFrom)
	}
	// The settings the fork inherited are checked in the store: the reply is a
	// list row now, and a row carries no settings (rpc.SessionListItem).
	forkedMeta, found, err := store.Get(forked.ID)
	if err != nil || !found {
		t.Fatalf("forked session %q not in the store (found=%v, err=%v)", forked.ID, found, err)
	}
	if forkedMeta.Mode != session.ModeYolo {
		t.Errorf("mode = %q, want the source's %q", forkedMeta.Mode, session.ModeYolo)
	}

	history, err := store.GetHistory(bgCtx, forked.ID)
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	// The conversation through the anchored record, cut inside the turn the
	// message opened, so followed by that turn's end; then the warning that
	// this agent brought no context with it — the mock answers carried == false.
	if len(history) != 4 {
		t.Fatalf("forked history has %d records, want 4: %s", len(history), history)
	}
	if !strings.Contains(string(history[0]), "keep me") ||
		!strings.Contains(string(history[1]), "keep me too") {
		t.Errorf("forked history = %s, want the conversation through the anchor", history)
	}
}

// TestHandler_SessionFork_NoHistoryBeforeAnchor: a fork anchored on the first
// thing said in the session returns to before there was a conversation, and an
// empty session is not a branch of one. The refusal has to reach the client as a
// bad request with its own wording, since the sheet shows it to the user.
func TestHandler_SessionFork_NoHistoryBeforeAnchor(t *testing.T) {
	env := newForkableTestEnv(t)
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "source", session.CreateSpec{AgentType: session.AgentTypeClaude, Mode: session.ModeYolo})
	anchor, _ := store.AppendToHistory(bgCtx, "source", agent.MessageRecord{Content: "the first thing"}, session.HistoryTurn{})

	resp := env.call("session.fork", rpc.SessionForkParams{SessionID: "source", AnchorSeq: anchor})
	if resp.Error == nil {
		t.Fatalf("fork succeeded with nothing to keep: %s", resp.Result)
	}
	if resp.Error.Code != jsonrpc2.CodeInvalidParams {
		t.Errorf("error code = %d, want invalid params", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, "no conversation before this message") {
		t.Errorf("error = %q, want it to say what was wrong", resp.Error.Message)
	}
}

// TestHandler_SessionFork_AnchorOutOfRange: the reply has to say what was wrong
// with the request, since the sheet shows the server's message to the user.
func TestHandler_SessionFork_AnchorOutOfRange(t *testing.T) {
	env := newForkableTestEnv(t)
	env.getMainWorktree().SessionStore.Create(bgCtx, "source", session.CreateSpec{AgentType: session.AgentTypeClaude})

	resp := env.call("session.fork", rpc.SessionForkParams{SessionID: "source", AnchorSeq: 7})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "outside the session's history") {
		t.Errorf("expected an out-of-range error, got %+v", resp)
	}
}

// TestHandler_SessionFork_AgentCannotFork: the method refuses a fork its agent
// cannot follow, with InvalidParams rather than an internal error — nothing
// failed, the request asked for something this agent does not do — and a message
// the sheet can show as-is.
func TestHandler_SessionFork_AgentCannotFork(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	store.Create(bgCtx, "source", session.CreateSpec{AgentType: session.AgentTypeClaude, Mode: session.ModeYolo})
	anchor, _ := store.AppendToHistory(bgCtx, "source", agent.MessageRecord{Content: "keep me"}, session.HistoryTurn{})

	resp := env.call("session.fork", rpc.SessionForkParams{SessionID: "source", AnchorSeq: anchor})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "does not support forking") {
		t.Fatalf("expected a refusal naming the missing capability, got %+v", resp)
	}
	if resp.Error.Code != jsonrpc2.CodeInvalidParams {
		t.Errorf("error code = %d, want InvalidParams (%d)", resp.Error.Code, jsonrpc2.CodeInvalidParams)
	}

	sessions, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(sessions) != 1 {
		t.Errorf("sessions = %+v, want only the source", sessions)
	}
}

// TestHandler_AgentList: the frontend decides what to offer from this table, so
// every registered agent has to appear in it with a declaration it can read.
func TestHandler_AgentList(t *testing.T) {
	env := newForkableTestEnv(t)

	resp := env.call("agent.list", struct{}{})
	if resp.Error != nil {
		t.Fatalf("agent.list failed: %s", resp.Error.Message)
	}

	var result rpc.AgentListResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}
	if len(result.Agents) != 1 {
		t.Fatalf("agents = %+v, want the one registered agent", result.Agents)
	}
	if result.Agents[0].Type != session.AgentTypeClaude {
		t.Errorf("agent type = %q, want the registered one", result.Agents[0].Type)
	}
	if result.Agents[0].ForkSupport != agent.ForkFromAnyMessage {
		t.Errorf("forkSupport = %q, want the agent's own declaration", result.Agents[0].ForkSupport)
	}
}

func TestHandler_SessionSetModel(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	sess, _ := store.Create(bgCtx, "sess", session.CreateSpec{AgentType: session.AgentTypeClaude})
	model := session.ModelsForAgent(session.AgentTypeClaude)[0].ID

	resp := env.call("session.set_model", rpc.SessionSetModelParams{
		SessionID: sess.ID,
		Model:     model,
	})

	if resp.Error != nil {
		t.Errorf("unexpected error: %s", resp.Error.Message)
	}

	updated, _, _ := store.Get(sess.ID)
	if updated.Model != model {
		t.Errorf("expected model %q, got %q", model, updated.Model)
	}
}

func TestHandler_SessionSetModel_ForeignAgentModel(t *testing.T) {
	// The lists are per agent; accepting another agent's model would only
	// surface later, as a CLI that refuses to start.
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	sess, _ := store.Create(bgCtx, "sess", session.CreateSpec{AgentType: session.AgentTypeClaude})

	resp := env.call("session.set_model", rpc.SessionSetModelParams{
		SessionID: sess.ID,
		Model:     session.ModelsForAgent(session.AgentTypeCodex)[0].ID,
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "model not available") {
		t.Errorf("expected rejection of the other agent's model, got %+v", resp)
	}

	updated, _, _ := store.Get(sess.ID)
	if updated.Model != "" {
		t.Errorf("expected model to stay unset, got %q", updated.Model)
	}
}

// The whole reason set_model writes to the store before closing the process:
// a model the session's agent cannot run is an invalid request, and an invalid
// request must not cost the user the CLI they have running.
func TestHandler_SessionSetModel_RefusalSparesTheProcess(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	wt := env.getMainWorktree()
	sess, _ := wt.SessionStore.Create(bgCtx, "sess", session.CreateSpec{AgentType: session.AgentTypeClaude})
	env.sendMessage(sess.ID, "hello")

	if !wt.ProcessManager.HasProcess(sess.ID) {
		t.Fatal("expected process to be running after message")
	}

	resp := env.call("session.set_model", rpc.SessionSetModelParams{
		SessionID: sess.ID,
		Model:     session.ModelsForAgent(session.AgentTypeCodex)[0].ID,
	})

	if resp.Error == nil {
		t.Fatal("expected the other agent's model to be refused")
	}
	if !wt.ProcessManager.HasProcess(sess.ID) {
		t.Error("a refused model must not close the running process")
	}
}

// An accepted model does close it: the CLI is told which model to use only at
// launch, so the choice takes effect on the next one.
func TestHandler_SessionSetModel_ClosesProcess(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	wt := env.getMainWorktree()
	sess, _ := wt.SessionStore.Create(bgCtx, "sess", session.CreateSpec{AgentType: session.AgentTypeClaude})
	env.sendMessage(sess.ID, "hello")

	if !wt.ProcessManager.HasProcess(sess.ID) {
		t.Fatal("expected process to be running after message")
	}

	resp := env.call("session.set_model", rpc.SessionSetModelParams{
		SessionID: sess.ID,
		Model:     session.ModelsForAgent(session.AgentTypeClaude)[0].ID,
	})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	if wt.ProcessManager.HasProcess(sess.ID) {
		t.Error("expected process to be closed so the next launch uses the new model")
	}
}

func TestHandler_SessionSetModel_NotFound(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("session.set_model", rpc.SessionSetModelParams{
		SessionID: "non-existent",
		Model:     "",
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "session not found") {
		t.Errorf("expected session not found error, got %+v", resp)
	}
}

func TestHandler_SessionModels(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("session.models", nil)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.SessionModelsResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	for _, agentType := range []session.AgentType{session.AgentTypeClaude, session.AgentTypeCodex} {
		if len(result.Models[agentType]) == 0 {
			t.Errorf("expected models for %q", agentType)
		}
	}
}

func TestHandler_ChatMessagesSubscribe_History(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	sess, _ := store.Create(bgCtx, "with-history", session.CreateSpec{})
	store.AppendToHistory(bgCtx, sess.ID, agent.MessageRecord{Content: "hello"}, session.HistoryTurn{})

	result := env.subscribeChatMessages(sess.ID)

	items := itemsOf(*result.Page)
	if len(items) != 1 || items[0].Message == nil || items[0].Message.Content != "hello" {
		t.Errorf("transcript = %+v, want the one message", items)
	}
}

// File/Git RPC tests

// newWorkDirTestEnv is a convenience wrapper for tests that need a specific workDir.
func newWorkDirTestEnv(t *testing.T, workDir string) *testEnv {
	return newTestEnvWithWorkDir(t, &mockAgent{}, workDir)
}

func TestHandler_FileGet_ListRootDir(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.WriteFile(filepath.Join(workDir, "file.txt"), []byte("hello"), 0644)
	os.Mkdir(filepath.Join(workDir, "subdir"), 0755)

	resp := env.call("file.get", rpc.FileGetParams{Path: ""})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.FileGetResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	if result.Type != "directory" {
		t.Errorf("expected type 'directory', got %q", result.Type)
	}
	if len(result.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(result.Entries))
	}
	if result.Entries[0].Name != "subdir" {
		t.Errorf("expected first entry 'subdir', got %q", result.Entries[0].Name)
	}
	if result.Entries[1].Name != "file.txt" {
		t.Errorf("expected second entry 'file.txt', got %q", result.Entries[1].Name)
	}
}

func TestHandler_FileGet_ListSubDir(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.MkdirAll(filepath.Join(workDir, "src"), 0755)
	os.WriteFile(filepath.Join(workDir, "src", "main.go"), []byte("package main"), 0644)

	resp := env.call("file.get", rpc.FileGetParams{Path: "src"})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.FileGetResult
	json.Unmarshal(resp.Result, &result)

	if result.Type != "directory" {
		t.Errorf("expected type 'directory', got %q", result.Type)
	}
	if len(result.Entries) != 1 || result.Entries[0].Name != "main.go" {
		t.Errorf("expected main.go, got %+v", result.Entries)
	}
}

func TestHandler_FileGet_ReadFile(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.WriteFile(filepath.Join(workDir, "hello.txt"), []byte("world"), 0644)

	resp := env.call("file.get", rpc.FileGetParams{Path: "hello.txt"})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.FileGetResult
	json.Unmarshal(resp.Result, &result)

	if result.Type != "file" {
		t.Errorf("expected type 'file', got %q", result.Type)
	}
	if result.File == nil {
		t.Fatal("expected file content")
	}
	if result.File.Content != "world" {
		t.Errorf("expected content 'world', got %q", result.File.Content)
	}
	if result.File.Size != 5 || result.File.MIME == "" {
		t.Errorf("expected size and mime, got size %d mime %q", result.File.Size, result.File.MIME)
	}
}

func TestHandler_FileGet_BinaryFileReturnsMetadataOnly(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.WriteFile(filepath.Join(workDir, "app.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0644)

	resp := env.call("file.get", rpc.FileGetParams{Path: "app.wasm"})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.FileGetResult
	json.Unmarshal(resp.Result, &result)

	if result.File == nil {
		t.Fatal("expected file metadata")
	}
	if result.File.Encoding != contents.EncodingNone || result.File.Omitted != contents.OmitBinary {
		t.Errorf("got encoding %q omitted %q, want %q/%q",
			result.File.Encoding, result.File.Omitted, contents.EncodingNone, contents.OmitBinary)
	}
	if result.File.Content != "" {
		t.Errorf("expected no content, got %q", result.File.Content)
	}
	if result.File.MIME != "application/wasm" {
		t.Errorf("got mime %q, want application/wasm", result.File.MIME)
	}
}

func TestHandler_FileGet_NotFound(t *testing.T) {
	env := newWorkDirTestEnv(t, t.TempDir())

	resp := env.call("file.get", rpc.FileGetParams{Path: "nonexistent.txt"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "not found") {
		t.Errorf("expected 'not found' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileGet_InvalidPath(t *testing.T) {
	env := newWorkDirTestEnv(t, t.TempDir())

	resp := env.call("file.get", rpc.FileGetParams{Path: "../etc/passwd"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "invalid path") {
		t.Errorf("expected 'invalid path' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileWrite(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	testFile := filepath.Join(workDir, "test.txt")
	os.WriteFile(testFile, []byte("original"), 0644)

	resp := env.call("file.write", rpc.FileWriteParams{Path: "test.txt", Content: "updated"})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	content, _ := os.ReadFile(testFile)
	if string(content) != "updated" {
		t.Errorf("expected 'updated', got %q", string(content))
	}
}

func TestHandler_FileWrite_CreatesNewFile(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)

	resp := env.call("file.write", rpc.FileWriteParams{Path: "newfile.txt", Content: "new content"})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}

	content, err := os.ReadFile(filepath.Join(workDir, "newfile.txt"))
	if err != nil {
		t.Fatalf("failed to read created file: %v", err)
	}
	if string(content) != "new content" {
		t.Errorf("expected 'new content', got %q", string(content))
	}
}

func TestHandler_FileWrite_InvalidPath(t *testing.T) {
	env := newWorkDirTestEnv(t, t.TempDir())

	resp := env.call("file.write", rpc.FileWriteParams{Path: "../etc/passwd", Content: "test"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "invalid path") {
		t.Errorf("expected 'invalid path' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileCreate(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)

	if resp := env.call("file.create", rpc.FileCreateParams{Path: "docs/notes.md", Type: contents.TypeFile}); resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	if resp := env.call("file.create", rpc.FileCreateParams{Path: "pkg", Type: contents.TypeDir}); resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	info, err := os.Stat(filepath.Join(workDir, "docs/notes.md"))
	if err != nil {
		t.Fatalf("failed to stat created file: %v", err)
	}
	if info.IsDir() {
		t.Error("expected docs/notes.md to be a file")
	}

	info, err = os.Stat(filepath.Join(workDir, "pkg"))
	if err != nil {
		t.Fatalf("failed to stat created directory: %v", err)
	}
	if !info.IsDir() {
		t.Error("expected pkg to be a directory")
	}
}

func TestHandler_FileCreate_Exists(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.WriteFile(filepath.Join(workDir, "taken.txt"), []byte("content"), 0644)

	resp := env.call("file.create", rpc.FileCreateParams{Path: "taken.txt", Type: contents.TypeFile})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "already exists") {
		t.Errorf("expected 'already exists' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileCreate_InvalidPath(t *testing.T) {
	env := newWorkDirTestEnv(t, t.TempDir())

	resp := env.call("file.create", rpc.FileCreateParams{Path: "../escape", Type: contents.TypeDir})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "invalid path") {
		t.Errorf("expected 'invalid path' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileCreate_InvalidType(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)

	resp := env.call("file.create", rpc.FileCreateParams{Path: "thing", Type: "symlink"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "type must be") {
		t.Errorf("expected type error, got %q", resp.Error.Message)
	}
	if _, err := os.Stat(filepath.Join(workDir, "thing")); !os.IsNotExist(err) {
		t.Error("expected nothing to be created")
	}
}

func TestHandler_FileDelete(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	testFile := filepath.Join(workDir, "test.txt")
	os.WriteFile(testFile, []byte("content"), 0644)

	resp := env.call("file.delete", rpc.FileDeleteParams{Path: "test.txt"})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	if _, err := os.Stat(testFile); !os.IsNotExist(err) {
		t.Error("expected file to be deleted")
	}
}

func TestHandler_FileDelete_NotFound(t *testing.T) {
	env := newWorkDirTestEnv(t, t.TempDir())

	resp := env.call("file.delete", rpc.FileDeleteParams{Path: "nonexistent.txt"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "not found") {
		t.Errorf("expected 'not found' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileDelete_InvalidPath(t *testing.T) {
	env := newWorkDirTestEnv(t, t.TempDir())

	resp := env.call("file.delete", rpc.FileDeleteParams{Path: "../etc/passwd"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "invalid path") {
		t.Errorf("expected 'invalid path' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileDelete_Directory(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	subdir := filepath.Join(workDir, "subdir")
	os.Mkdir(subdir, 0755)
	os.WriteFile(filepath.Join(subdir, "file.txt"), []byte("content"), 0644)

	resp := env.call("file.delete", rpc.FileDeleteParams{Path: "subdir"})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}
	if _, err := os.Stat(subdir); !os.IsNotExist(err) {
		t.Error("directory should be deleted")
	}
}

func TestHandler_FileRename(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	if err := os.MkdirAll(filepath.Join(workDir, "docs"), 0755); err != nil {
		t.Fatalf("failed to create directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "docs/draft.md"), []byte("content"), 0644); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}

	resp := env.call("file.rename", rpc.FileRenameParams{Path: "docs/draft.md", NewName: "final.md"})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	if _, err := os.Stat(filepath.Join(workDir, "docs/final.md")); err != nil {
		t.Fatalf("failed to stat renamed file: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(workDir, "docs/draft.md")); !os.IsNotExist(err) {
		t.Error("the old name still exists")
	}
}

func TestHandler_FileRename_Exists(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.WriteFile(filepath.Join(workDir, "a.md"), []byte("source"), 0644)
	os.WriteFile(filepath.Join(workDir, "b.md"), []byte("keep me"), 0644)

	resp := env.call("file.rename", rpc.FileRenameParams{Path: "a.md", NewName: "b.md"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	// Same sentence file.create sends, so the client has one thing to match on.
	if !strings.Contains(resp.Error.Message, "already exists") {
		t.Errorf("expected 'already exists' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileRename_NotFound(t *testing.T) {
	env := newWorkDirTestEnv(t, t.TempDir())

	resp := env.call("file.rename", rpc.FileRenameParams{Path: "ghost.md", NewName: "real.md"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "not found") {
		t.Errorf("expected 'not found' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileRename_InvalidName(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.Mkdir(filepath.Join(workDir, "sub"), 0755)
	os.WriteFile(filepath.Join(workDir, "file.md"), []byte("content"), 0644)

	// A separator would make this a move, which file.rename does not do.
	resp := env.call("file.rename", rpc.FileRenameParams{Path: "file.md", NewName: "sub/file.md"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "invalid path") {
		t.Errorf("expected 'invalid path' error, got %q", resp.Error.Message)
	}
	if _, err := os.Stat(filepath.Join(workDir, "file.md")); err != nil {
		t.Errorf("source was moved away: %v", err)
	}
}

func TestHandler_FileRename_InvalidPath(t *testing.T) {
	env := newWorkDirTestEnv(t, t.TempDir())

	resp := env.call("file.rename", rpc.FileRenameParams{Path: "../etc/passwd", NewName: "mine"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "invalid path") {
		t.Errorf("expected 'invalid path' error, got %q", resp.Error.Message)
	}
}

func TestHandler_FileMove(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.MkdirAll(filepath.Join(workDir, "docs"), 0755)
	os.MkdirAll(filepath.Join(workDir, "archive"), 0755)
	os.WriteFile(filepath.Join(workDir, "docs/a.md"), []byte("content"), 0644)

	resp := env.call("file.move", rpc.FileMoveParams{Path: "docs/a.md", Destination: new("archive")})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	var result rpc.FileMoveResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if result.Path != "archive/a.md" {
		t.Errorf("path = %q, want %q", result.Path, "archive/a.md")
	}
	if _, err := os.Stat(filepath.Join(workDir, "archive/a.md")); err != nil {
		t.Fatalf("failed to stat moved file: %v", err)
	}
}

// "" is the work directory, so a missing destination must not decode as one.
func TestHandler_FileMove_RequiresDestination(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.MkdirAll(filepath.Join(workDir, "docs"), 0755)
	os.WriteFile(filepath.Join(workDir, "docs/a.md"), []byte("content"), 0644)

	resp := env.call("file.move", map[string]string{"path": "docs/a.md"})

	if resp.Error == nil || resp.Error.Code != jsonrpc2.CodeInvalidParams {
		t.Fatalf("got %+v, want an invalid-params error", resp.Error)
	}
	if _, err := os.Stat(filepath.Join(workDir, "docs/a.md")); err != nil {
		t.Errorf("the entry moved anyway: %v", err)
	}
}

// Every refusal carries its own data.reason, because the UI words each one
// differently and the message is prose the server may reword.
func TestHandler_FileMove_Refusals(t *testing.T) {
	workDir := t.TempDir()
	env := newWorkDirTestEnv(t, workDir)
	os.MkdirAll(filepath.Join(workDir, "docs/sub"), 0755)
	os.MkdirAll(filepath.Join(workDir, "archive"), 0755)
	os.WriteFile(filepath.Join(workDir, "docs/a.md"), []byte("source"), 0644)
	os.WriteFile(filepath.Join(workDir, "archive/a.md"), []byte("keep me"), 0644)

	tests := []struct {
		name        string
		params      rpc.FileMoveParams
		wantReason  string
		wantMessage string
	}{
		{"escaping path", rpc.FileMoveParams{Path: "../etc/passwd", Destination: new("docs")},
			rpc.FileMoveReasonInvalidPath, "invalid path"},
		{"escaping destination", rpc.FileMoveParams{Path: "docs/a.md", Destination: new("..")},
			rpc.FileMoveReasonInvalidPath, "invalid path"},
		{"missing source", rpc.FileMoveParams{Path: "ghost.md", Destination: new("docs")},
			rpc.FileMoveReasonNotFound, "not found: ghost.md"},
		{"missing destination", rpc.FileMoveParams{Path: "docs/a.md", Destination: new("nowhere")},
			rpc.FileMoveReasonDestinationNotFound, "destination not found: nowhere"},
		{"file as destination", rpc.FileMoveParams{Path: "archive/a.md", Destination: new("docs/a.md")},
			rpc.FileMoveReasonNotADirectory, "destination is not a directory: docs/a.md"},
		{"into its own subtree", rpc.FileMoveParams{Path: "docs", Destination: new("docs/sub")},
			rpc.FileMoveReasonIntoItself, "cannot move a directory into itself: docs into docs/sub"},
		{"taken name", rpc.FileMoveParams{Path: "docs/a.md", Destination: new("archive")},
			rpc.FileMoveReasonExists, "archive/a.md already exists"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := env.call("file.move", tt.params)

			if resp.Error == nil {
				t.Fatalf("expected an error reply, got result %s", resp.Result)
			}
			if resp.Error.Code != jsonrpc2.CodeInvalidParams {
				t.Errorf("code = %d, want %d", resp.Error.Code, jsonrpc2.CodeInvalidParams)
			}
			if resp.Error.Message != tt.wantMessage {
				t.Errorf("message = %q, want %q", resp.Error.Message, tt.wantMessage)
			}
			if resp.Error.Data == nil {
				t.Fatal("error carries no data; clients branch on data.reason")
			}
			var data rpc.FileMoveErrorData
			if err := json.Unmarshal(*resp.Error.Data, &data); err != nil {
				t.Fatalf("unmarshal error data: %v", err)
			}
			if data.Reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", data.Reason, tt.wantReason)
			}
		})
	}

	data, _ := os.ReadFile(filepath.Join(workDir, "archive/a.md"))
	if string(data) != "keep me" {
		t.Errorf("a refused move changed archive/a.md: %q", data)
	}
}

// Git RPC tests

func setupGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGitIn(t, dir, "init")
	runGitIn(t, dir, "config", "user.email", "test@test.com")
	runGitIn(t, dir, "config", "user.name", "Test")
	runGitIn(t, dir, "config", "commit.gpgsign", "false")
	runGitIn(t, dir, "config", "core.autocrlf", "false")
	return dir
}

func runGitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func TestHandler_GitStatus_Empty(t *testing.T) {
	dir := setupGitRepo(t)
	env := newWorkDirTestEnv(t, dir)

	resp := env.call("git.status", nil)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result git.GitStatus
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if len(result.Staged) != 0 || len(result.Unstaged) != 0 {
		t.Errorf("expected empty status, got staged=%d unstaged=%d", len(result.Staged), len(result.Unstaged))
	}
}

func TestHandler_GitStatus_UntrackedFile(t *testing.T) {
	dir := setupGitRepo(t)
	os.WriteFile(filepath.Join(dir, "test.txt"), []byte("hello"), 0644)
	env := newWorkDirTestEnv(t, dir)

	resp := env.call("git.status", nil)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result git.GitStatus
	json.Unmarshal(resp.Result, &result)

	if len(result.Unstaged) != 1 {
		t.Fatalf("expected 1 unstaged file, got %d", len(result.Unstaged))
	}
	if result.Unstaged[0].Path != "test.txt" {
		t.Errorf("expected 'test.txt', got %q", result.Unstaged[0].Path)
	}
}

func TestHandler_GitDiffSubscribe_Unstaged(t *testing.T) {
	dir := setupGitRepo(t)

	// Create and commit a file
	testFile := filepath.Join(dir, "test.txt")
	os.WriteFile(testFile, []byte("original"), 0644)
	runGitIn(t, dir, "add", "test.txt")
	runGitIn(t, dir, "commit", "-m", "initial")

	// Modify the file (unstaged change)
	os.WriteFile(testFile, []byte("modified"), 0644)

	env := newWorkDirTestEnv(t, dir)
	resp := env.call("git.diff.subscribe", rpc.GitDiffSubscribeParams{ID: "client-1", Path: "test.txt", Staged: false})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result git.DiffResult
	json.Unmarshal(resp.Result, &result)

	if result.OldContent != "original" {
		t.Errorf("expected old content 'original', got %q", result.OldContent)
	}
	if result.NewContent != "modified" {
		t.Errorf("expected new content 'modified', got %q", result.NewContent)
	}
}

func TestHandler_GitDiffSubscribe_Staged(t *testing.T) {
	dir := setupGitRepo(t)

	// Create and commit a file
	testFile := filepath.Join(dir, "test.txt")
	os.WriteFile(testFile, []byte("original"), 0644)
	runGitIn(t, dir, "add", "test.txt")
	runGitIn(t, dir, "commit", "-m", "initial")

	// Stage a change
	os.WriteFile(testFile, []byte("staged change"), 0644)
	runGitIn(t, dir, "add", "test.txt")

	env := newWorkDirTestEnv(t, dir)
	resp := env.call("git.diff.subscribe", rpc.GitDiffSubscribeParams{ID: "client-1", Path: "test.txt", Staged: true})

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result git.DiffResult
	json.Unmarshal(resp.Result, &result)

	if result.OldContent != "original" {
		t.Errorf("expected old content 'original', got %q", result.OldContent)
	}
	if result.NewContent != "staged change" {
		t.Errorf("expected new content 'staged change', got %q", result.NewContent)
	}
}

func TestHandler_GitDiffSubscribe_TooLarge(t *testing.T) {
	dir := setupGitRepo(t)
	big := strings.Repeat("a", contents.MaxFileSize+1)
	os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big), 0644)

	env := newWorkDirTestEnv(t, dir)
	resp := env.call("git.diff.subscribe", rpc.GitDiffSubscribeParams{ID: "client-1", Path: "big.txt"})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result map[string]any
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"diff":        "",
		"old_content": "",
		"new_content": "",
		"omitted":     "too_large",
		"size":        float64(len(big)),
		"mime":        "text/plain; charset=utf-8",
		"limit":       float64(contents.MaxFileSize),
	}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("got %v, want %v", result, want)
	}
}

func TestHandler_GitDiffSubscribe_PathRequired(t *testing.T) {
	dir := setupGitRepo(t)
	env := newWorkDirTestEnv(t, dir)

	resp := env.call("git.diff.subscribe", rpc.GitDiffSubscribeParams{ID: "client-1", Path: "", Staged: false})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "path required") {
		t.Errorf("expected 'path required' error, got %q", resp.Error.Message)
	}
}

func TestHandler_GitDiffSubscribe_InvalidPath(t *testing.T) {
	dir := setupGitRepo(t)
	env := newWorkDirTestEnv(t, dir)

	resp := env.call("git.diff.subscribe", rpc.GitDiffSubscribeParams{ID: "client-1", Path: "../etc/passwd", Staged: false})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "invalid path") {
		t.Errorf("expected 'invalid path' error, got %q", resp.Error.Message)
	}
}

// Worktree RPC tests
// Unit tests for worktree logic are in worktree/registry_test.go.
// These integration tests verify RPC layer behavior only.

func TestHandler_WorktreeList(t *testing.T) {
	t.Run("non-git repo returns main only", func(t *testing.T) {
		env := newTestEnv(t, &mockAgent{})

		resp := env.call("worktree.list", nil)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %s", resp.Error.Message)
		}

		var result rpc.WorktreeListResult
		json.Unmarshal(resp.Result, &result)

		if len(result.Worktrees) != 1 || !result.Worktrees[0].IsMain {
			t.Errorf("expected single main worktree, got %+v", result.Worktrees)
		}
	})

	t.Run("git repo includes main", func(t *testing.T) {
		dir := setupGitRepo(t)
		env := newWorkDirTestEnv(t, dir)

		resp := env.call("worktree.list", nil)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %s", resp.Error.Message)
		}

		var result rpc.WorktreeListResult
		json.Unmarshal(resp.Result, &result)

		var hasMain bool
		for _, wt := range result.Worktrees {
			if wt.IsMain {
				hasMain = true
				break
			}
		}
		if !hasMain {
			t.Error("expected main worktree in list")
		}
	})
}

func TestHandler_WorktreeCreate_Validation(t *testing.T) {
	dir := setupGitRepo(t)
	env := newWorkDirTestEnv(t, dir)

	resp := env.call("worktree.create", rpc.WorktreeCreateParams{Name: "", Branch: "branch"})
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "name required") {
		t.Errorf("expected 'name required' error, got %+v", resp)
	}

	resp = env.call("worktree.create", rpc.WorktreeCreateParams{Name: "test", Branch: ""})
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "branch required") {
		t.Errorf("expected 'branch required' error, got %+v", resp)
	}
}

func TestHandler_WorktreeCreateAndDelete_E2E(t *testing.T) {
	dir := setupGitRepo(t)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test"), 0644)
	runGitIn(t, dir, "add", ".")
	runGitIn(t, dir, "commit", "-m", "initial")

	env := newWorkDirTestEnv(t, dir)

	// Create
	createResp := env.call("worktree.create", rpc.WorktreeCreateParams{
		Name:   "feature",
		Branch: "feature-branch",
	})
	if createResp.Error != nil {
		t.Fatalf("create failed: %s", createResp.Error.Message)
	}

	var createResult rpc.WorktreeCreateResult
	json.Unmarshal(createResp.Result, &createResult)
	if createResult.Worktree.Name != "feature" {
		t.Errorf("expected name 'feature', got %q", createResult.Worktree.Name)
	}

	// Verify in list
	listResp := env.call("worktree.list", nil)
	var listResult rpc.WorktreeListResult
	json.Unmarshal(listResp.Result, &listResult)

	var found bool
	for _, wt := range listResult.Worktrees {
		if wt.Name == "feature" {
			found = true
			break
		}
	}
	if !found {
		t.Error("created worktree not found in list")
	}

	// Delete
	deleteResp := env.call("worktree.delete", rpc.WorktreeDeleteParams{Name: "feature"})
	if deleteResp.Error != nil {
		t.Fatalf("delete failed: %s", deleteResp.Error.Message)
	}

	// Verify removed from list
	listResp = env.call("worktree.list", nil)
	json.Unmarshal(listResp.Result, &listResult)
	for _, wt := range listResult.Worktrees {
		if wt.Name == "feature" {
			t.Error("deleted worktree still in list")
		}
	}
}

func TestHandler_WorktreeSwitch(t *testing.T) {
	dir := setupGitRepo(t)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test"), 0644)
	runGitIn(t, dir, "add", ".")
	runGitIn(t, dir, "commit", "-m", "initial")

	env := newWorkDirTestEnv(t, dir)

	// Create a worktree to switch to
	createResp := env.call("worktree.create", rpc.WorktreeCreateParams{
		Name:   "feature",
		Branch: "feature-branch",
	})
	if createResp.Error != nil {
		t.Fatalf("create failed: %s", createResp.Error.Message)
	}

	// Switch to the new worktree
	switchResp := env.call("worktree.switch", rpc.WorktreeSwitchParams{Name: "feature"})
	if switchResp.Error != nil {
		t.Fatalf("switch failed: %s", switchResp.Error.Message)
	}

	var switchResult rpc.WorktreeSwitchResult
	json.Unmarshal(switchResp.Result, &switchResult)

	if switchResult.WorktreeName != "feature" {
		t.Errorf("expected worktree_name 'feature', got %q", switchResult.WorktreeName)
	}
	if !strings.Contains(switchResult.WorkDir, "feature") {
		t.Errorf("expected work_dir to contain 'feature', got %q", switchResult.WorkDir)
	}

	// Switch back to main (empty name)
	switchResp = env.call("worktree.switch", rpc.WorktreeSwitchParams{Name: ""})
	if switchResp.Error != nil {
		t.Fatalf("switch to main failed: %s", switchResp.Error.Message)
	}

	json.Unmarshal(switchResp.Result, &switchResult)
	if switchResult.WorktreeName != "" {
		t.Errorf("expected empty worktree_name for main, got %q", switchResult.WorktreeName)
	}
}

func TestHandler_WorktreeSwitch_SameWorktree(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	// Switch to main (already on main) - should be no-op
	resp := env.call("worktree.switch", rpc.WorktreeSwitchParams{Name: ""})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.WorktreeSwitchResult
	json.Unmarshal(resp.Result, &result)

	// Should return current worktree info without error
	if result.WorkDir == "" {
		t.Error("expected non-empty work_dir")
	}
}

func TestHandler_WorktreeSwitch_NotFound(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("worktree.switch", rpc.WorktreeSwitchParams{Name: "nonexistent"})

	if resp.Error == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(resp.Error.Message, "worktree not found") {
		t.Errorf("expected 'worktree not found' error, got %q", resp.Error.Message)
	}
}

func TestHandler_MissingParams(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	// Send request without params field
	data := []byte(`{"jsonrpc":"2.0","id":999,"method":"session.delete"}`)
	ctx, cancel := env.opCtx()
	defer cancel()
	if err := env.conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("failed to send: %v", err)
	}

	var resp rpcResponse
	json.Unmarshal(env.read(), &resp)

	if resp.Error == nil {
		t.Fatal("expected error for missing params")
	}
	if !strings.Contains(resp.Error.Message, "invalid params") {
		t.Errorf("expected 'invalid params' error, got %q", resp.Error.Message)
	}
}

// effortOnlyOnCodex returns an effort level codex offers and claude does not.
func effortOnlyOnCodex(t *testing.T) string {
	t.Helper()
	for _, e := range session.EffortsForAgent(session.AgentTypeCodex) {
		if !session.IsValidEffort(session.AgentTypeClaude, e.ID) {
			return e.ID
		}
	}
	t.Skip("codex offers no effort level claude lacks")
	return ""
}

func TestHandler_SessionSetEffort(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	sess, _ := store.Create(bgCtx, "sess", session.CreateSpec{AgentType: session.AgentTypeClaude})
	effort := session.EffortsForAgent(session.AgentTypeClaude)[0].ID

	resp := env.call("session.set_effort", rpc.SessionSetEffortParams{
		SessionID: sess.ID,
		Effort:    effort,
	})

	if resp.Error != nil {
		t.Errorf("unexpected error: %s", resp.Error.Message)
	}

	updated, _, _ := store.Get(sess.ID)
	if updated.Effort != effort {
		t.Errorf("expected effort %q, got %q", effort, updated.Effort)
	}
}

func TestHandler_SessionSetEffort_ForeignAgentEffort(t *testing.T) {
	// The lists are per agent; a level the CLI does not accept would be ignored
	// with nothing but a warning nobody reads, so it is refused here.
	env := newTestEnv(t, &mockAgent{})
	store := env.getMainWorktree().SessionStore
	sess, _ := store.Create(bgCtx, "sess", session.CreateSpec{AgentType: session.AgentTypeClaude})

	resp := env.call("session.set_effort", rpc.SessionSetEffortParams{
		SessionID: sess.ID,
		Effort:    effortOnlyOnCodex(t),
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "effort not available") {
		t.Errorf("expected rejection of the other agent's effort, got %+v", resp)
	}

	updated, _, _ := store.Get(sess.ID)
	if updated.Effort != "" {
		t.Errorf("expected effort to stay unset, got %q", updated.Effort)
	}
}

// As with set_model: an invalid request must not cost the user the CLI they
// have running, and an accepted one must, since the level is read at launch.
func TestHandler_SessionSetEffort_ProcessLifetime(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})
	wt := env.getMainWorktree()
	sess, _ := wt.SessionStore.Create(bgCtx, "sess", session.CreateSpec{AgentType: session.AgentTypeClaude})
	env.sendMessage(sess.ID, "hello")

	if !wt.ProcessManager.HasProcess(sess.ID) {
		t.Fatal("expected process to be running after message")
	}

	resp := env.call("session.set_effort", rpc.SessionSetEffortParams{
		SessionID: sess.ID,
		Effort:    effortOnlyOnCodex(t),
	})
	if resp.Error == nil {
		t.Fatal("expected the other agent's effort to be refused")
	}
	if !wt.ProcessManager.HasProcess(sess.ID) {
		t.Error("a refused effort must not close the running process")
	}

	resp = env.call("session.set_effort", rpc.SessionSetEffortParams{
		SessionID: sess.ID,
		Effort:    session.EffortsForAgent(session.AgentTypeClaude)[0].ID,
	})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}
	if wt.ProcessManager.HasProcess(sess.ID) {
		t.Error("expected process to be closed so the next launch uses the new effort")
	}
}

func TestHandler_SessionSetEffort_NotFound(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("session.set_effort", rpc.SessionSetEffortParams{
		SessionID: "non-existent",
		Effort:    "",
	})

	if resp.Error == nil || !strings.Contains(resp.Error.Message, "session not found") {
		t.Errorf("expected session not found error, got %+v", resp)
	}
}

func TestHandler_SessionEfforts(t *testing.T) {
	env := newTestEnv(t, &mockAgent{})

	resp := env.call("session.efforts", nil)

	if resp.Error != nil {
		t.Fatalf("unexpected error: %s", resp.Error.Message)
	}

	var result rpc.SessionEffortsResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("failed to unmarshal result: %v", err)
	}

	for _, agentType := range []session.AgentType{session.AgentTypeClaude, session.AgentTypeCodex} {
		if len(result.Efforts[agentType]) == 0 {
			t.Errorf("expected efforts for %q", agentType)
		}
	}
}
