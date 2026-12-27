package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/pockode/server/agentrole"
	"github.com/pockode/server/attachments"
	"github.com/pockode/server/authguard"
	"github.com/pockode/server/cliauth"
	"github.com/pockode/server/cliprofile"
	"github.com/pockode/server/cliupdate"
	"github.com/pockode/server/cloudlogin"
	"github.com/pockode/server/command"
	"github.com/pockode/server/contents"
	"github.com/pockode/server/filetransfer"
	"github.com/pockode/server/internal/lanaddr"
	"github.com/pockode/server/internal/restart"
	"github.com/pockode/server/logger"
	"github.com/pockode/server/password"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/schedule"
	"github.com/pockode/server/search"
	"github.com/pockode/server/session"
	"github.com/pockode/server/settings"
	"github.com/pockode/server/watch"
	"github.com/pockode/server/work"
	"github.com/pockode/server/worktree"
	"github.com/sourcegraph/jsonrpc2"
)

// SessionStore is what an RPC handler needs of the session store to exchange a
// password for a durable credential; authsession.Store implements it. Package
// cluster's handler needs exactly this and shares the declaration rather than
// restating it.
type SessionStore interface {
	// Issue returns a new session token.
	Issue() (string, error)
	// Validate reports whether a token names a live session, and marks it used.
	Validate(token string) bool
}

// PreviewTickets issues the one-time tickets a port preview tab logs in with;
// authsession.Tickets implements it. The preview host redeems them, so the two
// must share one instance.
type PreviewTickets interface {
	Issue() (string, error)
}

// LoginTickets redeems the one-time tickets the node's local login endpoint
// hands out; authsession.Tickets implements it. That endpoint issues them, so
// the two must be one instance — and not the preview ticket set, so that
// neither kind of ticket logs in as the other.
type LoginTickets interface {
	Redeem(ticket string) bool
}

// RawCapabilities issues the capabilities /api/raw is read with;
// filetransfer.RawHandler implements it. That handler resolves them, so the
// two must be one instance.
//
// The *ImagePath methods are what the describing RPCs put on an image
// (contents.FileContent.RawPath): each reaches the one file, or the one
// attachment store, and never a whole tree.
type RawCapabilities interface {
	Issue(sessionToken string, grant filetransfer.RawGrant) (string, time.Time, error)
	WorkDirImagePath(sessionToken, worktree, filePath, version string) (string, error)
	CommitImagePath(sessionToken, worktree, hash, filePath string) (string, error)
	AttachmentImagePath(sessionToken, worktree, sessionID, id string) (string, error)
}

// RPCHandler handles JSON-RPC 2.0 over WebSocket.
type RPCHandler struct {
	password              string
	passwordGuard         *authguard.Guard
	sessions              SessionStore
	version               string
	remoteURL             *RemoteURL
	lanAddresses          *LANAddresses
	previewTickets        PreviewTickets
	loginTickets          LoginTickets
	rawCapabilities       RawCapabilities
	devMode               bool
	commandStore          *command.Store
	worktreeManager       *worktree.Manager
	settingsStore         *settings.Store
	settingsWatcher       *watch.SettingsWatcher
	workStore             work.Store
	workListWatcher       *watch.WorkListWatcher
	workDetailWatcher     *watch.WorkDetailWatcher
	workOps               *work.Operations
	workEngine            *work.Engine
	agentRoleStore        agentrole.Store
	agentRoleListWatcher  *watch.AgentRoleListWatcher
	scheduleStore         schedule.Store
	scheduler             *schedule.Scheduler
	scheduleListWatcher   *watch.ScheduleListWatcher
	scheduleDetailWatcher *watch.ScheduleDetailWatcher
	cliAuth               *cliauth.Service
	cliLoginWatcher       *watch.CLILoginWatcher
	cliProfiles           *cliprofile.Store
	cliProfileWatcher     *watch.CLIProfileWatcher
	// profileReleaser is worktreeManager everywhere but in tests, which need
	// a session mid-turn on a profile without driving one there.
	profileReleaser profileReleaser
	// searchFiles is search.Search everywhere but in tests, which need a
	// search that is still running when the next one arrives.
	searchFiles      func(ctx context.Context, workDir string, opts search.Options) (search.Result, error)
	cliUpdate        *cliupdate.Service
	cliUpdateWatcher *watch.CLIUpdateWatcher
	cloudLink        *CloudLink
	conns            *Connections
	// streamLimits is defaultStreamLimits everywhere but in tests, which need
	// a client that stops answering pings to be closed on within the test.
	streamLimits streamLimits
	server       ServerControl
	// instance is rpc.AuthResult.ServerInstance. Drawn per handler, and main
	// builds exactly one per process, so it is new on every process start.
	instance string
}

