package ws

import (
	"context"
	"log/slog"

	"github.com/pockode/server/rpc"
	"github.com/pockode/server/watch"
	"github.com/sourcegraph/jsonrpc2"
)

// RemoteURL serves the remote_url namespace — remote_url.subscribe and
// remote_url.unsubscribe, pushing remote_url.changed — for a process the relay
// may serve. A pockode server and a cluster share it; each calls Changed from
// its relay's OnRemoteURLChange.
type RemoteURL struct {
	read    func() string
	watcher *watch.RemoteURLWatcher
}

// NewRemoteURL follows read, which is read live wherever the URL is exposed:
// renewing the relay credentials can move the process to a new subdomain. read
// returns "" while there is no relay. Stop it when the connections are gone.
func NewRemoteURL(read func() string) *RemoteURL {
	watcher := watch.NewRemoteURLWatcher(read)
	watcher.Start()
	return &RemoteURL{read: read, watcher: watcher}
}

// Current is the remote URL now, "" without remote access.
func (r *RemoteURL) Current() string { return r.read() }

// Changed pushes the URL to every subscribed client; it never blocks.
func (r *RemoteURL) Changed() { r.watcher.Changed() }

func (r *RemoteURL) Stop() { r.watcher.Stop() }

// HandleSubscribe answers with the URL now and follows it over notifier; subs
// gives the subscription back when the connection closes.
func (r *RemoteURL) HandleSubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, notifier watch.Notifier, subs *Subscriptions, log *slog.Logger) {
	var params rpc.SubscribeParams
	if err := unmarshalParams(req, &params); err != nil {
		sendError(ctx, conn, log, req.ID, jsonrpc2.CodeInvalidParams, "invalid params", nil)
		return
	}

	remoteURL, err := r.watcher.Subscribe(params.ID, notifier)
	if err != nil {
		sendSubscriptionError(ctx, conn, log, req.ID, err, "failed to subscribe to remote url")
		return
	}
	subs.Track(params.ID, r.watcher)

	if err := conn.Reply(ctx, req.ID, rpc.RemoteURLSubscribeResult{RemoteURL: remoteURL}); err != nil {
		log.Error("failed to send remote_url.subscribe response", "error", err)
	}
	r.watcher.Resend()
}

func (r *RemoteURL) HandleUnsubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, subs *Subscriptions, log *slog.Logger) {
	handleUnsubscribe(ctx, conn, req, r.watcher, subs, "remote url", log)
}
