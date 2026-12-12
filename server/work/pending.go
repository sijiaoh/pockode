package work

import (
	"context"
	"errors"
	"log/slog"
)

// ErrUpdatesInFlight is ClaimPendingUpdates refusing because another delivery
// of the work's updates is under way. It is kept apart from "nothing pending"
// because a caller deciding what else to send needs to know: a notice is on
// its way and will start a turn of its own.
var ErrUpdatesInFlight = errors.New("a delivery of this work's updates is in flight")

// pendingState is what a work's agent has not been told yet: for each thing a
// notified change touched, the store revision of the latest such change. It is
// state, not a queue of messages — three edits of a body leave one entry, and
// the notice built from it carries the body as it is now, never as it was at
// each edit.
//
// A work with nothing undelivered has no entry at all: a successful delivery
// drops everything it covered, and what is left — changes made while the
// notice was being sent — is what the next delivery is for.
type pendingState struct {
	Title    int64                  `json:"title,omitempty"`
	Body     int64                  `json:"body,omitempty"`
	Comments map[string]pendingRevs `json:"comments,omitempty"`
}

// pendingRevs is one comment's undelivered state. Added is the revision of
// its notified creation, zero when it was created without notify or that
// creation has been delivered — which is how a delivery tells a comment the
// agent is meeting for the first time from an edit of one it may have read.
type pendingRevs struct {
	Changed int64 `json:"changed"`
	Added   int64 `json:"added,omitempty"`
}

func (p *pendingState) empty() bool {
	return p.Title == 0 && p.Body == 0 && len(p.Comments) == 0
}

// newerThan reports whether p holds anything changed after rev.
func (p *pendingState) newerThan(rev int64) bool {
	if p.Title > rev || p.Body > rev {
		return true
	}
	for _, c := range p.Comments {
		if c.Changed > rev {
			return true
		}
	}
	return false
}

// dropUpTo forgets everything changed at or before rev. A comment changed
// again after rev stays — and if its creation is what was delivered, it stays
// as an edit.
func (p *pendingState) dropUpTo(rev int64) {
	if p.Title <= rev {
		p.Title = 0
	}
	if p.Body <= rev {
		p.Body = 0
	}
	for id, c := range p.Comments {
		if c.Changed <= rev {
			delete(p.Comments, id)
			continue
		}
		if c.Added <= rev {
			c.Added = 0
			p.Comments[id] = c
		}
	}
}

func (p *pendingState) clone() *pendingState {
	out := *p
	if p.Comments != nil {
		out.Comments = make(map[string]pendingRevs, len(p.Comments))
		for id, c := range p.Comments {
			out.Comments[id] = c
		}
	}
	return &out
}

// PendingUpdates is what one delivery tells a work's agent: the work's
// title and body as they are now, each only if a notified change touched it,
// and the comments a notified change added or edited, with their current text,
// oldest first. It is a claim as well as content — see
// FileStore.ClaimPendingUpdates — and is handed back to
// FileStore.SettlePendingUpdates as it was received.
type PendingUpdates struct {
	WorkID   string
	Title    *string
	Body     *string
	Comments []PendingComment
	claim    inflightClaim
}

// inflightClaim identifies one outstanding claim. upTo is the store revision
// it was taken at: a successful delivery covers every change up to it and none
// after. seq tells apart two claims taken at the same revision — one settled
// undelivered and the next taken with nothing changed in between — so a stale
// settle cannot end the claim that replaced it.
type inflightClaim struct {
	upTo int64
	seq  uint64
}

// PendingComment is one comment in a delivery. Edited is false only for a
// comment created with notify and not delivered since: the agent has not been
// told of it in any form. A comment created without notify and later edited
// with notify is an edit, whether or not the agent ever read it.
type PendingComment struct {
	Comment
	Edited bool
}

// markLocked records a notified change to one of a work's things at a new
// store revision. Caller holds worksMu for writing and persists afterwards;
// the returned undo puts the state back if that persist fails.
func (s *FileStore) markLocked(workID string, mark func(p *pendingState, rev int64)) (undo func()) {
	prevRevision := s.revision
	prevState, had := s.pending[workID]
	if had {
		prevState = prevState.clone()
	}

	s.revision++
	p, ok := s.pending[workID]
	if !ok {
		p = &pendingState{}
		s.pending[workID] = p
	}
	mark(p, s.revision)

	return func() {
		s.revision = prevRevision
		if had {
			s.pending[workID] = prevState
		} else {
			delete(s.pending, workID)
		}
	}
}

// HasPendingUpdates reports whether a work has notified changes its agent has
// not been told of and no delivery is already carrying. A change made while a
// delivery is in flight counts: the in-flight notice does not contain it.
func (s *FileStore) HasPendingUpdates(id string) (bool, error) {
	s.worksMu.RLock()
	defer s.worksMu.RUnlock()

	return s.hasPendingLocked(id), nil
}

func (s *FileStore) hasPendingLocked(id string) bool {
	p, ok := s.pending[id]
	if !ok {
		return false
	}
	return p.newerThan(s.inflight[id].upTo)
}