func NewRPCHandler(password string, passwordGuard *authguard.Guard, sessions SessionStore, version string, remoteURL func() string, lanAddresses func() ([]lanaddr.Address, error), port int, previewTickets PreviewTickets, loginTickets LoginTickets, rawCapabilities RawCapabilities, devMode bool, commandStore *command.Store, worktreeManager *worktree.Manager, settingsStore *settings.Store, workStore work.Store, workOps *work.Operations, workEngine *work.Engine, agentRoleStore agentrole.Store, scheduleStore schedule.Store, scheduler *schedule.Scheduler, cliAuth *cliauth.Service, cliProfiles *cliprofile.Store, cliUpdate *cliupdate.Service, cloudLink *cloudlogin.Service, restarter *restart.Restarter, updater *Updater) *RPCHandler {
	settingsWatcher := watch.NewSettingsWatcher(settingsStore)
	settingsWatcher.Start()

	// The worktree manager is the turn source: a work's activity is derived from
	// the session it runs in, which may be in a worktree nobody has opened.
	workListWatcher := watch.NewWorkListWatcher(workStore, worktreeManager)
	workListWatcher.Start()

	// It is also the usage source: a work item's subtree can reach into
	// worktrees other than the one it runs in.
	workDetailWatcher := watch.NewWorkDetailWatcher(workStore, worktreeManager, worktreeManager, scheduleStore)
	workDetailWatcher.Start()
	// A session's usage and its turn both change without anything about the work
	// item changing, so both subscriptions hear about it from the session stores
	// directly.
	worktreeManager.AddSessionChangeListener(workDetailWatcher)
	worktreeManager.AddSessionChangeListener(workListWatcher)

	// The work store is the reference-count source: each row says how many work
	// items name the role, and that changes without any role changing.
	agentRoleListWatcher := watch.NewAgentRoleListWatcher(agentRoleStore, workStore)
	agentRoleListWatcher.Start()

	scheduleListWatcher := watch.NewScheduleListWatcher(scheduleStore, workStore, worktreeManager)
	scheduleListWatcher.Start()
	worktreeManager.AddSessionChangeListener(scheduleListWatcher)
	// A run's activity, like a work row's, comes from the turn of its session.
	scheduleDetailWatcher := watch.NewScheduleDetailWatcher(scheduleStore, workStore, worktreeManager)
	scheduleDetailWatcher.Start()
	worktreeManager.AddSessionChangeListener(scheduleDetailWatcher)

	cliLoginWatcher := watch.NewCLILoginWatcher(cliAuth)
	cliLoginWatcher.Start()

	// The CLIs cli_auth.* knows are the ones whose profiles are listed, in the
	// same order.
	cliProfileWatcher := watch.NewCLIProfileWatcher(func() (cliprofile.Overview, error) {
		return cliProfiles.Overview(cliAuth.Agents())
	})
	cliProfileWatcher.Start()

	cliUpdateWatcher := watch.NewCLIUpdateWatcher(cliUpdate)
	cliUpdateWatcher.Start()

	return &RPCHandler{
		conns:                 NewConnections(),
		streamLimits:          defaultStreamLimits,
		server:                ServerControl{Restarter: restarter, Updater: updater, Subject: "Pockode"},
		password:              password,
		passwordGuard:         passwordGuard,
		sessions:              sessions,
		version:               version,
		instance:              uuid.NewString(),
		remoteURL:             NewRemoteURL(remoteURL),
		lanAddresses:          NewLANAddresses(lanAddresses, port),
		previewTickets:        previewTickets,
		loginTickets:          loginTickets,
		rawCapabilities:       rawCapabilities,
		devMode:               devMode,
		commandStore:          commandStore,
		worktreeManager:       worktreeManager,
		settingsStore:         settingsStore,
		settingsWatcher:       settingsWatcher,
		workStore:             workStore,
		workListWatcher:       workListWatcher,
		workDetailWatcher:     workDetailWatcher,
		workOps:               workOps,
		workEngine:            workEngine,
		agentRoleStore:        agentRoleStore,
		agentRoleListWatcher:  agentRoleListWatcher,
		scheduleStore:         scheduleStore,
		scheduler:             scheduler,
		scheduleListWatcher:   scheduleListWatcher,
		scheduleDetailWatcher: scheduleDetailWatcher,
		cliAuth:               cliAuth,
		cliLoginWatcher:       cliLoginWatcher,
		cliProfiles:           cliProfiles,
		cliProfileWatcher:     cliProfileWatcher,
		profileReleaser:       worktreeManager,
		searchFiles:           search.Search,
		cliUpdate:             cliUpdate,
		cliUpdateWatcher:      cliUpdateWatcher,
		cloudLink:             NewCloudLink(cloudLink),
	}
}

// Stop stops the RPC handler and releases resources.
func (h *RPCHandler) Stop() {
	// Connections first: their requests are what still reads the watchers, and
	// a commit message draft among them is an AI CLI that has to be gone before
	// the process exits or restarts.
	h.conns.Close(connectionsCloseTimeout, slog.Default())
	h.settingsWatcher.Stop()
	h.workListWatcher.Stop()
	h.workDetailWatcher.Stop()
	h.agentRoleListWatcher.Stop()
	h.scheduleListWatcher.Stop()
	h.scheduleDetailWatcher.Stop()
	h.cliLoginWatcher.Stop()
	h.cliProfileWatcher.Stop()
	h.cliUpdateWatcher.Stop()
	h.remoteURL.Stop()
	h.lanAddresses.Stop()
	h.cloudLink.Stop()
}

// RemoteURLChanged pushes the current remote URL to every client following it.
// The relay calls it, through relay.Config.OnRemoteURLChange, whenever the URL
// moves or remote access ends; it never blocks.
func (h *RPCHandler) RemoteURLChanged() {
	h.remoteURL.Changed()
}

// LANAddressesChanged pushes this machine's LAN addresses to every client
// following them. It is the onChange of the lanaddr.Monitor whose Addresses
// the handler was built with; it never blocks.
func (h *RPCHandler) LANAddressesChanged() {
	h.lanAddresses.Changed()
}

// clientCompression negotiates permessage-deflate with the browser.
//
// The relay tunnel compresses too, but that hop ends at the cloud; this is the
// only one that covers the phone's own link.
//
// The mode is a real choice, not a memory-for-ratio dial. A session's history
// arrives as one large message and compresses the same either way; the streamed
// events that follow are individually small, so they only compress against a
// window shared with the messages before them. Giving up context takeover gives
// up exactly the half that matters.
//
// The cost is on the order of a megabyte per connection, held until it closes.
// Nothing in this package bounds how many connections there are; for a phone
// reaching pockode through the relay, the relay's per-tunnel stream limit does.
// Browsers that do not offer the extension keep working, uncompressed.
//
// Measurements and the trade-off: docs/websocket-rpc-design.md.
const clientCompression = websocket.CompressionContextTakeover

// maxClientMessage bounds a single message from the client. It is a backstop,
// not the product limit: where a method sets a ceiling of its own, that is the
// one a user is meant to meet and it answers with an error, and this only has
// to sit far enough above it that an acceptable request never reaches it.
//
// Of those ceilings file.write's is by far the largest and the one this has to
// clear: contents.MaxFileSize (2 MiB) of content carried as a JSON string,
// where escaping costs at most six bytes per source byte (\u00XX for a control
// character). 16 MiB clears that whole escaped range for any content at all,
// not only the well-behaved kind. A request far past 2 MiB that also escapes
// that badly can still land here and be closed on, which is what a backstop is
// for.
//
// Nothing else that arrives comes near: paths, options, and typed text such as
// a chat message or a work body. Those set no ceiling of their own, so for
// them this is the one that applies. Being the whole connection's ceiling it
// likewise bounds what an unauthenticated peer may send and what pockode holds
// while reading one message; both cost bytes actually transmitted rather than
// reserved, on a machine already running agent subprocesses that cost far more.
//
// Deleting the call does not fall back to something sane: coder/websocket's
// default is 32 KiB, well under what file.write accepts, and a transport limit
// does not reply — it closes the connection with StatusMessageTooBig.
const maxClientMessage = 16 << 20 // 16 MiB

