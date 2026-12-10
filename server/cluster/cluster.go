package cluster

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/agent/claude"
	"github.com/pockode/server/agent/codex"
	"github.com/pockode/server/authguard"
	"github.com/pockode/server/authsession"
	"github.com/pockode/server/cloudlogin"
	"github.com/pockode/server/cluster/node"
	"github.com/pockode/server/internal/lanaddr"
	"github.com/pockode/server/internal/netutil"
	"github.com/pockode/server/internal/restart"
	"github.com/pockode/server/internal/shutdown"
	"github.com/pockode/server/logger"
	"github.com/pockode/server/relay"
	"github.com/pockode/server/startup"
	"github.com/pockode/server/ws"
)

const DefaultPort = 9871

type Config struct {
	// Port is where the search for a free port starts (netutil.ListenAvailable);
	// the one bound is handed to Restarter.KeepPort.
	Port     int
	Password string
	// PasswordDeprecationWarning is logged once at startup when the password
	// arrived through a deprecated flag or environment variable. It is carried
	// in rather than logged by the caller because logging is only configured
	// below, inside Run.
	PasswordDeprecationWarning string
	DataDir                    string
	RelayEnabled               bool
	RelayFrontendPort          int
	CloudURL                   string
	Version                    string
	DevMode                    bool
	// Restarter is how the cluster restarts itself, and where it finds the
	// executable it starts its nodes from. Run decides only whether the
	// shutdown ends in a restart; the caller performs it once Run has returned
	// and Restarter.Pending says so.
	Restarter *restart.Restarter
}

