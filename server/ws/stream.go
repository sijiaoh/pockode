package ws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/sourcegraph/jsonrpc2"
)

// maxQueuedBytes bounds what a connection may have waiting behind the message
// being written; a message that would take it past this closes the connection
// instead. An empty queue accepts one message of any size, so none is too large
// to send.
//
// It bounds memory; catching a dead client is the job of writeTimeout and the
// ping. Hence bytes, not messages: bursts are thousands of small deltas, which
// a healthy client on a slow link must be able to fall behind on, while a
// handful of file reads hold far more than any message count would suggest.
//
// 16 MiB is maxClientMessage, the most a client can make the server hold on the
// way in.
const maxQueuedBytes = 16 << 20 // 16 MiB

// writeTimeout bounds a single message write. It is the web client's
// RPC_TIMEOUT_MS: a client that has not taken a message in that long has
// already given up on whatever it was waiting for. It bounds the whole message,
// not progress through it, so a link too slow to carry one large message (a
// file read's reply) in that time is closed on too — by which time the client
// has stopped waiting for that reply anyway.
const writeTimeout = 30 * time.Second

// pingInterval is how long a connection goes without a write before the stream
// pings the client, and pongTimeout how long the client then has to answer;
// one that does not is closed, which is what releases what the connection
// holds (worktree references, watcher subscriptions). Without this a client
// that vanished while nothing was being sent to it is noticed only by the next
// write, which on a relayed connection — a yamux stream, with no TCP keepalive
// under it — may never come.
//
// Both are about not mistaking a congested link for a dead one:
//
//   - Pinging only after pingInterval with no write keeps the ping from queuing
//     behind this side's own messages. The library gives a ping frame 5 s to be
//     written and closes the connection if it is not, so a ping sent while a
//     large reply is still draining would kill a slow but live link. A
//     connection that keeps being written to needs no ping: if the client is
//     dead, the buffers between here and it fill and writeTimeout closes it.
//   - The pong comes back behind whatever the client is itself still sending,
//     an upload for instance. pongTimeout is writeTimeout, which is the web
//     client's RPC timeout: a message the client has been sending for longer
//     than that is one whose request it has already given up on.
//
// A dead idle client is therefore closed at most pingInterval + pongTimeout
// after the last write to it.
const (
	pingInterval = 30 * time.Second
	pongTimeout  = writeTimeout
)

var (
	errWriteQueueFull = errors.New("websocket write queue full")
	errStreamClosed   = errors.New("websocket stream closed")
)

// WebSocketStream adapts coder/websocket to jsonrpc2.ObjectStream.
// It is safe for concurrent use.
//
// Writes are queued and sent by a goroutine of the stream's own, so WriteObject
// never waits on the network and a client that stops reading cannot hold up
// delivery to other connections. Why, and when such a client is closed on, is
// in docs/code/websocket-rpc.md, "Outbound Delivery".
type WebSocketStream struct {
	conn   *websocket.Conn
	log    *slog.Logger
	limits streamLimits
	// wake tells the writer the queue or the state changed. Buffered by one so
	// signalling never blocks and a signal sent while the writer is busy is not
	// lost.
	wake chan struct{}
	// done is closed when the writer exits, so that tests can check it does
	// not outlive its connection.
	done chan struct{}
	// Every write runs under writeCtx, so that abort ends the write in
	// progress once the stream gives up on the connection: cancelling never
	// blocks, unlike closing the connection (see discardLocked).
	writeCtx context.Context
	abort    context.CancelFunc

	queueMu     sync.Mutex // guards the fields below
	queue       [][]byte
	queuedBytes int
	closed      bool // no more messages are accepted
	flushing    bool // closed by Close: send what is queued, then close with closeCode
	closeCode   websocket.StatusCode
	closeReason string
}

// streamLimits are the budgets a stream holds its client to. Only tests set
// them to anything but defaultStreamLimits.
type streamLimits struct {
	maxQueuedBytes int
	writeTimeout   time.Duration
	pingInterval   time.Duration
	pongTimeout    time.Duration
}

var defaultStreamLimits = streamLimits{
	maxQueuedBytes: maxQueuedBytes,
	writeTimeout:   writeTimeout,
	pingInterval:   pingInterval,
	pongTimeout:    pongTimeout,
}