func (h *RPCHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: h.devMode,
		CompressionMode:    clientCompression,
	})
	if err != nil {
		slog.Error("failed to accept websocket", "error", err)
		return
	}
	conn.SetReadLimit(maxClientMessage)

	h.conns.Serve(r.Context(), conn, func(ctx context.Context) {
		h.handleConnection(ctx, conn)
	})
}

// connectionsCloseTimeout bounds how long Stop waits for requests to notice
// their connection is gone. A draft's CLI is killed as soon as its context
// ends, so this is a backstop for a request that does not look.
const connectionsCloseTimeout = 10 * time.Second

func (h *RPCHandler) handleConnection(ctx context.Context, wsConn *websocket.Conn) {
	connID := uuid.Must(uuid.NewV7()).String()
	stream := newWebSocketStream(wsConn, slog.With("connId", connID), h.streamLimits)
	h.handleStream(ctx, stream, connID)
}

func (h *RPCHandler) handleStream(ctx context.Context, stream jsonrpc2.ObjectStream, connID string) {
	defer func() {
		if r := recover(); r != nil {
			logger.LogPanic(r, "websocket connection crashed", "connId", connID)
		}
	}()

	log := slog.With("connId", connID)
	log.Info("new connection")

	state := &rpcConnState{
		connID: connID,
		stream: stream,
		log:    log,
		ready:  make(chan struct{}),
		// worktree is set after auth
	}

	handler := &rpcMethodHandler{
		RPCHandler:    h,
		state:         state,
		log:           log,
		authenticated: false,
	}

	// NewConn starts its read loop before returning, so a request can be
	// dispatched before setConn runs. That is not hypothetical on a relay
	// stream: the cloud's first message is often already buffered by the time
	// this goroutine gets here. state.ready makes handlers wait for the wiring.
	rpcConn := jsonrpc2.NewConn(ctx, stream, h.conns.AsyncHandler(handler))
	state.setConn(rpcConn)

	<-rpcConn.DisconnectNotify()

	state.cleanup(h.worktreeManager)
	log.Info("connection closed")
}

// rpcConnState tracks per-connection state.
type rpcConnState struct {
	mu            sync.Mutex
	connID        string
	stream        jsonrpc2.ObjectStream // what conn runs on; set before any handler runs
	conn          *jsonrpc2.Conn
	notifier      *JSONRPCNotifier
	log           *slog.Logger
	worktree      *worktree.Worktree // set after auth
	subscriptions *Subscriptions     // what this connection must give back
	closed        bool               // set by cleanup; guards against binds racing disconnect
	// drafts are the commit message drafts this connection is waiting on.
	drafts commitDrafts
	// searches are the file searches running on this connection.
	searches fileSearches
	// ready is closed by setConn. Handlers must wait on it before touching the
	// state: a handler that runs first would subscribe the still-nil notifier
	// to the worktree — an entry cleanup can never find (it unsubscribes the
	// real one), so it outlives the connection and panics the next watcher that
	// notifies it — and would track into the still-nil subscriptions.
	ready chan struct{}
}

// bindWorktree atomically binds wt to the connection, subscribing the
// connection's notifier so notifications and the state change happen under a
// single lock. Callers pass a worktree reference already acquired via
// Manager.Get and interpret the result:
//   - ok=false: the connection was cleaned up (disconnected) first; the bind did
//     not take effect and the caller must release wt to avoid leaking it.
//   - noop=true: wt is already the bound worktree instance; the caller must
//     release the extra reference. prev is the (unchanged) bound worktree.
//   - otherwise: prev is the previously bound worktree (may be nil) which the
//     caller must unsubscribe and release once outside the lock.
//
// Pointer (not name) equality drives the no-op check so a stale instance left
// over from a force-shutdown/recreate is replaced by the live one rather than
// silently kept.
func (s *rpcConnState) bindWorktree(wt *worktree.Worktree) (prev *worktree.Worktree, noop, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, false
	}
	if s.worktree == wt {
		return s.worktree, true, true
	}
	prev = s.worktree
	s.worktree = wt
	wt.Subscribe(s.notifier)
	return prev, false, true
}

func (s *rpcConnState) getConnID() string {
	return s.connID
}

func (s *rpcConnState) getWorktree() *worktree.Worktree {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.worktree
}

func (s *rpcConnState) setConn(conn *jsonrpc2.Conn) {
	s.mu.Lock()
	s.conn = conn
	s.notifier = NewJSONRPCNotifier(conn, s.stream)
	s.subscriptions = NewSubscriptions()
	s.mu.Unlock()
	close(s.ready)
}

// waitReady blocks until the state is wired to its jsonrpc2 connection.
func (s *rpcConnState) waitReady() {
	<-s.ready
}

func (s *rpcConnState) getNotifier() watch.Notifier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notifier
}

// unsubscribeWorktreeWatchers removes and unsubscribes all subscriptions
// belonging to watchers of the given worktree.
func (s *rpcConnState) unsubscribeWorktreeWatchers(wt *worktree.Worktree) {
	if wt == nil {
		return
	}
	s.subscriptions.UnsubscribeFrom(wt.Watchers())
}

func (s *rpcConnState) cleanup(worktreeManager *worktree.Manager) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Mark closed before releasing anything so in-flight handlers racing this
	// cleanup (bindWorktree, Subscriptions.Track) observe it and don't re-bind
	// a worktree or re-track a subscription after we've torn everything down.
	s.closed = true
	s.subscriptions.Close()

	if s.worktree == nil {
		return // Not authenticated yet (e.g., connection closed before auth)
	}

	s.worktree.Unsubscribe(s.notifier)
	worktreeManager.Release(s.worktree)

	// Reset state (safe even for connection close - no harm in resetting)
	s.worktree = nil
}

