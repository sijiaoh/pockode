package ws

import (
	"context"
	"log/slog"

	"github.com/pockode/server/internal/lanaddr"
	"github.com/pockode/server/rpc"
	"github.com/pockode/server/watch"
	"github.com/sourcegraph/jsonrpc2"
)

// LANAddresses serves the lan_addresses namespace — lan_addresses.subscribe
// and lan_addresses.unsubscribe, pushing lan_addresses.changed — for a process
// listening on port. A pockode server and a cluster share it; each owns one
// lanaddr.Monitor and calls Changed from its onChange.
type LANAddresses struct {
	watcher *watch.LANAddressWatcher
}

// NewLANAddresses serves read's addresses beside port. read is a
// lanaddr.Monitor's Addresses. Stop it when the connections are gone.
func NewLANAddresses(read func() ([]lanaddr.Address, error), port int) *LANAddresses {
	watcher := watch.NewLANAddressWatcher(read, port)
	watcher.Start()
	return &LANAddresses{watcher: watcher}
}

// Changed pushes the addresses to every subscribed client; it never blocks.
func (l *LANAddresses) Changed() { l.watcher.Changed() }

func (l *LANAddresses) Stop() { l.watcher.Stop() }

// HandleSubscribe answers with the addresses now and follows them over
// notifier; subs gives the subscription back when the connection closes.
func (l *LANAddresses) HandleSubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, notifier watch.Notifier, subs *Subscriptions, log *slog.Logger) {
	var params rpc.SubscribeParams
	if err := unmarshalParams(req, &params); err != nil {
		sendError(ctx, conn, log, req.ID, jsonrpc2.CodeInvalidParams, "invalid params", nil)
		return
	}

	addrs, err := l.watcher.Subscribe(params.ID, notifier)
	if err != nil {
		sendSubscriptionError(ctx, conn, log, req.ID, err, "failed to subscribe to lan addresses")
		return
	}
	subs.Track(params.ID, l.watcher)

	if err := conn.Reply(ctx, req.ID, addrs); err != nil {
		log.Error("failed to send lan_addresses.subscribe response", "error", err)
	}
	l.watcher.Resend()
}

func (l *LANAddresses) HandleUnsubscribe(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request, subs *Subscriptions, log *slog.Logger) {
	handleUnsubscribe(ctx, conn, req, l.watcher, subs, "lan addresses", log)
}
