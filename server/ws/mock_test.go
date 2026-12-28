package ws

// TODO: This mock is too complex (fake, not mock). Consider simplifying
// by using function injection or restructuring tests to control behavior directly.

import (
	"context"
	"errors"
	"sync"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

var errMockSessionClosed = errors.New("mock session closed")

type mockSession struct {
	owner         *mockAgent
	sessionID     string
	events        chan agent.AgentEvent
	messageQueue  chan string
	ctx           context.Context
	closed        chan struct{}
	closeOnce     sync.Once
	interruptCh   chan struct{}
	interruptOnce sync.Once
}

func (s *mockSession) Events() <-chan agent.AgentEvent {
	return s.events
}

// SendMessage records the prompt before handing it off. Recording it on the
// consumer side instead would leave every "was the agent asked to do X?"
// assertion racing the consumer goroutine, since the RPC that triggered the
// send returns as soon as the prompt is queued.
func (s *mockSession) SendMessage(prompt agent.Prompt) error {
	s.owner.recordMessage(s.sessionID, prompt.Text)

	select {
	case s.messageQueue <- prompt.Text:
		return nil
	case <-s.closed:
		return errMockSessionClosed
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// emit puts one event on the stream, the way a CLI would, outside the canned
// replay Start does. It is how a test gets a session that is *actually* blocked
// on a prompt: an answer to a request the session is not waiting on is refused
// (process.ErrRequestNotPending), so fabricating the request id is no longer a
// way to exercise answering.
func (s *mockSession) emit(event agent.AgentEvent) {
	select {
	case s.events <- event:
	case <-s.ctx.Done():
	}
}

func (s *mockSession) SendPermissionResponse(data agent.PermissionRequestData, _ agent.PermissionChoice) error {
	return nil
}

func (s *mockSession) DenyPermissionWithMessage(agent.PermissionRequestData, string) error {
	return nil
}

func (s *mockSession) SendInterrupt() error {
	s.interruptOnce.Do(func() {
		close(s.interruptCh)
	})
	return nil
}

// Close leaves messageQueue open: the engine sends from goroutines of its own,
// so a send can still be under way when a test tears down, and on a closed
// channel it would panic and take the whole package with it.
func (s *mockSession) Close() {
	s.closeOnce.Do(func() { close(s.closed) })
}

type startCall struct {
	sessionID string
	resume    bool
	mode      session.Mode
	htmlFirst bool
}

type mockAgent struct {
	events    []agent.AgentEvent
	startErr  error
	sessionID string

	mu                sync.Mutex
	messages          []string
	messagesBySession map[string][]string
	sessions          map[string]*mockSession
	startCalls        []startCall
}

func (m *mockAgent) recordMessage(sessionID, prompt string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.messages = append(m.messages, prompt)
	if m.messagesBySession == nil {
		m.messagesBySession = make(map[string][]string)
	}
	m.messagesBySession[sessionID] = append(m.messagesBySession[sessionID], prompt)
}

func (m *mockAgent) sentMessages() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.messages...)
}

func (m *mockAgent) sentMessagesFor(sessionID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.messagesBySession[sessionID]...)
}

func (m *mockAgent) sessionFor(sessionID string) *mockSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[sessionID]
}

func (m *mockAgent) starts() []startCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]startCall(nil), m.startCalls...)
}

// forkableMockAgent is a mockAgent that can be forked. Implementing
// agent.SessionForker is the whole declaration, so the plain mockAgent — the one
// the tests that have nothing to do with forking use — cannot be forked at all.
type forkableMockAgent struct{ *mockAgent }

func (forkableMockAgent) ForkSupport() agent.ForkSupport { return agent.ForkFromAnyMessage }

// ForkSession carries nothing across, the answer that leaves the fork's warning
// in the new session's history.
func (forkableMockAgent) ForkSession(context.Context, agent.ForkOptions) (bool, error) {
	return false, nil
}

// attachmentMockAgent is a mockAgent whose sessions take files, as both CLIs'
// do (agent.AttachmentReceiver). The plain mockAgent's do not, which is how the
// refusal for an agent that cannot is reached.
type attachmentMockAgent struct{ *mockAgent }

type attachmentReceivingSession struct{ *mockSession }

func (attachmentReceivingSession) ReceivesAttachments() {}

func (m attachmentMockAgent) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	sess, err := m.mockAgent.Start(ctx, opts)
	if err != nil {
		return nil, err
	}
	return attachmentReceivingSession{sess.(*mockSession)}, nil
}

func (m *mockAgent) Start(ctx context.Context, opts agent.StartOptions) (agent.Session, error) {
	m.mu.Lock()
	m.startCalls = append(m.startCalls, startCall{sessionID: opts.SessionID, resume: opts.Resume, mode: opts.Mode, htmlFirst: opts.HTMLFirst})
	m.mu.Unlock()

	if m.startErr != nil {
		return nil, m.startErr
	}

	eventsChan := make(chan agent.AgentEvent, 100)
	messageQueue := make(chan string, 10)

	effectiveSessionID := opts.SessionID
	if effectiveSessionID == "" {
		effectiveSessionID = m.sessionID
	}
	if effectiveSessionID == "" {
		effectiveSessionID = "mock-session-default"
	}

	sess := &mockSession{
		owner:        m,
		sessionID:    effectiveSessionID,
		events:       eventsChan,
		messageQueue: messageQueue,
		ctx:          ctx,
		closed:       make(chan struct{}),
		interruptCh:  make(chan struct{}),
	}

	m.mu.Lock()
	if m.sessions == nil {
		m.sessions = make(map[string]*mockSession)
	}
	m.sessions[effectiveSessionID] = sess
	m.mu.Unlock()

	go func() {
		defer close(eventsChan)

		for {
			select {
			case <-messageQueue:
				for _, event := range m.events {
					select {
					case eventsChan <- event:
					case <-ctx.Done():
						return
					}
				}

				hasDone := false
				for _, e := range m.events {
					if _, ok := e.(agent.DoneEvent); ok {
						hasDone = true
						break
					}
				}
				if !hasDone {
					select {
					case eventsChan <- agent.DoneEvent{}:
					case <-ctx.Done():
						return
					}
				}

			case <-sess.closed:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	return sess, nil
}