type rpcMethodHandler struct {
	*RPCHandler
	state         *rpcConnState
	log           *slog.Logger
	authenticated bool
	// sessionToken is the session the connection authenticated as, which is
	// what a credential derived from it — a raw capability — is bound to.
	sessionToken string
	authMu       sync.Mutex
}

func (h *rpcMethodHandler) Handle(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	defer func() {
		if r := recover(); r != nil {
			logger.LogPanic(r, "rpc handler panic", "method", req.Method, "connId", h.state.connID)
		}
	}()

	h.state.waitReady()

	h.log.Debug("received request", "method", req.Method, "id", req.ID)

	// Auth must be the first request
	if !h.isAuthenticated() {
		if req.Method != "auth" {
			h.replyAuthError(ctx, conn, req.ID, "first request must be auth", rpc.AuthReasonNotAuthenticated)
			conn.Close()
			return
		}
		h.handleAuth(ctx, conn, req)
		return
	}

	// Methods that don't require worktree (manager-level operations)
	switch req.Method {
	case "ping":
		// The client's liveness probe; answered exactly as cluster/ws.go
		// answers it.
		if err := conn.Reply(ctx, req.ID, "pong"); err != nil {
			h.log.Error("failed to send pong", "error", err)
		}
		return
	case "worktree.list":
		h.handleWorktreeList(ctx, conn, req)
		return
	case "worktree.create":
		h.handleWorktreeCreate(ctx, conn, req)
		return
	case "worktree.delete":
		h.handleWorktreeDelete(ctx, conn, req)
		return
	case "worktree.switch":
		h.handleWorktreeSwitch(ctx, conn, req)
		return
	case "worktree.subscribe":
		h.handleWorktreeSubscribe(ctx, conn, req)
		return
	case "worktree.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.worktreeManager.WorktreeWatcher, "worktree")
		return
	case "command.list":
		h.handleCommandList(ctx, conn, req)
		return
	case "agent.list":
		h.handleAgentList(ctx, conn, req)
		return
	case "cli_auth.status":
		h.handleCLIAuthStatus(ctx, conn, req)
		return
	case "cli_auth.logout":
		h.handleCLIAuthLogout(ctx, conn, req)
		return
	case "cli_auth.login.start":
		h.handleCLIAuthLoginStart(ctx, conn, req)
		return
	case "cli_auth.login.submit_code":
		h.handleCLIAuthLoginSubmitCode(ctx, conn, req)
		return
	case "cli_auth.login.cancel":
		h.handleCLIAuthLoginCancel(ctx, conn, req)
		return
	case "cli_auth.login.subscribe":
		h.handleCLIAuthLoginSubscribe(ctx, conn, req)
		return
	case "cli_auth.login.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.cliLoginWatcher, "cli auth login")
		return
	case "cli_quota.read":
		h.handleCLIQuotaRead(ctx, conn, req)
		return
	case "cli_profile.subscribe":
		h.handleCLIProfileSubscribe(ctx, conn, req)
		return
	case "cli_profile.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.cliProfileWatcher, "cli profiles")
		return
	case "cli_profile.inspect":
		h.handleCLIProfileInspect(ctx, conn, req)
		return
	case "cli_profile.add":
		h.handleCLIProfileAdd(ctx, conn, req)
		return
	case "cli_profile.rename":
		h.handleCLIProfileRename(ctx, conn, req)
		return
	case "cli_profile.switch":
		h.handleCLIProfileSwitch(ctx, conn, req)
		return
	case "cli_profile.remove":
		h.handleCLIProfileRemove(ctx, conn, req)
		return
	case "cli_update.check":
		h.handleCLIUpdateCheck(ctx, conn, req)
		return
	case "cli_update.start":
		h.handleCLIUpdateStart(ctx, conn, req)
		return
	case "cli_update.install":
		h.handleCLIUpdateInstall(ctx, conn, req)
		return
	case "cli_update.dismiss":
		h.handleCLIUpdateDismiss(ctx, conn, req)
		return
	case "cli_update.subscribe":
		h.handleCLIUpdateSubscribe(ctx, conn, req)
		return
	case "cli_update.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.cliUpdateWatcher, "cli update")
		return
	case "cloud_link.subscribe":
		h.cloudLink.HandleSubscribe(ctx, conn, req, h.state.getNotifier(), h.state.subscriptions, h.log)
		return
	case "cloud_link.unsubscribe":
		h.cloudLink.HandleUnsubscribe(ctx, conn, req, h.state.subscriptions, h.log)
		return
	case "cloud_link.start":
		h.cloudLink.HandleStart(ctx, conn, req, h.log)
		return
	case "cloud_link.cancel":
		h.cloudLink.HandleCancel(ctx, conn, req, h.log)
		return
	case "cloud_link.unlink":
		h.cloudLink.HandleUnlink(ctx, conn, req, h.log)
		return
	case "server.version":
		h.handleServerVersion(ctx, conn, req)
		return
	case "server.restart":
		h.server.HandleRestart(ctx, conn, req, h.state.stream, h.log)
		return
	case "server.update_check":
		h.server.HandleUpdateCheck(ctx, conn, req, h.log)
		return
	case "server.update":
		h.server.HandleUpdate(ctx, conn, req, h.log)
		return
	case "port_preview.ticket":
		h.handlePortPreviewTicket(ctx, conn, req)
		return
	// Ahead of the worktree gate because an attachment is read from the
	// worktree it names, which needs no binding, as for
	// session_view.attachment; a file or a commit passes the gate itself.
	case "raw.capability":
		h.handleRawCapability(ctx, conn, req)
		return
	case "remote_url.subscribe":
		h.remoteURL.HandleSubscribe(ctx, conn, req, h.state.getNotifier(), h.state.subscriptions, h.log)
		return
	case "remote_url.unsubscribe":
		h.remoteURL.HandleUnsubscribe(ctx, conn, req, h.state.subscriptions, h.log)
		return
	case "lan_addresses.subscribe":
		h.lanAddresses.HandleSubscribe(ctx, conn, req, h.state.getNotifier(), h.state.subscriptions, h.log)
		return
	case "lan_addresses.unsubscribe":
		h.lanAddresses.HandleUnsubscribe(ctx, conn, req, h.state.subscriptions, h.log)
		return
	case "settings.subscribe":
		h.handleSettingsSubscribe(ctx, conn, req)
		return
	case "settings.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.settingsWatcher, "settings")
		return
	case "settings.update":
		h.handleSettingsUpdate(ctx, conn, req)
		return
	// work namespace (app-level)
	case "work.create":
		h.handleWorkCreate(ctx, conn, req)
		return
	case "work.update":
		h.handleWorkUpdate(ctx, conn, req)
		return
	case "work.delete":
		h.handleWorkDelete(ctx, conn, req)
		return
	case "work.start":
		h.handleWorkStart(ctx, conn, req)
		return
	case "work.stop":
		h.handleWorkStop(ctx, conn, req)
		return
	case "work.reopen":
		h.handleWorkReopen(ctx, conn, req)
		return
	case "work.detail.subscribe":
		h.handleWorkDetailSubscribe(ctx, conn, req)
		return
	case "work.detail.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.workDetailWatcher, "work detail")
		return
	case "work.list.subscribe":
		h.handleWorkListSubscribe(ctx, conn, req)
		return
	case "work.list.archive":
		h.handleWorkListArchive(ctx, conn, req)
		return
	case "work.list.earlier":
		h.handleWorkListEarlier(ctx, conn, req)
		return
	case "work.list.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.workListWatcher, "work list")
		return
	// agent_role namespace (app-level)
	case "agent_role.create":
		h.handleAgentRoleCreate(ctx, conn, req)
		return
	case "agent_role.update":
		h.handleAgentRoleUpdate(ctx, conn, req)
		return
	case "agent_role.delete":
		h.handleAgentRoleDelete(ctx, conn, req)
		return
	case "agent_role.reset_defaults":
		h.handleAgentRoleResetDefaults(ctx, conn, req)
		return
	case "agent_role.list.subscribe":
		h.handleAgentRoleListSubscribe(ctx, conn, req)
		return
	case "agent_role.list.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.agentRoleListWatcher, "agent role list")
		return
	// schedule namespace (app-level)
	case "schedule.create":
		h.handleScheduleCreate(ctx, conn, req)
		return
	case "schedule.update":
		h.handleScheduleUpdate(ctx, conn, req)
		return
	case "schedule.delete":
		h.handleScheduleDelete(ctx, conn, req)
		return
	case "schedule.run":
		h.handleScheduleRun(ctx, conn, req)
		return
	case "schedule.list.subscribe":
		h.handleScheduleListSubscribe(ctx, conn, req)
		return
	case "schedule.list.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.scheduleListWatcher, "schedule list")
		return
	case "schedule.detail.subscribe":
		h.handleScheduleDetailSubscribe(ctx, conn, req)
		return
	case "schedule.detail.runs":
		h.handleScheduleDetailRuns(ctx, conn, req)
		return
	case "schedule.detail.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, h.scheduleDetailWatcher, "schedule detail")
		return
	// session_view namespace (app-level): another worktree's sessions, read-only
	// but for the delete that keeps what a deleted worktree left from being kept
	// forever (see rpc.SessionViewDeleteParams)
	case "session_view.worktrees":
		h.handleSessionViewWorktrees(ctx, conn, req)
		return
	case "session_view.list":
		h.handleSessionViewList(ctx, conn, req)
		return
	case "session_view.get":
		h.handleSessionViewGet(ctx, conn, req)
		return
	case "session_view.history":
		h.handleSessionViewHistory(ctx, conn, req)
		return
	case "session_view.attachment":
		h.handleSessionViewAttachment(ctx, conn, req)
		return
	case "session_view.html_page":
		h.handleSessionViewHTMLPage(ctx, conn, req)
		return
	case "session_view.delete":
		h.handleSessionViewDelete(ctx, conn, req)
		return
	// A connection's drafts are its own, not its worktree's: a cancel has to
	// reach one whose worktree was deleted or switched away from mid-draft.
	case "git.commit.draft.cancel":
		h.handleGitCommitDraftCancel(ctx, conn, req)
		return
	}

	// All other methods require a valid worktree
	wt, ok := h.boundWorktree(ctx, conn, req)
	if !ok {
		return
	}

	if requiresGitRepo(req.Method) && !h.worktreeManager.Registry().IsGitRepo() {
		h.replyNotGitRepo(ctx, conn, req.ID)
		return
	}

	// Dispatch to method handlers
	switch req.Method {
	// chat namespace
	case "chat.messages.subscribe":
		h.handleChatMessagesSubscribe(ctx, conn, req, wt)
	case "chat.messages.history":
		h.handleChatMessagesHistory(ctx, conn, req, wt)
	case "chat.messages.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, wt.ChatMessagesWatcher, "chat-messages")
	case "chat.message":
		h.handleMessage(ctx, conn, req, wt)
	case "chat.html_action":
		h.handleHTMLAction(ctx, conn, req, wt)
	case "chat.interrupt":
		h.handleInterrupt(ctx, conn, req, wt)
	case "chat.permission_response":
		h.handlePermissionResponse(ctx, conn, req, wt)
	// workflow_agent namespace
	case "workflow_agent.read":
		h.handleWorkflowAgentRead(ctx, conn, req, wt)
	case "workflow_agent.image":
		h.handleWorkflowAgentImage(ctx, conn, req, wt)
	// session namespace
	case "session.create":
		h.handleSessionCreate(ctx, conn, req, wt)
	case "session.delete":
		h.handleSessionDelete(ctx, conn, req, wt)
	case "session.update_title":
		h.handleSessionUpdateTitle(ctx, conn, req, wt)
	case "session.set_agent_type":
		h.handleSessionSetAgentType(ctx, conn, req, wt)
	case "session.set_mode":
		h.handleSessionSetMode(ctx, conn, req, wt)
	case "session.set_html_first":
		h.handleSessionSetHTMLFirst(ctx, conn, req, wt)
	case "session.fork":
		h.handleSessionFork(ctx, conn, req, wt)
	case "session.set_model":
		h.handleSessionSetModel(ctx, conn, req, wt)
	case "session.models":
		h.handleSessionModels(ctx, conn, req)
	case "session.set_effort":
		h.handleSessionSetEffort(ctx, conn, req, wt)
	case "session.efforts":
		h.handleSessionEfforts(ctx, conn, req)
	case "session.mark_read":
		h.handleSessionMarkRead(ctx, conn, req, wt)
	case "session.list.subscribe":
		h.handleSessionListSubscribe(ctx, conn, req, wt)
	case "session.list.page":
		h.handleSessionListPage(ctx, conn, req, wt)
	case "session.list.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, wt.SessionListWatcher, "session list")
	case "session.detail.subscribe":
		h.handleSessionDetailSubscribe(ctx, conn, req, wt)
	case "session.detail.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, wt.SessionDetailWatcher, "session detail")
	// shell namespace
	case "shell.list.subscribe":
		h.handleShellListSubscribe(ctx, conn, req, wt)
	case "shell.list.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, wt.ShellListWatcher, "shell list")
	case "shell.create":
		h.handleShellCreate(ctx, conn, req, wt)
	case "shell.delete":
		h.handleShellDelete(ctx, conn, req, wt)
	case "shell.subscribe":
		h.handleShellSubscribe(ctx, conn, req, wt)
	case "shell.unsubscribe":
		h.handleShellUnsubscribe(ctx, conn, req, wt)
	case "shell.records.page":
		h.handleShellRecordsPage(ctx, conn, req, wt)
	case "shell.run":
		h.handleShellRun(ctx, conn, req, wt)
	case "shell.input":
		h.handleShellInput(ctx, conn, req, wt)
	case "shell.control":
		h.handleShellControl(ctx, conn, req, wt)
	case "shell.kill":
		h.handleShellKill(ctx, conn, req, wt)
	case "shell.clear":
		h.handleShellClear(ctx, conn, req, wt)
	// attachment namespace
	case "attachment.get":
		h.handleAttachmentGet(ctx, conn, req, wt)
	// html_page namespace
	case "html_page.get":
		h.handleHTMLPageGet(ctx, conn, req, wt)
	// file namespace
	case "file.get":
		h.handleFileGet(ctx, conn, req, wt)
	case "file.write":
		h.handleFileWrite(ctx, conn, req, wt)
	case "file.create":
		h.handleFileCreate(ctx, conn, req, wt)
	case "file.delete":
		h.handleFileDelete(ctx, conn, req, wt)
	case "file.rename":
		h.handleFileRename(ctx, conn, req, wt)
	case "file.move":
		h.handleFileMove(ctx, conn, req, wt)
	case "file.search":
		h.handleFileSearch(ctx, conn, req, wt)
	// git namespace
	case "git.status":
		h.handleGitStatus(ctx, conn, req, wt)
	case "git.subscribe":
		h.handleGitSubscribe(ctx, conn, req, wt)
	case "git.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, wt.GitWatcher, "git")
	case "git.diff.subscribe":
		h.handleGitDiffSubscribe(ctx, conn, req, wt)
	case "git.diff.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, wt.GitDiffWatcher, "git-diff")
	case "git.add":
		h.handleGitAdd(ctx, conn, req, wt)
	case "git.reset":
		h.handleGitReset(ctx, conn, req, wt)
	case "git.hunk.stage":
		h.handleGitHunk(ctx, conn, req, wt, false)
	case "git.hunk.unstage":
		h.handleGitHunk(ctx, conn, req, wt, true)
	case "git.discard":
		h.handleGitDiscard(ctx, conn, req, wt)
	case "git.commit":
		h.handleGitCommit(ctx, conn, req, wt)
	case "git.commit.draft":
		h.handleGitCommitDraft(ctx, conn, req, wt)
	case "git.log":
		h.handleGitLog(ctx, conn, req, wt)
	case "git.show":
		h.handleGitShow(ctx, conn, req, wt)
	case "git.show.diff":
		h.handleGitShowDiff(ctx, conn, req, wt)
	case "git.show.file":
		h.handleGitShowFile(ctx, conn, req, wt)
	case "git.branches":
		h.handleGitBranches(ctx, conn, req, wt)
	case "git.checkout":
		h.handleGitCheckout(ctx, conn, req, wt)
	case "git.branch.create":
		h.handleGitBranchCreate(ctx, conn, req, wt)
	case "git.branch.inspect":
		h.handleGitBranchInspect(ctx, conn, req, wt)
	case "git.branch.delete":
		h.handleGitBranchDelete(ctx, conn, req, wt)
	case "git.fetch":
		h.handleGitFetch(ctx, conn, req, wt)
	case "git.pull":
		h.handleGitPull(ctx, conn, req, wt)
	case "git.push":
		h.handleGitPush(ctx, conn, req, wt)
	case "git.abort":
		h.handleGitAbort(ctx, conn, req, wt)
	// fs namespace
	case "fs.subscribe":
		h.handleFSSubscribe(ctx, conn, req, wt)
	case "fs.unsubscribe":
		h.handleWatcherUnsubscribe(ctx, conn, req, wt.FSWatcher, "fs")
	default:
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeMethodNotFound, "method not found: "+req.Method)
	}
}

