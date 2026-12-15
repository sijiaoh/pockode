package cliauth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pockode/server/agent"
	"github.com/pockode/server/cliprofile"
	"github.com/pockode/server/session"
)

// QuotaState is what a plan usage read came to. See docs/cli-quota-ui.md.
type QuotaState string

const (
	// QuotaOK is a CLI that answered with its limits; Windows may still be
	// empty.
	QuotaOK QuotaState = "ok"
	// QuotaNotApplicable is an account with no plan limits to report: an API
	// key, Bedrock, Vertex.
	QuotaNotApplicable QuotaState = "not_applicable"
	// QuotaUnavailable is a read that failed, with Error saying why. It is never
	// folded into QuotaNotApplicable or an empty QuotaOK: either would tell the
	// user their quota is untouched exactly when nobody knows.
	QuotaUnavailable QuotaState = "unavailable"
)

// Quota is one account's plan usage limits, as its CLI reported them.
type Quota struct {
	State QuotaState `json:"state"`
	// Windows are the limits the CLI reported, and only those: the all-models
	// windows from shortest to longest, then the scoped ones (OrderWindows).
	Windows []QuotaWindow `json:"windows,omitempty"`
	// Credits is a prepaid balance, sent only when it is above zero or
	// unlimited.
	Credits *QuotaCredits `json:"credits,omitempty"`
	// WorkspaceLimit is set while the account's business workspace stops it —
	// a fact about the whole account, so no window is Reached for it.
	WorkspaceLimit *QuotaWorkspaceLimit `json:"workspace_limit,omitempty"`
	// Error is why, with QuotaUnavailable.
	Error string `json:"error,omitempty"`
}

// QuotaWindow is one limit. Its name is not sent: the client writes it from
// DurationMins, so the CLIs' words for the same window cannot disagree on
// screen.
type QuotaWindow struct {
	DurationMins int `json:"duration_mins"`
	// Scope is the model the limit is for ("Opus"); empty for the all-models
	// window.
	Scope string `json:"scope,omitempty"`
	// UsedPercent is the figure to show, 0–100 and not clamped: a CLI reporting
	// more than 100 is shown as reported.
	UsedPercent float64    `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
	// Reached is the CLI's own signal that the window is used up. The client
	// never compares UsedPercent with 100, because on neither CLI is the
	// percentage that signal.
	Reached bool `json:"reached"`
}

// QuotaCredits is a prepaid balance.
type QuotaCredits struct {
	// Balance is the CLI's string, shown as given.
	Balance   string `json:"balance,omitempty"`
	Unlimited bool   `json:"unlimited"`
}

// QuotaWorkspaceLimitKind is what ran out in the workspace.
type QuotaWorkspaceLimitKind string

const (
	// QuotaWorkspaceCredits is the workspace's credits running out.
	QuotaWorkspaceCredits QuotaWorkspaceLimitKind = "credits"
	// QuotaWorkspaceUsage is a usage limit the workspace sets being reached.
	QuotaWorkspaceUsage QuotaWorkspaceLimitKind = "usage"
)

// QuotaWorkspaceRole is the signed-in user's place in the workspace, which
// says who can lift the limit: an owner themselves, a member only by asking
// the owner.
type QuotaWorkspaceRole string

const (
	QuotaWorkspaceOwner  QuotaWorkspaceRole = "owner"
	QuotaWorkspaceMember QuotaWorkspaceRole = "member"
)

// QuotaWorkspaceLimit is a business workspace stopping the account.
type QuotaWorkspaceLimit struct {
	Kind QuotaWorkspaceLimitKind `json:"kind"`
	Role QuotaWorkspaceRole      `json:"role"`
}

// QuotaReader is a Provider that can read its account's plan usage limits.
// It is a separate interface so that a CLI gains the read by implementing it,
// and one that does not answers QuotaUnavailable instead of failing to build.
type QuotaReader interface {
	// Quota reads the limits of profileID, bounding its own time as Status
	// does. It returns only the states it actually read — QuotaOK or
	// QuotaNotApplicable; every failure is an error, which the Service turns
	// into QuotaUnavailable carrying its message, so it has to say what went
	// wrong in words the user can act on. Windows need not be ordered.
	Quota(ctx context.Context, profileID string) (Quota, error)
}

// UnavailableQuota is the answer of a read that failed with err.
func UnavailableQuota(err error) Quota {
	return Quota{State: QuotaUnavailable, Error: err.Error()}
}

// Quota reads the plan usage limits of profile of agentType afresh, under the
// same per-profile lock as a status read: starting the CLI may refresh its
// OAuth token and write the credentials back.
//
// A read that went wrong is not an error but QuotaUnavailable with the reason,
// as a status read that went wrong is StateUnavailable. The only errors are
// ErrUnknownAgent, cliprofile.ErrNotFound for a profile the CLI does not have,
// and ErrShuttingDown.
func (s *Service) Quota(ctx context.Context, agentType session.AgentType, profile cliprofile.Selector) (Quota, error) {
	p, ok := s.providers[agentType]
	if !ok {
		return Quota{}, fmt.Errorf("%w: %q", ErrUnknownAgent, agentType)
	}
	if err := s.profiles.Check(agentType, profile); err != nil {
		return Quota{}, err
	}
	reader, ok := p.(QuotaReader)
	if !ok {
		return UnavailableQuota(fmt.Errorf("Pockode cannot read %s's plan usage limits yet", agentType)), nil
	}
	profileID, err := s.profiles.Resolve(agentType, profile)
	if err != nil {
		s.logQuotaFailure(ctx, agentType, profileID, err)
		return UnavailableQuota(err), nil
	}
	ctx, end, err := s.beginCommand(ctx)
	if err != nil {
		return Quota{}, err
	}
	defer end()

	unlock, busy, err := s.lockUnlessBusy(ctx, agentType, profileID)
	if err != nil {
		return UnavailableQuota(err), nil
	}
	if busy != nil {
		// The client does not ask while a sign-in or an update runs, but one
		// can start between its status read and this.
		if busy.State == StateUpdating {
			return UnavailableQuota(fmt.Errorf("%s %w", agentType, ErrUpdating)), nil
		}
		return UnavailableQuota(fmt.Errorf("a sign-in to %s is in progress", agentType)), nil
	}
	defer unlock()

	q, err := reader.Quota(ctx, profileID)
	if err != nil {
		s.logQuotaFailure(ctx, agentType, profileID, err)
		return UnavailableQuota(err), nil
	}
	OrderWindows(q.Windows)
	return q, nil
}

// OrderWindows puts windows in the order the client draws them: the
// all-models windows from shortest to longest, then the scoped ones, likewise
// by duration. Windows that tie keep the CLI's order.
func OrderWindows(windows []QuotaWindow) {
	slices.SortStableFunc(windows, func(a, b QuotaWindow) int {
		scoped := func(w QuotaWindow) int {
			if w.Scope != "" {
				return 1
			}
			return 0
		}
		return cmp.Or(
			cmp.Compare(scoped(a), scoped(b)),
			cmp.Compare(a.DurationMins, b.DurationMins),
		)
	})
}

// logQuotaFailure logs a quota that could not be read, as logReadFailure does
// a status.
func (s *Service) logQuotaFailure(ctx context.Context, agentType session.AgentType, profileID string, err error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	var notFound *agent.BinaryNotFoundError
	if errors.As(err, &notFound) {
		return
	}
	s.log.Warn("could not read AI CLI plan usage limits", "cli", agentType, "profile", profileID, "error", err)
}
