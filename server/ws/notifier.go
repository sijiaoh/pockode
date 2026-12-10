package ws

import (
	"context"

	"github.com/pockode/server/watch"
	"github.com/sourcegraph/jsonrpc2"
)

// JSONRPCNotifier adapts jsonrpc2.Conn to watch.Notifier interface.
type JSONRPCNotifier struct {
	conn *jsonrpc2.Conn
	// stream is what conn writes to, when the caller has it: how much it
	// still has queued is what QueuedBytes reports.
	stream jsonrpc2.ObjectStream
}

var (
	_ watch.Notifier      = (*JSONRPCNotifier)(nil)
	_ watch.QueueReporter = (*JSONRPCNotifier)(nil)
)

// NewJSONRPCNotifier makes a notifier for conn. stream is what conn runs on,
// or nil where the caller does not have it; a watcher then reads nothing as
// queued.
func NewJSONRPCNotifier(conn *jsonrpc2.Conn, stream jsonrpc2.ObjectStream) *JSONRPCNotifier {
	return &JSONRPCNotifier{conn: conn, stream: stream}
}

func (n *JSONRPCNotifier) Notify(ctx context.Context, notif watch.Notification) error {
	return n.conn.Notify(ctx, notif.Method, notif.Params)
}

// QueuedBytes is how much the connection has queued and not yet written.
func (n *JSONRPCNotifier) QueuedBytes() int {
	if q, ok := n.stream.(watch.QueueReporter); ok {
		return q.QueuedBytes()
	}
	return 0
}