// boundWorktree is the worktree the connection is bound to, replying and
// returning false when there is none to act on.
func (h *rpcMethodHandler) boundWorktree(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) (*worktree.Worktree, bool) {
	wt := h.state.getWorktree()
	if wt == nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidRequest, "no worktree bound")
		return nil, false
	}

	// A connection stays bound to a worktree that is deleted under it — the
	// object survives, and its session store still reads — so this is where that
	// binding stops meaning anything. Whatever asks for it would act on a
	// working tree that is gone: a message would spawn a CLI in a directory that
	// does not exist, a git command would fail halfway through, a subscription
	// would follow watchers that have already stopped.
	//
	// Refused here rather than left to the client that gets worktree.deleted,
	// because a client is not what makes it true. What the worktree left behind
	// is read through the session_view namespace, which is read-only and needs
	// no binding.
	if wt.Deleted() {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidRequest,
			"worktree "+wt.Name+" has been deleted; switch to another worktree. "+
				"Its sessions are still stored and still readable (session_view.*), "+
				"but nothing can run in a worktree that no longer exists")
		return nil, false
	}
	return wt, true
}

func (h *rpcMethodHandler) isAuthenticated() bool {
	h.authMu.Lock()
	defer h.authMu.Unlock()
	return h.authenticated
}

