package process

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/pockode/server/agent"
	"github.com/pockode/server/session"
)

// HelperSpec is one call a feature is about to make to an AI CLI, to be
// recorded as a helper session (docs/helper-sessions.md).
type HelperSpec struct {
	session.HelperSpec
	// Prompt is exactly what the CLI is handed.
	Prompt string
	// ProfileID is the account the CLI runs as, stamped onto an auth failure
	// or a usage limit the run reports, as a session's process stamps its own.
	ProfileID string
}

// HelperRun writes one call's record into its helper session. It is not a
// Process: no CLI is kept for the session, so nothing here is leased, reaped
// or resumed, and the session never has an entry in the manager's processes.
// The feature runs the CLI itself and hands what it saw here, through the
// session's sequencer like any session's records, so a client watching the
// session sees the run as it happens.
//
// Its methods are safe to call from the goroutine reading the CLI and the one
// that started it; End is the last call. They take no context: what they write
// already happened, and the runs a caller gave up on — its context cancelled
// — are exactly the ones whose record matters most.
type HelperRun struct {
	manager   *Manager
	sessionID string
	profileID string

	activateOnce sync.Once
	// endedMu is held across the check of ended and the write it allows, so
	// an event that passed the check cannot land after End's process_ended.
	endedMu sync.Mutex
	// ended is set by End: anything the reader hands over afterwards would
	// open a turn after the run's process_ended that nothing ends, as
	// Process.acceptsTurnInput guards a closed process against.
	ended bool
}

// StartHelper creates the helper session for a call and records its prompt,
// which opens the session's one turn. The feature calls it once the CLI is
// about to start: a call that fails before then made no AI call and leaves no
// session behind.
func (m *Manager) StartHelper(ctx context.Context, spec HelperSpec) (*HelperRun, error) {
	meta, err := m.sessionStore.CreateHelper(ctx, uuid.NewString(), spec.HelperSpec)
	if err != nil {
		return nil, err
	}
	run := &HelperRun{manager: m, sessionID: meta.ID, profileID: spec.ProfileID}

	// The message, then the turn it opens, in that order as a sent message is
	// (chat.Client.sendEvent): the turn_started names the message above it.
	// The session exists now, so its prompt and turn are written whatever
	// becomes of ctx; a session left without them would record nothing.
	// Their errors, and Record's, are not dropped unseen: the sequencer logs a
	// failed write and shows whoever watches the session a "could not save"
	// warning, as for any session's process.
	ctx = context.WithoutCancel(ctx)
	at := time.Now()
	prompt := agent.MessageEvent{
		Content:    spec.Prompt,
		Origin:     agent.MessageOriginSystem,
		MessageID:  uuid.NewString(),
		ObservedAt: at,
	}
	_, _ = m.stream.Append(ctx, meta.ID, prompt.ToRecord())
	_, _ = m.stream.Advance(ctx, meta.ID, session.TurnInput{Signal: session.SignalPrompt, MessageID: prompt.MessageID, At: at}, nil, nil)
	return run, nil
}

// HelperRecorder records the one-shot runs a feature makes, each as a helper
// session of its own; feature is the session's HelperFor.
func (m *Manager) HelperRecorder(feature string) agent.OneShotRecorder {
	return helperRecorder{manager: m, feature: feature}
}

type helperRecorder struct {
	manager *Manager
	feature string
}

var _ agent.OneShotRecording = (*HelperRun)(nil)

func (r helperRecorder) StartRecording(ctx context.Context, run agent.OneShotRun) (agent.OneShotRecording, error) {
	helper, err := r.manager.StartHelper(ctx, HelperSpec{
		HelperSpec: session.HelperSpec{
			For:       r.feature,
			AgentType: run.AgentType,
			Model:     run.Model,
			Effort:    run.Effort,
		},
		Prompt:    run.Prompt,
		ProfileID: run.ProfileID,
	})
	if err != nil {
		// Not a nil *HelperRun inside a non-nil interface.
		return nil, err
	}
	return helper, nil
}

// SessionID is the helper session's id.
func (r *HelperRun) SessionID() string { return r.sessionID }

// Record writes one event the CLI produced, as a session's process would
// (Process.handleEvent): content into the history and its effect on the turn,
// live events onto the stream only. A run's own ending — the CLI reporting it
// is done or has failed — ends the turn here.
//
// What a session's process adds that a helper has no use for is left out:
// nothing is announced as a process state, so the session is never marked
// unread, and no work or permission reviewer listens to a helper's turn.
func (r *HelperRun) Record(event agent.AgentEvent) {
	r.endedMu.Lock()
	defer r.endedMu.Unlock()
	if r.ended {
		return
	}
	r.record(event)
}

