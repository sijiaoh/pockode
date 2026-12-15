package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/pockode/server/cliauth"
)

const methodRateLimitsRead = "account/rateLimits/read"

// defaultLimitID is the snapshot of the limits every model draws on; any
// other key in rateLimitsByLimitId is a limit of its own for one model.
const defaultLimitID = "codex"

// quotaRetryDelay is the pause before an empty answer is asked again. A
// variable so tests need not sit through it.
var quotaRetryDelay = time.Second

// errNoRateLimits is an answer whose every snapshot has neither window.
var errNoRateLimits = errors.New("codex reported no usage limit windows for this account")

var _ cliauth.QuotaReader = (*Auth)(nil)

// Quota implements cliauth.QuotaReader through account/rateLimits/read, on an
// app-server of its own as every Auth call is, within authTimeout. Codex never
// answers QuotaNotApplicable: an account that has no ChatGPT plan is refused
// the read ("codex account authentication required to read rate limits",
// measured), which is a failure like any other — and the client does not ask
// for such an account. See docs/cli-quota-ui.md#codex.
func (a *Auth) Quota(ctx context.Context, profileID string) (cliauth.Quota, error) {
	ctx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()

	c, err := a.start(ctx, profileID)
	if err != nil {
		return cliauth.Quota{}, err
	}
	defer c.close()

	q, err := a.readRateLimits(ctx, c)
	if !errors.Is(err, errNoRateLimits) {
		return q, err
	}
	// An empty answer is asked again once, on the same app-server, before it
	// is called a failure: drawn as "no limits" it would say the quota is
	// untouched exactly when nobody knows.
	select {
	case <-time.After(quotaRetryDelay):
	case <-ctx.Done():
		return cliauth.Quota{}, cliauth.TimeoutError(ctx, ctx.Err(), "codex "+methodRateLimitsRead, authTimeout)
	}
	return a.readRateLimits(ctx, c)
}

func (a *Auth) readRateLimits(ctx context.Context, c *authClient) (cliauth.Quota, error) {
	result, err := c.call(ctx, methodRateLimitsRead, map[string]any{})
	if err != nil {
		if isUnsupportedMethod(err) {
			return cliauth.Quota{}, errors.New("this codex CLI cannot report its plan usage limits (account/rateLimits/read arrived in codex 0.48.0); update codex and try again")
		}
		return cliauth.Quota{}, cliauth.TimeoutError(ctx, err, "codex "+methodRateLimitsRead, authTimeout)
	}
	return parseRateLimits(a.log, result)
}

// rateLimitsResponse is account/rateLimits/read's answer, as of codex-cli
// 0.172.0. rateLimits is the single-bucket view; rateLimitsByLimitId holds it
// too, beside one snapshot per model that has limits of its own. The schema
// lets rateLimitsByLimitId be null, and then rateLimits is all there is.
type rateLimitsResponse struct {
	RateLimits          *rateLimitSnapshot            `json:"rateLimits"`
	RateLimitsByLimitID map[string]*rateLimitSnapshot `json:"rateLimitsByLimitId"`
}

type rateLimitSnapshot struct {
	LimitName       *string          `json:"limitName"`
	NormalModelSlug *string          `json:"normalModelSlug"`
	Primary         *rateLimitWindow `json:"primary"`
	Secondary       *rateLimitWindow `json:"secondary"`
	Credits         *creditsSnapshot `json:"credits"`
	// RateLimitReachedType is set while this snapshot's limits stop the account:
	// rateLimitReached, or one of workspaceLimits.
	RateLimitReachedType *string `json:"rateLimitReachedType"`
}

// rateLimitReached is the rateLimitReachedType of a window used up. Any type
// this server does not know is read as it too: it still says the account is
// stopped, and a new reason must not turn a stopped account into an untouched
// one.
const rateLimitReached = "rate_limit_reached"

// workspaceLimits are the rateLimitReachedTypes of a business workspace
// stopping the account (the schema's closed enum on codex-cli 0.172.0). They
// mark no window: the account is usually short of 100% on every one, and
// marking the fullest would name a window that is not the cause.
var workspaceLimits = map[string]cliauth.QuotaWorkspaceLimit{
	"workspace_owner_credits_depleted":     {Kind: cliauth.QuotaWorkspaceCredits, Role: cliauth.QuotaWorkspaceOwner},
	"workspace_member_credits_depleted":    {Kind: cliauth.QuotaWorkspaceCredits, Role: cliauth.QuotaWorkspaceMember},
	"workspace_owner_usage_limit_reached":  {Kind: cliauth.QuotaWorkspaceUsage, Role: cliauth.QuotaWorkspaceOwner},
	"workspace_member_usage_limit_reached": {Kind: cliauth.QuotaWorkspaceUsage, Role: cliauth.QuotaWorkspaceMember},
}

type rateLimitWindow struct {
	UsedPercent        *float64 `json:"usedPercent"`
	WindowDurationMins *int     `json:"windowDurationMins"`
	// ResetsAt is Unix seconds.
	ResetsAt *int64 `json:"resetsAt"`
}

type creditsSnapshot struct {
	Unlimited bool    `json:"unlimited"`
	Balance   *string `json:"balance"`
}

var errRateLimitsShape = errors.New("codex's account/rateLimits/read answer does not have the shape Pockode reads; this Codex version may report its usage limits differently")