func (h *rpcMethodHandler) setAuthenticated(sessionToken string) {
	h.authMu.Lock()
	h.authenticated = true
	h.sessionToken = sessionToken
	h.authMu.Unlock()
}

func (h *rpcMethodHandler) getSessionToken() string {
	h.authMu.Lock()
	defer h.authMu.Unlock()
	return h.sessionToken
}

func (h *rpcMethodHandler) handleAuth(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	var params rpc.AuthParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		conn.Close()
		return
	}

	existingSession, ok := h.checkCredentials(ctx, conn, req, params)
	if !ok {
		return
	}

	wt, err := h.worktreeManager.Get(params.Worktree)
	if err != nil {
		h.log.Warn("worktree not found", "worktree", params.Worktree, "error", err)
		// Still CodeInvalidParams — the params really are wrong, and only the
		// machine-readable reason is new.
		h.replyErrorData(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "worktree not found",
			rpc.AuthErrorData{Reason: rpc.AuthReasonWorktreeNotFound})
		conn.Close()
		return
	}

	prevWorktree, noop, ok := h.state.bindWorktree(wt)
	if !ok {
		// Connection was closed while resolving the worktree; release the
		// reference so the worktree (and its watchers/processes) isn't leaked.
		h.worktreeManager.Release(wt)
		return
	}
	if noop {
		// Already bound to this worktree (e.g. a duplicate concurrent auth);
		// drop the extra reference we just acquired.
		h.worktreeManager.Release(wt)
	} else if prevWorktree != nil {
		// Two concurrent auth frames can both pass the not-authenticated gate
		// (AsyncHandler) and bind different worktrees; release the one we
		// displaced so its reference and subscription aren't leaked.
		h.state.unsubscribeWorktreeWatchers(prevWorktree)
		prevWorktree.Unsubscribe(h.state.getNotifier())
		h.worktreeManager.Release(prevWorktree)
	}

	// Issuing only now, after the worktree is bound, is what keeps a client that
	// keeps asking for a worktree that no longer exists from burning a session
	// slot per attempt — and evicting live sessions once it has burned fifty.
	sessionToken := existingSession
	if sessionToken == "" {
		var err error
		if sessionToken, err = h.sessions.Issue(); err != nil {
			h.replyInternalError(ctx, conn, req.ID, "failed to issue session token", err)
			conn.Close()
			return
		}
	}

	h.setAuthenticated(sessionToken)
	h.log.Info("authenticated", "worktree", wt.Name, "workDir", wt.WorkDir)

	title := filepath.Base(h.worktreeManager.Registry().MainDir())
	result := rpc.AuthResult{
		Version:             h.version,
		ServerInstance:      h.instance,
		Title:               title,
		WorkDir:             wt.WorkDir,
		WorktreeName:        wt.Name,
		RemoteURL:           h.remoteURL.Current(),
		MaxUploadSize:       filetransfer.MaxUploadSize,
		MaxAttachmentSize:   attachments.MaxSize,
		MaxImagePreviewSize: contents.MaxImageSize,
		SessionToken:        sessionToken,
	}
	if err := conn.Reply(ctx, req.ID, result); err != nil {
		h.log.Error("failed to send auth response", "error", err)
	}
}

