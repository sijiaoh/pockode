package work

import (
	"context"
	"errors"
	"log/slog"
)

// Opening is a message that sets a work going — a kickoff, a restart, a
// reopen — from before the work turns active until the message has or has not
// gone.
//
// It holds the work's claim on undelivered changes all that time, even when
// there are none: a change landing meanwhile finds the claim out and sends no
// notice of its own ahead of the message. Read then decides which side of the
// message each change falls on. One made before Read is in what the message
// quotes and is settled with it; one made after stays pending and is sent once
// the message has gone. So none is missed, and none is told twice.
//
// The one exception is a work_updated notice still being sent from the work's
// previous run, which holds the claim instead. The message goes without one,
// and what that notice says may then be told a second time.
type Opening struct {
	store  Store
	workID string
	// claim is nil while another delivery holds the work's changes.
	claim *PendingUpdates
}

// NewOpening claims the work's undelivered changes for a message about to be
// prepared. Take it only for a work that is not active: a claim out on a
// running work reads to its turn's end as a notice on its way, and that end
// would send neither the notice nor a nudge. Every Opening must be settled.
func NewOpening(ctx context.Context, store Store, workID string) *Opening {
	o := &Opening{store: store, workID: workID}
	o.take(ctx)
	return o
}

// take tries to claim. A failure is logged rather than returned: the message
// is worth sending without the changes, which stay pending.
func (o *Opening) take(ctx context.Context) {
	u, err := o.store.ClaimForOpening(ctx, o.workID)
	if err != nil {
		if !errors.Is(err, ErrUpdatesInFlight) {
			slog.Warn("failed to claim a work's undelivered changes", "workId", o.workID, "error", err)
		}
		return
	}
	o.claim = &u
}

// OpeningContent is what an opening message quotes, read at one moment.
type OpeningContent struct {
	Recipient
	// Updates are the undelivered changes the message carries; nil when it has
	// no claim on them.
	Updates *PendingUpdates
}

// Read returns the work as it is now, with its undelivered changes. Call it
// immediately before building the message, and build from what it returns
// rather than from an earlier copy of the work.
func (o *Opening) Read(ctx context.Context) (OpeningContent, error) {
	if o.claim == nil {
		o.take(ctx) // the notice that held it may have gone by now
	}
	if o.claim == nil {
		w, found, err := o.store.Get(o.workID)
		if err != nil {
			return OpeningContent{}, err
		}
		if !found {
			return OpeningContent{}, ErrWorkNotFound
		}
		return OpeningContent{Recipient: recipientOf(o.store, w)}, nil
	}
	w, u, err := o.store.RenewClaim(ctx, *o.claim)
	if err != nil {
		return OpeningContent{}, err
	}
	o.claim = &u
	return OpeningContent{Recipient: recipientOf(o.store, w), Updates: &u}, nil
}

// Settle ends the claim. delivered says whether the message went. more reports
// whether changes it did not carry are pending, for the caller to have sent
// once it went. A settle that could not be saved reports none, so a store that
// keeps failing is not asked again in a loop.
func (o *Opening) Settle(ctx context.Context, delivered bool) (more bool) {
	if o.claim == nil {
		return false
	}
	u := *o.claim
	o.claim = nil
	more, err := o.store.SettlePendingUpdates(ctx, u, delivered)
	if err != nil {
		slog.Warn("failed to record a delivery of a work's changes; they may be told again",
			"workId", o.workID, "delivered", delivered, "error", err)
		return false
	}
	return more
}

// Recipient is the work a message goes to, with what the message names that
// the work's own record does not hold.
type Recipient struct {
	Work
	// StoryTitle is the title of the story a task belongs to. Empty when it
	// could not be read, which the message says.
	StoryTitle string
}

// recipientOf looks up what a message to w names besides w itself. A story
// that cannot be read does not hold the message back: its id is what the task
// reports to, and that is on the task.
func recipientOf(store Store, w Work) Recipient {
	r := Recipient{Work: w}
	if w.StoryID == "" {
		return r
	}
	story, found, err := store.Get(w.StoryID)
	if err != nil || !found {
		slog.Warn("could not read a task's story to name it in a message",
			"workId", w.ID, "storyId", w.StoryID, "found", found, "error", err)
		return r
	}
	r.StoryTitle = story.Title
	return r
}