func Run(cfg Config) error {
	if cfg.Password == "" {
		return fmt.Errorf("password is required")
	}

	// The log is not rotated: only the holder of a data-directory lock may
	// rotate it (see logger.File), and a cluster takes none. Its nodes are
	// servers and rotate their own.
	logger.Init(logger.Config{
		DataDir: cfg.DataDir,
		DevMode: cfg.DevMode,
	})

	// Held from here and served on as is: see netutil.ListenAvailable.
	listener, err := netutil.ListenAvailable(cfg.Port)
	if err != nil {
		return fmt.Errorf("failed to listen: %w", err)
	}
	// Every return before Serve would otherwise leave the port held.
	defer listener.Close()
	port := netutil.ListenerPort(listener)
	cfg.Restarter.KeepPort(port)

	log := slog.Default().With("mode", "cluster")
	if cfg.PasswordDeprecationWarning != "" {
		log.Warn(cfg.PasswordDeprecationWarning)
	}
	log.Info("starting cluster mode", "port", port, "dataDir", cfg.DataDir, "relayEnabled", cfg.RelayEnabled, "devMode", cfg.DevMode)
	updater := ws.NewReleaseUpdater(log, cfg.Restarter.Program(), cfg.Version)

	nodeStore, err := node.NewFileStore(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("failed to create node store: %w", err)
	}

	processManager := node.NewProcessManager(cfg.Restarter.Program().Path)

	// A cluster authenticates its own frontend exactly as a server does, out of
	// its own data directory; the nodes it starts keep their own, separate
	// sessions.
	sessions, err := authsession.NewStore(cfg.DataDir, cfg.Password)
	if err != nil {
		return fmt.Errorf("failed to create session store: %w", err)
	}

	// Cluster mode never runs an AI CLI itself, but the nodes it starts are this
	// same executable and inherit this environment (nodeEnv only swaps the password
	// and sets the node marker), so they search the same PATH and the same install
	// directories.
	// Checking here is the only place the answer reaches the user: nodes are
	// started detached, so their own banners go to a log nobody is watching.
	agentStatuses := agent.CheckBinaries(log, claude.Binary, codex.Binary)

	// The cluster's own lockout, shared by every place it checks the password;
	// the nodes it starts each keep theirs.
	passwordGuard := authguard.New()

	// One store for the relay and the cloud link service, nil on a system
	// with no configuration directory to keep cloud.json in.
	cloudCredentials := relay.DefaultCloudCredentials(log)
	var cloudLinks *cloudlogin.Service
	var relayManager *relay.Manager
	// Assigned before the relay starts, so OnRemoteURLChange never sees it
	// unset.
	var wsHandler *wsHandler
	remoteURL := func() string { return "" }
	if cfg.RelayEnabled {
		relayCfg := relay.Config{
			CloudURL:         cfg.CloudURL,
			DataDir:          cfg.DataDir,
			ClientVersion:    cfg.Version,
			Password:         cfg.Password,
			PasswordGuard:    passwordGuard,
			Sessions:         sessions,
			CloudCredentials: cloudCredentials,
			// A cluster has no working directory of its own; its data
			// directory is what tells one apart from another.
			Instance: relay.NewInstance(relay.InstanceCluster, cfg.DataDir),
			OnRemoteURLChange: func(url string) {
				startup.PrintRemoteURLChanged(url)
				wsHandler.remoteURLChanged()
			},
			OnAccountChange: func() {
				if cloudLinks != nil {
					cloudLinks.RelayAccountChanged()
				}
			},
		}

		frontendPort := port
		if cfg.RelayFrontendPort != 0 {
			frontendPort = cfg.RelayFrontendPort
		}
		relayManager = relay.NewManager(relayCfg, port, frontendPort, log)
		remoteURL = relayManager.RemoteURL
	}
	// Before the relay starts: OnAccountChange is called from within Start.
	if cloudCredentials != nil {
		cloudLinks = cloudlogin.NewService(cfg.CloudURL, cloudCredentials, cloudlogin.RelayOf(relayManager), log)
	}

	// Polls the network interfaces for the LAN URLs of the cluster and of its
	// nodes, which listen on the same machine; started only once wsHandler,
	// which its onChange wakes, is assigned.
	lanMonitor := lanaddr.NewMonitor(func() { wsHandler.lanAddressesChanged() })
	wsHandler = newWSHandler(cfg.Password, passwordGuard, sessions, cfg.Version, cfg.DevMode, nodeStore, processManager, cfg.Restarter, updater, cloudLinks, lanMonitor.Addresses, port, remoteURL, log)
	lanMonitor.Start()
	handler := newHandler(cfg.Password, passwordGuard, sessions, cfg.DevMode, wsHandler)

	srv := &http.Server{
		Handler: handler,
	}

	if relayManager != nil {
		url, err := relayManager.Start(context.Background())
		if err != nil {
			return fmt.Errorf("failed to start relay: %w", err)
		}
		log.Info("remote access enabled", "url", url)
	}

	// Fetch announcement from cloud
	announcement := relay.NewClient(cfg.CloudURL).GetAnnouncement(context.Background())

	// Read at print time rather than kept from Start: the announcement fetch
	// above gives the relay time to move, and announce it, first.
	remote := remoteURL()
	var account relay.Account
	if relayManager != nil {
		account = relayManager.Account()
	}

	// Display startup banner
	localURL := fmt.Sprintf("http://localhost:%d", port)
	banner := startup.BannerOptions{
		Version:          cfg.Version,
		LocalURL:         localURL,
		RemoteURL:        remote,
		LAN:              startup.ReadLANURLs(cfg.DevMode, lanMonitor.Addresses, port),
		CloudEmail:       account.Email,
		CloudLinkInvalid: account.LinkInvalid(),
		CloudNotAttached: account.NotAttached(),
		Announcement:     announcement,
		Agents:           agentStatuses,
	}
	startup.PrintBanner(banner)
	startup.PrintScanQRCode(banner)

	startup.PrintFooter()

	exitRequests := shutdown.Listen()
	go cfg.Restarter.Watch(exitRequests.Restarts())

	shutdownDone := make(chan struct{})
	go func() {
		// Whichever request is taken here decides how the shutdown ends: an
		// exit request drops a restart that was accepted while it was taken.
		restarting := false
		select {
		case <-exitRequests.Done():
			cfg.Restarter.Close()
		case <-cfg.Restarter.Requested():
			restarting = true
		}
		// Restore the default handling, so a second Ctrl+C aborts a shutdown
		// that is taking too long.
		exitRequests.Stop()

		// The nodes are separate processes and are left running either way: a
		// restarted cluster finds them again through their server.json.
		log.Info("shutting down cluster server", "restart", restarting)
		// Close the relay before draining srv, not after: every relayed request
		// is served by srv, so a tunnel still delivering traffic into a server
		// that has stopped accepting would turn those requests into errors, and
		// long-lived relayed WebSockets would hold Shutdown until its deadline.
		if relayManager != nil {
			relayManager.Stop()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Error("server shutdown error", "error", err)
		}
		// Before the connections: an install under way is stopped short of
		// its replacement (or its replacement awaited), so closing them does
		// not wait out its timeout on a handler still installing.
		updater.Close()
		lanMonitor.Stop()
		wsHandler.stop()
		// A link flow ends with the cluster, but one the user has already
		// approved is let finish saving or revoking its token, and an unlink
		// under way finishes deleting cloud.json.
		if cloudLinks != nil {
			cloudLinks.Close()
		}
		if err := sessions.Flush(); err != nil {
			log.Error("failed to persist sessions", "error", err)
		}
		close(shutdownDone)
	}()

	log.Info("cluster server started", "port", port)
	if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("server error: %w", err)
	}
	<-shutdownDone
	log.Info("cluster server stopped")
	return nil
}