// checkCredentials verifies the credentials the client sent. It returns the
// session token the client authenticated with, or "" when a token must be
// issued for it (a password, or a login ticket without a live session) —
// deliberately not issuing one here, so that nothing is spent before the rest
// of handleAuth has succeeded. Every refusal closes the connection and is
// reported as ok=false.
func (h *rpcMethodHandler) checkCredentials(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, params rpc.AuthParams) (string, bool) {
	// Token is the pre-rename spelling of Password; a cached PWA may still be
	// sending it. See rpc.AuthParams.
	given := rpc.OrLegacy(params.Password, params.Token)

	// Redeemed before anything can refuse the request, so that a ticket is
	// spent by the first connect that carries it whatever that connect's
	// outcome; the copy the URL left in browser history is then worthless.
	ticketSent := params.LoginTicket != ""
	ticketValid := ticketSent && h.loginTickets.Redeem(params.LoginTicket)

	if given != "" && (params.SessionToken != "" || ticketSent) {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "password is mutually exclusive with session_token and login_ticket")
		conn.Close()
		return "", false
	}

	if params.SessionToken != "" {
		// A live session is kept even when a ticket came with it: issuing one
		// per Open would fill the session cap and evict other devices.
		if h.sessions.Validate(params.SessionToken) {
			return params.SessionToken, true
		}
		if !ticketSent {
			h.log.Info("rejected an expired or unknown session token")
			h.replyAuthError(ctx, conn, req.ID, "session expired", rpc.AuthReasonSessionExpired)
			conn.Close()
			return "", false
		}
	}

	// Decided before the password branch, so that the empty password of a
	// ticket-only request never reaches authguard as a guess.
	if ticketSent {
		if !ticketValid {
			h.log.Info("rejected an invalid, spent or expired login ticket")
			h.replyAuthError(ctx, conn, req.ID, "invalid login ticket", rpc.AuthReasonInvalidTicket)
			conn.Close()
			return "", false
		}
		return "", true
	}

	ok, retryAfter := h.passwordGuard.Attempt(func() bool { return password.Matches(given, h.password) })
	if retryAfter > 0 {
		h.replyErrorData(ctx, conn, req.ID, jsonrpc2.CodeInvalidRequest, "too many failed password attempts, try again later",
			rpc.RateLimitedAuthErrorData(retryAfter))
		conn.Close()
		return "", false
	}
	if !ok {
		h.replyAuthError(ctx, conn, req.ID, "invalid password", rpc.AuthReasonInvalidPassword)
		conn.Close()
		return "", false
	}

	return "", true
}

// replyAuthError carries a machine-readable reason alongside the message, so a
// client can tell "your password is wrong" (stay on the password screen with an
// error) from "your stored session is gone" (drop it and ask for the password,
// silently) without matching on English prose.
func (h *rpcMethodHandler) replyAuthError(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, message, reason string) {
	h.replyErrorData(ctx, conn, id, jsonrpc2.CodeInvalidRequest, message, rpc.AuthErrorData{Reason: reason})
}