// ClaimPendingUpdates takes a work's undelivered changes for one delivery.
// ok is false when there is nothing to deliver. While another delivery for the
// work is in flight it fails with ErrUpdatesInFlight: that one's settle
// reports whether anything arrived meanwhile, so whoever holds it sends the
// rest, and two changes landing together cannot both send the same notice.
//
// Nothing is forgotten by claiming. Every claim must be settled — delivered or
// not — or the work's updates stay claimed until the server restarts; the
// claim itself is kept only in memory, so a restart mid-send simply delivers
// again rather than losing the notice.
func (s *FileStore) ClaimPendingUpdates(_ context.Context, id string) (PendingUpdates, bool, error) {
	s.worksMu.Lock()
	defer s.worksMu.Unlock()

	if _, busy := s.inflight[id]; busy {
		return PendingUpdates{}, false, ErrUpdatesInFlight
	}
	idx := s.findIndex(id)
	if idx < 0 {
		return PendingUpdates{}, false, ErrWorkNotFound
	}
	p, ok := s.pending[id]
	if !ok || p.empty() {
		return PendingUpdates{}, false, nil
	}

	w := s.works[idx]
	s.claimSeq++
	u := PendingUpdates{WorkID: id, claim: inflightClaim{upTo: s.revision, seq: s.claimSeq}}
	if p.Title > 0 {
		title := w.Title
		u.Title = &title
	}
	if p.Body > 0 {
		body := w.Body
		u.Body = &body
	}
	for _, c := range s.comments {
		if revs, ok := p.Comments[c.ID]; ok {
			u.Comments = append(u.Comments, PendingComment{Comment: c, Edited: revs.Added == 0})
		}
	}
	s.inflight[id] = u.claim
	return u, true, nil
}

// SettlePendingUpdates ends a claim. delivered says whether the notice reached
// the agent: only then is what it carried forgotten; otherwise everything
// stays pending for the next delivery. more reports whether the work has
// undelivered changes after this — ones made while the claim was out, or
// all of them again when the delivery failed — for the caller to decide
// whether to try again now.
//
// An error means the delivered state could not be saved; it stays pending,
// and the agent may be told the same thing twice rather than not at all.
func (s *FileStore) SettlePendingUpdates(_ context.Context, claim PendingUpdates, delivered bool) (more bool, err error) {
	s.worksMu.Lock()
	defer s.worksMu.Unlock()

	// Only the claim that is out may end it. Settling one twice, or one
	// already settled, must not release a later claim and let a third
	// delivery carry what that one is carrying.
	if cur, out := s.inflight[claim.WorkID]; !out || cur != claim.claim {
		return s.hasPendingLocked(claim.WorkID), nil
	}
	delete(s.inflight, claim.WorkID)
	p, ok := s.pending[claim.WorkID]
	if !ok || !delivered {
		return s.hasPendingLocked(claim.WorkID), nil
	}

	prev := p.clone()
	p.dropUpTo(claim.claim.upTo)
	if p.empty() {
		delete(s.pending, claim.WorkID)
	}
	if err := s.persistIndex(); err != nil {
		s.pending[claim.WorkID] = prev
		return true, err
	}
	return s.hasPendingLocked(claim.WorkID), nil
}

// RestorePendingUpdates marks everything a delivered claim carried as pending
// again, at a new revision: the title and body if it carried them, and each of
// its comments still there — as new again if it went as new, since the agent
// has still not met it. Something changed since is pending already and stays
// so. A work deleted meanwhile has nothing left to tell.
func (s *FileStore) RestorePendingUpdates(_ context.Context, delivered PendingUpdates) error {
	s.worksMu.Lock()
	defer s.worksMu.Unlock()

	if s.findIndex(delivered.WorkID) < 0 {
		return nil
	}
	exists := make(map[string]bool, len(delivered.Comments))
	for _, c := range s.comments {
		exists[c.ID] = true
	}
	undo := s.markLocked(delivered.WorkID, func(p *pendingState, rev int64) {
		if delivered.Title != nil {
			p.Title = rev
		}
		if delivered.Body != nil {
			p.Body = rev
		}
		for _, c := range delivered.Comments {
			if !exists[c.ID] {
				continue
			}
			if p.Comments == nil {
				p.Comments = map[string]pendingRevs{}
			}
			revs := p.Comments[c.ID]
			revs.Changed = rev
			if !c.Edited && revs.Added == 0 {
				revs.Added = rev
			}
			p.Comments[c.ID] = revs
		}
	})
	if p := s.pending[delivered.WorkID]; p.empty() {
		delete(s.pending, delivered.WorkID)
	}
	if err := s.persistIndex(); err != nil {
		undo()
		return err
	}
	return nil
}

// claimForMessage claims a work's undelivered changes for a message that is
// about to go to its agent anyway — a kickoff, a restart, a reopen — so the
// changes ride on it instead of following as a notice of their own. nil when
// there is nothing to carry, including when another delivery already has it:
// that one will send it. Whatever is returned must be passed to
// settleForMessage once the message has or has not gone.
//
// A failure is logged rather than returned: the message is worth sending
// without the changes, which stay pending for the next delivery.
func claimForMessage(ctx context.Context, store Store, workID string) *PendingUpdates {
	u, ok, err := store.ClaimPendingUpdates(ctx, workID)
	if err != nil && !errors.Is(err, ErrUpdatesInFlight) {
		slog.Warn("failed to claim a work's undelivered changes", "workId", workID, "error", err)
	}
	if !ok {
		return nil
	}
	return &u
}

// settleForMessage ends a claim claimForMessage took, and reports whether
// changes the message did not carry are pending: ones that landed while it
// was on its way, for the caller to have sent once it went. A nil claim is
// nothing, and a settle that could not be saved reports none, so a store that
// keeps failing is not asked again in a loop.
func settleForMessage(ctx context.Context, store Store, u *PendingUpdates, delivered bool) (more bool) {
	if u == nil {
		return false
	}
	more, err := store.SettlePendingUpdates(ctx, *u, delivered)
	if err != nil {
		slog.Warn("failed to record a delivery of a work's changes; they may be told again",
			"workId", u.WorkID, "delivered", delivered, "error", err)
		return false
	}
	return more
}
