package worktree

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/pockode/server/agentrole"
	"github.com/pockode/server/session"
	"github.com/pockode/server/settings"
	"github.com/pockode/server/work"
)

// WorkStarter implements work.WorkStartHandler by creating a session
// and sending a kickoff message via the main worktree.
type WorkStarter struct {
	worktreeManager *Manager
	agentRoleStore  agentrole.Store
	settingsStore   *settings.Store
}

func NewWorkStarter(wm *Manager, ars agentrole.Store, ss *settings.Store) *WorkStarter {
	return &WorkStarter{
		worktreeManager: wm,
		agentRoleStore:  ars,
		settingsStore:   ss,
	}
}

// HandleWorkStart creates a session and sends the kickoff message for a
// work item that has already been claimed (status=active, sessionID set).
// If a session with the same ID already exists (restart case), it skips
// session creation and sends a restart message instead.
func (s *WorkStarter) HandleWorkStart(ctx context.Context, w work.Work, opening *work.Opening) error {
	wt, err := s.worktreeManager.Get(w.Worktree)
	if err != nil {
		return fmt.Errorf("get worktree %q: %w", w.Worktree, err)
	}
	defer s.worktreeManager.Release(wt)

	// Check if session already exists to distinguish restart from fresh start.
	_, sessionExists, err := wt.SessionStore.Get(w.SessionID)
	if err != nil {
		return fmt.Errorf("check session: %w", err)
	}

	// Read only now, after everything that can take time, so that the message
	// quotes the work and the role as they are when it is built.
	content, err := opening.Read(ctx)
	if err != nil {
		return fmt.Errorf("read work %s: %w", w.ID, err)
	}
	if content.AgentRoleID == "" {
		return fmt.Errorf("work %s has no agent_role_id", w.ID)
	}
	role, found, err := s.agentRoleStore.Get(content.AgentRoleID)
	if err != nil {
		return fmt.Errorf("get agent role: %w", err)
	}
	if !found {
		return fmt.Errorf("agent role %q not found", content.AgentRoleID)
	}

	if sessionExists {
		// Deliberately not re-applying the role's engine: a session owns its own
		// agent, model and effort from the moment it is created, and editing the
		// role afterwards must not reach back into conversations already running.
		return s.sendRestart(ctx, wt, content, role)
	}
	return s.createAndSendKickoff(ctx, wt, content, role)
}

// engineSource names the places a session's rejected engine has to be fixed.
// The role alone when it named the whole engine, and the global defaults as
// well as soon as they filled anything in — pointing only at the role would send
// the user looking for a value that is not on it.
func engineSource(role agentrole.AgentRole, resolved session.Engine) string {
	source := fmt.Sprintf("agent role %q (%s)", role.Name, role.ID)
	if resolved != role.Engine() {
		source += " with the global defaults applied"
	}
	return source
}

func (s *WorkStarter) sendRestart(ctx context.Context, wt *Worktree, content work.OpeningContent, role agentrole.AgentRole) error {
	w := content.Work
	msg := work.BuildRestartMessage(content, &role.RolePrompt, role.Steps)
	meta := work.NewMessageMeta(w, w.CurrentStep+1, len(role.Steps))
	if err := wt.ChatClient.SendSystemMessage(ctx, w.SessionID, msg, work.MessageSubtypeRestart, meta); err != nil {
		return fmt.Errorf("send restart message: %w", err)
	}
	return nil
}

func (s *WorkStarter) createAndSendKickoff(ctx context.Context, wt *Worktree, content work.OpeningContent, role agentrole.AgentRole) error {
	w := content.Work
	steps := role.Steps
	defaults := s.settingsStore.Get()

	engine := defaults.ResolveEngine(role.Engine())
	spec := session.CreateSpec{
		AgentType: engine.AgentType,
		Mode:      defaults.DefaultMode,
		Model:     engine.Model,
		Effort:    engine.Effort,
	}
	if _, err := wt.SessionStore.Create(ctx, w.SessionID, spec); err != nil {
		// The work item is not what has to be fixed: a model the server has since
		// retired sits on the role or in the global defaults and breaks every work
		// started with it, so the error names wherever the engine came from.
		return fmt.Errorf("create session for %s: %w", engineSource(role, engine), err)
	}

	if err := wt.SessionStore.Update(ctx, w.SessionID, w.Title); err != nil {
		slog.Warn("failed to set session title", "sessionId", w.SessionID, "error", err)
	}

	msg := work.BuildKickoffMessageWithSteps(content, &role.RolePrompt, steps)
	meta := work.NewMessageMeta(w, w.CurrentStep+1, len(steps))
	if err := wt.ChatClient.SendSystemMessage(ctx, w.SessionID, msg, work.MessageSubtypeKickoff, meta); err != nil {
		if delErr := wt.SessionStore.Delete(ctx, w.SessionID); delErr != nil {
			slog.Error("failed to clean up session after kickoff failure", "sessionId", w.SessionID, "error", delErr)
		}
		return fmt.Errorf("send kickoff message: %w", err)
	}

	return nil
}