// parseRateLimits turns account/rateLimits/read's answer into a Quota. Every
// failure is an error — the Service's "unavailable" — and an answer with no
// window at all is errNoRateLimits, never an empty QuotaOK, unless it carries
// a workspace limit.
//
// A window is classified by its windowDurationMins alone, never by being
// primary or secondary: which slot a window is in is not a promise about which
// window it is. One without a duration is left out and logged rather than
// drawn under a guessed one; windows reported with none of them drawable are a
// failure, not an empty QuotaOK.
func parseRateLimits(log *slog.Logger, result json.RawMessage) (cliauth.Quota, error) {
	var resp rateLimitsResponse
	if err := json.Unmarshal(result, &resp); err != nil {
		return cliauth.Quota{}, fmt.Errorf("%w: %v", errRateLimitsShape, err)
	}
	snapshots := resp.RateLimitsByLimitID
	if len(snapshots) == 0 {
		if resp.RateLimits == nil {
			return cliauth.Quota{}, fmt.Errorf("%w: no rateLimits", errRateLimitsShape)
		}
		snapshots = map[string]*rateLimitSnapshot{defaultLimitID: resp.RateLimits}
	}

	// The default snapshot first, then the others by key, so that windows the
	// Service's ordering ties keep one order from read to read.
	ids := slices.SortedFunc(maps.Keys(snapshots), func(a, b string) int {
		return cmp.Or(-cmp.Compare(boolInt(a == defaultLimitID), boolInt(b == defaultLimitID)), cmp.Compare(a, b))
	})

	q := cliauth.Quota{State: cliauth.QuotaOK, Windows: []cliauth.QuotaWindow{}}
	reported := false
	for _, id := range ids {
		snap := snapshots[id]
		if snap == nil {
			continue
		}
		if id == defaultLimitID {
			q.Credits = shownCredits(snap.Credits)
		}
		var windows []cliauth.QuotaWindow
		for _, w := range []*rateLimitWindow{snap.Primary, snap.Secondary} {
			if w == nil {
				continue
			}
			reported = true
			if w.UsedPercent == nil {
				return cliauth.Quota{}, fmt.Errorf("%w: a window of %q has no usedPercent", errRateLimitsShape, id)
			}
			if w.WindowDurationMins == nil || *w.WindowDurationMins <= 0 {
				log.Warn("skipping a Codex usage limit window with no duration", "limitId", id)
				continue
			}
			qw := cliauth.QuotaWindow{
				DurationMins: *w.WindowDurationMins,
				Scope:        snapshotScope(id, snap),
				UsedPercent:  *w.UsedPercent,
			}
			if w.ResetsAt != nil {
				t := time.Unix(*w.ResetsAt, 0).UTC()
				qw.ResetsAt = &t
			}
			windows = append(windows, qw)
		}
		if snap.RateLimitReachedType != nil && *snap.RateLimitReachedType != "" {
			reachedType := *snap.RateLimitReachedType
			if limit, ok := workspaceLimits[reachedType]; ok {
				// The default snapshot comes first, so it is the one kept.
				if q.WorkspaceLimit == nil {
					q.WorkspaceLimit = &limit
				} else if *q.WorkspaceLimit != limit {
					log.Warn("a second Codex workspace limit is not shown", "limitId", id, "type", reachedType)
				}
			} else {
				if reachedType != rateLimitReached {
					log.Warn("an unknown Codex rateLimitReachedType is read as a reached window", "limitId", id, "type", reachedType)
				}
				if len(windows) == 0 {
					log.Warn("a Codex usage limit is reached but has no window to show it on", "limitId", id, "type", reachedType)
				}
				markReached(windows)
			}
		}
		q.Windows = append(q.Windows, windows...)
	}
	// A workspace limit is an answer even with no window beside it: Codex has
	// said what stops the account, so it is not the empty answer that leaves
	// the quota unknown.
	if q.WorkspaceLimit != nil {
		return q, nil
	}
	if !reported {
		return cliauth.Quota{}, errNoRateLimits
	}
	if len(q.Windows) == 0 {
		return cliauth.Quota{}, fmt.Errorf("%w: no window has a duration", errRateLimitsShape)
	}
	return q, nil
}

// snapshotScope names the model a snapshot's limits are for, or "" for the
// default snapshot's, which every model draws on.
func snapshotScope(id string, snap *rateLimitSnapshot) string {
	if id == defaultLimitID {
		return ""
	}
	for _, name := range []*string{snap.LimitName, snap.NormalModelSlug} {
		if name != nil && *name != "" {
			return *name
		}
	}
	return id
}

// markReached marks the window that stopped the account. Codex says that a
// snapshot's limits are reached, not which of its windows is: it is the
// fullest one — at 100% beside one that is not, the one at 100%. Several at
// the same figure are all marked. Whether any window is reached is Codex's
// word alone; the percentage only says which.
func markReached(windows []cliauth.QuotaWindow) {
	if len(windows) == 0 {
		return
	}
	fullest := slices.MaxFunc(windows, func(a, b cliauth.QuotaWindow) int {
		return cmp.Compare(a.UsedPercent, b.UsedPercent)
	}).UsedPercent
	for i := range windows {
		if windows[i].UsedPercent == fullest {
			windows[i].Reached = true
		}
	}
}

// shownCredits is the credit balance to show: only one above zero or
// unlimited, since a zero balance on a plan that does not use credits is
// nothing to show. A balance that is not a number is not shown either, rather
// than shown as something it may not be.
func shownCredits(c *creditsSnapshot) *cliauth.QuotaCredits {
	if c == nil {
		return nil
	}
	if c.Unlimited {
		return &cliauth.QuotaCredits{Unlimited: true}
	}
	if c.Balance == nil {
		return nil
	}
	if n, err := strconv.ParseFloat(*c.Balance, 64); err != nil || n <= 0 {
		return nil
	}
	return &cliauth.QuotaCredits{Balance: *c.Balance}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