func (r *HelperRun) record(event agent.AgentEvent) {
	ctx := context.Background()
	event = agent.ObserveAt(event, time.Now())
	event = stampProfile(event, r.profileID)
	if event.EventType().ActivatesSession() {
		r.activateOnce.Do(func() {
			if err := r.manager.sessionStore.Activate(ctx, r.sessionID); err != nil && !errors.Is(err, session.ErrSessionNotFound) {
				slog.Error("failed to activate helper session", "sessionId", r.sessionID, "error", err)
			}
		})
	}

	wire := event.Encode()
	record, _ := wire.(agent.Record)
	if in, ok := turnInputFor(event); ok {
		_, _ = r.manager.stream.Advance(ctx, r.sessionID, in, record, nil)
	} else if record != nil {
		_, _ = r.manager.stream.Append(ctx, r.sessionID, record)
	}
	if live, ok := wire.(agent.LiveEvent); ok {
		r.manager.stream.Publish(r.sessionID, live)
	}
}

// AddUsage records what the CLI reported the run consumed.
func (r *HelperRun) AddUsage(report session.UsageReport) {
	err := r.manager.sessionStore.AddUsage(context.Background(), r.sessionID, report)
	if err != nil && !errors.Is(err, session.ErrSessionNotFound) {
		slog.Error("failed to record helper session usage", "sessionId", r.sessionID, "error", err)
	}
}

// End records how the call ended and closes the run; runErr is what running
// the CLI returned (agent.OneShotRunner's error), nil when it answered — not
// the feature's own verdict on the answer, which is not recorded.
//
// A failure the CLI already reported as its turn's ending is in the history
// in its own words and is not written twice. One it did not report is written
// here, so every failed run says why: the run stopped on a tool call, the CLI
// exiting without an answer, the CLI refusing for its credentials, and the
// caller cancelling it or running out of time, which abort the turn rather
// than fail it — the run was taken away, not finished.
//
// The run ends with process_ended, as any session's process does, since its
// CLI is gone: that also aborts a turn nothing above ended.
func (r *HelperRun) End(runErr error) {
	r.endedMu.Lock()
	defer r.endedMu.Unlock()
	if r.ended {
		return
	}
	r.ended = true
	if ending := r.unreportedEnding(runErr); ending != nil {
		r.record(ending)
	}
	r.record(agent.ProcessEndedEvent{})
}

// unreportedEnding is the event that says why the run failed, when the
// history does not say so yet; nil when there is nothing to add.
func (r *HelperRun) unreportedEnding(runErr error) agent.AgentEvent {
	if runErr == nil {
		return nil
	}
	meta, found, err := r.manager.sessionStore.Get(r.sessionID)
	if err != nil {
		slog.Error("failed to read helper session to record its failure", "sessionId", r.sessionID, "error", err)
		return nil
	}
	if !found {
		return nil
	}
	if !meta.Turn.Open && (meta.Turn.LastOutcome == session.OutcomeFailed || meta.Turn.LastOutcome == session.OutcomeAuthFailed) {
		// The CLI's own failure ended the turn; it is already recorded.
		return nil
	}
	// A turn the CLI ended as interrupted says nothing of why: an error
	// result with an abort terminal_reason is parsed as an interruption, and
	// the caller's error is the only account of it.

	var authFailure *agent.AuthFailure
	var authErr *agent.OneShotAuthError
	if errors.As(runErr, &authErr) {
		authFailure = &agent.AuthFailure{Agent: authErr.Agent}
	}
	switch {
	case errors.Is(runErr, context.Canceled):
		return agent.WarningEvent{Message: "The call was cancelled."}
	case errors.Is(runErr, context.DeadlineExceeded):
		return agent.WarningEvent{Message: "The call timed out."}
	case !meta.Turn.Open:
		// The CLI said it was done, and the call failed anyway: a warning,
		// since an error would end a turn that has already ended. It keeps
		// the auth failure, so the user can still be offered a sign-in.
		return agent.WarningEvent{Message: runErr.Error(), AuthFailure: authFailure}
	default:
		return agent.ErrorEvent{Error: runErr.Error(), AuthFailure: authFailure}
	}
}
