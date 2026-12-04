package authsession

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

const (
	// CapabilityTTL is how long a capability stays usable. Long enough that a
	// video watched to the end or a page left open does not lose its next
	// request partway; the client issues a new one when a load fails, so a
	// shorter life would cost nothing but a re-issue, and a longer one is more
	// time for a URL that leaked — through history, a log, a shared screenshot
	// — to stay good.
	CapabilityTTL = 4 * time.Hour
	// DefaultCapabilityLimit bounds the set authenticated clients can make the
	// server hold. It is one bound for all sessions: an app issues one per file
	// or page it shows, so every device together stays far below it within one
	// TTL, and a capability evicted early costs its holder only a re-issue.
	DefaultCapabilityLimit = 256
)

// ErrSessionNotLive refuses to issue a capability for a session the store no
// longer holds: it would be dead on arrival.
var ErrSessionNotLive = errors.New("session is not live")

// Capabilities are bearer credentials for one thing each, carried where a
// header cannot be: in the URL a browser element loads by itself. G is what a
// capability grants; this package keeps it without looking at it.
//
// A capability is bound to the session that issued it and lives no longer
// than that session, so whatever ends a session — idling out, eviction, a
// changed password — ends its capabilities with it. Unlike a Ticket it is used
// any number of times until CapabilityTTL. As with sessions and tickets, a
// capability is kept only in memory, so a restart revokes every one, and
// looked up by its SHA-256 — kept as itself only while IssueShared may hand it
// out again.
//
// The zero value is not usable; use NewCapabilities.
type Capabilities[G any] struct {
	sessions *Store
	now      func() time.Time
	limit    int

	capabilitiesMu sync.Mutex
	// by capability hash
	capabilities map[string]capability[G]
	// shared is, by sharedKey, the token IssueShared hands out for that key —
	// the one place a capability is kept as itself rather than as its hash,
	// since handing it out again is the point.
	shared map[string]string
}

type capability[G any] struct {
	session string // hash of the issuing session's token
	expiry  time.Time
	grant   G
	// shared is the sharedKey this capability is handed out under, empty if
	// it is not (or no longer) handed out again.
	shared string
	// handedOut is when it was last issued or handed out again, which is what
	// eviction goes by: a shared capability still being handed out is one a
	// client is still showing.
	handedOut time.Time
}

// NewCapabilities holds at most DefaultCapabilityLimit capabilities.
func NewCapabilities[G any](sessions *Store) *Capabilities[G] {
	return NewCapabilitiesWithLimit[G](sessions, DefaultCapabilityLimit)
}

// NewCapabilitiesWithLimit holds at most limit capabilities, evicting the
// oldest beyond it. A separate set with a bound of its own is how one kind of
// capability is kept from evicting another's.
func NewCapabilitiesWithLimit[G any](sessions *Store, limit int) *Capabilities[G] {
	return &Capabilities[G]{
		sessions:     sessions,
		now:          time.Now,
		limit:        limit,
		capabilities: make(map[string]capability[G]),
		shared:       make(map[string]string),
	}
}

// Issue returns a new capability granting grant for as long as sessionToken
// stays a live session, and the moment it expires even if the session does
// not. It is URL-safe, so it can be a path segment.
func (c *Capabilities[G]) Issue(sessionToken string, grant G) (string, time.Time, error) {
	session := hashToken(sessionToken)
	if sessionToken == "" || !c.sessions.live(session) {
		return "", time.Time{}, ErrSessionNotLive
	}

	now := c.now()
	c.capabilitiesMu.Lock()
	defer c.capabilitiesMu.Unlock()
	c.pruneLocked(now)
	token, entry, err := c.issueLocked(session, grant, now)
	if err != nil {
		return "", time.Time{}, err
	}
	return token, entry.expiry, nil
}