// NewWebSocketStream creates a new WebSocketStream from a websocket connection
// and starts its writer. The writer exits once the stream is closed, a write
// fails or the client stops answering pings; jsonrpc2 closes the stream
// whenever its connection ends.
//
// Pongs are read by the connection's reader, so the stream's ReadObject must
// be called continuously — as jsonrpc2 does — or the client reads as dead.
func NewWebSocketStream(conn *websocket.Conn, log *slog.Logger) *WebSocketStream {
	return newWebSocketStream(conn, log, defaultStreamLimits)
}

func newWebSocketStream(conn *websocket.Conn, log *slog.Logger, limits streamLimits) *WebSocketStream {
	writeCtx, abort := context.WithCancel(context.Background())
	s := &WebSocketStream{
		conn:     conn,
		log:      log,
		limits:   limits,
		wake:     make(chan struct{}, 1),
		done:     make(chan struct{}),
		writeCtx: writeCtx,
		abort:    abort,
	}
	go s.writeLoop()
	return s
}

// ReadObject reads a JSON object from the websocket connection.
func (s *WebSocketStream) ReadObject(v interface{}) error {
	_, data, err := s.conn.Read(context.Background())
	if err != nil {
		// Treat normal close frames as EOF so jsonrpc2 shuts down gracefully.
		// StatusServiceRestart is the client echoing the close that follows a
		// server.restart reply (see ServerControl.HandleRestart).
		switch websocket.CloseStatus(err) {
		case websocket.StatusNormalClosure, websocket.StatusGoingAway, websocket.StatusServiceRestart:
			return io.EOF
		}
		return err
	}
	return json.Unmarshal(data, v)
}

// WriteObject queues a JSON object for writing. It never blocks on the
// network; a queue that would overflow closes the connection instead.
func (s *WebSocketStream) WriteObject(v interface{}) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}

	s.queueMu.Lock()
	if s.closed {
		s.queueMu.Unlock()
		return errStreamClosed
	}
	if len(s.queue) > 0 && s.queuedBytes+len(data) > s.limits.maxQueuedBytes {
		queued := s.queuedBytes
		s.discardLocked()
		s.queueMu.Unlock()

		s.log.Warn("closing websocket: client is not keeping up", "queuedBytes", queued)
		s.signal()
		return errWriteQueueFull
	}
	s.queue = append(s.queue, data)
	s.queuedBytes += len(data)
	s.queueMu.Unlock()

	s.signal()
	return nil
}

// QueuedBytes is how much is queued and not yet written: how far behind the
// client is. A watcher that may send the latest state instead of every update
// reads it to skip a client that is not keeping up (watch.QueueReporter).
func (s *WebSocketStream) QueuedBytes() int {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return s.queuedBytes
}

// Close sends what is already queued and then closes the connection with a
// normal closure, so that a reply sent just before closing — an auth refusal —
// still reaches the client. It returns without waiting for either: jsonrpc2
// calls it while holding the lock every send takes.
func (s *WebSocketStream) Close() error {
	s.closeWith(websocket.StatusNormalClosure, "")
	return nil
}

// CloseAfterFlush is Close with a status of the caller's, and a way to wait:
// the channel it returns is closed once the close handshake is over — the
// client has answered the close frame, or the library gave up on it (5 s to
// write the frame, 5 s for the answer) — or the stream ended some other way.
// Messages queued ahead are written first, each within writeTimeout. A client that answered had received every
// message queued before the close, however many hops lie between: a relayed
// connection carries the frames in order and the close frame among them. That
// is what lets a reply that ends the server's life be known to have arrived.
//
// A stream already closed keeps the status it was closed with.
func (s *WebSocketStream) CloseAfterFlush(code websocket.StatusCode, reason string) <-chan struct{} {
	s.closeWith(code, reason)
	return s.done
}

func (s *WebSocketStream) closeWith(code websocket.StatusCode, reason string) {
	s.queueMu.Lock()
	if s.closed {
		s.queueMu.Unlock()
		return
	}
	s.closed = true
	s.flushing = true
	s.closeCode = code
	s.closeReason = reason
	s.queueMu.Unlock()

	s.signal()
}

// discardLocked gives up on the connection without flushing: there is no point
// sending more to a client that is not taking it. Refusing further messages
// keeps them from being accepted and silently lost before jsonrpc2 notices the
// connection is gone, and dropping the queue frees it now rather than when the
// stream is collected.
//
// Closing the connection is left to the writer. CloseNow can block: it waits
// for the read in progress to end, and on a connection relayed over a yamux
// stream closing does not end that read — only the peer's FIN does, or yamux's
// StreamCloseTimeout. Done from WriteObject, that would hold up the very caller
// the queue exists to keep moving.
func (s *WebSocketStream) discardLocked() {
	s.closed = true
	s.flushing = false
	s.queue = nil
	s.queuedBytes = 0
	s.abort()
}