// replyListPageError splits the two kinds of refusal a request for a page of a
// list gets, and is shared by every one of them (session.list.page,
// work.list.archive, work.list.earlier, schedule.detail.runs) so that they
// cannot drift into disagreeing about which failures a client may retry.
//
// A subscription the server no longer holds, a cursor it did not hand out and a
// negative page size are the client's to get right and will refuse the same way
// forever — which is what tells it to subscribe afresh rather than offer a
// Retry. Everything else is worth asking again.
func (h *rpcMethodHandler) replyListPageError(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, err error, fallbackMsg string) {
	if errors.Is(err, watch.ErrSubscriptionNotFound) ||
		errors.Is(err, session.ErrInvalidListCursor) ||
		errors.Is(err, session.ErrInvalidListLimit) {
		h.replyError(ctx, conn, id, jsonrpc2.CodeInvalidParams, err.Error())
		return
	}
	h.replyInternalError(ctx, conn, id, fallbackMsg, err)
}

// replyInternalError reports a server-side failure to both the server log and
// the client. Users here are developers working on their own machine, so the
// underlying cause (disk full, unwritable data dir, ...) travels with the reply
// rather than being dropped — a bare "failed to X" leaves a real failure
// without a trace on either side. logArgs add locating context (session ID).
func (h *rpcMethodHandler) replyInternalError(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, message string, err error, logArgs ...any) {
	sendInternalError(ctx, conn, h.log.With(logArgs...), id, message, err)
}

func sendInternalError(ctx context.Context, conn *jsonrpc2.Conn, log *slog.Logger, id jsonrpc2.ID, message string, err error) {
	log.Error(message, "error", err)
	sendError(ctx, conn, log, id, jsonrpc2.CodeInternalError, message+": "+err.Error(), nil)
}

func (h *rpcMethodHandler) replyError(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, code int64, message string) {
	h.replyErrorData(ctx, conn, id, code, message, nil)
}

// replyErrorData is replyError with a data member, for the errors a client is
// expected to act on rather than only display. The message still says the whole
// thing: data is the machine-readable half, not the only half.
func (h *rpcMethodHandler) replyErrorData(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, code int64, message string, data any) {
	sendError(ctx, conn, h.log, id, code, message, data)
}

// sendError is the reply behind every error, for handlers that run on a
// cluster's connections as well as a server's.
//
// data has to be marshalable — SetError panics otherwise — which is why every
// caller passes a type declared in the rpc package rather than something
// assembled here.
func sendError(ctx context.Context, conn *jsonrpc2.Conn, log *slog.Logger, id jsonrpc2.ID, code int64, message string, data any) {
	err := &jsonrpc2.Error{
		Code:    code,
		Message: message,
	}
	if data != nil {
		err.SetError(data)
	}
	if replyErr := conn.ReplyWithError(ctx, id, err); replyErr != nil {
		log.Error("failed to send error response", "error", replyErr)
	}
}

func unmarshalParams(req *jsonrpc2.Request, v interface{}) error {
	if req.Params == nil {
		return errors.New("params required")
	}
	return json.Unmarshal(*req.Params, v)
}

type unsubscribeParams struct {
	ID string `json:"id"`
}

// subscriptionID reads the client-chosen subscription id out of a *.subscribe
// request that carries nothing else. ok=false means the request was not even
// that and has already been answered; an id that is missing or unusable is the
// watcher's to refuse (see replySubscriptionIDError), not this function's.
func (h *rpcMethodHandler) subscriptionID(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) (id string, ok bool) {
	var params rpc.SubscribeParams
	if err := unmarshalParams(req, &params); err != nil {
		h.replyError(ctx, conn, req.ID, jsonrpc2.CodeInvalidParams, "invalid params")
		return "", false
	}
	return params.ID, true
}

// replySubscriptionIDError answers a subscribe whose subscription id the client
// got wrong — missing, or one it is already using — and reports whether err was
// such a case. Both are invalid params rather than internal errors: the id in a
// *.subscribe request belongs to the client (see
// watch.BaseWatcher.AddSubscription), so only the client can supply a usable one.
func (h *rpcMethodHandler) replySubscriptionIDError(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, err error) bool {
	return sendSubscriptionIDError(ctx, conn, h.log, id, err)
}

func sendSubscriptionIDError(ctx context.Context, conn *jsonrpc2.Conn, log *slog.Logger, id jsonrpc2.ID, err error) bool {
	if !errors.Is(err, watch.ErrSubscriptionIDRequired) && !errors.Is(err, watch.ErrSubscriptionIDInUse) {
		return false
	}
	sendError(ctx, conn, log, id, jsonrpc2.CodeInvalidParams, err.Error(), nil)
	return true
}

// replySubscriptionError answers a failed subscribe for a watcher whose only
// other failure is its own: an id the client got wrong is invalid params,
// anything else is the server failing to read the snapshot it owes the reply.
func (h *rpcMethodHandler) replySubscriptionError(ctx context.Context, conn *jsonrpc2.Conn, id jsonrpc2.ID, err error, message string, logArgs ...any) {
	sendSubscriptionError(ctx, conn, h.log.With(logArgs...), id, err, message)
}

func sendSubscriptionError(ctx context.Context, conn *jsonrpc2.Conn, log *slog.Logger, id jsonrpc2.ID, err error, message string) {
	if sendSubscriptionIDError(ctx, conn, log, id, err) {
		return
	}
	sendInternalError(ctx, conn, log, id, message, err)
}

func (h *rpcMethodHandler) handleWatcherUnsubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, watcher watch.Watcher, logName string) {
	handleUnsubscribe(ctx, conn, req, watcher, h.state.subscriptions, logName, h.log)
}

// handleUnsubscribe answers a *.unsubscribe for watcher, whose subscriptions
// on this connection subs keeps.
func handleUnsubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, watcher watch.Watcher, subs *Subscriptions, logName string, log *slog.Logger) {
	var params unsubscribeParams
	if err := unmarshalParams(req, &params); err != nil {
		sendError(ctx, conn, log, req.ID, jsonrpc2.CodeInvalidParams, "invalid params", nil)
		return
	}
	if params.ID == "" {
		sendError(ctx, conn, log, req.ID, jsonrpc2.CodeInvalidParams, "id is required", nil)
		return
	}

	watcher.Unsubscribe(params.ID)
	subs.Untrack(params.ID, watcher)
	log.Debug("unsubscribed", "watcher", logName, "watchId", params.ID)

	if err := conn.Reply(ctx, req.ID, struct{}{}); err != nil {
		log.Error("failed to send "+logName+" unsubscribe response", "error", err)
	}
}