// IssueShared is Issue that returns the same capability every time it is asked
// for the same key by the same session, for as long as that capability has at
// least half of CapabilityTTL left; after that, a new one, while the old one
// stays good until its own expiry. The key stands for the grant: one key, one
// grant.
//
// It is for a URL that must stay the same across requests for it to be worth
// anything — one the browser's HTTP cache keys what it has loaded by, as an
// image's. A new capability per request would be a new URL each time, and the
// same bytes loaded again.
func (c *Capabilities[G]) IssueShared(sessionToken, key string, grant G) (string, time.Time, error) {
	session := hashToken(sessionToken)
	if sessionToken == "" || !c.sessions.live(session) {
		return "", time.Time{}, ErrSessionNotLive
	}

	now := c.now()
	c.capabilitiesMu.Lock()
	defer c.capabilitiesMu.Unlock()

	shared := session + "\x00" + key
	// No prune on this path, which an image description takes every time: the
	// session was found live above, and half a TTL left is not expired, so
	// what is handed out resolves.
	if token, ok := c.shared[shared]; ok {
		hash := hashToken(token)
		entry := c.capabilities[hash]
		if entry.expiry.Sub(now) >= CapabilityTTL/2 {
			entry.handedOut = now
			c.capabilities[hash] = entry
			return token, entry.expiry, nil
		}
		// Too close to its end to hand out: a URL given out now should not
		// fail on its first load. Its holders keep it until it expires.
		entry.shared = ""
		c.capabilities[hash] = entry
		delete(c.shared, shared)
	}

	c.pruneLocked(now)
	token, entry, err := c.issueLocked(session, grant, now)
	if err != nil {
		return "", time.Time{}, err
	}
	entry.shared = shared
	c.capabilities[hashToken(token)] = entry
	c.shared[shared] = token
	return token, entry.expiry, nil
}

// issueLocked adds a capability for grant, evicting the oldest at the limit;
// the caller has pruned, so that what is evicted is never a dead one.
func (c *Capabilities[G]) issueLocked(session string, grant G, now time.Time) (string, capability[G], error) {
	b := make([]byte, tokenLen)
	if _, err := rand.Read(b); err != nil {
		return "", capability[G]{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(b)

	if len(c.capabilities) >= c.limit {
		c.evictOldestLocked()
	}
	entry := capability[G]{session: session, expiry: now.Add(CapabilityTTL), grant: grant, handedOut: now}
	c.capabilities[hashToken(token)] = entry
	return token, entry, nil
}

// Resolve returns what capability grants, and false if it was never issued,
// has expired, or its session has ended.
//
// The lookup is by hash rather than a constant-time comparison, as for
// Tickets.Redeem.
func (c *Capabilities[G]) Resolve(token string) (G, bool) {
	var zero G
	if token == "" {
		return zero, false
	}
	key := hashToken(token)
	now := c.now()

	c.capabilitiesMu.Lock()
	entry, ok := c.capabilities[key]
	if ok && !now.Before(entry.expiry) {
		c.deleteLocked(key)
		ok = false
	}
	c.capabilitiesMu.Unlock()

	// Asked of the session store on every use rather than pushed from it when a
	// session ends: sessions end by idling out as much as by anything done to
	// them, and nothing fires when that happens.
	if !ok {
		return zero, false
	}
	if !c.sessions.live(entry.session) {
		c.capabilitiesMu.Lock()
		c.deleteLocked(key)
		c.capabilitiesMu.Unlock()
		return zero, false
	}
	return entry.grant, true
}

// pruneLocked drops what can no longer resolve — expired, or of a session that
// has ended — so that dead capabilities never push a live one out at the cap.
func (c *Capabilities[G]) pruneLocked(now time.Time) {
	for key, entry := range c.capabilities {
		if !now.Before(entry.expiry) || !c.sessions.live(entry.session) {
			c.deleteLocked(key)
		}
	}
}

// evictOldestLocked drops the capability handed out longest ago: for one that
// is never handed out again, the one issued first.
func (c *Capabilities[G]) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	for key, entry := range c.capabilities {
		if oldestKey == "" || entry.handedOut.Before(oldest) {
			oldestKey, oldest = key, entry.handedOut
		}
	}
	c.deleteLocked(oldestKey)
}

// deleteLocked drops the capability whose hash is key, and with it the entry
// that hands it out again, if any.
func (c *Capabilities[G]) deleteLocked(key string) {
	if entry, ok := c.capabilities[key]; ok && entry.shared != "" {
		delete(c.shared, entry.shared)
	}
	delete(c.capabilities, key)
}