func (s *WebSocketStream) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *WebSocketStream) writeLoop() {
	defer close(s.done)
	// The pinger is started here, on the writer, because what decides when to
	// ping is when the writer last wrote.
	p := pinger{pongs: make(chan bool, 1)}
	p.idle()
	for {
		data, ok := s.next(&p)
		if !ok {
			return
		}
		s.write(data)
		p.idle()
		if p.pinging {
			p.overtaken = true
		}
	}
}

// pinger is the writer's record of its liveness check. It belongs to the
// writer goroutine alone.
type pinger struct {
	// idleSince is when the writer last finished a write or a ping.
	idleSince time.Time
	// pinging is set while a ping is outstanding; its outcome arrives on
	// pongs, false if the pong did not arrive within pongTimeout.
	pinging bool
	pongs   chan bool
	// overtaken is set when the writer wrote a message while the ping was
	// outstanding. The ping goroutine may then have got the connection only
	// after that message had started, so the ping went out behind it and an
	// unanswered ping says nothing: the write is the check instead.
	overtaken bool
}

func (p *pinger) idle() {
	p.idleSince = time.Now()
}

// ping runs one ping and reports on pongs whether the pong arrived in time.
//
// Only the pong deadline passing counts against the client. Any other failure
// is not about it: the library giving up on the frame lock behind a message
// the writer started meanwhile (see pinger.overtaken), or the connection
// already closed (its read fails on its own).
func (s *WebSocketStream) ping(pongs chan<- bool) {
	ctx, cancel := context.WithTimeout(s.writeCtx, s.limits.pongTimeout)
	defer cancel()
	err := s.conn.Ping(ctx)
	pongs <- err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// next waits for the next message to write, pinging the client whenever it
// has waited pingInterval without one. It reports false when there is none
// left to write, having closed the connection: normally if Close asked for
// that, at once if the stream gave up on it.
func (s *WebSocketStream) next(p *pinger) ([]byte, bool) {
	for {
		s.queueMu.Lock()
		if len(s.queue) > 0 {
			data := s.queue[0]
			s.queue[0] = nil
			s.queue = s.queue[1:]
			s.queuedBytes -= len(data)
			s.queueMu.Unlock()
			return data, true
		}
		closed, flushing := s.closed, s.flushing
		code, reason := s.closeCode, s.closeReason
		s.queueMu.Unlock()

		if flushing {
			if err := s.conn.Close(code, reason); err != nil {
				s.log.Debug("websocket close handshake failed", "error", err)
			}
			return nil, false
		}
		if closed {
			s.conn.CloseNow()
			return nil, false
		}
		s.wait(p)
	}
}

// wait returns once the writer has something to look at: a wake-up, or the
// outcome of a ping, which gives up on the connection if it went unanswered.
func (s *WebSocketStream) wait(p *pinger) {
	var due <-chan time.Time
	if !p.pinging {
		timer := time.NewTimer(s.limits.pingInterval - time.Since(p.idleSince))
		defer timer.Stop()
		due = timer.C
	}
	select {
	case <-s.wake:
	case <-due:
		p.pinging = true
		go s.ping(p.pongs)
	case answered := <-p.pongs:
		overtaken := p.overtaken
		p.pinging, p.overtaken = false, false
		p.idle()
		if !answered && !overtaken {
			s.log.Warn("closing websocket: client did not answer a ping", "timeout", s.limits.pongTimeout)
			s.queueMu.Lock()
			s.discardLocked()
			s.queueMu.Unlock()
		}
	}
}

// write sends one message, and on failure gives up on the connection.
func (s *WebSocketStream) write(data []byte) {
	ctx, cancel := context.WithTimeout(s.writeCtx, s.limits.writeTimeout)
	defer cancel()
	err := s.conn.Write(ctx, websocket.MessageText, data)
	if err == nil {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		s.log.Warn("closing websocket: write timed out", "timeout", s.limits.writeTimeout)
	} else {
		s.log.Debug("websocket write failed", "error", err)
	}
	s.queueMu.Lock()
	s.discardLocked()
	s.queueMu.Unlock()
}

// Ensure WebSocketStream implements ObjectStream
var _ jsonrpc2.ObjectStream = (*WebSocketStream)(nil)
